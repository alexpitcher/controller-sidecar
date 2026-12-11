// Package model is the vendor-independent observation model.
//
// Its central rule (docs/04): never silently fabricate measured fields.
// "Unavailable" is a distinct state from zero/false, and the zero value of
// Optional is unavailable, so forgetting to set a field can never render as
// "port down" or "0 W".
package model

import (
	"encoding/json"
	"time"
)

// Optional is a value that may be unavailable. The zero value is unavailable.
type Optional[T any] struct {
	v     T
	known bool
}

// Some wraps an observed value.
func Some[T any](v T) Optional[T] { return Optional[T]{v: v, known: true} }

// None is an explicitly unavailable value.
func None[T any]() Optional[T] { return Optional[T]{} }

// Get returns the value and whether it was observed.
func (o Optional[T]) Get() (T, bool) { return o.v, o.known }

// Known reports whether the value was observed.
func (o Optional[T]) Known() bool { return o.known }

// MarshalJSON renders unavailable as null.
func (o Optional[T]) MarshalJSON() ([]byte, error) {
	if !o.known {
		return []byte("null"), nil
	}
	return json.Marshal(o.v)
}

// UnmarshalJSON treats null as unavailable.
func (o *Optional[T]) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*o = Optional[T]{}
		return nil
	}
	if err := json.Unmarshal(b, &o.v); err != nil {
		return err
	}
	o.known = true
	return nil
}

// PortKind separates access ports from high-speed uplinks.
type PortKind string

const (
	KindAccess PortKind = "access"
	KindUplink PortKind = "uplink"
)

// PoEStatus mirrors the documented AOS-CX powering_status enum
// (disabled, searching, delivering, denied, power_down, fault, absent).
// Values the connector does not recognise are kept verbatim, not coerced.
type PoEStatus string

// PoE keeps allocated, drawn and status separate (docs/06).
type PoE struct {
	Status         Optional[PoEStatus] `json:"status"`
	DrawnWatts     Optional[float64]   `json:"drawn_watts"`
	AllocatedWatts Optional[float64]   `json:"allocated_watts"`
	Volts          Optional[float64]   `json:"volts"`
	Amps           Optional[float64]   `json:"amps"` // measured current in amperes
	// Class is the powered device's IEEE 802.3 class (0-8) as the switch
	// reports it; unavailable when the reader does not read one.
	Class Optional[int] `json:"class"`
}

// Port is one physical interface on the real device, in the REAL device's
// own naming. Persona numbering is applied only by internal/render.
type Port struct {
	NativeID  string          `json:"native_id"` // e.g. "1/1/1"; never derived from array index
	Kind      PortKind        `json:"kind"`
	AdminUp   Optional[bool]  `json:"admin_up"`
	LinkUp    Optional[bool]  `json:"link_up"`
	SpeedMbps Optional[int64] `json:"speed_mbps"`
	// RxBytes/TxBytes are cumulative counters as the switch reports them
	// (AOS-CX statistics.rx_bytes/tx_bytes). They can reset to zero when an
	// operator clears statistics; that is passed through, not smoothed.
	RxBytes Optional[int64] `json:"rx_bytes"`
	TxBytes Optional[int64] `json:"tx_bytes"`
	// Description is the port's configured label on the real switch (AOS-CX
	// `description`, "" when none). FullDuplex and Autoneg come from the link
	// (AOS-CX `duplex`, `autonegotiation`; Mist `full_duplex`).
	Description string
	FullDuplex  Optional[bool]
	Autoneg     Optional[bool]
	// Configuration of the port on the real switch (AOS-CX Port resource; see
	// aoscx.FetchPortConfig). VLANMode is access, native-untagged or
	// native-tagged; NativeVLAN is the access/native VLAN id (0 = unknown);
	// TrunkVLANs lists the allowed tagged VLAN ids (nil = unknown or none
	// configured); LAG names the aggregate this port is a member of ("" = not
	// in one or unknown) and LACP is that port's LACP mode.
	VLANMode   string
	NativeVLAN int
	TrunkVLANs []int
	LAG        string
	LACP       string
	// Packet, error and drop counters (same cumulative semantics; unavailable
	// is never zero).
	RxPackets, TxPackets Optional[int64]
	RxErrors, TxErrors   Optional[int64]
	RxDropped, TxDropped Optional[int64]
	// Throughput in bytes per second as the switch reports it (AOS-CX
	// rate_statistics; observed key names 2026-12-06), or, for a source with no
	// rate of its own (SNMP), as computed from two polls of the byte counters.
	// Unavailable is never zero.
	RxBps, TxBps Optional[float64]
	// Optics identity from the transceiver's own memory (AOS-CX pm_info).
	SFPVendor, SFPPart, SFPSerial string
	// Transceiver DOM in the units UniFi uses: degrees C, volts, mA, dBm.
	SFPTempC, SFPVolt, SFPCurrentMA, SFPTxDBm, SFPRxDBm Optional[float64]
	PoE                                                 *PoE `json:"poe,omitempty"` // nil: port has no PoE data source at all
}

// PortSpec describes one expected physical port of a known layout. It lives in
// the model so any source (AOS-CX REST, Mist) can be matched to the same
// expectation.
type PortSpec struct {
	NativeID string
	Kind     PortKind
	// CapableMbps is the hardware's documented maximum, informational only;
	// reported speed always comes from observation.
	CapableMbps int64
	// SpeedsMbps is every speed the port reports (hw_intf_info.speeds), ascending.
	SpeedsMbps []int64
}

// SourceHealth says whether the vendor API answered. It is separate from
// port state so an unreachable source is never rendered as "all ports down".
type SourceHealth string

const (
	SourceOK          SourceHealth = "ok"
	SourceUnreachable SourceHealth = "unreachable"
)

// SwitchSnapshot is one timestamped observation of a real switch.
type SwitchSnapshot struct {
	Source     string       `json:"source"`      // "aoscx" or "fixture:<name>"
	Provenance string       `json:"provenance"`  // where the data came from
	ObservedAt time.Time    `json:"observed_at"` // when the sidecar polled
	Health     SourceHealth `json:"health"`
	Ports      []Port       `json:"ports"`

	// Connected is the SOURCE's view of the device (Mist: status connected).
	// Unavailable for a direct CX read. A known false means the source is not
	// seeing the device, so port state is reported as unknown.
	Connected Optional[bool] `json:"connected"`
	// DeviceLastSeen is when the source last heard from the device, when it
	// says so; zero otherwise. It can be much older than ObservedAt for
	// cloud-mediated sources.
	DeviceLastSeen time.Time `json:"device_last_seen"`

	// Client insight (owner-approved read, 2026-12-06): the switch's learned MAC
	// table and LLDP neighbours. MACsKnown / NeighborsKnown separate "none
	// learned" from "not read": an unread table must never render as an empty
	// one. Contains REAL client identifiers; only used when the operator opts in.
	// Health of the real switch (unavailable is never zero, and never invented).
	Hostname string `json:"hostname,omitempty"`
	// ChassisMAC is the switch's own base MAC, the one it sends as its LLDP
	// chassis id (canonical lowercase colon form); "" when not read.
	ChassisMAC string            `json:"chassis_mac,omitempty"`
	UptimeSec  Optional[int64]   `json:"uptime_sec"`
	CPUPct     Optional[float64] `json:"cpu_pct"`
	// PoEBudgetW is the switch's total PoE power available, watts (AOS-CX chassis
	// poe_power.available_power).
	PoEBudgetW Optional[float64] `json:"poe_budget_w"`
	MemPct     Optional[float64] `json:"mem_pct"`

	MACs           []MACEntry `json:"macs,omitempty"`
	MACsKnown      bool       `json:"macs_known,omitempty"`
	Neighbors      []Neighbor `json:"neighbors,omitempty"`
	NeighborsKnown bool       `json:"neighbors_known,omitempty"`

	// Aggregates are the switch's link aggregation groups and the addresses
	// learned on them. A switch reports such an address with the aggregate as
	// its port, not a member port, so it is in no entry of MACs and is never
	// attributed to a physical port. AggregateMACsKnown separates "none
	// learned" from "not read", as MACsKnown does. A reader that does not read
	// aggregates leaves both empty.
	Aggregates         []Aggregate `json:"aggregates,omitempty"`
	AggregateMACsKnown bool        `json:"aggregate_macs_known,omitempty"`
}

// Aggregate is one link aggregation group, by the switch's own name for it.
type Aggregate struct {
	Name string `json:"name"`
	// Members are the native names of its member ports; nil = not read.
	Members []string `json:"members,omitempty"`
	// ActiveMembers are the members the switch reports as forwarding in the
	// aggregate (with an active-backup bond on the far side only one is); nil =
	// the switch did not say.
	ActiveMembers []string `json:"active_members,omitempty"`
	// MACs are the addresses learned on the aggregate; each entry's Port is Name.
	MACs []MACEntry `json:"macs,omitempty"`
}

// MACEntry is one learned address on one port (native port name).
type MACEntry struct {
	Port   string `json:"port"`
	MAC    string `json:"mac"` // canonical lowercase colon form
	VLAN   int    `json:"vlan"`
	Static bool   `json:"static"`
}

// Neighbor is one LLDP neighbour seen on a port (native port name). Every text
// field is as the neighbour advertised it.
type Neighbor struct {
	Port            string   `json:"port"`
	ChassisID       string   `json:"chassis_id"`
	PortID          string   `json:"port_id"`
	Name            string   `json:"name,omitempty"`
	Description     string   `json:"description,omitempty"`
	PortDescription string   `json:"port_description,omitempty"`
	MgmtIPs         []string `json:"mgmt_ips,omitempty"`
	// The rest of what LLDP carries, for sources that report it; empty when not
	// read. Subtypes use the LLDP-MIB names ("macAddress", "interfaceName",
	// "local", ...). Capabilities use the LLDP-MIB names (LldpSystemCapabilitiesMap:
	// "other", "repeater", "bridge", "wlanAccessPoint", "router", "telephone",
	// "docsisCableDevice", "stationOnly"), in that order.
	ChassisIDSubtype string   `json:"chassis_id_subtype,omitempty"`
	PortIDSubtype    string   `json:"port_id_subtype,omitempty"`
	CapsSupported    []string `json:"caps_supported,omitempty"`
	CapsEnabled      []string `json:"caps_enabled,omitempty"`
}

// Fresh reports whether the snapshot is recent enough to render as live.
func (s SwitchSnapshot) Fresh(now time.Time, maxAge time.Duration) bool {
	return s.Health == SourceOK && !s.ObservedAt.IsZero() && now.Sub(s.ObservedAt) <= maxAge
}
