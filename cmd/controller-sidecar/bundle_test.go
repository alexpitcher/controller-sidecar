package main

import (
	"strings"
	"testing"
)

func TestRedactMasksMACsAndSecrets(t *testing.T) {
	in := `port aa:bb:cc:dd:ee:ff password: hunter2 token=abcdefghijklmnop Authorization: Bearer abcdefghijklmnopqrstuv intent: APPLIED poe`
	got := redact(in)
	for _, bad := range []string{"bb:cc:dd:ee:ff", "hunter2", "abcdefghijklmnop"} {
		if strings.Contains(got, bad) {
			t.Fatalf("%q leaked in %q", bad, got)
		}
	}
	if !strings.Contains(got, "intent: APPLIED poe") {
		t.Fatalf("lost the useful text: %q", got)
	}
}

// The bundle says addresses are masked: a site address is, and versions and the
// service's own loopback endpoint are left readable.
func TestRedactMasksAddressesButNotVersions(t *testing.T) {
	got := redact("controller 192.0.2.50:8080 ok; UniFi Network 11.1.61; REST v10.17; health http://127.0.0.1:9109/healthz")
	if strings.Contains(got, "192.0.2.50") {
		t.Fatalf("address leaked: %q", got)
	}
	for _, keep := range []string{"11.1.61", "v10.17", "127.0.0.1:9109"} {
		if !strings.Contains(got, keep) {
			t.Fatalf("lost %q: %q", keep, got)
		}
	}
}
