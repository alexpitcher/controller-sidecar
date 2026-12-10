// Package tlspin builds a TLS configuration that trusts exactly one
// certificate, identified by its SHA-256 fingerprint. It belongs to no vendor,
// so that a connector needing a pin does not import another connector
// (issue #7).
//
// Many network devices present a self-signed certificate that cannot be
// verified by name. Pinning is not "verification disabled": on every
// handshake, resumed ones included, the presented leaf must be byte for byte
// the pinned certificate (constant-time hash comparison) and inside its
// validity period, or the connection is refused before any request is sent.
// What is dropped is chain and hostname validation, which mean nothing for a
// pinned self-signed leaf. The reasoning is docs/10 D-045; the same check
// exists in internal/aoscx/pin.go, which predates this package.
package tlspin

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

// Normalize accepts a SHA-256 fingerprint in the forms tools print (hex,
// optionally separated by colons, spaces or hyphens, any case) and returns 64
// lowercase hex characters.
func Normalize(s string) (string, error) {
	s = strings.ToLower(strings.NewReplacer(":", "", " ", "", "-", "").Replace(strings.TrimSpace(s)))
	if len(s) != 64 {
		return "", errors.New("pinned certificate fingerprint must be a SHA-256 value (64 hex characters)")
	}
	if _, err := hex.DecodeString(s); err != nil {
		return "", errors.New("pinned certificate fingerprint must be hex")
	}
	return s, nil
}

// Config returns a TLS configuration that accepts only the leaf certificate
// whose SHA-256 fingerprint is fp. what names the peer in errors
// ("nokia-beacon"). now is for tests; nil means time.Now.
func Config(fp, what string, now func() time.Time) (*tls.Config, error) {
	want, err := Normalize(fp)
	if err != nil {
		return nil, errors.New(what + ": " + err.Error())
	}
	wantRaw, _ := hex.DecodeString(want)
	if now == nil {
		now = time.Now
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		// Chain and name validation are replaced, not removed: VerifyConnection
		// below decides alone, on every handshake.
		InsecureSkipVerify: true, //nolint:gosec
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New(what + ": the device presented no certificate")
			}
			leaf := cs.PeerCertificates[0]
			sum := sha256.Sum256(leaf.Raw)
			if subtle.ConstantTimeCompare(sum[:], wantRaw) != 1 {
				return errors.New(what + ": the device's certificate does not match the pinned fingerprint")
			}
			if t := now(); t.Before(leaf.NotBefore) || t.After(leaf.NotAfter) {
				return errors.New(what + ": the pinned certificate is outside its validity period")
			}
			return nil
		},
	}, nil
}
