// Package render turns canonical snapshots into UniFi inform port rows.
//
// Field-name status (docs/10): port_idx, name, ifname, is_uplink, up, speed
// are present in the pinned upstream emulator's port_table. The PoE keys
// (poe_enable, poe_good, poe_power) and "enable" are UNVERIFIED names from
// general knowledge of UniFi payloads: they are isolated in poeKeys below and
// must be confirmed against a real controller capture (test M1/M2) before
// anyone relies on them. Byte counters rx_bytes/tx_bytes come from AOS-CX statistics.rx_bytes/tx_bytes (VERIFIED field names).
package render

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

type PortMapEntry struct {
	Native string `yaml:"native"`
	Idx    int    `yaml:"idx"`
	Uplink bool   `yaml:"uplink"`
}

type PortMap struct {
	Persona   string `yaml:"persona"`
	RealModel string `yaml:"real_model"`
	NoPoE     bool   `yaml:"no_poe"`
	// MACAlias maps a REAL device MAC (colon, lowercase) to the virtual MAC the
	// controller knows that device by. A real AP seen on a switch port would
	// otherwise be a stranger to the controller (a client on port 1) instead of
	// the adopted AP it already has; with the alias the controller joins them.
	// Set at run time, not read from a manifest.
	MACAlias map[string]string `yaml:"-"`
	Ports    []PortMapEntry    `yaml:"ports"`
}

// LoadPortMap parses strictly and rejects duplicate native IDs / indexes.
func LoadPortMap(path string) (*PortMap, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var pm PortMap
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&pm); err != nil {
		return nil, fmt.Errorf("portmap %s: %w", path, err)
	}
	seenN, seenI := map[string]bool{}, map[int]bool{}
	for _, e := range pm.Ports {
		if e.Idx <= 0 || seenN[e.Native] || seenI[e.Idx] {
			return nil, fmt.Errorf("portmap %s: bad or duplicate entry %+v", path, e)
		}
		seenN[e.Native], seenI[e.Idx] = true, true
	}
	return &pm, nil
}

// SetUplinks marks exactly the listed real ports as uplinks and clears the
// flag everywhere else. A name the manifest does not contain is an error
// (a typo must not silently leave the switch with no uplink).
func (pm *PortMap) SetUplinks(natives []string) error {
	want := map[string]bool{}
	for _, n := range natives {
		want[n] = true
	}
	for _, e := range pm.Ports {
		delete(want, e.Native)
	}
	if len(want) > 0 {
		missing := make([]string, 0, len(want))
		for n := range want {
			missing = append(missing, n)
		}
		sort.Strings(missing)
		return fmt.Errorf("uplink_ports %v are not in the port map for %s", missing, pm.Persona)
	}
	set := map[string]bool{}
	for _, n := range natives {
		set[n] = true
	}
	for i := range pm.Ports {
		pm.Ports[i].Uplink = set[pm.Ports[i].Native]
	}
	return nil
}

// DeviceSilenceLimit is how long a source may have gone without hearing from
// the device before the ports it reports are treated as unknown.
var DeviceSilenceLimit = 10 * time.Minute

// Result of rendering.
type Result struct {
	Rows []map[string]any
	// Unmapped: real ports with no persona port (reported, never folded).
	Unmapped []string
	// Dropped: data discarded because the persona cannot carry it.
	Dropped []string
	// LLDP is the rendered lldp_table when the neighbours were read (nil = not
	// read, leave the key out).
	LLDP []map[string]any
	// Stale: snapshot not fresh. Last-known values are still rendered (never
	// "everything down"); the caller must surface staleness.
	Stale bool
}

// Fixed key names. Unverified ones are grouped for easy confirmation.
var poeKeys = struct{ Enable, Good, Power string }{"poe_enable", "poe_good", "poe_power"}

// Switch renders one row per mapped port, in persona index order. Unavailable
// values are OMITTED, not zeroed.
func Switch(s model.SwitchSnapshot, pm *PortMap, now time.Time, maxAge time.Duration) Result {
	res := Result{Stale: !s.Fresh(now, maxAge)}
	// A source that says it is not seeing the device (Mist: disconnected)
	// cannot vouch for any port: report unknown, like a stale snapshot.
	if c, ok := s.Connected.Get(); ok && !c {
		res.Stale = true
	}
	// A cloud source can keep serving old port data for a device that went
	// quiet. If the source says when it last heard from the device and that is
	// too long ago, the ports are unknown. The limit is a project choice, not a
	// vendor figure.
	if !s.DeviceLastSeen.IsZero() && now.Sub(s.DeviceLastSeen) > DeviceSilenceLimit {
		res.Stale = true
	}
	byNative := map[string]model.Port{}
	for _, p := range s.Ports {
		byNative[p.NativeID] = p
	}
	mapped := map[string]bool{}
	entries := append([]PortMapEntry(nil), pm.Ports...)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Idx < entries[j].Idx })
	poeDropped := false
	for _, e := range entries {
		mapped[e.Native] = true
		p, ok := byNative[e.Native]
		row := map[string]any{
			"port_idx":  e.Idx,
			"name":      "Port " + strconv.Itoa(e.Idx),
			"is_uplink": e.Uplink,
		}
		if ok {
			// the port's configured label on the real switch is its name; an
			// unlabelled port keeps "Port N"
			if d := strings.TrimSpace(p.Description); d != "" {
				if len(d) > 64 {
					d = d[:64]
				}
				row["name"] = d
			}
			if v, k := p.FullDuplex.Get(); k && p.LinkUp.Known() {
				row["full_duplex"] = v
			}
			if v, k := p.Autoneg.Get(); k {
				row["autoneg"] = v
			}
			if up, k := p.LinkUp.Get(); k {
				row["up"] = up
				if sp, k := p.SpeedMbps.Get(); k && up {
					row["speed"] = sp
				}
			}
			if en, k := p.AdminUp.Get(); k {
				row["enable"] = en
			}
			// Cumulative counters (AOS-CX statistics.rx_bytes/tx_bytes; the
			// inform keys rx_bytes/tx_bytes are present upstream). Omitted
			// when not observed, never zero.
			if v, k := p.RxBytes.Get(); k {
				row["rx_bytes"] = v
			}
			if v, k := p.TxBytes.Get(); k {
				row["tx_bytes"] = v
			}
			for key, v := range map[string]model.Optional[int64]{
				"rx_packets": p.RxPackets, "tx_packets": p.TxPackets,
				"rx_errors": p.RxErrors, "tx_errors": p.TxErrors,
				"rx_dropped": p.RxDropped, "tx_dropped": p.TxDropped,
			} {
				if n, k := v.Get(); k {
					row[key] = n
				}
			}
			// Throughput (UniFi: rx_bytes-r, tx_bytes-r, bytes-r, floats) and optics
			// identity (sfp_found, sfp_vendor, sfp_part, sfp_serial; strings). The
			// optics only when the transceiver reported a part: never invented.
			rx, rk := p.RxBps.Get()
			tx, tk := p.TxBps.Get()
			if rk {
				row["rx_bytes-r"] = rx
			}
			if tk {
				row["tx_bytes-r"] = tx
			}
			if rk && tk {
				row["bytes-r"] = rx + tx
			}
			if p.SFPPart != "" || p.SFPVendor != "" {
				row["sfp_found"] = true
				row["sfp_vendor"], row["sfp_part"], row["sfp_serial"] = p.SFPVendor, p.SFPPart, p.SFPSerial
				for k, v := range map[string]model.Optional[float64]{
					"sfp_temperature": p.SFPTempC, "sfp_voltage": p.SFPVolt, "sfp_current": p.SFPCurrentMA,
					"sfp_txpower": p.SFPTxDBm, "sfp_rxpower": p.SFPRxDBm,
				} {
					if f, ok := v.Get(); ok {
						row[k] = f
					}
				}
			}
			if p.PoE != nil {
				if pm.NoPoE {
					poeDropped = true
				} else {
					renderPoE(row, p.PoE)
				}
			}
		}
		res.Rows = append(res.Rows, row)
	}
	if s.MACsKnown || s.NeighborsKnown {
		idxOf := map[string]PortMapEntry{}
		for _, e := range entries {
			idxOf[e.Native] = e
		}
		if s.MACsKnown {
			attachMACTables(res.Rows, s.MACs, idxOf, pm.MACAlias)
		}
		if s.NeighborsKnown {
			res.LLDP = LLDPRows(s.Neighbors, idxOf, pm.MACAlias)
		}
	}
	for _, p := range s.Ports {
		if !mapped[p.NativeID] {
			res.Unmapped = append(res.Unmapped, p.NativeID)
		}
	}
	if poeDropped {
		res.Dropped = append(res.Dropped, "poe (persona has no PoE)")
	}
	return res
}

func renderPoE(row map[string]any, poe *model.PoE) {
	if st, ok := poe.Status.Get(); ok {
		row[poeKeys.Enable] = st != "disabled" && st != "absent"
		row[poeKeys.Good] = st == "delivering"
	}
	if v, ok := poe.Volts.Get(); ok {
		row["poe_voltage"] = strconv.FormatFloat(v, 'f', 2, 64)
	}
	if a, ok := poe.Amps.Get(); ok {
		// UniFi shows poe_current in milliamps ("{{current}} mA" in the controller's own
		// UI; lab #3 17:40Z); AOS-CX measures amperes.
		row["poe_current"] = strconv.FormatFloat(a*1000, 'f', 2, 64)
	}
	if w, ok := poe.DrawnWatts.Get(); ok {
		row[poeKeys.Power] = strconv.FormatFloat(w, 'f', 2, 64) // a string with two decimals, as real UniFi gear reports it (lab ground truth, 11.1.61)
	}
}

// MaxMACsPerPort bounds a port's mac_table. A port that learned more is not
// truncated into a misleading partial list: it carries none.
const MaxMACsPerPort = 64

// attachMACTables adds mac_table to the rows of access ports whose table was
// read. Uplink ports get none: everything on the network is learned behind
// them, and a controller that attributes a client to the port it was seen on
// would pile every client onto the uplink (the production controller does
// exactly that today: 43 of 43 wired clients on one port). A port with no
// entries gets an empty list (read, nothing learned); a port over the cap gets
// none (unknown).
//
// EXPERIMENTAL key shape (UniFi port_table[].mac_table items
// {mac, vlan, age, static, uptime}, from community clients of the controller
// API): nobody has confirmed that a 10.6.109 controller accepts it from a
// device inform and attributes clients; that is the first lab test.
func attachMACTables(rows []map[string]any, macs []model.MACEntry, byNative map[string]PortMapEntry, alias map[string]string) {
	perIdx := map[int][]map[string]any{}
	for _, m := range macs {
		e, ok := byNative[m.Port]
		if !ok || e.Uplink {
			continue
		}
		perIdx[e.Idx] = append(perIdx[e.Idx], map[string]any{"mac": aliasMAC(m.MAC, alias), "vlan": m.VLAN, "static": m.Static})
	}
	for _, row := range rows {
		idx, _ := row["port_idx"].(int)
		up, _ := row["is_uplink"].(bool)
		if up {
			continue
		}
		list := perIdx[idx]
		if len(list) > MaxMACsPerPort {
			continue
		}
		if list == nil {
			list = []map[string]any{}
		}
		row["mac_table"] = list
	}
}

// controllerPortName is the name the controller gives persona port idx: "Port N" for
// 1-24 and "QSFP28 N-24" for the four cages. The controller matches an lldp_table row
// to a port by this name, so a row naming the cage "Port 25" is rejected and the
// switch's "Connected To" stays empty (the test-bed record, 11.1.61).
func controllerPortName(idx int) string {
	if idx >= 25 && idx <= 28 {
		return "QSFP28 " + strconv.Itoa(idx-24)
	}
	return "Port " + strconv.Itoa(idx)
}

// LLDPRows renders the neighbours as lldp_table entries on persona port
// indexes. EXPERIMENTAL key shape from community clients of the controller
// API: chassis_id, port_id, local_port_idx, local_port_name, is_wired,
// chassis_name, chassis_descr, port_desc, plus management addresses.
func LLDPRows(ns []model.Neighbor, byNative map[string]PortMapEntry, alias map[string]string) []map[string]any {
	out := []map[string]any{}
	for _, n := range ns {
		e, ok := byNative[n.Port]
		if !ok {
			continue
		}
		r := map[string]any{
			"chassis_id": aliasMAC(n.ChassisID, alias), "port_id": aliasMAC(n.PortID, alias),
			"local_port_idx": e.Idx, "local_port_name": controllerPortName(e.Idx), "is_wired": true,
		}
		if e.Uplink {
			if pid, ok := upstreamPortID(n); ok {
				r["port_id"] = pid
			}
		}
		if n.Name != "" {
			r["chassis_name"] = n.Name
		}
		if n.Description != "" {
			r["chassis_descr"] = n.Description
		}
		if n.PortDescription != "" {
			r["port_desc"] = n.PortDescription
		}
		if len(n.MgmtIPs) > 0 {
			r["management_addresses"] = n.MgmtIPs
		}
		out = append(out, r)
	}
	return out
}

var (
	controllerPortRe = regexp.MustCompile(`(?i)\bport\s*(\d+)`)
	ethIfnameRe      = regexp.MustCompile(`^eth(\d+)$`)
)

// upstreamPortID gives the neighbour's port in the one form the controller can
// number. Controller 11.1.61 takes the upstream port number of an uplink from
// the lldp_table row's port_id with the pattern (?i)\bport\s*(\d+) and nothing
// else (docs/11 R-TOPO-1); a UniFi gateway advertises a MAC there, so the
// topology shows "undefined" for its port. When the neighbour names its port
// ethN (as port_id or port description), this returns "Port N+1".
//
// ASSUMPTION: ethN is port N+1 on the upstream device. That holds for every
// row of the controller's device database copy in internal/emu and for the one
// gateway the lab observed (eth10 = port 11); it is not known for every
// device. It is applied only on the persona's uplink ports, where the
// controller needs the number, so an ordinary host that calls its NIC eth0 on
// an access port keeps what it advertised.
func upstreamPortID(n model.Neighbor) (string, bool) {
	if controllerPortRe.MatchString(n.PortID) {
		return "", false // already in a form the controller reads
	}
	for _, v := range []string{n.PortID, n.PortDescription} {
		if m := ethIfnameRe.FindStringSubmatch(strings.TrimSpace(v)); m != nil {
			if k, err := strconv.Atoi(m[1]); err == nil && k < 4096 {
				return "Port " + strconv.Itoa(k+1), true
			}
		}
	}
	return "", false
}

// aliasMAC returns the virtual MAC for a real one that has an alias, and the
// input unchanged otherwise (including values that are not MACs).
func aliasMAC(v string, alias map[string]string) string {
	if len(alias) == 0 {
		return v
	}
	if n, ok := model.NormalizeMAC(v); ok {
		if a, ok := alias[n]; ok {
			return a
		}
	}
	return v
}
