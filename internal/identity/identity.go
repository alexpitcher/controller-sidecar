// Package identity creates and validates the identities of the synthetic UniFi
// devices (personas).
//
// By default a persona has a virtual identity: a locally administered MAC that
// no real device uses. Since 2026-12-09 (maintainer, docs/10 D-126, issues #1
// and #3) an operator may opt in to a persona presenting the real device's own
// MAC as its identity INSIDE the inform protocol (the inform header and
// payload), so a controller that also sees the real device holds one record
// for it instead of two. That MAC is only ever data in an HTTP request made
// from this host's own interface: no frame is sent with it as a source
// address, no LLDP, no ARP, and the real device's identity is never changed.
package identity

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
)

var ErrNotVirtual = errors.New("identity: MAC is not a locally administered unicast address")

// ValidateVirtualMAC accepts only 6-byte, locally administered (bit 1 set),
// unicast (bit 0 clear) addresses. Real hardware uses universally
// administered MACs, so this rejects any attempt to reuse a vendor OUI.
func ValidateVirtualMAC(s string) error {
	hw, err := net.ParseMAC(s)
	if err != nil {
		return fmt.Errorf("identity: bad MAC %q: %w", s, err)
	}
	if len(hw) != 6 {
		return fmt.Errorf("identity: MAC %q must be 6 bytes", s)
	}
	if hw[0]&0x01 != 0 || hw[0]&0x02 == 0 {
		return fmt.Errorf("%w: %s", ErrNotVirtual, s)
	}
	return nil
}

// Identity modes of a persona (personas.<role>.identity in the config).
const (
	ModeVirtual = "virtual" // a derived, locally administered MAC (the default)
	ModeDevice  = "device"  // the real device's own MAC, in the inform protocol only
)

// ValidateDeviceMAC accepts the MAC of a real device for ModeDevice: 6 bytes,
// unicast, not all zero. A group address can never be a device's own.
func ValidateDeviceMAC(s string) error {
	hw, err := net.ParseMAC(s)
	if err != nil {
		return fmt.Errorf("identity: bad MAC %q: %w", s, err)
	}
	if len(hw) != 6 {
		return fmt.Errorf("identity: MAC %q must be 6 bytes", s)
	}
	if hw[0]&0x01 != 0 || bytes.Equal(hw, make([]byte, 6)) {
		return fmt.Errorf("identity: %s is not a device's unicast MAC", s)
	}
	return nil
}

// DeriveMAC returns a stable locally administered unicast MAC for (seed, role)
// so a restarted sidecar presents the same identity without a state file. The
// seed is operator-supplied and must not be committed. Different roles give
// different MACs. Collisions with an unrelated device on the same L2 are
// astronomically unlikely (40 free bits) but not checked here.
func DeriveMAC(seed, role string) (string, error) {
	if len(seed) < 8 {
		return "", errors.New("identity: seed must be at least 8 characters")
	}
	if role == "" {
		return "", errors.New("identity: role required")
	}
	h := sha256.Sum256([]byte("controller-sidecar/mac/v1\x00" + seed + "\x00" + role))
	mac := net.HardwareAddr(h[:6])
	mac[0] = (mac[0] | 0x02) &^ 0x01
	return mac.String(), nil
}
