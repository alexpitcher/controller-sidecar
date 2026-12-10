// Package nokia reads a Nokia WiFi Beacon (Beacon 2, Beacon 3.1) through the
// web interface the device serves on its LAN; connector type "nokia-beacon".
//
// Read-only: GET requests to a fixed list of status paths, the two POSTs that
// make up the login, and the GET that logs out. Nothing here changes a device.
//
// SOURCES AND STATUS (docs/28, docs/32). Nokia documents that the web
// interface exists and nothing about the requests behind it. Everything below
// is therefore COMMUNITY-SOURCED OR REPORTED, NOT VERIFIED BY THIS PROJECT:
//
//   - The login handshake, the paths and that the device's own web application
//     reads them with GET: a community copy of a Beacon 2's web-app code
//     (docs/28 [C1]) and three community clients ([C2], [C4]).
//   - That it works on a Beacon 3.1, and the key names used here: the report
//     of a read-only run on one retail Beacon 3.1 by its owner's assistant on
//     2026-12-09 (docs/32). The scrubbed captures of that run have not reached
//     this project; no fixture exists. The fake device in the tests is built
//     from the key names in that report and is not a capture.
//   - No part of this package has been run against a real device.
//
// Three behaviours reported from that run are requirements here, not notes:
//
//  1. GET /device_home_nw_client_status_web_app.cgi ends the session on a
//     Beacon 3.1 (and logged the owner out of the web interface). This package
//     has no way to request that path. The client table is read from
//     /device_home_network_status_web_app.cgi instead.
//  2. A refused or expired session is not an error status: it is a redirect to
//     "/". Every answer is judged by that and by its body, never by status alone.
//  3. The wireless settings carry the Wi-Fi password as readable text. Those
//     replies are decoded into types that have no field for it, the reply
//     bytes are never logged, stored or put in an error, and a test fails if
//     the key or its value reaches a snapshot or an error string.
//
// The login has two password forms (docs/32 step 3). Form A, the password
// itself inside the encrypted envelope, is the one reported to work on a
// Beacon 3.1. Form B, a salted SHA-256 crypt hash of it, is what two community
// clients send to one operator's Beacon 2; it is implemented from them and has
// never been accepted by a device in front of this project.
//
// Not done, because nothing supports it yet: transmit power (the
// device returns 100 in three fields and the unit is unknown); per-radio noise
// and airtime (only in a POST read this package does not send); client byte
// counters and link rates (present, but whose direction they are is unknown).
package nokia

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/safety"
	"github.com/alexpitcher/controller-sidecar/internal/tlspin"
)

const what = "nokia-beacon"

// The only paths this package can request. A path is its exact string
// including the query: on this interface the same script reads with one query
// and deletes with another (lan_status_web_app.cgi?lan and ?del).
const (
	pathNonce    = "/login_web_app.cgi?nonce"
	pathLogin    = "/login_web_app.cgi"
	pathLogout   = "/login_web_app.cgi?out"
	pathDevice   = "/device_status_web_app.cgi?getroot"
	pathWLAN24   = "/wlan_config_status_web_app.cgi"
	pathWLAN5    = "/wlan_config_status_web_app.cgi?v=11ac"
	pathTopology = "/device_home_network_status_web_app.cgi"
	pathDevices  = "/dashboard_device_status_web_app.cgi"
)

var readPaths = map[string]bool{pathDevice: true, pathWLAN24: true, pathWLAN5: true, pathTopology: true, pathDevices: true}

// ErrSessionEnded is a request the device answered by sending the client back
// to its start page: the session is gone (idle for too long, replaced by
// another login, or ended by the request itself).
var ErrSessionEnded = errors.New(what + ": the device ended the session")

// SessionPOSTAllowed is the only non-GET this package can send: the two login
// requests, POST /login_web_app.cgi with the query "nonce" or none.
func SessionPOSTAllowed(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == pathLogin && (r.URL.RawQuery == "" || r.URL.RawQuery == "nonce")
}

// Options are what the client needs to reach a Beacon.
type Options struct {
	BaseURL  string // https://<the Beacon's LAN address> (http only to loopback, for tests)
	Username string // the web interface's admin user
	Password string
	// PasswordForm chooses how the password is sent: "plain" (Form A),
	// "hashed" (Form B), or "" to decide from the device's login challenge:
	// hashed if it offers a salt, plain otherwise. That rule is an assumption;
	// the web application itself decides by operator. A refused login is
	// never retried in the other form: failed logins may lock the account.
	PasswordForm string
	// CAFile is a PEM trust anchor; PinnedCertSHA256 trusts exactly one
	// certificate by fingerprint (a Beacon presents a self-signed certificate
	// that cannot be verified by name). At most one of the two. TLS
	// verification is never switched off.
	CAFile           string
	PinnedCertSHA256 string
	RootCAs          *x509.CertPool // tests
	Timeout          time.Duration
}

// Client is one web-interface session with a Beacon. It logs in once, keeps
// the session for every read, and logs in again only when the device says the
// session has ended.
type Client struct {
	base *url.URL
	user string
	pass string
	form string
	http *http.Client

	mu      sync.Mutex
	cookie  string // "" = not logged in
	logins  int
	refused map[string]time.Time // a path that ended a fresh session, and until when it is not asked again
	now     func() time.Time
}

func NewClient(o Options) (*Client, error) {
	if o.Username == "" || o.Password == "" {
		return nil, errors.New(what + ": username and password required")
	}
	if o.PasswordForm != "" && o.PasswordForm != "plain" && o.PasswordForm != "hashed" {
		return nil, errors.New(what + `: password_form must be "plain" or "hashed"`)
	}
	u, err := url.Parse(o.BaseURL)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, errors.New(what + ": bad base URL")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return nil, errors.New(what + ": base URL must be https")
	}
	if o.PinnedCertSHA256 != "" && (o.CAFile != "" || o.RootCAs != nil) {
		return nil, errors.New(what + ": a pinned certificate and a CA trust anchor are mutually exclusive")
	}
	pool := o.RootCAs
	if pool == nil && o.CAFile != "" {
		b, err := os.ReadFile(o.CAFile)
		if err != nil {
			return nil, fmt.Errorf("%s: read CA file: %w", what, err)
		}
		pool = x509.NewCertPool()
		if !pool.AppendCertsFromPEM(b) {
			return nil, errors.New(what + ": CA file contains no PEM certificate")
		}
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	if o.PinnedCertSHA256 != "" {
		if tlsCfg, err = tlspin.Config(o.PinnedCertSHA256, what, nil); err != nil {
			return nil, err
		}
	}
	if o.Timeout <= 0 {
		o.Timeout = 20 * time.Second
	}
	return &Client{
		base: &url.URL{Scheme: u.Scheme, Host: u.Host},
		user: o.Username, pass: o.Password, form: o.PasswordForm,
		refused: map[string]time.Time{}, now: time.Now,
		http: &http.Client{
			Timeout:   o.Timeout,
			Transport: safety.ReadOnlyTransport(&http.Transport{TLSClientConfig: tlsCfg}, safety.WithSessionPOST(SessionPOSTAllowed)),
			// a redirect to "/" is how the device says the session is over; it must be seen, not followed
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func isLoopback(h string) bool { return h == "127.0.0.1" || h == "localhost" || h == "::1" }

// Logins reports how many logins this client has performed.
func (c *Client) Logins() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.logins
}

// fail builds an error that names the operation and never the request URL,
// the reply body or anything from the login exchange.
func fail(op string, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("%s: %s: %w", what, op, err)
}

const maxBody = 4 << 20

// refuseFor is how long a path that ended a fresh session is left alone.
const refuseFor = 15 * time.Minute

func (c *Client) do(ctx context.Context, method, path, cookie string, form string) (*http.Response, []byte, error) {
	var body io.Reader
	if method == http.MethodPost {
		body = strings.NewReader(form)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.String()+path, body)
	if err != nil {
		return nil, nil, err
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, nil, err
	}
	if len(b) > maxBody {
		return nil, nil, errors.New("reply larger than 4 MiB")
	}
	return resp, b, nil
}

// escB64 is the web application's base64url_escape: a plain substitution on a
// base64 string ("+" to "-", "/" to "_", "=" to "."), not a re-encoding.
func escB64(s string) string { return strings.NewReplacer("+", "-", "/", "_", "=", ".").Replace(s) }

// encodeURIComponent is JavaScript's function of that name, which the web
// application applies to the password.
func encodeURIComponent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9', strings.IndexByte("-_.!~*'()", ch) >= 0:
			b.WriteByte(ch)
		default:
			fmt.Fprintf(&b, "%%%02X", ch)
		}
	}
	return b.String()
}

func parsePublicKey(pemText string) (*rsa.PublicKey, error) {
	blk, _ := pem.Decode([]byte(pemText))
	if blk == nil {
		return nil, errors.New("the device sent no public key")
	}
	if k, err := x509.ParsePKIXPublicKey(blk.Bytes); err == nil {
		if pub, ok := k.(*rsa.PublicKey); ok {
			return pub, nil
		}
		return nil, errors.New("the device's public key is not RSA")
	}
	pub, err := x509.ParsePKCS1PublicKey(blk.Bytes)
	if err != nil {
		return nil, errors.New("the device's public key could not be read")
	}
	return pub, nil
}

// envelope encrypts plain the way the web application does: AES-128-CBC with a
// fresh key and iv (PKCS#7 padding), and the two, base64 and separated by a
// space, encrypted to the device's RSA key (PKCS#1 v1.5).
func envelope(pub *rsa.PublicKey, key, iv []byte, plain string) (ct, ck string, err error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return "", "", err
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	buf := append([]byte(plain), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(blk, iv).CryptBlocks(buf, buf)
	wrapped, err := rsa.EncryptPKCS1v15(rand.Reader, pub, []byte(base64.StdEncoding.EncodeToString(key)+" "+base64.StdEncoding.EncodeToString(iv)))
	if err != nil {
		return "", "", err
	}
	return escB64(base64.StdEncoding.EncodeToString(buf)), escB64(base64.StdEncoding.EncodeToString(wrapped)), nil
}

// login performs the handshake (docs/32 step 3). c.mu is held.
func (c *Client) login(ctx context.Context) error {
	c.cookie = ""
	_, b, err := c.do(ctx, http.MethodPost, pathNonce, "", "userName="+url.QueryEscape(c.user))
	if err != nil {
		return fail("login", err)
	}
	var ch struct {
		Nonce     string `json:"nonce"`
		RandomKey string `json:"randomKey"`
		PubKey    string `json:"pubkey"`
		Salt      string `json:"salt"`
	}
	if err := decode(b, &ch); err != nil || ch.Nonce == "" {
		return fail("login", errors.New("the device did not offer a login challenge"))
	}
	pub, err := parsePublicKey(ch.PubKey)
	if err != nil {
		return fail("login", err)
	}
	response := c.pass
	if c.form == "hashed" || (c.form == "" && ch.Salt != "") {
		if response, err = sha256Crypt(c.pass, ch.Salt); err != nil {
			return fail("login", errors.New("the hashed password form needs a salt the device did not offer in a usable form"))
		}
	}
	key, iv := make([]byte, 16), make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		return fail("login", err)
	}
	if _, err := rand.Read(iv); err != nil {
		return fail("login", err)
	}
	plain := "userhash=" + c.user + "&RandomKeyhash=" + ch.RandomKey + "&response=" + encodeURIComponent(response) +
		"&nonce=" + escB64(ch.Nonce) +
		"&enckey=" + escB64(base64.StdEncoding.EncodeToString(key)) +
		"&enciv=" + escB64(base64.StdEncoding.EncodeToString(iv)) +
		"&nohash=1&hPassword=undefined"
	ct, ck, err := envelope(pub, key, iv, plain)
	if err != nil {
		return fail("login", errors.New("could not encrypt the login"))
	}
	resp, b, err := c.do(ctx, http.MethodPost, pathLogin, "", "encrypted=1&ct="+ct+"&ck="+ck)
	if err != nil {
		return fail("login", err)
	}
	var lr struct {
		Result *flexInt `json:"result"`
		SID    string   `json:"sid"`
	}
	// 299 is what a Beacon 3.1 is reported to answer a good login with.
	if (resp.StatusCode != http.StatusOK && resp.StatusCode != 299) || decode(b, &lr) != nil || lr.SID == "" || (lr.Result != nil && lr.Result.n != 0) {
		return fail("login", errors.New("the device refused the login (wrong user name or password, a login form this package does not implement, or too many attempts)"))
	}
	var parts []string
	seen := false
	for _, ck := range resp.Cookies() {
		if ck.Value == "" || ck.MaxAge < 0 {
			continue
		}
		seen = seen || ck.Name == "sid"
		parts = append(parts, ck.Name+"="+ck.Value)
	}
	if !seen {
		parts = append(parts, "sid="+lr.SID)
	}
	c.cookie = strings.Join(parts, "; ")
	c.logins++
	return nil
}

// sessionEnded: the device answers a request it will not serve by sending the
// client to its start page (seen as "302, Location: /" with the session cookie
// expired). Any redirect is treated the same way.
func sessionEnded(resp *http.Response) bool {
	return resp.StatusCode >= 300 && resp.StatusCode < 400
}

// Get reads one of the status paths and decodes its JSON into v. It logs in
// first if needed. If the device ends the session, it logs in once more and
// asks once more; a path that ends a fresh session too is left alone for
// refuseFor, so a request that logs everyone out cannot be sent on every poll.
func (c *Client) Get(ctx context.Context, path string, v any) error {
	if !readPaths[path] {
		return fmt.Errorf("%s: %q is not a path this package reads", what, path)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.now().Before(c.refused[path]) {
		return fail("read "+name(path), errors.New("this request ended the session a moment ago and is not repeated yet"))
	}
	for attempt := 0; ; attempt++ {
		fresh := false
		if c.cookie == "" {
			if err := c.login(ctx); err != nil {
				return err
			}
			fresh = true
		}
		resp, b, err := c.do(ctx, http.MethodGet, path, c.cookie, "")
		if err != nil {
			return fail("read "+name(path), err)
		}
		if sessionEnded(resp) {
			c.cookie = ""
			if fresh {
				c.refused[path] = c.now().Add(refuseFor)
			}
			if attempt == 0 && !fresh {
				continue
			}
			return fail("read "+name(path), ErrSessionEnded)
		}
		if resp.StatusCode != http.StatusOK {
			return fail("read "+name(path), fmt.Errorf("HTTP %d", resp.StatusCode))
		}
		if err := decode(b, v); err != nil {
			return fail("read "+name(path), errors.New("the reply is not the JSON expected"))
		}
		return nil
	}
}

// name is a path without its query, for error text.
func name(path string) string {
	p, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "?")
	return p
}

// Logout ends the session (GET /login_web_app.cgi?out). Safe to call when not
// logged in, and twice.
func (c *Client) Logout(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cookie == "" {
		return nil
	}
	cookie := c.cookie
	c.cookie = ""
	if _, _, err := c.do(ctx, http.MethodGet, pathLogout, cookie, ""); err != nil {
		return fail("logout", err)
	}
	return nil
}

// decode parses a reply. The device is reported to send JSON with stray
// commas (after "[" or "{", before "]" or "}"); a reply that is not strict
// JSON is repaired for exactly that and parsed again. The error never carries
// any of the reply.
func decode(b []byte, v any) error {
	if json.Unmarshal(b, v) == nil {
		return nil
	}
	if json.Unmarshal(dropStrayCommas(b), v) != nil {
		return errors.New("not JSON")
	}
	return nil
}

// dropStrayCommas removes a comma that directly follows "[", "{" or another
// comma, or directly precedes "]" or "}", outside strings.
func dropStrayCommas(b []byte) []byte {
	out := make([]byte, 0, len(b))
	inStr, esc := false, false
	last := byte(0) // last significant byte written outside a string
	for _, ch := range b {
		if inStr {
			out = append(out, ch)
			switch {
			case esc:
				esc = false
			case ch == '\\':
				esc = true
			case ch == '"':
				inStr, last = false, '"'
			}
			continue
		}
		switch ch {
		case ' ', '\t', '\r', '\n':
			out = append(out, ch)
			continue
		case '"':
			inStr = true
		case ',':
			if last == '[' || last == '{' || last == ',' || last == 0 {
				continue
			}
		case ']', '}':
			if last == ',' {
				for i := len(out) - 1; i >= 0; i-- {
					if out[i] == ',' {
						out = append(out[:i], out[i+1:]...)
						break
					}
				}
			}
		}
		out = append(out, ch)
		last = ch
	}
	return out
}
