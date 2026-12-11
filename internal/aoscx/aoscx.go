// Package aoscx is the read-only AOS-CX adapter.
//
// Verification status (see docs/10b-implementation-notes.md):
//   - VERIFIED against the HPE developer reference (REST v10.18 pages,
//     fetched 2026-11-13): single-resource Interface fields admin_state,
//     link_state ("up"|"down"), link_speed (int64, bits per second); PoE
//     fields measurements.power_drawn (W), power_mgmt.*.pse_allocated_power
//     (W), status.<port|pair-a|pair-b>.powering_status (enum).
//   - NOT VERIFIED: collection response envelopes, interface-name URL
//     encoding, byte-counter field names, authentication scheme, and whether
//     the deployed firmware serves v10.18 (the maintainer's switch was recorded on
//     AOS-CX FL.10.15.x on 2026-09-29, a different REST version).
package aoscx

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// flexString accepts a JSON string or number (the schema says hw_intf_info
// speeds are strings, but a firmware may emit numbers).
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" {
		*f = ""
		return nil
	}
	if len(s) > 0 && s[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*f = flexString(v)
		return nil
	}
	*f = flexString(s)
	return nil
}

// Interface holds the documented fields of GET /system/interfaces/{name}
// (REST v10.18 reference, fetched 2026-11-13): name, type (enum; "system" is
// "Regular, physical interface"), admin_state, link_state, link_speed (bits/s),
// statistics.rx_bytes / tx_bytes (int64), hw_intf_info.max_speed / speeds /
// connector (strings; speeds are Mbps).
type Interface struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	AdminState string `json:"admin_state"`
	// Admin and UserConfig.Admin are the CONFIGURED administrative state
	// ("shutdown" shows as "down"). On real FL.10.18.1002 (the read-only commission, 2026-12-06)
	// admin_state reads "down" for an unplugged port that is NOT shut down
	// ("Waiting for link"), while admin is null there and "down" only when the
	// port is configured shutdown. So admin_state=="down" is ambiguous.
	Admin *string `json:"admin"`
	// Description, Duplex ("half"/"full") and Autonegotiation are documented
	// Interface properties (AOS-CX v10.13 reference, fetched 2026-12-06).
	Description     string     `json:"description"`
	Duplex          string     `json:"duplex"`
	Autonegotiation flexString `json:"autonegotiation"`
	UserConfig      *struct {
		Admin *string `json:"admin"`
	} `json:"user_config"`
	LinkState string `json:"link_state"`
	// Interfaces are a LAG interface's members: a list of references, or (real
	// firmware at depth=2) an object keyed by member name. See FetchPortConfig.
	Interfaces json.RawMessage `json:"interfaces"`
	// BondStatus is a LAG member's state in its aggregate: {"state": "up"} for a
	// forwarding member, "blocked" for a standby one (reported by the home
	// tester from a real switch, 2026-12-11; no sample is in the repository).
	BondStatus json.RawMessage `json:"bond_status"`
	LinkSpeed  *int64          `json:"link_speed"` // bits per second; pointer so absent != 0
	Statistics *struct {
		RxBytes *int64 `json:"rx_bytes"`
		TxBytes *int64 `json:"tx_bytes"`
		// Packet, error and drop counters. rx_bytes/tx_bytes are verified on
		// real firmware; these names are the usual AOS-CX statistics keys and
		// are UNVERIFIED (acceptance check C6 counts them on real hardware). A
		// key the switch does not send stays unavailable.
		RxPackets *int64 `json:"rx_packets"`
		TxPackets *int64 `json:"tx_packets"`
		RxErrors  *int64 `json:"rx_errors"`
		TxErrors  *int64 `json:"tx_errors"`
		RxDropped *int64 `json:"rx_dropped"`
		TxDropped *int64 `json:"tx_dropped"`
	} `json:"statistics"`
	// Observed key names on FL.10.18.1002 (lab tester, 2026-12-06).
	RateStatistics *struct {
		RxBytesPerSecond *float64 `json:"rx_bytes_per_second"`
		TxBytesPerSecond *float64 `json:"tx_bytes_per_second"`
	} `json:"rate_statistics"`
	PMInfo *struct {
		VendorName       string `json:"vendor_name"`
		VendorPartNumber string `json:"vendor_part_number"`
		VendorSerial     string `json:"vendor_serial_number"`
	} `json:"pm_info"`
	// Observed on FL.10.18.1002: common.{temperature,vcc} and a per-lane object
	// ("1") with rx_power/tx_power (mW), tx_bias (mA). Units confirmed against a
	// UniFi device reading the same optic (lab tester, 2026-12-07).
	PMMonitor  map[string]map[string]json.RawMessage `json:"pm_monitor"`
	HWIntfInfo *struct {
		MaxSpeed  flexString `json:"max_speed"` // Mbps
		Speeds    flexString `json:"speeds"`    // Mbps list; separator format unverified
		Connector flexString `json:"connector"`
	} `json:"hw_intf_info"`
}

// PoEInterface holds the documented fields of .../poe_interface.
type PoEInterface struct {
	Measurements *struct {
		PowerDrawn *float64 `json:"power_drawn"`
		Voltage    *float64 `json:"voltage"`
		Current    *float64 `json:"current"` // amperes
	} `json:"measurements"`
	PowerMgmt map[string]struct {
		PSEAllocatedPower *float64 `json:"pse_allocated_power"`
	} `json:"power_mgmt"`
	Status map[string]struct {
		PoweringStatus string `json:"powering_status"`
	} `json:"status"`
	// PDInformation.port.power_classification is the powered device's own
	// class, "Class0" to "Class8" (seen on a CX 6300M, docs/11 2026-12-10:
	// Class3, Class4, Class6; a port with nothing attached has no such key).
	PDInformation map[string]struct {
		PowerClassification string `json:"power_classification"`
	} `json:"pd_information"`
}

// powering reports whether the port shows any sign of PoE hardware at work:
// it is delivering, or power is drawn from it or allocated to it.
func (p PoEInterface) powering() bool {
	if m := p.Measurements; m != nil && m.PowerDrawn != nil && *m.PowerDrawn > 0 {
		return true
	}
	for _, m := range p.PowerMgmt {
		if m.PSEAllocatedPower != nil && *m.PSEAllocatedPower > 0 {
			return true
		}
	}
	for _, s := range p.Status {
		if s.PoweringStatus == "delivering" {
			return true
		}
	}
	return false
}

// pdClass reads "ClassN" as N; anything else is not a class.
func pdClass(s string) (int, bool) {
	rest, ok := strings.CutPrefix(s, "Class")
	if !ok || len(rest) != 1 || rest[0] < '0' || rest[0] > '8' {
		return 0, false
	}
	return int(rest[0] - '0'), true
}

// RawObservation is OUR fixture/test wrapper (not an AOS-CX envelope): each
// value is the single-resource JSON for that interface.
type RawObservation struct {
	Interfaces map[string]Interface    `json:"interfaces"`
	PoE        map[string]PoEInterface `json:"poe"`
}

// PortSpec is the shared expectation type (see model.PortSpec).
type PortSpec = model.PortSpec

// Layout24SR10 is the R8S89A layout: 24 Smart Rate access ports, 2 x 50G-capable
// and 2 x 25G-capable high-speed ports (HPE CX 6300M port-type table; owner's
// deployed record). Discover from the device in M2; this is the expectation
// to check discovery against, not a substitute for it.
func Layout24SR10() []PortSpec {
	var l []PortSpec
	for i := 1; i <= 24; i++ {
		l = append(l, PortSpec{NativeID: fmt.Sprintf("1/1/%d", i), Kind: model.KindAccess, CapableMbps: 10000})
	}
	l = append(l,
		PortSpec{NativeID: "1/1/25", Kind: model.KindUplink, CapableMbps: 50000},
		PortSpec{NativeID: "1/1/26", Kind: model.KindUplink, CapableMbps: 50000},
		PortSpec{NativeID: "1/1/27", Kind: model.KindUplink, CapableMbps: 25000},
		PortSpec{NativeID: "1/1/28", Kind: model.KindUplink, CapableMbps: 25000},
	)
	return l
}

// Result is a normalized snapshot plus anything the layout could not place.
// Unmapped interfaces are surfaced, never silently dropped (e.g. VSF members
// such as 2/1/1, VLAN or LAG interfaces).
type Result struct {
	Snapshot model.SwitchSnapshot
	Unmapped []string
	// PartialErrors lists per-port problems that did not fail the poll.
	PartialErrors []string
	// Layout is what discovery found on the device (live fetch only).
	Layout LayoutReport
	// NoPoE: the ports answered PoE reads, but the switch has no PoE power to
	// give and powers nothing, so no port carries PoE in the snapshot (live
	// fetch only; see FetchSwitch).
	NoPoE bool
}

// Normalize maps raw per-interface data onto the layout. A port absent from
// the observation gets all-unavailable fields: it is NOT reported as down.
func Normalize(raw RawObservation, layout []PortSpec, source, provenance string, at time.Time) Result {
	known := map[string]bool{}
	snap := model.SwitchSnapshot{Source: source, Provenance: provenance, ObservedAt: at, Health: model.SourceOK}
	for _, spec := range layout {
		known[spec.NativeID] = true
		p := model.Port{NativeID: spec.NativeID, Kind: spec.Kind}
		if in, ok := raw.Interfaces[spec.NativeID]; ok {
			p.AdminUp = adminUp(in)
			p.LinkUp = upDown(in.LinkState)
			p.Description = in.Description
			switch strings.ToLower(in.Duplex) {
			case "full":
				p.FullDuplex = model.Some(true)
			case "half":
				p.FullDuplex = model.Some(false)
			}
			switch strings.ToLower(string(in.Autonegotiation)) {
			case "on", "true", "enabled", "yes", "1":
				p.Autoneg = model.Some(true)
			case "off", "false", "disabled", "no", "0":
				p.Autoneg = model.Some(false)
			}
			if in.LinkSpeed != nil {
				p.SpeedMbps = model.Some(*in.LinkSpeed / 1_000_000)
			}
			if in.Statistics != nil {
				if in.Statistics.RxBytes != nil {
					p.RxBytes = model.Some(*in.Statistics.RxBytes)
				}
				if in.Statistics.TxBytes != nil {
					p.TxBytes = model.Some(*in.Statistics.TxBytes)
				}
				st := in.Statistics
				p.RxPackets, p.TxPackets = optI64(st.RxPackets), optI64(st.TxPackets)
				p.RxErrors, p.TxErrors = optI64(st.RxErrors), optI64(st.TxErrors)
				p.RxDropped, p.TxDropped = optI64(st.RxDropped), optI64(st.TxDropped)
			}
		}
		if in, ok := raw.Interfaces[spec.NativeID]; ok {
			if r := in.RateStatistics; r != nil {
				if r.RxBytesPerSecond != nil && *r.RxBytesPerSecond >= 0 {
					p.RxBps = model.Some(*r.RxBytesPerSecond)
				}
				if r.TxBytesPerSecond != nil && *r.TxBytesPerSecond >= 0 {
					p.TxBps = model.Some(*r.TxBytesPerSecond)
				}
			}
			if m := in.PMInfo; m != nil {
				p.SFPVendor, p.SFPPart, p.SFPSerial = strings.TrimSpace(m.VendorName), strings.TrimSpace(m.VendorPartNumber), strings.TrimSpace(m.VendorSerial)
			}
			applyDOM(&p, in.PMMonitor)
		}
		if poe, ok := raw.PoE[spec.NativeID]; ok {
			p.PoE = normalizePoE(poe)
		}
		snap.Ports = append(snap.Ports, p)
	}
	var unmapped []string
	for name, in := range raw.Interfaces {
		if !known[name] {
			unmapped = append(unmapped, name)
			// A LAG interface ("lagN") and the ports it is made of, read from
			// the same reply; addresses learned on it are added by ClientInsight.
			if strings.HasPrefix(name, lagPrefix) {
				if m := memberNames(in.Interfaces); len(m) > 0 {
					sortStrings(m)
					agg := model.Aggregate{Name: name, Members: m}
					for _, member := range m {
						if bondState(raw.Interfaces[member].BondStatus) == "up" {
							agg.ActiveMembers = append(agg.ActiveMembers, member)
						}
					}
					snap.Aggregates = append(snap.Aggregates, agg)
				}
			}
		}
	}
	sortStrings(unmapped)
	sortAggregates(snap.Aggregates)
	return Result{Snapshot: snap, Unmapped: unmapped}
}

// bondState reads the state of a bond_status object; "" when there is none or
// it has another shape.
func bondState(raw json.RawMessage) string {
	var o struct {
		State string `json:"state"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &o) != nil {
		return ""
	}
	return strings.ToLower(o.State)
}

// lagPrefix is how AOS-CX names a link aggregation interface ("lag1").
const lagPrefix = "lag"

func sortAggregates(a []model.Aggregate) {
	sort.Slice(a, func(i, j int) bool { return a[i].Name < a[j].Name })
}

// adminUp derives the administrative state. Order: the configured `admin`,
// then `user_config.admin`, then admin_state only when it says "up" (that
// proves the port is enabled); admin_state "down" alone is unknown, not down.
func adminUp(in Interface) model.Optional[bool] {
	if in.Admin != nil {
		if v := upDown(*in.Admin); v.Known() {
			return v
		}
	}
	if in.UserConfig != nil && in.UserConfig.Admin != nil {
		if v := upDown(*in.UserConfig.Admin); v.Known() {
			return v
		}
	}
	if strings.EqualFold(in.AdminState, "up") {
		return model.Some(true)
	}
	return model.None[bool]()
}

func upDown(s string) model.Optional[bool] {
	switch strings.ToLower(s) {
	case "up":
		return model.Some(true)
	case "down":
		return model.Some(false)
	}
	return model.None[bool]() // unknown string stays unavailable
}

// normalizePoE keeps allocated/drawn/status separate. The documented
// <port|pair-a|pair-b> keys: "port" is used for single-signature devices;
// dual-signature (pair-a/pair-b) aggregation is UNVERIFIED and left
// unavailable rather than summed on a guess.
func normalizePoE(in PoEInterface) *model.PoE {
	out := &model.PoE{}
	if in.Measurements != nil && in.Measurements.PowerDrawn != nil {
		out.DrawnWatts = model.Some(*in.Measurements.PowerDrawn)
	}
	if in.Measurements != nil && in.Measurements.Voltage != nil {
		out.Volts = model.Some(*in.Measurements.Voltage)
	}
	if in.Measurements != nil && in.Measurements.Current != nil {
		out.Amps = model.Some(*in.Measurements.Current)
	}
	if m, ok := in.PowerMgmt["port"]; ok && m.PSEAllocatedPower != nil {
		out.AllocatedWatts = model.Some(*m.PSEAllocatedPower)
	}
	if s, ok := in.Status["port"]; ok && s.PoweringStatus != "" {
		out.Status = model.Some(model.PoEStatus(s.PoweringStatus))
		// the class only of a port that is delivering
		if c, ok := pdClass(in.PDInformation["port"].PowerClassification); ok && s.PoweringStatus == "delivering" {
			out.Class = model.Some(c)
		}
	}
	return out
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func optI64(p *int64) model.Optional[int64] {
	if p == nil {
		return model.None[int64]()
	}
	return model.Some(*p)
}

func domNum(m map[string]json.RawMessage, key string) (float64, bool) {
	var f float64
	if raw, ok := m[key]; ok && json.Unmarshal(raw, &f) == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		return f, true
	}
	return 0, false
}

// mwToDBm converts optical power; non-positive power has no dBm value.
func mwToDBm(mw float64) (float64, bool) {
	if mw <= 0 {
		return 0, false
	}
	return 10 * math.Log10(mw), true
}

// applyDOM copies transceiver monitoring onto the port; each value only when
// the optic reported it.
func applyDOM(p *model.Port, pm map[string]map[string]json.RawMessage) {
	if v, ok := domNum(pm["common"], "temperature"); ok {
		p.SFPTempC = model.Some(v)
	}
	if v, ok := domNum(pm["common"], "vcc"); ok {
		p.SFPVolt = model.Some(v)
	}
	lane := pm["1"]
	if v, ok := domNum(lane, "tx_bias"); ok {
		p.SFPCurrentMA = model.Some(v)
	}
	if mw, ok := domNum(lane, "rx_power"); ok {
		if d, ok := mwToDBm(mw); ok {
			p.SFPRxDBm = model.Some(d)
		}
	}
	if mw, ok := domNum(lane, "tx_power"); ok {
		if d, ok := mwToDBm(mw); ok {
			p.SFPTxDBm = model.Some(d)
		}
	}
}
