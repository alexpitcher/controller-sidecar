package bridge

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// Issue #3: the real address is reported only after the persona has carried the
// real MAC, under one adoption, for the hold time.
func TestAddressGate(t *testing.T) {
	t0 := time.Unix(100000, 0)
	adoption := "a1"
	var released []bool
	path := filepath.Join(t.TempDir(), "hold.json")
	mk := func() *AddressGate {
		return &AddressGate{Hold: 15 * time.Minute, Placeholder: "192.0.2.9", Path: path,
			Adoption: func() string { return adoption }, OnRelease: func(resumed bool) { released = append(released, resumed) }}
	}
	const mac = "02:00:00:00:00:99"
	g := mk()
	if g.Allow(t0, "") || g.Allow(t0.Add(time.Hour), "") || g.Status() != "never" {
		t.Fatal("a persona that never carries the real MAC keeps the placeholder, however long it runs")
	}
	start := t0.Add(time.Hour)
	if g.Allow(start, mac) || g.Status() != "pending" {
		t.Fatal("the clock starts with the first inform that carries the real MAC")
	}
	if g.Allow(start.Add(14*time.Minute), mac) {
		t.Fatal("held until the hold time has passed")
	}
	if !g.Allow(start.Add(15*time.Minute), "") || g.Status() != "real" || len(released) != 1 || released[0] {
		t.Fatalf("released after the hold time, once: status %s, released %v", g.Status(), released)
	}
	if !g.Allow(start.Add(16*time.Minute), "") || len(released) != 1 {
		t.Fatal("stays released; an inform without the declared MAC (uplink down, stale) does not take it back")
	}

	// forgotten: not adopted reports the placeholder; adopted again: a full hold
	adoption = ""
	if g.Allow(start.Add(17*time.Minute), mac) {
		t.Fatal("a persona that is not adopted reports the placeholder")
	}
	adoption = "a2"
	again := start.Add(18 * time.Minute)
	if g.Allow(again, mac) || g.Allow(again.Add(14*time.Minute), mac) {
		t.Fatal("a new adoption starts a full hold")
	}
	if !g.Allow(again.Add(15*time.Minute), mac) || len(released) != 2 {
		t.Fatal("released a full hold time after the new adoption")
	}
	// another real MAC attached under the same adoption: a full hold again
	other := again.Add(20 * time.Minute)
	if g.Allow(other, "02:00:00:00:00:98") || g.Allow(other.Add(14*time.Minute), "02:00:00:00:00:98") || !g.Allow(other.Add(15*time.Minute), "02:00:00:00:00:98") {
		t.Fatal("another attached MAC starts a full hold")
	}

	if !(*AddressGate)(nil).Allow(t0, "") || !(&AddressGate{Always: true}).Allow(t0, "") {
		t.Fatal("no gate, or always: the real address from the start")
	}
	never := &AddressGate{Never: true}
	if never.Allow(t0.Add(24*time.Hour), mac) || never.Status() != "never" {
		t.Fatal("never: the placeholder for good")
	}
}

// Seen on the home bed (2026-12-10): a restart of the service started the hold
// again, because a restored persona is not yet connected at its first informs.
// The clock must survive a restart, and never be shortened by one.
func TestAddressGateClockSurvivesARestart(t *testing.T) {
	start := time.Unix(200000, 0)
	const mac = "02:00:00:00:00:99"
	adoption := "a1"
	path := filepath.Join(t.TempDir(), "hold.json")
	var released []bool
	mk := func() *AddressGate {
		return &AddressGate{Hold: 15 * time.Minute, Placeholder: "192.0.2.9", Path: path,
			Adoption: func() string { return adoption }, OnRelease: func(resumed bool) { released = append(released, resumed) }}
	}
	if mk().Allow(start, mac) {
		t.Fatal("held at first")
	}

	// restart mid-hold: the restored persona is not yet adopted-and-answering
	// for a moment, then carries on; the time already served counts
	g := mk()
	adoption = ""
	if g.Allow(start.Add(6*time.Minute), mac) {
		t.Fatal("not adopted yet: the placeholder")
	}
	adoption = "a1"
	if g.Allow(start.Add(6*time.Minute+10*time.Second), mac) || g.Allow(start.Add(14*time.Minute+59*time.Second), "") {
		t.Fatal("still held: the hold is not shortened by a restart")
	}
	if !g.Allow(start.Add(15*time.Minute), "") || len(released) != 1 || released[0] {
		t.Fatalf("released 15 minutes after the MAC was first attached, not after the restart: %v", released)
	}

	// restart after the hold ended: the real address at once, even on an
	// inform that does not carry the declared MAC yet
	g = mk()
	if !g.Allow(start.Add(20*time.Minute), "") || g.Status() != "real" || len(released) != 2 || !released[1] {
		t.Fatalf("after a restart past the hold the real address is reported at once: %s %v", g.Status(), released)
	}

	// restart into a new adoption (forgotten while stopped, adopted again): a full hold
	adoption = "a2"
	g = mk()
	at := start.Add(30 * time.Minute)
	if g.Allow(at, "") || g.Allow(at.Add(time.Minute), mac) || g.Allow(at.Add(15*time.Minute), mac) {
		t.Fatal("a new adoption found at start: a full hold from the first inform that carries the MAC")
	}
	if !g.Allow(at.Add(16*time.Minute), mac) {
		t.Fatal("released a full hold later")
	}

	// a saved start in the future (a clock set back) is not trusted
	g = mk()
	if g.Allow(at.Add(-time.Hour), mac) {
		t.Fatal("a saved start later than now must not release")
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
	if got := (&Switch{IP: "10.1.1.2"}).address(now, ""); got != "10.1.1.2" {
		t.Fatalf("no gate: %q", got)
	}
	s := &Switch{IP: "10.1.1.2", Gate: gate()}
	if s.address(now, "") != "192.0.2.9" || s.address(later, "") != "192.0.2.9" {
		t.Fatal("no attached MAC: the placeholder stays")
	}
	if s.address(later, "02:00:00:00:00:99") != "192.0.2.9" || s.address(later.Add(15*time.Minute), "") != "10.1.1.2" {
		t.Fatal("the declared MAC starts the clock; the real address follows after the hold")
	}
	a := &Switch{IP: "10.1.1.2", Gate: gate(), IdentityDevice: true}
	if a.address(now, "") != "192.0.2.9" || a.address(later, "") != "10.1.1.2" {
		t.Fatal("way A: held, then released")
	}
}
