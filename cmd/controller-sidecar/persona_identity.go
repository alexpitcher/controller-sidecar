package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/identity"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// ackDeviceIdentity is the flag that used to be required for identity: device
// in mode production. The refusal was lifted on 2026-12-11 (docs/10 D-131);
// the flag is still accepted so a unit that carries it keeps starting, and
// does nothing.
const ackDeviceIdentity = "ack-device-identity-in-production"

// personaMAC chooses a persona's MAC once its kind of identity is decided
// (docs/10 D-126, D-131; docs/34).
//
// Virtual: a MAC given as a flag or derived from the seed, required to be
// locally administered. Device: the real device's own MAC. Either way the MAC
// is only data inside the inform protocol: this service opens no raw socket
// and sends no frame, LLDP or ARP with it.
func personaMAC(role, flagName, flagMAC, seedFile, deviceMAC string, device bool) (string, error) {
	if device {
		if flagMAC != "" {
			return "", fmt.Errorf("%s gives a virtual MAC but personas.%s.identity is device: remove one", flagName, role)
		}
		if err := identity.ValidateDeviceMAC(deviceMAC); err != nil {
			return "", err
		}
		return deviceMAC, nil
	}
	mac := flagMAC
	if mac == "" {
		if seedFile == "" {
			return "", fmt.Errorf("give %s, or use -seed-file so the %s persona's virtual MAC can be derived", flagName, role)
		}
		b, err := os.ReadFile(seedFile)
		if err != nil {
			return "", err
		}
		if mac, err = identity.DeriveMAC(strings.TrimSpace(string(b)), role); err != nil {
			return "", err
		}
	}
	if err := identity.ValidateVirtualMAC(mac); err != nil {
		return "", err
	}
	return mac, nil
}

// identityChoice is what was decided for one persona, kept in the state
// directory so that it never changes under an adopted persona: a changed MAC
// is a new device to the controller.
type identityChoice struct {
	Mode string `json:"mode"` // identity.ModeVirtual or identity.ModeDevice
	MAC  string `json:"mac,omitempty"`
	Why  string `json:"why"`
}

func identityChoicePath(stateDir, role string) string {
	return filepath.Join(stateDir, "identity-"+role+".json")
}

func readIdentityChoice(stateDir, role string) (identityChoice, bool) {
	var c identityChoice
	b, err := os.ReadFile(identityChoicePath(stateDir, role))
	if err != nil || json.Unmarshal(b, &c) != nil || (c.Mode != identity.ModeVirtual && c.Mode != identity.ModeDevice) {
		return identityChoice{}, false
	}
	if c.Mode == identity.ModeDevice && identity.ValidateDeviceMAC(c.MAC) != nil {
		return identityChoice{}, false
	}
	return c, true
}

// identityRequest is what resolveIdentity decides from.
type identityRequest struct {
	Role, FlagName, FlagMAC, SeedFile string
	// Configured is personas.<role>.identity ("" or "auto": decide here);
	// ConfiguredMAC the real device's MAC the configuration names, if any.
	Configured, ConfiguredMAC string
	// StateDir is where adoption state lives ("" = none: nothing can be kept).
	StateDir string
	// ReadMAC returns the real device's own MAC when the source knows it
	// (nil or false: not known). Only called for a persona with no choice yet.
	ReadMAC func() (string, bool)
}

// resolveIdentity decides whether a persona is virtual or uses its real
// device's MAC, and returns its MAC (D-131):
//
//   - the configuration says so (identity: virtual or device): that;
//   - a virtual MAC is given as a flag, or there is no state directory: virtual;
//   - a choice was made at an earlier start: the same, for good;
//   - the persona has adoption state under its virtual MAC (an install from
//     before this default): virtual. Nothing changes by itself on an upgrade;
//   - a new install: the real device's MAC when the source knows it, else virtual.
func resolveIdentity(r identityRequest) (mac string, device bool, why string, err error) {
	virtual := func(why string) (string, bool, string, error) {
		m, err := personaMAC(r.Role, r.FlagName, r.FlagMAC, r.SeedFile, "", false)
		return m, false, why, err
	}
	switch r.Configured {
	case identity.ModeDevice:
		m, err := personaMAC(r.Role, r.FlagName, r.FlagMAC, r.SeedFile, r.ConfiguredMAC, true)
		return m, true, "personas." + r.Role + ".identity: device", err
	case identity.ModeVirtual:
		return virtual("personas." + r.Role + ".identity: virtual")
	}
	if r.FlagMAC != "" {
		return virtual(r.FlagName + " gives a virtual MAC")
	}
	if r.StateDir == "" {
		return virtual("no state directory, so a choice could not be kept")
	}
	if c, ok := readIdentityChoice(r.StateDir, r.Role); ok {
		if c.Mode == identity.ModeDevice {
			return c.MAC, true, "chosen at an earlier start (" + c.Why + ")", nil
		}
		return virtual("chosen at an earlier start (" + c.Why + ")")
	}
	// The choice must be kept, or a later start could decide otherwise and
	// change the MAC of an adopted persona. The state directory may not exist
	// yet at a first start (the adoption store creates it later): it is made
	// here, and a choice that cannot be written stops the start.
	keep := func(c identityChoice) error {
		if err := os.MkdirAll(r.StateDir, 0o700); err != nil {
			return fmt.Errorf("the %s persona's identity could not be kept (%v): refusing to start, since a later start could then choose another MAC for an adopted persona", r.Role, err)
		}
		b, err := json.Marshal(c)
		if err == nil {
			err = os.WriteFile(identityChoicePath(r.StateDir, r.Role), b, 0o600)
		}
		if err != nil {
			return fmt.Errorf("the %s persona's identity could not be kept (%v): refusing to start, since a later start could then choose another MAC for an adopted persona", r.Role, err)
		}
		return nil
	}
	vm, _, _, verr := virtual("")
	if verr != nil {
		return "", false, "", verr
	}
	if n, ok := model.NormalizeMAC(vm); ok {
		if _, err := os.Stat(filepath.Join(r.StateDir, strings.ReplaceAll(n, ":", "-")+".json")); err == nil {
			c := identityChoice{Mode: identity.ModeVirtual, Why: "this install adopted the persona under its virtual MAC before the device's own MAC became the default"}
			return vm, false, c.Why, keep(c)
		}
	}
	if r.ReadMAC != nil {
		if m, ok := r.ReadMAC(); ok && identity.ValidateDeviceMAC(m) == nil {
			if n, ok := model.NormalizeMAC(m); ok {
				c := identityChoice{Mode: identity.ModeDevice, MAC: n, Why: "a new install, and the source knows the device's own MAC"}
				return n, true, c.Why, keep(c)
			}
		}
	}
	c := identityChoice{Mode: identity.ModeVirtual, Why: "a new install, but the source does not report the device's own MAC"}
	if err := keep(c); err != nil {
		return "", false, "", err
	}
	return vm, false, c.Why, nil
}

// logIdentity says once at start which identity a persona has.
func logIdentity(role string, device bool, why string) {
	if device {
		log.Printf("identity: the %s persona uses its real device's own MAC, inside the inform protocol to the controller only (nothing is sent on the network with it): %s", role, why)
		return
	}
	log.Printf("identity: the %s persona uses a virtual MAC: %s", role, why)
}

// configuredIdentity maps personas.<role>.identity to what resolveIdentity
// takes: "" for unset or "auto".
func configuredIdentity(v string) string {
	if v == "auto" {
		return ""
	}
	return v
}

// identityLine is what doctor says about one persona's identity; "" when
// nothing is known (the service has not started with a state directory yet).
func identityLine(name, configured, adoptionDir, role string) string {
	const device = "its real device's own MAC (inside the inform protocol only; nothing is sent on the network with it)"
	switch configuredIdentity(configured) {
	case identity.ModeDevice:
		return "the " + name + " persona's identity is " + device + ": personas." + role + ".identity: device"
	case identity.ModeVirtual:
		return "the " + name + " persona's identity is a virtual MAC: personas." + role + ".identity: virtual"
	}
	c, ok := readIdentityChoice(adoptionDir, role)
	if !ok {
		return ""
	}
	if c.Mode == identity.ModeDevice {
		return "the " + name + " persona's identity is " + device + ": " + c.Why
	}
	return "the " + name + " persona's identity is a virtual MAC: " + c.Why + ". To give it the device's own MAC: docs/34-device-identity.md"
}
