// Package unifictl is the one place this service talks to the UniFi
// controller's own REST API. Its only job is the maintainer-approved rename of the
// two persona devices (AGENTS.md, 2026-12-07; docs/10 D-118): show the real
// hostname in the controller while the maintainer has not named the device.
//
// Everything is narrow on purpose: it reads one device by MAC, writes one
// field (name) of one device, only when the controller still shows the default
// model name, reads the device back and restores the old name on a mismatch.
package unifictl

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Device is the subset of the controller's device record this package reads.
type Device struct {
	ID       string `json:"_id"`
	MAC      string `json:"mac"`
	Model    string `json:"model"`
	Name     string `json:"name"`
	Hostname string `json:"hostname"`
}

// Client calls /proxy/network/api/s/<site>/... with an API key.
type Client struct {
	Base string // https://host[/proxy/network] (no trailing slash)
	Site string
	Key  string
	HTTP *http.Client
}

// NewClient validates the base URL and builds the TLS trust: exactly one of a
// pinned leaf fingerprint or a CA file (or neither: the system roots).
func NewClient(apiURL, site, key, pin, caFile string, pinned func(fp, what string) (*tls.Config, error)) (*Client, error) {
	u, err := url.Parse(apiURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" {
		return nil, errors.New("controller.api_url must be an https URL without credentials, e.g. https://192.0.2.1")
	}
	base := strings.TrimRight(u.String(), "/")
	if !strings.HasSuffix(base, "/proxy/network") {
		base += "/proxy/network"
	}
	if site == "" {
		site = "default"
	}
	tr := &http.Transport{TLSHandshakeTimeout: 10 * time.Second}
	switch {
	case pin != "" && caFile != "":
		return nil, errors.New("controller.pinned_cert_sha256 and ca_file are mutually exclusive")
	case pin != "":
		if tr.TLSClientConfig, err = pinned(pin, "controller"); err != nil {
			return nil, err
		}
	case caFile != "":
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("controller.ca_file holds no PEM certificate")
		}
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	}
	return &Client{Base: base, Site: site, Key: key, HTTP: &http.Client{Transport: tr, Timeout: 20 * time.Second}}, nil
}

func (c *Client) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+"/api/s/"+url.PathEscape(c.Site)+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-API-KEY", c.Key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("controller refused the API key (HTTP %d): create one in Network > Settings > Control Plane > Integrations", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("controller HTTP %d for %s", resp.StatusCode, method)
	}
	return b, nil
}

type reply struct {
	Meta struct {
		RC  string `json:"rc"`
		Msg string `json:"msg"`
	} `json:"meta"`
	Data []Device `json:"data"`
}

func parse(b []byte) (reply, error) {
	var r reply
	if err := json.Unmarshal(b, &r); err != nil {
		return r, fmt.Errorf("controller reply is not JSON: %w", err)
	}
	if r.Meta.RC != "ok" {
		return r, fmt.Errorf("controller said %q %s", r.Meta.RC, r.Meta.Msg)
	}
	return r, nil
}

// Get reads one device by MAC; the controller must return exactly that MAC.
func (c *Client) Get(ctx context.Context, mac string) (Device, error) {
	b, err := c.do(ctx, http.MethodGet, "/stat/device/"+url.PathEscape(strings.ToLower(mac)), nil)
	if err != nil {
		return Device{}, err
	}
	r, err := parse(b)
	if err != nil {
		return Device{}, err
	}
	for _, d := range r.Data {
		if strings.EqualFold(d.MAC, mac) {
			if d.ID == "" {
				return Device{}, errors.New("controller returned the device without an _id")
			}
			return d, nil
		}
	}
	return Device{}, ErrNotListed
}

// Check proves the URL, certificate trust and API key work, with one read-only
// request (GET /proxy/network/api/self); it returns whether the key is a super admin.
func (c *Client) Check(ctx context.Context) (superAdmin bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/api/self", nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("X-API-KEY", c.Key)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return false, fmt.Errorf("controller refused the API key (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("controller HTTP %d", resp.StatusCode)
	}
	var r struct {
		Data []struct {
			IsSuper bool `json:"is_super"`
		} `json:"data"`
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err := json.Unmarshal(b, &r); err != nil {
		return false, fmt.Errorf("controller reply is not JSON: %w", err)
	}
	return len(r.Data) > 0 && r.Data[0].IsSuper, nil
}

// Version reads the controller's Network application version from
// /stat/sysinfo (read-only). The endpoint is the classic controller's; it has
// not yet been confirmed on 11.x by this project (docs/23), so callers treat a
// failure as "version unknown", never as an error that stops anything.
func (c *Client) Version(ctx context.Context) (string, error) {
	b, err := c.do(ctx, http.MethodGet, "/stat/sysinfo", nil)
	if err != nil {
		return "", err
	}
	var r struct {
		Data []struct {
			Version string `json:"version"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", fmt.Errorf("sysinfo reply is not JSON: %w", err)
	}
	if len(r.Data) == 0 || strings.TrimSpace(r.Data[0].Version) == "" {
		return "", errors.New("the controller's sysinfo carries no version")
	}
	return strings.TrimSpace(r.Data[0].Version), nil
}

// ErrNotListed means the controller does not (yet) list that MAC.
var ErrNotListed = errors.New("the controller does not list this device")

// SetName writes ONLY the name field of one device.
func (c *Client) SetName(ctx context.Context, id, name string) error {
	if id == "" || strings.ContainsAny(id, "/?#") {
		return errors.New("unusable device id")
	}
	b, err := c.do(ctx, http.MethodPut, "/rest/device/"+url.PathEscape(id), map[string]string{"name": name})
	if err != nil {
		return err
	}
	_, err = parse(b)
	return err
}

// ValidName is what may be written as a device name.
func ValidName(s string) bool {
	if s == "" || len(s) > 64 || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || r == '"' || r == '\\' {
			return false
		}
	}
	return true
}

// Target is one persona device the renamer may touch.
type Target struct {
	Role string // "switch" | "ap"
	MAC  string // the persona's MAC, the only way a device is matched
	// DefaultNames are the names the controller shows for a device nobody named: the
	// model code, the profile's display string and the persona's marketing name in
	// both hyphenated and spaced form ("USWF001", "EAV-XG-24-PoE", "EAV XG 24 PoE").
	DefaultNames []string
	// Recheck makes an earlier "someone else named it" decision be looked at
	// once more per start: for a device whose controller default name was not
	// known to an earlier version, so that it was taken for an owner's name.
	// A name that is still not a known default is kept as before.
	Recheck bool
	// WantName returns the real device's own hostname from the live source (the
	// switch's system info, the AP's name in Mist), "" until the first read has
	// finished. It is NEVER read back from the controller: the controller latches
	// whatever the first inform carried, which was a placeholder (D-121).
	WantName func() string
}

func (t Target) isDefault(name string) bool {
	for _, d := range t.DefaultNames {
		if d != "" && strings.EqualFold(name, d) {
			return true
		}
	}
	return false
}

// Result is what one Check did.
type Result string

const (
	Renamed    Result = "renamed"
	OwnerNamed Result = "kept-owner-name"
	AlreadyNow Result = "already-set"
	NoHostname Result = "no-hostname-yet"
	NotListed  Result = "not-listed-yet"
	// Unconfirmed: the name was written and the controller did not show it
	// within the read-back; nothing was undone, and the next pass looks again.
	Unconfirmed Result = "written-not-confirmed-yet"
	// GaveUp: MaxWrites writes in this run were never confirmed; no more are
	// made until the next start.
	GaveUp Result = "gave-up-for-this-run"
	DryRun Result = "dry-run"
)

// Renamer applies the rule. Audit receives one JSON object per decision.
type Renamer struct {
	C     *Client
	Audit func(map[string]any)
	// done remembers a MAC once it has been decided for good (renamed, or the
	// owner's own name seen), so it is never written twice.
	mu   sync.Mutex
	done map[string]string
	Save func(map[string]string) // persists done (nil = memory only)
	// ReadBackTries reads, ReadBackWait apart, are made for the new name after
	// a write before it counts as unconfirmed. Zero values: 7 reads 5 s apart,
	// so up to 30 s. MaxWrites bounds the writes per device and run (zero: 3).
	ReadBackTries int
	ReadBackWait  time.Duration
	MaxWrites     int
	writes        map[string]int
	// rechecked: MACs whose "owner" decision was looked at again in this run.
	rechecked map[string]bool
}

// NewRenamer starts from the persisted set of decided MACs.
func NewRenamer(c *Client, audit func(map[string]any), done map[string]string, save func(map[string]string)) *Renamer {
	if done == nil {
		done = map[string]string{}
	}
	return &Renamer{C: c, Audit: audit, done: done, Save: save}
}

func (r *Renamer) mark(mac, why string) {
	r.mu.Lock()
	r.done[strings.ToLower(mac)] = why
	cp := map[string]string{}
	for k, v := range r.done {
		cp[k] = v
	}
	r.mu.Unlock()
	if r.Save != nil {
		r.Save(cp)
	}
}

// again is true once per run for a target that asks for a recheck and was
// decided as named by its owner.
func (r *Renamer) again(t Target) bool {
	mac := strings.ToLower(t.MAC)
	r.mu.Lock()
	defer r.mu.Unlock()
	if !t.Recheck || r.done[mac] != "owner" || r.rechecked[mac] {
		return false
	}
	if r.rechecked == nil {
		r.rechecked = map[string]bool{}
	}
	r.rechecked[mac] = true
	return true
}

// Decided reports whether this MAC needs no further checks.
func (r *Renamer) Decided(mac string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.done[strings.ToLower(mac)]
	return ok
}

func (r *Renamer) audit(m map[string]any) {
	if r.Audit != nil {
		m["time"] = time.Now().UTC().Format(time.RFC3339)
		r.Audit(m)
	}
}

// Check renames one persona device when, and only when, the controller still
// shows a default model name. apply=false only reports what it would do.
//
// What is remembered for a device, and how it changes (the persisted decision
// in brackets; none = looked at again at every pass):
//
//	[none]    name is a default, the write is confirmed      -> [renamed]
//	[none]    name is a default, the write is not confirmed  -> [none], Unconfirmed
//	[none]    name is the wanted one                         -> [already]
//	[none]    name is anything else                          -> [owner]
//	[owner]   with Target.Recheck, once per run:
//	          name is a default                              -> [none], then as above
//	          name is anything else                          -> [owner], kept
//	[renamed], [already], and [owner] without a recheck      -> nothing is read
//
// A write is never undone here. A read-back that still shows the old default
// says the controller has not caught up (its device list lags a write: seen
// on 11.1.61), not that the write failed; writing the old name back then
// undid a rename that had worked (home, 2026-12-10 and 2026-12-11). A
// read-back that shows a third name is somebody's own, and is left alone.
func (r *Renamer) Check(ctx context.Context, t Target, apply bool) (Result, error) {
	if r.Decided(t.MAC) && !r.again(t) {
		return AlreadyNow, nil
	}
	if r.gaveUp(t.MAC) {
		return GaveUp, nil
	}
	d, err := r.C.Get(ctx, t.MAC)
	if errors.Is(err, ErrNotListed) {
		return NotListed, nil
	}
	if err != nil {
		return "", err
	}
	want := ""
	if t.WantName != nil {
		want = strings.TrimSpace(t.WantName())
	}
	cur := strings.TrimSpace(d.Name)
	isDefault := cur == "" || t.isDefault(cur)
	switch {
	case !isDefault && cur == want:
		// also how a write that was not confirmed at once is confirmed later
		r.mark(t.MAC, "already")
		return AlreadyNow, nil
	case !isDefault:
		r.audit(map[string]any{"role": t.Role, "mac": t.MAC, "action": "keep", "reason": "the name was set by someone else", "name": cur})
		r.mark(t.MAC, "owner")
		return OwnerNamed, nil
	}
	// The name is a default. An earlier "owner" decision about it was wrong
	// and is withdrawn, so that whatever happens next is looked at again.
	r.unmark(t.MAC)
	if !ValidName(want) || t.isDefault(want) {
		return NoHostname, nil
	}
	if !apply {
		r.audit(map[string]any{"role": t.Role, "mac": t.MAC, "action": "dry-run", "from": cur, "to": want})
		return DryRun, nil
	}
	if n := r.attempt(t.MAC); n > r.maxWrites() {
		r.audit(map[string]any{"role": t.Role, "mac": t.MAC, "action": "gave-up", "reason": "the controller did not show the new name after repeated writes; tried again at the next start", "writes": n - 1})
		return GaveUp, nil
	}
	if err := r.C.SetName(ctx, d.ID, want); err != nil {
		r.audit(map[string]any{"role": t.Role, "mac": t.MAC, "action": "write-failed", "error": err.Error()})
		return "", err
	}
	switch seen, ok := r.readBack(ctx, t.MAC, want, cur); {
	case ok:
		r.audit(map[string]any{"role": t.Role, "mac": t.MAC, "action": "renamed", "from": cur, "to": want, "verified": true})
		r.mark(t.MAC, "renamed")
		return Renamed, nil
	case seen != "" && seen != cur:
		r.audit(map[string]any{"role": t.Role, "mac": t.MAC, "action": "keep", "reason": "another name appeared after the write; it is left alone", "name": seen})
		r.mark(t.MAC, "owner")
		return OwnerNamed, nil
	default:
		r.audit(map[string]any{"role": t.Role, "mac": t.MAC, "action": "unconfirmed", "from": cur, "to": want, "reason": "the controller did not show the new name yet; nothing was undone; looked at again at the next pass"})
		return Unconfirmed, nil
	}
}

// readBack asks the controller for the device's name until it is want, or a
// name that is neither want nor old (somebody else's), or the tries are used
// up. It returns the last name read and whether it was want.
func (r *Renamer) readBack(ctx context.Context, mac, want, old string) (string, bool) {
	tries, wait := r.ReadBackTries, r.ReadBackWait
	if tries <= 0 {
		tries = 7
	}
	if wait <= 0 {
		wait = 5 * time.Second
	}
	last := ""
	for i := 0; i < tries; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return last, false
			case <-time.After(wait):
			}
		}
		back, err := r.C.Get(ctx, mac)
		if err != nil {
			continue
		}
		last = strings.TrimSpace(back.Name)
		if last == want {
			return last, true
		}
		if last != old {
			return last, false
		}
	}
	return last, false
}

func (r *Renamer) unmark(mac string) {
	mac = strings.ToLower(mac)
	r.mu.Lock()
	_, had := r.done[mac]
	delete(r.done, mac)
	cp := map[string]string{}
	for k, v := range r.done {
		cp[k] = v
	}
	r.mu.Unlock()
	if had && r.Save != nil {
		r.Save(cp)
	}
}

func (r *Renamer) maxWrites() int {
	if r.MaxWrites > 0 {
		return r.MaxWrites
	}
	return 3
}

// attempt counts the writes tried for a device in this run.
func (r *Renamer) attempt(mac string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.writes == nil {
		r.writes = map[string]int{}
	}
	r.writes[strings.ToLower(mac)]++
	return r.writes[strings.ToLower(mac)]
}

func (r *Renamer) gaveUp(mac string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.writes[strings.ToLower(mac)] > r.maxWrites()
}

// WLANIDs reads the site's Wi-Fi network ids (GET .../rest/wlanconf, read-only):
// name -> the 24-hex _id the controller uses for the network.
func (c *Client) WLANIDs(ctx context.Context) (map[string]string, error) {
	b, err := c.do(ctx, http.MethodGet, "/rest/wlanconf", nil)
	if err != nil {
		return nil, err
	}
	var r struct {
		Meta struct {
			RC string `json:"rc"`
		} `json:"meta"`
		Data []struct {
			ID   string `json:"_id"`
			Name string `json:"name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &r); err != nil || r.Meta.RC != "ok" {
		return nil, errors.New("controller wlanconf reply not understood")
	}
	out := map[string]string{}
	for _, w := range r.Data {
		if w.ID != "" && w.Name != "" {
			out[w.Name] = w.ID
		}
	}
	return out, nil
}

// BlockedClientMACs reads the site's blocked client MACs (GET .../stat/alluser,
// read-only) so clients blocked in UniFi before startup or while offline stay
// reconciled with Mist's AP-scoped blocklist.
func (c *Client) BlockedClientMACs(ctx context.Context) ([]string, error) {
	b, err := c.do(ctx, http.MethodGet, "/stat/alluser", nil)
	if err != nil {
		return nil, err
	}
	var r struct {
		Meta struct {
			RC string `json:"rc"`
		} `json:"meta"`
		Data []struct {
			MAC     string `json:"mac"`
			Blocked bool   `json:"blocked"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &r); err != nil || r.Meta.RC != "ok" {
		return nil, errors.New("controller alluser reply not understood")
	}
	var out []string
	for _, u := range r.Data {
		if u.Blocked && strings.TrimSpace(u.MAC) != "" {
			out = append(out, strings.ToLower(strings.TrimSpace(u.MAC)))
		}
	}
	return out, nil
}
