package main

// cx-write: the operator/agent entry to the maintainer-approved CX write path
// (AGENTS.md "Write access"). One allowlisted change per invocation, DRY RUN
// unless -apply, read-back verified, reverted on failure, audit-logged.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

type cxWriteOpts struct {
	ConfigPath  string
	Ack         bool
	Port        string
	Set         string // kind=value
	Apply       bool
	RevertAfter time.Duration
	AllowPort   string
	AuditLog    string
	Recover     bool
	// Type names a registered switch connector (a sources.devices entry) to
	// write through instead of the built-in AOS-CX session.
	Type string
}

func cxWriteMain(args []string, out io.Writer) error {
	var o cxWriteOpts
	fs := flag.NewFlagSet("cx-write", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&o.ConfigPath, "config", "", "config file with sources.aoscx enabled")
	fs.BoolVar(&o.Ack, ackWriteAccess, false, "confirm the maintainer approved WRITING to this switch (AGENTS.md Write access)")
	fs.StringVar(&o.Port, "port", "", "port, e.g. 1/1/5. This operator tool always uses the narrow write scope (test VLANs 3900-3999, ports outside the configured uplinks); it ignores lab_owned and the pin. The lab-owned wider scope applies only to the running service")
	fs.StringVar(&o.Set, "set", "", "admin=up|down, description=<text>, poe=on|off, or (test VLANs 3900-3999 named hpen-*) vlan-create=<id>:<name>, vlan-delete=<id>, vlan-access=<id> (needs -port), vlan-trunk-add=<id> (needs -port)")
	fs.BoolVar(&o.Apply, "apply", false, "actually write (default: dry run)")
	fs.DurationVar(&o.RevertAfter, "revert-after", 0, "after a verified write, wait this long then restore the previous value")
	fs.StringVar(&o.AllowPort, "allow-port", "", "also allow this one port (e.g. 1/1/1, the AP's PoE port); 1/1/25-28 can never be allowed")
	fs.BoolVar(&o.Recover, "recover", false, "restore every change recorded as pending by an earlier run that died before its -revert-after fired (reads <audit-log>.pending)")
	fs.StringVar(&o.Type, "type", "", "write through this registered switch connector (the sources.devices entry of that type, e.g. aos-s) instead of sources.aoscx; its own scope applies (its settings name the writable ports) and -allow-port is refused")
	fs.StringVar(&o.AuditLog, "audit-log", "cx-write-audit.jsonl", "append-only audit log (0600)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !o.Ack {
		return fmt.Errorf("refusing to write to a real switch without -%s", ackWriteAccess)
	}
	needPort := !strings.HasPrefix(o.Set, "vlan-create=") && !strings.HasPrefix(o.Set, "vlan-delete=")
	if o.ConfigPath == "" || (!o.Recover && ((needPort && o.Port == "") || o.Set == "")) {
		return fmt.Errorf("-config, -port and -set are required (or -recover)")
	}
	cfg, err := config.Load(o.ConfigPath)
	if err != nil {
		return err
	}
	return runCXWrite(context.Background(), cfg, o, out)
}

func parseSet(s string) (writeguard.Kind, string, error) {
	k, v, ok := strings.Cut(s, "=")
	if !ok {
		return "", "", fmt.Errorf("-set must look like kind=value")
	}
	switch writeguard.Kind(k) {
	case writeguard.KindAdmin, writeguard.KindDescription, writeguard.KindPoE:
		return writeguard.Kind(k), v, nil
	}
	return "", "", fmt.Errorf("-set kind %q is not allowlisted (admin, description, poe)", k)
}

// pending persists a change that is waiting for its timed revert, so a process
// that dies (SIGKILL, host restart) before the deadline can be repaired with
// -recover. -revert-after itself is only a timer inside this foreground
// process; it is NOT a watchdog.
type pendingEntry struct {
	Port   string `json:"port"`
	Kind   string `json:"kind"`
	Before string `json:"before"`
	// port-vlan and vlan entries (owner-approved scope, 2026-12-06)
	VLAN       int                        `json:"vlan,omitempty"`
	Mode       string                     `json:"mode,omitempty"`
	BeforeVLAN map[string]json.RawMessage `json:"before_vlan,omitempty"`
}

func pendingPath(audit string) string { return audit + ".pending" }

func readPending(audit string) []pendingEntry {
	var l []pendingEntry
	if b, err := os.ReadFile(pendingPath(audit)); err == nil {
		json.Unmarshal(b, &l)
	}
	return l
}

func writePending(audit string, l []pendingEntry) error {
	if len(l) == 0 {
		err := os.Remove(pendingPath(audit))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	b, _ := json.Marshal(l)
	return os.WriteFile(pendingPath(audit), b, 0o600)
}

func runCXWrite(ctx context.Context, cfg *config.Config, o cxWriteOpts, out io.Writer) error {
	if o.Recover {
		return runCXRecover(ctx, cfg, o, out)
	}
	if isVLANSet(o.Set) {
		return runCXVLANWrite(ctx, cfg, o, out)
	}
	kind, val, err := parseSet(o.Set)
	if err != nil {
		return err
	}
	pol, open, err := cxWriteTarget(ctx, cfg, o)
	if err != nil {
		return err
	}
	op := writeguard.Op{Port: o.Port, Kind: kind, Value: val}
	if err := pol.Validate(op); err != nil { // refuse before any network contact
		return err
	}
	w, done, err := open()
	if err != nil {
		return err
	}
	defer done()
	res := w.Do(ctx, op, !o.Apply)
	fmt.Fprintf(out, "%s: before=%q\n", op, res.Before)
	switch {
	case res.Err != nil:
		fmt.Fprintf(out, "FAILED: %v (applied=%v reverted=%v)\n", res.Err, res.Applied, res.Reverted)
		return res.Err
	case res.DryRun:
		fmt.Fprintf(out, "DRY RUN: would set %s to %q. Nothing was written. Add -apply to write.\n", kind, val)
		return nil
	}
	fmt.Fprintf(out, "APPLIED and verified by read-back (previous value %q)\n", res.Before)
	if o.RevertAfter > 0 {
		pend := append(readPending(o.AuditLog), pendingEntry{Port: op.Port, Kind: string(kind), Before: res.Before})
		if err := writePending(o.AuditLog, pend); err != nil {
			fmt.Fprintf(out, "WARNING: could not record the pending revert (%v); if this process dies, restore %s %s to %q by hand\n", err, op.Port, kind, res.Before)
		}
		fmt.Fprintf(out, "holding %s, then restoring (this is a timer in THIS process, not a watchdog: if it dies, run cx-write -recover)...\n", o.RevertAfter)
		select {
		case <-ctx.Done():
		case <-time.After(o.RevertAfter):
		}
		rv := w.Revert(context.Background(), res)
		if rv.Err != nil {
			fmt.Fprintf(out, "REVERT FAILED: %v (restore %s by hand)\n", rv.Err, op.Port)
			return rv.Err
		}
		fmt.Fprintf(out, "restored %s to %q and verified by read-back\n", kind, res.Before)
		var rest []pendingEntry
		for _, p := range readPending(o.AuditLog) {
			if !(p.Port == op.Port && p.Kind == string(kind)) {
				rest = append(rest, p)
			}
		}
		writePending(o.AuditLog, rest)
	}
	return nil
}

// runCXRecover restores changes left pending by a run that did not finish.
func runCXRecover(ctx context.Context, cfg *config.Config, o cxWriteOpts, out io.Writer) error {
	pend := readPending(o.AuditLog)
	if len(pend) == 0 {
		fmt.Fprintln(out, "nothing pending")
		return nil
	}
	_, open, err := cxWriteTarget(ctx, cfg, o)
	if err != nil {
		return err
	}
	w, done, err := open()
	if err != nil {
		return err
	}
	defer done()
	var left []pendingEntry
	var firstErr error
	for _, p := range pend {
		if p.Kind == "port-vlan" {
			rv := w.RevertPortVLAN(ctx, writeguard.RestoreResult(writeguard.PortVLANOp{Port: p.Port, Mode: p.Mode, VLAN: p.VLAN}, p.BeforeVLAN))
			if rv.Err != nil || !rv.Reverted {
				fmt.Fprintf(out, "NOT restored port %s VLAN membership: %v\n", p.Port, rv.Err)
				left = append(left, p)
				if firstErr == nil {
					firstErr = rv.Err
				}
				continue
			}
			fmt.Fprintf(out, "restored port %s VLAN membership (verified by read-back)\n", p.Port)
			continue
		}
		res := w.Do(ctx, writeguard.Op{Port: p.Port, Kind: writeguard.Kind(p.Kind), Value: p.Before}, false)
		if res.Err != nil || !res.Verified {
			fmt.Fprintf(out, "NOT restored %s %s to %q: %v\n", p.Port, p.Kind, p.Before, res.Err)
			left = append(left, p)
			if firstErr == nil {
				firstErr = res.Err
			}
			continue
		}
		fmt.Fprintf(out, "restored %s %s to %q (verified by read-back)\n", p.Port, p.Kind, p.Before)
	}
	writePending(o.AuditLog, left)
	if len(left) > 0 {
		return fmt.Errorf("%d change(s) could not be restored: fix by hand", len(left))
	}
	return nil
}

func isVLANSet(set string) bool {
	k, _, _ := strings.Cut(set, "=")
	return strings.HasPrefix(k, "vlan-")
}

// runCXVLANWrite handles -set vlan-create=<id>:<name>, vlan-delete=<id>,
// vlan-access=<id> and vlan-trunk-add=<id> (the last two need -port). Test VLANs
// only (3900-3999, hpen-*), on allowed ports only; dry run unless -apply.
func runCXVLANWrite(ctx context.Context, cfg *config.Config, o cxWriteOpts, out io.Writer) error {
	k, v, _ := strings.Cut(o.Set, "=")
	pol, open, err := cxWriteTarget(ctx, cfg, o)
	if err != nil {
		return err
	}
	// An operator may name the (down or two named client) ports explicitly: -allow-port
	// takes one; the default set already covers 1/1/2..1/1/24.
	var vop *writeguard.VLANOp
	var pop *writeguard.PortVLANOp
	switch k {
	case "vlan-create":
		idS, name, ok := strings.Cut(v, ":")
		id, err := strconv.Atoi(idS)
		if !ok || err != nil {
			return fmt.Errorf("-set vlan-create must look like vlan-create=3901:hpen-test")
		}
		vop = &writeguard.VLANOp{Action: "create", ID: id, Name: name}
	case "vlan-delete":
		id, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("-set vlan-delete must look like vlan-delete=3901")
		}
		vop = &writeguard.VLANOp{Action: "delete", ID: id}
	case "vlan-access", "vlan-trunk-add":
		id, err := strconv.Atoi(v)
		if err != nil || o.Port == "" {
			return fmt.Errorf("-set %s=<id> needs -port", k)
		}
		pop = &writeguard.PortVLANOp{Port: o.Port, VLAN: id}
		if k == "vlan-access" {
			pop.Mode = "access"
		} else {
			pop.Mode = "trunk-add"
		}
	default:
		return fmt.Errorf("-set kind %q is not allowlisted", k)
	}
	if vop != nil {
		validate := writeguard.ValidateVLAN
		if o.Type != "" {
			validate = pol.ValidateVLAN
		}
		if err := validate(*vop); err != nil {
			return err
		}
	} else if err := pol.ValidatePortVLAN(*pop); err != nil {
		return err
	}
	w, done, err := open()
	if err != nil {
		return err
	}
	defer done()
	if vop != nil {
		res := w.DoVLAN(ctx, *vop, !o.Apply)
		if res.Existed {
			fmt.Fprintf(out, "vlan %d: before=%q\n", vop.ID, res.BeforeName)
			if vop.Action == "delete" {
				vop.Name = res.BeforeName // say which VLAN is being deleted
			}
		} else if res.Err == nil || res.Applied {
			fmt.Fprintf(out, "vlan %d: before=absent\n", vop.ID)
		}
		switch {
		case res.Err != nil:
			fmt.Fprintf(out, "FAILED %s: %v (applied=%v reverted=%v)\n", vop, res.Err, res.Applied, res.Reverted)
			return res.Err
		case res.DryRun:
			fmt.Fprintf(out, "DRY RUN: would %s. Nothing was written. Add -apply to write.\n", vop)
		default:
			fmt.Fprintf(out, "APPLIED and verified by read-back: %s\n", vop)
		}
		return nil
	}
	res := w.DoPortVLAN(ctx, *pop, !o.Apply)
	if res.BeforeRead {
		fmt.Fprintf(out, "port %s: before=untagged %d, tagged %v\n", pop.Port, res.BeforeNative, res.BeforeTagged)
	}
	switch {
	case res.Err != nil:
		fmt.Fprintf(out, "FAILED %s: %v (applied=%v reverted=%v)\n", pop, res.Err, res.Applied, res.Reverted)
		return res.Err
	case res.DryRun:
		fmt.Fprintf(out, "DRY RUN: would apply %s. Nothing was written. Add -apply to write.\n", pop)
		return nil
	}
	fmt.Fprintf(out, "APPLIED and verified by read-back: %s\n", pop)
	if o.RevertAfter > 0 {
		pend := append(readPending(o.AuditLog), pendingEntry{Port: pop.Port, Kind: "port-vlan", Mode: pop.Mode, VLAN: pop.VLAN, BeforeVLAN: res.Before()})
		if err := writePending(o.AuditLog, pend); err != nil {
			fmt.Fprintf(out, "WARNING: could not record the pending revert (%v); restore port %s by hand\n", err, pop.Port)
		}
		fmt.Fprintf(out, "holding %s, then restoring (a timer in THIS process: if it dies, run cx-write -recover)...\n", o.RevertAfter)
		select {
		case <-ctx.Done():
		case <-time.After(o.RevertAfter):
		}
		rv := w.RevertPortVLAN(context.Background(), res)
		if rv.Err != nil {
			fmt.Fprintf(out, "REVERT FAILED: %v\n", rv.Err)
			return rv.Err
		}
		fmt.Fprintf(out, "restored port %s exactly and verified by read-back\n", pop.Port)
		var rest []pendingEntry
		for _, p := range readPending(o.AuditLog) {
			if !(p.Kind == "port-vlan" && p.Port == pop.Port && p.VLAN == pop.VLAN) {
				rest = append(rest, p)
			}
		}
		writePending(o.AuditLog, rest)
	}
	return nil
}

// cxWriteTarget decides the policy and how the guard's writer is opened. The
// built-in AOS-CX path keeps the narrow home policy and contacts nothing until
// open is called. With -type, the registered connector's writers and scope are
// built here (the connector may read the switch to learn what it must refuse)
// and the guard applies that scope.
func cxWriteTarget(ctx context.Context, cfg *config.Config, o cxWriteOpts) (writeguard.Policy, func() (*writeguard.Writer, func(), error), error) {
	if o.Type == "" {
		pol := writeguard.HomePolicy(cfg.Personas.Switch.UplinkPorts)
		if o.AllowPort != "" {
			pol = pol.WithPort(o.AllowPort)
		}
		return pol, func() (*writeguard.Writer, func(), error) {
			s, err := newAOSCXSessionW(cfg, true)
			if err != nil {
				return nil, nil, err
			}
			return cxGuard(s, pol, o.AuditLog), func() {
				c, cc := context.WithTimeout(context.Background(), 5*time.Second)
				defer cc()
				s.Close(c)
			}, nil
		}, nil
	}
	if o.AllowPort != "" {
		return writeguard.Policy{}, nil, fmt.Errorf("-allow-port cannot be used with -type: the %s connector's settings name the writable ports", o.Type)
	}
	_, settings, err := registeredSwitchSettings(cfg, o.Type)
	if err != nil {
		return writeguard.Policy{}, nil, err
	}
	if _, set := settings["uplink_ports"]; !set && len(cfg.Personas.Switch.UplinkPorts) > 0 {
		settings["uplink_ports"] = strings.Join(cfg.Personas.Switch.UplinkPorts, ",")
	}
	sw, err := connector.NewSwitchWriters(ctx, o.Type, settings)
	if err != nil {
		return writeguard.Policy{}, nil, err
	}
	done := func() {
		if sw.Close != nil {
			c, cc := context.WithTimeout(context.Background(), 5*time.Second)
			defer cc()
			sw.Close(c)
		}
	}
	if sw.Port == nil || sw.VLAN == nil {
		done()
		return writeguard.Policy{}, nil, fmt.Errorf("the %s connector lacks a port or VLAN writer", o.Type)
	}
	pol := writeguard.LabPolicy(sw.Scope)
	return pol, func() (*writeguard.Writer, func(), error) {
		return &writeguard.Writer{V: sw.Port, LV: sw.Link, VV: sw.VLAN, Policy: pol, Audit: o.AuditLog}, done, nil
	}, nil
}
