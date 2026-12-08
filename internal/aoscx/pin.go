package aoscx

// Pinned-leaf TLS for switches whose certificate cannot be validated by name.
//
// AOS-CX ships a self-signed certificate (CN "switch,SN=...") with no
// Subject Alternative Names. Go ignores the CN, so ordinary verification can
// never succeed for that certificate, whatever the trust anchor is. Rather than
// ask the maintainer to reissue a certificate on a production switch, the client may
// instead trust exactly ONE certificate, identified by its SHA-256 fingerprint
// (docs/10 D-045).
//
// This is not "verification disabled". Every TLS connection is still
// authenticated: the presented leaf must be byte-for-byte the pinned
// certificate (constant-time hash comparison) and must be inside its validity
// period. Any other certificate, including a CA-signed one for the same name,
// is rejected before a single request, so the password is never sent to it.
// What is dropped is only chain and hostname validation, which are meaningless
// for a pinned self-signed leaf. The check runs in VerifyConnection, which Go
// calls on every handshake including resumed ones.
//
// This file is the ONLY place in this package allowed to set InsecureSkipVerify
// (TestInsecureSkipVerifyOnlyInPin enforces it).

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// NormalizeFingerprint accepts a SHA-256 fingerprint in the forms tools print
// (hex, optionally colon- or space-separated, any case) and returns 64
// lowercase hex characters.
func NormalizeFingerprint(s string) (string, error) {
	s = strings.NewReplacer(":", "", " ", "", "-", "").Replace(strings.TrimSpace(s))
	s = strings.ToLower(s)
	if len(s) != 64 {
		return "", errors.New("pinned certificate fingerprint must be a SHA-256 value (64 hex characters)")
	}
	if _, err := hex.DecodeString(s); err != nil {
		return "", errors.New("pinned certificate fingerprint must be hex")
	}
	return s, nil
}

// pinnedTLSConfig returns a TLS config that accepts only the leaf certificate
// whose SHA-256 fingerprint is fp. now is injectable for tests.
func pinnedTLSConfig(fp string, now func() time.Time) (*tls.Config, error) {
	want, err := NormalizeFingerprint(fp)
	if err != nil {
		return nil, err
	}
	wantRaw, _ := hex.DecodeString(want)
	if now == nil {
		now = time.Now
	}
	return leafTLSConfig(func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return errors.New("aoscx: switch presented no certificate")
		}
		leaf := cs.PeerCertificates[0]
		sum := sha256.Sum256(leaf.Raw)
		if subtle.ConstantTimeCompare(sum[:], wantRaw) != 1 {
			return errors.New("aoscx: switch certificate does not match the pinned fingerprint")
		}
		t := now()
		if t.Before(leaf.NotBefore) || t.After(leaf.NotAfter) {
			return fmt.Errorf("aoscx: pinned switch certificate is outside its validity period")
		}
		return nil
	}), nil
}

// leafTLSConfig is the only place chain and hostname validation are replaced:
// verify runs on every handshake (VerifyConnection) and decides alone.
func leafTLSConfig(verify func(tls.ConnectionState) error) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, //nolint:gosec // replaced by VerifyConnection (exact-leaf pin, or a read-only capture)
		VerifyConnection:   verify,
	}
}

// FetchLeafFingerprint connects to hostport (host:port) and returns the SHA-256
// fingerprint (lowercase hex) and subject of the certificate the switch
// presents, WITHOUT trusting it: nothing but the handshake is sent, no
// credentials, no request. It exists so the setup wizard can show the maintainer the
// fingerprint to confirm before it is pinned (trust on first use, confirmed by
// a person).
func FetchLeafFingerprint(ctx context.Context, hostport string) (fingerprint, subject string, err error) {
	// Capture only: the handshake is made, the presented leaf is recorded, and
	// nothing is sent over the connection.
	var leafRaw []byte
	var subj string
	d := tls.Dialer{Config: leafTLSConfig(func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) > 0 {
			leafRaw, subj = cs.PeerCertificates[0].Raw, cs.PeerCertificates[0].Subject.String()
		}
		return nil
	})}
	conn, err := d.DialContext(ctx, "tcp", hostport)
	if err != nil {
		return "", "", err
	}
	conn.Close()
	if len(leafRaw) == 0 {
		return "", "", errors.New("aoscx: the switch presented no certificate")
	}
	sum := sha256.Sum256(leafRaw)
	return hex.EncodeToString(sum[:]), subj, nil
}

// PinnedTLS is pinnedTLSConfig for another HTTPS peer (the UniFi controller's
// own API): the same exact-leaf SHA-256 pin, with what named in the errors.
func PinnedTLS(fp, what string) (*tls.Config, error) {
	cfg, err := pinnedTLSConfig(fp, nil)
	if err != nil {
		return nil, err
	}
	inner := cfg.VerifyConnection
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if err := inner(cs); err != nil {
			return fmt.Errorf("%s: %s", what, strings.TrimPrefix(err.Error(), "aoscx: switch "))
		}
		return nil
	}
	return cfg, nil
}
