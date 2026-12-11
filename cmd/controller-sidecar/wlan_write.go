package main

// wlan-write: owner-approved Mist WLAN experiments (AGENTS.md "Write access").
// Only test SSIDs (enabled, hide_ssid, vlan_enabled, vlan_id, bands,
// max_num_clients) and throw-away hpen-test-* SSIDs (hidden, open, VLAN
// 3900-3999, one AP) may be touched. DRY RUN unless -apply.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

func wlanWriteMain(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("wlan-write", flag.ContinueOnError)
	fs.SetOutput(out)
	cfgPath := fs.String("config", "", "config file with sources.mist enabled")
	ack := fs.Bool(ackWriteAccess, false, "confirm the maintainer approved WRITING WLAN settings")
	ssid := fs.String("ssid", "", "a test SSID name (hpen-test-*)")
	action := fs.String("action", "set", "set | create | delete")
	set := fs.String("set", "", "set: enabled|hide_ssid|vlan_enabled|vlan_id|bands|max_num_clients=<value>")
	vlan := fs.Int("vlan", 0, "create: VLAN 3900-3999")
	band := fs.String("band", "5", "create: 24 | 5 | 6")
	apply := fs.Bool("apply", false, "actually write (default: dry run)")
	revertAfter := fs.Duration("revert-after", 0, "after a verified write, wait then restore (create: delete the test SSID)")
	typ := fs.String("type", "", "a registered access point connector with writers (its sources.devices entry); empty: the built-in Mist AP")
	audit := fs.String("audit-log", "wlan-write-audit.jsonl", "append-only audit log (0600)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !*ack {
		return fmt.Errorf("refusing to write WLAN settings without -%s", ackWriteAccess)
	}
	if *cfgPath == "" || *ssid == "" {
		return errors.New("-config and -ssid are required")
	}
	op := writeguard.WLANOp{Action: *action, SSID: *ssid}
	switch *action {
	case "set":
		k, v, ok := strings.Cut(*set, "=")
		if !ok {
			return errors.New("-set must look like enabled=false")
		}
		op.Key, op.Value = k, v
	case "create":
		op.VLAN, op.Band = *vlan, *band
	}
	if err := writeguard.ValidateWLAN(op); err != nil { // refuse before any network contact
		return err
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	ctx := context.Background()
	aw, err := apWritersOf(ctx, cfg, *typ, "wlan")
	if err != nil {
		return err
	}
	if aw.WLAN == nil {
		return fmt.Errorf("the %s connector cannot write Wi-Fi networks", *typ)
	}
	w := &writeguard.WLANWriter{T: aw.WLAN, APDeviceID: aw.DeviceID, Audit: *audit}
	res := w.Do(ctx, op, !*apply)
	fmt.Fprintf(out, "%s: before=%s\n", op, res.Before)
	switch {
	case res.Err != nil:
		fmt.Fprintf(out, "FAILED: %v (applied=%v reverted=%v)\n", res.Err, res.Applied, res.Reverted)
		return res.Err
	case res.DryRun:
		fmt.Fprintln(out, "DRY RUN: nothing was written. Add -apply to write. Changing a live SSID drops its Wi-Fi clients.")
		if p, ok := aw.WLAN.(interface {
			PlanCreateWLAN(connector.WLANSpec) ([]string, error)
		}); ok && op.Action == "create" {
			// the spec the guard builds for a test network: hidden, open, one band, a test VLAN, this AP
			lines, err := p.PlanCreateWLAN(connector.WLANSpec{SSID: op.SSID, Hidden: true, Bands: []string{op.Band}, VLAN: op.VLAN, APID: aw.DeviceID})
			printPlan(out, lines, err)
		}
		return nil
	}
	fmt.Fprintf(out, "APPLIED and verified by read-back=%v\n", res.Verified)
	if *revertAfter > 0 {
		fmt.Fprintf(out, "holding %s, then restoring (a timer in THIS process, not a watchdog)...\n", *revertAfter)
		time.Sleep(*revertAfter)
		rv := w.Revert(context.Background(), res)
		if rv.Err != nil {
			fmt.Fprintf(out, "REVERT FAILED: %v\n", rv.Err)
			return rv.Err
		}
		fmt.Fprintf(out, "restored (verified=%v)\n", rv.Reverted)
		if _, found, err := aw.WLAN.FindWLAN(context.Background(), op.SSID); err == nil && op.Action == "create" {
			fmt.Fprintf(out, "PUT BACK, read back: the test network exists now: %v (it did not before the write)\n", found)
		}
	}
	return nil
}
