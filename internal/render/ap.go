package render

// AP rendering: Mist observations to the E7 persona's inform rows.
//
// Key-name status (docs/10): radio_table / radio_table_stats / vap_table keys
// name, radio, channel, ht, tx_power, num_sta, cu_total, noise, essid, bssid,
// up, usage, id, sta_table are present in the pinned upstream emulator's AP
// payload (VERIFIED present). The STATION row keys (mac, rssi, rx_bytes,
// tx_bytes, hostname) are UNVERIFIED names: upstream always sends an empty
// sta_table. `usage:"user"` / `id:"user"` on a VAP are upstream's values, and
// upstream documents that its controller build rejects such default VAPs with
// log noise; whether observed ones are accepted is an M0 test item.

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/unifi"
)

// APOptions tune the AP rendering.
type APOptions struct {
	// VAPs renders observed BSSIDs and their stations. Turn off if the
	// controller objects to VAPs (see the key-name note above).
	VAPs bool
	// WLANIDs maps a Wi-Fi network name to the controller's _id for it. The
	// controller drops a STA_ASSOC_TRACKER event without a wlanconf_id it knows, so an
	// attempt on a network with no known id is not sent.
	WLANIDs map[string]string
}

// APResult holds rows ready to become inform.Telemetry.
type APResult struct {
	Ports, Radios, RadioStats, VAPs []map[string]any
	// ScanTable is the neighbour list for the RF Environment screen (nil: none known).
	ScanTable []map[string]any
	// HasSpectrum is true when at least one radio carries a spectrum_table.
	HasSpectrum bool
	// ScanEvents are EVT_AP_QuickScanEvent payloads, one per scanned channel.
	ScanEvents []map[string]any
	// AssocEvents are STA_ASSOC_TRACKER payloads (WiFi -> Connectivity), one per
	// association attempt that lands on a reported VAP; the id is stable per attempt.
	AssocEvents []map[string]any
	Warnings    []string
	// Stale: snapshot too old, or the source reports the AP disconnected. State is
	// then reported as unknown (no radio state, no VAPs): the inform payload
	// has no stale marker, and an old client list must never read as current.
	Stale bool
}

var bandOrder = map[string]int{"2.4": 0, "5": 1, "6": 2}

// obsRadio pairs an observed AP radio with the persona radio that carries it.
type obsRadio struct {
	persona unifi.RadioDesc
	r       model.APRadio
}

// AP renders s onto the persona layout l.
func AP(s model.APSnapshot, l unifi.Layout, now time.Time, maxAge time.Duration, o APOptions) APResult {
	res := APResult{VAPs: []map[string]any{}} // non-nil: "no VAPs observed"
	portIdx := 1
	if len(l.Ports) > 0 {
		portIdx = l.Ports[0].Idx
	}
	res.Ports = []map[string]any{{"port_idx": portIdx}}

	disconnected := false
	if c, ok := s.Connected.Get(); ok && !c {
		disconnected = true
	}
	if !s.Fresh(now, maxAge) || disconnected {
		res.Stale = true
		if disconnected {
			res.Warnings = append(res.Warnings, "the source reports the AP disconnected; state reported as unknown")
			// the source's own words on why (a controller's status and flags, for example)
			res.Warnings = append(res.Warnings, s.Warnings...)
		}
		return res
	}

	// persona radio per band
	personaByBand := map[string]unifi.RadioDesc{}
	for _, r := range l.Radios {
		personaByBand[r.BandGHz] = r
	}
	byBand := map[string]obsRadio{}
	for _, r := range s.Radios {
		p, ok := personaByBand[r.Band]
		if !ok {
			res.Warnings = append(res.Warnings, fmt.Sprintf("AP radio on %s GHz has no persona radio; not reported", r.Band))
			continue
		}
		if _, dup := byBand[r.Band]; dup {
			res.Warnings = append(res.Warnings, fmt.Sprintf("second AP radio on %s GHz not reported (persona has one radio per band)", r.Band))
			continue
		}
		byBand[r.Band] = obsRadio{p, r}
	}
	clientsOn := map[string]int{}
	for _, c := range s.Clients {
		clientsOn[c.Band]++
	}

	bands := make([]string, 0, len(byBand))
	for b := range byBand {
		bands = append(bands, b)
	}
	sort.Slice(bands, func(i, j int) bool { return bandOrder[bands[i]] < bandOrder[bands[j]] })
	for _, b := range bands {
		or := byBand[b]
		row := map[string]any{"name": or.persona.Name}
		stat := map[string]any{"name": or.persona.Name}
		if v, ok := or.r.Channel.Get(); ok {
			row["channel"], stat["channel"] = v, v
		}
		if v, ok := or.r.TxPowerDBm.Get(); ok {
			row["tx_power"], stat["tx_power"] = v, v
		}
		if v, ok := or.r.WidthMHz.Get(); ok && v > 0 {
			row["ht"] = strconv.Itoa(v)
		}
		if v, ok := or.r.UtilAllPct.Get(); ok {
			stat["cu_total"] = v
		}
		if v, ok := or.r.NoiseFloorDBm.Get(); ok {
			stat["noise"] = v
		}
		// airtime split and traffic counters that the controller's radio screens read
		// (the test-bed record, 2026-12-07: all were missing or zero before)
		if v, ok := or.r.UtilTxPct.Get(); ok {
			stat["cu_self_tx"] = v
		}
		if v, ok := or.r.UtilRxPct.Get(); ok {
			stat["cu_self_rx"] = v
		}
		if v, ok := or.r.UtilInterfPct.Get(); ok {
			stat["cu_interf"] = v
		}
		if v, ok := or.r.WidthMHz.Get(); ok && v > 0 {
			stat["bw"] = v
		}
		if v, ok := or.r.TxPkts.Get(); ok {
			stat["tx_packets"] = v
		}
		if pkts, retries, ok := bandRetries(s.Clients, b); ok {
			stat["tx_retries"] = retries
			if pkts > 0 {
				stat["tx_retries_pct"] = math.Round(float64(retries)*10000/float64(pkts)) / 100
			}
		}
		if v, ok := or.r.NumClients.Get(); ok {
			stat["num_sta"] = v
			if v != clientsOn[b] {
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s GHz: Mist radio stat says %d clients, %d are attributed in the client list", b, v, clientsOn[b]))
			}
		}
		// The controller (11.1.61, the test-bed record bytecode read) takes the airtime split from
		// radio_table[].athstats and the neighbours from radio_table[].scan_table; the
		// same numbers stay in radio_table_stats as well.
		ath := map[string]any{}
		for _, k := range []string{"cu_total", "cu_self_rx", "cu_self_tx", "cu_interf"} {
			if v, ok := stat[k]; ok {
				ath[k] = v
			}
		}
		if len(ath) > 0 {
			row["athstats"] = ath
		}
		if sp := spectrumTable(s.Spectrum, b); len(sp) > 0 {
			stat["spectrum_table"] = sp
			stat["spectrum_table_time"] = now.Unix()
			res.HasSpectrum = true
			for _, r := range sp {
				res.ScanEvents = append(res.ScanEvents, map[string]any{
					"event_string": "EVT_AP_QuickScanEvent", "radio": or.persona.Radio, "radio_name": or.persona.Name,
					"channel": r["channel"], "width": r["width"], "center_freq": r["center_freq"],
					"utilization": r["utilization"], "interference": r["interference"],
				})
			}
		}
		res.Radios = append(res.Radios, row)
		res.RadioStats = append(res.RadioStats, stat)
	}

	// wired port: eth0 (else the first reported) onto the persona's single port
	var chosen *model.APPort
	upCount := 0
	for i := range s.Ports {
		if up, ok := s.Ports[i].Up.Get(); ok && up {
			upCount++
		}
		if s.Ports[i].Name == "eth0" || (chosen == nil && i == 0) {
			chosen = &s.Ports[i]
		}
	}
	if chosen != nil {
		row := res.Ports[0]
		if v, ok := chosen.Up.Get(); ok {
			row["up"] = v
		}
		if v, ok := chosen.SpeedMbps.Get(); ok {
			row["speed"] = v
		}
		if v, ok := chosen.FullDuplex.Get(); ok {
			row["full_duplex"] = v
		}
	}
	if upCount > 1 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("AP reports %d Ethernet links up; the E7 persona shows %s only", upCount, "eth0"))
	}

	if o.VAPs {
		res.VAPs = vaps(s, byBand, &res)
		res.AssocEvents = assocEvents(s.Attempts, res.VAPs, byBand, o.WLANIDs)
	}
	res.ScanTable = scanTable(s, byBand, personaByBand, now)
	for _, r := range res.Radios {
		var mine []map[string]any
		for _, n := range res.ScanTable {
			if n["radio_name"] == r["name"] {
				mine = append(mine, n)
			}
		}
		if len(mine) > 0 {
			r["scan_table"] = mine
		}
	}
	return res
}

// spectrumTable renders the scanning radio's per-channel rows of one band in the
// shape of a real AP's spectrum_table (channel, width 20, centre frequency, airtime
// use, interference level, neighbour count, performance index).
func spectrumTable(sp []model.APSpectrum, band string) []map[string]any {
	var out []map[string]any
	for _, c := range sp {
		if c.Band != band {
			continue
		}
		interf := c.NoiseDBm
		others := 0
		if c.OtherSSID != "" {
			others = 1
			if c.OtherRSSI != nil {
				interf = *c.OtherRSSI
			}
		}
		out = append(out, map[string]any{
			"channel": c.Channel, "width": 20, "center_freq": freqMHz(band, c.Channel),
			"utilization": c.UtilPct, "interference": interf, "other_bss_count": others,
			"perf_index": 100 - c.UtilPct, "total_samples": 1, "interference_type": []string{},
		})
	}
	return out
}

// scanTable renders the neighbouring networks: one row per heard BSSID on a band the
// persona has, signal/noise in the convention of sta_table (rssi = signal - noise).
func scanTable(s model.APSnapshot, byBand map[string]obsRadio, persona map[string]unifi.RadioDesc, now time.Time) []map[string]any {
	if len(s.Neighbors) == 0 {
		return nil
	}
	var out []map[string]any
	for _, n := range s.Neighbors {
		p, ok := persona[n.Band]
		if !ok || n.BSSID == "" || n.Channel <= 0 {
			continue
		}
		noise := -95
		if or, ok := byBand[n.Band]; ok {
			if v, ok := or.r.NoiseFloorDBm.Get(); ok {
				noise = v
			}
		}
		row := map[string]any{
			"bssid": n.BSSID, "essid": n.SSID, "channel": n.Channel, "freq": freqMHz(n.Band, n.Channel),
			"radio": p.Radio, "band": p.Radio, "radio_name": p.Name, "signal": n.RSSIDBm, "noise": noise, "rssi": n.RSSIDBm - noise,
			"is_ubnt": false, "is_adhoc": false,
		}
		row["center_freq"] = freqMHz(n.Band, n.Channel)
		if n.WidthMHz > 0 {
			row["bw"] = listedWidth(n.Band, n.WidthMHz)
		}
		if !n.LastSeen.IsZero() {
			if age := int(now.Sub(n.LastSeen).Seconds()); age >= 0 {
				row["age"] = age
			}
		}
		out = append(out, row)
	}
	return out
}

// listedWidth limits a neighbour's channel width to the widths the controller's
// Environment screen knows for the band (11.1.61 UI: 2.4 GHz 20/40, 5 GHz 20/40/80,
// 6 GHz 20): a row with any other width is hidden by the screen (the test-bed record).
func listedWidth(band string, w int) int {
	max := 20
	switch band {
	case "2.4":
		max = 40
	case "5":
		max = 80
	}
	if w > max {
		return max
	}
	return w
}

// freqMHz is the centre frequency of a Wi-Fi channel number on a band.
func freqMHz(band string, ch int) int {
	switch band {
	case "2.4":
		if ch == 14 {
			return 2484
		}
		return 2407 + 5*ch
	case "6":
		return 5950 + 5*ch
	}
	return 5000 + 5*ch
}

// bandRetries sums the transmit retries and packets of the clients on one band. It
// reports nothing unless every client on the band has both counters, so a partial
// sum is never shown as the radio's retry rate.
func bandRetries(clients []model.APClient, band string) (pkts, retries int64, ok bool) {
	n := 0
	for _, c := range clients {
		if c.Band != band {
			continue
		}
		p, pok := c.TxPkts.Get()
		r, rok := c.TxRetries.Get()
		if !pok || !rok {
			return 0, 0, false
		}
		pkts, retries = pkts+p, retries+r
		n++
	}
	return pkts, retries, n > 0
}

type vapKey struct{ band, bssid, ssid string }

// vaps renders one VAP per observed (band, BSSID, SSID) with its stations.
// Only BSSIDs that carry at least one observed client appear: Mist's client
// list is the only BSSID/SSID source here (no WLAN fetch yet), so an SSID with
// no clients is invisible. This is a stated limitation (docs/10).
func vaps(s model.APSnapshot, byBand map[string]obsRadio, res *APResult) []map[string]any {
	groups := map[vapKey][]model.APClient{}
	noBSSID, noRadio := 0, 0
	for _, c := range s.Clients {
		if c.Band == "" || c.BSSID == "" || c.SSID == "" {
			noBSSID++
			continue
		}
		if _, ok := byBand[c.Band]; !ok {
			noRadio++
			continue
		}
		k := vapKey{c.Band, c.BSSID, c.SSID}
		groups[k] = append(groups[k], c)
	}
	if noBSSID > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%d client(s) lack a band, BSSID or SSID and cannot be placed in a VAP", noBSSID))
	}
	if noRadio > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%d client(s) are on a band with no persona radio and are not reported", noRadio))
	}
	// An enabled WLAN on a band the AP has a radio for is a VAP whether or not a client
	// is on it, but only with a BSSID that was really observed: from a client now, or
	// remembered from one seen earlier (WLAN.BSSIDs). With none known the VAP is not
	// reported and a warning says so; no address is ever made up.
	known := map[[2]string]string{}
	for k := range groups {
		known[[2]string{k.band, k.ssid}] = k.bssid
	}
	unknown := 0
	for _, w := range s.WLANs {
		for _, band := range w.Bands {
			if _, ok := byBand[band]; !ok {
				continue
			}
			bssid, have := known[[2]string{band, w.SSID}]
			if !have {
				bssid, have = w.BSSIDs[band]
			}
			if !have {
				unknown++
				continue
			}
			k := vapKey{band, bssid, w.SSID}
			if _, ok := groups[k]; !ok {
				groups[k] = nil
			}
		}
	}
	if unknown > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%d WLAN/band pair(s) have no observed BSSID yet and are not reported as VAPs (a BSSID is learned the first time a client is on them)", unknown))
	}
	keys := make([]vapKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if bandOrder[a.band] != bandOrder[b.band] {
			return bandOrder[a.band] < bandOrder[b.band]
		}
		if a.bssid != b.bssid {
			return a.bssid < b.bssid
		}
		return a.ssid < b.ssid
	})
	out := make([]map[string]any, 0, len(keys))
	for i, k := range keys {
		or := byBand[k.band]
		stas := make([]any, 0, len(groups[k]))
		for _, c := range groups[k] {
			st := stationRow(c)
			stas = append(stas, st)
		}
		row := map[string]any{
			"essid": k.ssid, "bssid": k.bssid, "name": fmt.Sprintf("wlan%d", i),
			"radio": or.persona.Radio, "radio_name": or.persona.Name, "up": true, "state": "RUN", "is_guest": false,
			"num_sta": len(stas), "usage": "user", "id": "user", "sta_table": stas,
		}
		// Channel and power: the radio's observed values, not the client's
		// report, so a VAP never disagrees with its radio row.
		if v, ok := or.r.Channel.Get(); ok {
			row["channel"] = v
		}
		if v, ok := or.r.TxPowerDBm.Get(); ok {
			row["tx_power"] = v
		}
		if v, ok := or.r.WidthMHz.Get(); ok && v > 0 {
			row["bw"] = v // the controller rebuilds a radio's bw from its VAP rows
		}
		out = append(out, row)
	}
	return out
}

// stationRow renders one station of a VAP.
//
// Units and meanings follow the UniFi controller's client fields (community
// clients of its API; UNVERIFIED as device-inform keys, docs/15): signal is the
// received signal in dBm (negative); rssi is the signal ABOVE the noise floor
// (what Mist calls SNR), so the two are not the same number; rates are kbps
// (Mist reports Mbps); uptime and idletime are seconds. The earlier mapping put
// Mist's dBm into rssi, which is wrong for UniFi.
func stationRow(c model.APClient) map[string]any {
	st := map[string]any{"mac": c.MAC}
	sig, hasSig := c.RSSI.Get()
	if hasSig {
		st["signal"] = sig
	}
	if snr, ok := c.SNR.Get(); ok {
		st["rssi"] = snr
		if hasSig {
			st["noise"] = sig - snr // derived: signal minus SNR is the noise floor
		}
	}
	if v, ok := c.RxBytes.Get(); ok {
		st["rx_bytes"] = v
	}
	if v, ok := c.TxBytes.Get(); ok {
		st["tx_bytes"] = v
	}
	if v, ok := c.RxPkts.Get(); ok {
		st["rx_packets"] = v
	}
	if v, ok := c.TxPkts.Get(); ok {
		st["tx_packets"] = v
	}
	if v, ok := c.RxRetries.Get(); ok {
		st["rx_retries"] = v
	}
	if v, ok := c.TxRetries.Get(); ok {
		st["tx_retries"] = v
		if p, pok := c.TxPkts.Get(); pok {
			st["wifi_tx_attempts"] = p + v // attempts include the retries: the controller's retry percentage is retries / attempts
		}
	}
	if v, ok := stationSatisfaction(c); ok {
		st["satisfaction"] = v
	}
	// The controller reads a station's Wi-Fi generation from these flags, not from
	// radio_proto (the test-bed record, 11.1.61): without them 5/6 GHz shows WiFi 2 and 2.4 GHz WiFi 3.
	switch c.Proto {
	case "be":
		st["is_11be"], st["is_11ax"], st["is_11ac"], st["is_11n"] = true, true, true, true
	case "ax":
		st["is_11ax"], st["is_11ac"], st["is_11n"] = true, true, true
	case "ac":
		st["is_11ac"], st["is_11n"] = true, true
	case "n":
		st["is_11n"] = true
	case "b":
		st["is_11b"] = true
	}
	if v, ok := c.RxRateMbps.Get(); ok {
		st["rx_rate"] = int64(v*1000 + 0.5)
	}
	if v, ok := c.TxRateMbps.Get(); ok {
		st["tx_rate"] = int64(v*1000 + 0.5)
	}
	if v, ok := c.UptimeSec.Get(); ok {
		st["uptime"] = v
	}
	if v, ok := c.IdleSec.Get(); ok {
		st["idletime"] = v
	}
	if v, ok := c.VLAN.Get(); ok {
		st["vlan"] = v
	}
	if v, ok := c.IsGuest.Get(); ok {
		st["is_guest"] = v
	}
	if !c.AssocTime.IsZero() {
		st["assoc_time"] = c.AssocTime.Unix()
	}
	if p := radioProto(c.Proto, c.Band); p != "" {
		st["radio_proto"] = p
	}
	if c.Hostname != "" {
		st["hostname"] = c.Hostname
	}
	if c.IP != "" {
		st["ip"] = c.IP
	}
	return st
}

// radioProto maps Mist's 802.11 amendment letters to the UniFi radio_proto
// codes: legacy a/g/n become na/ng by band ("a" and "n" on 5/6 GHz are na; "b",
// "g" and "n" on 2.4 GHz are ng); ac, ax and be are the same.
func radioProto(proto, band string) string {
	switch proto {
	case "ac", "ax", "be":
		return proto
	case "a":
		return "na"
	case "b", "g":
		return "ng"
	case "n":
		if band == "24" {
			return "ng"
		}
		return "na"
	}
	return ""
}

// stationSatisfaction is the 0-100 "WiFi Experience" index a UniFi AP computes on
// the device and sends per station; the controller shows "No Experience" when it is
// missing. Mist has no such number per client, so it is DERIVED here, openly, from
// what Mist measures: signal (100 at -60 dBm or better, falling linearly to 40 at
// -85 dBm and 1 at -95 dBm or worse) minus a penalty of the transmit-retry share
// (retries / (packets + retries), at most 40 points). Nothing is reported for a
// station whose signal is unknown. It is an estimate for display, not a vendor value.
func stationSatisfaction(c model.APClient) (int, bool) {
	sig, ok := c.RSSI.Get()
	if !ok {
		return 0, false
	}
	var base float64
	switch {
	case sig >= -60:
		base = 100
	case sig >= -85:
		base = 100 - float64(-60-sig)*60/25
	case sig >= -95:
		base = 40 - float64(-85-sig)*39/10
	default:
		base = 1
	}
	if p, pok := c.TxPkts.Get(); pok {
		if r, rok := c.TxRetries.Get(); rok && p+r > 0 {
			pen := float64(r) / float64(p+r) * 100
			if pen > 40 {
				pen = 40
			}
			base -= pen
		}
	}
	if base < 1 {
		base = 1
	}
	return int(base + 0.5), true
}

// assocEvents builds the controller's STA_ASSOC_TRACKER notifications. The controller
// drops an event whose vap is not a vap_table name, so an attempt on an SSID/band
// with no reported VAP is left out. Latencies are microseconds.
func assocEvents(attempts []model.APAttempt, vapRows []map[string]any, byBand map[string]obsRadio, ids map[string]string) []map[string]any {
	var out []map[string]any
	for _, a := range attempts {
		or, ok := byBand[a.Band]
		if !ok {
			continue
		}
		var vap map[string]any
		for _, v := range vapRows {
			if v["essid"] == a.SSID && v["radio"] == or.persona.Radio {
				vap = v
				break
			}
		}
		id := ids[a.SSID]
		if vap == nil || id == "" {
			continue
		}
		auth := float64(a.At.UnixMilli()) / 1000
		sum := sha1.Sum([]byte(a.MAC + "|" + strconv.FormatFloat(auth, 'f', 3, 64)))
		ev := map[string]any{
			"message_type": "STA_ASSOC_TRACKER", "event_type": "success",
			"event_id": hex.EncodeToString(sum[:8]), "mac": a.MAC,
			"vap": vap["name"], "radio": or.persona.Radio, "radio_name": or.persona.Name,
			"channel": a.Channel, "auth_ts": auth, "ip_assign_type": "dhcp",
			"arp_reply_gw_seen": "N/A", "dns_resp_seen": "N/A",
			"assoc_failures": 0, "auth_failures": 0, "wpa_auth_failures": 0, "ip_failures": 0, "traffic_failures": 0,
		}
		ev["wlanconf_id"] = id
		ev["bw"] = bandwidth(or, a.Band)
		if a.IPMs > 0 || a.DNSMs > 0 {
			ev["arp_reply_gw_seen"] = "yes"
		}
		if a.RSSI != 0 {
			ev["auth_rssi"], ev["avg_rssi"] = a.RSSI, a.RSSI
		}
		if a.DNSMs > 0 {
			ev["dns_responses"], ev["dns_timeouts"], ev["dns_resp_seen"] = 1, 0, "yes"
		}
		addDeltas(ev, a)
		if !a.Success {
			ev["event_type"] = "failure"
			switch a.Failure {
			case "assoc":
				ev["assoc_failures"] = 1
			case "auth":
				ev["auth_failures"] = 1
			case "ip":
				ev["ip_failures"] = 1
			case "dns":
				ev["dns_timeouts"], ev["dns_resp_seen"] = 1, "no"
			}
		}
		out = append(out, ev)
	}
	return out
}

// bandwidth is the channel width in MHz to report: the radio's observed width, else
// the common default for the band.
func bandwidth(or obsRadio, band string) int {
	if v, ok := or.r.WidthMHz.Get(); ok && v > 0 {
		return v
	}
	if band == "2.4" {
		return 20
	}
	return 80
}

// addDeltas sets the controller's latency marks. They are CUMULATIVE microseconds from
// the start of the attempt (11.1.61 subtracts the previous mark to get each column),
// not per-step durations, so each is the running sum of the steps Mist measured:
// association, then the handshake (the time from association to the IP being assigned
// less DHCP itself), then DHCP, then DNS. A step Mist did not measure adds nothing.
func addDeltas(ev map[string]any, a model.APAttempt) {
	var cum int64
	if us := int64(a.AssocMs * 1000); us > 0 {
		cum += us
		ev["assoc_delta"] = cum
	}
	if hs := a.IPSinceAssocMs - a.AssocMs - a.IPMs; hs > 0 && cum > 0 {
		cum += int64(hs * 1000)
		ev["wpa_auth_delta"] = cum
		ev["auth_delta"] = cum
	}
	if us := int64(a.IPMs * 1000); us > 0 {
		cum += us
		ev["ip_delta"] = cum
	}
	if us := int64(a.DNSMs * 1000); us > 0 {
		cum += us
		ev["traffic_delta"] = cum
	}
}
