package bridge

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/render"
)

// Downlink connects the switch persona and one hypervisor persona (issue #5,
// docs/36). The controller draws clients below an adopted device and below
// nothing else, so a hypervisor on the switch is shown as a further switch
// persona: what the real switch learned where the hypervisor is attached is
// reported below it.
//
// The switch side fills it on every inform; the hypervisor side reads it.
// Nothing here is read from the hypervisor: every client is a MAC the switch
// learned, on the named port or on the named link aggregation group.
type Downlink struct {
	SwitchMAC string // the switch persona's MAC
	MAC       string // the hypervisor persona's MAC (virtual)
	// Native is the switch's own name for where the hypervisor is attached: a
	// port of the persona, or an aggregate (model.Aggregate) of such ports.
	Native string
	// HostMAC, when set, is the hypervisor host's own MAC (canonical form). It
	// is then not a client below the persona: the persona declares it as its
	// second interface, so the controller holds one record for the hypervisor
	// (docs/34, way B). Declared only once the switch has listed it there.
	HostMAC string
	// APMAC, when set, is the access point persona's MAC. The hypervisor
	// persona never attaches to a port the switch persona shows that MAC on:
	// the access point persona names that port as its own uplink.
	APMAC string
	// SyntheticLLDP, when set, makes the switch persona report the hypervisor
	// persona as an LLDP neighbour on the port it is attached to. The switch
	// heard no such neighbour: the row is a statement inside the inform
	// protocol, and no frame is sent. Without it the controller draws the edge
	// but gives its switch end port 0 (docs/11, 2026-12-11). UplinkPort is the
	// hypervisor persona's own uplink port, named in the row.
	SyntheticLLDP bool
	UplinkPort    int
	// UpstreamMAC, when set, replaces Native: the hypervisor is on no port of
	// this switch but on port UpstreamPort of a real UniFi device with that MAC
	// (the gateway), and the persona names that port as its upstream. Below it
	// are those of Guests (and HostMAC) that the switch lists behind its own
	// uplink: which MACs belong to the hypervisor is the operator's statement,
	// that one is there is observed. The switch persona's rows are not touched.
	UpstreamMAC  string
	UpstreamPort int
	Guests       map[string]bool // canonical MACs
	// OnChange, if set, is told in words whenever what the persona can show
	// changes (attached where, or why not). It holds no identifiers.
	OnChange func(status string)

	mu     sync.Mutex
	st     downlinkState
	member int // aggregate only: the member port the edge names, kept while it stays up
	status string
}

type downlinkState struct {
	known   bool             // the switch's port state and MAC table were read
	port    int              // the switch persona port the edge names; 0 = not attached
	clients []map[string]any // one row per MAC learned there, shaped like a mac_table row; never HostMAC
	host    bool             // HostMAC is among what the switch learned there
	speed   any              // the link's observed speed, nil when not observed: a port's own, or for an aggregate the sum over the member links the switch reports as forwarding
	duplex  any
	// capacity, aggregates only, is the sum of the observed speeds of every
	// member link that is up, forwarding or not; 0 when it is not known. With
	// an active-backup bond it is larger than speed.
	capacity int
}

func (d *Downlink) set(st downlinkState, status string) {
	d.mu.Lock()
	changed := status != d.status
	d.st, d.status = st, status
	d.mu.Unlock()
	if changed && d.OnChange != nil {
		d.OnChange(status)
	}
}

func (d *Downlink) get() downlinkState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.st
}

// lldpNote says, for the log, why the edge may lack its port number on the
// switch's end although the switch hears LLDP where the hypervisor is: the
// controller numbers that end only when the neighbour's chassis id is a MAC of
// the persona, that is, host_mac. It names no address.
func (d *Downlink) lldpNote(snap model.SwitchSnapshot) string {
	if !snap.NeighborsKnown {
		return ""
	}
	on := map[string]bool{d.Native: true}
	for _, a := range snap.Aggregates {
		if a.Name == d.Native {
			for _, m := range a.Members {
				on[m] = true
			}
		}
	}
	heard, match := false, false
	for _, n := range snap.Neighbors {
		if !on[n.Port] {
			continue
		}
		heard = true
		if c, ok := model.NormalizeMAC(n.ChassisID); ok && d.HostMAC != "" && c == d.HostMAC {
			match = true
		}
	}
	switch {
	case !heard || match:
		return ""
	case d.HostMAC == "":
		return "; the switch hears an LLDP neighbour there, but the controller numbers the switch's end of the edge only if host_mac is set to that neighbour's chassis id"
	default:
		return "; the switch hears an LLDP neighbour there whose chassis id is not host_mac, so the controller will not number the switch's end of the edge: make the host send host_mac as its chassis id (lldpd: -C <a physical interface with that MAC; for a bond its first member, not the bond itself>, docs/36)"
	}
}

// lldpRow is the switch persona's row for the hypervisor persona, when asked
// for and while attached; nil otherwise.
func (d *Downlink) lldpRow() map[string]any {
	st := d.get()
	if !d.SyntheticLLDP || st.port <= 0 {
		return nil
	}
	return map[string]any{
		"chassis_id": d.MAC, "chassis_id_subtype": "mac", "port_id": fmt.Sprintf("Port %d", d.UplinkPort),
		"local_port_idx": st.port, "local_port_name": render.ControllerPortName(st.port), "is_wired": true,
	}
}

// learned shapes the entries as mac_table rows, one per MAC. A MAC learned in
// several VLANs (a host on a trunk) is one client: the lowest VLAN is kept.
func learned(entries []model.MACEntry) []map[string]any {
	sorted := append([]model.MACEntry(nil), entries...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].MAC != sorted[j].MAC {
			return sorted[i].MAC < sorted[j].MAC
		}
		return sorted[i].VLAN < sorted[j].VLAN
	})
	var out []map[string]any
	for i, m := range sorted {
		if i > 0 && sorted[i-1].MAC == m.MAC {
			continue
		}
		out = append(out, map[string]any{"mac": m.MAC, "vlan": m.VLAN, "static": m.Static})
	}
	return out
}

// mbps reads a rendered row's speed. The render layer gives it as the model
// holds it (int64); a row built elsewhere may hold an int, and one that went
// through JSON a float64. Nothing else is a speed.
func mbps(v any) (int, bool) {
	switch sp := v.(type) {
	case int64:
		return int(sp), sp > 0
	case int:
		return sp, sp > 0
	case float64:
		return int(sp), sp > 0 && sp == float64(int(sp))
	}
	return 0, false
}

func rowOf(rows []map[string]any, idx int) map[string]any {
	for _, r := range rows {
		if i, _ := r["port_idx"].(int); i == idx {
			return r
		}
	}
	return nil
}

// take moves what the switch learned where the hypervisor is attached below
// the hypervisor persona, and says on the switch persona's row that the
// persona is there, as it does for an access point persona
// (telemetry.join_ap_to_switch). Whatever cannot be placed is left exactly as
// rendered, and the persona then reports nothing below it. Presence is never
// invented: a MAC the switch no longer lists is no longer reported.
func (d *Downlink) take(rows []map[string]any, snap model.SwitchSnapshot, pm *render.PortMap) {
	var st downlinkState
	status := ""
	defer func() { d.set(st, status) }()
	idxOf := map[string]render.PortMapEntry{}
	if pm != nil {
		for _, e := range pm.Ports {
			idxOf[e.Native] = e
		}
	}
	if d.UpstreamMAC != "" {
		st, status = d.behindUplink(rows, snap, idxOf)
		return
	}
	var entries []model.MACEntry
	var row map[string]any
	aggNote := ""
	if e, isPort := idxOf[d.Native]; isPort {
		row = rowOf(rows, e.Idx)
		up, seen := row["up"].(bool)
		switch upl, _ := row["is_uplink"].(bool); {
		case row == nil:
			status = "not attached: the switch does not report that port"
			return
		case upl:
			status = "not attached: that port is an uplink of the switch, where no client is placed"
			return
		case !snap.MACsKnown || !seen:
			status = "unknown: the port's state or the switch's MAC table was not read"
			return
		case !up:
			st.known, status = true, "not attached: the port is down"
			return
		}
		for _, m := range snap.MACs {
			if m.Port == d.Native {
				entries = append(entries, m)
			}
		}
	} else {
		var agg *model.Aggregate
		for i := range snap.Aggregates {
			if snap.Aggregates[i].Name == d.Native {
				agg = &snap.Aggregates[i]
			}
		}
		if agg == nil {
			status = "not attached: the switch reports no port and no link aggregation group of that name (or its reader does not report aggregates)"
			return
		}
		var up []int
		seen, uplinks := false, 0
		linked, speedOf := 0, map[int]int{} // member links that are up, and their observed speeds
		for _, m := range agg.Members {
			e, ok := idxOf[m]
			if !ok {
				continue
			}
			r := rowOf(rows, e.Idx)
			if u, s := r["up"].(bool); s {
				seen = true
				if u {
					linked++
					if sp, ok := mbps(r["speed"]); ok {
						speedOf[e.Idx] = sp
					}
				}
				// A member flagged as an uplink is never named: on an isolated
				// controller an edge to such a port took the switch persona's own
				// uplink away from the gateway (docs/11, 2026-12-11).
				if upl, _ := r["is_uplink"].(bool); upl {
					if u {
						uplinks++
					}
				} else if u {
					up = append(up, e.Idx)
				}
			}
		}
		if !snap.AggregateMACsKnown || !seen {
			status = "unknown: the aggregate's member ports or the switch's MAC table were not read"
			return
		}
		st.known = true
		if len(up) == 0 {
			d.member, status = 0, "not attached: no member port of the aggregate is up"
			if uplinks > 0 {
				status = "not attached: the aggregate's member ports are flagged as uplinks of the switch persona, and an edge to an uplink port is not made (docs/36); list only the ports that face the gateway in personas.switch.uplink_ports"
			}
			return
		}
		// The edge names one member. Where the switch says which members are
		// forwarding in the aggregate (with an active-backup bond on the host
		// only one is), one of those is preferred over a member that merely has
		// link. Among the candidates: the one already named while it remains
		// one, else the lowest-numbered.
		var active []int
		for _, m := range agg.ActiveMembers {
			if e, ok := idxOf[m]; ok {
				for _, i := range up {
					if i == e.Idx {
						active = append(active, i)
					}
				}
			}
		}
		if len(active) > 0 {
			up = active
		}
		sort.Ints(up)
		pick := up[0]
		for _, i := range up {
			if i == d.member {
				pick = i
			}
		}
		d.member, row, entries = pick, rowOf(rows, pick), agg.MACs
		// The speed of an aggregate is not one member's. What is forwarding is
		// the sum over the members the switch says are forwarding; what is
		// installed is the sum over every member with link. Neither is claimed
		// unless every speed in the sum was observed, and the switch persona's
		// own ports keep their own negotiated rates.
		if len(speedOf) == linked {
			for _, sp := range speedOf {
				st.capacity += sp
			}
		}
		if len(active) > 0 {
			sum, all := 0, true
			for _, i := range active {
				sp, ok := speedOf[i]
				sum, all = sum+sp, all && ok
			}
			if all {
				st.speed = sum
			}
			aggNote = fmt.Sprintf("; %d of %d member link(s) with link are forwarding", len(active), linked)
			if all && st.capacity > 0 {
				aggNote += fmt.Sprintf(": %d of %d Mbit/s", sum, st.capacity)
			}
		} else {
			aggNote = fmt.Sprintf("; the switch does not say which of the %d member link(s) with link forward, so the speed shown is the named member's", linked)
		}
	}
	st.known = true
	if d.APMAC != "" {
		list, _ := row["mac_table"].([]map[string]any)
		for _, m := range list {
			if m["mac"] == d.APMAC {
				st.known = false
				status = "not attached: the access point persona is on that port of the switch, and one port cannot hold both; name another port"
				return
			}
		}
	}
	all := learned(entries)
	if len(all) == 0 {
		status = "not attached: the switch has learned no address there"
		return
	}
	var clients []map[string]any
	for _, c := range all {
		if d.HostMAC != "" && c["mac"] == d.HostMAC {
			st.host = true
			continue
		}
		clients = append(clients, c)
	}
	st.port, _ = row["port_idx"].(int)
	st.clients, st.duplex = clients, row["full_duplex"]
	if st.speed == nil {
		if sp, ok := mbps(row["speed"]); ok {
			st.speed = sp
		}
	}
	status = fmt.Sprintf("attached to switch persona port %d with %d address(es) below", st.port, len(clients)) + aggNote
	if d.HostMAC != "" {
		if st.host {
			status += "; the host's own address is there and is declared as the persona's second interface"
		} else {
			status += "; the configured host address is not among what the switch learned there"
		}
	}
	status += d.lldpNote(snap)
	// The row needs a VLAN; the persona has none of its own. The lowest one
	// learned there is used. Unverified.
	self := map[string]any{"mac": d.MAC, "static": false, "vlan": all[0]["vlan"]}
	for _, c := range all {
		if c["vlan"].(int) < self["vlan"].(int) {
			self["vlan"] = c["vlan"]
		}
	}
	list := []map[string]any{self}
	if _, isPort := idxOf[d.Native]; !isPort {
		// a member port keeps whatever was learned on the port itself
		prev, _ := row["mac_table"].([]map[string]any)
		list = append(list, prev...)
	}
	row["mac_table"] = list
}

// behindUplink is take for a hypervisor on a real UniFi device's port: the
// listed MACs the switch has learned on its uplink ports (or on an aggregate
// with such a member).
func (d *Downlink) behindUplink(rows []map[string]any, snap model.SwitchSnapshot, idxOf map[string]render.PortMapEntry) (st downlinkState, status string) {
	uplinks := map[string]bool{}
	for native, e := range idxOf {
		if upl, _ := rowOf(rows, e.Idx)["is_uplink"].(bool); upl {
			uplinks[native] = true
		}
	}
	if !snap.MACsKnown {
		return st, "unknown: the switch's MAC table was not read"
	}
	st.known = true
	if len(uplinks) == 0 {
		return st, "not attached: the switch persona has no uplink port, so nothing is known to be behind one"
	}
	mine := func(mac string) bool { return d.Guests[mac] || (d.HostMAC != "" && mac == d.HostMAC) }
	var entries []model.MACEntry
	for _, m := range snap.MACs {
		if uplinks[m.Port] && mine(m.MAC) {
			entries = append(entries, m)
		}
	}
	if snap.AggregateMACsKnown {
		for _, a := range snap.Aggregates {
			up := false
			for _, m := range a.Members {
				up = up || uplinks[m]
			}
			for _, m := range a.MACs {
				if up && mine(m.MAC) {
					entries = append(entries, m)
				}
			}
		}
	}
	for _, c := range learned(entries) {
		if d.HostMAC != "" && c["mac"] == d.HostMAC {
			st.host = true
			continue
		}
		st.clients = append(st.clients, c)
	}
	if len(st.clients) == 0 && !st.host {
		return st, "not attached: the switch has learned none of the listed addresses behind its uplink"
	}
	st.port = d.UpstreamPort
	status = fmt.Sprintf("attached below port %d of the upstream device with %d of %d listed address(es) seen behind the switch's uplink", st.port, len(st.clients), len(d.Guests))
	if d.HostMAC != "" {
		if st.host {
			status += "; the host's own address is there and is declared as the persona's second interface"
		} else {
			status += "; the configured host address is not among them"
		}
	}
	return st, status
}

// HypervisorHold is how long a MAC the switch no longer lists keeps its place
// on the persona. Guests fall out of a switch's MAC table when they are quiet
// and return when they speak; a returning MAC then comes back on the port it
// had, instead of looking like a client that moved. While it is absent it is
// not reported: the controller keeps a client for a while by itself.
const HypervisorHold = 24 * time.Hour

// HypervisorPort is one port of the hypervisor persona's UniFi model.
type HypervisorPort struct {
	Idx  int
	Name string // the controller's name for it: an lldp_table row is matched by it
}

// Hypervisor implements emu.TelemetryProvider for a hypervisor persona. It has
// no real device: no health, no address of its own, and its ports are not the
// ports of anything. Each MAC the switch learned on the hypervisor's port is
// shown on one port of the persona.
type Hypervisor struct {
	Link   *Downlink
	Name   string           // shown as the device's name
	IP     string           // a placeholder: the persona never reports a real address
	Ports  []HypervisorPort // in index order
	Uplink int              // the port reported as the uplink to the switch persona

	mu     sync.Mutex
	portOf map[string]int       // MAC -> persona port, kept between informs so a client does not hop
	seen   map[string]time.Time // when the switch last listed the MAC
	host   bool                 // the host's MAC was seen there since this start
}

// assign gives every MAC a port. A MAC keeps its port, also across an absence
// of up to HypervisorHold; a new one takes the lowest port nobody holds, then
// the port of the MAC that has been absent longest. When every port is held by
// a MAC that is present, the rest share the last port. The assignment is not
// kept across a restart: it then starts again in MAC order.
func (h *Hypervisor) assign(macs []string, now time.Time) map[string]int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.portOf == nil {
		h.portOf, h.seen = map[string]int{}, map[string]time.Time{}
	}
	present := map[string]bool{}
	for _, m := range macs {
		present[m], h.seen[m] = true, now
	}
	held := map[int]bool{}
	for m, p := range h.portOf {
		if !present[m] && now.Sub(h.seen[m]) > HypervisorHold {
			delete(h.portOf, m)
			delete(h.seen, m)
			continue
		}
		held[p] = true
	}
	var free []int
	last := 0
	for _, p := range h.Ports {
		if p.Idx == h.Uplink {
			continue
		}
		last = p.Idx
		if !held[p.Idx] {
			free = append(free, p.Idx)
		}
	}
	sorted := append([]string(nil), macs...)
	sort.Strings(sorted)
	for _, m := range sorted {
		if _, ok := h.portOf[m]; ok {
			continue
		}
		if len(free) > 0 {
			h.portOf[m], free = free[0], free[1:]
			continue
		}
		oldest := ""
		for o := range h.portOf {
			if present[o] {
				continue
			}
			if oldest == "" || h.seen[o].Before(h.seen[oldest]) || (h.seen[o].Equal(h.seen[oldest]) && o < oldest) {
				oldest = o
			}
		}
		if oldest == "" {
			h.portOf[m] = last
			continue
		}
		h.portOf[m] = h.portOf[oldest]
		delete(h.portOf, oldest)
		delete(h.seen, oldest)
	}
	out := make(map[string]int, len(macs))
	for _, m := range macs {
		out[m] = h.portOf[m]
	}
	return out
}

func (h *Hypervisor) Telemetry(now time.Time) inform.Telemetry {
	st := h.Link.get()
	t := inform.Telemetry{System: &inform.SystemObs{}, Hostname: h.Name, IP: h.IP, LLDP: []map[string]any{}}
	rows := make([]map[string]any, 0, len(h.Ports))
	if !st.known {
		// Unknown is not down: only what is not an observation is sent.
		for _, p := range h.Ports {
			rows = append(rows, map[string]any{"port_idx": p.Idx, "is_uplink": p.Idx == h.Uplink})
		}
		t.Ports = rows
		return t
	}
	macs := make([]string, 0, len(st.clients))
	for _, c := range st.clients {
		if m, ok := c["mac"].(string); ok {
			macs = append(macs, m)
		}
	}
	portOf := h.assign(macs, now)
	onPort := map[int][]map[string]any{}
	for _, c := range st.clients {
		if m, ok := c["mac"].(string); ok {
			onPort[portOf[m]] = append(onPort[portOf[m]], c)
		}
	}
	attached := st.port > 0
	h.mu.Lock()
	h.host = h.host || st.host
	declareHost := h.host
	h.mu.Unlock()
	link := func(r map[string]any) {
		r["up"] = true
		// A virtual interface has no speed. The switch port's is the link these
		// MACs share, and is all that was observed.
		if st.speed != nil {
			r["speed"] = st.speed
		}
		if st.duplex != nil {
			r["full_duplex"] = st.duplex
		}
	}
	uplinkName := ""
	for _, p := range h.Ports {
		r := map[string]any{"port_idx": p.Idx, "is_uplink": p.Idx == h.Uplink, "up": false}
		switch {
		case p.Idx == h.Uplink:
			uplinkName = p.Name
			if attached {
				link(r)
			}
		case onPort[p.Idx] != nil:
			link(r)
			r["mac_table"] = onPort[p.Idx]
		default:
			r["mac_table"] = []map[string]any{}
		}
		rows = append(rows, r)
	}
	t.Ports = rows
	if !attached {
		return t
	}
	// The persona's own report of its uplink, as the access point persona makes
	// it: an if_table row and an lldp_table row naming the switch persona's port.
	// It is a statement inside the inform protocol, not a neighbour that was
	// heard; no frame is sent.
	eth0 := map[string]any{"name": "eth0", "mac": h.Link.MAC, "ip": h.IP, "up": true, "num_port": 1}
	if st.speed != nil {
		eth0["speed"], eth0["max_speed"] = st.speed, st.speed
		if st.capacity > 0 {
			// an aggregate: what its member links with link add up to
			eth0["max_speed"] = st.capacity
		}
	}
	if st.duplex != nil {
		eth0["full_duplex"] = st.duplex
	}
	ift := []map[string]any{eth0}
	if declareHost && h.Link.HostMAC != "" {
		// Kept once seen: the controller keeps a declared interface anyway, and
		// dropping it whenever the switch forgets a quiet host would only flap.
		eth1 := map[string]any{"name": "eth1", "mac": h.Link.HostMAC, "up": true, "num_port": 1}
		for _, k := range []string{"speed", "max_speed", "full_duplex"} {
			if v, ok := eth0[k]; ok {
				eth1[k] = v
			}
		}
		ift = append(ift, eth1)
	}
	t.Extra = map[string]any{"if_table": ift}
	upstream := h.Link.SwitchMAC
	if h.Link.UpstreamMAC != "" {
		upstream = h.Link.UpstreamMAC
	}
	t.LLDP = []map[string]any{{
		"chassis_id": upstream, "chassis_id_subtype": "mac",
		"port_id": fmt.Sprintf("Port %d", st.port), "local_port_idx": h.Uplink, "local_port_name": uplinkName, "is_wired": true,
	}}
	return t
}
