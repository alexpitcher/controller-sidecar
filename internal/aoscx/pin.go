package aoscx

// Pinned-leaf TLS for switches whose certificate cannot be validated by name
// (docs/10 D-045). The check itself lives in internal/tlspin, which every
// connector shares; this file only words its refusals for an AOS-CX switch.
// No file in this package may switch TLS verification off
// (TestNoFileSwitchesVerificationOff).

import (
	"context"
	"crypto/tls"
	"errors"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/tlspin"
)

// NormalizeFingerprint accepts a SHA-256 fingerprint in the forms tools print
// (hex, optionally colon- or space-separated, any case) and returns 64
// lowercase hex characters.
func NormalizeFingerprint(s string) (string, error) { return tlspin.Normalize(s) }

// pinnedTLSConfig returns a TLS config that accepts only the leaf certificate
// whose SHA-256 fingerprint is fp. now is injectable for tests.
func pinnedTLSConfig(fp string, now func() time.Time) (*tls.Config, error) {
	if _, err := tlspin.Normalize(fp); err != nil {
		return nil, err
	}
	cfg, err := tlspin.Config(fp, "aoscx", now)
	if err != nil {
		return nil, err
	}
	inner := cfg.VerifyConnection
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		switch err := inner(cs); {
		case errors.Is(err, tlspin.ErrNoCertificate):
			return errors.New("aoscx: switch presented no certificate")
		case errors.Is(err, tlspin.ErrMismatch):
			return errors.New("aoscx: switch certificate does not match the pinned fingerprint")
		case errors.Is(err, tlspin.ErrValidity):
			return errors.New("aoscx: pinned switch certificate is outside its validity period")
		default:
			return err
		}
	}
	return cfg, nil
}

// FetchLeafFingerprint connects to hostport (host:port) and returns the SHA-256
// fingerprint (lowercase hex) and subject of the certificate the switch
// presents, WITHOUT trusting it: nothing but the handshake is sent, no
// credentials, no request. It exists so the setup wizard can show the maintainer the
// fingerprint to confirm before it is pinned (trust on first use, confirmed by
// a person).
func FetchLeafFingerprint(ctx context.Context, hostport string) (fingerprint, subject string, err error) {
	fingerprint, subject, err = tlspin.FetchLeaf(ctx, hostport)
	if errors.Is(err, tlspin.ErrNoCertificate) {
		return "", "", errors.New("aoscx: the switch presented no certificate")
	}
	return fingerprint, subject, err
}
