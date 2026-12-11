package main

import (
	"log"
	"path/filepath"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/bridge"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/emu"
)

// newAddressGate builds the gate that keeps a persona on a placeholder address
// until its real one cannot make the controller raise an address conflict
// (issue #3, bridge.AddressGate). attaches says whether the configuration makes
// this persona carry the real device's MAC at all; configured is the address
// the configuration gives the persona.
func newAddressGate(cfg *config.Config, e *emu.Emu, role, mac, configured, stateDir string, attaches bool) *bridge.AddressGate {
	mode := cfg.Telemetry.RealAddressMode()
	g := &bridge.AddressGate{
		Always: mode == "always", Never: mode == "never",
		Hold:        cfg.Telemetry.RealAddressHold(),
		Placeholder: bridge.HeldAddress(role, mac),
		Adoption:    func() string { return e.AdoptionID(mac) },
		OnRelease: func(resumed bool) {
			if resumed {
				log.Printf("address: the %s persona reports its real address to UniFi (the hold of %s had ended before this start; the same adoption and attached MAC)", role, cfg.Telemetry.RealAddressHold())
				return
			}
			log.Printf("address: the %s persona now reports its real address to UniFi (the real MAC has been attached to it for %s)", role, cfg.Telemetry.RealAddressHold())
		},
	}
	g.OnRestart = func() {
		log.Printf("address: the %s persona reports a placeholder address again for %s: it was adopted anew, or another real MAC is attached, since its real address was last reported (issue #3)", role, g.Hold)
	}
	// A configured address that is itself a documentation address is what the
	// operator chose as a placeholder: keep it instead of deriving another.
	if config.IsDocumentationIP(configured) {
		g.Placeholder = configured
	}
	if stateDir != "" {
		g.Path = filepath.Join(stateDir, "address-hold-"+role+"-"+strings.ReplaceAll(mac, ":", "")+".json")
	}
	switch {
	case g.Always:
		log.Printf("address: the %s persona reports its real address from the start (telemetry.real_address: always). On a controller that also sees the real device as a client this can raise a \"Device IP Address Conflict\" alarm (issue #3)", role)
	case g.Never:
		log.Printf("address: the %s persona reports a placeholder address (telemetry.real_address: never)", role)
	case attaches && g.SavedHoldEnded(time.Now()):
		// one line per persona: the gate says which case applies at the first
		// inform ("the hold had ended before this start", or a new adoption)
	case attaches:
		log.Printf("address: the %s persona reports a placeholder address until it has been connected, with the real device's MAC attached, for %s; then its real one (issue #3)", role, g.Hold)
	default:
		log.Printf("address: the %s persona reports a placeholder address, and will keep it: UniFi would see the real address on two devices and raise an alarm (issue #3). To show the real address see docs/34-device-identity.md", role)
	}
	return g
}

// startAddress is the address a persona's descriptor starts with: the real one
// only when nothing is held back.
func startAddress(g *bridge.AddressGate, real string) string {
	if g.Always {
		return real
	}
	return g.Placeholder
}

func swIdentityDevice(cfg *config.Config) bool {
	_, ok := cfg.SwitchDeviceMAC()
	return ok
}
