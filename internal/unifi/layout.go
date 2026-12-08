package unifi

// Layouts describe the physical shape of a persona: ports and radios. The data
// is in layouts.json (one generic loader, layout_load.go); this file holds the
// types.
//
// Counts, speeds, PoE class and radio MIMO/width/gain come from Ubiquiti's
// published tech specs (techspecs.ui.com, fetched 2026-11-13) and are tagged
// SpecVerified. Anything those pages do not state (port numbering, inform
// media strings, radio_caps bitmaps, min TX power) is listed in
// Layout.Unverified and must be settled from a controller/device capture
// before it is put on the wire. Layouts describe the *persona*, never the real
// device: the real device's capabilities (e.g. CX 60 W PoE vs EAV 90 W) are
// reported only from observation.

// PortDesc is one persona port.
type PortDesc struct {
	Idx         int    // persona port_idx; numbering is UNVERIFIED for switches
	Name        string // "Port N"
	Role        string // "access" | "high-speed" | "management" | "uplink"
	Connector   string // "RJ45" | "QSFP28"
	SpeedsMbps  []int  // speeds the persona's hardware supports, ascending
	PoEMaxWatts int    // per-port PSE maximum (PoE+++ = 90); 0 = no PoE
	IsUplink    bool   // upstream-style is_uplink default
}

// RadioDesc is one persona radio, shaped like upstream's inform.Radio.
type RadioDesc struct {
	Name        string // inform radio table "name", e.g. "wifi-6e" (convention INFERRED from upstream)
	Radio       string // "ng" | "na" | "6e"
	BandGHz     string
	NSS         int // spatial streams (spec-verified)
	MaxWidthMHz int // spec-verified
	AntennaGain int // dBi, spec-verified
	MaxTxPower  int // dBm; see Notes where the spec is ambiguous
	Notes       string
}

type Layout struct {
	Ports             []PortDesc
	Radios            []RadioDesc
	Unnumbered        []string // physical ports the spec lists but gives no role/numbering for
	MinNetworkVersion string   // "" = not stated by the spec
	SpecSource        string
	Unverified        []string
}

func portName(i int) string { return "Port " + itoa(i) }

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [8]byte
	n := len(b)
	for ; i > 0; i /= 10 {
		n--
		b[n] = byte('0' + i%10)
	}
	return string(b[n:])
}

// Layout returns the persona's researched layout from layouts.json, keyed by
// its inform model code (zero Layout for a persona without one).
func (p Persona) Layout() Layout { return layouts()[p.ModelCode] }

// InformRadioTable renders the radio layout using the key names of the pinned
// upstream emulator's radio descriptor (name, radio, ht, min_txpower,
// max_txpower, nss, radio_caps, antenna_gain: VERIFIED present upstream).
// radio_caps is 0 and min_txpower is upstream's convention (both UNVERIFIED for
// this model). Returns nil for personas with no radios.
func (l Layout) InformRadioTable() []map[string]any {
	var out []map[string]any
	for _, r := range l.Radios {
		out = append(out, map[string]any{
			"name": r.Name, "radio": r.Radio, "ht": itoa(r.MaxWidthMHz),
			"min_txpower": 5, "max_txpower": r.MaxTxPower,
			"nss": r.NSS, "radio_caps": 0, "antenna_gain": r.AntennaGain,
		})
	}
	return out
}
