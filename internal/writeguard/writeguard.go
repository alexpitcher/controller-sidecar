// Package writeguard is the ONLY path by which this project changes a real
// device (owner-approved 2026-11-14, AGENTS.md "Write access"). Every write:
//
//  1. is validated against an ALLOWLIST (port, kind, value), never a denylist;
//  2. is a dry run unless Apply is explicitly requested;
//  3. records the previous value, writes, READS BACK and compares;
//  4. on any mismatch or error after the write, restores the previous value;
//  5. is appended to an audit log (no credentials, no hostnames).
//
// AOS-CX has no documented REST checkpoint/rollback call (forum reports say
// CLI/web only), so "checkpoint" here means the per-value revert in step 4. A
// config checkpoint can still be taken on the switch CLI before a session.
package writeguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

type Kind string

const (
	KindAdmin       Kind = "admin"       // value "up" | "down"
	KindDescription Kind = "description" // value: text up to 64 chars
	KindPoE         Kind = "poe"         // value "on" | "off"
)

// Op is one requested change.
type Op struct {
	Port  string // native name, e.g. "1/1/5"
	Kind  Kind
	Value string
}

func (o Op) String() string { return fmt.Sprintf("%s %s=%q", o.Port, o.Kind, o.Value) }

// Policy decides which ports may be written.
type Policy struct {
	// Allowed ports; when empty the default is every access port 1/1/2..1/1/24.
	// 1/1/1 (the AP's PoE port) and the uplink/LAG ports 1/1/25-28 are not in
	// the default. 1/1/25-28 can never be added (connector.HomeDeniedPorts).
	Allowed map[string]bool
	// Scope, when set, replaces the narrow home allowlist: any port the scope
	// admits (and no uplink it denies) may be written. Only for a serial-pinned,
	// lab-owned switch (LabPolicy).
	Scope *connector.Scope
}

// LabPolicy is the policy for the lab-owned switch: the scope decides.
func LabPolicy(sc connector.Scope) Policy { return Policy{Scope: &sc} }

func (p Policy) scope() connector.Scope {
	if p.Scope != nil {
		return *p.Scope
	}
	return connector.HomeScope()
}

// checkPort is the one port gate every operation passes.
func (p Policy) checkPort(port string) error {
	sc := p.scope()
	if sc.Ready != nil && !sc.Ready() {
		return fmt.Errorf("%w: still learning which port faces this host; nothing is written until it is known", ErrDenied)
	}
	if sc.Denied(port) {
		return fmt.Errorf("%w: port %s is an uplink or a LAG member and is never writable", ErrDenied, port)
	}
	if len(p.Allowed) == 0 && p.Scope != nil {
		if !sc.Writable(port) {
			return fmt.Errorf("%w: port %s is not a writable front-panel port", ErrDenied, port)
		}
		return nil
	}
	if !p.Allowed[port] {
		return fmt.Errorf("%w: port %s is not in the allowed set", ErrDenied, port)
	}
	return nil
}

// HomePolicy is the narrow default plus the site's configured uplinks, which are
// refused even if the hard-coded list does not name them.
func HomePolicy(uplinks []string) Policy {
	p := DefaultPolicy()
	sc := connector.HomeScopeWith(uplinks)
	p.Scope = &sc
	return p
}

func DefaultPolicy() Policy {
	p := Policy{Allowed: map[string]bool{}}
	for i := 2; i <= 24; i++ {
		p.Allowed[fmt.Sprintf("1/1/%d", i)] = true
	}
	return p
}

// WithPort adds one extra port (e.g. the AP's 1/1/1) by explicit operator choice.
// Everything else about the policy is kept: above all its Scope, so a port the
// scope denies (a configured uplink) stays refused, the added one included.
func (p Policy) WithPort(port string) Policy {
	q := p // every field; then a map of its own, so p is not changed
	q.Allowed = map[string]bool{}
	for k := range p.Allowed {
		q.Allowed[k] = true
	}
	q.Allowed[port] = true
	return q
}

var ErrDenied = errors.New("writeguard: operation denied by policy")

// Validate is the allowlist check.
func (p Policy) Validate(o Op) error {
	if err := p.checkPort(o.Port); err != nil {
		return err
	}
	switch o.Kind {
	case KindAdmin:
		if o.Value != "up" && o.Value != "down" {
			return fmt.Errorf("%w: admin must be up or down", ErrDenied)
		}
	case KindDescription:
		if len(o.Value) > 64 {
			return fmt.Errorf("%w: description is limited to 64 bytes", ErrDenied)
		}
	case KindPoE:
		if o.Value != "on" && o.Value != "off" {
			return fmt.Errorf("%w: poe must be on or off", ErrDenied)
		}
	default:
		return fmt.Errorf("%w: kind %q is not allowlisted", ErrDenied, o.Kind)
	}
	return nil
}

// Result is the outcome of one operation.
type Result struct {
	Op       Op
	Before   string
	DryRun   bool
	Applied  bool
	Verified bool
	// RevertAttempted: a restoring PATCH was sent. Reverted is true only when a
	// read-back showed the previous value actually returned (an ACK alone is not
	// evidence).
	RevertAttempted bool
	Reverted        bool
	Err             error
}

// Writer performs operations through the vendor transports it is given.
type Writer struct {
	// V is the vendor transport for the port settings (admin, description,
	// PoE). The guard knows no vendor: whoever builds the Writer supplies the
	// transports, and a nil one refuses that kind of write (ErrNoTransport).
	V connector.PortWriter
	// LV is the vendor transport for link-speed writes.
	LV connector.LinkWriter
	// VV is the vendor transport for VLAN writes.
	VV     connector.VLANWriter
	Policy Policy
	Audit  string // JSONL audit file path: REQUIRED for any real write (fail closed)
	aud    *auditor
	mu     sync.Mutex
}

func (w *Writer) auditor() *auditor {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.aud == nil {
		w.aud = &auditor{path: w.Audit}
	}
	return w.aud
}

// recoveryTimeout bounds each recovery attempt. Recovery always uses its own
// context, detached from the caller's, so a cancelled or timed-out caller
// cannot prevent the restore.
const recoveryTimeout = 30 * time.Second

func ifacePath(port string) string { return "system/interfaces/" + url.PathEscape(port) }

// pw is the transport the guard reads and writes the port settings through.
func (w *Writer) pw() connector.PortWriter {
	if w.V != nil {
		return w.V
	}
	return noTransport{}
}

// current reads the value Op would change.
func (w *Writer) current(ctx context.Context, o Op) (string, error) {
	return w.pw().ReadPortSetting(ctx, o.Port, connector.PortSetting(o.Kind))
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func (w *Writer) record(phase string, r Result) error {
	e := map[string]any{"phase": phase, "port": r.Op.Port, "kind": r.Op.Kind, "value": r.Op.Value,
		"before": r.Before, "dry_run": r.DryRun, "applied": r.Applied, "verified": r.Verified,
		"revert_attempted": r.RevertAttempted, "reverted": r.Reverted}
	if r.Err != nil {
		e["error"] = r.Err.Error()
	}
	return w.auditor().append(e)
}

// Do validates and (unless dryRun) applies one operation. Before any change it
// verifies the audit destination and syncs an intent record; if either fails,
// nothing is written. After the change it records the result; if that fails the
// writer halts.
func (w *Writer) Do(ctx context.Context, o Op, dryRun bool) (res Result) {
	res = Result{Op: o, DryRun: dryRun}
	defer func() {
		if res.Err == nil && res.Verified && !res.Applied {
			return // already what was asked: nothing changed, nothing worth a line in the audit log
		}
		if dryRun {
			w.record("dry-run", res) // best effort: nothing was changed
			return
		}
		if err := w.record("result", res); err != nil {
			w.auditor().halt()
			res.Err = errJoin(res.Err, fmt.Errorf("%w: the result of this operation could NOT be recorded; this writer is halted and will make no further change", err))
		}
	}()
	if err := w.Policy.Validate(o); err != nil {
		res.Err = err
		return
	}
	if !dryRun {
		a := w.auditor()
		if a.isHalted() {
			res.Err = fmt.Errorf("%w: a previous result could not be recorded; writer halted", ErrAudit)
			return
		}
		if err := a.preflight(); err != nil {
			res.Err = err
			return
		}
	}
	before, err := w.current(ctx, o)
	if err != nil {
		res.Err = fmt.Errorf("cannot read the current value, not writing: %w", err)
		return
	}
	res.Before = before
	if before == o.Value && o.Kind != "" {
		res.Verified = true // already what was asked: nothing to write, nothing to undo
		return
	}
	if dryRun {
		return
	}
	if err := w.record("intent", res); err != nil { // durable BEFORE the change
		res.Err = fmt.Errorf("%w: intent record not written, nothing was changed", err)
		return
	}
	if err := w.pw().WritePortSetting(ctx, o.Port, connector.PortSetting(o.Kind), o.Value); err != nil {
		res.Err = err
		if errors.Is(err, safety.ErrMutationBlocked) {
			return // the transport refused before sending: nothing changed, nothing to revert
		}
		// A device that rejected the request usually changed nothing. Look
		// before sending a second write: only a value that is no longer the
		// previous one (or cannot be read) is reverted.
		rctx, cancel := context.WithTimeout(context.Background(), recoveryTimeout)
		now, rerr := w.current(rctx, o)
		cancel()
		if rerr == nil && now == before {
			res.Err = fmt.Errorf("%w (the device still has the previous value %q: nothing changed, no revert was needed)", err, before)
			return
		}
		w.revert(&res)
		return
	}
	res.Applied = true
	after, err := w.current(ctx, o)
	if err != nil || after != o.Value {
		if err == nil {
			err = fmt.Errorf("read-back shows %q, expected %q", after, o.Value)
		}
		res.Err = fmt.Errorf("verification failed: %w", err)
		w.revert(&res)
		return
	}
	res.Verified = true
	return
}

// Peek reads the value an operation would change, without writing and without an
// audit record (used to notice drift while the service runs). The policy still
// decides whether the port may be looked at as a writable one.
func (w *Writer) Peek(ctx context.Context, o Op) (string, error) {
	if err := w.Policy.Validate(o); err != nil {
		return "", err
	}
	return w.current(ctx, o)
}

// revert restores the previous value with its own bounded context and marks it
// reverted only after reading the value back.
func (w *Writer) revert(res *Result) {
	ctx, cancel := context.WithTimeout(context.Background(), recoveryTimeout)
	defer cancel()
	res.RevertAttempted = true
	if err := w.pw().WritePortSetting(ctx, res.Op.Port, connector.PortSetting(res.Op.Kind), res.Before); err != nil {
		res.Err = errJoin(res.Err, fmt.Errorf("the revert to %q FAILED: %v (fix port %s by hand)", res.Before, err, res.Op.Port))
		return
	}
	got, err := w.current(ctx, Op{Port: res.Op.Port, Kind: res.Op.Kind})
	if err != nil || got != res.Before {
		res.Err = errJoin(res.Err, fmt.Errorf("the revert was sent but the read-back does not show %q (fix port %s by hand)", res.Before, res.Op.Port))
		return
	}
	res.Reverted = true
}

// Revert restores a previously applied operation (for test legs: apply,
// observe, revert) through the same audited path.
func (w *Writer) Revert(ctx context.Context, r Result) Result {
	back := Op{Port: r.Op.Port, Kind: r.Op.Kind, Value: r.Before}
	out := w.Do(context.WithoutCancel(ctx), back, false)
	out.Reverted = out.Verified
	out.RevertAttempted = out.Applied
	return out
}
