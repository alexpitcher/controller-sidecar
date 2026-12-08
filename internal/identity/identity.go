// Package identity creates and validates the virtual identities of synthetic
// UniFi devices. A synthetic device must never reuse a real device's MAC
// (docs/04: separate identity namespace; no MAC spoofing).
package identity

import (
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
