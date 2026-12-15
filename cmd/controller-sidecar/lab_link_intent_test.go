package main

import (
	"context"
	"encoding/json"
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

type fakeLinkW struct {
	calls []string
	fail  bool
}

func (f *fakeLinkW) DoLink(_ context.Context, o writeguard.LinkOp, dry bool) writeguard.LinkResult {
	f.calls = append(f.calls, o.String())
	r := writeguard.RestoreLinkResult(o, json.RawMessage(`{"admin":"up"}`))
	r.DryRun, r.Applied = dry, !dry
	if f.fail {
		r.Err = errors.New("boom")
	}
	return r
}
func (f *fakeLinkW) RevertLink(_ context.Context, r writeguard.LinkResult) writeguard.LinkResult {
	f.calls = append(f.calls, "revert "+r.Op.Port)
	r.Reverted = true
	return r
}

const lbase = "switch.port.5.name=Port 5\n"
const lforced = lbase + "switch.port.5.autoneg=disabled\nswitch.port.5.duplex=enabled\nswitch.port.5.speed=100\nswitch.port.5.ld_mode=disabled\n" +
	"switch.port.25.autoneg=disabled\nswitch.port.25.duplex=enabled\nswitch.port.25.speed=1000\n"

func lh(apply bool, w *fakeLinkW) *linkHandler {
	pm := &render.PortMap{Ports: []render.PortMapEntry{{Idx: 5, Native: "1/1/5"}, {Idx: 25, Native: "1/1/25", Uplink: true}}}
	return newLinkHandler(w, pm, apply, func(string, ...any) {})
}

func TestManagedLinkForceAndRestore(t *testing.T) {
	w := &fakeLinkW{}
	h := lh(true, w)
	ctx := context.Background()
	h.handle(ctx, lbase)
	if len(w.calls) != 0 {
		t.Fatal("baseline must not write")
	}
	h.handle(ctx, lforced)
	if got := strings.Join(w.calls, "|"); got != "port 1/1/5 link 100/full autoneg off" {
		t.Fatalf("calls = %s (the uplink must never be written)", got)
	}
	w.calls = nil
	h.handle(ctx, lbase)
	if got := strings.Join(w.calls, "|"); got != "revert 1/1/5" {
		t.Fatalf("restore = %s", got)
	}
}

func TestManagedLinkDryRunAndFailure(t *testing.T) {
	h := lh(false, &fakeLinkW{})
	h.handle(context.Background(), lbase)
	h.handle(context.Background(), lforced)
	if h.Counts()["dry_run"] != 1 || h.Counts()["applied"] != 0 {
		t.Fatalf("%v", h.Counts())
	}
	f := lh(true, &fakeLinkW{fail: true})
	f.handle(context.Background(), lbase)
	f.handle(context.Background(), lforced)
	if f.Counts()["failed"] != 1 {
		t.Fatalf("%v", f.Counts())
	}
}

// A restore that comes back slower than before is reported, never "fixed" by more writes
// (the lab showed an unpin can re-train the link lower again, 17:21Z).
type slowW struct {
	fakeLinkW
	mbps int64
}

func (s *slowW) LinkSpeed(context.Context, string) (int64, bool, error) { return s.mbps, true, nil }

func TestRestoreThatComesBackSlowerOnlyWarns(t *testing.T) {
	w := &slowW{mbps: 2500}
	var lines []string
	h := newLinkHandler(w, &render.PortMap{Ports: []render.PortMapEntry{{Idx: 5, Native: "1/1/5"}}}, true, func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) })
	h.recoverSpeed(context.Background(), "1/1/5", 5000)
	if len(w.calls) != 0 {
		t.Fatalf("no write may follow: %v", w.calls)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "WARNING port 1/1/5 came back at 2500") {
		t.Fatalf("expected a warning, got %v", lines)
	}
}

// Issue #14, on a lab-owned switch, through the real guard and the conformance
// fake: a dry-run start reports the forced port, the applying start that
// follows writes it (it was silent: the dry run had saved the controller's
// state as if it had been acted on), and every later start, dry or applying,
// reports the port as already set and counts no change.
func TestDryRunAndApplyingStartAgreeOnAForcedPort(t *testing.T) {
	dir := t.TempDir()
	dev := conformance.NewFakeLinkWriter()
	guard := &writeguard.Writer{LV: dev, Policy: writeguard.LabPolicy(connector.Scope{
		Writable: func(string) bool { return true }, Denied: func(string) bool { return false }}), Audit: filepath.Join(dir, "audit.jsonl")}
	const forced = lbase + "switch.port.5.autoneg=disabled\nswitch.port.5.duplex=enabled\nswitch.port.5.speed=1000\n"
	start := func(apply bool) (map[string]int, string) {
		var lines []string
		h := newLinkHandler(guard, &render.PortMap{Ports: []render.PortMapEntry{{Idx: 5, Native: "1/1/5"}}}, apply, func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) })
		h.uplinkWritable = func(string) bool { return true }
		h.path = filepath.Join(dir, "link.json")
		h.load()
		h.handle(context.Background(), forced)
		h.handle(context.Background(), forced) // the controller repeats itself: nothing more
		return h.Counts(), strings.Join(lines, "\n")
	}
	if c, log := start(false); c["dry_run"] != 1 || !strings.Contains(log, "DRY RUN link-force port 5 1000/full") {
		t.Fatalf("first dry run: %v\n%s", c, log)
	}
	if c, log := start(false); c["dry_run"] != 1 {
		t.Fatalf("a second dry run of the same state must report the same: %v\n%s", c, log)
	}
	if c, log := start(true); c["applied"] != 1 || !strings.Contains(log, "APPLIED link-force port 5 1000/full") {
		t.Fatalf("the applying start must write what the dry run announced: %v\n%s", c, log)
	}
	for _, apply := range []bool{false, true} {
		// the fake port has no forced 1000/full mode: the line says in which form the mode is met
		if c, log := start(apply); c["dry_run"] != 0 || c["applied"] != 0 || c["ignored"] != 1 ||
			!strings.Contains(log, "link-force port 5 1000/full (met as autoneg on advertising 1000, negotiation stays on: port 1/1/5 has no forced 1000/full mode) already set, nothing written") {
			t.Fatalf("apply=%v, the switch holds the mode: %v\n%s", apply, c, log)
		}
	}
}

// A dry run does not record the controller's state as acted on: the change it
// reported is still there for the applying start (any switch, issue #14).
func TestADryRunDoesNotSwallowTheChangeItReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "link.json")
	mk := func(apply bool, w *fakeLinkW) *linkHandler {
		h := lh(apply, w)
		h.path = path
		h.load()
		return h
	}
	mk(true, &fakeLinkW{}).handle(context.Background(), lbase) // an applying run took the baseline
	if d := mk(false, &fakeLinkW{}); true {
		d.handle(context.Background(), lforced)
		if d.Counts()["dry_run"] != 1 {
			t.Fatalf("%v", d.Counts())
		}
	}
	w := &fakeLinkW{}
	a := mk(true, w)
	a.handle(context.Background(), lforced)
	if a.Counts()["applied"] != 1 || len(w.calls) != 1 {
		t.Fatalf("the applying start lost the change: %v %v", a.Counts(), w.calls)
	}
}

// A new adoption drops the remembered controller state on disk too, in either
// mode, so the next start does not compare against another adoption's state.
func TestForgettingTheRememberedLinkStateReachesTheDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "link.json")
	mk := func(apply bool) *linkHandler {
		h := lh(apply, &fakeLinkW{})
		h.path = path
		h.load()
		return h
	}
	mk(true).handle(context.Background(), lforced)
	d := mk(false)
	d.mu.Lock()
	d.forgetLocked()
	d.mu.Unlock()
	if h := mk(true); h.prev != nil {
		t.Fatalf("the dropped state came back at the next start: %v", h.prev)
	}
}
