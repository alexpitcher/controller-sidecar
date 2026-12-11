package bridge

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/render"
	"github.com/alexpitcher/controller-sidecar/internal/unifi"
)

// AP implements emu.TelemetryProvider for the E7 persona. Stale or
// disconnected observations degrade to unknown (the renderer returns no
// radio state and an empty observed-VAP list), never to last-known values:
// there is no stale marker in the inform payload (D-021).
type AP struct {
	// Snapshot returns the latest cached observation. It must not block.
	Snapshot func() model.APSnapshot
	Layout   unifi.Layout
	MaxAge   time.Duration
	Options  render.APOptions
	// WLANIDs, if set, returns the controller's id for each Wi-Fi network name.
	WLANIDs func() map[string]string
	// AssocStatePath, if set, keeps the ids of connectivity events already sent so a
	// restart does not send them again (the controller counted a re-sent backfill twice).
	AssocStatePath string
	// OnWarnings, if set, receives the renderer's warnings when the set
	// changes (not on every inform).
	OnWarnings func([]string)
	// OnStale mirrors Switch.OnStale.
	OnStale func(stale bool, snapshotAge time.Duration)

	// Peer, when set, lets the AP report its wired uplink (if_table and
	// lldp_table) toward the switch persona once the switch side has seen it.
	Peer *Peer
	// OwnMAC is the persona's own MAC. With no Peer (an access point shown on
	// its own, no switch persona) the access point's own eth0, as the source
	// observed it, is reported as an if_table row under this MAC, and no
	// lldp_table: there is no switch to name. Measured on an isolated 11.1.61
	// controller (docs/11, 2026-12-11): without an if_table the controller's
	// record of such a persona has no uplink and an empty ethernet_table.
	OwnMAC string
	// FollowAddress makes the persona report the address the source has for the
	// access point instead of IP. Off: IP is reported whatever the source says
	// (issue #3: the source's address raised an alarm on a production controller).
	FollowAddress bool
	// Gate, when set, decides whether the real address is reported or the gate's
	// placeholder (issue #3). IdentityDevice: the persona's MAC is the real
	// access point's own.
	Gate           *AddressGate
	IdentityDevice bool
	held           bool
	// DeviceMAC, when set, is the real access point's MAC, listed as a second
	// interface (eth1) next to the persona's own: way B of docs/34. The
	// persona's identity stays virtual. Not observed on any controller.
	DeviceMAC string
	// IP is the configured address. It is reported only until the source reports
	// the AP's own address; from then on that one is reported (issue #2).
	IP string
	// OnAddress, if set, is called when the address taken from the source changes;
	// first is true for the first one seen, differs when it is not the configured IP.
	OnAddress func(first, differs bool)

	addrMu sync.Mutex
	liveIP string // the last address the source reported while fresh

	lastWarn  string
	lastStale *bool

	vaps      vapCounters
	nbMu      sync.Mutex
	nbSent    map[string]time.Time // neighbour BSSID -> the last_seen already sent
	scanMu    sync.Mutex
	scanReq   bool      // the controller asked for a scan (Airtime Scan button)
	lastSpec  time.Time // the spectrum read last sent as notifications
	lastSent  time.Time // when it was sent
	assocMu   sync.Mutex
	assocSent map[string]time.Time // STA_ASSOC_TRACKER event ids already sent
}

// RequestScan is called when the controller sends quick-scan / spectrum-scan: the
// next inform is followed by the scanning radio's rows, so the button finishes.
func (a *AP) RequestScan() {
	a.scanMu.Lock()
	a.scanReq = true
	a.scanMu.Unlock()
}

// spectrumResendEvery is how often the same per-channel data is re-sent to the
// controller as notification informs when nobody asked for a scan.
const spectrumResendEvery = 5 * time.Minute

// scanNotifs returns the events to send after this inform, if any are due.
func (a *AP) scanNotifs(snap model.APSnapshot, res render.APResult, now time.Time) []map[string]any {
	if res.Stale || len(res.ScanEvents) == 0 {
		return nil
	}
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	due := a.scanReq || a.lastSent.IsZero() || (!snap.SpectrumAt.Equal(a.lastSpec) && now.Sub(a.lastSent) >= spectrumResendEvery)
	if !due {
		return nil
	}
	a.scanReq, a.lastSpec, a.lastSent = false, snap.SpectrumAt, now
	return res.ScanEvents
}

func (a *AP) Telemetry(now time.Time) inform.Telemetry {
	snap := a.Snapshot()
	snap.Neighbors = a.newNeighbors(snap.Neighbors, now)
	opts := a.Options
	if a.WLANIDs != nil {
		opts.WLANIDs = a.WLANIDs()
	}
	res := render.AP(snap, a.Layout, now, a.MaxAge, opts)
	if a.OnStale != nil && (a.lastStale == nil || *a.lastStale != res.Stale) {
		v := res.Stale
		a.lastStale = &v
		var age time.Duration
		if !snap.ObservedAt.IsZero() {
			age = now.Sub(snap.ObservedAt)
		}
		a.OnStale(res.Stale, age)
	}
	if a.OnWarnings != nil {
		key := ""
		for _, w := range res.Warnings {
			key += w + "\n"
		}
		if key != a.lastWarn {
			a.lastWarn = key
			a.OnWarnings(res.Warnings)
		}
	}
	if !res.Stale && res.VAPs != nil {
		a.vaps.apply(res.VAPs)
	}
	if prev := a.realAddress(); a.FollowAddress && !res.Stale && snap.IP != "" && (snap.IP != prev || a.liveIP == "") {
		first := a.liveIP == ""
		a.addrMu.Lock()
		a.liveIP = snap.IP
		a.addrMu.Unlock()
		if a.OnAddress != nil {
			a.OnAddress(first, snap.IP != a.IP)
		}
	}
	// The uplink tables are built first: an inform that declares the real MAC
	// starts the gate's clock, and the address follows the gate's answer.
	extra := a.uplinkTables(snap, res.Stale)
	attached := ""
	if a.IdentityDevice {
		attached = attachedIdentity
	}
	if ift, _ := extra["if_table"].([]map[string]any); len(ift) > 1 {
		attached, _ = ift[1]["mac"].(string)
	}
	held := !a.Gate.Allow(now, attached)
	a.addrMu.Lock()
	a.held = held
	a.addrMu.Unlock()
	if ift, _ := extra["if_table"].([]map[string]any); len(ift) > 0 {
		ift[0]["ip"] = a.address()
	}
	t := inform.Telemetry{Ports: res.Ports, Radios: res.Radios, RadioStats: res.RadioStats, VAPs: res.VAPs, IP: a.address()}
	if !res.Stale {
		t.Hostname = snap.Name
		o := &inform.SystemObs{}
		if v, ok := snap.UptimeSec.Get(); ok {
			o.UptimeSec = &v
		}
		if v, ok := snap.CPUPct.Get(); ok {
			o.CPUPct = &v
		}
		if v, ok := snap.MemPct.Get(); ok {
			o.MemPct = &v
		}
		t.System = o
	}
	if extra != nil {
		t.Extra = extra
	}
	if !res.Stale {
		// The controller shows the RF scan controls only for a device whose wifi_caps
		// has the scan bits. Values measured on the maintainer's controller from a real
		// U7 Pro XG (UAPA6A9), the nearest model with the same scan radio feature set
		// (the test-bed record, 2026-12-07); the E7's own bitmap was never captured. UNVERIFIED
		// for the E7 until the maintainer sees the Environment tab.
		if t.Extra == nil {
			t.Extra = map[string]any{}
		}
		t.Extra["wifi_caps"] = wifiCaps
		t.Extra["wifi_caps2"] = wifiCaps2
	}
	if !res.Stale && res.HasSpectrum {
		if t.Extra == nil {
			t.Extra = map[string]any{}
		}
		t.Extra["spectrum_scan_timestamp"] = now.UnixMilli()
		// a regular inform saying no scan is running is what ends the Airtime Scan
		// spinner once the per-channel notifications have arrived
		t.Extra["quickscan_scanning"] = false
		t.Extra["spectrum_scanning"] = false
		t.Notifs = a.scanNotifs(snap, res, now)
	}
	if !res.Stale {
		t.Notifs = append(t.Notifs, a.newAssocEvents(res.AssocEvents, now)...)
	}
	if !res.Stale && res.ScanTable != nil {
		if t.Extra == nil {
			t.Extra = map[string]any{}
		}
		t.Extra["scan_table"] = res.ScanTable
	}
	return t
}

// address is what the AP reports as its own: the address the source last reported,
// the configured one until it has reported any. A stale source keeps the last
// reported address: going back to the configured one would show an older value.
func (a *AP) address() string {
	ip, _ := a.Address()
	return ip
}

// realAddress is the access point's own address as far as known: the source's
// when followed and reported, else the configured one.
func (a *AP) realAddress() string {
	a.addrMu.Lock()
	defer a.addrMu.Unlock()
	if a.liveIP != "" {
		return a.liveIP
	}
	return a.IP
}

// Address is what the AP reports as its own now, and whether the source reported
// it (false: the configured one). Safe to call from another goroutine.
func (a *AP) Address() (ip string, fromSource bool) {
	a.addrMu.Lock()
	defer a.addrMu.Unlock()
	if a.held {
		return a.Gate.Placeholder, false
	}
	if a.liveIP != "" {
		return a.liveIP, true
	}
	return a.IP, false
}

// uplinkTables builds the AP's if_table (its eth0, measured by Mist) and lldp_table
// (the switch persona's chassis and "Port N"). Nothing is reported unless the switch
// side has seen the AP on a port and Mist reports the AP's eth0 up.
func (a *AP) uplinkTables(snap model.APSnapshot, stale bool) map[string]any {
	if stale {
		return nil
	}
	if a.Peer == nil {
		return a.ownIfTable(snap)
	}
	port := a.Peer.Port()
	if port <= 0 {
		return nil
	}
	var eth *model.APPort
	for i := range snap.Ports {
		if snap.Ports[i].Name == "eth0" {
			eth = &snap.Ports[i]
		}
	}
	if eth == nil {
		return nil
	}
	if up, ok := eth.Up.Get(); !ok || !up {
		return nil
	}
	row := map[string]any{"name": "eth0", "mac": a.Peer.APMAC, "ip": a.address(), "up": true, "num_port": 1}
	if v, ok := eth.SpeedMbps.Get(); ok {
		row["speed"], row["max_speed"] = v, v
	}
	if v, ok := eth.FullDuplex.Get(); ok {
		row["full_duplex"] = v
	}
	ift := []map[string]any{row}
	if a.DeviceMAC != "" && a.DeviceMAC != a.Peer.APMAC {
		second := map[string]any{"name": "eth1", "mac": a.DeviceMAC, "up": true, "num_port": 1}
		for _, k := range []string{"speed", "max_speed", "full_duplex"} {
			if v, ok := row[k]; ok {
				second[k] = v
			}
		}
		ift = append(ift, second)
	}
	return map[string]any{
		"if_table": ift,
		"lldp_table": []map[string]any{{
			"chassis_id": a.Peer.SwitchMAC, "chassis_id_subtype": "mac",
			"port_id": fmt.Sprintf("Port %d", port), "local_port_idx": 1, "local_port_name": "eth0", "is_wired": true,
		}},
	}
}

// ownIfTable is the if_table of an access point that stands alone (OwnMAC): its
// own eth0, only what the source observed, and only while it reports the port up.
func (a *AP) ownIfTable(snap model.APSnapshot) map[string]any {
	if a.OwnMAC == "" {
		return nil
	}
	for _, p := range snap.Ports {
		if p.Name != "eth0" {
			continue
		}
		if up, ok := p.Up.Get(); !ok || !up {
			return nil
		}
		row := map[string]any{"name": "eth0", "mac": a.OwnMAC, "ip": a.address(), "up": true, "num_port": 1}
		if v, ok := p.SpeedMbps.Get(); ok {
			row["speed"], row["max_speed"] = v, v
		}
		if v, ok := p.FullDuplex.Get(); ok {
			row["full_duplex"] = v
		}
		return map[string]any{"if_table": []map[string]any{row}}
	}
	return nil
}

const (
	wifiCaps  = -377569571
	wifiCaps2 = 28661
)

// neighborReportAge is the age sent for a neighbour on the inform that first carries a
// new sighting. The controller drops scan rows older than 30 s but then keeps each one
// for an hour, and Mist's neighbour list is a roll-up a few minutes behind, so a new
// sighting is sent once with a small age and left out of later informs until Mist
// reports a newer last-seen (the test-bed record, 11.1.61). The controller's "last seen" for a
// neighbour is therefore up to a few minutes fresher than Mist's.
const neighborReportAge = 20 * time.Second

// newNeighbors returns only the neighbours whose last-seen moved since they were last
// sent, each stamped as seen neighborReportAge ago.
func (a *AP) newNeighbors(in []model.APNeighbor, now time.Time) []model.APNeighbor {
	if len(in) == 0 {
		return nil
	}
	a.nbMu.Lock()
	defer a.nbMu.Unlock()
	if a.nbSent == nil {
		a.nbSent = map[string]time.Time{}
	}
	var out []model.APNeighbor
	for _, n := range in {
		if n.LastSeen.IsZero() {
			continue
		}
		if prev, ok := a.nbSent[n.BSSID]; ok && !n.LastSeen.After(prev) {
			continue
		}
		a.nbSent[n.BSSID] = n.LastSeen
		n.LastSeen = now.Add(-neighborReportAge)
		out = append(out, n)
	}
	return out
}

// newAssocEvents returns the association events not sent before. The ids are kept
// for an hour, longer than the reader's window, so an event is never sent twice.
// assocSentKeep is how long a sent event id is remembered: twice the attempt reader's
// one-hour window, because the reader's cache can hand over an attempt up to a minute
// after the id would have expired (found on the live bed, 2026-12-08).
const assocSentKeep = 2 * time.Hour

func (a *AP) newAssocEvents(events []map[string]any, now time.Time) []map[string]any {
	a.assocMu.Lock()
	defer a.assocMu.Unlock()
	if a.assocSent == nil {
		a.assocSent = map[string]time.Time{}
		if a.AssocStatePath != "" {
			var saved map[string]int64
			if b, err := os.ReadFile(a.AssocStatePath); err == nil && json.Unmarshal(b, &saved) == nil {
				for id, at := range saved {
					a.assocSent[id] = time.Unix(at, 0)
				}
			}
		}
	}
	for id, at := range a.assocSent {
		if now.Sub(at) > assocSentKeep {
			delete(a.assocSent, id)
		}
	}
	var out []map[string]any
	for _, e := range events {
		id, _ := e["event_id"].(string)
		if _, dup := a.assocSent[id]; dup || id == "" {
			continue
		}
		a.assocSent[id] = now
		out = append(out, e)
	}
	if len(out) > 0 && a.AssocStatePath != "" {
		saved := make(map[string]int64, len(a.assocSent))
		for id, at := range a.assocSent {
			saved[id] = at.Unix()
		}
		if b, err := json.Marshal(saved); err == nil {
			_ = os.WriteFile(a.AssocStatePath, b, 0o600)
		}
	}
	return out
}
