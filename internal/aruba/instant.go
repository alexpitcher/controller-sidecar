package aruba

// Instant mode. Everything here follows the "Aruba Instant 8.7.0.x REST API
// Guide" (chapters "Getting Started", "Response Messages", "Monitoring API"):
//
//   - the API listens on port 4343 of the conductor (or standalone) AP, exists
//     from Instant 8.5.0.0 and is off until "allow-rest-api" is configured;
//   - login is POST /rest/login with {"user","passwd"}; the reply carries a
//     "sid" that every later call passes as the sid query parameter; the
//     session ends after 15 minutes without a call;
//   - logout is POST /rest/logout with {"sid"};
//   - monitoring is GET /rest/show-cmd?iap_ip_addr=<AP>&cmd=<show command>&sid=<sid>
//     with spaces in the command written as %20; the reply is JSON whose
//     "Command output" is the CLI text;
//   - an expired or unknown sid answers {"Status-code": 1, ...}; a command the
//     CLI cannot parse answers "Status-code": 6.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

const instantWhat = "aruba-instant"

// ErrInstantParse is a show command the AP's CLI refused (Status-code 6).
var ErrInstantParse = errors.New("aruba-instant: the AP could not parse the show command")

// InstantSessionPOSTAllowed is the only non-GET the Instant client can send:
// POST /rest/login or /rest/logout, no query string.
func InstantSessionPOSTAllowed(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.RawQuery == "" && (r.URL.Path == "/rest/login" || r.URL.Path == "/rest/logout")
}

// InstantClient is one REST session with an Instant AP (or cluster conductor).
type InstantClient struct {
	base *url.URL
	user string
	pass string
	http *http.Client

	mu     sync.Mutex
	sid    string
	logins int
}

func NewInstantClient(o Options) (*InstantClient, error) {
	h, base, err := newHTTP(o, instantWhat, InstantSessionPOSTAllowed)
	if err != nil {
		return nil, err
	}
	return &InstantClient{base: base, user: o.Username, pass: o.Password, http: h}, nil
}

// Logins reports how many logins this client has performed.
func (c *InstantClient) Logins() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.logins
}

func (c *InstantClient) post(ctx context.Context, path string, body any) ([]byte, int, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, 0, err
	}
	u := *c.base
	u.Path = path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(b))
	if err != nil {
		return nil, 0, scrub(instantWhat, path, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, scrub(instantWhat, path, err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, 0, scrub(instantWhat, path, err)
	}
	return out, resp.StatusCode, nil
}

func (c *InstantClient) login(ctx context.Context) error {
	body, status, err := c.post(ctx, "/rest/login", map[string]string{"user": c.user, "passwd": c.pass})
	if err != nil {
		return err
	}
	var r struct {
		Status string `json:"Status"`
		SID    string `json:"sid"`
	}
	if json.Unmarshal(body, &r) != nil || r.Status != "Success" || r.SID == "" {
		if strings.Contains(string(body), "not enabled") {
			return errors.New("aruba-instant: login: the AP says its REST API is not enabled (configure \"allow-rest-api\" on the AP)")
		}
		if strings.Contains(string(body), "only on the master") {
			return errors.New("aruba-instant: login: this AP is a cluster member; point base_url at the conductor AP (the virtual controller)")
		}
		return fmt.Errorf("aruba-instant: login failed (HTTP %d): wrong user or password, or the REST API is not enabled", status)
	}
	c.mu.Lock()
	c.sid = r.SID
	c.logins++
	c.mu.Unlock()
	return nil
}

type showReply struct {
	Status     string `json:"Status"`
	StatusCode *int   `json:"Status-code"`
	Output     string `json:"Command output"`
	Message    string `json:"message"`
	ErrMessage string `json:"Error message"`
}

// Show runs one show command against the AP at apIP and returns the CLI text.
// An expired session is renewed once.
func (c *InstantClient) Show(ctx context.Context, apIP, cmd string) (string, error) {
	c.mu.Lock()
	have := c.sid != ""
	c.mu.Unlock()
	if !have {
		if err := c.login(ctx); err != nil {
			return "", err
		}
	}
	r, err := c.show(ctx, apIP, cmd)
	if err != nil {
		return "", err
	}
	if r.Status != "Success" && r.StatusCode != nil && *r.StatusCode == 1 {
		if err := c.login(ctx); err != nil {
			return "", err
		}
		if r, err = c.show(ctx, apIP, cmd); err != nil {
			return "", err
		}
	}
	if r.Status != "Success" {
		code := -1
		if r.StatusCode != nil {
			code = *r.StatusCode
		}
		if code == 6 {
			return "", fmt.Errorf("%w: %q", ErrInstantParse, cmd)
		}
		if code == 7 {
			return "", fmt.Errorf("aruba-instant: %q: the AP address given (ap_ip) is not part of this cluster", cmd)
		}
		return "", fmt.Errorf("aruba-instant: %q failed (status code %d)", cmd, code)
	}
	return r.Output, nil
}

func (c *InstantClient) show(ctx context.Context, apIP, cmd string) (showReply, error) {
	c.mu.Lock()
	sid := c.sid
	c.mu.Unlock()
	u := *c.base
	u.Path = "/rest/show-cmd"
	// the guide writes spaces as %20; url.Values would write "+"
	esc := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	u.RawQuery = "iap_ip_addr=" + esc(apIP) + "&cmd=" + esc(cmd) + "&sid=" + esc(sid)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return showReply{}, scrub(instantWhat, cmd, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return showReply{}, scrub(instantWhat, cmd, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return showReply{}, scrub(instantWhat, cmd, err)
	}
	var r showReply
	if err := json.Unmarshal(body, &r); err != nil {
		return showReply{}, fmt.Errorf("aruba-instant: %q: HTTP %d and a reply that is not JSON", cmd, resp.StatusCode)
	}
	return r, nil
}

// Close logs out, so the session does not linger for its 15 minutes.
func (c *InstantClient) Close(ctx context.Context) error {
	c.mu.Lock()
	sid := c.sid
	c.sid = ""
	c.mu.Unlock()
	if sid == "" {
		return nil
	}
	_, _, err := c.post(ctx, "/rest/logout", map[string]string{"sid": sid})
	return err
}
