package tlspin

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"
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

// Named words each refusal for the peer it is given and names no vendor: the
// AOS-CX wording lives only in internal/aoscx/pin.go.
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
	raw := []byte("not a real certificate; only its hash and dates are read")
	sum := sha256.Sum256(raw)
	expired := &x509.Certificate{Raw: raw, NotBefore: time.Unix(0, 0), NotAfter: time.Unix(1, 0)}
	other := &x509.Certificate{Raw: []byte("another"), NotAfter: time.Now().Add(time.Hour)}
	cfg, err = Named(hex.EncodeToString(sum[:]), "controller API")
	if err != nil {
		t.Fatal(err)
	}
	for want, cs := range map[string]tls.ConnectionState{
		"controller API: pinned certificate is outside its validity period": {PeerCertificates: []*x509.Certificate{expired}},
		"controller API: certificate does not match the pinned fingerprint": {PeerCertificates: []*x509.Certificate{other}},
	} {
		err := cfg.VerifyConnection(cs)
		if err == nil || err.Error() != want {
			t.Errorf("got %v, want %q", err, want)
		}
		if err != nil && (strings.Contains(err.Error(), "aoscx") || strings.Contains(err.Error(), "switch")) {
			t.Errorf("%q names a vendor or a kind of device the peer may not be", err)
		}
	}
	if _, err := Named("zz", "x"); err == nil || strings.HasPrefix(err.Error(), "x") {
		t.Errorf("a malformed fingerprint must be refused, without the peer's name: %v", err)
	}
}
