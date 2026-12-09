package main

import (
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/identity"
)

const ackDeviceIdentity = "ack-device-identity-in-production"

// personaMAC chooses a persona's identity (docs/10 D-126, docs/34).
//
// Default: a virtual MAC, given as a flag or derived from the seed, and
// required to be locally administered. With personas.<role>.identity: device
// the operator has opted in to the real device's own MAC. Either way the MAC
// is only data inside the inform protocol: this service opens no raw socket
// and sends no frame, LLDP or ARP with it.
//
// In mode production it is refused unless the operator also passes
// -ack-device-identity-in-production: the guard stays until the maintainer
// lifts it, and the flag exists for his own approved test (docs/34).
func personaMAC(role, flagName, flagMAC, seedFile, deviceMAC string, device, production, ack bool) (string, error) {
	if device {
		if production && !ack {
			return "", fmt.Errorf("personas.%s.identity: device is refused in mode production: it is an experiment still being tested (docs/34-device-identity.md). For a test the maintainer approved, add -%s", role, ackDeviceIdentity)
		}
		if production {
			log.Printf("WARNING: EXPERIMENT ON A PRODUCTION CONTROLLER (-%s): the %s persona presents its real device's MAC. To undo: remove personas.%s.identity and the flag, restart, and forget this record in the controller (docs/34)", ackDeviceIdentity, role, role)
		}
		if flagMAC != "" {
			return "", fmt.Errorf("%s gives a virtual MAC but personas.%s.identity is device: remove one", flagName, role)
		}
		if err := identity.ValidateDeviceMAC(deviceMAC); err != nil {
			return "", err
		}
		log.Printf("identity: the %s persona uses the real device's MAC (personas.%s.identity: device); the controller treats this as a different device from the one with the virtual MAC", role, role)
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
