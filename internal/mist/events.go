package mist

import (
	"context"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// GetClientEvents reads the site's per-client events for one AP since a time
// (one read-only request). The body is returned as is for ParseClientEvents.
func (c *Client) GetClientEvents(ctx context.Context, apMAC string, since time.Time, limit int) (json.RawMessage, error) {
	q := url.Values{
		"ap":    {strings.ReplaceAll(apMAC, ":", "")},
		"start": {strconv.FormatInt(since.Unix(), 10)},
		"limit": {strconv.Itoa(limit)},
	}
	return c.GetAny(ctx, "/clients/events/search", q)
}

// ClientEvent is one Mist client event, parsed tolerantly: every field is optional.
type ClientEvent struct {
	Type    string
	MAC     string
	At      time.Time
	SSID    string
	Band    string
	BSSID   string
	Channel int
	RSSI    float64
	// Latencies in milliseconds (0: absent).
	TimeSinceAssocMs float64
	DHCPMs           float64
	DNSMs            float64
}

func num(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return v
		case string:
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				return f
			}
		}
	}
	return 0
}

func str(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
		if v, ok := m[k].(float64); ok {
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
	}
	return ""
}

// eventTime accepts seconds, milliseconds or microseconds since the epoch.
func eventTime(f float64) time.Time {
	switch {
	case f <= 0:
		return time.Time{}
	case f > 1e15:
		return time.UnixMicro(int64(f))
	case f > 1e12:
		return time.UnixMilli(int64(f))
	}
	return time.Unix(int64(f), int64((f-float64(int64(f)))*1e9))
}

func normBand(b string) string {
	switch strings.TrimSpace(b) {
	case "24", "2.4", "2.4GHz", "2.4G":
		return "2.4"
	case "5", "5GHz", "5G":
		return "5"
	case "6", "6GHz", "6G":
		return "6"
	}
	return ""
}

// ParseClientEvents decodes a clients/events/search body ({"results":[...]} or a
// bare array). Rows without a type, a MAC or a time are skipped.
func ParseClientEvents(raw json.RawMessage) []ClientEvent {
	var rows []map[string]any
	var wrapped struct {
		Results []map[string]any `json:"results"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Results != nil {
		rows = wrapped.Results
	} else if json.Unmarshal(raw, &rows) != nil {
		return nil
	}
	var out []ClientEvent
	for _, r := range rows {
		mac, ok := model.NormalizeMAC(str(r, "mac", "client_mac"))
		e := ClientEvent{
			Type: str(r, "type"), MAC: mac, At: eventTime(num(r, "timestamp", "time")),
			SSID: str(r, "ssid"), Band: normBand(str(r, "band")), BSSID: str(r, "bssid"),
			Channel: int(num(r, "channel")), RSSI: num(r, "rssi"),
			TimeSinceAssocMs: num(r, "time_since_assoc"),
			DHCPMs:           num(r, "dhcp_latency") * 1000, // seconds
			DNSMs:            num(r, "dns_latency"),
		}
		if !ok || e.Type == "" || e.At.IsZero() {
			continue
		}
		out = append(out, e)
	}
	return out
}

const attemptWindow = 60 * time.Second

var failStage = map[string]string{
	"CLIENT_ASSOCIATION_FAILURE":    "assoc",
	"CLIENT_REASSOCIATION_FAILURE":  "assoc",
	"CLIENT_AUTHENTICATION_FAILURE": "auth",
	"MARVIS_DHCP_FAILURE":           "ip",
	"CLIENT_DHCP_FAILURE":           "ip",
	"MARVIS_DNS_FAILURE":            "dns",
	"CLIENT_DNS_FAILURE":            "dns",
}

// CorrelateAttempts folds per-client events into association attempts. An attempt
// starts at an authentication (or association) event and takes the IP and DNS
// events that follow within a minute; a failure event is a failed attempt of its
// own. Events of other types are ignored.
func CorrelateAttempts(events []ClientEvent) []model.APAttempt {
	sort.SliceStable(events, func(i, j int) bool { return events[i].At.Before(events[j].At) })
	var out []model.APAttempt
	cur := map[string]int{} // MAC -> index in out of the attempt still collecting
	for _, e := range events {
		i, open := cur[e.MAC]
		if open && e.At.Sub(out[i].At) > attemptWindow {
			open = false
		}
		switch e.Type {
		case "CLIENT_AUTHENTICATED", "CLIENT_AUTH_ASSOCIATION", "CLIENT_AUTH_REASSOCIATION":
			if !open || (e.Type == "CLIENT_AUTHENTICATED" && out[i].AssocMs != 0) {
				out = append(out, model.APAttempt{MAC: e.MAC, At: e.At, Success: true})
				i = len(out) - 1
				cur[e.MAC] = i
			}
			a := &out[i]
			fill(a, e)
			if e.Type == "CLIENT_AUTH_ASSOCIATION" || e.Type == "CLIENT_AUTH_REASSOCIATION" {
				a.AssocMs = e.TimeSinceAssocMs
				a.AssocAt = e.At
			}
		case "CLIENT_IP_ASSIGNED":
			if open {
				out[i].IPMs = e.DHCPMs
				out[i].IPSinceAssocMs = e.TimeSinceAssocMs
			}
		case "CLIENT_DNS_OK":
			if open {
				out[i].DNSMs = e.DNSMs
			}
		default:
			if stage, ok := failStage[e.Type]; ok {
				a := model.APAttempt{MAC: e.MAC, At: e.At, Failure: stage}
				fill(&a, e)
				out = append(out, a)
				delete(cur, e.MAC)
			}
		}
	}
	return out
}

func fill(a *model.APAttempt, e ClientEvent) {
	if e.SSID != "" {
		a.SSID = e.SSID
	}
	if e.Band != "" {
		a.Band = e.Band
	}
	if e.BSSID != "" {
		a.BSSID = e.BSSID
	}
	if e.Channel != 0 {
		a.Channel = e.Channel
	}
	if e.RSSI != 0 {
		a.RSSI = e.RSSI
	}
}
