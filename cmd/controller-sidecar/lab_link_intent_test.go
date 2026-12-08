package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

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
