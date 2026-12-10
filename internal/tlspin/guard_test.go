package tlspin

import (
	"crypto/tls"
	"os"
	"strings"
	"testing"
)

// InsecureSkipVerify is allowed in exactly one file, and only next to the pin check.
func TestInsecureSkipVerifyOnlyHere(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		src, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		has := strings.Contains(string(src), "InsecureSkipVerify")
		switch {
		case e.Name() == "tlspin.go":
			if !has || !strings.Contains(string(src), "VerifyConnection") || !strings.Contains(string(src), "ConstantTimeCompare") {
				t.Error("tlspin.go must pair InsecureSkipVerify with a constant-time VerifyConnection pin check")
			}
			if strings.Count(string(src), "InsecureSkipVerify: true") != 1 {
				t.Error("tlspin.go must set InsecureSkipVerify exactly once")
			}
		case has:
			t.Errorf("%s mentions InsecureSkipVerify; only tlspin.go may", e.Name())
		}
	}
}

// Named words each refusal for its peer exactly as before the move out of
// internal/aoscx.
func TestNamedWordsTheRefusals(t *testing.T) {
	cfg, err := Named(strings.Repeat("cd", 32), "controller API")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MinVersion < tls.VersionTLS12 {
		t.Error("TLS 1.2 minimum must be kept")
	}
	err = cfg.VerifyConnection(tls.ConnectionState{})
	if err == nil || err.Error() != "controller API: presented no certificate" {
		t.Fatalf("no certificate: %v", err)
	}
	if _, err := Named("zz", "x"); err == nil || strings.HasPrefix(err.Error(), "x") {
		t.Errorf("a malformed fingerprint must be refused, without the peer's name: %v", err)
	}
}
