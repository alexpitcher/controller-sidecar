package aoscx

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// noSANCert builds a self-signed certificate shaped like AOS-CX's own:
// CN "switch,SN=...", no Subject Alternative Names, long validity.
func noSANCert(t *testing.T, notBefore, notAfter time.Time) (tls.Certificate, string, *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "switch,SN=TEST0000", Organization: []string{"Test"}},
		NotBefore:    notBefore, NotAfter: notAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, hex.EncodeToString(sum[:]), leaf
}

// newNoSANSwitch serves the fake switch behind a no-SAN self-signed certificate.
func newNoSANSwitch(t *testing.T, notBefore, notAfter time.Time) (*fakeSwitch, string, *x509.Certificate) {
	t.Helper()
	f := newSwitch(t)
	f.srv.Close() // replace the default test server with one using our certificate
	cert, fp, leaf := noSANCert(t, notBefore, notAfter)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(f.handle))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	f.srv = srv
	return f, fp, leaf
}

func fetchOnce(t *testing.T, s *Session) error {
	t.Helper()
	_, err := s.Get(context.Background(), "system/interfaces")
	return err
}

func validNoSAN(t *testing.T) (*fakeSwitch, string, *x509.Certificate) {
	return newNoSANSwitch(t, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour))
}

// The failure this mode exists for: a no-SAN certificate cannot pass normal
// verification even when it is the explicit trust anchor.
func TestNoSANCertCannotPassNameVerification(t *testing.T) {
	f, _, leaf := validNoSAN(t)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	s, err := NewSession(Options{BaseURL: f.srv.URL, Version: ver, Username: "monitor", Password: "s3cret-pw", RootCAs: pool})
	if err != nil {
		t.Fatal(err)
	}
	if err := fetchOnce(t, s); err == nil {
		t.Fatal("a certificate with no SANs must fail normal verification")
	}
	if f.count("POST ") != 0 {
		t.Fatal("no login may be sent over a failed handshake")
	}
}

func TestPinnedLeafAcceptsMatchingCertificate(t *testing.T) {
	f, fp, _ := validNoSAN(t)
	for name, pin := range map[string]string{
		"plain hex":       fp,
		"upper hex":       strings.ToUpper(fp),
		"colon separated": colonize(fp),
	} {
		s, err := NewSession(Options{BaseURL: f.srv.URL, Version: ver, Username: "monitor", Password: "s3cret-pw", PinnedCertSHA256: pin})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		res, err := s.FetchSwitch(context.Background(), Layout24SR10(), "aoscx-test", time.Now())
		if err != nil {
			t.Fatalf("%s: pinned certificate must be accepted: %v", name, err)
		}
		if len(res.Snapshot.Ports) == 0 {
			t.Fatalf("%s: expected a real fetch over the pinned connection", name)
		}
	}
	if f.count("POST ") == 0 {
		t.Fatal("expected a login over the pinned connection")
	}
}

func TestPinnedLeafRejectsAnyOtherCertificateBeforeSendingPassword(t *testing.T) {
	f, _, _ := validNoSAN(t)
	_, otherFP, _ := noSANCert(t, time.Now().Add(-time.Hour), time.Now().Add(time.Hour)) // a different key
	s, err := NewSession(Options{BaseURL: f.srv.URL, Version: ver, Username: "monitor", Password: "s3cret-pw", PinnedCertSHA256: otherFP})
	if err != nil {
		t.Fatal(err)
	}
	err = fetchOnce(t, s)
	if err == nil {
		t.Fatal("a certificate that does not match the pin must be rejected")
	}
	if strings.Contains(err.Error(), "s3cret-pw") {
		t.Fatal("password leaked into error")
	}
	if len(f.seen) != 0 {
		t.Fatalf("no request of any kind may reach a switch with the wrong certificate: %v", f.seen)
	}
}

func TestPinnedLeafRejectsExpiredAndNotYetValid(t *testing.T) {
	for name, c := range map[string][2]time.Time{
		"expired":   {time.Now().Add(-48 * time.Hour), time.Now().Add(-24 * time.Hour)},
		"not yet":   {time.Now().Add(24 * time.Hour), time.Now().Add(48 * time.Hour)},
		"expired 2": {time.Now().Add(-2 * time.Hour), time.Now().Add(-time.Second)},
	} {
		f, fp, _ := newNoSANSwitch(t, c[0], c[1])
		s, err := NewSession(Options{BaseURL: f.srv.URL, Version: ver, Username: "monitor", Password: "s3cret-pw", PinnedCertSHA256: fp})
		if err != nil {
			t.Fatal(err)
		}
		if err := fetchOnce(t, s); err == nil {
			t.Errorf("%s: pinned certificate outside its validity period must be rejected", name)
		}
		if len(f.seen) != 0 {
			t.Errorf("%s: no request may be sent: %v", name, f.seen)
		}
	}
}

func TestPinOptionRules(t *testing.T) {
	good := strings.Repeat("ab", 32)
	base := Options{BaseURL: "https://h", Version: ver, Username: "u", Password: "p"}
	for name, mut := range map[string]func(*Options){
		"short":         func(o *Options) { o.PinnedCertSHA256 = good[:62] },
		"not hex":       func(o *Options) { o.PinnedCertSHA256 = strings.Repeat("zz", 32) },
		"with CA file":  func(o *Options) { o.PinnedCertSHA256 = good; o.CAFile = "/some.pem" },
		"with RootCAs":  func(o *Options) { o.PinnedCertSHA256 = good; o.RootCAs = x509.NewCertPool() },
		"MD5 length":    func(o *Options) { o.PinnedCertSHA256 = strings.Repeat("ab", 16) },
		"with spaces 1": func(o *Options) { o.PinnedCertSHA256 = good + "00" },
	} {
		o := base
		mut(&o)
		if _, err := NewSession(o); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	o := base
	o.PinnedCertSHA256 = good
	if _, err := NewSession(o); err != nil {
		t.Errorf("valid pin: %v", err)
	}
}

// The pin config must never relax the rest of the TLS posture.
func TestPinnedConfigKeepsTLS12AndHasVerifyConnection(t *testing.T) {
	cfg, err := pinnedTLSConfig(strings.Repeat("cd", 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MinVersion < tls.VersionTLS12 {
		t.Error("TLS 1.2 minimum must be kept")
	}
	if cfg.VerifyConnection == nil {
		t.Error("VerifyConnection is the pin check; it must be set")
	}
	if err := cfg.VerifyConnection(tls.ConnectionState{}); err == nil {
		t.Error("no peer certificate must be an error")
	}
}

// InsecureSkipVerify is allowed in exactly one file, and only next to the pin check.
func TestInsecureSkipVerifyOnlyInPin(t *testing.T) {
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
		case e.Name() == "pin.go":
			if !has || !strings.Contains(string(src), "VerifyConnection") || !strings.Contains(string(src), "ConstantTimeCompare") {
				t.Error("pin.go must pair InsecureSkipVerify with a constant-time VerifyConnection pin check")
			}
			if strings.Count(string(src), "InsecureSkipVerify: true") != 1 {
				t.Error("pin.go must set InsecureSkipVerify exactly once")
			}
		case has:
			t.Errorf("%s mentions InsecureSkipVerify; only pin.go may", e.Name())
		}
	}
}

func colonize(h string) string {
	var parts []string
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, strings.ToUpper(h[i:i+2]))
	}
	return strings.Join(parts, ":")
}

func TestFetchLeafFingerprintMatchesThePresentedCertificate(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	fp, subj, err := FetchLeafFingerprint(context.Background(), srv.Listener.Addr().String())
	if err != nil || subj == "" {
		t.Fatal(fp, subj, err)
	}
	sum := sha256.Sum256(srv.Certificate().Raw)
	if fp != hex.EncodeToString(sum[:]) {
		t.Fatalf("fingerprint %s", fp)
	}
}
