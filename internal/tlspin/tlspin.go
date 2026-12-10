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
// pinned self-signed leaf. The reasoning is docs/10 D-045. Every connector and
// the controller client use this one check.
//
// This file is the ONLY place allowed to set InsecureSkipVerify
// (TestInsecureSkipVerifyOnlyHere enforces it).
package tlspin

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

// What the pin check refuses. Config's errors match these with errors.Is, so a
// caller with its own wording for its peer can tell them apart.
var (
	ErrNoCertificate = errors.New("the device presented no certificate")
	ErrMismatch      = errors.New("the device's certificate does not match the pinned fingerprint")
	ErrValidity      = errors.New("the pinned certificate is outside its validity period")
)

// refusal is one of the errors above, named for a peer.
type refusal struct {
	what string
	kind error
}

func (r *refusal) Error() string { return r.what + ": " + r.kind.Error() }
func (r *refusal) Unwrap() error { return r.kind }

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
	return leafConfig(func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return &refusal{what, ErrNoCertificate}
		}
		leaf := cs.PeerCertificates[0]
		sum := sha256.Sum256(leaf.Raw)
		if subtle.ConstantTimeCompare(sum[:], wantRaw) != 1 {
			return &refusal{what, ErrMismatch}
		}
		if t := now(); t.Before(leaf.NotBefore) || t.After(leaf.NotAfter) {
			return &refusal{what, ErrValidity}
		}
		return nil
	}), nil
}

// leafConfig is the only place chain and name validation are replaced, not
// removed: verify decides alone, on every handshake (VerifyConnection).
func leafConfig(verify func(tls.ConnectionState) error) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, //nolint:gosec // replaced by VerifyConnection (exact-leaf pin, or a read-only capture)
		VerifyConnection:   verify,
	}
}

// Named is Config with the wording the controller client and the ArubaOS
// connectors have always had (it was aoscx.PinnedTLS before issue #7): a
// malformed fingerprint is reported without the peer's name, a refusal as
// "<what>: ...".
func Named(fp, what string) (*tls.Config, error) {
	if _, err := Normalize(fp); err != nil {
		return nil, err
	}
	cfg, err := Config(fp, what, nil)
	if err != nil {
		return nil, err
	}
	inner := cfg.VerifyConnection
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		switch err := inner(cs); {
		case errors.Is(err, ErrNoCertificate):
			return errors.New(what + ": presented no certificate")
		case errors.Is(err, ErrMismatch):
			return errors.New(what + ": certificate does not match the pinned fingerprint")
		case errors.Is(err, ErrValidity):
			// Wording kept exactly as it was in internal/aoscx: the move is not
			// a change of behaviour.
			return errors.New(what + ": aoscx: pinned switch certificate is outside its validity period")
		default:
			return err
		}
	}
	return cfg, nil
}

// FetchLeaf connects to hostport (host:port) and returns the SHA-256
// fingerprint (lowercase hex) and subject of the certificate the peer
// presents, WITHOUT trusting it: nothing but the handshake is sent, no
// credentials, no request. It exists so the setup wizard can show the
// maintainer the fingerprint to confirm before it is pinned (trust on first
// use, confirmed by a person). A peer that presents nothing is ErrNoCertificate.
func FetchLeaf(ctx context.Context, hostport string) (fingerprint, subject string, err error) {
	var leafRaw []byte
	var subj string
	d := tls.Dialer{Config: leafConfig(func(cs tls.ConnectionState) error {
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
		return "", "", ErrNoCertificate
	}
	sum := sha256.Sum256(leafRaw)
	return hex.EncodeToString(sum[:]), subj, nil
}
