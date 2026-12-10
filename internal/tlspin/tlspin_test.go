package tlspin

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func get(t *testing.T, srv *httptest.Server, fp string, now func() time.Time) error {
	t.Helper()
	cfg, err := Config(fp, "test-device", now)
	if err != nil {
		t.Fatal(err)
	}
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}}
	resp, err := c.Get(srv.URL)
	if err == nil {
		resp.Body.Close()
	}
	return err
}

func fingerprint(c *x509.Certificate) string {
	s := sha256.Sum256(c.Raw)
	return hex.EncodeToString(s[:])
}

func TestOnlyThePinnedCertificateIsAccepted(t *testing.T) {
	a := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer a.Close()
	fp := fingerprint(a.Certificate())

	if err := get(t, a, fp, nil); err != nil {
		t.Fatalf("the pinned certificate must be accepted: %v", err)
	}
	// the forms tools print it in
	if err := get(t, a, strings.ToUpper(fp[:2])+":"+fp[2:], nil); err != nil {
		t.Fatalf("a colon-separated upper-case fingerprint must be accepted: %v", err)
	}
	other := strings.Repeat("0", 64)
	if err := get(t, a, other, nil); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("a different fingerprint must be refused, got %v", err)
	}
	past := func() time.Time { return a.Certificate().NotBefore.Add(-time.Hour) }
	if err := get(t, a, fp, past); err == nil || !strings.Contains(err.Error(), "validity") {
		t.Fatalf("a certificate outside its validity period must be refused, got %v", err)
	}
}

func TestBadFingerprintsAreRefusedBeforeAnyConnection(t *testing.T) {
	for _, fp := range []string{"", "abcd", strings.Repeat("z", 64)} {
		if _, err := Config(fp, "test-device", nil); err == nil {
			t.Errorf("fingerprint %q must be refused", fp)
		}
	}
}
