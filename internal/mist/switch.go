package mist

// Switch data from Mist (for a switch Mist already monitors read-only).
//
// VERIFIED against the Mist OpenAPI spec (mistsys/mist_openapi 2610.1.0):
//   - GET /api/v1/sites/{site_id}/stats/devices?type=switch lists switches with
//     status / uptime / last_seen. The spec's own example has NO per-port array.
//   - GET /api/v1/sites/{site_id}/stats/ports/search?device_type=switch&mac=<mac>
//     returns {results, total, limit, start, end, next}; each result is a
//     stats_switch_port with port_id, up, speed (Mbps), full_duplex, disabled,
//     rx_bytes/tx_bytes (cumulative since the last device reboot),
//     poe_on, poe_disabled, power_draw (W), ... Pagination is a search_after
//     cursor carried in the `next` URL.
//   - The endpoint documents "current or most recent port status and
//     statistics WITHIN THE HOUR": port state here can be up to an hour old.
//
// NOT VERIFIED (needs a probe against a real CX in Mist):
//   - that port_id for AOS-CX is the native name ("1/1/1"); the normalizer
//     matches exactly and refuses to guess otherwise (ErrPortNaming);
//   - how often Mist actually refreshes port stats;
//   - the maximum accepted `limit`.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

var (
	ErrSwitchNotFound = errors.New("mist: configured switch MAC is not in the site's switch list")
	// ErrPortNaming: Mist's port ids do not match the expected native names for
	// at least half of the layout. The poll fails rather than mapping by guess.
	ErrPortNaming = errors.New("mist: switch port ids do not match the expected port names")
)

// SwitchPort is one element of the ports/search results (documented fields only).
type SwitchPort struct {
	PortID      string   `json:"port_id"`
	MAC         string   `json:"mac"` // the switch that reported it
	Up          *bool    `json:"up"`
	Speed       *int     `json:"speed"` // Mbps
	FullDuplex  *bool    `json:"full_duplex"`
	Disabled    *bool    `json:"disabled"`
	RxBytes     *int64   `json:"rx_bytes"`
	TxBytes     *int64   `json:"tx_bytes"`
	PoEOn       *bool    `json:"poe_on"`
	PoEDisabled *bool    `json:"poe_disabled"`
	PowerDraw   *float64 `json:"power_draw"` // watts
	Uplink      *bool    `json:"uplink"`
}

// SwitchStat is one element of stats/devices?type=switch (documented fields only).
type SwitchStat struct {
	MAC      string   `json:"mac"`
	Name     *string  `json:"name"`
	Model    *string  `json:"model"`
	Status   *string  `json:"status"`
	Uptime   *float64 `json:"uptime"`
	LastSeen *float64 `json:"last_seen"`
	// OBSERVED on the real switch 2026-12-06: memory_stat.usage is an integer
	// percent (27 = 27%); cpu_stat has NO usage key, only integer percents
	// idle/user/system/interrupt and load_avg. CPU busy = 100 - idle.
	CPUStat *struct {
		Usage *float64 `json:"usage"` // documented, absent on the real switch
		Idle  *float64 `json:"idle"`
	} `json:"cpu_stat"`
	MemoryStat *struct {
		Usage *float64 `json:"usage"`
	} `json:"memory_stat"`
}

// getDevicePages lists devices of one type, following page/limit until a short
// page, bounded by MaxPages.
func getDevicePages[T any](ctx context.Context, c *Client, deviceType string) ([]T, error) {
	const limit = 100
	var all []T
	for page := 1; page <= MaxPages; page++ {
		var got []T
		q := url.Values{"type": {deviceType}, "limit": {strconv.Itoa(limit)}, "page": {strconv.Itoa(page)}}
		if err := c.get(ctx, "/api/v1/sites/"+url.PathEscape(c.site)+"/stats/devices", q, &got); err != nil {
			return nil, err
		}
		all = append(all, got...)
		if len(got) < limit {
			return all, nil
		}
	}
	return nil, fmt.Errorf("mist: %s device stats exceeded %d pages", deviceType, MaxPages)
}

// GetSwitchStats lists the site's switches.
func (c *Client) GetSwitchStats(ctx context.Context) ([]SwitchStat, error) {
	return getDevicePages[SwitchStat](ctx, c, "switch")
}

type portsPage struct {
	Results []SwitchPort `json:"results"`
	Total   int          `json:"total"`
	Next    string       `json:"next"`
}

// GetSwitchPorts returns the port records of one switch. Paging follows the
// search_after cursor from the `next` URL: only the cursor VALUE is taken,
// never the URL itself, so a hostile reply cannot redirect the token.
func (c *Client) GetSwitchPorts(ctx context.Context, switchMAC string) ([]SwitchPort, error) {
	mac, ok := model.NormalizeMAC(switchMAC)
	if !ok {
		return nil, errors.New("mist: bad switch MAC")
	}
	bare := strings.ReplaceAll(mac, ":", "")
	var all []SwitchPort
	cursor := ""
	for page := 0; page < MaxPages; page++ {
		q := url.Values{"device_type": {"switch"}, "mac": {bare}, "limit": {"100"}}
		if cursor != "" {
			q.Set("search_after", cursor)
		}
		var pg portsPage
		if err := c.get(ctx, "/api/v1/sites/"+url.PathEscape(c.site)+"/stats/ports/search", q, &pg); err != nil {
			return nil, err
		}
		all = append(all, pg.Results...)
		if pg.Next == "" || len(pg.Results) == 0 {
			return all, nil
		}
		nu, err := url.Parse(pg.Next)
		if err != nil {
			return nil, fmt.Errorf("mist: ports search: unusable next link")
		}
		next := nu.Query().Get("search_after")
		if next == "" || next == cursor {
			return all, nil // no (new) cursor: end of results
		}
		cursor = next
	}
	return nil, fmt.Errorf("mist: ports search exceeded %d pages", MaxPages)
}

// SwitchResult is a normalized switch snapshot plus what could not be placed.
type SwitchResult struct {
	Snapshot model.SwitchSnapshot
	// Unmatched lists expected ports for which Mist reported no record
	// (their state is unavailable, not down).
	Unmatched []string
	Warnings  []string
}

// NormalizeSwitch maps Mist port records onto the expected layout by EXACT
// port_id match. It never renames or guesses: if at least half of the layout
// is missing the poll fails with ErrPortNaming and a sample of what Mist
// called its ports, so the operator can see the real naming.
func NormalizeSwitch(stats []SwitchStat, ports []SwitchPort, switchMAC string, layout []model.PortSpec, source string, now time.Time) (SwitchResult, error) {
	want, ok := model.NormalizeMAC(switchMAC)
	if !ok {
		return SwitchResult{}, errors.New("mist: bad switch MAC")
	}
	var dev *SwitchStat
	for i := range stats {
		if got, ok := model.NormalizeMAC(stats[i].MAC); ok && got == want {
			dev = &stats[i]
			break
		}
	}
	if dev == nil {
		return SwitchResult{}, ErrSwitchNotFound
	}

	byID := map[string]SwitchPort{}
	for _, p := range ports {
		if m, ok := model.NormalizeMAC(p.MAC); ok && m != want && p.MAC != "" {
			continue // another switch's record (defence against a loose filter)
		}
		byID[p.PortID] = p
	}
	var res SwitchResult
	snap := model.SwitchSnapshot{Source: source, Provenance: "live Mist API (switch ports)", ObservedAt: now, Health: model.SourceOK}
	if dev.Status != nil {
		switch *dev.Status {
		case "connected":
			snap.Connected = model.Some(true)
		case "disconnected":
			snap.Connected = model.Some(false)
		}
	}
	if dev.Name != nil {
		snap.Hostname = *dev.Name
	}
	if dev.Uptime != nil && *dev.Uptime >= 0 {
		snap.UptimeSec = model.Some(int64(*dev.Uptime))
	}
	if dev.CPUStat != nil {
		switch {
		case dev.CPUStat.Idle != nil && *dev.CPUStat.Idle >= 0 && *dev.CPUStat.Idle <= 100:
			snap.CPUPct = model.Some(100 - *dev.CPUStat.Idle)
		case dev.CPUStat.Usage != nil:
			snap.CPUPct = model.Some(*dev.CPUStat.Usage)
		}
	}
	if dev.MemoryStat != nil && dev.MemoryStat.Usage != nil {
		snap.MemPct = model.Some(*dev.MemoryStat.Usage)
	}
	if dev.LastSeen != nil {
		snap.DeviceLastSeen = time.Unix(int64(*dev.LastSeen), 0).UTC()
	}

	for _, spec := range layout {
		port := model.Port{NativeID: spec.NativeID, Kind: spec.Kind}
		mp, found := byID[spec.NativeID]
		if !found {
			res.Unmatched = append(res.Unmatched, spec.NativeID)
			snap.Ports = append(snap.Ports, port)
			continue
		}
		if mp.Up != nil {
			port.LinkUp = model.Some(*mp.Up)
		}
		if mp.Disabled != nil {
			port.AdminUp = model.Some(!*mp.Disabled)
		}
		if mp.FullDuplex != nil {
			port.FullDuplex = model.Some(*mp.FullDuplex)
		}
		// speed only means something while the link is up
		if mp.Speed != nil && *mp.Speed > 0 && mp.Up != nil && *mp.Up {
			port.SpeedMbps = model.Some(int64(*mp.Speed))
		}
		// Mist reports literal 0 byte counters for ports that are down and have
		// never carried traffic, where a direct AOS-CX read omits them (the read-only commission,
		// real gear, 2026-12-06). A zero counter on a down port is therefore
		// "no data", not a measurement; a down port with non-zero (historical)
		// counters keeps them, as the CX does.
		down := mp.Up != nil && !*mp.Up
		if mp.RxBytes != nil && !(down && *mp.RxBytes == 0 && (mp.TxBytes == nil || *mp.TxBytes == 0)) {
			port.RxBytes = model.Some(*mp.RxBytes)
		}
		if mp.TxBytes != nil && !(down && *mp.TxBytes == 0 && (mp.RxBytes == nil || *mp.RxBytes == 0)) {
			port.TxBytes = model.Some(*mp.TxBytes)
		}
		if mp.PoEOn != nil || mp.PoEDisabled != nil || mp.PowerDraw != nil {
			poe := &model.PoE{}
			switch {
			case mp.PoEDisabled != nil && *mp.PoEDisabled:
				poe.Status = model.Some(model.PoEStatus("disabled"))
			case mp.PoEOn != nil && *mp.PoEOn:
				poe.Status = model.Some(model.PoEStatus("delivering"))
			}
			// poe_on=false with PoE not disabled could be searching, denied or
			// absent: Mist does not say, so the status stays unavailable.
			if mp.PowerDraw != nil {
				poe.DrawnWatts = model.Some(*mp.PowerDraw)
			}
			port.PoE = poe
		}
		snap.Ports = append(snap.Ports, port)
	}
	sort.Strings(res.Unmatched)
	res.Snapshot = snap

	if len(layout) > 0 && len(res.Unmatched)*2 >= len(layout) {
		ids := make([]string, 0, len(ports))
		for _, p := range ports {
			ids = append(ids, p.PortID)
		}
		sort.Strings(ids)
		if len(ids) > 6 {
			ids = ids[:6]
		}
		return res, fmt.Errorf("%w: %d of %d expected ports have no record (Mist reported %d ports, e.g. %q)", ErrPortNaming, len(res.Unmatched), len(layout), len(ports), ids)
	}
	if len(res.Unmatched) > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%d expected port(s) have no Mist record (state unknown, not down): %v", len(res.Unmatched), res.Unmatched))
	}
	return res, nil
}
