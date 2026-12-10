package aoss

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// VendorName is the connector's name in logs, config (sources.devices type)
// and the support matrix.
const VendorName = "aos-s"

const maxMACRows = 20000

var (
	// ErrNoPorts: system/status/switch listed no front-panel port, so there is
	// nothing to choose a persona from. Nothing is guessed instead.
	ErrNoPorts = errors.New("aoss: the switch reported no physical ports (system/status/switch has no data_ports)")
	// ErrStacked: a stack reports its ports per member, which is not read here.
	ErrStacked = errors.New("aoss: the switch reports itself as stacked; only a standalone switch is supported")
	// ErrPortNaming: the port names of system/status/switch do not match the
	// ids of the ports resource for at least half of the layout.
	ErrPortNaming = errors.New("aoss: port names of system/status/switch do not match the ids of the ports resource")
)

// Reader is the ArubaOS-Switch implementation of connector.SwitchReader.
type Reader struct {
	S *Session
	// Clients adds the MAC table and LLDP neighbours to each snapshot.
	Clients bool
	// Slots limits the persona to the line cards in these slots of a modular
	// chassis ("A", "B", ...), by the letters a port name starts with. Empty:
	// every port. A chassis with more ports than any UniFi model cannot be one
	// persona; this presents part of it.
	Slots []string
	// SNMP, when set, adds uptime, CPU, memory and the PoE budget (snmp.go).
	SNMP *Health
	// Source labels snapshots ("aos-s-live" when empty).
	Source string
	// Now is the clock (time.Now when nil); tests set it.
	Now func() time.Time

	mu        sync.Mutex
	layout    []model.PortSpec
	lastNotes map[string]bool
	// refused are optional resources this account may not read (401 or 403
	// after a new login): they are not asked for again in this run, so a
	// refusal costs one extra login, not one per poll.
	refused map[string]bool
	// sfp caches the identity of each transceiver by serial number.
	sfp map[string]transceiver
}

// errSkipped: an optional resource that was refused earlier in this run.
var errSkipped = errors.New("aoss: not asked again (refused earlier in this run)")

// optional reads a resource whose absence does not fail the poll. class names
// the kind of resource for the refusal memory ("" = the path itself).
func (r *Reader) optional(ctx context.Context, class, path string, v any) error {
	if class == "" {
		class = path
	}
	r.mu.Lock()
	skip := r.refused[class]
	r.mu.Unlock()
	if skip {
		return errSkipped
	}
	err := r.S.getJSON(ctx, path, v)
	var ae *AccessError
	var se *StatusError
	// a 2530 on YA.16.11 was seen to answer a resource it will not give this
	// account with 400 "Access is unauthorized." instead of 401 or 403
	if errors.As(err, &ae) || errors.As(err, &se) && se.Status == http.StatusBadRequest {
		r.mu.Lock()
		if r.refused == nil {
			r.refused = map[string]bool{}
		}
		r.refused[class] = true
		r.mu.Unlock()
	}
	return err
}

// NewReader wraps a Session.
func NewReader(s *Session) *Reader { return &Reader{S: s} }

var _ connector.SwitchReader = (*Reader)(nil)

func (r *Reader) Vendor() string { return VendorName }

func (r *Reader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// copperSubType is the only sub_type form that is parsed: copper rates in
// Mbit/s separated by slashes ("10/100TX", "100/1000T").
var copperSubType = regexp.MustCompile(`^([0-9]+(?:/[0-9]+)*)TX?$`)

// layoutOf builds the port layout from system/status/switch, in the order the
// switch lists its ports. A port typed PT_RJ45, or with no type, is an access
// port; any other type (PT_GBIC in the recording) is a cage, hence uplink
// class. Ports the switch marks internal are not front-panel ports.
func layoutOf(st switchStatus, slots []string) ([]model.PortSpec, map[string]dataPort) {
	var layout []model.PortSpec
	byName := map[string]dataPort{}
	for _, b := range st.Blades {
		for _, dp := range b.DataPorts {
			if dp.PortName == "" || dp.IsInternal || !inSlots(dp.PortName, slots) {
				continue
			}
			if _, dup := byName[dp.PortName]; dup {
				continue
			}
			spec := model.PortSpec{NativeID: dp.PortName, Kind: model.KindAccess}
			if dp.Type != "" && dp.Type != "PT_RJ45" {
				spec.Kind = model.KindUplink
			}
			if m := copperSubType.FindStringSubmatch(dp.SubType); m != nil {
				for _, f := range strings.Split(m[1], "/") {
					if v, err := strconv.ParseInt(f, 10, 64); err == nil && v > 0 {
						spec.SpeedsMbps = append(spec.SpeedsMbps, v)
					}
				}
				sort.Slice(spec.SpeedsMbps, func(i, j int) bool { return spec.SpeedsMbps[i] < spec.SpeedsMbps[j] })
				if n := len(spec.SpeedsMbps); n > 0 {
					spec.CapableMbps = spec.SpeedsMbps[n-1]
				}
			}
			// "10GbE-T" (seen on a 5406R's 10GBASE-T card) names only the top
			// rate: the port linked at 1000 there, so the list of speeds stays
			// unknown and only the informational maximum is set
			if dp.SubType == "10GbE-T" {
				spec.CapableMbps = 10000
			}
			byName[dp.PortName] = dp
			layout = append(layout, spec)
		}
	}
	return layout, byName
}

// poeSupported is the switch's own statement of PoE for the ports shown. A
// fixed switch gives is_poe_supported at the top level; a 5406R zl2 (KB.16.11,
// lab run 2026-12-10) gives none there and one per line card. With neither, a
// shown port that carries a PoE status is the switch saying it has PoE;
// otherwise PoE stays unknown (nil).
func poeSupported(st switchStatus, slots []string, shown map[string]dataPort) *bool {
	if st.IsPoESupported != nil {
		return st.IsPoESupported
	}
	yes, flagged := false, false
	for _, b := range st.Blades {
		if b.IsPoESupported == nil {
			continue
		}
		for _, dp := range b.DataPorts {
			if _, ok := shown[dp.PortName]; ok && inSlots(dp.PortName, slots) {
				flagged = true
				yes = yes || *b.IsPoESupported
				break
			}
		}
	}
	if !yes {
		for _, dp := range shown {
			if dp.PoEStatus != "" {
				yes, flagged = true, true
				break
			}
		}
	}
	if !flagged {
		return nil
	}
	return &yes
}

// slotOf is the letters a port name starts with ("A" of "A12"; "" of "12").
func slotOf(port string) string {
	i := 0
	for i < len(port) && (port[i] < '0' || port[i] > '9') {
		i++
	}
	return strings.ToUpper(port[:i])
}

func inSlots(port string, slots []string) bool {
	if len(slots) == 0 {
		return true
	}
	for _, s := range slots {
		if strings.EqualFold(strings.TrimSpace(s), slotOf(port)) {
			return true
		}
	}
	return false
}

// partNumber is what the pairing table is asked about: the chassis part
// number, or, when the ports shown all belong to one line card of a modular
// chassis, that card's own part number.
func partNumber(st switchStatus, slots []string) string {
	var cards []string
	for _, b := range st.Blades {
		shown := false
		for _, dp := range b.DataPorts {
			shown = shown || (dp.PortName != "" && !dp.IsInternal && inSlots(dp.PortName, slots))
		}
		if shown {
			cards = append(cards, strings.TrimSpace(b.ProductNumber))
		}
	}
	if len(st.Blades) > 1 && len(cards) == 1 && cards[0] != "" {
		return cards[0]
	}
	return strings.TrimSpace(st.ProductNumber)
}

func (r *Reader) switchStatus(ctx context.Context) (switchStatus, error) {
	var st switchStatus
	if err := r.S.getJSON(ctx, "system/status/switch", &st); err != nil {
		return st, err
	}
	if st.SwitchType == "ST_STACKED" {
		return st, ErrStacked
	}
	return st, nil
}

// Identify reads the port layout, PoE capability and part number from
// system/status/switch.
func (r *Reader) Identify(ctx context.Context) (connector.Identity, error) {
	st, err := r.switchStatus(ctx)
	if err != nil {
		return connector.Identity{}, err
	}
	layout, _ := layoutOf(st, r.Slots)
	if len(layout) == 0 {
		return connector.Identity{}, ErrNoPorts
	}
	r.mu.Lock()
	r.layout = layout
	r.mu.Unlock()
	_, hw := layoutOf(st, r.Slots)
	return connector.Identity{Layout: append([]model.PortSpec(nil), layout...), PoE: poeSupported(st, r.Slots, hw), SKU: partNumber(st, r.Slots)}, nil
}

// Fetch reads one observation. The switch status, the ports and their
// statistics must all answer; the host name, per-port PoE power and the client
// tables are best effort and stay unavailable when they do not.
func (r *Reader) Fetch(ctx context.Context) (model.SwitchSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.SwitchSnapshot{}, err
	}
	// The SNMP values are read before this poll's REST requests: the CPU
	// figure should not include the work of the poll that reads it.
	var health model.SwitchSnapshot
	healthNotes := r.SNMP.Apply(ctx, &health)
	r.mu.Lock()
	layout := r.layout
	r.mu.Unlock()
	if layout == nil {
		id, err := r.Identify(ctx)
		if err != nil {
			return model.SwitchSnapshot{}, err
		}
		layout = id.Layout
	}
	st, err := r.switchStatus(ctx)
	if err != nil {
		return model.SwitchSnapshot{}, err
	}
	_, hw := layoutOf(st, r.Slots)
	var pr portsReply
	if err := r.S.getJSON(ctx, "ports", &pr); err != nil {
		return model.SwitchSnapshot{}, err
	}
	var sr statsReply
	if err := r.S.getJSON(ctx, "port-statistics", &sr); err != nil {
		return model.SwitchSnapshot{}, err
	}
	ports := map[string]portElement{}
	for _, p := range pr.Ports {
		ports[p.ID] = p
	}
	stats := map[string]portStats{}
	for _, s := range sr.Stats {
		stats[s.ID] = s
	}

	src := r.Source
	if src == "" {
		src = VendorName + "-live"
	}
	snap := model.SwitchSnapshot{Source: src, Provenance: "live ArubaOS-Switch REST API", ObservedAt: r.now(), Health: model.SourceOK}
	poeFlag := poeSupported(st, r.Slots, hw)
	poeCapable := poeFlag != nil && *poeFlag
	var unmatched, notes []string
	for _, spec := range layout {
		port := model.Port{NativeID: spec.NativeID, Kind: spec.Kind}
		pe, found := ports[spec.NativeID]
		if !found {
			unmatched = append(unmatched, spec.NativeID)
			snap.Ports = append(snap.Ports, port)
			continue
		}
		port.Description = pe.Name
		port.LAG = pe.TrunkGroup
		// LAS_DISABLED is the only value seen in a source; others pass through
		if l := strings.ToLower(strings.TrimPrefix(pe.LACPStatus, "LAS_")); l != "disabled" {
			port.LACP = l
		}
		if pe.Enabled != nil {
			port.AdminUp = model.Some(*pe.Enabled)
		}
		if pe.Up != nil {
			port.LinkUp = model.Some(*pe.Up)
		}
		if pe.ConfigMode == "PCM_AUTO" {
			port.Autoneg = model.Some(true)
		}
		up := pe.Up != nil && *pe.Up
		dp := hw[spec.NativeID]
		if up {
			switch {
			// OM_1000_FDX on gigabit ports; OM_10_GIG_FD seen on an up 10G port of a 5406R
			case strings.HasSuffix(dp.OperMode, "_FDX"), strings.HasSuffix(dp.OperMode, "_FD"):
				port.FullDuplex = model.Some(true)
			case strings.HasSuffix(dp.OperMode, "_HDX"):
				port.FullDuplex = model.Some(false)
			}
		}
		if s, ok := stats[spec.NativeID]; ok {
			if up && s.SpeedMbps != nil && *s.SpeedMbps > 0 {
				port.SpeedMbps = model.Some(*s.SpeedMbps)
			}
			port.RxBytes, port.TxBytes = opt(s.BytesRx), opt(s.BytesTx)
			port.RxPackets, port.TxPackets = opt(s.PacketsRx), opt(s.PacketsTx)
			port.RxErrors, port.TxErrors = opt(s.ErrorRx), opt(s.ErrorTx)
			port.TxDropped = opt(s.DropTx)
			// the switch reports bits per second, the model carries bytes per second
			if s.BpsRx != nil {
				port.RxBps = model.Some(*s.BpsRx / 8)
			}
			if s.BpsTx != nil {
				port.TxBps = model.Some(*s.BpsTx / 8)
			}
		}
		if poeCapable && dp.PoEStatus != "" {
			status := strings.ToLower(strings.TrimPrefix(dp.PoEStatus, "POES_"))
			poe := &model.PoE{Status: model.Some(model.PoEStatus(status))}
			// power is read only where the port may be delivering it
			if status != "searching" && status != "disabled" {
				var ps poeStats
				if err := r.optional(ctx, "ports/*/poe/stats", "ports/"+url.PathEscape(spec.NativeID)+"/poe/stats", &ps); err != nil {
					if ctx.Err() != nil {
						return model.SwitchSnapshot{}, ctx.Err()
					}
					if !errors.Is(err, errSkipped) {
						notes = append(notes, fmt.Sprintf("port %s PoE power not read: %v", spec.NativeID, err))
					}
				} else {
					poe.DrawnWatts, poe.Volts = optF(ps.ActualWatts), optF(ps.Volts)
					if ps.DrawnWatts != nil {
						poe.DrawnWatts = optF(ps.DrawnWatts)
					}
					// only for a port that is delivering: the class of a
					// port with no device attached means nothing
					if ps.PowerClass != nil && status == "delivering" {
						poe.Class = model.Some(*ps.PowerClass)
					}
				}
			}
			port.PoE = poe
		}
		snap.Ports = append(snap.Ports, port)
	}
	if len(unmatched)*2 >= len(layout) {
		ids := make([]string, 0, len(pr.Ports))
		for _, p := range pr.Ports {
			ids = append(ids, p.ID)
		}
		if len(ids) > 6 {
			ids = ids[:6]
		}
		return model.SwitchSnapshot{}, fmt.Errorf("%w: %d of %d ports have no record (the ports resource has %d, e.g. %q)", ErrPortNaming, len(unmatched), len(layout), len(pr.Ports), ids)
	}
	if len(unmatched) > 0 {
		notes = append(notes, fmt.Sprintf("%d port(s) have no record in the ports resource (state unknown, not down): %v", len(unmatched), unmatched))
	}

	var sys systemStatus
	if err := r.optional(ctx, "", "system/status", &sys); err != nil {
		if ctx.Err() != nil {
			return model.SwitchSnapshot{}, ctx.Err()
		}
		if !errors.Is(err, errSkipped) {
			notes = append(notes, fmt.Sprintf("host name and chassis address not read: %v", err))
		}
	} else {
		snap.Hostname = sys.Name
		if mac, ok := model.NormalizeMAC(strings.NewReplacer("-", "", " ", "", ":", "").Replace(sys.BaseMAC.Octets)); ok {
			snap.ChassisMAC = mac
		}
	}
	snap.UptimeSec, snap.CPUPct, snap.MemPct, snap.PoEBudgetW = health.UptimeSec, health.CPUPct, health.MemPct, health.PoEBudgetW
	notes = append(notes, healthNotes...)
	// On a lab 5406R zl2 the CPU object read 30 % with nothing running while
	// the console's windows read 1-2 % (docs/11, 2026-12-10): a figure that
	// does not match the switch's own is not reported.
	// the budget is the whole switch's: it is not shown on ports without PoE
	// (seen on the 5406R: a card of SFP+ cages showed the chassis's 873 W)
	if !poeCapable {
		snap.PoEBudgetW = model.Optional[float64]{}
	}
	if len(layout) > 0 && slotOf(layout[0].NativeID) != "" && snap.CPUPct.Known() {
		snap.CPUPct = model.Optional[float64]{}
		notes = append(notes, "SNMP: CPU is not reported for a modular chassis (its SNMP figure did not match the console's on the one chassis read)")
	}
	notes = append(notes, r.vlans(ctx, &snap)...)
	notes = append(notes, r.transceivers(ctx, &snap)...)
	if ctx.Err() != nil {
		return model.SwitchSnapshot{}, ctx.Err()
	}
	// trunk groups, from the members' own trunk_group; a group with no link
	// or no learned address is still listed
	groups := map[string]int{}
	for _, p := range snap.Ports {
		if p.LAG == "" {
			continue
		}
		i, ok := groups[p.LAG]
		if !ok {
			i = len(snap.Aggregates)
			groups[p.LAG] = i
			snap.Aggregates = append(snap.Aggregates, model.Aggregate{Name: p.LAG})
		}
		snap.Aggregates[i].Members = append(snap.Aggregates[i].Members, p.NativeID)
	}
	sort.Slice(snap.Aggregates, func(i, j int) bool { return snap.Aggregates[i].Name < snap.Aggregates[j].Name })
	if r.Clients {
		notes = append(notes, r.clients(ctx, layout, &snap)...)
		if ctx.Err() != nil {
			return model.SwitchSnapshot{}, ctx.Err()
		}
	}
	// findings are logged when they change, not on every poll
	// (each one by itself: a MAC count that moves does not repeat the others)
	now := make(map[string]bool, len(notes))
	r.mu.Lock()
	var fresh []string
	for _, n := range notes {
		now[n] = true
		if !r.lastNotes[n] {
			fresh = append(fresh, n)
		}
	}
	r.lastNotes = now
	r.mu.Unlock()
	for _, n := range fresh {
		log.Printf("aos-s: %s", n)
	}
	return snap, nil
}

// clients adds the MAC table and the LLDP neighbours. A table that cannot be
// read stays "not read" (never an empty table); the returned notes say why.
func (r *Reader) clients(ctx context.Context, layout []model.PortSpec, snap *model.SwitchSnapshot) []string {
	inLayout := map[string]bool{}
	for _, p := range layout {
		inLayout[p.NativeID] = true
	}
	groups := map[string]int{}
	for i, a := range snap.Aggregates {
		groups[a.Name] = i
	}
	var notes []string
	var mt macTableReply
	if err := r.optional(ctx, "", "mac-table", &mt); err != nil {
		if !errors.Is(err, errSkipped) {
			notes = append(notes, fmt.Sprintf("MAC table not read (reported as unknown, not empty): %v", err))
		}
	} else {
		other, bad := 0, 0
		for i, e := range mt.Entries {
			if i >= maxMACRows {
				notes = append(notes, fmt.Sprintf("MAC table has %d rows, reading the first %d", len(mt.Entries), maxMACRows))
				break
			}
			agg, isAgg := groups[e.PortID]
			if !inLayout[e.PortID] && !isAgg {
				other++ // a port not shown, or a logical port that is no trunk group of a shown port
				continue
			}
			mac, ok := model.NormalizeMAC(strings.NewReplacer("-", "", " ", "", ":", "").Replace(e.MAC))
			if !ok {
				bad++
				continue
			}
			if isAgg {
				// assumed, not seen on a switch: the row names the trunk group as its port
				snap.Aggregates[agg].MACs = append(snap.Aggregates[agg].MACs, model.MACEntry{Port: e.PortID, MAC: mac, VLAN: e.VLAN})
				continue
			}
			snap.MACs = append(snap.MACs, model.MACEntry{Port: e.PortID, MAC: mac, VLAN: e.VLAN})
		}
		snap.MACsKnown = true
		snap.AggregateMACsKnown = true
		if other > 0 || bad > 0 {
			notes = append(notes, fmt.Sprintf("MAC table: %d row(s) on ports this persona does not show (line cards left out by settings.slots, or logical ports) and %d unreadable address(es) left out", other, bad))
		}
	}
	var lr lldpReply
	if err := r.optional(ctx, "", "lldp/remote-device", &lr); err != nil {
		var se *StatusError
		if errors.Is(err, errSkipped) {
			return notes
		}
		if errors.As(err, &se) && se.Status == http.StatusNotFound {
			notes = append(notes, "LLDP neighbours not read: the switch has no lldp/remote-device resource")
		} else {
			notes = append(notes, fmt.Sprintf("LLDP neighbours not read (reported as unknown, not none): %v", err))
		}
		return notes
	}
	for _, d := range lr.Devices {
		if !inLayout[d.LocalPort] {
			continue
		}
		n := model.Neighbor{Port: d.LocalPort, ChassisID: d.ChassisID, PortID: d.PortID, Name: d.SystemName,
			Description: text(d.SystemDesc), PortDescription: d.PortDescription, MgmtIPs: mgmtAddresses(d.MgmtAddress)}
		// Only the two enum values seen in the recording are translated; any
		// other subtype stays empty rather than guessed.
		if d.ChassisType == "RCT_MAC_ADDRESS" {
			n.ChassisIDSubtype = "macAddress"
			if mac, ok := model.NormalizeMAC(strings.NewReplacer("-", "", " ", "", ":", "").Replace(d.ChassisID)); ok {
				n.ChassisID = mac
			}
		}
		if d.PortType == "LPT_INTERFACE_NAME" {
			n.PortIDSubtype = "interfaceName"
		}
		n.CapsSupported, n.CapsEnabled = lldpCaps(d.CapsSupported), lldpCaps(d.CapsEnabled)
		snap.Neighbors = append(snap.Neighbors, n)
	}
	snap.NeighborsKnown = true
	return notes
}

// lldpCapNames maps the REST API's capability keys to the LLDP-MIB names, in
// LLDP-MIB order. The API has no key for "other".
var lldpCapNames = [][2]string{{"repeater", "repeater"}, {"bridge", "bridge"}, {"wlan_access_point", "wlanAccessPoint"},
	{"router", "router"}, {"telephone", "telephone"}, {"cable_device", "docsisCableDevice"}, {"station_only", "stationOnly"}}

func lldpCaps(m map[string]bool) []string {
	var out []string
	for _, c := range lldpCapNames {
		if m[c[0]] {
			out = append(out, c[1])
		}
	}
	return out
}

// vlans fills each port's VLAN membership from vlans-ports. HPE's guide says
// that resource needs a manager login (from 16.08); for any other account it
// is refused once and the membership stays unknown.
func (r *Reader) vlans(ctx context.Context, snap *model.SwitchSnapshot) []string {
	var vr struct {
		Rows []membership `json:"vlan_port_element"`
	}
	if err := r.optional(ctx, "", "vlans-ports", &vr); err != nil {
		if errors.Is(err, errSkipped) {
			return nil
		}
		return []string{fmt.Sprintf("port VLAN membership not read (left unknown): %v", err)}
	}
	by := map[string][]membership{}
	for _, m := range vr.Rows {
		by[m.Port] = append(by[m.Port], m)
	}
	for i := range snap.Ports {
		p := &snap.Ports[i]
		st := stateOf(by[p.NativeID])
		if st.Native == 0 && len(st.Tagged) == 0 {
			continue
		}
		p.NativeVLAN, p.TrunkVLANs = st.Native, st.Tagged
		// the words the AOS-CX reader uses for the same arrangements
		switch {
		case len(st.Tagged) == 0:
			p.VLANMode = "access"
		case st.Native != 0:
			p.VLANMode = "native-untagged"
		}
	}
	return nil
}

// transceivers fills the optics identity and DOM of ports that hold one. The
// list gives serial numbers; each one's detail (port, type) is read once and
// its diagnostics on every poll. The switch's "type" is reported as the part,
// since the documented fields carry no vendor or part number.
func (r *Reader) transceivers(ctx context.Context, snap *model.SwitchSnapshot) []string {
	var list struct {
		Items []struct {
			Serial string `json:"serial_number"`
		} `json:"transceiver_element"`
	}
	if err := r.optional(ctx, "", "transceivers", &list); err != nil {
		var se *StatusError
		if errors.Is(err, errSkipped) || errors.As(err, &se) && se.Status == http.StatusNotFound {
			return nil
		}
		return []string{fmt.Sprintf("transceivers not read: %v", err)}
	}
	var notes []string
	for _, it := range list.Items {
		if it.Serial == "" {
			continue
		}
		r.mu.Lock()
		t, known := r.sfp[it.Serial]
		r.mu.Unlock()
		path := "transceivers/" + url.PathEscape(it.Serial)
		if !known {
			if err := r.optional(ctx, "transceivers/*", path, &t); err != nil {
				if !errors.Is(err, errSkipped) {
					notes = append(notes, fmt.Sprintf("a transceiver's detail was not read: %v", err))
				}
				continue
			}
			r.mu.Lock()
			if r.sfp == nil {
				r.sfp = map[string]transceiver{}
			}
			r.sfp[it.Serial] = t
			r.mu.Unlock()
		}
		for i := range snap.Ports {
			p := &snap.Ports[i]
			if p.NativeID != t.PortID {
				continue
			}
			p.SFPPart, p.SFPSerial = t.Type, it.Serial
			var d transceiverDiag
			if err := r.optional(ctx, "transceivers/*/diagnostics", path+"/diagnostics", &d); err != nil {
				if !errors.Is(err, errSkipped) {
					notes = append(notes, fmt.Sprintf("port %s transceiver diagnostics not read: %v", p.NativeID, err))
				}
			} else if d.Support == "TDS_DOM" && d.DOM != nil {
				p.SFPTempC, p.SFPVolt, p.SFPCurrentMA = optF(d.DOM.TempC), optF(d.DOM.Volts), optF(d.DOM.BiasMA)
				p.SFPTxDBm, p.SFPRxDBm = optF(d.DOM.TxDBm), optF(d.DOM.RxDBm)
			}
		}
	}
	return notes
}

// text reads a value that is a string in one source and a list of strings in
// the other.
func text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var l []string
	if json.Unmarshal(raw, &l) == nil {
		return strings.Join(l, "")
	}
	return ""
}

// mgmtAddresses reads remote_management_address, one {address} object or a
// list of them.
func mgmtAddresses(raw json.RawMessage) []string {
	type addr struct {
		Address string `json:"address"`
	}
	var l []addr
	if json.Unmarshal(raw, &l) != nil {
		var one addr
		if json.Unmarshal(raw, &one) != nil {
			return nil
		}
		l = []addr{one}
	}
	var out []string
	for _, a := range l {
		if a.Address != "" {
			out = append(out, a.Address)
		}
	}
	return out
}

func opt(v *int64) model.Optional[int64] {
	if v == nil {
		return model.None[int64]()
	}
	return model.Some(*v)
}

func optF(v *float64) model.Optional[float64] {
	if v == nil {
		return model.None[float64]()
	}
	return model.Some(*v)
}

// Close logs out. It is safe to call twice.
func (r *Reader) Close(ctx context.Context) error {
	r.SNMP.Close()
	return r.S.Close(ctx)
}
