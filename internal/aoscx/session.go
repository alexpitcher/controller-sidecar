package aoscx

// Session is the read-only AOS-CX REST client.
//
// VERIFIED against the HPE AOS-CX developer docs (fetched 2026-11-13):
//   - login is POST /rest/<ver>/login?username=<u>&password=<p> with header
//     "x-use-csrf-token: true" and an empty body; the reply sets cookie "id"
//     and header "X-Csrf-Token"; later requests send both (cookie id=<..>,
//     header x-csrf-token). Logout is POST /rest/<ver>/logout.
//   - sessions: at most 6 concurrent per user per switch (v10.05+), 20 minute
//     idle timeout, 8 hour hard limit.
//   - interface names in URLs are path-escaped ("1/1/4" -> "1%2F1%2F4").
//   - depth=N expands nested URIs into bodies (depth 2 on a collection).
//
// NOT VERIFIED (documented where used): that a read-only (non-administrator)
// account can use REST (the intro page says the REST user must be in the
// administrators group); the exact response envelope of GET
// /system/interfaces?depth=2 (assumed {name: body} by analogy with the
// documented VLAN depth=2 example); per-port PoE sub-resource response shape.
//
// The password goes in a query string (that is the documented form), so no
// error produced here may contain a URL: see scrub.

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

var (
	// ErrDepthNotHonoured: GET ...?depth=2 returned URIs rather than bodies.
	ErrDepthNotHonoured = errors.New("aoscx: collection returned URIs; depth=2 not honoured")
	ErrUnauthorized     = errors.New("aoscx: HTTP 401 after re-login")
)

// Options configure a Session.
type Options struct {
	BaseURL  string // https://host (http only to loopback, for tests)
	Version  string // explicit, e.g. "v10.18"; never defaulted
	Username string
	Password string
	// CAFile is a PEM trust anchor for the switch certificate. RootCAs (tests)
	// takes precedence. TLS verification is never disabled.
	CAFile  string
	RootCAs *x509.CertPool
	// PinnedCertSHA256 trusts exactly one certificate by its SHA-256
	// fingerprint instead of a trust anchor, for the switch's self-signed
	// certificate that has no SANs (see pin.go). Mutually exclusive with
	// CAFile and RootCAs.
	PinnedCertSHA256 string

	Timeout time.Duration

	// AllowWrites admits the narrow set of PATCH requests in WritePATCHAllowed
	// (per-port admin/description and PoE admin_disable) through the transport.
	// Without it the session cannot send anything but GET and login/logout.
	// The policy (which ports) lives in internal/writeguard; this is the
	// last line of defence at the transport.
	AllowWrites bool
	// Scope is what writes may touch; the zero value is HomeScope (the narrow
	// production allowlist). A wider scope is only for a serial-pinned lab-owned switch.
	Scope *Scope

	now func() time.Time // tests only
}

type Session struct {
	base    *url.URL
	version string
	user    string
	pass    string
	http    *http.Client

	mu     sync.Mutex
	cookie string
	csrf   string
	logins int
	ledger string // see ledger.go; "" = off
	// trunks remembers writable reads of ports for the one admitted PUT shape
	// (trunkput.go); nil on a read-only session.
	trunks *trunkGuard
}

// SessionPOSTAllowed is the ONLY non-GET request the read-only transport
// admits: POST /rest/<version>/login or /logout, empty body, and for login
// exactly the username and password query parameters.
func SessionPOSTAllowed(version string) func(*http.Request) bool {
	login, logout := "/rest/"+version+"/login", "/rest/"+version+"/logout"
	return func(r *http.Request) bool {
		if r.Method != http.MethodPost || (r.Body != nil && r.Body != http.NoBody) {
			return false
		}
		switch r.URL.Path {
		case login:
			q := r.URL.Query()
			return len(q) == 2 && q.Has("username") && q.Has("password")
		case logout:
			return r.URL.RawQuery == ""
		}
		return false
	}
}

func NewSession(o Options) (*Session, error) {
	if o.Version == "" || o.Version == "discover" || !strings.HasPrefix(o.Version, "v") {
		return nil, errors.New("aoscx: explicit REST version required (e.g. v10.18); discovery is not implemented")
	}
	if o.Username == "" || o.Password == "" {
		return nil, errors.New("aoscx: username and password required")
	}
	u, err := url.Parse(o.BaseURL)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("aoscx: bad base URL")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return nil, errors.New("aoscx: base URL must be https")
	}
	if o.PinnedCertSHA256 != "" && (o.CAFile != "" || o.RootCAs != nil) {
		return nil, errors.New("aoscx: a pinned certificate and a CA trust anchor are mutually exclusive")
	}
	pool := o.RootCAs
	if pool == nil && o.CAFile != "" {
		pem, err := os.ReadFile(o.CAFile)
		if err != nil {
			return nil, fmt.Errorf("aoscx: read CA file: %w", err)
		}
		pool = x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("aoscx: CA file contains no PEM certificate")
		}
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	if o.PinnedCertSHA256 != "" {
		var err error
		if tlsCfg, err = pinnedTLSConfig(o.PinnedCertSHA256, o.now); err != nil {
			return nil, err
		}
	}
	tr := &http.Transport{TLSClientConfig: tlsCfg}
	if o.Timeout <= 0 {
		o.Timeout = 15 * time.Second
	}
	sessionPOST := SessionPOSTAllowed(o.Version)
	sc := HomeScope()
	if o.Scope != nil {
		sc = *o.Scope
	}
	if o.AllowWrites {
		vc := VLANCreateAllowedIn(o.Version, sc)
		base := sessionPOST
		sessionPOST = func(r *http.Request) bool { return base(r) || vc(r) }
	}
	var tg *trunkGuard
	tOpts := []safety.Option{safety.WithSessionPOST(sessionPOST)}
	if o.AllowWrites {
		tOpts = append(tOpts, safety.WithDELETE(VLANDeleteAllowedIn(o.Version, sc)))
		ifacePatch, portPatch := WritePATCHAllowedIn(o.Version, sc), PortVLANPATCHAllowedIn(o.Version, sc)
		tOpts = append(tOpts, safety.WithPATCH(func(r *http.Request) bool { return ifacePatch(r) || portPatch(r) }))
		tg = newTrunkGuard(o.now)
		tOpts = append(tOpts, safety.WithPUT(TrunkPUTAllowedIn(o.Version, sc, tg)))
	}
	return &Session{trunks: tg,
		base: &url.URL{Scheme: u.Scheme, Host: u.Host}, version: o.Version, user: o.Username, pass: o.Password,
		http: &http.Client{
			Timeout:   o.Timeout,
			Transport: safety.ReadOnlyTransport(tr, tOpts...),
			// never follow redirects: a redirect could carry the session or
			// the login query to another host
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func isLoopback(h string) bool { return h == "127.0.0.1" || h == "localhost" || h == "::1" }

// scrub removes the request URL (which may hold the password) from transport
// errors. *url.Error is what net/http wraps every failure in.
func scrub(op string, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("aoscx: %s: %w", op, err)
}

// Logins reports how many logins this session has performed (tests, metrics).
func (s *Session) Logins() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins
}

func (s *Session) login(ctx context.Context) error {
	u := *s.base
	u.Path = "/rest/" + s.version + "/login"
	q := url.Values{"username": {s.user}, "password": {s.pass}}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), http.NoBody)
	if err != nil {
		return scrub("login", err)
	}
	req.Header.Set("x-use-csrf-token", "true")
	req.Header.Set("accept", "*/*")
	resp, err := s.http.Do(req)
	if err != nil {
		return scrub("login", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized {
			return errors.New("aoscx: login: HTTP 401 (wrong user or password, OR the switch's limit of REST sessions per user is used up, e.g. after the service was killed without logging out; on the switch run `https-server session close all`, or wait for the idle sessions to expire)")
		}
		return fmt.Errorf("aoscx: login: HTTP %d", resp.StatusCode)
	}
	var id string
	for _, c := range resp.Cookies() {
		if c.Name == "id" {
			id = c.Value
		}
	}
	csrf := resp.Header.Get("X-Csrf-Token")
	if id == "" || csrf == "" {
		return errors.New("aoscx: login: reply lacked the id cookie or X-Csrf-Token")
	}
	s.mu.Lock()
	s.cookie, s.csrf = id, csrf
	s.logins++
	s.mu.Unlock()
	s.ledgerAdd(id, csrf)
	return nil
}

// Get issues GET /rest/<version>/<path> where path is already URL-escaped
// (interface names as 1%2F1%2F1) and may carry a query string. A 401 triggers
// exactly one re-login and retry (idle timeout is 20 minutes).
func (s *Session) Get(ctx context.Context, path string) ([]byte, error) {
	s.mu.Lock()
	have := s.cookie != ""
	s.mu.Unlock()
	if !have {
		if err := s.login(ctx); err != nil {
			return nil, err
		}
	}
	body, status, err := s.get(ctx, path)
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnauthorized {
		if err := s.login(ctx); err != nil {
			return nil, err
		}
		if body, status, err = s.get(ctx, path); err != nil {
			return nil, err
		}
		if status == http.StatusUnauthorized {
			return nil, ErrUnauthorized
		}
	}
	if status != http.StatusOK {
		return nil, &StatusError{Path: pathOnly(path), Status: status}
	}
	return body, nil
}

// StatusError is a non-200 reply (404 is meaningful, e.g. a port with no PoE).
type StatusError struct {
	Path   string
	Status int
}

func (e *StatusError) Error() string { return fmt.Sprintf("aoscx: GET %s: HTTP %d", e.Path, e.Status) }

func pathOnly(p string) string { p, _, _ = strings.Cut(p, "?"); return p }

func (s *Session) get(ctx context.Context, path string) ([]byte, int, error) {
	return s.do(ctx, http.MethodGet, path, nil)
}

func (s *Session) do(ctx context.Context, method, path string, body []byte) ([]byte, int, error) {
	s.mu.Lock()
	cookie, csrf := s.cookie, s.csrf
	s.mu.Unlock()
	raw, query, _ := strings.Cut(path, "?")
	dec, err := url.PathUnescape(raw)
	if err != nil {
		return nil, 0, fmt.Errorf("aoscx: bad path")
	}
	u := *s.base
	u.Path = "/rest/" + s.version + "/" + dec
	u.RawPath = "/rest/" + s.version + "/" + raw // keep %2F in interface names
	u.RawQuery = query
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rdr)
	if err != nil {
		return nil, 0, scrub(method, err)
	}
	if body != nil {
		req.Header.Set("content-type", "application/json")
	}
	req.Header.Set("accept", "application/json")
	req.Header.Set("x-csrf-token", csrf)
	req.AddCookie(&http.Cookie{Name: "id", Value: cookie})
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, 0, scrub(method, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, 0, scrub("read", err)
	}
	return b, resp.StatusCode, nil
}

// Close logs out (best effort) so the switch's per-user session slots (max 6)
// are not leaked across restarts. A logout the switch refuses is an error: the
// slot may still be taken. A successful one is logged, so a stop can be seen to
// have freed it.
func (s *Session) Close(ctx context.Context) error {
	s.mu.Lock()
	cookie, csrf := s.cookie, s.csrf
	s.cookie, s.csrf = "", ""
	s.mu.Unlock()
	if cookie == "" {
		return nil
	}
	defer s.ledgerRemove(cookie)
	u := *s.base
	u.Path = "/rest/" + s.version + "/logout"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), http.NoBody)
	if err != nil {
		return scrub("logout", err)
	}
	req.Header.Set("x-csrf-token", csrf)
	req.AddCookie(&http.Cookie{Name: "id", Value: cookie})
	resp, err := s.http.Do(req)
	if err != nil {
		return scrub("logout", err)
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("aoscx: logout refused: HTTP %d", resp.StatusCode)
	}
	log.Printf("aos-cx: logged out of the switch")
	return nil
}

// Version returns the REST version the session talks (for building references).
func (s *Session) Version() string { return s.version }
