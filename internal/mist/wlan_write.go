package mist

// Owner-approved WLAN experiments (2026-12-06: test SSIDs may be
// changed, test SSIDs may be created). The transport admits exactly:
//
//	POST   /api/v1/sites/{site}/wlans        a TEST WLAN: ssid hpen-test-*, hidden, on a test VLAN
//	                                         (3900-3999), open auth, applied to the one AP
//	PUT    /api/v1/sites/{site}/wlans/{id}   for an id the writer registered, keys limited to
//	                                         enabled, hide_ssid, vlan_enabled, vlan_id, bands, max_num_clients
//	DELETE /api/v1/sites/{site}/wlans/{id}   only an id the writer registered as created by this tool
//
// The writer (internal/writeguard/wlan.go) registers an id only after reading the
// WLAN and checking its SSID starts with hpen-test- (edit, delete).
// Endpoints and fields are from the Mist OpenAPI 2610.1.0 (createSiteWlan,
// updateSiteWlan, deleteSiteWlan; schema wlan). A WLAN that comes from an
// organisation template (for_site false) is not editable at site level and is
// refused with that reason. The pre-shared key is never decoded, printed or
// logged, and `auth` cannot be changed through the PUT shape.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var wlanIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// TestSSIDPrefix is the only SSID prefix a created WLAN may carry.
const TestSSIDPrefix = "hpen-test-"

// WLANEditKeys are the only keys a PUT may carry.
var wlanEditKeys = map[string]bool{
	"enabled": true, "hide_ssid": true, "vlan_enabled": true, "vlan_id": true,
	"bands": true, "max_num_clients": true,
	"isolation": true, "disable_uapsd": true, "roam_mode": true,
}

func validBands(raw json.RawMessage) bool {
	var l []string
	if json.Unmarshal(raw, &l) != nil || len(l) == 0 || len(l) > 3 {
		return false
	}
	for _, b := range l {
		if b != "24" && b != "5" && b != "6" {
			return false
		}
	}
	return true
}

// ValidWLANEditBody reports whether b is a permitted PUT body.
func ValidWLANEditBody(b []byte) bool {
	var m map[string]json.RawMessage
	if len(b) > 1024 || json.Unmarshal(b, &m) != nil || len(m) == 0 {
		return false
	}
	for k, v := range m {
		if !wlanEditKeys[k] {
			return false
		}
		switch k {
		case "enabled", "hide_ssid", "vlan_enabled", "isolation", "disable_uapsd":
			var x bool
			if json.Unmarshal(v, &x) != nil {
				return false
			}
		case "roam_mode":
			var s string
			if json.Unmarshal(v, &s) != nil || (s != "NONE" && s != "11r") {
				return false
			}
		case "vlan_id":
			var n int
			if json.Unmarshal(v, &n) != nil || n < 1 || n > 4094 {
				return false
			}
		case "max_num_clients":
			var n int
			if json.Unmarshal(v, &n) != nil || n < 0 || n > 512 {
				return false
			}
		case "bands":
			if !validBands(v) {
				return false
			}
		}
	}
	return true
}

// ValidWLANCreateBody reports whether b creates a harmless test WLAN.
func ValidWLANCreateBody(b []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var v struct {
		SSID        string          `json:"ssid"`
		Enabled     *bool           `json:"enabled"`
		HideSSID    *bool           `json:"hide_ssid"`
		VLANEnabled *bool           `json:"vlan_enabled"`
		VLANID      *int            `json:"vlan_id"`
		Bands       json.RawMessage `json:"bands"`
		ApplyTo     string          `json:"apply_to"`
		APIDs       []string        `json:"ap_ids"`
		Auth        *struct {
			Type string `json:"type"`
		} `json:"auth"`
	}
	if len(b) > 2048 || dec.Decode(&v) != nil || dec.More() {
		return false
	}
	if !strings.HasPrefix(v.SSID, TestSSIDPrefix) || len(v.SSID) > 32 {
		return false
	}
	// hidden, open, on a test VLAN with no gateway behind it, on one AP: it
	// cannot carry real traffic anywhere
	if v.HideSSID == nil || !*v.HideSSID || v.VLANEnabled == nil || !*v.VLANEnabled || v.VLANID == nil || *v.VLANID < 3900 || *v.VLANID > 3999 {
		return false
	}
	if v.Auth == nil || v.Auth.Type != "open" || v.ApplyTo != "aps" || len(v.APIDs) != 1 || !deviceIDRe.MatchString(v.APIDs[0]) || !validBands(v.Bands) {
		return false
	}
	return true
}

// ValidLabWLANCreateBody reports whether b creates a WLAN on a LAB-OWNED AP
// (owner, 2026-12-07): any SSID name, visible or hidden, open authentication
// only (a pre-shared key is not carried by this path yet), optional VLAN, on
// exactly one AP. Unknown fields are refused.
func ValidLabWLANCreateBody(b []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var v struct {
		SSID        string          `json:"ssid"`
		Enabled     *bool           `json:"enabled"`
		HideSSID    *bool           `json:"hide_ssid"`
		VLANEnabled *bool           `json:"vlan_enabled"`
		VLANID      *int            `json:"vlan_id"`
		Bands       json.RawMessage `json:"bands"`
		ApplyTo     string          `json:"apply_to"`
		APIDs       []string        `json:"ap_ids"`
		Auth        *struct {
			Type     string   `json:"type"`
			PSK      string   `json:"psk"`
			Pairwise []string `json:"pairwise"`
		} `json:"auth"`
	}
	if len(b) > 2048 || dec.Decode(&v) != nil || dec.More() {
		return false
	}
	if v.SSID == "" || len(v.SSID) > 32 || v.Enabled == nil || v.HideSSID == nil {
		return false
	}
	if v.VLANID != nil && (*v.VLANID < 1 || *v.VLANID > 4094 || v.VLANEnabled == nil) {
		return false
	}
	authOK := v.Auth != nil && ((v.Auth.Type == "open" && v.Auth.PSK == "" && len(v.Auth.Pairwise) == 0) ||
		(v.Auth.Type == "psk" && len(v.Auth.PSK) >= 8 && len(v.Auth.PSK) <= 63 && okPairwise(v.Auth.Pairwise)))
	return authOK && v.ApplyTo == "aps" && len(v.APIDs) == 1 && deviceIDRe.MatchString(v.APIDs[0]) && validBands(v.Bands)
}

// wlanPUTAllowed et al. consult the client's registered ids.
func (c *Client) wlanWriteAllowed(site string) func(*http.Request) bool {
	base := "/api/v1/sites/" + url.PathEscape(site) + "/wlans"
	return func(r *http.Request) bool {
		if r.URL.RawQuery != "" || (r.Method != http.MethodDelete && r.GetBody == nil) {
			return false
		}
		p := r.URL.EscapedPath()
		var body []byte
		if r.GetBody != nil {
			if rc, err := r.GetBody(); err == nil {
				body, _ = io.ReadAll(io.LimitReader(rc, 4096))
				rc.Close()
			}
		}
		switch r.Method {
		case http.MethodPost:
			return p == base && (ValidWLANCreateBody(body) || (c.lab && ValidLabWLANCreateBody(body)))
		case http.MethodPut:
			id := strings.TrimPrefix(p, base+"/")
			return strings.HasPrefix(p, base+"/") && wlanIDRe.MatchString(id) && c.wlanEditOK(id) && (ValidWLANEditBody(body) || (c.lab && ValidLabAuthEditBody(body)))
		case http.MethodDelete:
			id := strings.TrimPrefix(p, base+"/")
			return strings.HasPrefix(p, base+"/") && wlanIDRe.MatchString(id) && c.wlanDeleteOK(id)
		}
		return false
	}
}

func (c *Client) wlanEditOK(id string) bool {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.wlanEdit[id]
}
func (c *Client) wlanDeleteOK(id string) bool {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.wlanDel[id]
}

// AllowWLANEdit registers a WLAN id as editable. The caller must have read the
// WLAN and checked its SSID first.
func (c *Client) AllowWLANEdit(id string) error {
	if !wlanIDRe.MatchString(id) {
		return errors.New("mist: not a WLAN id")
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.wlanEdit == nil {
		c.wlanEdit = map[string]bool{}
	}
	c.wlanEdit[id] = true
	return nil
}

// AllowWLANDelete registers a WLAN id as deletable (and editable): only for a
// WLAN this tool created or whose SSID starts with hpen-test-.
func (c *Client) AllowWLANDelete(id string) error {
	if err := c.AllowWLANEdit(id); err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.wlanDel == nil {
		c.wlanDel = map[string]bool{}
	}
	c.wlanDel[id] = true
	return nil
}

func (c *Client) wlanCall(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	if err := c.spend(); err != nil {
		return nil, err
	}
	u := *c.base
	u.Path = path
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rdr)
	if err != nil {
		return nil, scrub(err)
	}
	req.Header.Set("Authorization", "Token "+c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, scrub(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated:
		return b, nil
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, &RateLimitedError{}
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, ErrAuth
	}
	msg := strings.TrimSpace(string(b))
	if len(msg) > 160 {
		msg = msg[:160]
	}
	return nil, fmt.Errorf("mist: %s WLAN: HTTP %d %s", method, resp.StatusCode, msg)
}

func (c *Client) wlansPath() string { return "/api/v1/sites/" + url.PathEscape(c.site) + "/wlans" }

// CreateWLAN creates a test WLAN and returns its id.
func (c *Client) CreateWLAN(ctx context.Context, body []byte) (string, error) {
	b, err := c.wlanCall(ctx, http.MethodPost, c.wlansPath(), body)
	if err != nil {
		return "", err
	}
	var v struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(b, &v) != nil || !wlanIDRe.MatchString(v.ID) {
		return "", errors.New("mist: the create reply carried no WLAN id")
	}
	return v.ID, nil
}

// PutWLAN updates a registered WLAN (the transport enforces the shape).
func (c *Client) PutWLAN(ctx context.Context, id string, body []byte) error {
	_, err := c.wlanCall(ctx, http.MethodPut, c.wlansPath()+"/"+id, body)
	return err
}

// DeleteWLAN deletes a registered test WLAN.
func (c *Client) DeleteWLAN(ctx context.Context, id string) error {
	_, err := c.wlanCall(ctx, http.MethodDelete, c.wlansPath()+"/"+id, nil)
	return err
}

// GetWLANRaw reads one WLAN as raw JSON (GET). The pre-shared key is in the
// body: callers extract the fields they need and never print the rest.
func (c *Client) GetWLANRaw(ctx context.Context, id string) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := c.get(ctx, c.wlansPath()+"/"+id, nil, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// okPairwise accepts exactly the three sets a managed WLAN may use: WPA2,
// WPA2/WPA3 transition, WPA3 (never WPA1 or TKIP).
func okPairwise(p []string) bool {
	switch strings.Join(p, ",") {
	case "wpa2-ccmp", "wpa2-ccmp,wpa3", "wpa3":
		return true
	}
	return false
}

// ValidLabAuthEditBody is the one auth edit a lab-owned WLAN may receive: a PSK
// with an allowed pairwise set, or back to open (the revert of a PSK edit).
func ValidLabAuthEditBody(b []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var v struct {
		Auth *struct {
			Type     string   `json:"type"`
			PSK      string   `json:"psk"`
			Pairwise []string `json:"pairwise"`
		} `json:"auth"`
	}
	if len(b) > 512 || dec.Decode(&v) != nil || dec.More() || v.Auth == nil {
		return false
	}
	switch v.Auth.Type {
	case "open":
		return v.Auth.PSK == "" && len(v.Auth.Pairwise) == 0
	case "psk":
		return len(v.Auth.PSK) >= 8 && len(v.Auth.PSK) <= 63 && okPairwise(v.Auth.Pairwise)
	}
	return false
}
