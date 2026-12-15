package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/render"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

type fakeVLANW struct {
	calls    []string
	fail     bool
	existing bool // every create answers "already exists"
}

func (f *fakeVLANW) DoVLAN(_ context.Context, o writeguard.VLANOp, dry bool) writeguard.VLANResult {
	f.calls = append(f.calls, o.String())
	r := writeguard.VLANResult{Op: o, DryRun: dry, Applied: !dry}
	if f.fail {
		r.Err = errors.New("boom")
	}
	if f.existing && o.Action == "create" {
		r.Err = errors.New("VLAN already exists")
	}
	return r
}
func (f *fakeVLANW) DoPortVLAN(_ context.Context, o writeguard.PortVLANOp, dry bool) writeguard.PortVLANResult {
	f.calls = append(f.calls, o.String())
	r := writeguard.PortVLANResult{Op: o, DryRun: dry, Applied: !dry}
	if f.fail {
		r.Err = errors.New("boom")
	}
	return r
}
func (f *fakeVLANW) RevertPortVLAN(_ context.Context, r writeguard.PortVLANResult) writeguard.PortVLANResult {
	f.calls = append(f.calls, "revert "+r.Op.Port)
	r.Reverted = true
	return r
}

const vbase = "switch.vlan.1.id=1\nswitch.vlan.1.status=enabled\n"
const vcfg = vbase + "switch.vlan.2.id=3901\nswitch.vlan.2.status=enabled\nswitch.port.5.pvid=3901\nswitch.vlan.2.port.5.mode=untagged\n" +
	"switch.port.25.pvid=3901\nswitch.vlan.2.port.25.mode=untagged\n"

func vh(apply bool, w *fakeVLANW) *vlanHandler {
	pm := &render.PortMap{Ports: []render.PortMapEntry{{Idx: 5, Native: "1/1/5"}, {Idx: 25, Native: "1/1/25", Uplink: true}}}
	return newVLANHandler(w, pm, apply, func(string, ...any) {})
}

func TestManagedVLANsBaselineApplyAndRestore(t *testing.T) {
	w := &fakeVLANW{}
	h := vh(true, w)
	ctx := context.Background()
	h.handle(ctx, vbase)
	if len(w.calls) != 0 {
		t.Fatal("baseline must not write")
	}
	h.handle(ctx, vcfg)
	got := strings.Join(w.calls, "|")
	if got != `vlan create 3901 "hpen-unifi-3901"|port 1/1/5 vlan access 3901` {
		t.Fatalf("calls = %s (uplink port 25 must never be written)", got)
	}
	w.calls = nil
	h.handle(ctx, vbase)
	if got := strings.Join(w.calls, "|"); got != `revert 1/1/5|vlan delete 3901 ""` {
		t.Fatalf("restore calls = %s", got)
	}
}

func TestManagedVLANsDryRunNeverWrites(t *testing.T) {
	w := &fakeVLANW{}
	h := vh(false, w)
	h.handle(context.Background(), vbase)
	h.handle(context.Background(), vcfg)
	for _, c := range w.calls {
		_ = c
	}
	if h.Counts()["dry_run"] != 2 || h.Counts()["applied"] != 0 {
		t.Fatalf("counts = %v", h.Counts())
	}
}

func TestManagedVLANsFailureIsCounted(t *testing.T) {
	w := &fakeVLANW{fail: true}
	h := vh(true, w)
	h.handle(context.Background(), vbase)
	h.handle(context.Background(), vcfg)
	if h.Counts()["failed"] == 0 {
		t.Fatal("failures must be counted")
	}
}

// W7: a VLAN the controller already had at start is created on a lab-owned
// switch when a port needs it, and the first observation is reconciled.
func TestLabOwnedSwitchReconcilesBaselineAndEnsuresVLANs(t *testing.T) {
	w := &fakeVLANW{}
	h := vh(true, w)
	h.inRange = func(id int) bool { return id >= 2 && id <= 4094 && id != 1 }
	h.reconcile = true
	pre := vbase + "switch.vlan.2.id=26\nswitch.vlan.2.status=enabled\nswitch.port.5.pvid=26\nswitch.vlan.2.port.5.mode=untagged\n"
	h.handle(context.Background(), pre)
	got := strings.Join(w.calls, "|")
	if got != `vlan create 26 "hpen-unifi-26"|port 1/1/5 vlan access 26` {
		t.Fatalf("calls = %s", got)
	}
}

func TestEnsureVLANToleratesAnExistingVLAN(t *testing.T) {
	w := &fakeVLANW{existing: true}
	h := vh(true, w)
	h.inRange = func(id int) bool { return id > 1 }
	h.handle(context.Background(), vbase)
	h.handle(context.Background(), vbase+"switch.vlan.2.id=26\nswitch.vlan.2.status=enabled\nswitch.port.5.pvid=26\nswitch.vlan.2.port.5.mode=untagged\n")
	if !strings.Contains(strings.Join(w.calls, "|"), "port 1/1/5 vlan access 26") {
		t.Fatalf("the port op must go ahead: %v", w.calls)
	}
}

// Seen on a real 2530 (docs/11, 2026-12-10): in a dry run the VLAN is not
// created, so asking the switch about a port's membership in it failed. The
// membership is now reported as a dry run without asking.
func TestDryRunMembershipOfAVLANOnlyADryRunCreated(t *testing.T) {
	w := &fakeVLANW{}
	h := vh(false, w)
	h.handle(context.Background(), vbase)
	h.handle(context.Background(), vcfg)
	for _, c := range w.calls {
		if strings.HasPrefix(c, "port ") {
			t.Fatalf("the switch was asked about a membership in a VLAN that does not exist yet: %v", w.calls)
		}
	}
	if h.Counts()["dry_run"] != 2 || h.Counts()["failed"] != 0 {
		t.Fatalf("counts = %v", h.Counts())
	}
	// Seen on the same 2530 in the second dry pass: removing the network again
	// printed FAILED, because the dry run had never created the VLAN.
	n := len(w.calls)
	h.handle(context.Background(), vbase)
	if len(w.calls) != n || h.Counts()["failed"] != 0 {
		t.Fatalf("deleting a VLAN only a dry run created reached the switch or failed: %v %v", w.calls[n:], h.Counts())
	}
}

// A connector whose scope is narrower than the test range: a VLAN outside it
// that the controller puts on the port is ignored, never created.
func TestVLANOutsideTheConnectorsScopeIsIgnored(t *testing.T) {
	w := &fakeVLANW{}
	h := vh(true, w)
	h.inRange = func(id int) bool { return id == 3901 }
	h.handle(context.Background(), vbase)
	h.handle(context.Background(), vcfg+"switch.vlan.3.id=3902\nswitch.vlan.3.status=enabled\nswitch.vlan.3.port.5.mode=tagged\n")
	for _, c := range w.calls {
		if strings.Contains(c, "3902") {
			t.Fatalf("a VLAN outside the scope was asked for: %v", w.calls)
		}
	}
	if h.Counts()["applied"] != 2 {
		t.Fatalf("counts = %v, calls %v", h.Counts(), w.calls)
	}
}

// Issue #14, on a lab-owned switch, through the real guard and the conformance
// fake: a membership the switch already holds is "already in place" in a dry
// run too and is not counted; what is missing is counted the same in both
// modes (dry_run in one, applied in the other).
func TestDryRunCountsOnlyWhatAnApplyingRunWouldWrite(t *testing.T) {
	held := vbase + "switch.vlan.2.id=3901\nswitch.vlan.2.status=enabled\nswitch.port.5.pvid=3901\nswitch.vlan.2.port.5.mode=untagged\n"
	more := held + "switch.vlan.3.id=3902\nswitch.vlan.3.status=enabled\nswitch.vlan.3.port.5.mode=tagged\n"
	start := func(apply bool, text string) (map[string]int, string) {
		ctx := context.Background()
		dev := conformance.NewFakeVLANWriter()
		if err := dev.CreateVLAN(ctx, 3901, "hpen-unifi-3901"); err != nil {
			t.Fatal(err)
		}
		cur, _ := dev.ReadPortVLAN(ctx, "1/1/5")
		if err := dev.ApplyPortVLAN(ctx, "1/1/5", cur, "access", 3901); err != nil {
			t.Fatal(err)
		}
		guard := &writeguard.Writer{VV: dev, Policy: writeguard.LabPolicy(connector.Scope{VLANMin: 3900, VLANMax: 3999,
			Writable: func(string) bool { return true }, Denied: func(string) bool { return false }}), Audit: filepath.Join(t.TempDir(), "audit.jsonl")}
		var lines []string
		h := newVLANHandler(guard, &render.PortMap{Ports: []render.PortMapEntry{{Idx: 5, Native: "1/1/5"}}}, apply, func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) })
		h.reconcile = true
		h.handle(ctx, text)
		return h.Counts(), strings.Join(lines, "\n")
	}
	for _, apply := range []bool{false, true} {
		c, log := start(apply, held)
		// the VLAN and the membership, both found in place, are both counted
		if c["dry_run"] != 0 || c["applied"] != 0 || c["failed"] != 0 || c["ignored"] != 2 || !strings.Contains(log, "port-access port 5 vlan 3901 already in place, nothing written") {
			t.Fatalf("apply=%v, the switch holds everything: %v\n%s", apply, c, log)
		}
	}
	dry, dlog := start(false, more)
	app, alog := start(true, more)
	if dry["dry_run"] == 0 || dry["dry_run"] != app["applied"] || dry["ignored"] != app["ignored"] || dry["failed"] != 0 || app["failed"] != 0 {
		t.Fatalf("the dry run must count what the applying run writes:\ndry %v\n%s\napply %v\n%s", dry, dlog, app, alog)
	}
}

// A dry run does not record the controller's state as acted on (issue #14).
func TestAVLANDryRunDoesNotSwallowTheChangeItReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vlan.json")
	mk := func(apply bool, w *fakeVLANW) *vlanHandler {
		h := vh(apply, w)
		h.path = path
		h.load()
		return h
	}
	mk(true, &fakeVLANW{}).handle(context.Background(), vbase)
	d := mk(false, &fakeVLANW{})
	d.handle(context.Background(), vcfg)
	w := &fakeVLANW{}
	a := mk(true, w)
	a.handle(context.Background(), vcfg)
	if d.Counts()["dry_run"] != 2 || a.Counts()["applied"] != 2 {
		t.Fatalf("dry %v, apply %v %v", d.Counts(), a.Counts(), w.calls)
	}
}
