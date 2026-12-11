// Package central reads devices managed by HPE Aruba Networking Central,
// through Central's own REST API. It speaks both generations of the product,
// whose credentials are not interchangeable (docs/37-aruba-central.md):
//
//   - Classic Central: the "API gateway" (/monitoring/v1, /monitoring/v2), an
//     access token renewed with a single-use refresh token, a daily call quota
//     per account.
//   - New Central: /network-monitoring/v1, a token from HPE GreenLake by
//     client credentials, no refresh token, a per-second limit.
//
// Connector types: "central-ap" (APReader) and "central-switch" (SwitchReader).
// Reads are GET requests plus the documented token request; the transport
// refuses everything else. Writers for one access point's own (device-scope)
// profiles in new Central are in write.go, behind internal/writeguard.
//
// SOURCES: docs/SOURCES.md entries 59 to 66, all HPE's public developer
// documentation, read on 2026-12-11. What each statement rests on is named
// where it is used.
//
// NOT VERIFIED: no part of this package has been run against Aruba Central.
// The fake in centraltest is built from the reply shapes HPE documents; field
// names, value formats and units are HPE's reference, not observation. Where
// HPE gives no unit or sign for a number, the value is used only inside the
// range in which its meaning is unambiguous and is otherwise left unavailable
// (see ap_classic.go).
package central

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

// API names the generation of Central a client speaks.
type API string

const (
	APIClassic API = "classic"
	APINew     API = "new"
)

// The token endpoints HPE documents for new Central.
const (
	GreenLakeSSOTokenURL = "https://sso.common.cloud.hpe.com/as/token.oauth2"
	glpTokenURLPrefix    = "https://global.api.greenlake.hpe.com/authorization/v2/oauth2/"
)

// Limits HPE documents, and this connector's defaults under them (docs/37).
const (
	// ClassicDailyLimit is the default daily call quota of a Classic Central
	// account, shared by every application and token of the account.
	ClassicDailyLimit = 5000
	defaultDaily      = 1500
	defaultReserve    = 500
	defaultHourly     = 1200
	defaultGap        = 250 * time.Millisecond
	maxPages          = 10
	pageSize          = 1000
)

type authRefused struct{ what string }

func (e authRefused) Error() string      { return "central: " + e.what }
func (authRefused) Is(target error) bool { return target == connector.ErrAuth }

var (
	// ErrBudgetExhausted: this side's own request budget, or the account's
	// reserve, is used up. Nothing was sent.
	ErrBudgetExhausted = errors.New("central: request budget exhausted")
	// ErrNotFound: Central has no such device or object (HTTP 404).
	ErrNotFound = errors.New("Central does not know it (HTTP 404)")
)

// RateLimitedError is HTTP 429. The caller backs off; this package never
// retries it.
type RateLimitedError struct{ RetryAfter time.Duration }

func (e *RateLimitedError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("central: HTTP 429 (Retry-After %s)", e.RetryAfter)
	}
	return "central: HTTP 429 (rate limit)"
}

// StatusError is any other refusal by Central. The reply body is not kept: it
// may quote what was sent.
type StatusError struct {
	Op   string
	Code int
}

func (e *StatusError) Error() string { return fmt.Sprintf("central: %s: HTTP %d", e.Op, e.Code) }

// Options are what a client needs. Every secret arrives as a string already
// read from its file; the client keeps none of them anywhere but memory and,
// for Classic Central, the token state file.
type Options struct {
	API     API
	BaseURL string // https://<cluster host>; http only to loopback (tests)

	ClientID     string
	ClientSecret string

	// New Central: TokenURL is where the client-credentials token is asked for
	// (GreenLakeSSOTokenURL when empty; anything else must be loopback);
	// GLPWorkspaceID selects the GreenLake platform endpoint instead.
	TokenURL       string
	GLPWorkspaceID string

	// Classic Central: RefreshToken is the seed (the refresh token of a token
	// made in the web interface); TokenStateFile is where each rotated pair is
	// kept (0600, in the service's state directory).
	RefreshToken   string
	TokenStateFile string

	// DailyBudget and DailyReserve apply to Classic Central, HourlyBudget to
	// new Central (docs/37); zero selects the default.
	DailyBudget  int
	DailyReserve int
	HourlyBudget int
	// MinGap is the least time between two requests (250 ms when zero).
	MinGap  time.Duration
	Timeout time.Duration

	// Write, when set, is the one device whose own profiles may be written
	// (new Central only, see write.go). Nil keeps the client read-only.
	Write *WriteScope

	RT  http.RoundTripper // tests; still wrapped read-only
	Now func() time.Time  // tests
}

// Client is one account's API access. It is safe for concurrent use; an AP
// reader and a switch reader of the same account may share one.
type Client struct {
	api      API
	base     *url.URL
	http     *http.Client
	tokens   tokenSource
	now      func() time.Time
	gap      time.Duration
	daily    int
	reserve  int
	hourly   int
	write    *WriteScope
	tokenURL string

	mu        sync.Mutex
	last      time.Time
	day       string // UTC date the daily counters belong to
	dayCalls  int
	remaining int // the account's X-RateLimit-Remaining-Day; -1 unknown
	calls     []time.Time
	reported  time.Time // when the budget was last logged
}

var (
	hostOK      = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*\.central\.arubanetworks\.com(\.cn)?$`)
	workspaceOK = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)
	serialOK    = regexp.MustCompile(`^[A-Za-z0-9]{6,32}$`)
)

func isLoopback(h string) bool { return h == "127.0.0.1" || h == "localhost" || h == "::1" }

// NewClient checks the options and builds a client. It contacts nothing.
func NewClient(o Options) (*Client, error) {
	if o.API != APIClassic && o.API != APINew {
		return nil, errors.New(`central: settings.api must be "classic" or "new" (docs/37: the two Centrals take different credentials)`)
	}
	u, err := url.Parse(o.BaseURL)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, errors.New("central: bad base URL")
	}
	loop := isLoopback(u.Hostname())
	h := strings.ToLower(u.Hostname())
	switch {
	case u.Scheme == "https" && hostOK.MatchString(h):
	case u.Scheme == "http" && loop: // tests only
	default:
		return nil, errors.New("central: base URL must be https on a host under central.arubanetworks.com (a token is never sent elsewhere)")
	}
	if !loop {
		// each generation has its own hosts (docs/37); a credential sent to the other is refused
		isNew := strings.Contains(h, ".api.central.")
		if o.API == APINew && !isNew {
			return nil, errors.New("central: settings.api is new, but the base URL is not a <cluster>.api.central.arubanetworks.com host")
		}
		if o.API == APIClassic && isNew {
			return nil, errors.New("central: settings.api is classic, but the base URL is a new Central host")
		}
	}
	if o.ClientID == "" || o.ClientSecret == "" {
		return nil, errors.New("central: client id and client secret required")
	}
	if o.Timeout <= 0 {
		o.Timeout = 30 * time.Second
	}
	c := &Client{api: o.API, base: &url.URL{Scheme: u.Scheme, Host: u.Host}, now: o.Now, gap: o.MinGap,
		daily: o.DailyBudget, reserve: o.DailyReserve, hourly: o.HourlyBudget, remaining: -1, write: o.Write}
	if c.now == nil {
		c.now = time.Now
	}
	if c.gap == 0 {
		c.gap = defaultGap
	}
	if c.daily <= 0 {
		c.daily = defaultDaily
	}
	if c.daily > ClassicDailyLimit {
		return nil, fmt.Errorf("central: daily budget %d exceeds the account's documented default quota of %d", c.daily, ClassicDailyLimit)
	}
	if c.reserve <= 0 {
		c.reserve = defaultReserve
	}
	if c.hourly <= 0 {
		c.hourly = defaultHourly
	}
	switch o.API {
	case APINew:
		c.tokenURL = o.TokenURL
		if c.tokenURL == "" {
			c.tokenURL = GreenLakeSSOTokenURL
			if o.GLPWorkspaceID != "" {
				if !workspaceOK.MatchString(o.GLPWorkspaceID) {
					return nil, errors.New("central: glp_workspace_id is not a GreenLake workspace id")
				}
				c.tokenURL = glpTokenURLPrefix + o.GLPWorkspaceID + "/token"
			}
		} else if tu, err := url.Parse(c.tokenURL); err != nil || tu.Scheme != "http" || !isLoopback(tu.Hostname()) {
			return nil, errors.New("central: a token URL other than HPE's can only be a loopback address (tests)")
		}
		if o.Write != nil {
			w := *o.Write // the caller's value is not kept: the scope cannot be widened later
			if err := w.check(); err != nil {
				return nil, err
			}
			w.host = c.base.Host
			c.write = &w
		}
		c.tokens = &clientCredentials{c: c, id: o.ClientID, secret: o.ClientSecret}
	case APIClassic:
		if o.Write != nil {
			return nil, errors.New("central: writes are built for new Central only (docs/37)")
		}
		if o.RefreshToken == "" || o.TokenStateFile == "" {
			return nil, errors.New("central: Classic Central needs settings.refresh_token_ref and settings.token_state_file")
		}
		st, err := openTokenStore(o.TokenStateFile, o.RefreshToken)
		if err != nil {
			return nil, err
		}
		c.tokens = &refreshing{c: c, st: st, id: o.ClientID, secret: o.ClientSecret}
	}
	opts := []safety.Option{safety.WithSessionPOST(c.postAllowed)}
	if c.write != nil {
		opts = append(opts, safety.WithDELETE(c.write.allowed))
	}
	c.http = &http.Client{
		Timeout:   o.Timeout,
		Transport: safety.ReadOnlyTransport(o.RT, opts...),
		// a redirect could carry the token, or the refresh request's query, to another host
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return c, nil
}

// API reports which generation of Central the client speaks.
func (c *Client) API() API { return c.api }

// postAllowed admits the one token request of the client's generation and,
// for a client with a write scope, that scope's profile requests. Every other
// POST is refused before it leaves the process.
func (c *Client) postAllowed(r *http.Request) bool {
	switch c.api {
	case APINew:
		if r.URL.Scheme+"://"+r.URL.Host+r.URL.Path == c.tokenURL && r.URL.RawQuery == "" {
			return true
		}
		return c.write != nil && c.write.allowed(r)
	case APIClassic:
		q := r.URL.Query()
		return r.URL.Host == c.base.Host && r.URL.Path == "/oauth2/token" && q.Get("grant_type") == "refresh_token" && len(q) == 4
	}
	return false
}

// scrub removes the request URL from a transport error: the Classic refresh
// request carries the client secret and the refresh token in its query, and
// url.Error prints the URL.
func scrub(op string, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("central: %s: %w", op, err)
}

// spend reserves one request from the budget and waits out the gap since the
// previous one.
func (c *Client) spend(ctx context.Context) error {
	c.mu.Lock()
	now := c.now()
	switch c.api {
	case APIClassic:
		if d := now.UTC().Format("2006-01-02"); d != c.day { // the quota resets at midnight GMT
			c.day, c.dayCalls, c.remaining = d, 0, -1
		}
		if c.dayCalls >= c.daily {
			n := c.dayCalls
			c.mu.Unlock()
			return fmt.Errorf("%w: %d requests today, the daily budget of this connector (it resets at midnight GMT)", ErrBudgetExhausted, n)
		}
		if c.remaining >= 0 && c.remaining < c.reserve {
			left := c.remaining
			c.mu.Unlock()
			return fmt.Errorf("%w: the Central account has %d calls left today, below the reserve of %d kept for its other users", ErrBudgetExhausted, left, c.reserve)
		}
		c.dayCalls++
	case APINew:
		cut := now.Add(-time.Hour)
		kept := c.calls[:0]
		for _, t := range c.calls {
			if t.After(cut) {
				kept = append(kept, t)
			}
		}
		c.calls = kept
		if len(c.calls) >= c.hourly {
			n := len(c.calls)
			c.mu.Unlock()
			return fmt.Errorf("%w: %d requests in the last hour, the hourly budget of this connector", ErrBudgetExhausted, n)
		}
		c.calls = append(c.calls, now)
	}
	// every ten minutes, say how much of the budget is used: the count is what
	// an operator sharing the account needs, and it names nothing
	if c.reported.IsZero() {
		c.reported = now
	} else if now.Sub(c.reported) >= 10*time.Minute {
		c.reported = now
		if c.api == APIClassic {
			log.Printf("central: %d request(s) today of this connector's daily budget of %d; the account has %d left today (-1: not reported)", c.dayCalls, c.daily, c.remaining)
		} else {
			log.Printf("central: %d request(s) in the last hour of this connector's hourly budget of %d", len(c.calls), c.hourly)
		}
	}
	wait := time.Duration(0)
	if c.gap > 0 && !c.last.IsZero() {
		if w := c.gap - time.Since(c.last); w > 0 {
			wait = w
		}
	}
	c.last = time.Now().Add(wait)
	c.mu.Unlock()
	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	return nil
}

// Requests reports how much of the budget is used: today's calls (Classic) or
// the last hour's (new), and the account's remaining daily calls as Central
// last reported them (-1 when it has not).
func (c *Client) Requests() (used, accountRemaining int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.api == APIClassic {
		return c.dayCalls, c.remaining
	}
	n, cut := 0, c.now().Add(-time.Hour)
	for _, t := range c.calls {
		if t.After(cut) {
			n++
		}
	}
	return n, -1
}

func (c *Client) noteHeaders(h http.Header) {
	if c.api != APIClassic {
		return
	}
	if v := h.Get("X-RateLimit-Remaining-Day"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 {
			c.mu.Lock()
			c.remaining = n
			c.mu.Unlock()
		}
	}
}

// get performs one GET and decodes the JSON reply into out. op names the
// request in errors ("AP details"): a path would carry a serial number.
func (c *Client) get(ctx context.Context, op, path string, q url.Values, out any) error {
	body, err := c.do(ctx, op, http.MethodGet, path, q, nil)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		// never quote a reply: say only where it differs from the documented
		// shape (a documented key name and two JSON type names, never a value)
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) {
			where := "its top level"
			if te.Field != "" {
				where = strconv.Quote(te.Field)
			}
			return fmt.Errorf("central: %s: the reply (%d bytes) is not the documented JSON: %s is a JSON %s where the documentation gives a %s", op, len(body), where, te.Value, te.Type.Kind())
		}
		return fmt.Errorf("central: %s: the reply (%d bytes) is not the documented JSON", op, len(body))
	}
	return nil
}

// do sends one authenticated request. A 401 is answered once with a new
// token; a second 401 is a refused credential.
func (c *Client) do(ctx context.Context, op, method, path string, q url.Values, body []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for attempt := 0; ; attempt++ {
		tok, err := c.tokens.Token(ctx)
		if err != nil {
			return nil, err
		}
		if err := c.spend(ctx); err != nil {
			return nil, err
		}
		u := *c.base
		u.Path = path
		u.RawQuery = encodeQuery(q)
		var rd io.Reader
		if body != nil {
			rd = strings.NewReader(string(body))
		}
		req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
		if err != nil {
			return nil, fmt.Errorf("central: %s: bad request", op)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, scrub(op, err)
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		c.noteHeaders(resp.Header)
		switch {
		case resp.StatusCode == http.StatusUnauthorized && attempt == 0:
			c.tokens.Invalidate(tok)
			continue
		case resp.StatusCode == http.StatusUnauthorized:
			return nil, authRefused{op + ": the access token was refused twice (HTTP 401)"}
		case resp.StatusCode == http.StatusForbidden:
			if method != http.MethodGet {
				return nil, fmt.Errorf("central: %s: %w (HTTP 403)", op, connector.ErrNoWriteAccess)
			}
			return nil, authRefused{op + ": the credential's role does not allow this request (HTTP 403)"}
		case resp.StatusCode == http.StatusNotFound:
			return nil, fmt.Errorf("central: %s: %w", op, ErrNotFound)
		case resp.StatusCode == http.StatusTooManyRequests:
			e := &RateLimitedError{}
			if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
				e.RetryAfter = time.Duration(s) * time.Second
			}
			return nil, e
		case resp.StatusCode < 200 || resp.StatusCode > 299:
			return nil, &StatusError{Op: op, Code: resp.StatusCode}
		case rerr != nil:
			return nil, scrub(op, rerr)
		}
		return data, nil
	}
}

// encodeQuery is url.Values.Encode with spaces as %20: the OData filter
// strings of new Central are documented with spaces, and "+" is not a space
// to every server.
func encodeQuery(q url.Values) string {
	return strings.ReplaceAll(q.Encode(), "+", "%20")
}

// CheckSerial refuses anything that is not a serial number: it is placed in a
// path and, for new Central, inside a filter expression.
func CheckSerial(s string) error {
	if !serialOK.MatchString(s) {
		return errors.New("central: settings.serial must be the device's serial number (letters and digits)")
	}
	return nil
}

// text is a JSON value HPE documents as a string in one place and shows as a
// number in its own example in another: it accepts either, and null.
type text string

func (t *text) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	switch {
	case s == "null":
		*t = ""
	case strings.HasPrefix(s, `"`):
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*t = text(strings.TrimSpace(v))
	case strings.HasPrefix(s, "{"), strings.HasPrefix(s, "["):
		*t = "" // not a scalar: unreadable, but not a reason to lose the whole reply
	default:
		*t = text(s) // a number or a boolean, kept as written
	}
	return nil
}

// lfloat, lint and ltext-like fields: Central's reference and Central itself
// disagree about which scalars are numbers and which are strings (first
// contact, 2026-12-11: the AP details reply did not decode into number
// fields). A scalar field is therefore never a reason to lose a reply: a
// number, a numeric string and null are all accepted, and anything else
// leaves the field unreadable (NaN, or the smallest integer), which every
// range check that follows treats as absent.
type lfloat float64

func (f *lfloat) UnmarshalJSON(b []byte) error {
	var t text
	if err := t.UnmarshalJSON(b); err != nil {
		return err
	}
	*f = lfloat(math.NaN())
	if v, err := strconv.ParseFloat(string(t), 64); err == nil {
		*f = lfloat(v)
	}
	return nil
}

type lint int

const noInt = lint(math.MinInt)

func (i *lint) UnmarshalJSON(b []byte) error {
	var f lfloat
	if err := f.UnmarshalJSON(b); err != nil {
		return err
	}
	*i = noInt
	if v := float64(f); !math.IsNaN(v) && v == math.Trunc(v) && math.Abs(v) < 1e15 {
		*i = lint(v)
	}
	return nil
}

// num reads the number at the start of a value such as "13", "-92", "20 MHz"
// or "2.5 Gbps".
func (t text) num() (float64, bool) {
	s := strings.TrimSpace(string(t))
	end := 0
	for end < len(s) && (s[end] == '-' && end == 0 || s[end] == '.' || s[end] >= '0' && s[end] <= '9') {
		end++
	}
	if end == 0 {
		return 0, false
	}
	f, err := strconv.ParseFloat(s[:end], 64)
	return f, err == nil
}

func (t text) int() (int, bool) {
	f, ok := t.num()
	if !ok {
		return 0, false
	}
	if f < 0 {
		return int(f - 0.5), true
	}
	return int(f + 0.5), true
}

// bandOf reads a band as Central writes it: "2.4 GHz", "5 GHz", "6 GHz",
// "5GHZ", "5.0 Ghz", "2.4", and inside a radio's name such as "RADIO 2.4 GHz".
// "" when the text names none; a band is never taken from anything else.
func bandOf(s string) string {
	t := strings.ToLower(strings.ReplaceAll(s, " ", ""))
	t = strings.TrimPrefix(t, "radio")
	t = strings.TrimSuffix(t, "ghz")
	switch t {
	case "2.4", "24":
		return "2.4"
	case "5", "5.0":
		return "5"
	case "6", "6.0":
		return "6"
	}
	return ""
}

// parseChannel splits a channel as ArubaOS prints it ("36", "149E", "36+",
// "100S") into the number and, when a suffix gives it, the width. The legend
// (+/- 40 MHz, E 80 MHz, S 160 MHz) is the ArubaOS 8 CLI reference's
// (docs/SOURCES.md 36); that Central uses it is an assumption, made only for
// the suffixes the legend names. width is 0 when the text carries none.
func parseChannel(s string) (channel, width int, ok bool) {
	s = strings.TrimSuffix(strings.TrimSpace(s), "*")
	if s == "" {
		return 0, 0, false
	}
	switch s[len(s)-1] {
	case '+', '-':
		width, s = 40, s[:len(s)-1]
	case 'E', 'e':
		width, s = 80, s[:len(s)-1]
	case 'S', 's':
		width, s = 160, s[:len(s)-1]
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, 0, false
	}
	return n, width, true
}

// protoOf turns "802.11ax" or "802.11AC" into the model's "ax", "ac"; ""
// for anything else.
func protoOf(s string) string {
	t := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "802.11")
	switch t {
	case "a", "b", "g", "n", "ac", "ax", "be":
		return t
	}
	return ""
}

func upDown(s string) (up, ok bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "up", "online", "enabled":
		return true, true
	case "down", "offline", "disabled":
		return false, true
	}
	return false, false
}
