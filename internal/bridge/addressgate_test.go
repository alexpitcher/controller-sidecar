package bridge

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// Issue #3: the real address is reported only after the persona has been
// connected with the real MAC attached for the hold time.
func TestAddressGate(t *testing.T) {
	t0 := time.Unix(100000, 0)
	connected := true
	released := 0
	path := filepath.Join(t.TempDir(), "hold.json")
	mk := func() *AddressGate {
		return &AddressGate{Hold: 15 * time.Minute, Placeholder: "192.0.2.9", Path: path,
			Connected: func() bool { return connected }, OnRelease: func() { released++ }}
	}
	g := mk()
	if g.Allow(t0, false) || g.Allow(t0.Add(time.Hour), false) || g.Status() != "never" {
		t.Fatal("a persona that never carries the real MAC keeps the placeholder, however long it runs")
	}
	if g.Allow(t0.Add(time.Hour), true) || g.Status() != "pending" {
		t.Fatal("the clock starts with the first inform that carries the real MAC")
	}
	start := t0.Add(time.Hour)
	if g.Allow(start.Add(14*time.Minute), true) {
		t.Fatal("held until the hold time has passed")
	}
	// a restart of the service keeps the clock
	g = mk()
	if g.Allow(start.Add(14*time.Minute+30*time.Second), false) {
		t.Fatal("still held after a restart")
	}
	if !g.Allow(start.Add(15*time.Minute), false) || g.Status() != "real" || released != 1 {
		t.Fatalf("released after the hold time, once: status %s, released %d", g.Status(), released)
	}
	if !g.Allow(start.Add(16*time.Minute), false) || released != 1 {
		t.Fatal("stays released; an inform without the declared MAC (uplink down, stale) does not take it back")
	}
	// forgotten and adopted again: the controller lost what it had attached
	connected = false
	if g.Allow(start.Add(17*time.Minute), true) {
		t.Fatal("a persona that is not connected reports the placeholder")
	}
	connected = true
	if g.Allow(start.Add(18*time.Minute), true) || g.Allow(start.Add(32*time.Minute), true) {
		t.Fatal("the clock starts again after a re-adoption")
	}
	if !g.Allow(start.Add(33*time.Minute), true) || released != 2 {
		t.Fatal("released again a full hold time after the re-adoption")
	}

	if !(*AddressGate)(nil).Allow(t0, false) || !(&AddressGate{Always: true}).Allow(t0, false) {
		t.Fatal("no gate, or always: the real address from the start")
	}
	never := &AddressGate{Never: true}
	if never.Allow(t0.Add(24*time.Hour), true) || never.Status() != "never" {
		t.Fatal("never: the placeholder for good")
	}
}

func TestHeldAddressIsADocumentationAddressPerRole(t *testing.T) {
	sw, ap := HeldAddress("switch", "02:00:00:aa:00:07"), HeldAddress("ap", "02:00:00:aa:00:07")
	if sw != "192.0.2.8" || ap != "198.51.100.8" {
		t.Fatalf("%s %s", sw, ap)
	}
	if HeldAddress("switch", "02:00:00:aa:ff:01") != "192.0.2.1" || HeldAddress("switch", "nonsense") != "192.0.2.1" {
		t.Fatal("the last octet is never 0 or 255")
	}
}

// What reaches the controller: the placeholder in both places the address is
// sent, then the real one, for the switch and for the access point.
func TestPersonasReportThePlaceholderUntilTheGateOpens(t *testing.T) {
	now := time.Unix(100000, 0)
	later := now.Add(16 * time.Minute)
	gate := func() *AddressGate { return &AddressGate{Hold: 15 * time.Minute, Placeholder: "192.0.2.9"} }

	// access point, declared MAC (way B)
	p := &Peer{SwitchMAC: "02:00:00:00:00:02", APMAC: "02:00:00:00:00:03"}
	p.set(1)
	snap := model.APSnapshot{Health: model.SourceOK, ObservedAt: now, IP: "10.1.1.7",
		Ports: []model.APPort{{Name: "eth0", Up: model.Some(true)}}}
	a := &AP{Snapshot: func() model.APSnapshot { return snap }, MaxAge: time.Hour, IP: "10.1.1.5", Peer: p,
		FollowAddress: true, DeviceMAC: "02:00:00:00:00:99", Gate: gate()}
	got := a.Telemetry(now)
	if got.IP != "192.0.2.9" || got.Extra["if_table"].([]map[string]any)[0]["ip"] != "192.0.2.9" {
		t.Fatalf("held: %q %v", got.IP, got.Extra["if_table"])
	}
	if ip, fromSource := a.Address(); ip != "192.0.2.9" || fromSource {
		t.Fatalf("Address while held: %q %v", ip, fromSource)
	}
	got = a.Telemetry(later)
	if got.IP != "10.1.1.7" || got.Extra["if_table"].([]map[string]any)[0]["ip"] != "10.1.1.7" {
		t.Fatalf("released: %q %v", got.IP, got.Extra["if_table"])
	}

	// access point with nothing that attaches the real MAC: never
	b := &AP{Snapshot: func() model.APSnapshot { return snap }, MaxAge: time.Hour, IP: "10.1.1.5", Peer: p, Gate: gate()}
	b.Telemetry(now)
	if got := b.Telemetry(later.Add(24 * time.Hour)); got.IP != "192.0.2.9" {
		t.Fatalf("no attached MAC: the placeholder stays, got %q", got.IP)
	}

	// access point whose identity is the real MAC (way A)
	c := &AP{Snapshot: func() model.APSnapshot { return snap }, MaxAge: time.Hour, IP: "10.1.1.5", Gate: gate(), IdentityDevice: true}
	if got := c.Telemetry(now); got.IP != "192.0.2.9" {
		t.Fatalf("way A is held at first too, got %q", got.IP)
	}
	if got := c.Telemetry(later); got.IP != "10.1.1.5" {
		t.Fatalf("way A released: %q", got.IP)
	}
}

func TestSwitchAddressFollowsTheGate(t *testing.T) {
	now := time.Unix(100000, 0)
	later := now.Add(16 * time.Minute)
	gate := func() *AddressGate { return &AddressGate{Hold: 15 * time.Minute, Placeholder: "192.0.2.9"} }
	if got := (&Switch{IP: "10.1.1.2"}).address(now, false); got != "10.1.1.2" {
		t.Fatalf("no gate: %q", got)
	}
	s := &Switch{IP: "10.1.1.2", Gate: gate()}
	if s.address(now, false) != "192.0.2.9" || s.address(later, false) != "192.0.2.9" {
		t.Fatal("no attached MAC: the placeholder stays")
	}
	if s.address(later, true) != "192.0.2.9" || s.address(later.Add(15*time.Minute), false) != "10.1.1.2" {
		t.Fatal("the declared MAC starts the clock; the real address follows after the hold")
	}
	a := &Switch{IP: "10.1.1.2", Gate: gate(), IdentityDevice: true}
	if a.address(now, false) != "192.0.2.9" || a.address(later, false) != "10.1.1.2" {
		t.Fatal("way A: held, then released")
	}
}
