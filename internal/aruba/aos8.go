package aruba

// Campus mode: the AP is managed by an ArubaOS 8 mobility controller, and the
// controller is what is read. From the AOS 8 API pages on
// developer.arubanetworks.com ("Getting Started with AOS 8 API",
// "Authentication", "Showcommand API"):
//
//   - the API is HTTPS on port 4343 of a Mobility Conductor, a managed device
//     or a standalone controller;
//   - login sends username and password as a form to /v1/api/login; the reply
//     is {"_global_result": {"status": "0", "UIDARUBA": "<token>"}} and the
//     token is a required query parameter of every later call (the examples
//     also send the cookie the login set); it lapses after the controller's
//     session timeout (900 seconds by default);
//   - logout is /v1/api/logout, GET or POST; logging out matters because a
//     controller allows 64 sessions in all (CLI, WebUI and API together);
//   - GET /v1/configuration/showcommand?command=<show command>&UIDARUBA=<token>
//     runs a CLI show command and answers JSON: the table's title maps to a
//     list of rows keyed by column name, next to "_meta" (the column names);
//   - an HTTP 401 is an unauthorised (expired) session.
//
// Only login is sent as a POST; logout uses GET.

import (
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

const aos8What = "aruba-aos8"

// AOS8SessionPOSTAllowed is the only non-GET the controller client can send:
// POST /v1/api/login, no query string.
func AOS8SessionPOSTAllowed(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/v1/api/login" && r.URL.RawQuery == ""
}

// AOS8Client is one API session with an ArubaOS 8 controller.
type AOS8Client struct {
	base *url.URL
	user string
	pass string
	http *http.Client

	mu      sync.Mutex
	uid     string
	cookies []*http.Cookie
	logins  int
}

func NewAOS8Client(o Options) (*AOS8Client, error) {
	h, base, err := newHTTP(o, aos8What, AOS8SessionPOSTAllowed)
	if err != nil {
		return nil, err
	}
	return &AOS8Client{base: base, user: o.Username, pass: o.Password, http: h}, nil
}

// Logins reports how many logins this client has performed.
func (c *AOS8Client) Logins() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.logins
}

func (c *AOS8Client) login(ctx context.Context) error {
	u := *c.base
	u.Path = "/v1/api/login"
	form := url.Values{"username": {c.user}, "password": {c.pass}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return scrub(aos8What, "login", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return scrub(aos8What, "login", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return scrub(aos8What, "login", err)
	}
	var r struct {
		G struct {
			Status any    `json:"status"` // "0" in the documentation's example; a number on some builds
			UID    string `json:"UIDARUBA"`
		} `json:"_global_result"`
	}
	if json.Unmarshal(body, &r) != nil || fmt.Sprint(r.G.Status) != "0" || r.G.UID == "" || r.G.UID == "(null)" {
		return fmt.Errorf("aruba-aos8: login failed (HTTP %d): wrong user or password, or the controller's 64 sessions are in use", resp.StatusCode)
	}
	cookies := resp.Cookies()
	if len(cookies) == 0 {
		// the documented header form: "Cookie: SESSION=<session-token>"
		cookies = []*http.Cookie{{Name: "SESSION", Value: r.G.UID}}
	}
	c.mu.Lock()
	c.uid, c.cookies = r.G.UID, cookies
	c.logins++
	c.mu.Unlock()
	return nil
}

func (c *AOS8Client) get(ctx context.Context, path string, q url.Values) ([]byte, int, error) {
	c.mu.Lock()
	uid, cookies := c.uid, c.cookies
	c.mu.Unlock()
	u := *c.base
	u.Path = path
	if q == nil {
		q = url.Values{}
	}
	q.Set("UIDARUBA", uid)
	// the controller's examples write a space in a command as %20
	u.RawQuery = strings.ReplaceAll(q.Encode(), "+", "%20")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, 0, scrub(aos8What, path, err)
	}
	req.Header.Set("Accept", "application/json")
	for _, ck := range cookies {
		req.AddCookie(&http.Cookie{Name: ck.Name, Value: ck.Value})
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, scrub(aos8What, path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, 0, scrub(aos8What, path, err)
	}
	return body, resp.StatusCode, nil
}

// Show runs one show command and returns its rows: every list of objects in
// the reply. An expired session is renewed once.
func (c *AOS8Client) Show(ctx context.Context, cmd string) ([]map[string]string, error) {
	body, err := c.ShowRaw(ctx, cmd)
	if err != nil {
		return nil, err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, fmt.Errorf("aruba-aos8: %q: the reply is not a JSON object (the controller answers some show commands as text only)", cmd)
	}
	var rows []map[string]string
	for k, raw := range top {
		if strings.HasPrefix(k, "_") {
			continue // _meta, _data, _global_result
		}
		var list []map[string]any
		if json.Unmarshal(raw, &list) != nil {
			continue
		}
		for _, obj := range list {
			row := map[string]string{}
			for ck, cv := range obj {
				if cv == nil {
					continue
				}
				if s, ok := cv.(string); ok {
					row[ck] = strings.TrimSpace(s)
				} else {
					row[ck] = strings.TrimSpace(fmt.Sprint(cv))
				}
			}
			rows = append(rows, row)
		}
	}
	return rows, nil
}

// Close logs out, so the session does not count against the controller's
// limit until it times out.
func (c *AOS8Client) Close(ctx context.Context) error {
	c.mu.Lock()
	have := c.uid != ""
	c.mu.Unlock()
	if !have {
		return nil
	}
	_, _, err := c.get(ctx, "/v1/api/logout", nil)
	c.mu.Lock()
	c.uid, c.cookies = "", nil
	c.mu.Unlock()
	if err != nil {
		return errors.New("aruba-aos8: logout did not reach the controller")
	}
	return nil
}
