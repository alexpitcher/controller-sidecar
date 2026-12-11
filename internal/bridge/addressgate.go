package bridge

import (
	"encoding/json"
	"net"
	"os"
	"sync"
	"time"
)

// AddressGate decides whether a persona may report its device's real address
// (issue #3). A controller that holds a separate client record for the real
// device raises CLIENT_IP_CONFLICT when a persona reports that device's
// address. The record goes only once the controller has attached the real MAC
// to the persona (the persona's identity is that MAC, or the persona declares
// it as a second interface), and then not at once: about five minutes on a
// production 11.1.61 controller (docs/11, 2026-12-09, two observations).
//
// The service cannot see the controller's client list, so the gate goes by
// time: the real address is reported once the persona has been connected, with
// the real MAC attached ("joined"), for Hold. Until then, and for a persona
// that never attaches the real MAC, Placeholder is reported.
//
// The clock belongs to one adoption of the persona and one attached MAC. It
// restarts only when the persona is adopted anew (Adoption returns another id:
// a forgotten and re-adopted persona has lost what the controller attached to
// it) or when another real MAC is attached. It survives a restart of the
// service (Path): a restart mid-hold keeps the time already served, and one
// after the hold ended reports the real address at once. A persona that is
// not adopted reports the placeholder, and that alone does not touch the clock
// (after a restart a restored persona is briefly not yet connected: resetting
// then made every restart start the hold again, seen on the home bed
// 2026-12-10). A hold is never shortened: a saved start in the future, or one
// for another adoption or MAC, is not used.
type AddressGate struct {
	// Always reports the real address from the start (telemetry.real_address:
	// always); Never keeps the placeholder for good.
	Always, Never bool
	Hold          time.Duration
	Placeholder   string
	// Adoption identifies the persona's current adoption ("" = not adopted),
	// e.g. emu.AdoptionID. nil = one adoption for the life of the gate.
	Adoption func() string
	// Path, if set, keeps the clock across restarts (0600).
	Path string
	// OnRelease, if set, is called when the real address is first reported in
	// this process; resumed is true when the hold had already ended before
	// this process started.
	OnRelease func(resumed bool)
	// OnRestart, if set, is called when a clock that was running or had ended
	// is started again because the adoption or the attached MAC is another one.
	OnRestart func()

	mu       sync.Mutex
	loaded   bool
	st       gateFile
	released bool
	joined   bool
}

// attachedIdentity is what a persona whose identity is the real device's MAC
// passes as "attached": the MAC itself is in the persona's identity, and a
// change of it is a new adoption.
const attachedIdentity = "identity"

type gateFile struct {
	Since    time.Time `json:"since"`
	Adoption string    `json:"adoption,omitempty"`
	Attached string    `json:"attached,omitempty"`
}

// Allow reports whether the real address may be reported now. attached names
// the real MAC this inform carries as the persona's own ("" = none): the
// declared MAC, or any fixed word when the persona's identity is that MAC.
func (g *AddressGate) Allow(now time.Time, attached string) bool {
	if g == nil || g.Always {
		return true
	}
	if g.Never {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	fromDisk := false
	if !g.loaded {
		g.loaded = true
		if b, err := os.ReadFile(g.Path); g.Path != "" && err == nil {
			var f gateFile
			if json.Unmarshal(b, &f) == nil && !f.Since.IsZero() && !f.Since.After(now) {
				g.st, fromDisk = f, true
			}
		}
	}
	g.joined = g.joined || attached != ""
	adoption := "-"
	if g.Adoption != nil {
		if adoption = g.Adoption(); adoption == "" {
			return false // not adopted: the placeholder; the clock is left alone
		}
	}
	if !g.st.Since.IsZero() && (g.st.Adoption != adoption || (attached != "" && g.st.Attached != attached)) {
		// another adoption, or another MAC: what the controller had attached is gone
		g.st, g.released, fromDisk = gateFile{}, false, false
		if g.Path != "" {
			os.Remove(g.Path)
		}
		if g.OnRestart != nil {
			g.OnRestart()
		}
	}
	if g.st.Since.IsZero() {
		if attached == "" {
			return false
		}
		g.st = gateFile{Since: now, Adoption: adoption, Attached: attached}
		if g.Path != "" {
			if b, err := json.Marshal(g.st); err == nil {
				os.WriteFile(g.Path, b, 0o600)
			}
		}
	}
	if !g.released && now.Sub(g.st.Since) >= g.Hold {
		g.released = true
		if g.OnRelease != nil {
			g.OnRelease(fromDisk)
		}
	}
	return g.released
}

// SavedHoldEnded reports whether the clock kept at Path says the hold had
// already ended at now. For the start-up log only: whether that clock still
// applies (the same adoption and MAC) is decided at the first inform.
func (g *AddressGate) SavedHoldEnded(now time.Time) bool {
	if g == nil || g.Path == "" {
		return false
	}
	b, err := os.ReadFile(g.Path)
	if err != nil {
		return false
	}
	var f gateFile
	return json.Unmarshal(b, &f) == nil && !f.Since.IsZero() && !f.Since.After(now) && now.Sub(f.Since) >= g.Hold
}

// Status is "real" (the real address is reported), "pending" (held, and the
// clock is running or can start) or "never" (held, and nothing this persona
// sends attaches the real MAC, so it will stay held). For metrics and doctor.
func (g *AddressGate) Status() string {
	if g == nil || g.Always {
		return "real"
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case g.released:
		return "real"
	case g.Never || (!g.joined && g.st.Since.IsZero()):
		return "never"
	}
	return "pending"
}

// HeldAddress is the placeholder a persona reports while its real address is
// held: a documentation address (RFC 5737) no device can have, different for
// the switch (192.0.2.0/24), the access point (198.51.100.0/24) and a
// hypervisor persona (203.0.113.0/24, which has no real address), with the
// last octet taken from the persona's MAC so two installs on one controller
// seldom share one.
func HeldAddress(role, mac string) string {
	last := byte(1)
	if hw, err := net.ParseMAC(mac); err == nil && len(hw) == 6 {
		last = 1 + (hw[4]^hw[5])%254
	}
	ip := net.IPv4(192, 0, 2, last)
	if role == "ap" {
		ip = net.IPv4(198, 51, 100, last)
	}
	if role == "hypervisor" {
		ip = net.IPv4(203, 0, 113, last)
	}
	return ip.String()
}
