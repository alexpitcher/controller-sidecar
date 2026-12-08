package identity

import (
	"errors"
	"testing"
)

func TestValidateVirtualMAC(t *testing.T) {
	for mac, ok := range map[string]bool{
		"02:00:00:00:00:01": true,
		"0a:11:22:33:44:55": true,
		"00:11:22:33:44:55": false, // universally administered (a real vendor OUI shape)
		"03:00:00:00:00:01": false, // multicast
		"01:00:5e:00:00:01": false,
		"zz":                false,
		"02:00:00:00:00":    false,
	} {
		err := ValidateVirtualMAC(mac)
		if (err == nil) != ok {
			t.Errorf("%s: err=%v want ok=%v", mac, err, ok)
		}
	}
	if err := ValidateVirtualMAC("00:11:22:33:44:55"); !errors.Is(err, ErrNotVirtual) {
		t.Errorf("want ErrNotVirtual, got %v", err)
	}
}

func TestDeriveMACStableDistinctAndVirtual(t *testing.T) {
	a1, _ := DeriveMAC("an-example-seed", "switch")
	a2, _ := DeriveMAC("an-example-seed", "switch")
	b, _ := DeriveMAC("an-example-seed", "ap")
	c, _ := DeriveMAC("another-seed-xx", "switch")
	if a1 != a2 {
		t.Error("derivation must be stable")
	}
	if a1 == b || a1 == c {
		t.Error("role and seed must change the MAC")
	}
	for _, m := range []string{a1, b, c} {
		if err := ValidateVirtualMAC(m); err != nil {
			t.Errorf("derived %s invalid: %v", m, err)
		}
	}
	if _, err := DeriveMAC("short", "x"); err == nil {
		t.Error("short seed must be rejected")
	}
	if _, err := DeriveMAC("long-enough-seed", ""); err == nil {
		t.Error("empty role must be rejected")
	}
}
