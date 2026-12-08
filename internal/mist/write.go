package mist

// Owner-approved AP write path (AGENTS.md "Write access", 2026-11-14), limited
// to ONE operation on ONE device: the AP's indicator-LED setting.
//
//	PUT /api/v1/sites/{site_id}/devices/{device_id}   {"led": {"enabled": true|false, "brightness": 0..255}}
//	PUT /api/v1/sites/{site_id}/devices/{device_id}   {"led": null}      (only to restore a device that already carried a literal null)
//
// Endpoint and field names are from the official Mist OpenAPI specification
// (mistsys/mist_openapi 2610.1.0, operation updateSiteDevice, schema
// device_ap.led: enabled boolean default true, brightness integer 0 to 255).
// The specification does not say whether this PUT merges into the existing
// device configuration or replaces it, and it does not say how to remove a
// device-level setting. Observed on the real AP on 2026-11-14: the PUT merges
// (all other settings unchanged), and {"led": null} is stored as a literal null
// key rather than deleting it, which leaves the AP's effective LED undefined in
// its live stats. So null is never used to clear a setting (see
// internal/writeguard/ap.go). The writeguard checks every write by reading the
// device back.
//
// The transport predicate below is the last line of defence: it refuses every
// other path, device, method, query string and body shape no matter who calls.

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

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

var deviceIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidDeviceID reports whether s looks like a Mist device UUID.
func ValidDeviceID(s string) bool { return deviceIDRe.MatchString(s) }

// ValidLEDBody reports whether b is exactly one of the two permitted PUT
// bodies: {"led": null} or {"led": {"enabled": bool and/or "brightness": 0..255}}
// with no other keys anywhere.
func ValidLEDBody(b []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(b))
	var top map[string]json.RawMessage
	if dec.Decode(&top) != nil || dec.More() || len(top) != 1 {
		return false
	}
	raw, ok := top["led"]
	if !ok {
		return false
	}
	if strings.TrimSpace(string(raw)) == "null" {
		return true
	}
	d2 := json.NewDecoder(bytes.NewReader(raw))
	d2.DisallowUnknownFields()
	var led struct {
		Enabled    *bool `json:"enabled"`
		Brightness *int  `json:"brightness"`
	}
	if d2.Decode(&led) != nil || d2.More() {
		return false
	}
	if led.Enabled == nil && led.Brightness == nil {
		return false
	}
	return led.Brightness == nil || (*led.Brightness >= 0 && *led.Brightness <= 255)
}

// LEDPUTAllowed admits exactly one PUT: the LED body shapes above, to the one
// configured site and device, with no query string.
func LEDPUTAllowed(site, device string) func(*http.Request) bool {
	want := "/api/v1/sites/" + url.PathEscape(site) + "/devices/" + device
	return func(r *http.Request) bool {
		if r.Method != http.MethodPut || r.URL.RawQuery != "" || r.URL.EscapedPath() != want || r.GetBody == nil {
			return false
		}
		rc, err := r.GetBody()
		if err != nil {
			return false
		}
		defer rc.Close()
		b, err := io.ReadAll(io.LimitReader(rc, 1024))
		return err == nil && ValidLEDBody(b)
	}
}

// DeviceRaw is one device object kept key by key, so unrelated settings can be
// compared byte-for-byte before and after a write without modelling them.
type DeviceRaw map[string]json.RawMessage

func (c *Client) devicePath(id string) string {
	return "/api/v1/sites/" + url.PathEscape(c.site) + "/devices/" + url.PathEscape(id)
}

// FindAPDeviceID returns the Mist device ID of the AP with the given MAC.
func (c *Client) FindAPDeviceID(ctx context.Context, mac string) (string, error) {
	want, ok := model.NormalizeMAC(mac)
	if !ok {
		return "", errors.New("mist: bad AP MAC")
	}
	var devs []DeviceRaw
	q := url.Values{"type": {"ap"}, "limit": {"100"}}
	if err := c.get(ctx, "/api/v1/sites/"+url.PathEscape(c.site)+"/devices", q, &devs); err != nil {
		return "", err
	}
	found := ""
	for _, d := range devs {
		var m, id string
		if json.Unmarshal(d["mac"], &m) != nil || json.Unmarshal(d["id"], &id) != nil {
			continue
		}
		if n, ok := model.NormalizeMAC(m); ok && n == want {
			if found != "" {
				return "", errors.New("mist: more than one AP matches the configured MAC")
			}
			found = id
		}
	}
	if found == "" || !deviceIDRe.MatchString(found) {
		return "", errors.New("mist: the configured AP was not found in the site's devices")
	}
	return found, nil
}

// GetDevice reads one device's configuration (GET only).
func (c *Client) GetDevice(ctx context.Context, id string) (DeviceRaw, error) {
	var d DeviceRaw
	if err := c.get(ctx, c.devicePath(id), nil, &d); err != nil {
		return nil, err
	}
	return d, nil
}

// GetAPStatRaw reads one AP's live stats, which carry the effective LED state.
func (c *Client) GetAPStatRaw(ctx context.Context, id string) (DeviceRaw, error) {
	var d DeviceRaw
	p := "/api/v1/sites/" + url.PathEscape(c.site) + "/stats/devices/" + url.PathEscape(id)
	if err := c.get(ctx, p, nil, &d); err != nil {
		return nil, err
	}
	return d, nil
}

// PutLED sends one LED PUT (led is `null` or a {"enabled":..,"brightness":..}
// object). Only available on a client created with Options.AllowLEDWrite for
// this device; the transport enforces the shape. Success is HTTP 200.
func (c *Client) PutLED(ctx context.Context, id string, led json.RawMessage) error {
	if err := c.spend(); err != nil {
		return err
	}
	body, err := json.Marshal(map[string]json.RawMessage{"led": led})
	if err != nil {
		return err
	}
	u := *c.base
	u.Path = c.devicePath(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), bytes.NewReader(body))
	if err != nil {
		return scrub(err)
	}
	req.Header.Set("Authorization", "Token "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return scrub(err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
		return nil
	case resp.StatusCode == http.StatusTooManyRequests:
		return &RateLimitedError{}
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ErrAuth
	}
	// Mist error bodies are small API messages; keep a short prefix so a
	// rejected field (for example null) is diagnosable. They carry no token.
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 160))
	return fmt.Errorf("mist: PUT /api/v1/sites/{site_id}/devices/{device_id} led: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(b)))
}
