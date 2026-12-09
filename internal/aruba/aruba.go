// Package aruba reads HPE Aruba access points that run ArubaOS 8, in the two
// ways such an AP can run:
//
//   - Instant mode (the AP, or the conductor AP of a cluster, serves its own
//     REST API): InstantReader, connector type "aruba-instant".
//   - Campus mode (the AP is managed by an ArubaOS 8 mobility controller, and
//     the controller is what is read): AOS8Reader, connector type "aruba-aos8".
//
// Both are read-only: GET requests, plus the session login (and, for Instant,
// logout) that the vendor's API requires. Nothing here changes a device.
//
// SOURCES (docs/SOURCES.md, entries 33-38). What each statement in this package
// rests on is named where it is used; in short:
//
//   - Instant: "Aruba Instant 8.7.0.x REST API Guide" (login, logout, the
//     monitoring API /rest/show-cmd, its reply envelope and error codes, the
//     list of show commands it accepts; REST API exists from Instant 8.5.0.0
//     and is off until "allow-rest-api" is configured) and "Aruba Instant 8.x
//     CLI Reference Guide" (the text each show command prints).
//   - Campus: the AOS 8 API pages on developer.arubanetworks.com (login,
//     logout, showcommand and its JSON envelope) and the ArubaOS 8 CLI
//     reference pages for show ap active, show ap bss-table and show ap
//     association (column names and value formats).
//
// NOT VERIFIED: no part of this package has been run against a real AP or
// controller. The fixtures in testdata/aruba are built from the examples in
// those documents (see testdata/PROVENANCE.md). In particular:
//
//   - Instant returns CLI text. Columns are cut at the positions of the dashed
//     ruler under the header, which is how the printed examples are laid out;
//     the documents wrap long lines, so the exact spacing of a real reply has
//     not been seen.
//   - The campus showcommand reply is documented by one example (show vlan
//     status): a JSON object whose table title maps to a list of rows keyed by
//     column name. That the three AP commands used here answer in the same
//     shape is an assumption.
package aruba

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

// Options are what both clients need to reach their API.
type Options struct {
	BaseURL  string // https://host:4343 (http only to loopback, for tests)
	Username string
	Password string
	// CAFile is a PEM trust anchor; PinnedCertSHA256 trusts exactly one
	// certificate by fingerprint (an AP or controller with its factory
	// certificate cannot be verified by name). At most one of the two. TLS
	// verification is never switched off.
	CAFile           string
	PinnedCertSHA256 string
	RootCAs          *x509.CertPool // tests
	Timeout          time.Duration
}

// newHTTP builds the only HTTP client this package uses: read-only transport
// (GET, plus the POSTs sessionPOST admits), no redirects, verified TLS.
func newHTTP(o Options, what string, sessionPOST func(*http.Request) bool) (*http.Client, *url.URL, error) {
	if o.Username == "" || o.Password == "" {
		return nil, nil, fmt.Errorf("%s: username and password required", what)
	}
	u, err := url.Parse(o.BaseURL)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, nil, fmt.Errorf("%s: bad base URL", what)
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return nil, nil, fmt.Errorf("%s: base URL must be https", what)
	}
	if o.PinnedCertSHA256 != "" && (o.CAFile != "" || o.RootCAs != nil) {
		return nil, nil, fmt.Errorf("%s: a pinned certificate and a CA trust anchor are mutually exclusive", what)
	}
	pool := o.RootCAs
	if pool == nil && o.CAFile != "" {
		pem, err := os.ReadFile(o.CAFile)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: read CA file: %w", what, err)
		}
		pool = x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, nil, fmt.Errorf("%s: CA file contains no PEM certificate", what)
		}
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	if o.PinnedCertSHA256 != "" {
		if tlsCfg, err = aoscx.PinnedTLS(o.PinnedCertSHA256, what); err != nil {
			return nil, nil, err
		}
	}
	if o.Timeout <= 0 {
		o.Timeout = 20 * time.Second
	}
	return &http.Client{
		Timeout:   o.Timeout,
		Transport: safety.ReadOnlyTransport(&http.Transport{TLSClientConfig: tlsCfg}, safety.WithSessionPOST(sessionPOST)),
		// a redirect could carry the session id (it travels in the query) to another host
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, &url.URL{Scheme: u.Scheme, Host: u.Host}, nil
}

func isLoopback(h string) bool { return h == "127.0.0.1" || h == "localhost" || h == "::1" }

// scrub removes the request URL from a transport error: both APIs carry the
// session id in the query string.
func scrub(what, op string, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("%s: %s: %w", what, op, err)
}

// ParseChannel splits a channel as ArubaOS prints it into the channel number
// and the channel width in MHz. The suffixes are the ones the ArubaOS 8 CLI
// reference gives under show ap active: "+" or "-" = 40 MHz, "E" = 80 MHz,
// "S" = 160 MHz; a bare number is a 20 MHz channel. A trailing "*" (channel
// chosen because the configured one is unsupported) is dropped. The Instant
// documents print channels the same way ("149E", "36+") without a legend;
// applying the same legend to Instant is an assumption.
// ok is false for anything else ("-", "AM", "36E+149E").
func ParseChannel(s string) (channel, widthMHz int, ok bool) {
	s = strings.TrimSuffix(strings.TrimSpace(s), "*")
	width := 20
	switch {
	case strings.HasSuffix(s, "+"), strings.HasSuffix(s, "-"):
		width, s = 40, s[:len(s)-1]
	case strings.HasSuffix(s, "E"):
		width, s = 80, s[:len(s)-1]
	case strings.HasSuffix(s, "S"):
		width, s = 160, s[:len(s)-1]
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, 0, false
	}
	return n, width, true
}

// modelName turns the AP type both systems print (the bare model number:
// "315", or "315(indoor)" on Instant) into the product name the pairing table
// is keyed by ("AP-315").
func modelName(apType string) string {
	t, _, _ := strings.Cut(strings.TrimSpace(apType), "(")
	t = strings.TrimSpace(t)
	if t == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToUpper(t), "AP-") {
		return t
	}
	return "AP-" + t
}

// leadingInt reads the number at the start of a cell such as "25(good)",
// "-91(good)" or "10.0" (rounded).
func leadingInt(s string) (int, bool) {
	s = strings.TrimSpace(s)
	end := 0
	for end < len(s) && (s[end] == '-' && end == 0 || s[end] == '.' || s[end] >= '0' && s[end] <= '9') {
		end++
	}
	f, err := strconv.ParseFloat(s[:end], 64)
	if err != nil {
		return 0, false
	}
	if f < 0 {
		return int(f - 0.5), true
	}
	return int(f + 0.5), true
}
