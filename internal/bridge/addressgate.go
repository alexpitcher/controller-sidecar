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
// The clock restarts when the persona leaves the connected state, because a
// persona that was forgotten and adopted again has lost what the controller
// attached to it. A controller that merely stops answering does not change
// that state. The clock survives a restart of the service (Path).
type AddressGate struct {
	// Always reports the real address from the start (telemetry.real_address:
	// always); Never keeps the placeholder for good.
	Always, Never bool
	Hold          time.Duration
	Placeholder   string
	// Connected reports whether the controller has adopted the persona and is
	// connected to it. nil = yes.
	Connected func() bool
	// Path, if set, keeps the time the clock started across restarts (0600).
	Path string
	// OnRelease, if set, is called once when the real address is first reported.
	OnRelease func()

	mu       sync.Mutex
	loaded   bool
	since    time.Time
	released bool
	joined   bool
}

type gateFile struct {
	Since time.Time `json:"since"`
}

// Allow reports whether the real address may be reported now. joined says
// whether this inform carries the real MAC as the persona's own.
func (g *AddressGate) Allow(now time.Time, joined bool) bool {
	if g == nil || g.Always {
		return true
	}
	if g.Never {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.loaded {
		g.loaded = true
		if b, err := os.ReadFile(g.Path); g.Path != "" && err == nil {
			var f gateFile
			if json.Unmarshal(b, &f) == nil && !f.Since.After(now) {
				g.since = f.Since
			}
		}
	}
	g.joined = g.joined || joined
	if g.Connected != nil && !g.Connected() {
		// not adopted (again): whatever the controller had attached is gone
		if !g.since.IsZero() || g.released {
			g.since, g.released = time.Time{}, false
			if g.Path != "" {
				os.Remove(g.Path)
			}
		}
		return false
	}
	if g.since.IsZero() {
		if !joined {
			return false
		}
		g.since = now
		if g.Path != "" {
			if b, err := json.Marshal(gateFile{Since: now}); err == nil {
				os.WriteFile(g.Path, b, 0o600)
			}
		}
	}
	if !g.released && now.Sub(g.since) >= g.Hold {
		g.released = true
		if g.OnRelease != nil {
			g.OnRelease()
		}
	}
	return g.released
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
	case g.Never || (!g.joined && g.since.IsZero()):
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
