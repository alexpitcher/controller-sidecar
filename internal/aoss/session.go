// Package aoss reads HPE Aruba switches that run ArubaOS-Switch (AOS-S, the
// former ProVision software: 2530, 2540, 2920, 2930, 3810, 5400R) through the
// switch's own REST API. It is a different operating system and a different
// API from AOS-CX (internal/aoscx).
//
// Sources, and what each one supports (docs/SOURCES.md 28-31):
//
// DOCUMENTED by HPE ("Aruba REST API Guide for ArubaOS-Switch 16.09"):
//   - the guide applies to the whole 2530 series, J9773A and J9776A included;
//   - the service is /rest/<version>/ on the web-management port (80, or 443
//     when web-management ssl is on); the REST interface is on by default but
//     answers only while web management is enabled;
//   - login is POST login-sessions with {"userName","password"}; the reply
//     carries "cookie": "sessionId=..." which later requests send as a cookie;
//     logout is DELETE login-sessions; at most five sessions; the idle timeout
//     is 600 s by default (120 to 7200);
//   - an operator may only GET, and from 16.08 not every GET (the VLAN and
//     SNMP-community resources are manager only; none of them is read here);
//   - when no user name is configured on the switch, requests work without a
//     login.
//
// FROM ARUBA'S OWN SAMPLE CODE (aruba/arubaos-switch-api-python, API v4): the
// 201 on login, the 204 on logout, and the resource and field names listed in
// types.go.
//
// NOT VERIFIED on a 2530 by this project: everything else, in particular the
// status an expired session gets (a 401 or 403 triggers one new login here),
// and whether firmware YA/YB.16.x offers TLS 1.2 on its HTTPS port.
//
// The password travels in the login body. Over plain HTTP that is clear text,
// which is the switch's factory default and is refused here unless the
// operator opts in (Options.AllowHTTP).
package aoss

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/safety"
	"github.com/alexpitcher/controller-sidecar/internal/tlspin"
)

// ErrUnauthorized is a request refused again right after a fresh login: the
// login itself works, so the account is not allowed that resource.
var ErrUnauthorized = errors.New("aoss: the switch refused the request after a new login")

// AccessError says which GET the switch refused (401 or 403) even after a new
// login, so an account below manager level shows exactly what it may not read.
// It wraps ErrUnauthorized.
type AccessError struct {
	Path   string
	Status int
}

func (e *AccessError) Error() string {
	return fmt.Sprintf("aoss: GET %s: HTTP %d after a new login: this account may not read that resource", e.Path, e.Status)
}

func (e *AccessError) Unwrap() error { return ErrUnauthorized }

// Options configure a Session.
type Options struct {
	BaseURL string // https://host; http only to loopback or with AllowHTTP
	Version string // explicit, e.g. "v4"; never defaulted
	// Username and Password are both set, or both empty for a switch that has
	// no user configured (the guide: requests then need no login).
	Username string
	Password string
	// CAFile is a PEM trust anchor; PinnedCertSHA256 trusts exactly one
	// certificate instead (the switch's self-signed one). Mutually exclusive.
	CAFile           string
	RootCAs          *x509.CertPool
	PinnedCertSHA256 string
	// AllowHTTP admits a plain-HTTP base URL to a host that is not loopback.
	// The password and everything read then cross the network unencrypted.
	AllowHTTP bool
	Timeout   time.Duration
	// Write, when set, admits the narrow set of write requests in write.go for
	// exactly these ports and this VLAN range. Without it the session can send
	// only GET, the login and the logout.
	Write *WriteScope
}

// Session is the read-only ArubaOS-Switch REST client: it can send GET, the
// login POST and the logout DELETE, and nothing else.
type Session struct {
	base    *url.URL
	version string
	user    string
	pass    string
	http    *http.Client

	mu     sync.Mutex
	cookie string
	logins int

	// write is the transport's own allowlist (nil: read-only); seen records the
	// VLANs each port was read as a member of, so a port can be put back on
	// them (write.go).
	write *WriteScope
	wmu   sync.RWMutex // guards write.Ports
	seen  map[string]map[int]bool
}

var versionRE = regexp.MustCompile(`^v[0-9]+(\.[0-9]+)?$`)

// sessionRequestAllowed admits the two requests that are not GET: the login
// POST and the logout DELETE, on exactly the login-sessions path of this
// version and without a query. Both act on a login session only.
func sessionRequestAllowed(version, method string) func(*http.Request) bool {
	path := "/rest/" + version + "/login-sessions"
	return func(r *http.Request) bool {
		return r.Method == method && r.URL.Path == path && r.URL.RawQuery == ""
	}
}

// NewSession validates the options; nothing is sent until the first request.
func NewSession(o Options) (*Session, error) {
	if !versionRE.MatchString(o.Version) {
		return nil, errors.New("aoss: explicit REST version required (api_version, e.g. v4)")
	}
	if (o.Username == "") != (o.Password == "") {
		return nil, errors.New("aoss: set both the user name and the password, or neither for a switch with no user configured")
	}
	u, err := url.Parse(o.BaseURL)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, errors.New("aoss: bad base URL")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && (o.AllowHTTP || isLoopback(u.Hostname())):
	default:
		return nil, errors.New("aoss: base URL must be https (plain http sends the password in clear text; settings.allow_http: \"true\" accepts that for an isolated lab)")
	}
	if o.PinnedCertSHA256 != "" && (o.CAFile != "" || o.RootCAs != nil) {
		return nil, errors.New("aoss: a pinned certificate and a CA trust anchor are mutually exclusive")
	}
	pool := o.RootCAs
	if pool == nil && o.CAFile != "" {
		pem, err := os.ReadFile(o.CAFile)
		if err != nil {
			return nil, fmt.Errorf("aoss: read CA file: %w", err)
		}
		pool = x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("aoss: CA file contains no PEM certificate")
		}
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	if o.PinnedCertSHA256 != "" {
		if tlsCfg, err = tlspin.Named(o.PinnedCertSHA256, "aoss: switch"); err != nil {
			return nil, err
		}
	}
	if o.Timeout <= 0 {
		o.Timeout = 15 * time.Second
	}
	s := &Session{base: &url.URL{Scheme: u.Scheme, Host: u.Host}, version: o.Version, user: o.Username, pass: o.Password}
	login, logout := sessionRequestAllowed(o.Version, http.MethodPost), sessionRequestAllowed(o.Version, http.MethodDelete)
	tOpts := []safety.Option{safety.WithSessionPOST(login), safety.WithDELETE(logout)}
	if o.Write != nil {
		if o.Username == "" {
			return nil, errors.New("aoss: writes need a login")
		}
		w := *o.Write
		w.Ports = map[string]bool{}
		for p, ok := range o.Write.Ports {
			w.Ports[p] = ok
		}
		s.write, s.seen = &w, map[string]map[int]bool{}
		tOpts = []safety.Option{
			safety.WithSessionPOST(func(r *http.Request) bool { return login(r) || s.writeAllowed(r) }),
			safety.WithDELETE(func(r *http.Request) bool { return logout(r) || s.writeAllowed(r) }),
			safety.WithPUT(s.writeAllowed),
		}
	}
	s.http = &http.Client{
		Timeout:   o.Timeout,
		Transport: safety.ReadOnlyTransport(&http.Transport{TLSClientConfig: tlsCfg}, tOpts...),
		// never follow redirects: one could carry the session to another host
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return s, nil
}

func isLoopback(h string) bool { return h == "127.0.0.1" || h == "localhost" || h == "::1" }

// scrub drops the request URL from a transport error.
func scrub(op string, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("aoss: %s: %w", op, err)
}

// Logins reports how many logins this session has performed.
func (s *Session) Logins() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins
}

func (s *Session) url(path string) string {
	u := *s.base
	raw, query, _ := strings.Cut(path, "?")
	dec, err := url.PathUnescape(raw)
	if err != nil {
		dec = raw
	}
	u.Path = "/rest/" + s.version + "/" + dec
	u.RawPath = "/rest/" + s.version + "/" + raw
	u.RawQuery = query
	return u.String()
}

func (s *Session) login(ctx context.Context) error {
	body, err := json.Marshal(map[string]string{"userName": s.user, "password": s.pass})
	if err != nil {
		return errors.New("aoss: login: cannot encode the credentials")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url("login-sessions"), bytes.NewReader(body))
	if err != nil {
		return scrub("login", err)
	}
	req.Header.Set("content-type", "application/json")
	resp, err := s.http.Do(req)
	if err != nil {
		return scrub("login", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode == http.StatusMethodNotAllowed {
		// seen on a 5406R zl2 (KB.16.11) managed by Aruba Central: the REST
		// server refuses sign-in with 405 and says it is read only
		return fmt.Errorf("aoss: login: HTTP 405: the switch said %q. A switch managed by Aruba Central puts its REST server in read-only mode and accepts no sign-in, so this connector cannot read it until Central management of that switch is suspended (support mode) or removed", replyText(b))
	}
	if resp.StatusCode == http.StatusUnauthorized && strings.Contains(strings.ToLower(string(b)), "configure the manager credentials") {
		// reported by the lab for the same 5406R while it was still in its
		// management system and until it was removed and reloaded: every
		// request, /rest/version included, got this 401
		return fmt.Errorf("aoss: login: HTTP 401: the switch said %q. This is not a wrong password: the switch's REST server refuses every request in this state, which was reported for a switch under an Aruba management system (Aruba Central) until it was removed from it and reloaded. This connector cannot read the switch until then; also check that a manager password is set on the switch", replyText(b))
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("aoss: login: HTTP %d (wrong user or password, web management or the REST interface off, or the switch's five REST sessions are all in use; they expire after the idle timeout, 10 minutes by default)", resp.StatusCode)
	}
	var reply struct {
		Cookie string `json:"cookie"`
	}
	if json.Unmarshal(b, &reply) != nil || !strings.HasPrefix(reply.Cookie, "sessionId=") || len(reply.Cookie) == len("sessionId=") {
		return errors.New("aoss: login: the reply carried no sessionId cookie")
	}
	s.mu.Lock()
	s.cookie = reply.Cookie
	s.logins++
	n := s.logins
	s.mu.Unlock()
	log.Printf("aos-s: logged in to the switch's REST interface (login %d of this run)", n)
	return nil
}

// StatusError is a reply other than 200 to a GET.
type StatusError struct {
	Path   string
	Status int
	// Reply is the switch's own text for a refusal (bounded, one line; "" for a 404).
	Reply string
}

func (e *StatusError) Error() string {
	if e.Reply != "" {
		return fmt.Sprintf("aoss: GET %s: HTTP %d: the switch said %q", e.Path, e.Status, e.Reply)
	}
	return fmt.Sprintf("aoss: GET %s: HTTP %d", e.Path, e.Status)
}

// Get issues GET /rest/<version>/<path>; path segments must already be
// URL-escaped. A 401 or 403 causes exactly one new login and one retry; a
// second refusal is an AccessError naming the path.
func (s *Session) Get(ctx context.Context, path string) ([]byte, error) {
	s.mu.Lock()
	have := s.cookie != ""
	s.mu.Unlock()
	if !have && s.user != "" {
		if err := s.login(ctx); err != nil {
			return nil, err
		}
	}
	body, status, err := s.get(ctx, path)
	if err != nil {
		return nil, err
	}
	p, _, _ := strings.Cut(path, "?")
	refused := func() bool { return status == http.StatusUnauthorized || status == http.StatusForbidden }
	if refused() && s.user != "" {
		// A refusal is either an expired session or a resource this account may
		// not read. The old session is closed first (it may still be alive in
		// the second case), so a refused resource polled for hours never uses up
		// the switch's five sessions.
		_ = s.Close(ctx)
		if err := s.login(ctx); err != nil {
			return nil, err
		}
		if body, status, err = s.get(ctx, path); err != nil {
			return nil, err
		}
	}
	if refused() {
		return nil, &AccessError{Path: p, Status: status}
	}
	if status != http.StatusOK {
		se := &StatusError{Path: p, Status: status}
		if status != http.StatusNotFound {
			se.Reply = replyText(body)
		}
		return nil, se
	}
	return body, nil
}

func (s *Session) get(ctx context.Context, path string) ([]byte, int, error) {
	return s.send(ctx, http.MethodGet, path, nil)
}

func (s *Session) send(ctx context.Context, method, path string, body []byte) ([]byte, int, error) {
	s.mu.Lock()
	cookie := s.cookie
	s.mu.Unlock()
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.url(path), rdr)
	if err != nil {
		return nil, 0, scrub(method, err)
	}
	req.Header.Set("accept", "application/json")
	if body != nil {
		req.Header.Set("content-type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("cookie", cookie)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, 0, scrub(method, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, 0, scrub("read", err)
	}
	return b, resp.StatusCode, nil
}

// getJSON decodes one resource into v.
func (s *Session) getJSON(ctx context.Context, path string, v any) error {
	b, err := s.Get(ctx, path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("aoss: GET %s: the reply is not the expected JSON", path)
	}
	return nil
}

// Close logs out. It is safe to call twice, and a no-op if nobody logged in.
func (s *Session) Close(ctx context.Context) error {
	s.mu.Lock()
	cookie := s.cookie
	s.cookie = ""
	s.mu.Unlock()
	if cookie == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.url("login-sessions"), nil)
	if err != nil {
		return scrub("logout", err)
	}
	req.Header.Set("cookie", cookie)
	resp, err := s.http.Do(req)
	if err != nil {
		return scrub("logout", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("aoss: logout: HTTP %d", resp.StatusCode)
	}
	log.Printf("aos-s: logged out of the switch's REST interface")
	return nil
}
