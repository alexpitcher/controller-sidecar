package central

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// New Central, access point monitoring (docs/SOURCES.md 63). Field names are
// those of HPE's OpenAPI definitions for:
//
//	GET /network-monitoring/v1/aps/{serial-number}          getAccessPointDetailsV1
//	GET /network-monitoring/v1/aps/{serial-number}/radios   getAccessPointRadioListV1
//	GET /network-monitoring/v1/bssids                       getBssidsV1
//	GET /network-monitoring/v1/clients                      listUnifiedClients
//
// HPE types most radio numbers as strings and shows numbers in its examples;
// both are accepted (type text).

type newAP struct {
	SerialNumber   text    `json:"serialNumber"`
	DeviceName     text    `json:"deviceName"`
	IPv4           text    `json:"ipv4"`
	Model          text    `json:"model"`
	Status         text    `json:"status"` // ONLINE, OFFLINE
	UptimeInMillis *lfloat `json:"uptimeInMillis"`
	// The nested parts are decoded one by one (parts): a part that is not
	// what HPE documents costs that part and a warning, not the whole reply.
	RawStats  json.RawMessage `json:"apStats"`
	RawRadios json.RawMessage `json:"radios"`
	RawPorts  json.RawMessage `json:"ports"`
	RawWLANs  json.RawMessage `json:"wlans"`

	APStats *newAPStats `json:"-"`
	Radios  []newRadio  `json:"-"`
	Ports   []struct {
		Name   text `json:"name"`
		Status text `json:"status"` // UP, DOWN, DISABLED
		Speed  text `json:"speed"`  // "5 Gbps", "100 Mbps"
		Duplex text `json:"duplex"` // Full, Half, Auto
	} `json:"-"`
	WLANs []struct {
		Name   text `json:"wlanName"`
		Band   text `json:"band"`   // "2.4 GHz, 5 GHz"
		Status text `json:"status"` // ENABLED, DISABLED
	} `json:"-"`
	// unread names the parts that were present but not in the documented shape.
	unread []string
}

type newAPStats struct {
	CPU *lfloat `json:"cpuUtilization"`
	Mem *lfloat `json:"memoryUtilization"`
}

// parts decodes the nested parts of the AP details.
//
// apStats: HPE's reference types it as an object. Central sends a LIST of
// such objects (observed 2026-12-11, docs/11; one online AP). A list of one is
// read as that one; a longer list is not read, because nothing says which
// element is the current one. The documented object form is still accepted.
func (ap *newAP) parts() {
	if raw := ap.RawStats; len(raw) > 0 && raw[0] == '[' {
		var list []newAPStats
		switch err := json.Unmarshal(raw, &list); {
		case err != nil:
			ap.unread = append(ap.unread, "apStats")
		case len(list) == 1:
			ap.APStats = &list[0]
		case len(list) > 1:
			ap.unread = append(ap.unread, "apStats (a list of several, with nothing to say which is current)")
		}
		ap.RawStats = nil
	}
	for _, p := range []struct {
		name string
		raw  json.RawMessage
		dst  any
	}{{"apStats", ap.RawStats, &ap.APStats}, {"radios", ap.RawRadios, &ap.Radios}, {"ports", ap.RawPorts, &ap.Ports}, {"wlans", ap.RawWLANs, &ap.WLANs}} {
		if len(p.raw) == 0 || string(p.raw) == "null" {
			continue
		}
		if json.Unmarshal(p.raw, p.dst) != nil {
			ap.unread = append(ap.unread, p.name)
		}
	}
}

type newRadio struct {
	MAC         text  `json:"macAddress"`
	Status      text  `json:"status"` // UP, DOWN, DISABLED
	Band        text  `json:"band"`   // "2.4 GHz"
	Channel     text  `json:"channel"`
	Bandwidth   text  `json:"bandwidth"` // "20 MHz"
	Power       text  `json:"power"`     // dBm
	Utilization text  `json:"channelUtilization"`
	TxUtil      text  `json:"txUtilization"`
	RxUtil      text  `json:"rxUtilization"`
	NoiseFloor  text  `json:"noiseFloor"`
	ClientCount *lint `json:"clientCount"`
}

type newList[T any] struct {
	Items []T  `json:"items"`
	Next  text `json:"next"` // the cursor of the next page; null at the end
}

type newBSSID struct {
	Serial   text `json:"serialNumber"`
	RadioMAC text `json:"radioMacAddress"`
	BSSID    text `json:"bssid"`
	WLAN     text `json:"wlanName"`
}

type newClient struct {
	Status       text  `json:"status"`
	Type         text  `json:"clientConnectionType"`
	MAC          text  `json:"macAddress"`
	IPv4         text  `json:"ipv4"`
	DeviceSerial text  `json:"connectedDeviceSerial"`
	LastSeenAt   text  `json:"lastSeenAt"`
	WLAN         text  `json:"wlanName"`
	VLAN         text  `json:"vlanId"`
	ConnectedAt  text  `json:"connectedAt"`
	HostName     text  `json:"hostName"`
	Band         text  `json:"wirelessBand"` // "5GHZ"
	Channel      text  `json:"wirelessChannel"`
	BSSID        text  `json:"bssid"`
	RadioMAC     text  `json:"radioMacAddress"`
	SNR          *lint `json:"snr"`
	PHY          text  `json:"phyType"`
}

// pagedNew reads a cursor-paged list ("next"), to the fixed ceiling of pages.
// truncated reports that the ceiling cut the list off.
func pagedNew[T any](ctx context.Context, c *Client, op, path string, q url.Values) (items []T, truncated bool, err error) {
	q.Set("limit", strconv.Itoa(pageSize))
	for page := 0; page < maxPages; page++ {
		var l newList[T]
		if err := c.get(ctx, op, path, q, &l); err != nil {
			return nil, false, err
		}
		items = append(items, l.Items...)
		if l.Next == "" || len(l.Items) == 0 {
			return items, false, nil
		}
		q.Set("next", string(l.Next))
	}
	return items, true, nil
}

func (r *APReader) newDetails(ctx context.Context) (newAP, error) {
	var ap newAP
	err := r.Client.get(ctx, "AP details", "/network-monitoring/v1/aps/"+r.Serial, nil, &ap)
	ap.parts()
	return ap, err
}

func (r *APReader) identifyNew(ctx context.Context) (connector.APIdentity, error) {
	ap, err := r.newDetails(ctx)
	if err != nil {
		return connector.APIdentity{}, err
	}
	id := connector.APIdentity{Model: string(ap.Model)}
	seen := map[string]bool{}
	for _, rd := range ap.Radios { // every radio the AP has, whatever its state
		if b := bandOf(string(rd.Band)); b != "" && !seen[b] {
			seen[b] = true
			id.Bands = append(id.Bands, b)
		}
	}
	return id, nil
}

func (r *APReader) fetchNew(ctx context.Context) (model.APSnapshot, error) {
	c := r.Client
	ap, err := r.newDetails(ctx)
	if err != nil {
		return model.APSnapshot{}, err
	}
	radios, cut, err := pagedNew[newRadio](ctx, c, "AP radios", "/network-monitoring/v1/aps/"+r.Serial+"/radios", url.Values{})
	if err != nil {
		return model.APSnapshot{}, err
	}
	bss, err := r.cachedBSSIDs(ctx, func(ctx context.Context) ([]bssid, error) {
		// the serial is checked (letters and digits) before it is put in the filter
		items, _, err := pagedNew[newBSSID](ctx, c, "BSSID list", "/network-monitoring/v1/bssids",
			url.Values{"filter": {"serialNumber eq '" + r.Serial + "'"}})
		if err != nil {
			return nil, err
		}
		var out []bssid
		for _, b := range items {
			if b.Serial != "" && !strings.EqualFold(string(b.Serial), r.Serial) {
				continue // the filter is Central's; what it returns is still checked
			}
			mac, ok := model.NormalizeMAC(string(b.BSSID))
			rm, _ := model.NormalizeMAC(string(b.RadioMAC))
			if ok && b.WLAN != "" {
				out = append(out, bssid{mac: mac, ssid: string(b.WLAN), radioMAC: rm})
			}
		}
		return out, nil
	})
	if err != nil {
		return model.APSnapshot{}, err
	}
	clients, clientsCut, err := pagedNew[newClient](ctx, c, "client list", "/network-monitoring/v1/clients",
		url.Values{"serial-number": {r.Serial}, "filter": {"clientConnectionType eq 'Wireless'"}})
	if err != nil {
		return model.APSnapshot{}, err
	}

	now := r.now()
	snap := model.APSnapshot{Source: r.source(), Provenance: "HPE Aruba Networking Central (new) network-monitoring API", ObservedAt: now, Health: model.SourceOK,
		Name: string(ap.DeviceName), DeviceID: r.Serial, IP: string(ap.IPv4)}
	if up, ok := upDown(string(ap.Status)); ok {
		snap.Connected = model.Some(up)
	}
	if ap.UptimeInMillis != nil && *ap.UptimeInMillis >= 0 {
		snap.UptimeSec = model.Some(int64(*ap.UptimeInMillis / 1000))
	}
	if ap.APStats != nil {
		if v := ap.APStats.CPU; v != nil && *v >= 0 && *v <= 100 {
			snap.CPUPct = model.Some(float64(*v))
		}
		if v := ap.APStats.Mem; v != nil && *v >= 0 && *v <= 100 {
			snap.MemPct = model.Some(float64(*v))
		}
	}

	var set radioSet
	bandOfRadio := map[string]string{} // radio MAC -> band
	unknown := 0
	for _, rd := range radios {
		band := bandOf(string(rd.Band))
		if band == "" {
			unknown++
			continue
		}
		mac, _ := model.NormalizeMAC(string(rd.MAC))
		if mac != "" {
			bandOfRadio[mac] = band
		}
		if up, ok := upDown(string(rd.Status)); ok && !up {
			continue // a radio that is down or disabled broadcasts nothing
		}
		m := model.APRadio{Band: band, MAC: mac}
		if ch, w, ok := parseChannel(string(rd.Channel)); ok {
			m.Channel = model.Some(ch)
			if w > 0 {
				m.WidthMHz = model.Some(w)
			}
		}
		if w, ok := rd.Bandwidth.int(); ok && w > 0 {
			m.WidthMHz = model.Some(w)
		}
		if p, ok := rd.Power.int(); ok {
			m.TxPowerDBm = model.Some(p)
		}
		if n, ok := rd.NoiseFloor.int(); ok && n < 0 {
			m.NoiseFloorDBm = model.Some(n)
		}
		m.UtilAllPct, m.UtilTxPct, m.UtilRxPct = pct(rd.Utilization), pct(rd.TxUtil), pct(rd.RxUtil)
		if rd.ClientCount != nil && *rd.ClientCount >= 0 {
			m.NumClients = model.Some(int(*rd.ClientCount))
		}
		set.add(m)
	}
	snap.Radios, snap.Warnings = set.radios, set.warns
	if unknown > 0 {
		snap.Warnings = append(snap.Warnings, fmt.Sprintf("%d radio(s) whose band Central does not name as 2.4, 5 or 6 GHz are not reported", unknown))
	}
	if cut {
		snap.Warnings = append(snap.Warnings, "the radio list was cut off at the page limit")
	}
	for _, part := range ap.unread {
		snap.Warnings = append(snap.Warnings, "the AP details' "+part+" are not in the shape HPE documents and were not read")
	}

	for _, p := range ap.Ports {
		if p.Name == "" {
			continue
		}
		port := model.APPort{Name: string(p.Name)}
		if up, ok := upDown(string(p.Status)); ok {
			port.Up = model.Some(up)
		}
		if mbps, ok := speedMbps(string(p.Speed)); ok {
			port.SpeedMbps = model.Some(mbps)
		}
		switch strings.ToLower(string(p.Duplex)) {
		case "full":
			port.FullDuplex = model.Some(true)
		case "half":
			port.FullDuplex = model.Some(false)
		}
		snap.Ports = append(snap.Ports, port)
	}

	// Networks: the AP's own list says which are enabled and on which bands;
	// the BSSID list adds the address per band. HPE describes wlanName as the
	// "SSID name"; that it is the name clients see is an assumption (docs/37).
	var wl wlanSet
	enabled := map[string]bool{}
	for _, w := range ap.WLANs {
		if w.Name == "" {
			continue
		}
		if on, ok := upDown(string(w.Status)); ok && !on {
			continue
		}
		enabled[string(w.Name)] = true
		for _, part := range strings.Split(string(w.Band), ",") {
			if b := bandOf(part); b != "" {
				wl.band(string(w.Name), b)
			}
		}
	}
	for _, b := range bss {
		band := bandOfRadio[b.radioMAC]
		if band == "" || (len(ap.WLANs) > 0 && !enabled[b.ssid]) {
			continue
		}
		wl.bssid(b.ssid, band, b.mac)
	}
	snap.WLANs = wl.list()

	noBand := 0
	for _, cl := range clients {
		if cl.DeviceSerial != "" && !strings.EqualFold(string(cl.DeviceSerial), r.Serial) {
			continue
		}
		if cl.Status != "" && !strings.EqualFold(string(cl.Status), "Connected") {
			continue
		}
		if cl.Type != "" && !strings.EqualFold(string(cl.Type), "Wireless") {
			continue
		}
		mac, ok := model.NormalizeMAC(string(cl.MAC))
		if !ok {
			continue
		}
		band := bandOf(string(cl.Band))
		if rm, ok := model.NormalizeMAC(string(cl.RadioMAC)); ok && band == "" {
			band = bandOfRadio[rm]
		}
		if band == "" {
			noBand++
			continue
		}
		m := model.APClient{MAC: mac, Band: band, SSID: string(cl.WLAN), LastSeen: now, Proto: protoOf(string(cl.PHY))}
		if b, ok := model.NormalizeMAC(string(cl.BSSID)); ok {
			m.BSSID = b
		}
		if ch, _, ok := parseChannel(string(cl.Channel)); ok {
			m.Channel = model.Some(ch)
		}
		if cl.SNR != nil && *cl.SNR > 0 {
			m.SNR = model.Some(float64(*cl.SNR))
		}
		if v, ok := cl.VLAN.int(); ok && v > 0 && v < 4095 {
			m.VLAN = model.Some(v)
		}
		if t, err := time.Parse(time.RFC3339, string(cl.ConnectedAt)); err == nil {
			m.AssocTime = t
			if up := int64(now.Sub(t).Seconds()); up >= 0 {
				m.UptimeSec = model.Some(up)
			}
		}
		if t, err := time.Parse(time.RFC3339, string(cl.LastSeenAt)); err == nil && !t.After(now) {
			m.LastSeen = t
		}
		if r.Names {
			m.Hostname, m.IP = string(cl.HostName), string(cl.IPv4)
		}
		snap.Clients = append(snap.Clients, m)
	}
	if noBand > 0 {
		snap.Warnings = append(snap.Warnings, fmt.Sprintf("%d client(s) for which Central names no band are not reported", noBand))
	}
	if clientsCut {
		snap.Warnings = append(snap.Warnings, "the client list was cut off at the page limit; some clients are missing")
	}
	return snap, nil
}

// pct reads a percentage; anything outside 0..100 is unavailable.
func pct(t text) model.Optional[int] {
	if v, ok := t.int(); ok && v >= 0 && v <= 100 {
		return model.Some(v)
	}
	return model.None[int]()
}

// speedMbps reads a port speed as new Central writes it. HPE's reference
// gives "10 Mbps", "100 Mbps", "1 Gbps", "2.5 Gbps", "5 Gbps"; Central sends a
// bare whole number (observed 2026-12-11, docs/11), which is read as Mb/s:
// the reference's own text says the speed "is measured in Mbps". That reading
// of the bare number is an inference; the value itself was not seen.
func speedMbps(s string) (int, bool) {
	v, ok := text(s).num()
	if !ok || v <= 0 {
		return 0, false
	}
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return n, true
	}
	switch t := strings.ToLower(s); {
	case strings.Contains(t, "gbps"):
		return int(v*1000 + 0.5), true
	case strings.Contains(t, "mbps"):
		return int(v + 0.5), true
	}
	return 0, false
}
