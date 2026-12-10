package main

import (
	"context"
	"errors"
	"strings"
	"testing"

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
