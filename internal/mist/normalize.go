package mist

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

var ErrAPNotFound = errors.New("mist: configured AP MAC is not in the site's AP list")

// NormalizeOptions tune attribution.
type NormalizeOptions struct {
	// IncludeNames copies client hostnames (telemetry.include_real_client_names).
	IncludeNames bool
	// MaxClientAge drops clients whose last_seen is older than this, because
	// stats/clients is not documented to return only currently-associated
	// clients. Zero disables the check.
	MaxClientAge time.Duration
}

func find(stats []APStat, mac string) (APStat, bool) {
	want, ok := model.NormalizeMAC(mac)
	if !ok {
		return APStat{}, false
	}
	for _, s := range stats {
		if got, ok := model.NormalizeMAC(s.MAC); ok && got == want {
			return s, true
		}
	}
	return APStat{}, false
}

// bandOf maps Mist's radio `usage` / client `band` strings to "2.4","5","6".
func bandOf(s string) (string, bool) {
	switch {
	case s == "24":
		return "2.4", true
	case s == "5" || strings.HasPrefix(s, "5-"):
		return "5", true
	case s == "6" || strings.HasPrefix(s, "6-"):
		return "6", true
	}
	return "", false
}

func opt[T any](p *T) model.Optional[T] {
	if p == nil {
		return model.None[T]()
	}
	return model.Some(*p)
}

// NormalizeAP builds the canonical snapshot for ONE AP out of the site-wide
// lists. A site-wide client list is not an AP's station list (docs/06): only
// clients whose ap_mac equals apMAC are kept.
func NormalizeAP(stats []APStat, clients []WirelessClient, apMAC, source string, now time.Time, o NormalizeOptions) (model.APSnapshot, error) {
	ap, ok := find(stats, apMAC)
	if !ok {
		return model.APSnapshot{}, ErrAPNotFound
	}
	snap := model.APSnapshot{Source: source, Provenance: "live Mist API", ObservedAt: now, Health: model.SourceOK}
	snap.DeviceID = ap.ID
	if ip := net.ParseIP(strings.TrimSpace(ap.IP)).To4(); ip != nil && !ip.IsUnspecified() {
		snap.IP = ip.String()
	}
	if ap.CPUUtil != nil && *ap.CPUUtil >= 0 && *ap.CPUUtil <= 100 {
		snap.CPUPct = model.Some(*ap.CPUUtil)
	}
	if ap.MemUsedKB != nil && ap.MemTotalKB != nil && *ap.MemTotalKB > 0 && *ap.MemUsedKB >= 0 && *ap.MemUsedKB <= *ap.MemTotalKB {
		snap.MemPct = model.Some(*ap.MemUsedKB * 100 / *ap.MemTotalKB)
	}
	if ap.Name != nil {
		snap.Name = *ap.Name
	}
	if ap.Status != nil {
		switch *ap.Status {
		case "connected":
			snap.Connected = model.Some(true)
		case "disconnected":
			snap.Connected = model.Some(false)
		}
	}
	if ap.Uptime != nil {
		snap.UptimeSec = model.Some(int64(*ap.Uptime))
	}

	if ap.RadioStat != nil {
		for _, k := range []struct {
			key string
			r   *RadioStat
		}{{"band_24", ap.RadioStat.Band24}, {"band_5", ap.RadioStat.Band5}, {"band_6", ap.RadioStat.Band6}} {
			if k.r == nil {
				continue
			}
			band := ""
			if k.r.Usage != nil {
				band, _ = bandOf(*k.r.Usage)
			}
			if band == "" {
				// never guess silently: AP47 can run 5/5/6, so the key name
				// is not proof of the band
				snap.Warnings = append(snap.Warnings, fmt.Sprintf("radio %s has no usable `usage`; excluded", k.key))
				continue
			}
			rmac, _ := model.NormalizeMAC(k.r.MAC)
			snap.Radios = append(snap.Radios, model.APRadio{
				MAC: rmac, Band: band, Channel: opt(k.r.Channel), WidthMHz: opt(k.r.Bandwidth),
				TxPowerDBm: optPower(k.r.Power), NoiseFloorDBm: opt(k.r.NoiseFloor),
				NumClients: opt(k.r.NumClients), UtilAllPct: opt(k.r.UtilAll),
				RxBytes: opt(k.r.RxBytes), TxBytes: opt(k.r.TxBytes),
				UtilTxPct: opt(k.r.UtilTx), UtilRxPct: opt(k.r.UtilRxInBSS), UtilInterfPct: interfPct(k.r), TxPkts: opt(k.r.TxPkts),
			})
		}
	}
	// Wired ports, in name order so output is deterministic. The AP47 has two
	// Ethernet inputs (eth0, eth1); both are reported, the renderer decides
	// which one the single-port E7 persona shows.
	names := make([]string, 0, len(ap.PortStat))
	for n := range ap.PortStat {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		ps := ap.PortStat[n]
		snap.Ports = append(snap.Ports, model.APPort{Name: n, Up: opt(ps.Up), SpeedMbps: opt(ps.Speed), FullDuplex: opt(ps.FullDuplex)})
	}
	seen := map[string]int{}
	for _, r := range snap.Radios {
		seen[r.Band]++
	}
	for b, n := range seen {
		if n > 1 {
			snap.Warnings = append(snap.Warnings, fmt.Sprintf("%d radios operate on the %s GHz band; the E7 persona has one radio per band and cannot represent this", n, b))
		}
	}

	want, _ := model.NormalizeMAC(apMAC)
	for _, c := range clients {
		cm, ok := model.NormalizeMAC(c.APMAC)
		if !ok || cm != want {
			continue // wired client, or another AP's client
		}
		mac, ok := model.NormalizeMAC(c.MAC)
		if !ok {
			continue
		}
		var last time.Time
		if c.LastSeen != nil {
			last = time.Unix(int64(*c.LastSeen), 0).UTC()
			if o.MaxClientAge > 0 && now.Sub(last) > o.MaxClientAge {
				continue
			}
		}
		band, _ := bandOf(c.Band)
		bssid, _ := model.NormalizeMAC(c.BSSID)
		cl := model.APClient{
			MAC: mac, Band: band, BSSID: bssid, SSID: c.SSID, Channel: opt(c.Channel),
			RSSI: opt(c.RSSI), RxBytes: opt(c.RxBytes), TxBytes: opt(c.TxBytes), LastSeen: last,
		}
		if o.IncludeNames {
			cl.Hostname = c.Hostname
			cl.IP = c.IP
		}
		cl.SNR, cl.Proto = opt(c.SNR), c.Proto
		cl.UptimeSec, cl.IdleSec = optSec(c.Uptime), optSec(c.IdleTime)
		cl.TxRateMbps, cl.RxRateMbps = opt(c.TxRate), opt(c.RxRate)
		cl.TxPkts, cl.RxPkts, cl.TxRetries, cl.RxRetries = opt(c.TxPkts), opt(c.RxPkts), opt(c.TxRetries), opt(c.RxRetries)
		cl.VLAN = optVLAN(c.VLANID)
		cl.IsGuest = opt(c.IsGuest)
		if c.AssocTime != nil && *c.AssocTime > 0 {
			cl.AssocTime = time.Unix(int64(*c.AssocTime), 0).UTC()
		}
		if band == "" {
			snap.Warnings = append(snap.Warnings, "a client reported an unrecognised band; kept without a band")
		} else if seen[band] == 0 {
			snap.Warnings = append(snap.Warnings, fmt.Sprintf("a client is on %s GHz but the AP reports no radio on that band", band))
		}
		snap.Clients = append(snap.Clients, cl)
	}
	return snap, nil
}

// optPower: Mist reports power 0 on radios in automatic-power mode (real AP47,
// the read-only commission, 2026-12-06: 0 on 2.4 and 5 GHz, 17 on 6 GHz). A 0 dBm transmit
// power is not a measurement, so it is unavailable, not zero.
// interfPct is everything on the channel that is not ours: other BSSs, unknown or
// undecodable Wi-Fi and non-Wi-Fi. Unknown unless all four parts are reported.
func interfPct(r *RadioStat) model.Optional[int] {
	if r.UtilRxOtherBSS == nil || r.UtilUnknownWifi == nil || r.UtilNonWifi == nil || r.UtilUndecodableWifi == nil {
		return model.Optional[int]{}
	}
	v := *r.UtilRxOtherBSS + *r.UtilUnknownWifi + *r.UtilNonWifi + *r.UtilUndecodableWifi
	if r.UtilAll != nil && v > *r.UtilAll {
		v = *r.UtilAll
	}
	return model.Some(v)
}

func optPower(p *int) model.Optional[int] {
	if p == nil || *p == 0 {
		return model.None[int]()
	}
	return model.Some(*p)
}

func optSec(p *float64) model.Optional[int64] {
	if p == nil || *p < 0 {
		return model.None[int64]()
	}
	return model.Some(int64(*p))
}

// optVLAN reads Mist's vlan_id, documented as a string and "could be empty".
func optVLAN(raw json.RawMessage) model.Optional[int] {
	if len(raw) == 0 {
		return model.None[int]()
	}
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return model.Some(n)
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if v, err := strconv.Atoi(s); err == nil {
			return model.Some(v)
		}
	}
	return model.None[int]()
}
