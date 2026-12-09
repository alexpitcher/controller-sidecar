package bridge

import (
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// Issue #2: the AP reports the address its source reports now, not the configured one.
func TestAPReportsTheSourcesAddressAndKeepsItWhenStale(t *testing.T) {
	now := time.Unix(10000, 0)
	snap := model.APSnapshot{Health: model.SourceOK, ObservedAt: now,
		Ports: []model.APPort{{Name: "eth0", Up: model.Some(true)}}}
	p := &Peer{SwitchMAC: "02:00:00:00:00:02", APMAC: "02:00:00:00:00:03"}
	p.set(1)
	var calls [][2]bool
	a := &AP{Snapshot: func() model.APSnapshot { return snap }, MaxAge: time.Minute, IP: "192.0.2.20", Peer: p, FollowAddress: true,
		OnAddress: func(first, differs bool) { calls = append(calls, [2]bool{first, differs}) }}
	uplinkIP := func(tel map[string]any) any { return tel["if_table"].([]map[string]any)[0]["ip"] }

	if got := a.Telemetry(now); got.IP != "192.0.2.20" || uplinkIP(got.Extra) != "192.0.2.20" {
		t.Fatalf("no address from the source: the configured one is reported, got %q / %v", got.IP, uplinkIP(got.Extra))
	}
	snap.IP = "10.1.1.7"
	if got := a.Telemetry(now); got.IP != "10.1.1.7" || uplinkIP(got.Extra) != "10.1.1.7" {
		t.Fatalf("the source's address must win over the configured one, got %q / %v", got.IP, uplinkIP(got.Extra))
	}
	snap.IP = "10.1.1.8"
	a.Telemetry(now)
	a.Telemetry(now)
	if len(calls) != 2 || calls[0] != [2]bool{true, true} || calls[1] != [2]bool{false, true} {
		t.Fatalf("OnAddress must fire once per change: %v", calls)
	}
	snap.IP = "10.9.9.9"
	if got := a.Telemetry(now.Add(time.Hour)); got.IP != "10.1.1.8" {
		t.Fatalf("a stale snapshot must neither be believed nor fall back to the configured address, got %q", got.IP)
	}
}

// Issue #3: unless told to follow the source, the AP reports the configured address.
func TestAPKeepsTheConfiguredAddressByDefault(t *testing.T) {
	now := time.Unix(10000, 0)
	snap := model.APSnapshot{Health: model.SourceOK, ObservedAt: now, IP: "10.1.1.7",
		Ports: []model.APPort{{Name: "eth0", Up: model.Some(true)}}}
	p := &Peer{SwitchMAC: "02:00:00:00:00:02", APMAC: "02:00:00:00:00:03"}
	p.set(1)
	called := false
	a := &AP{Snapshot: func() model.APSnapshot { return snap }, MaxAge: time.Minute, IP: "192.0.2.20", Peer: p,
		OnAddress: func(bool, bool) { called = true }}
	got := a.Telemetry(now)
	if got.IP != "192.0.2.20" || got.Extra["if_table"].([]map[string]any)[0]["ip"] != "192.0.2.20" {
		t.Fatalf("the configured address must be reported, got %q / %v", got.IP, got.Extra["if_table"])
	}
	if ip, fromSource := a.Address(); ip != "192.0.2.20" || fromSource || called {
		t.Fatalf("the source's address must not be used: %q %v %v", ip, fromSource, called)
	}
}
