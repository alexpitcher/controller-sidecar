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
	crand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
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
	defaultHourly     = 20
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
type RateLimitedError struct {
	RetryAfter time.Duration
	// Held: nothing was sent; an earlier 429 is still being waited out.
	Held bool
}

func (e *RateLimitedError) Error() string {
	switch {
	case e.Held:
		return fmt.Sprintf("central: not asking: Central refused with HTTP 429 and nothing is sent for another %s", e.RetryAfter.Round(time.Second))
	case e.RetryAfter > 0:
		return fmt.Sprintf("central: HTTP 429 (Retry-After %s)", e.RetryAfter)
	}
	return "central: HTTP 429 (rate limit)"
}

// BackoffHint tells the poller how long to wait (internal/poller).
func (e *RateLimitedError) BackoffHint() time.Duration { return e.RetryAfter }

// Holds (docs/37, "Rate limits"). The first service run against Central was
// refused for 30 minutes after some 75 requests and asked again after 57
// seconds (docs/11): the limit is shared with every tool that uses the same
// API client, and asking early can only lengthen the refusal for all of them.
const (
	// defaultHold is the wait after a refusal that names no time; it doubles
	// with every refusal in a row, to maxHold.
	defaultHold = 15 * time.Minute
	maxHold     = 4 * time.Hour
)

// holdState is the content of the hold file: no secret, no identifier.
type holdState struct {
	Until   time.Time `json:"until"`
	Strikes int       `json:"strikes"` // refusals in a row without a named time
}

// retryAfter reads a Retry-After header: seconds, or an HTTP date.
func retryAfter(h http.Header, now time.Time) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if s, err := strconv.Atoi(v); err == nil {
		if s > 0 {
			return time.Duration(s) * time.Second
		}
		return 0
	}
	if at, err := http.ParseTime(v); err == nil && at.After(now) {
		return at.Sub(now)
	}
	return 0
}

// hold records a refusal (HTTP 429, or 503 with Retry-After): until it has
// passed, spend refuses every request of this client, the token request
// included, without sending it. The hold is written to the hold file, so a
// restart or a crash loop does not ask early either, and logged once.
func (c *Client) hold(named time.Duration, code int) *RateLimitedError {
	c.mu.Lock()
	wait := named
	if wait <= 0 {
		wait = defaultHold << min(c.strikes, 8)
		c.strikes++
	}
	if wait > maxHold {
		wait = maxHold
	}
	now := c.now()
	if until := now.Add(wait); until.After(c.heldUntil) {
		c.heldUntil = until
	}
	st := holdState{Until: c.heldUntil, Strikes: c.strikes}
	left := c.heldUntil.Sub(now)
	c.mu.Unlock()
	how := "its Retry-After"
	if named <= 0 {
		how = "no Retry-After was given, so this connector's own wait, which doubles with each refusal in a row"
	}
	log.Printf("central: Central refused with HTTP %d. Nothing is sent to Central by this connector until %s (%s; %s). The data shown goes stale until then. The limit is shared with every other tool that uses the same API client (docs/37)",
		code, st.Until.UTC().Format("15:04:05Z"), left.Round(time.Second), how)
	c.saveHold(st)
	return &RateLimitedError{RetryAfter: left}
}

func (c *Client) saveHold(st holdState) {
	if c.holdFile == "" {
		return
	}
	// one writer at a time (a REST refusal and two streams can be refused
	// together), and what is written is the hold as it stands now
	c.holdSave.Lock()
	defer c.holdSave.Unlock()
	c.mu.Lock()
	if c.heldUntil.After(st.Until) {
		st = holdState{Until: c.heldUntil, Strikes: c.strikes}
	}
	c.mu.Unlock()
	b, _ := json.Marshal(st)
	tmp := c.holdFile + ".tmp"
	if os.WriteFile(tmp, b, 0o600) != nil || os.Rename(tmp, c.holdFile) != nil {
		os.Remove(tmp)
		log.Printf("central: the hold could not be saved to its file; a restart before it ends would ask Central early")
	}
}

// loadHold takes over a hold a previous run of the service recorded.
func (c *Client) loadHold() {
	if c.holdFile == "" {
		return
	}
	b, err := os.ReadFile(c.holdFile)
	var st holdState
	if err != nil || json.Unmarshal(b, &st) != nil {
		return
	}
	c.strikes = st.Strikes
	if left := st.Until.Sub(c.now()); left > 0 && left <= maxHold {
		c.heldUntil = st.Until
		log.Printf("central: an earlier run was refused by Central (rate limit); nothing is sent until %s (%s)", st.Until.UTC().Format("15:04:05Z"), left.Round(time.Second))
	}
}

// succeeded ends the count of refusals in a row.
func (c *Client) succeeded() {
	c.mu.Lock()
	had := c.strikes > 0
	c.strikes = 0
	c.mu.Unlock()
	if had {
		c.saveHold(holdState{})
	}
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
	// HoldFile is where a refusal by Central (HTTP 429) is recorded, so that a
	// restart does not ask again before the time Central named. It holds a
	// time and a count, no secret. Empty: the hold lives in memory only.
	HoldFile string
	// SubscriberID is the Subscriber-Id of this service's streaming
	// connections (a UUID, kept in the state directory by the caller): with
	// its own id a connection gets every event; without one Central shares
	// the events out between all connections on the account's default id
	// (docs/39). Empty: a random one for this process.
	SubscriberID string
	// StreamPing is how often an idle stream is pinged (60 s when zero).
	StreamPing time.Duration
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
	heldUntil time.Time // nothing is sent before this (a 429)
	strikes   int
	holdFile  string
	headers   string // the rate-limit header names last logged

	// streaming (stream.go)
	subscriberID string
	streamBase   string // ws(s)://host
	pingEvery    time.Duration
	holdSave     sync.Mutex
	fmu          sync.Mutex
	feeds        map[string]*feed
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
		if o.Write != nil {
			// a write is one deliberate operation with its read-backs and its
			// restore: it must not be cut off half way by the reader's budget
			c.hourly = 200
		}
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
	c.holdFile = o.HoldFile
	c.loadHold()
	c.subscriberID = o.SubscriberID
	if c.subscriberID == "" {
		c.subscriberID = NewSubscriberID()
	} else if !uuidOK.MatchString(c.subscriberID) {
		return nil, errors.New("central: the subscriber id must be a UUID")
	}
	c.streamBase = map[string]string{"https": "wss", "http": "ws"}[c.base.Scheme] + "://" + c.base.Host
	c.pingEvery = o.StreamPing
	if c.pingEvery <= 0 {
		c.pingEvery = streamPingEvery
	}
	sharedOnce.Do(func() {
		log.Printf("central: note: Central's rate limit is shared with every other tool that uses the same API client (client id), and is lower than HPE documents (docs/37). Give this service an API client of its own; with a shared one, a refusal stops the other tools too")
	})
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

var sharedOnce sync.Once

var uuidOK = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// NewSubscriberID makes a random UUID (version 4) for the Subscriber-Id header.
func NewSubscriberID() string {
	var b [16]byte
	if _, err := crand.Read(b[:]); err != nil {
		panic("central: no random bytes")
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// heldFor is how long nothing may be sent (0: no hold).
func (c *Client) heldFor() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if left := c.heldUntil.Sub(c.now()); left > 0 {
		return left
	}
	return 0
}

// streamURL is the WebSocket URL of a streaming endpoint with its event types.
func (c *Client) streamURL(path, types string) string {
	u := c.streamBase + path
	if types != "" {
		u += "?event-types=" + url.QueryEscape(types)
	}
	return u
}

// tokenExpiry returns a valid access token and the moment from which the
// token store hands out a new one (zero: not known). A stream is left and
// rejoined then, before Central closes it at the token's end.
func (c *Client) tokenExpiry(ctx context.Context) (string, time.Time, error) {
	tok, err := c.tokens.Token(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	if cc, ok := c.tokens.(*clientCredentials); ok {
		cc.mu.Lock()
		defer cc.mu.Unlock()
		return tok, cc.exp.Add(-margin(cc.life)), nil
	}
	return tok, time.Time{}, nil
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
	if left := c.heldUntil.Sub(now); left > 0 {
		c.mu.Unlock()
		return &RateLimitedError{RetryAfter: left, Held: true}
	}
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

// headerSummary lists a reply's headers for the log of a refusal: every name,
// and the value unless the header could identify the account or the request
// (cookies, anything with id, token, auth, trace or key in its name) or the
// value is not short plain text.
func headerSummary(h http.Header) string {
	var out []string
	for k := range h {
		v := strings.TrimSpace(h.Get(k))
		if privateHeader.MatchString(k) || !plainValue.MatchString(v) {
			out = append(out, k)
		} else {
			out = append(out, k+"="+v)
		}
	}
	sort.Strings(out)
	return strings.Join(out, "; ")
}

var (
	privateHeader = regexp.MustCompile(`(?i)cookie|auth|token|trace|key|id$|-id-|^via$|server|location`)
	plainValue    = regexp.MustCompile(`^[A-Za-z0-9 ,;=:./_+-]{1,80}$`)
)

// rateHeader matches the reply headers that describe a limit.
var rateHeader = regexp.MustCompile(`(?i)rate-?limit|quota|throttl|retry-after`)

// numeric is a header value that is safe to print: digits and separators only.
var numeric = regexp.MustCompile(`^[0-9 .,;=a-z-]{1,40}$`)

func (c *Client) noteHeaders(h http.Header) {
	// log the limit headers Central sends, when the set of them changes: their
	// names, and a value only when it is a plain number
	var names, shown []string
	for k := range h {
		if rateHeader.MatchString(k) {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	for _, k := range names {
		if v := strings.ToLower(strings.TrimSpace(h.Get(k))); numeric.MatchString(v) {
			shown = append(shown, k+"="+v)
		} else {
			shown = append(shown, k)
		}
	}
	key := strings.Join(names, ",")
	c.mu.Lock()
	changed := key != c.headers
	c.headers = key
	c.mu.Unlock()
	if changed && key != "" {
		log.Printf("central: rate-limit headers in Central's reply: %s", strings.Join(shown, ", "))
	}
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
		case resp.StatusCode == http.StatusTooManyRequests,
			resp.StatusCode == http.StatusServiceUnavailable && resp.Header.Get("Retry-After") != "":
			log.Printf("central: %s was refused with HTTP %d; the reply's headers: %s", op, resp.StatusCode, headerSummary(resp.Header))
			return nil, c.hold(retryAfter(resp.Header, c.now()), resp.StatusCode)
		case resp.StatusCode < 200 || resp.StatusCode > 299:
			return nil, &StatusError{Op: op, Code: resp.StatusCode}
		case rerr != nil:
			return nil, scrub(op, rerr)
		}
		c.succeeded()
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
