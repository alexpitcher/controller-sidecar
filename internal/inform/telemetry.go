package inform

// controller-sidecar addition (not in upstream unifi-emu): live telemetry overlay.
//
// Upstream renders static tables: every switch port is reported
// {up:true, speed:1000, full_duplex:true, rx_bytes:0, tx_bytes:0} whatever the
// real device is doing. A bridge that reports a real device must never
// fabricate that state, so once a Telemetry is attached to a Session:
//
//  1. the five dynamic port keys are STRIPPED from every default (or
//     controller-echoed) port row, so a port with no observation carries no
//     up/speed claim at all rather than an invented one;
//  2. observed keys from the Telemetry rows are merged onto the row with the
//     same port_idx (identity keys such as ifname, media and poe_caps are kept).
//
// How the controller renders a port row that has no "up" key is UNVERIFIED and
// is a test item for M0/M1 on an isolated controller.

import (
	"encoding/json"
	"net"
	"strconv"
	"strings"
)

// dynamicPortKeys are the per-port state keys upstream hard-codes. With a
// Telemetry attached they come only from observation.
var dynamicPortKeys = []string{"up", "speed", "full_duplex", "rx_bytes", "tx_bytes"}

// dynamicRadioKeys / dynamicRadioStatKeys are the per-radio state keys
// upstream fills with defaults (channel 1/36/5, tx_power = the model maximum,
// zeroed utilisation and station counts). With telemetry attached they come
// only from observation. "ht" (channel width) is deliberately NOT stripped:
// the controller may require it, and it is listed as a remaining default in
// docs/10.
var (
	dynamicRadioKeys     = []string{"channel", "tx_power"}
	dynamicRadioStatKeys = []string{"channel", "tx_power", "cu_self_tx", "cu_self_rx", "cu_total", "num_sta", "noise"}
)

// Telemetry is one observation to overlay on the next informs.
type Telemetry struct {
	// Ports holds observed per-port keys. Every row must carry an integer
	// "port_idx"; rows whose port_idx matches no port in the table are dropped
	// (a telemetry row can never add a port the persona does not have).
	Ports []map[string]any

	// LLDP, when non-nil, REPLACES the switch's lldp_table with exactly the
	// observed neighbours (an empty non-nil slice means "none seen"). nil leaves
	// the key out. Switches only. EXPERIMENTAL key shape (docs/15): see
	// render.LLDPRows.
	LLDP []map[string]any

	// System is the device's OBSERVED health. With any Telemetry attached the
	// upstream placeholders (sys_stats cpu 1.5 and fixed memory, system-stats
	// cpu 1.5 / mem 50, and the emulator's own uptime) are removed: they were
	// invented, not measured. Only what is observed here is reported.
	System *SystemObs

	// AP only. Radios and RadioStats are keyed by the persona radio "name"
	// ("wifi-ng", "wifi-na", "wifi-6e"); rows naming a radio the persona does
	// not have are dropped. VAPs, when non-nil, REPLACES vap_table with exactly
	// the observed virtual APs (an empty non-nil slice means "none observed"):
	// the persona never invents a VAP or a station.
	Radios     []map[string]any
	RadioStats []map[string]any
	VAPs       []map[string]any
	// Hostname, when set, replaces the device's reported hostname (the real device's own
	// name, so the controller can show it instead of a model name). Sanitised on use.
	Hostname string
	// IP, when a valid IPv4 address, replaces the device's reported ip (the real
	// device's current address instead of the one fixed in the descriptor).
	IP string

	// Notifs are event payloads (AP only) sent as separate notification informs right
	// after the regular one: the controller fills its per-channel spectrum table from
	// EVT_AP_QuickScanEvent notifications, not from the periodic inform (the test-bed record,
	// proven live on 11.1.61, 2026-12-07).
	Notifs []map[string]any

	// TotalMaxPower, when set, is a switch's total PoE budget in watts (total_max_power):
	// without it the controller reads the budget as 0 W and warns every PoE device
	// on the switch that power is nearly out (the test-bed record, 2026-12-07).
	TotalMaxPower *float64

	// Extra keys merged into the inform as they are (if_table, lldp_table).
	Extra map[string]any
}

// SystemObs is observed device health; a nil field is unavailable.
type SystemObs struct {
	UptimeSec *int64
	CPUPct    *float64
	MemPct    *float64
}

// SetTelemetry attaches t (nil detaches and restores upstream's static
// behaviour). Like the rest of Session it is not safe for concurrent use.
func (s *Session) SetTelemetry(t *Telemetry) { s.telemetry = t }

// applyTelemetry rewrites m["port_table"] in place. m has already been through
// the default tables and the setstate echo, so port_table is either a
// []map[string]any (defaults) or a json.RawMessage (controller echo).
func (s *Session) applyTelemetry(m map[string]any) {
	if s.telemetry == nil {
		return
	}
	if h := SanitizeHostname(s.telemetry.Hostname); h != "" {
		m["hostname"] = h
	}
	if ip := net.ParseIP(s.telemetry.IP).To4(); ip != nil {
		m["ip"] = ip.String()
	}
	s.applyAPTelemetry(m)
	s.applySystemObs(m)
	if s.telemetry.TotalMaxPower != nil && s.desc.Type == "usw" {
		m["total_max_power"] = *s.telemetry.TotalMaxPower
	}
	if s.telemetry.LLDP != nil && s.desc.Type == "usw" {
		m["lldp_table"] = s.telemetry.LLDP
	}
	raw, ok := m["port_table"]
	if !ok {
		return // not a device type with a port table, or not yet adopted
	}
	rows, ok := portRows(raw)
	if !ok {
		return
	}
	byIdx := make(map[int]map[string]any, len(rows))
	for _, r := range rows {
		for _, k := range dynamicPortKeys {
			delete(r, k)
		}
		if idx, ok := asInt(r["port_idx"]); ok {
			byIdx[idx] = r
		}
	}
	for _, obs := range s.telemetry.Ports {
		idx, ok := asInt(obs["port_idx"])
		if !ok {
			continue
		}
		row, ok := byIdx[idx]
		if !ok {
			continue
		}
		for k, v := range obs {
			if k == "port_idx" {
				continue
			}
			row[k] = v
		}
	}
	m["port_table"] = rows
}

// mergeByKey strips stripKeys from every row of m[table], then merges the
// observed rows onto the row with the same value of key.
func (s *Session) mergeByKey(m map[string]any, table, key string, stripKeys []string, observed []map[string]any) {
	raw, ok := m[table]
	if !ok {
		return
	}
	rows, ok := portRows(raw)
	if !ok {
		return
	}
	by := make(map[string]map[string]any, len(rows))
	for _, r := range rows {
		for _, k := range stripKeys {
			delete(r, k)
		}
		if n, ok := r[key].(string); ok {
			by[n] = r
		}
	}
	for _, obs := range observed {
		n, ok := obs[key].(string)
		if !ok {
			continue
		}
		row, ok := by[n]
		if !ok {
			continue
		}
		for k, v := range obs {
			if k != key {
				row[k] = v
			}
		}
	}
	m[table] = rows
}

// applyAPTelemetry handles the AP-only tables. Called from applyTelemetry.
func (s *Session) applyAPTelemetry(m map[string]any) {
	t := s.telemetry
	// Any device type: the service attaches Extra only to its AP and switch
	// personas; cmd/topoprobe also gives a synthetic gateway its tables this way.
	for k, v := range t.Extra {
		m[k] = v
	}
	s.mergeByKey(m, "radio_table", "name", dynamicRadioKeys, t.Radios)
	s.mergeByKey(m, "radio_table_stats", "name", dynamicRadioStatKeys, t.RadioStats)
	if t.VAPs != nil {
		if _, has := m["vap_table"]; has {
			m["vap_table"] = t.VAPs
		}
	}
}

func portRows(v any) ([]map[string]any, bool) {
	switch t := v.(type) {
	case []map[string]any:
		return t, true
	case json.RawMessage:
		var rows []map[string]any
		if err := json.Unmarshal(t, &rows); err != nil {
			return nil, false
		}
		return rows, true
	}
	return nil, false
}

// asInt accepts the int and float64 forms a port_idx takes depending on
// whether the row was built in Go or decoded from JSON.
func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), n == float64(int(n))
	}
	return 0, false
}

// applySystemObs replaces invented health with observed health.
func (s *Session) applySystemObs(m map[string]any) {
	delete(m, "sys_stats")
	delete(m, "system-stats")
	o := s.telemetry.System
	if o == nil {
		return
	}
	if o.UptimeSec != nil {
		m["uptime"] = *o.UptimeSec
	}
	// system-stats carries only what was observed: a source that knows the
	// uptime but not CPU or memory sends the uptime alone, never a zero.
	if o.CPUPct != nil || o.MemPct != nil || o.UptimeSec != nil {
		ss := map[string]any{}
		if o.CPUPct != nil {
			ss["cpu"] = strconv.FormatFloat(*o.CPUPct, 'f', 1, 64)
		}
		if o.MemPct != nil {
			ss["mem"] = strconv.FormatFloat(*o.MemPct, 'f', 1, 64)
		}
		if o.UptimeSec != nil {
			ss["uptime"] = strconv.FormatInt(*o.UptimeSec, 10)
		}
		m["system-stats"] = ss
	}
}

// SanitizeHostname makes a real device name safe to report as a hostname: letters,
// digits, dot, underscore and hyphen only (anything else becomes a hyphen), at most
// 63 bytes, no leading or trailing separators. "" when nothing usable is left.
func SanitizeHostname(in string) string {
	b := make([]byte, 0, len(in))
	for i := 0; i < len(in) && len(b) < 63; i++ {
		c := in[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
			b = append(b, c)
		default:
			b = append(b, '-')
		}
	}
	return strings.Trim(string(b), "-._")
}
