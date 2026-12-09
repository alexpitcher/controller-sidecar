package main

import (
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/identity"
)

// personaMAC chooses a persona's identity (docs/10 D-126, docs/34).
//
// Default: a virtual MAC, given as a flag or derived from the seed, and
// required to be locally administered. With personas.<role>.identity: device
// the operator has opted in to the real device's own MAC. Either way the MAC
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
