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
