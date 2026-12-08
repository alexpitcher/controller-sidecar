package mist

// Owner-approved AP radio write path (2026-12-06): ONE setting of ONE band of
// ONE AP device per request, sent as a read-modify-write of the device's whole
// `radio_config` object, because the Mist OpenAPI does not say whether a PUT
// merges NESTED objects and a partial radio_config could wipe other bands.
//
//	PUT /api/v1/sites/{site_id}/devices/{device_id}   {"radio_config": { ...existing, one leaf changed... }}
//
// Schema (mistsys/mist_openapi 2610.1.0): ap_radio keys and the per-band
// objects band_24/band_5/band_6 with channel, power, bandwidth, disabled and
// others. The transport predicate admits only bodies whose keys are all in the
// schema and whose channel/power/bandwidth/disabled values are in range; the
// writer in internal/writeguard/ap_radio.go enforces that exactly one leaf
// differs and verifies by read-back.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

var radioTopKeys = map[string]bool{
	"allow_rrm_disable": true, "ant_gain_24": true, "ant_gain_5": true, "ant_gain_6": true, "antenna_mode": true,
	"antenna_select": true, "band_24": true, "band_24_usage": true, "band_5": true, "band_5_on_24_radio": true,
	"band_6": true, "full_automatic_rrm": true, "indoor_use": true, "rrm_managed": true, "scanning_enabled": true,
}

var radioBandKeys = map[string]bool{
	"allow_rrm_disable": true, "ant_gain": true, "antenna_beam_pattern": true, "antenna_mode": true, "bandwidth": true,
	"channel": true, "channels": true, "disabled": true, "power": true, "power_max": true, "power_min": true,
	"preamble": true, "standard_power": true,
}

// ValidRadioBody reports whether b is {"radio_config": {...}} with only schema
// keys and in-range values for the four settings this project writes.
func ValidRadioBody(b []byte) bool {
	if len(b) > 8192 {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	var top map[string]json.RawMessage
	if dec.Decode(&top) != nil || dec.More() || len(top) != 1 {
		return false
	}
	raw, ok := top["radio_config"]
	if !ok {
		return false
	}
	var rc map[string]json.RawMessage
	if json.Unmarshal(raw, &rc) != nil {
		return false
	}
	for k, v := range rc {
		if !radioTopKeys[k] {
			return false
		}
		if k == "band_24" || k == "band_5" || k == "band_6" || k == "band_5_on_24_radio" {
			var band map[string]json.RawMessage
			if json.Unmarshal(v, &band) != nil {
				return false
			}
			for bk, bv := range band {
				if !radioBandKeys[bk] || !radioLeafOK(bk, bv) {
					return false
				}
			}
		}
	}
	return true
}

func radioLeafOK(key string, raw json.RawMessage) bool {
	null := strings.TrimSpace(string(raw)) == "null"
	switch key {
	case "channel":
		var n int
		return null || (json.Unmarshal(raw, &n) == nil && n >= 0 && n <= 233)
	case "power", "power_max", "power_min":
		var n int
		return null || (json.Unmarshal(raw, &n) == nil && n >= 0 && n <= 30)
	case "bandwidth":
		var n int
		if json.Unmarshal(raw, &n) != nil {
			return false
		}
		return n == 0 || n == 20 || n == 40 || n == 80 || n == 160 || n == 240 || n == 320
	case "disabled":
		var b bool
		return json.Unmarshal(raw, &b) == nil
	}
	return true // other keys are only ever passed through unchanged by the writer
}

// RadioPUTAllowed admits the radio body to the one configured site and device.
func RadioPUTAllowed(site, device string) func(*http.Request) bool {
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
		b, err := io.ReadAll(io.LimitReader(rc, 8193))
		return err == nil && ValidRadioBody(b)
	}
}

// PutRadioConfig sends one radio PUT (the whole radio_config object). Only on
// a client created with Options.AllowRadioWrite for this device. HTTP 200.
func (c *Client) PutRadioConfig(ctx context.Context, id string, radioConfig json.RawMessage) error {
	if err := c.spend(); err != nil {
		return err
	}
	body, err := json.Marshal(map[string]json.RawMessage{"radio_config": radioConfig})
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
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 160))
	return fmt.Errorf("mist: PUT device radio_config: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(b)))
}
