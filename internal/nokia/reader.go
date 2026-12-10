package nokia

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// Reader reads one Beacon of a Nokia WiFi network; it implements
// connector.APReader. What it reads, all with GET (key names as reported from
// one Beacon 3.1, see the package comment; none seen by this project):
//
//   - device_status_web_app.cgi?getroot: ModelName and SerialNumber of the
//     Beacon the client is talking to.
//   - device_home_network_status_web_app.cgi: "aps", one entry per Beacon of
//     the mesh, keyed by the Beacon's MAC written as a decimal little-endian
//     integer; each with hw-model, hostname, serial-num, uptime-sec, online and
//     "radios". A radio has "medium" ("wifi-24", "wifi-5") and "ssids"; a
//     network there has ssid, bssid and its clients keyed by MAC, each with
//     ip-address and sensing-data (rssi-dbm, seconds-since-seen).
//   - wlan_config_status_web_app.cgi and ...?v=11ac: the 2.4 GHz and 5 GHz
//     settings of the Beacon the client is talking to: Channel and
//     X_ASB_COM_CurrentOperatingChannelBandwidth ("20MHz"). These replies
//     also hold the Wi-Fi password; the types below have no field for it.
//   - dashboard_device_status_web_app.cgi, only when Names is set: HostName by
//     MACAddress. Described for a Beacon 2 by a community client; not reported
//     from the 3.1.
//
// A mesh root reports every Beacon. The service presents one access point, so
// the reader reports one: the one named by APMAC, otherwise the one whose
// serial number is that of the Beacon the client is talking to, otherwise the
// only one. Channel and width come from the wireless settings, which describe
// the Beacon the client talks to; for any other Beacon they are left
// unavailable unless the topology itself gives a channel.
type Reader struct {
	Client *Client
	// APMAC names the Beacon to report, in any common spelling; "" = the
	// Beacon the client is talking to.
	APMAC string
	// Names copies client names and addresses into the snapshot
	// (telemetry.include_real_client_names).
	Names  bool
	Source string // "nokia-beacon-live" when empty
	Now    func() time.Time

	mu     sync.Mutex
	closed bool
	device *deviceInfo
}

func (r *Reader) Vendor() string { return what }

func (r *Reader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// flexNum is a number the device may send as a JSON number or as a string.
type flexNum struct {
	f  float64
	ok bool
}

func (n *flexNum) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(strings.Trim(string(b), `"`))
	f, err := strconv.ParseFloat(s, 64)
	n.f, n.ok = f, err == nil
	return nil // an unreadable value is unavailable, not a failed read
}

// flexInt is the login result code, sent as a number or a string.
type flexInt struct{ n int64 }

func (n *flexInt) UnmarshalJSON(b []byte) error {
	v, err := strconv.ParseInt(strings.Trim(string(b), `"`), 10, 64)
	if err != nil {
		return errors.New("not an integer")
	}
	n.n = v
	return nil
}

// flexBool is a flag sent as true/false, 1/0 or the same as strings.
type flexBool struct{ v, ok bool }

func (f *flexBool) UnmarshalJSON(b []byte) error {
	switch strings.ToLower(strings.Trim(string(b), `"`)) {
	case "true", "1":
		f.v, f.ok = true, true
	case "false", "0":
		f.v, f.ok = false, true
	}
	return nil
}

type deviceInfo struct {
	ModelName    string `json:"ModelName"`
	SerialNumber string `json:"SerialNumber"`
}

// findDevice returns the first object in the reply that has a ModelName. How
// deep the device nests that object has not been seen, so it is searched for;
// the key names are exact.
func findDevice(raw json.RawMessage, depth int) (deviceInfo, bool) {
	raw = bytes.TrimSpace(raw)
	if depth > 6 || len(raw) == 0 {
		return deviceInfo{}, false
	}
	switch raw[0] {
	case '{':
		var d deviceInfo
		if json.Unmarshal(raw, &d) == nil && strings.TrimSpace(d.ModelName) != "" {
			return d, true
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			return deviceInfo{}, false
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if d, ok := findDevice(m[k], depth+1); ok {
				return d, true
			}
		}
	case '[':
		var l []json.RawMessage
		if json.Unmarshal(raw, &l) != nil {
			return deviceInfo{}, false
		}
		for _, e := range l {
			if d, ok := findDevice(e, depth+1); ok {
				return d, true
			}
		}
	}
	return deviceInfo{}, false
}

// wlanEntry is one network of one band in the wireless settings. It
// deliberately has no field for the password or any other key material: what
// is not declared here is discarded by the JSON decoder.
type wlanEntry struct {
	Enable  flexBool `json:"Enable"`
	Channel flexNum  `json:"Channel"`
	CurBW   string   `json:"X_ASB_COM_CurrentOperatingChannelBandwidth"`
	BW      string   `json:"X_ASB_COM_OperatingChannelBandwidth"`
}

type wlanReply struct {
	B24 []wlanEntry `json:"wlan_config_glb"`
	B5  []wlanEntry `json:"wlan_config_glb11ac"`
}

// channelWidth takes the band's channel and width from its first enabled
// network that names a channel (every network of a radio shares them).
func channelWidth(entries []wlanEntry) (ch, width model.Optional[int]) {
	pick := -1
	for i, e := range entries {
		if e.Channel.ok && e.Channel.f > 0 && (pick < 0 || (e.Enable.v && !entries[pick].Enable.v)) {
			pick = i
		}
	}
	if pick < 0 {
		return
	}
	e := entries[pick]
	ch = model.Some(int(e.Channel.f))
	for _, s := range []string{e.CurBW, e.BW} {
		if n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(s), "MHz")); err == nil && n > 0 {
			return ch, model.Some(n)
		}
	}
	return ch, width
}

type topoClient struct {
	IP      string `json:"ip-address"`
	Sensing struct {
		RSSI flexNum `json:"rssi-dbm"`
		Seen flexNum `json:"seconds-since-seen"`
	} `json:"sensing-data"`
}

// clientSet is "clients": reported as keyed by MAC. A community client for the
// Beacon 2 reads it as a list of such objects; both are accepted.
type clientSet map[string]topoClient

func (s *clientSet) UnmarshalJSON(b []byte) error {
	*s = clientSet{}
	b = bytes.TrimSpace(b)
	var maps []map[string]json.RawMessage
	switch {
	case len(b) > 0 && b[0] == '[':
		if json.Unmarshal(b, &maps) != nil {
			return nil
		}
	case len(b) > 0 && b[0] == '{':
		var m map[string]json.RawMessage
		if json.Unmarshal(b, &m) != nil {
			return nil
		}
		maps = append(maps, m)
	}
	for _, m := range maps {
		for k, raw := range m {
			var c topoClient
			if json.Unmarshal(raw, &c) == nil {
				(*s)[k] = c
			}
		}
	}
	return nil
}

type topoSSID struct {
	SSID    string    `json:"ssid"`
	BSSID   string    `json:"bssid"`
	Clients clientSet `json:"clients"`
}

type topoRadio struct {
	Medium  string     `json:"medium"`
	Channel flexNum    `json:"channel"`
	SSIDs   []topoSSID `json:"ssids"`
}

type topoAP struct {
	HWModel  string      `json:"hw-model"`
	Hostname string      `json:"hostname"`
	Serial   string      `json:"serial-num"`
	Uptime   flexNum     `json:"uptime-sec"`
	Online   flexBool    `json:"online"`
	Radios   []topoRadio `json:"radios"`

	mac string // from the entry's key
}

type topoReply struct {
	APs []map[string]json.RawMessage `json:"aps"`
}

// macFromID turns the key of an "aps" entry into a MAC: the address read as a
// little-endian 48-bit decimal integer (first octet in the low byte), which is
// how the device is reported to write it. A key already spelled as a MAC is
// accepted too.
func macFromID(id string) (string, bool) {
	if m, ok := model.NormalizeMAC(id); ok && strings.ContainsAny(id, ":-") {
		return m, true
	}
	n, err := strconv.ParseUint(id, 10, 64)
	if err != nil || n == 0 || n >= 1<<48 {
		return "", false
	}
	b := make([]string, 6)
	for i := range b {
		b[i] = fmt.Sprintf("%02x", byte(n>>(8*i)))
	}
	return strings.Join(b, ":"), true
}

func (t topoReply) aps() []topoAP {
	var out []topoAP
	for _, entry := range t.APs {
		for id, raw := range entry {
			if r := bytes.TrimSpace(raw); len(r) == 0 || r[0] != '{' {
				continue
			}
			var ap topoAP
			if json.Unmarshal(raw, &ap) != nil {
				continue
			}
			ap.mac, _ = macFromID(id)
			out = append(out, ap)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].mac < out[j].mac })
	return out
}

// bands are the two values of "medium" that have been reported. Any other
// value is not guessed at: the radio is left out and named in Warnings.
var bands = map[string]string{"wifi-24": "2.4", "wifi-5": "5"}

// pick chooses the Beacon to report; self says whether it is the one the
// client is talking to (so the wireless settings describe it).
func (r *Reader) pick(aps []topoAP, dev deviceInfo) (ap topoAP, self bool, err error) {
	if len(aps) == 0 {
		return topoAP{}, false, errors.New(what + ": the device lists no access point")
	}
	serial := strings.TrimSpace(dev.SerialNumber)
	isSelf := func(a topoAP) bool { return serial != "" && strings.EqualFold(strings.TrimSpace(a.Serial), serial) }
	if r.APMAC != "" {
		want, ok := model.NormalizeMAC(r.APMAC)
		if !ok {
			return topoAP{}, false, errors.New(what + ": ap_mac is not a MAC address")
		}
		for _, a := range aps {
			if a.mac == want {
				return a, isSelf(a), nil
			}
		}
		return topoAP{}, false, errors.New(what + ": no access point of this network has the address given as ap_mac")
	}
	for _, a := range aps {
		if isSelf(a) {
			return a, true, nil
		}
	}
	if len(aps) == 1 {
		// one Beacon and no serial to compare: it can only be the one answering
		return aps[0], true, nil
	}
	return topoAP{}, false, fmt.Errorf("%s: the network has %d access points and none carries this device's serial number; set ap_mac to the one to report", what, len(aps))
}

func (r *Reader) deviceInfo(ctx context.Context) (deviceInfo, error) {
	r.mu.Lock()
	d := r.device
	r.mu.Unlock()
	if d != nil {
		return *d, nil
	}
	var raw json.RawMessage
	if err := r.Client.Get(ctx, pathDevice, &raw); err != nil {
		return deviceInfo{}, err
	}
	dev, ok := findDevice(raw, 0)
	if !ok {
		return deviceInfo{}, errors.New(what + ": the device status names no model")
	}
	dev.ModelName = strings.TrimSpace(dev.ModelName)
	r.mu.Lock()
	r.device = &dev
	r.mu.Unlock()
	return dev, nil
}

func (r *Reader) topology(ctx context.Context) (topoAP, bool, error) {
	dev, err := r.deviceInfo(ctx)
	if err != nil {
		return topoAP{}, false, err
	}
	var topo topoReply
	if err := r.Client.Get(ctx, pathTopology, &topo); err != nil {
		return topoAP{}, false, err
	}
	return r.pick(topo.aps(), dev)
}

func (r *Reader) check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errors.New(what + ": reader closed")
	}
	return nil
}

// Identify names the model and the bands of the Beacon to report. The model is
// the reported Beacon's own hw-model when the network gives one, otherwise the
// ModelName of the Beacon the client talks to, and only if that is the same unit.
func (r *Reader) Identify(ctx context.Context) (connector.APIdentity, error) {
	if err := r.check(ctx); err != nil {
		return connector.APIdentity{}, err
	}
	ap, self, err := r.topology(ctx)
	if err != nil {
		return connector.APIdentity{}, err
	}
	id := connector.APIdentity{Model: strings.TrimSpace(ap.HWModel)}
	if id.Model == "" && self {
		dev, _ := r.deviceInfo(ctx)
		id.Model = dev.ModelName
	}
	if id.Model == "" {
		return connector.APIdentity{}, errors.New(what + ": the device names no model for the access point to report")
	}
	seen := map[string]bool{}
	for _, rd := range ap.Radios {
		if b, ok := bands[rd.Medium]; ok && !seen[b] {
			seen[b] = true
			id.Bands = append(id.Bands, b)
		}
	}
	sort.Strings(id.Bands)
	return id, nil
}

// Fetch returns one observation of the Beacon to report.
func (r *Reader) Fetch(ctx context.Context) (model.APSnapshot, error) {
	if err := r.check(ctx); err != nil {
		return model.APSnapshot{}, err
	}
	ap, self, err := r.topology(ctx)
	if err != nil {
		return model.APSnapshot{}, err
	}
	now := r.now()
	src := r.Source
	if src == "" {
		src = "nokia-beacon-live"
	}
	snap := model.APSnapshot{
		Source: src, Provenance: "Nokia WiFi Beacon local web interface (status pages, GET)",
		ObservedAt: now, Health: model.SourceOK,
	}
	if ap.Uptime.ok && ap.Uptime.f >= 0 {
		snap.UptimeSec = model.Some(int64(ap.Uptime.f))
	}
	if ap.Online.ok {
		snap.Connected = model.Some(ap.Online.v)
	}
	if r.Names {
		snap.Name = strings.TrimSpace(ap.Hostname)
	}

	// channel and width of this Beacon's radios, from its own wireless settings
	chans := map[string][2]model.Optional[int]{}
	if self {
		for _, b := range []struct{ band, path string }{{"2.4", pathWLAN24}, {"5", pathWLAN5}} {
			var w wlanReply
			if err := r.Client.Get(ctx, b.path, &w); err != nil {
				return model.APSnapshot{}, err
			}
			entries := w.B24
			if b.band == "5" {
				entries = w.B5
			}
			ch, width := channelWidth(entries)
			chans[b.band] = [2]model.Optional[int]{ch, width}
		}
	} else {
		snap.Warnings = append(snap.Warnings, "the reported access point is not the one the reader is connected to; its channel width is not available")
	}

	var names map[string]string
	if r.Names {
		if names, err = r.hostnames(ctx); err != nil {
			snap.Warnings = append(snap.Warnings, "client names could not be read")
		}
	}

	wlans := map[string]*model.APWLAN{}
	var order []string
	seenBand := map[string]bool{}
	seenClient := map[string]bool{}
	for i, rd := range ap.Radios {
		band, ok := bands[rd.Medium]
		if !ok {
			snap.Warnings = append(snap.Warnings, fmt.Sprintf("radio %d reports a band this reader does not know; the radio is not reported", i))
			continue
		}
		if seenBand[band] {
			snap.Warnings = append(snap.Warnings, fmt.Sprintf("radio %d is a second radio on the %s GHz band; only the first is reported", i, band))
			continue
		}
		seenBand[band] = true
		radio := model.APRadio{Band: band, Channel: chans[band][0], WidthMHz: chans[band][1]}
		if !radio.Channel.Known() && rd.Channel.ok && rd.Channel.f > 0 {
			radio.Channel = model.Some(int(rd.Channel.f))
		}
		n := 0
		for _, s := range rd.SSIDs {
			ssid := s.SSID
			bssid, bssidOK := model.NormalizeMAC(s.BSSID)
			if ssid != "" {
				w := wlans[ssid]
				if w == nil {
					w = &model.APWLAN{SSID: ssid, BSSIDs: map[string]string{}}
					wlans[ssid] = w
					order = append(order, ssid)
				}
				w.Bands = append(w.Bands, band)
				if bssidOK {
					w.BSSIDs[band] = bssid
				}
			}
			for key, c := range s.Clients {
				mac, ok := model.NormalizeMAC(key)
				if !ok || seenClient[mac] {
					continue
				}
				seenClient[mac] = true
				n++
				cl := model.APClient{MAC: mac, Band: band, SSID: ssid, Channel: radio.Channel}
				if bssidOK {
					cl.BSSID = bssid
				}
				// a signal is a negative number of dBm; zero or more is the
				// device's way of saying it has none
				if c.Sensing.RSSI.ok && c.Sensing.RSSI.f < 0 {
					cl.RSSI = model.Some(c.Sensing.RSSI.f)
				}
				if c.Sensing.Seen.ok && c.Sensing.Seen.f >= 0 {
					cl.LastSeen = now.Add(-time.Duration(c.Sensing.Seen.f * float64(time.Second)))
				}
				if r.Names {
					cl.IP = strings.TrimSpace(c.IP)
					cl.Hostname = names[mac]
				}
				snap.Clients = append(snap.Clients, cl)
			}
		}
		radio.NumClients = model.Some(n)
		snap.Radios = append(snap.Radios, radio)
	}
	sort.Slice(snap.Radios, func(i, j int) bool { return snap.Radios[i].Band < snap.Radios[j].Band })
	sort.Slice(snap.Clients, func(i, j int) bool { return snap.Clients[i].MAC < snap.Clients[j].MAC })
	for _, ssid := range order {
		w := wlans[ssid]
		sort.Strings(w.Bands)
		snap.WLANs = append(snap.WLANs, *w)
	}
	return snap, nil
}

// hostnames reads client names by MAC.
func (r *Reader) hostnames(ctx context.Context) (map[string]string, error) {
	var d struct {
		Devices []struct {
			HostName   string `json:"HostName"`
			MACAddress string `json:"MACAddress"`
		} `json:"device_cfg"`
	}
	if err := r.Client.Get(ctx, pathDevices, &d); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, e := range d.Devices {
		if mac, ok := model.NormalizeMAC(e.MACAddress); ok && strings.TrimSpace(e.HostName) != "" {
			out[mac] = strings.TrimSpace(e.HostName)
		}
	}
	return out, nil
}

// Close logs out of the Beacon. Safe to call twice.
func (r *Reader) Close(ctx context.Context) error {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	return r.Client.Logout(ctx)
}

var _ connector.APReader = (*Reader)(nil)
