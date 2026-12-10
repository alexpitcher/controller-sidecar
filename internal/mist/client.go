// Package mist is the read-only Mist cloud API adapter.
//
// VERIFIED against the official Mist OpenAPI specification (mistsys/mist_openapi
// 2610.1.0, retrieved 2026-11-13) and Mist's REST overview page:
//   - auth: header "Authorization: Token <apitoken>"; no token in URLs.
//   - GET /api/v1/sites/{site_id}/stats/devices?type=ap&limit=<n>&page=<n>
//     (limit default 100, page default 1).
//   - GET /api/v1/sites/{site_id}/stats/clients?limit=&duration=  (no page
//     parameter in the spec; no per-AP filter: filtering is done here).
//   - 429: "the API Token used for the request reached the 5000 API Calls per
//     hour threshold". Retry-After is NOT documented (honoured if present).
//   - official regional hosts: config.MistHosts.
//
// NOT VERIFIED: pagination response headers (none documented, so a short page
// ends paging); whether stats/clients returns only currently-associated
// clients for a given duration (last_seen is checked here instead of trusted);
// the maximum accepted `limit` on stats/clients.
package mist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

// authRefused is ErrAuth: Mist's own wording, and a connector.ErrAuth to
// callers that know no vendor.
type authRefused struct{}

func (authRefused) Error() string        { return "mist: token rejected (HTTP 401/403)" }
func (authRefused) Is(target error) bool { return target == connector.ErrAuth }

var (
	ErrAuth            error = authRefused{}
	ErrBudgetExhausted       = errors.New("mist: client-side hourly request budget exhausted")
)

// RateLimitedError is returned for HTTP 429. The caller backs off; this
// package never loops on it.
type RateLimitedError struct{ RetryAfter time.Duration }

func (e *RateLimitedError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("mist: HTTP 429 (Retry-After %s)", e.RetryAfter)
	}
	return "mist: HTTP 429 (no Retry-After given)"
}

// MistHourlyLimit is Mist's documented per-token limit.
const MistHourlyLimit = 5000

type Options struct {
	BaseURL string
	Token   string
	SiteID  string
	// HourlyBudget caps requests per rolling hour on this side, below Mist's
	// documented 5000 (default 4000) so another tool sharing the token still
	// has headroom.
	HourlyBudget int
	Timeout      time.Duration
	// RT replaces the base transport (tests). It is still wrapped read-only.
	RT http.RoundTripper
	// AllowLEDWrite is the one AP device ID (a UUID) for which a single
	// narrow PUT shape, the device's `led` setting, may leave the process
	// (owner-approved write path, see write.go). Empty keeps the client
	// strictly read-only.
	AllowLEDWrite string
	// AllowRadioWrite is the one AP device ID (a UUID) for which the radio_config
	// PUT shape in radio.go may leave the process (owner-approved 2026-12-06).
	AllowRadioWrite string
	// AllowAPActions is the one AP device ID (a UUID) for which narrow locate,
	// client-disconnect, and AP-scoped blocked-client wxtag/wxrule requests in
	// ap_actions.go may leave the process.
	AllowAPActions string
	// AllowWLANWrite enables the WLAN shapes in wlan_write.go (owner-approved
	// experiments: hpen-test-* SSIDs). Ids are registered by the
	// writer after it has read the WLAN.
	AllowWLANWrite bool
	// LabWLAN widens the WLAN create shape to any SSID on the one AP (see
	// ValidLabWLANCreateBody). Only for a lab-owned AP the maintainer pinned (AGENTS.md).
	LabWLAN bool
}

type Client struct {
	base   *url.URL
	token  string
	site   string
	http   *http.Client
	budget int

	lab      bool
	wmu      sync.Mutex
	wlanEdit map[string]bool
	wlanDel  map[string]bool
	wxTags   map[string]bool
	wxRules  map[string]bool

	mu    sync.Mutex
	calls []time.Time
	now   func() time.Time
}

func NewClient(o Options) (*Client, error) {
	u, err := url.Parse(o.BaseURL)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, errors.New("mist: bad base URL")
	}
	loop := u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost"
	switch {
	case u.Scheme == "https" && config.MistHostAllowed(u.Hostname()):
	case u.Scheme == "http" && loop: // tests only
	default:
		return nil, errors.New("mist: base URL must be https on an official Mist API host (the token is never sent elsewhere)")
	}
	if o.Token == "" || o.SiteID == "" {
		return nil, errors.New("mist: token and site ID required")
	}
	if o.Timeout <= 0 {
		o.Timeout = 20 * time.Second
	}
	if o.HourlyBudget <= 0 {
		o.HourlyBudget = 4000
	}
	if o.HourlyBudget > MistHourlyLimit {
		return nil, fmt.Errorf("mist: budget %d exceeds Mist's documented %d/hour", o.HourlyBudget, MistHourlyLimit)
	}
	var topts []safety.Option
	var puts, posts, dels []func(*http.Request) bool
	if o.AllowLEDWrite != "" {
		if !deviceIDRe.MatchString(o.AllowLEDWrite) {
			return nil, errors.New("mist: AllowLEDWrite must be a device UUID")
		}
		puts = append(puts, LEDPUTAllowed(o.SiteID, o.AllowLEDWrite))
	}
	if o.AllowRadioWrite != "" {
		if !deviceIDRe.MatchString(o.AllowRadioWrite) {
			return nil, errors.New("mist: AllowRadioWrite must be a device UUID")
		}
		puts = append(puts, RadioPUTAllowed(o.SiteID, o.AllowRadioWrite))
	}
	var cl *Client
	if o.AllowWLANWrite {
		wlanAllowed := func(r *http.Request) bool { return cl != nil && cl.wlanWriteAllowed(o.SiteID)(r) }
		puts = append(puts, wlanAllowed)
		posts = append(posts, wlanAllowed)
		dels = append(dels, wlanAllowed)
	}
	if o.AllowAPActions != "" {
		if !deviceIDRe.MatchString(o.AllowAPActions) {
			return nil, errors.New("mist: AllowAPActions must be a device UUID")
		}
		actAllowed := func(r *http.Request) bool { return cl != nil && cl.apActionsAllowed(o.SiteID, o.AllowAPActions)(r) }
		puts = append(puts, actAllowed)
		posts = append(posts, actAllowed)
		dels = append(dels, actAllowed)
	}
	anyOf := func(fs []func(*http.Request) bool) func(*http.Request) bool {
		return func(r *http.Request) bool {
			for _, f := range fs {
				if f(r) {
					return true
				}
			}
			return false
		}
	}
	if len(posts) > 0 {
		topts = append(topts, safety.WithSessionPOST(anyOf(posts)))
	}
	if len(dels) > 0 {
		topts = append(topts, safety.WithDELETE(anyOf(dels)))
	}
	if len(puts) > 0 {
		topts = append(topts, safety.WithPUT(anyOf(puts)))
	}
	cl = &Client{
		base: &url.URL{Scheme: u.Scheme, Host: u.Host}, token: o.Token, site: o.SiteID, budget: o.HourlyBudget,
		http: &http.Client{
			Timeout:       o.Timeout,
			Transport:     safety.ReadOnlyTransport(o.RT, topts...),
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		now: time.Now,
	}
	cl.lab = o.LabWLAN && o.AllowWLANWrite
	return cl, nil
}

// spend reserves one request from the rolling-hour budget.
func (c *Client) spend() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	cut := now.Add(-time.Hour)
	kept := c.calls[:0]
	for _, t := range c.calls {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	c.calls = kept
	if len(c.calls) >= c.budget {
		return ErrBudgetExhausted
	}
	c.calls = append(c.calls, now)
	return nil
}

// RequestsLastHour reports the budget used (metrics).
func (c *Client) RequestsLastHour() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, cut := 0, c.now().Add(-time.Hour)
	for _, t := range c.calls {
		if t.After(cut) {
			n++
		}
	}
	return n
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	if err := c.spend(); err != nil {
		return err
	}
	u := *c.base
	u.Path = path
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return scrub(err)
	}
	req.Header.Set("Authorization", "Token "+c.token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return scrub(err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		e := &RateLimitedError{}
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
			e.RetryAfter = time.Duration(s) * time.Second
		}
		return e
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ErrAuth
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("mist: GET %s: HTTP %d", pathShape(path), resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return scrub(err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("mist: GET %s: undecodable reply", pathShape(path))
	}
	return nil
}

// scrub drops the request URL from transport errors: it contains the site ID,
// which is an identifier that must not reach logs.
func scrub(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("mist: request failed: %w", err)
}

// pathShape names the endpoint without the site ID.
func pathShape(p string) string { return "/api/v1/sites/{site_id}" + trimSite(p) }

func trimSite(p string) string {
	const pre = "/api/v1/sites/"
	rest := p[len(pre):]
	for i := 0; i < len(rest); i++ {
		if rest[i] == '/' {
			return rest[i:]
		}
	}
	return ""
}

// MaxPages bounds paging so a misbehaving server cannot make us spin (and
// spend budget) forever.
const MaxPages = 20

// GetAPStats lists the site's AP device stats, following page/limit until a
// short page. Returns all APs; the caller selects its own by MAC.
func (c *Client) GetAPStats(ctx context.Context) ([]APStat, error) {
	return getDevicePages[APStat](ctx, c, "ap")
}

// ClientsResult carries the clients and whether the reply may be truncated.
type ClientsResult struct {
	Clients []WirelessClient
	// MaybeTruncated is set when the reply is exactly the requested limit:
	// the spec gives no paging for this endpoint, so clients may be missing.
	MaybeTruncated bool
}

// GetWirelessClients lists wireless client stats for the site. duration is
// Mist's relative window (e.g. "5m"); limit caps the reply.
func (c *Client) GetWirelessClients(ctx context.Context, duration string, limit int) (ClientsResult, error) {
	if limit <= 0 {
		limit = 1000
	}
	var all []WirelessClient
	q := url.Values{"duration": {duration}, "limit": {strconv.Itoa(limit)}}
	if err := c.get(ctx, "/api/v1/sites/"+url.PathEscape(c.site)+"/stats/clients", q, &all); err != nil {
		return ClientsResult{}, err
	}
	return ClientsResult{Clients: all, MaybeTruncated: len(all) >= limit}, nil
}

// BackoffHint lets the poller honour a server-supplied Retry-After.
func (e *RateLimitedError) BackoffHint() time.Duration { return e.RetryAfter }

// GetAny does one GET under the configured site and returns the JSON body
// as is. It exists for `probe-shape`, which prints key names and value types
// only; the caller restricts which paths may be asked for.
func (c *Client) GetAny(ctx context.Context, sitePath string, q url.Values) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := c.get(ctx, "/api/v1/sites/"+url.PathEscape(c.site)+sitePath, q, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}
