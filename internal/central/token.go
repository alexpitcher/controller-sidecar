package central

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// tokenSource gives the client a valid access token.
type tokenSource interface {
	Token(ctx context.Context) (string, error)
	// Invalidate says Central refused this access token (HTTP 401).
	Invalidate(tok string)
}

// tokenReply is the reply of both token endpoints (docs/SOURCES.md 59, 62).
// It has no String method on purpose and is never formatted.
type tokenReply struct {
	AccessToken  string  `json:"access_token"`
	RefreshToken string  `json:"refresh_token"`
	ExpiresIn    float64 `json:"expires_in"`
}

// margin is how long before its end a token is replaced: five minutes, or a
// fifth of its life for the 15 minute tokens of a GreenLake-platform client.
func margin(life time.Duration) time.Duration {
	if m := life / 5; m < 5*time.Minute {
		return m
	}
	return 5 * time.Minute
}

// postToken sends one token request and reads its reply. Nothing of the
// request or the reply is ever put in the error: only the HTTP status.
func (c *Client) postToken(ctx context.Context, op, rawURL string, form url.Values) (tokenReply, int, error) {
	var out tokenReply
	if err := c.spend(ctx); err != nil {
		return out, 0, err
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, body)
	if err != nil {
		return out, 0, fmt.Errorf("central: %s: bad request", op)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return out, 0, scrub(op, err)
	}
	data, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, resp.StatusCode, nil
	}
	if rerr != nil {
		return out, resp.StatusCode, scrub(op, rerr)
	}
	if json.Unmarshal(data, &out) != nil || out.AccessToken == "" {
		return tokenReply{}, resp.StatusCode, fmt.Errorf("central: %s: the reply (%d bytes) is not a token", op, len(data))
	}
	return out, resp.StatusCode, nil
}

// clientCredentials is new Central: a token from GreenLake for the client id
// and secret, asked for again when it nears its end. HPE: "There is no
// automatic token renewal or refresh mechanism".
type clientCredentials struct {
	c          *Client
	id, secret string

	mu      sync.Mutex
	tok     string
	exp     time.Time
	life    time.Duration
	refused time.Time // when GreenLake last refused the credential
}

// A refused credential is not offered again for this long: a service that
// polls every few seconds must not hammer the sign-in service with a secret
// it has already been told is wrong.
const refusedHold = 5 * time.Minute

func (s *clientCredentials) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.c.now()
	if s.tok != "" && now.Before(s.exp.Add(-margin(s.life))) {
		return s.tok, nil
	}
	if !s.refused.IsZero() && now.Sub(s.refused) < refusedHold {
		return "", authRefused{"the client id and secret were refused by HPE GreenLake; not asking again for a few minutes"}
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {s.id}, "client_secret": {s.secret}}
	r, code, err := s.c.postToken(ctx, "token request", s.c.tokenURL, form)
	if err != nil {
		return "", err
	}
	switch {
	case code == http.StatusBadRequest || code == http.StatusUnauthorized || code == http.StatusForbidden:
		s.refused = now
		return "", authRefused{fmt.Sprintf("the client id and secret were refused by HPE GreenLake (HTTP %d)", code)}
	case code == http.StatusTooManyRequests:
		return "", &RateLimitedError{}
	case code != http.StatusOK:
		return "", &StatusError{Op: "token request", Code: code}
	}
	s.life = time.Duration(r.ExpiresIn) * time.Second
	if s.life <= 0 {
		s.life = 15 * time.Minute // the shorter of the two documented lifetimes
	}
	renewed := s.tok != "" || !s.exp.IsZero()
	s.tok, s.exp, s.refused = r.AccessToken, now.Add(s.life), time.Time{}
	log.Printf("central: access token %s (valid for %s)", map[bool]string{true: "renewed", false: "obtained"}[renewed], s.life)
	return s.tok, nil
}

func (s *clientCredentials) Invalidate(tok string) {
	s.mu.Lock()
	if s.tok == tok {
		s.tok = ""
	}
	s.mu.Unlock()
}

// tokenState is the content of the token state file. It holds secrets: the
// file is 0600 and is replaced atomically (docs/37, "The rotated refresh
// token").
type tokenState struct {
	// SeedSHA256 names the seed refresh token this pair descends from, so a
	// new seed supplied by the operator is recognised and wins.
	SeedSHA256   string `json:"seed_sha256"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresAt    int64  `json:"expires_at"` // Unix seconds; 0 = no usable access token
	SavedAt      int64  `json:"saved_at"`
}

// tokenStore is one state file's tokens, shared by every client of the
// process that names the file.
type tokenStore struct {
	path string

	mu      sync.Mutex
	seed    string // SHA-256 of the seed
	st      tokenState
	unsaved bool // the pair in memory is newer than the file and could not be written
	refused time.Time
}

var (
	storesMu sync.Mutex
	stores   = map[string]*tokenStore{}
)

func seedHash(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])
}

// openTokenStore returns the process's store for a state file, creating it
// from the file (when it descends from this seed) or from the seed.
func openTokenStore(path, seed string) (*tokenStore, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, errors.New("central: bad token state file path")
	}
	if fi, err := os.Stat(filepath.Dir(abs)); err != nil || !fi.IsDir() {
		return nil, errors.New("central: the directory of settings.token_state_file does not exist")
	}
	storesMu.Lock()
	defer storesMu.Unlock()
	h := seedHash(seed)
	if s, ok := stores[abs]; ok {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.seed != h { // the operator supplied a new token: it wins
			s.seed, s.st, s.unsaved = h, tokenState{SeedSHA256: h, RefreshToken: seed}, false
		}
		return s, nil
	}
	s := &tokenStore{path: abs, seed: h, st: tokenState{SeedSHA256: h, RefreshToken: seed}}
	if on, err := readTokenState(abs); err != nil {
		return nil, err
	} else if on != nil && on.SeedSHA256 == h && on.RefreshToken != "" {
		s.st = *on
	}
	stores[abs] = s
	return s, nil
}

// readTokenState reads the state file; nil when there is none. A file other
// users can read is tightened, or refused when that fails.
func readTokenState(path string) (*tokenState, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("central: the token state file cannot be read")
	}
	if fi.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(path, 0o600); err != nil {
			return nil, errors.New("central: the token state file is readable by others and could not be set to 0600")
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("central: the token state file cannot be read")
	}
	var st tokenState
	if json.Unmarshal(b, &st) != nil {
		// a damaged file is not a reason to refuse to start: the seed is tried
		return nil, nil
	}
	return &st, nil
}

// save replaces the state file with the pair in memory: a 0600 temporary file
// in the same directory, synced, renamed over the state file, and the
// directory synced, so that a crash leaves either the old file or the new one.
func (s *tokenStore) save(now time.Time) error {
	s.st.SavedAt = now.Unix()
	b, err := json.Marshal(s.st)
	if err != nil {
		return errors.New("central: token state cannot be encoded")
	}
	dir := filepath.Dir(s.path)
	f, err := os.CreateTemp(dir, ".central-token-*") // created 0600
	if err != nil {
		return errors.New("central: the token state file's directory cannot be written")
	}
	tmp := f.Name()
	fail := func(what string) error {
		f.Close()
		os.Remove(tmp)
		return errors.New("central: the token state file could not be " + what)
	}
	if err := f.Chmod(0o600); err != nil {
		return fail("protected")
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		return fail("written")
	}
	if err := f.Sync(); err != nil {
		return fail("synced")
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return errors.New("central: the token state file could not be closed")
	}
	if err := os.Rename(tmp, s.path); err != nil {
		os.Remove(tmp)
		return errors.New("central: the token state file could not be replaced")
	}
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// adoptNewer takes the pair another process wrote to the state file since
// this one last did, so that a refresh token already spent is not sent.
func (s *tokenStore) adoptNewer() {
	if s.unsaved {
		return // memory is newer than anything on disk
	}
	on, err := readTokenState(s.path)
	if err != nil || on == nil || on.SeedSHA256 != s.seed || on.RefreshToken == "" {
		return
	}
	if on.RefreshToken != s.st.RefreshToken && on.SavedAt >= s.st.SavedAt {
		s.st = *on
	}
}

// refreshing is Classic Central: an access token renewed with a single-use
// refresh token (docs/SOURCES.md 59).
type refreshing struct {
	c          *Client
	st         *tokenStore
	id, secret string
}

func (r *refreshing) usable(now time.Time) bool {
	st := r.st.st
	if st.AccessToken == "" || st.ExpiresAt == 0 {
		return false
	}
	return now.Before(time.Unix(st.ExpiresAt, 0).Add(-5 * time.Minute))
}

func (r *refreshing) Token(ctx context.Context) (string, error) {
	s := r.st
	s.mu.Lock()
	defer s.mu.Unlock()
	now := r.c.now()
	if r.usable(now) {
		return s.st.AccessToken, nil
	}
	s.adoptNewer()
	if r.usable(now) {
		return s.st.AccessToken, nil
	}
	if !s.refused.IsZero() && now.Sub(s.refused) < refusedHold {
		return "", authRefused{refusedText}
	}
	// HPE documents the four values as query parameters (docs/37). The URL is
	// therefore a secret: it is built here and handed only to the transport.
	u := *r.c.base
	u.Path = "/oauth2/token"
	u.RawQuery = url.Values{"client_id": {r.id}, "client_secret": {r.secret},
		"grant_type": {"refresh_token"}, "refresh_token": {s.st.RefreshToken}}.Encode()
	reply, code, err := r.c.postToken(ctx, "token refresh", u.String(), nil)
	if err != nil {
		return "", err
	}
	switch {
	case code == http.StatusBadRequest || code == http.StatusUnauthorized || code == http.StatusForbidden:
		s.refused = now
		return "", authRefused{refusedText + fmt.Sprintf(" (HTTP %d)", code)}
	case code == http.StatusTooManyRequests:
		return "", &RateLimitedError{}
	case code != http.StatusOK:
		return "", &StatusError{Op: "token refresh", Code: code}
	}
	life := time.Duration(reply.ExpiresIn) * time.Second
	if life <= 0 {
		life = 2 * time.Hour // the documented lifetime
	}
	s.st.AccessToken, s.st.ExpiresAt = reply.AccessToken, now.Add(life).Unix()
	if reply.RefreshToken != "" {
		// Central has invalidated the token just sent: the new one is written
		// down before the new access token is used for anything
		s.st.RefreshToken = reply.RefreshToken
	}
	s.refused = time.Time{}
	log.Printf("central: access token renewed with the refresh token (valid for %s)", life)
	if err := s.save(now); err != nil {
		// keeping the pair in memory is the only way not to lose access now
		s.unsaved = true
		log.Printf("central: WARNING: the renewed token could not be saved (%v). The service keeps working from memory; if it restarts before this is fixed, a new token must be made in Central's API Gateway", err)
	} else {
		s.unsaved = false
	}
	return s.st.AccessToken, nil
}

const refusedText = "Central refused the refresh token: make a new token in Central (API Gateway, My Apps & Tokens), put its refresh token in the file settings.refresh_token_ref names, and restart"

func (r *refreshing) Invalidate(tok string) {
	s := r.st
	s.mu.Lock()
	if s.st.AccessToken == tok {
		s.st.AccessToken, s.st.ExpiresAt = "", 0
	}
	s.mu.Unlock()
}

// Unsaved reports that a renewed Classic Central token is held in memory only
// (the state file could not be written). False for new Central.
func (c *Client) Unsaved() bool {
	r, ok := c.tokens.(*refreshing)
	if !ok {
		return false
	}
	r.st.mu.Lock()
	defer r.st.mu.Unlock()
	return r.st.unsaved
}
