package mist

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// WiredClient is one element of GET /api/v1/sites/{site_id}/wired_clients/search
// (operation searchSiteWiredClients; schema wired_client_response, Mist OpenAPI
// 2610.1.0, fetched 2026-12-06). Only documented fields are declared.
type WiredClient struct {
	MAC          string          `json:"mac"`
	IP           string          `json:"ip"`
	VLAN         json.RawMessage `json:"vlan"`
	PortID       string          `json:"port_id"`
	DeviceMAC    json.RawMessage `json:"device_mac"` // documented as a list of the switch MACs the client is seen on; a string is accepted too
	DHCPHostname string          `json:"dhcp_hostname"`
	DHCPFQDN     string          `json:"dhcp_fqdn"`
	VendorClass  string          `json:"dhcp_vendor_class_identifier"`
	AuthState    string          `json:"auth_state"`
	AuthMethod   string          `json:"auth_method"`
	Timestamp    *float64        `json:"timestamp"`
	Hostname     string          `json:"-"`
}

// UnmarshalJSON accepts the real reply, observed 2026-12-06: port_id, ip,
// hostname and vlan are LISTS (every value the client has had), and the
// scalar last_port_id, last_ip, last_hostname and last_vlan name the current
// one. A plain scalar (the documented form) is accepted too. The current
// value wins; otherwise the last list element.
func (w *WiredClient) UnmarshalJSON(b []byte) error {
	var r map[string]json.RawMessage
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			raw, ok := r[k]
			if !ok {
				continue
			}
			var s string
			if json.Unmarshal(raw, &s) == nil && s != "" {
				return s
			}
			var l []string
			if json.Unmarshal(raw, &l) == nil && len(l) > 0 {
				return l[len(l)-1]
			}
		}
		return ""
	}
	w.MAC = str("mac", "client_mac")
	w.IP = str("last_ip", "ip")
	w.PortID = str("last_port_id", "port_id")
	w.Hostname = str("last_hostname", "hostname")
	w.DHCPHostname = str("dhcp_hostname")
	if w.DHCPHostname == "" {
		w.DHCPHostname = w.Hostname
	}
	w.DHCPFQDN = str("dhcp_fqdn")
	w.VendorClass = str("dhcp_vendor_class_identifier")
	w.AuthState, w.AuthMethod = str("auth_state"), str("auth_method")
	w.DeviceMAC = r["device_mac"]
	w.VLAN = r["last_vlan"]
	if len(w.VLAN) == 0 || string(w.VLAN) == "null" {
		w.VLAN = r["vlan"]
	}
	w.Timestamp = nil
	if raw, ok := r["timestamp"]; ok {
		var f float64
		if json.Unmarshal(raw, &f) == nil {
			w.Timestamp = &f
		}
	}
	return nil
}

// WiredClientsResult carries one page walk of the search.
type WiredClientsResult struct {
	Clients   []WiredClient
	Truncated bool // the page limit was reached before the results ended
}

// GetWiredClients searches the site's wired clients seen on one switch. The
// endpoint pages with `next`; the walk is bounded by MaxPages.
func (c *Client) GetWiredClients(ctx context.Context, switchMAC string) (WiredClientsResult, error) {
	mac, ok := model.NormalizeMAC(switchMAC)
	if !ok {
		return WiredClientsResult{}, ErrSwitchNotFound
	}
	var res WiredClientsResult
	q := url.Values{"device_mac": {bareMAC(mac)}, "limit": {"1000"}}
	for page := 0; page < MaxPages; page++ {
		var env struct {
			Results []WiredClient `json:"results"`
			Next    string        `json:"next"`
		}
		if err := c.get(ctx, "/api/v1/sites/"+url.PathEscape(c.site)+"/wired_clients/search", q, &env); err != nil {
			return res, err
		}
		res.Clients = append(res.Clients, env.Results...)
		if env.Next == "" || len(env.Results) == 0 {
			return res, nil
		}
		// Mist's `next` is a relative URL carrying a search_after cursor.
		u, err := url.Parse(env.Next)
		if err != nil {
			return res, nil
		}
		sa := u.Query().Get("search_after")
		if sa == "" {
			return res, nil
		}
		q.Set("search_after", sa)
	}
	res.Truncated = true
	return res, nil
}

func bareMAC(m string) string {
	b := make([]byte, 0, 12)
	for i := 0; i < len(m); i++ {
		if m[i] != ':' {
			b = append(b, m[i])
		}
	}
	return string(b)
}

// VLANInt reads the documented vlan (a number, or a numeric string).
func (w WiredClient) VLANInt() (int, bool) {
	var n int
	if json.Unmarshal(w.VLAN, &n) == nil {
		return n, true
	}
	var s string
	if json.Unmarshal(w.VLAN, &s) == nil {
		if v, err := strconv.Atoi(s); err == nil {
			return v, true
		}
	}
	var l []int
	if json.Unmarshal(w.VLAN, &l) == nil && len(l) > 0 {
		return l[len(l)-1], true
	}
	return 0, false
}
