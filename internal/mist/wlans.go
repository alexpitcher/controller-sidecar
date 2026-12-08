package mist

import (
	"context"
	"encoding/json"
	"net/url"
)

// WLAN holds ONLY the fields of a Mist WLAN that are safe and useful to show
// (spec `wlan`, OpenAPI 2610.1.0). The pre-shared key, RADIUS secrets and
// portal secrets that the same object carries are deliberately not declared,
// so they can never be decoded, printed or logged.
type WLAN struct {
	ID          string          `json:"id"`
	SSID        string          `json:"ssid"`
	Enabled     *bool           `json:"enabled"`
	Bands       []string        `json:"bands"`
	HideSSID    *bool           `json:"hide_ssid"`
	VLANEnabled *bool           `json:"vlan_enabled"`
	VLANID      json.RawMessage `json:"vlan_id"`
	Auth        *struct {
		Type string `json:"type"`
	} `json:"auth"`
}

// GetWLANs lists the site's WLANs (GET /api/v1/sites/{site_id}/wlans/derived
// would include org-level ones; the plain site list is used: the AP's own
// SSIDs also appear in client stats, which `wlan-plan` cross-checks).
func (c *Client) GetWLANs(ctx context.Context) ([]WLAN, error) {
	var out []WLAN
	q := url.Values{}
	if err := c.get(ctx, "/api/v1/sites/"+url.PathEscape(c.site)+"/wlans/derived", q, &out); err != nil {
		return nil, err
	}
	return out, nil
}
