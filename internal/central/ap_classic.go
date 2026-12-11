package central

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// Classic Central, access point monitoring (docs/SOURCES.md 60):
//
//	GET /monitoring/v1/aps/{serial}        AP details
//	GET /monitoring/v2/bssids?serial=      the AP's BSSIDs by radio
//	GET /monitoring/v1/clients/wireless    connected wireless clients
//
// HPE's reference gives several of these numbers no unit and no sign. Each is
// used only where its meaning is unambiguous (docs/37):
//
//   - radio "band" is an undocumented integer and is not used. The band comes
//     from radio_name or radio_type when one names it.
//   - tx_power: taken as dBm only between 0 and 40.
//   - noise_floor: a positive value is taken as that many dB below zero.
//   - client signal_db: used as dBm only when negative.
//   - client speed has no direction and usage is a five-minute total: neither
//     is a rate or a counter of the model, and neither is used.

type classicAP struct {
	Serial   text    `json:"serial"`
	Name     text    `json:"name"`
	IP       text    `json:"ip_address"`
	Model    text    `json:"model"`
	Status   text    `json:"status"` // Up, Down
	CPU      *lfloat `json:"cpu_utilization"`
	Uptime   *lfloat `json:"uptime"` // seconds
	MemTotal *lfloat `json:"mem_total"`
	MemFree  *lfloat `json:"mem_free"`
	Radios   []struct {
		MAC         text    `json:"macaddr"`
		Index       *lint   `json:"index"`
		Status      text    `json:"status"`
		Channel     text    `json:"channel"` // "36", "149E"
		TxPower     *lfloat `json:"tx_power"`
		NoiseFloor  *lfloat `json:"noise_floor"`
		Utilization *lfloat `json:"utilization"`
		RadioType   text    `json:"radio_type"`
		RadioName   text    `json:"radio_name"`
	} `json:"radios"`
	Ethernets []struct {
		Name   text `json:"name"`
		Oper   text `json:"operational_state"`
		Speed  text `json:"link_speed"`
		Duplex text `json:"duplex_mode"`
	} `json:"ethernets"`
}

type classicBSSIDs struct {
	APs []struct {
		Serial text `json:"serial"`
		Radios []struct {
			Index  *lint `json:"index"`
			MAC    text  `json:"macaddr"`
			BSSIDs []struct {
				ESSID text `json:"essid"`
				MAC   text `json:"macaddr"`
			} `json:"bssids"`
		} `json:"radio_bssids"`
	} `json:"aps"`
}

type classicClients struct {
	Count   int `json:"count"`
	Clients []struct {
		MAC        text    `json:"macaddr"`
		Name       text    `json:"name"`
		IP         text    `json:"ip_address"`
		Device     text    `json:"associated_device"`
		Network    text    `json:"network"` // the ESSID
		RadioMAC   text    `json:"radio_mac"`
		SignalDB   *lfloat `json:"signal_db"`
		SNR        *lfloat `json:"snr"`
		VLAN       *lint   `json:"vlan"`
		Connection text    `json:"connection"` // "802.11AC"
	} `json:"clients"`
}

func (r *APReader) classicDetails(ctx context.Context) (classicAP, error) {
	var ap classicAP
	err := r.Client.get(ctx, "AP details", "/monitoring/v1/aps/"+r.Serial, nil, &ap)
	return ap, err
}

// classicBand is the band a radio's own name or type states, or "".
func classicBand(name, typ string) string {
	if b := bandOf(name); b != "" {
		return b
	}
	return bandOf(typ)
}

func (r *APReader) identifyClassic(ctx context.Context) (connector.APIdentity, error) {
	ap, err := r.classicDetails(ctx)
	if err != nil {
		return connector.APIdentity{}, err
	}
	id := connector.APIdentity{Model: string(ap.Model)}
	seen := map[string]bool{}
	for _, rd := range ap.Radios {
		if b := classicBand(string(rd.RadioName), string(rd.RadioType)); b != "" && !seen[b] {
			seen[b] = true
			id.Bands = append(id.Bands, b)
		}
	}
	return id, nil
}

func (r *APReader) fetchClassic(ctx context.Context) (model.APSnapshot, error) {
	c := r.Client
	ap, err := r.classicDetails(ctx)
	if err != nil {
		return model.APSnapshot{}, err
	}
	bss, err := r.cachedBSSIDs(ctx, func(ctx context.Context) ([]bssid, error) {
		var l classicBSSIDs
		if err := c.get(ctx, "BSSID list", "/monitoring/v2/bssids", url.Values{"serial": {r.Serial}}, &l); err != nil {
			return nil, err
		}
		var out []bssid
		for _, a := range l.APs {
			if a.Serial != "" && !strings.EqualFold(string(a.Serial), r.Serial) {
				continue
			}
			for _, rd := range a.Radios {
				if rd.Index == nil || *rd.Index == noInt {
					continue
				}
				for _, b := range rd.BSSIDs {
					if mac, ok := model.NormalizeMAC(string(b.MAC)); ok && b.ESSID != "" {
						out = append(out, bssid{mac: mac, ssid: string(b.ESSID), radioIndex: int(*rd.Index)})
					}
				}
			}
		}
		return out, nil
	})
	if err != nil {
		return model.APSnapshot{}, err
	}
	var clients classicClients
	truncated := false
	for page := 0; ; page++ {
		if page == maxPages {
			truncated = true
			break
		}
		var l classicClients
		q := url.Values{"serial": {r.Serial}, "limit": {strconv.Itoa(pageSize)}, "offset": {strconv.Itoa(page * pageSize)}}
		if err := c.get(ctx, "client list", "/monitoring/v1/clients/wireless", q, &l); err != nil {
			return model.APSnapshot{}, err
		}
		clients.Clients = append(clients.Clients, l.Clients...)
		if len(l.Clients) < pageSize {
			break
		}
	}

	now := r.now()
	snap := model.APSnapshot{Source: r.source(), Provenance: "HPE Aruba Networking Central (Classic) monitoring API", ObservedAt: now, Health: model.SourceOK,
		Name: string(ap.Name), DeviceID: r.Serial, IP: string(ap.IP)}
	if up, ok := upDown(string(ap.Status)); ok {
		snap.Connected = model.Some(up)
	}
	if ap.Uptime != nil && *ap.Uptime >= 0 {
		snap.UptimeSec = model.Some(int64(*ap.Uptime))
	}
	if ap.CPU != nil && *ap.CPU >= 0 && *ap.CPU <= 100 {
		snap.CPUPct = model.Some(float64(*ap.CPU))
	}
	if ap.MemTotal != nil && ap.MemFree != nil && *ap.MemTotal > 0 && *ap.MemFree >= 0 && *ap.MemFree <= *ap.MemTotal {
		snap.MemPct = model.Some(float64((*ap.MemTotal - *ap.MemFree) / *ap.MemTotal * 100))
	}

	var set radioSet
	bandOfIndex := map[int]string{}
	bandOfRadio := map[string]string{}
	unknown := 0
	for _, rd := range ap.Radios {
		band := classicBand(string(rd.RadioName), string(rd.RadioType))
		if band == "" {
			unknown++
			continue
		}
		mac, _ := model.NormalizeMAC(string(rd.MAC))
		if rd.Index != nil && *rd.Index != noInt {
			bandOfIndex[int(*rd.Index)] = band
		}
		if mac != "" {
			bandOfRadio[mac] = band
		}
		if up, ok := upDown(string(rd.Status)); ok && !up {
			continue
		}
		m := model.APRadio{Band: band, MAC: mac}
		if ch, w, ok := parseChannel(string(rd.Channel)); ok {
			m.Channel = model.Some(ch)
			if w > 0 {
				m.WidthMHz = model.Some(w)
			}
		}
		if v := rd.TxPower; v != nil && *v >= 0 && *v <= 40 {
			m.TxPowerDBm = model.Some(int(*v + 0.5))
		}
		if v := rd.NoiseFloor; v != nil && *v != 0 && *v > -130 && *v < 130 {
			n := float64(*v)
			if n > 0 {
				n = -n
			}
			m.NoiseFloorDBm = model.Some(int(n - 0.5))
		}
		if v := rd.Utilization; v != nil && *v >= 0 && *v <= 100 {
			m.UtilAllPct = model.Some(int(*v + 0.5))
		}
		set.add(m)
	}
	snap.Radios, snap.Warnings = set.radios, set.warns
	if unknown > 0 {
		snap.Warnings = append(snap.Warnings, fmt.Sprintf("%d radio(s) whose name and type state no band are not reported (Central's numeric band code is undocumented and is not used)", unknown))
	}

	for _, e := range ap.Ethernets {
		if e.Name == "" {
			continue
		}
		port := model.APPort{Name: string(e.Name)}
		if up, ok := upDown(string(e.Oper)); ok {
			port.Up = model.Some(up)
		}
		if v, ok := e.Speed.int(); ok && v > 0 {
			port.SpeedMbps = model.Some(v)
		}
		switch strings.ToLower(string(e.Duplex)) {
		case "full":
			port.FullDuplex = model.Some(true)
		case "half":
			port.FullDuplex = model.Some(false)
		}
		snap.Ports = append(snap.Ports, port)
	}

	var wl wlanSet
	bssidOf := map[string]string{} // radio band + "\x00" + essid -> BSSID
	for _, b := range bss {
		band := bandOfIndex[b.radioIndex]
		if band == "" {
			continue
		}
		wl.bssid(b.ssid, band, b.mac)
		if _, dup := bssidOf[band+"\x00"+b.ssid]; !dup {
			bssidOf[band+"\x00"+b.ssid] = b.mac
		}
	}
	snap.WLANs = wl.list()

	noBand := 0
	for _, cl := range clients.Clients {
		if cl.Device != "" && !strings.EqualFold(string(cl.Device), r.Serial) {
			continue
		}
		mac, ok := model.NormalizeMAC(string(cl.MAC))
		if !ok {
			continue
		}
		rm, _ := model.NormalizeMAC(string(cl.RadioMAC))
		band := bandOfRadio[rm]
		if band == "" {
			noBand++
			continue
		}
		m := model.APClient{MAC: mac, Band: band, SSID: string(cl.Network), LastSeen: now, Proto: protoOf(string(cl.Connection)),
			BSSID: bssidOf[band+"\x00"+string(cl.Network)]}
		for _, rd := range snap.Radios {
			if rd.Band == band {
				m.Channel = rd.Channel // an associated client is on its radio's channel
			}
		}
		if v := cl.SignalDB; v != nil && *v < 0 && *v > -120 {
			m.RSSI = model.Some(float64(*v))
		}
		if v := cl.SNR; v != nil && *v > 0 && *v < 120 {
			m.SNR = model.Some(float64(*v))
		}
		if v := cl.VLAN; v != nil && *v > 0 && *v < 4095 {
			m.VLAN = model.Some(int(*v))
		}
		if r.Names {
			m.Hostname, m.IP = string(cl.Name), string(cl.IP)
		}
		snap.Clients = append(snap.Clients, m)
	}
	if noBand > 0 {
		snap.Warnings = append(snap.Warnings, fmt.Sprintf("%d client(s) on a radio whose band is not known are not reported", noBand))
	}
	if truncated {
		snap.Warnings = append(snap.Warnings, "the client list was cut off at the page limit; some clients are missing")
	}
	return snap, nil
}
