package junos

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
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
const VendorName = "junos"

const maxMACRows = 20000

var (
	// ErrNoPorts: the interface list has no ge-, mge-, xe- or et- interface
	// (on the member shown), so there is nothing to choose a persona from.
	ErrNoPorts = errors.New("junos: the device reported no ge-, mge-, xe- or et- interface to show")
	// ErrVirtualChassis: several members are present and none was chosen.
	ErrVirtualChassis = errors.New("junos: the device is a virtual chassis with several members; set settings.member to the member to show")
	// ErrNotASwitch: the device says it is something else (a firewall, a
	// router), or does not say what it is.
	ErrNotASwitch = errors.New("junos: the device is not a switch")
	// ErrPortNaming: at least half of the layout is missing from a later reply.
	ErrPortNaming = errors.New("junos: the interface list no longer has the ports found at start")
)

// Reader is the Junos implementation of connector.SwitchReader.
type Reader struct {
	C *Client
	// Clients adds the MAC table and LLDP neighbours to each snapshot.
	Clients bool
	// Member limits the persona to one virtual chassis member, or one line
	// card of a chassis: the FPC number its interface names carry ("0" of
	// ge-0/0/1). Empty: the only member, or every FPC of a standalone device.
	Member string
	// AllowNonSwitch reads a device that does not say it is an EX or QFX
	// switch (settings.allow_non_switch). Without it Identify refuses one: a
	// firewall's routed ports shown as a switch nobody asked for is invented
	// support.
	AllowNonSwitch bool
	// Source labels snapshots ("junos-live" when empty).
	Source string
	// Now is the clock (time.Now when nil); tests set it.
	Now func() time.Time

	mu        sync.Mutex
	layout    []model.PortSpec
	fpc       int // the FPC shown; -1 = all
	lastNotes map[string]bool
	// refused are optional requests the device answered with an error: they
	// are not sent again in this run.
	refused map[string]bool
	// lldpDetail is the per-port neighbour request that worked ("" = not yet
	// known, "-" = neither).
	lldpDetail    string
	saidNonSwitch bool
	// noPoE: the PoE request was answered with no port at all (a switch
	// without PoE answers a warning and no data): it is not asked again.
	noPoE bool
	// optics identity is read from the inventory at most every opticsEvery.
	xcvr   map[string]xcvr
	xcvrAt time.Time
}

type xcvr struct{ part, serial, kind string }

const opticsEvery = 10 * time.Minute

// NewReader wraps a Client; the MAC table and LLDP are read.
func NewReader(c *Client) *Reader { return &Reader{C: c, Clients: true} }

var _ connector.SwitchReader = (*Reader)(nil)

func (r *Reader) Vendor() string { return VendorName }

func (r *Reader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// errSkipped: an optional request that was refused earlier in this run.
var errSkipped = errors.New("junos: not asked again (refused earlier in this run)")

// optional sends a request whose failure does not fail the poll. Only the
// device's own refusal (an <rpc-error>) is tolerated and remembered; a broken
// session or a cancelled context is returned as it is.
func (r *Reader) optional(ctx context.Context, name string, args ...Arg) (*node, error) {
	r.mu.Lock()
	skip := r.refused[name]
	r.mu.Unlock()
	if skip {
		return nil, errSkipped
	}
	reply, err := r.C.Get(ctx, name, args...)
	var re *RPCError
	if errors.As(err, &re) {
		r.mu.Lock()
		if r.refused == nil {
			r.refused = map[string]bool{}
		}
		r.refused[name] = true
		r.mu.Unlock()
	}
	return reply, err
}

// tolerable reports whether an error of an optional request leaves the poll
// alive: the device answered, with a refusal.
func tolerable(err error) bool {
	var re *RPCError
	return errors.Is(err, errSkipped) || errors.As(err, &re)
}

// PortName is a front-panel Ethernet interface: type-fpc/pic/port. The types
// are the ones this connector shows; an aggregate (ae), a management
// interface (me0, fxp0, vme, em), irb, vlan, lo0 and every other pseudo
// interface do not match.
var portName = regexp.MustCompile(`^(ge|mge|xe|et)-(\d{1,3})/(\d{1,3})/(\d{1,3})$`)

// IsPort reports whether a name is a front-panel port this connector shows.
func IsPort(name string) bool { return portName.MatchString(name) }

type portID struct {
	kind           string
	fpc, pic, port int
}

func parsePort(name string) (portID, bool) {
	m := portName.FindStringSubmatch(name)
	if m == nil {
		return portID{}, false
	}
	f, _ := strconv.Atoi(m[2])
	p, _ := strconv.Atoi(m[3])
	n, _ := strconv.Atoi(m[4])
	return portID{kind: m[1], fpc: f, pic: p, port: n}, true
}

// physical drops the unit and the "up" asterisk from a logical interface name
// ("ge-0/0/1.0*" -> "ge-0/0/1").
func physical(name string) string {
	name = strings.TrimSuffix(strings.TrimSpace(name), "*")
	if i := strings.IndexByte(name, '.'); i >= 0 {
		name = name[:i]
	}
	return name
}

var aggName = regexp.MustCompile(`^ae\d{1,4}$`)

// interfaces reads every interface with its statistics.
func (r *Reader) interfaces(ctx context.Context) ([]*node, error) {
	reply, err := r.C.Get(ctx, "get-interface-information", Arg{Name: "extensive"})
	if err != nil {
		return nil, err
	}
	return reply.find("physical-interface"), nil
}

// members reads the virtual chassis members that are present, by id. A device
// that has no such request (an rpc-error) is a standalone one: nil, nil.
func (r *Reader) members(ctx context.Context) (map[int]*node, error) {
	reply, err := r.optional(ctx, "get-virtual-chassis-information")
	if err != nil {
		if tolerable(err) {
			return nil, nil
		}
		return nil, err
	}
	out := map[int]*node{}
	for _, m := range reply.find("member") {
		id, err := strconv.Atoi(m.text("member-id"))
		if err != nil {
			continue
		}
		// "Prsnt" in the recording; "NotPrsnt" is a member that is configured and absent
		if st := strings.ToLower(m.text("member-status")); strings.HasPrefix(st, "not") || st == "" {
			continue
		}
		out[id] = m
	}
	return out, nil
}

// isSwitch reports whether the device's own words say it is a switch: a
// product model of Juniper's switch families (EX, QFX) and not the software
// family of the firewalls. A vJunos-switch says "ex9214" and "junos"; a vSRX
// says "vSRX" and "junos-es" (both seen in the lab, 2026-12-11).
func isSwitch(productModel, osName string) bool {
	m := strings.ToLower(strings.TrimSpace(productModel))
	if strings.EqualFold(strings.TrimSpace(osName), "junos-es") {
		return false
	}
	return strings.HasPrefix(m, "ex") || strings.HasPrefix(m, "qfx")
}

// checkSwitch refuses a device that is not a switch, unless the operator
// allowed it.
func (r *Reader) checkSwitch(ctx context.Context) error {
	reply, err := r.C.Get(ctx, "get-software-information")
	var model, family string
	if err != nil {
		var re *RPCError
		if !errors.As(err, &re) {
			return err
		}
		if !r.AllowNonSwitch {
			return fmt.Errorf("%w: it would not say what it is (%v). Set settings.allow_non_switch: \"true\" to read it anyway", ErrNotASwitch, err)
		}
	} else {
		sw := reply.first("software-information")
		model, family = sw.text("product-model"), sw.text("os-name")
		if isSwitch(model, family) {
			return nil
		}
	}
	what := fmt.Sprintf("product model %q, software family %q", model, family)
	if !r.AllowNonSwitch {
		return fmt.Errorf("%w: it reports %s, and this connector shows EX and QFX switches. A firewall's or a router's routed ports would be shown as a switch. Set settings.allow_non_switch: \"true\" to read it anyway", ErrNotASwitch, what)
	}
	r.mu.Lock()
	said := r.saidNonSwitch
	r.saidNonSwitch = true
	r.mu.Unlock()
	if !said {
		log.Printf("junos: reading a device that is not a switch (%s) because settings.allow_non_switch is set: its MAC table and LLDP neighbours may be empty by nature, and its ports are routed", what)
	}
	return nil
}

// Identify reads the port layout, the part number and whether the device has
// PoE. One persona is one virtual chassis member. A device that is not a
// switch is refused here.
func (r *Reader) Identify(ctx context.Context) (connector.Identity, error) {
	if err := r.checkSwitch(ctx); err != nil {
		return connector.Identity{}, err
	}
	members, err := r.members(ctx)
	if err != nil {
		return connector.Identity{}, err
	}
	fpc := -1
	if m := strings.TrimSpace(r.Member); m != "" {
		n, err := strconv.Atoi(m)
		if err != nil || n < 0 {
			return connector.Identity{}, fmt.Errorf("junos: settings.member %q is not a member number", m)
		}
		if len(members) > 0 && members[n] == nil {
			return connector.Identity{}, fmt.Errorf("junos: settings.member %d is not a member that is present (present: %v)", n, memberIDs(members))
		}
		fpc = n
	} else if len(members) > 1 {
		return connector.Identity{}, fmt.Errorf("%w (present: %v)", ErrVirtualChassis, memberIDs(members))
	} else if len(members) == 1 {
		for id := range members {
			fpc = id
		}
	}
	ifs, err := r.interfaces(ctx)
	if err != nil {
		return connector.Identity{}, err
	}
	layout := layoutOf(ifs, fpc)
	if len(layout) == 0 {
		return connector.Identity{}, ErrNoPorts
	}
	id := connector.Identity{Layout: append([]model.PortSpec(nil), layout...)}
	// the part number: the member's own model in a virtual chassis, else the
	// chassis description
	if m := members[fpc]; m != nil && m.text("member-model") != "" {
		id.SKU = strings.ToUpper(m.text("member-model"))
	} else if reply, err := r.optional(ctx, "get-chassis-inventory"); err == nil {
		id.SKU = strings.ToUpper(reply.first("chassis").text("description"))
	} else if !tolerable(err) {
		return connector.Identity{}, err
	}
	// PoE: the device's own list of PoE interfaces. A list with a port of the
	// layout is yes, a list without one is no, a refused request is unknown.
	if reply, err := r.optional(ctx, "get-poe-interface-information"); err == nil {
		inLayout := map[string]bool{}
		for _, p := range layout {
			inLayout[p.NativeID] = true
		}
		yes := false
		rows := reply.find("interface-information")
		for _, e := range rows {
			yes = yes || inLayout[e.text("interface-name")]
		}
		id.PoE = &yes
		r.mu.Lock()
		r.noPoE = len(rows) == 0
		r.mu.Unlock()
	} else if !tolerable(err) {
		return connector.Identity{}, err
	}
	r.mu.Lock()
	r.layout, r.fpc = layout, fpc
	r.mu.Unlock()
	return id, nil
}

func memberIDs(m map[int]*node) []int {
	var out []int
	for id := range m {
		out = append(out, id)
	}
	sort.Ints(out)
	return out
}

// layoutOf lists the front-panel ports in FPC, PIC, port order. A port on PIC
// 0 whose medium is not fibre is an access port; any other is a cage (docs/38:
// Juniper's numbering convention, assumed).
func layoutOf(ifs []*node, fpc int) []model.PortSpec {
	type entry struct {
		id   portID
		spec model.PortSpec
	}
	var list []entry
	seen := map[string]bool{}
	for _, n := range ifs {
		name := n.text("name")
		id, ok := parsePort(name)
		if !ok || seen[name] || (fpc >= 0 && id.fpc != fpc) {
			continue
		}
		seen[name] = true
		spec := model.PortSpec{NativeID: name, Kind: model.KindAccess}
		if id.pic != 0 || strings.EqualFold(n.text("if-media-type"), "Fiber") {
			spec.Kind = model.KindUplink
		}
		// the interface type names the port's top rate for ge and xe; mge and
		// et come in several, so theirs stays unknown
		switch id.kind {
		case "ge":
			spec.CapableMbps = 1000
		case "xe":
			spec.CapableMbps = 10000
		}
		list = append(list, entry{id, spec})
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i].id, list[j].id
		if a.fpc != b.fpc {
			return a.fpc < b.fpc
		}
		if a.pic != b.pic {
			return a.pic < b.pic
		}
		if a.port != b.port {
			return a.port < b.port
		}
		return a.kind < b.kind
	})
	out := make([]model.PortSpec, len(list))
	for i, e := range list {
		out[i] = e.spec
	}
	return out
}

var rate = regexp.MustCompile(`(?i)^(\d+(?:\.\d+)?)\s*([mg])bps$`)

// mbps reads "1000mbps", "10Gbps", "2.5Gbps" or "1000 Mbps".
func mbps(s string) (int64, bool) {
	m := rate.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	if strings.EqualFold(m[2], "g") {
		v *= 1000
	}
	return int64(v + 0.5), true
}

// duplexOf reads "Full-Duplex", "full-duplex", "Half-duplex"; anything else
// ("Auto") is unknown.
func duplexOf(s string) model.Optional[bool] {
	switch l := strings.ToLower(strings.TrimSpace(s)); {
	case strings.HasPrefix(l, "full"):
		return model.Some(true)
	case strings.HasPrefix(l, "half"):
		return model.Some(false)
	}
	return model.None[bool]()
}

func count(n *node, path ...string) model.Optional[int64] {
	v, err := strconv.ParseInt(n.text(path...), 10, 64)
	if err != nil || v < 0 {
		return model.None[int64]()
	}
	return model.Some(v)
}

// portOf turns one <physical-interface> into the model's port.
func portOf(spec model.PortSpec, n *node) model.Port {
	p := model.Port{NativeID: spec.NativeID, Kind: spec.Kind, Description: n.text("description")}
	switch n.text("admin-status") {
	case "up":
		p.AdminUp = model.Some(true)
	case "down":
		p.AdminUp = model.Some(false)
	}
	switch n.text("oper-status") {
	case "up":
		p.LinkUp = model.Some(true)
	case "down":
		p.LinkUp = model.Some(false)
	}
	switch strings.ToLower(n.text("if-auto-negotiation")) {
	case "enabled":
		p.Autoneg = model.Some(true)
	case "disabled":
		p.Autoneg = model.Some(false)
	}
	if up, _ := p.LinkUp.Get(); up {
		an := n.at("ethernet-autonegotiation")
		negotiated := strings.EqualFold(an.text("autonegotiation-status"), "complete")
		if v, ok := mbps(n.text("speed")); ok {
			p.SpeedMbps = model.Some(v)
		} else if v, ok := mbps(an.text("local-info", "local-link-speed")); ok {
			p.SpeedMbps = model.Some(v)
		} else if v, ok := mbps(an.text("link-partner-speed")); ok && negotiated {
			p.SpeedMbps = model.Some(v)
		}
		for _, s := range []string{n.text("duplex"), n.text("link-mode"), an.text("local-info", "local-link-duplexity")} {
			if p.FullDuplex = duplexOf(s); p.FullDuplex.Known() {
				break
			}
		}
		if !p.FullDuplex.Known() && negotiated {
			p.FullDuplex = duplexOf(an.text("link-partner-duplexity"))
		}
	}
	ts := n.at("traffic-statistics")
	p.RxBytes, p.TxBytes = count(ts, "input-bytes"), count(ts, "output-bytes")
	p.RxPackets, p.TxPackets = count(ts, "input-packets"), count(ts, "output-packets")
	// the device reports bits per second, the model carries bytes per second
	if v, ok := count(ts, "input-bps").Get(); ok {
		p.RxBps = model.Some(float64(v) / 8)
	}
	if v, ok := count(ts, "output-bps").Get(); ok {
		p.TxBps = model.Some(float64(v) / 8)
	}
	p.RxErrors, p.RxDropped = count(n, "input-error-list", "input-errors"), count(n, "input-error-list", "input-drops")
	p.TxErrors, p.TxDropped = count(n, "output-error-list", "output-errors"), count(n, "output-error-list", "output-drops")
	// a member of an aggregate: its unit's family is "aenet" and names the bundle
	for _, li := range n.kids("logical-interface") {
		for _, af := range li.kids("address-family") {
			if b := physical(af.text("ae-bundle-name")); aggName.MatchString(b) {
				p.LAG = b
			}
		}
	}
	return p
}

// Fetch reads one observation. The interface list must answer; everything
// else is best effort and stays unavailable when the device refuses it.
func (r *Reader) Fetch(ctx context.Context) (model.SwitchSnapshot, error) {
	none := model.SwitchSnapshot{}
	if err := ctx.Err(); err != nil {
		return none, err
	}
	r.mu.Lock()
	layout := r.layout
	r.mu.Unlock()
	if layout == nil {
		id, err := r.Identify(ctx)
		if err != nil {
			return none, err
		}
		layout = id.Layout
	}
	src := r.Source
	if src == "" {
		src = VendorName + "-live"
	}
	snap := model.SwitchSnapshot{Source: src, Provenance: "live Junos NETCONF", ObservedAt: r.now(), Health: model.SourceOK}
	var notes []string
	// fail ends the poll for an error that is not the device's own refusal
	failed := func(err error, what string) bool {
		if err == nil {
			return false
		}
		if !tolerable(err) {
			return true
		}
		if !errors.Is(err, errSkipped) {
			notes = append(notes, fmt.Sprintf("%s not read: %v", what, err))
		}
		return false
	}

	// The routing engine is read before the large replies of this poll, so
	// that its CPU figure does not include producing them.
	re, err := r.optional(ctx, "get-route-engine-information")
	if failed(err, "uptime, CPU and memory") {
		return none, err
	}
	if err == nil {
		routeEngine(re, &snap)
	}

	ifs, err := r.interfaces(ctx)
	if err != nil {
		return none, err
	}
	byName := map[string]*node{}
	for _, n := range ifs {
		if name := n.text("name"); byName[name] == nil {
			byName[name] = n
		}
	}
	var unmatched []string
	inLayout := map[string]int{}
	for i, spec := range layout {
		inLayout[spec.NativeID] = i
		n := byName[spec.NativeID]
		if n == nil {
			unmatched = append(unmatched, spec.NativeID)
			snap.Ports = append(snap.Ports, model.Port{NativeID: spec.NativeID, Kind: spec.Kind})
			continue
		}
		snap.Ports = append(snap.Ports, portOf(spec, n))
	}
	if len(unmatched)*2 >= len(layout) {
		return none, fmt.Errorf("%w: %d of %d are missing", ErrPortNaming, len(unmatched), len(layout))
	}
	if len(unmatched) > 0 {
		notes = append(notes, fmt.Sprintf("%d port(s) are no longer in the interface list (state unknown, not down): %v", len(unmatched), unmatched))
	}
	aggregates(&snap)
	if len(snap.Aggregates) > 0 {
		la, err := r.optional(ctx, "get-lacp-interface-information")
		if failed(err, "LACP state") {
			return none, err
		}
		if err == nil {
			lacp(la, &snap)
		}
	}

	sw, err := r.optional(ctx, "get-software-information")
	if failed(err, "host name") {
		return none, err
	}
	if err == nil {
		snap.Hostname = sw.first("software-information").text("host-name")
	}
	li, err := r.optional(ctx, "get-lldp-local-info")
	if failed(err, "the switch's own LLDP chassis id") {
		return none, err
	}
	if err == nil {
		if mac, ok := model.NormalizeMAC(li.first("lldp-local-info").text("lldp-local-chassis-id")); ok {
			snap.ChassisMAC = mac
		}
	}

	vl, err := r.optional(ctx, "get-vlan-information", Arg{Name: "extensive"})
	if failed(err, "port VLAN membership (left unknown)") {
		return none, err
	}
	var vlanIDs map[string]int
	if err == nil {
		var n []string
		vlanIDs, n = vlans(vl, &snap)
		notes = append(notes, n...)
	}

	r.mu.Lock()
	noPoE := r.noPoE
	r.mu.Unlock()
	var poe *node
	err = errSkipped
	if !noPoE {
		poe, err = r.optional(ctx, "get-poe-interface-information")
	}
	if failed(err, "PoE") {
		return none, err
	}
	if err == nil {
		found := false
		rows := poe.find("interface-information")
		if len(rows) == 0 {
			r.mu.Lock()
			r.noPoE = true
			r.mu.Unlock()
		}
		for _, e := range rows {
			if i, ok := inLayout[e.text("interface-name")]; ok {
				snap.Ports[i].PoE = poeOf(e)
				found = true
			}
		}
		if found {
			pc, err := r.optional(ctx, "get-poe-controller-information")
			if failed(err, "PoE budget") {
				return none, err
			}
			if err == nil {
				snap.PoEBudgetW = poeBudget(pc, r.fpcShown())
			}
		}
	}

	n, err := r.optics(ctx, &snap)
	if err != nil {
		return none, err
	}
	notes = append(notes, n...)

	if r.Clients {
		n, err := r.macTable(ctx, &snap, inLayout, vlanIDs)
		if err != nil {
			return none, err
		}
		notes = append(notes, n...)
		if n, err = r.neighbors(ctx, &snap, inLayout); err != nil {
			return none, err
		}
		notes = append(notes, n...)
	}
	if err := ctx.Err(); err != nil {
		return none, err
	}
	r.logNotes(notes)
	return snap, nil
}

func (r *Reader) fpcShown() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fpc
}

// logNotes logs findings when they change, not on every poll.
func (r *Reader) logNotes(notes []string) {
	now := make(map[string]bool, len(notes))
	r.mu.Lock()
	var fresh []string
	for _, n := range notes {
		if !now[n] && !r.lastNotes[n] {
			fresh = append(fresh, n)
		}
		now[n] = true
	}
	r.lastNotes = now
	r.mu.Unlock()
	for _, n := range fresh {
		log.Printf("junos: %s", n)
	}
}

// routeEngine fills uptime, CPU and memory from the master routing engine (the
// only one, when there is one).
func routeEngine(reply *node, snap *model.SwitchSnapshot) {
	engines := reply.find("route-engine")
	var re *node
	for _, e := range engines {
		if strings.HasPrefix(strings.ToLower(e.text("mastership-state")), "master") {
			re = e
			break
		}
	}
	if re == nil && len(engines) == 1 {
		re = engines[0]
	}
	if re == nil {
		return
	}
	if up := re.at("up-time"); up != nil {
		if v, err := strconv.ParseInt(up.Attr["seconds"], 10, 64); err == nil && v >= 0 {
			snap.UptimeSec = model.Some(v)
		}
	}
	// Junos prints four idle figures: over 5 seconds (cpu-idle), 1 minute
	// (cpu-idle1), 5 and 15 minutes. The 1 minute one is used where the
	// device gives it: the 5 second one swings with every poll (lab,
	// 2026-12-11: 89 % idle at one moment, 20 % five seconds later).
	for _, name := range []string{"cpu-idle1", "cpu-idle"} {
		if v, err := strconv.ParseFloat(re.text(name), 64); err == nil && v >= 0 && v <= 100 {
			snap.CPUPct = model.Some(100 - v)
			break
		}
	}
	// a switch prints memory-buffer-utilization; a vSRX 26.2 prints
	// memory-system-total-util instead (lab, 2026-12-11)
	for _, name := range []string{"memory-buffer-utilization", "memory-system-total-util"} {
		if v, err := strconv.ParseFloat(re.text(name), 64); err == nil && v >= 0 && v <= 100 {
			snap.MemPct = model.Some(v)
			break
		}
	}
}

// aggregates lists the ae interfaces that have a member among the ports
// shown, from the members' own bundle name.
func aggregates(snap *model.SwitchSnapshot) {
	idx := map[string]int{}
	for _, p := range snap.Ports {
		if p.LAG == "" {
			continue
		}
		i, ok := idx[p.LAG]
		if !ok {
			i = len(snap.Aggregates)
			idx[p.LAG] = i
			snap.Aggregates = append(snap.Aggregates, model.Aggregate{Name: p.LAG})
		}
		snap.Aggregates[i].Members = append(snap.Aggregates[i].Members, p.NativeID)
	}
	sort.Slice(snap.Aggregates, func(i, j int) bool { return snap.Aggregates[i].Name < snap.Aggregates[j].Name })
}

// lacp adds what the LACP state says (seen on a vJunos-switch 24.4R2: the
// interface list carries no LACP state, "show lacp interfaces" does): the
// members that are collecting and distributing, and the aggregate's own LACP
// activity for its members. An aggregate the reply does not list runs no
// LACP: the device does not say which of its members forward.
func lacp(reply *node, snap *model.SwitchSnapshot) {
	for _, info := range reply.find("lacp-interface-information") {
		name := info.text("lag-lacp-header", "aggregate-name")
		for i := range snap.Aggregates {
			a := &snap.Aggregates[i]
			if a.Name != name {
				continue
			}
			member := map[string]bool{}
			for _, m := range a.Members {
				member[m] = true
			}
			active := []string{}
			for _, pr := range info.kids("lag-lacp-protocol") {
				if m := physical(pr.text("name")); member[m] && strings.Contains(strings.ToLower(pr.text("lacp-mux-state")), "distributing") {
					active = append(active, m)
				}
			}
			a.ActiveMembers = active
			// the activity is the aggregate's setting: one member's own row
			// (role Actor) says it for all (a row can come without a role)
			mode := ""
			for _, st := range info.kids("lag-lacp-state") {
				if strings.EqualFold(st.text("lacp-role"), "Actor") && member[physical(st.text("name"))] && st.text("lacp-activity") != "" {
					mode = strings.ToLower(st.text("lacp-activity"))
				}
			}
			for k := range snap.Ports {
				if snap.Ports[k].LAG == name {
					snap.Ports[k].LACP = mode
				}
			}
		}
	}
}

// vlans fills each port's membership from the VLAN list, in either form (ELS
// and the older one), and returns the VLAN ids by name for the MAC table.
// Membership is set only when the device says how the port is in the VLAN
// (tagged or untagged): the brief form, which does not, leaves it unknown.
func vlans(reply *node, snap *model.SwitchSnapshot) (map[string]int, []string) {
	ids := map[string]int{}
	type member struct {
		native int
		tagged []int
		mode   string
	}
	by := map[string]*member{}
	unknown := 0
	add := func(id int, iface, tagness, mode string) {
		port := physical(iface)
		if port == "" {
			return
		}
		m := by[port]
		if m == nil {
			m = &member{}
			by[port] = m
		}
		if mode != "" {
			m.mode = strings.ToLower(mode)
		}
		switch strings.ToLower(tagness) {
		case "untagged":
			m.native = id
		case "tagged":
			m.tagged = append(m.tagged, id)
		default:
			unknown++
		}
	}
	for _, v := range reply.find("l2ng-l2ald-vlan-instance-group") {
		id, err := strconv.Atoi(v.text("l2ng-l2rtb-vlan-tag"))
		if err != nil {
			continue
		}
		ids[v.text("l2ng-l2rtb-vlan-name")] = id
		for _, m := range v.kids("l2ng-l2rtb-vlan-member") {
			add(id, m.text("l2ng-l2rtb-vlan-member-interface"), m.text("l2ng-l2rtb-vlan-member-tagness"), m.text("l2ng-l2rtb-vlan-member-interface-mode"))
		}
	}
	for _, v := range reply.find("vlan") {
		id, err := strconv.Atoi(v.text("vlan-tag"))
		if err != nil {
			continue
		}
		ids[v.text("vlan-name")] = id
		for _, m := range v.find("vlan-member") {
			add(id, m.text("vlan-member-interface"), m.text("vlan-member-tagness"), m.text("vlan-member-port-mode"))
		}
	}
	for i := range snap.Ports {
		p := &snap.Ports[i]
		m := by[p.NativeID]
		if m == nil || (m.native == 0 && len(m.tagged) == 0) {
			continue
		}
		sort.Ints(m.tagged)
		p.NativeVLAN, p.TrunkVLANs = m.native, m.tagged
		// the words the other readers use for the same arrangements
		switch {
		case len(m.tagged) == 0:
			p.VLANMode = "access"
		case m.native != 0:
			p.VLANMode = "native-untagged"
		}
	}
	var notes []string
	if unknown > 0 {
		notes = append(notes, fmt.Sprintf("%d VLAN membership row(s) do not say tagged or untagged; those memberships are left unknown", unknown))
	}
	return ids, notes
}

var watts = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*W?$`)

func wattsOf(s string) model.Optional[float64] {
	m := watts.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return model.None[float64]()
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return model.None[float64]()
	}
	return model.Some(v)
}

// poeOf turns one row of the PoE interface list into the model's PoE. The
// operational words are Juniper's (ON, OFF, FAULT, Disabled); any other is
// kept verbatim in lower case.
func poeOf(e *node) *model.PoE {
	p := &model.PoE{}
	status := strings.TrimSpace(e.text("interface-status"))
	switch strings.ToUpper(status) {
	case "ON":
		p.Status = model.Some(model.PoEStatus("delivering"))
	case "OFF":
		p.Status = model.Some(model.PoEStatus("searching"))
	case "FAULT":
		p.Status = model.Some(model.PoEStatus("fault"))
	case "DISABLED":
		p.Status = model.Some(model.PoEStatus("disabled"))
	case "":
	default:
		p.Status = model.Some(model.PoEStatus(strings.ToLower(status)))
	}
	// an administratively disabled port is disabled whatever the other word says
	if strings.EqualFold(e.text("interface-enabled"), "Disabled") {
		p.Status = model.Some(model.PoEStatus("disabled"))
	}
	p.DrawnWatts, p.AllocatedWatts = wattsOf(e.text("interface-power")), wattsOf(e.text("interface-power-limit"))
	// the class of a port with no device attached means nothing; the
	// dual-signature form "5/5" has no single class to report
	if st, _ := p.Status.Get(); st == "delivering" {
		cl := strings.TrimSuffix(strings.TrimSpace(e.text("interface-class")), "/-")
		if v, err := strconv.Atoi(cl); err == nil && v >= 0 && v <= 8 {
			p.Class = model.Some(v)
		}
	}
	return p
}

// poeBudget is the PoE power of the controller of the member shown (the only
// controller, when there is one).
func poeBudget(reply *node, fpc int) model.Optional[float64] {
	list := reply.find("controller-information")
	var pick *node
	for _, c := range list {
		if n, err := strconv.Atoi(c.text("controller-number")); err == nil && n == fpc {
			pick = c
		}
	}
	if pick == nil && len(list) == 1 {
		pick = list[0]
	}
	return wattsOf(pick.text("controller-maxpower"))
}

var degrees = regexp.MustCompile(`^(-?\d+(?:\.\d+)?)`)

func number(s string) model.Optional[float64] {
	m := degrees.FindString(strings.TrimSpace(s))
	if m == "" {
		return model.None[float64]()
	}
	v, err := strconv.ParseFloat(m, 64)
	if err != nil {
		return model.None[float64]()
	}
	return model.Some(v)
}

var (
	fpcModule  = regexp.MustCompile(`^FPC (\d+)$`)
	picModule  = regexp.MustCompile(`^PIC (\d+)$`)
	xcvrModule = regexp.MustCompile(`^Xcvr (\d+)$`)
)

// optics fills the transceiver identity (from the hardware inventory, read at
// most every opticsEvery) and its diagnostics (every poll) for the cages.
func (r *Reader) optics(ctx context.Context, snap *model.SwitchSnapshot) ([]string, error) {
	cages := false
	for _, p := range snap.Ports {
		cages = cages || p.Kind == model.KindUplink
	}
	if !cages {
		return nil, nil
	}
	var notes []string
	r.mu.Lock()
	known, at := r.xcvr, r.xcvrAt
	r.mu.Unlock()
	if known == nil || r.now().Sub(at) >= opticsEvery {
		inv, err := r.optional(ctx, "get-chassis-inventory")
		if err != nil && !tolerable(err) {
			return nil, err
		}
		if err == nil {
			known = map[string]xcvr{}
			for _, f := range inv.find("chassis-module") {
				fm := fpcModule.FindStringSubmatch(f.text("name"))
				if fm == nil {
					continue
				}
				// a PIC is directly below the FPC on a fixed switch and below
				// a MIC on a chassis; its transceivers are its children
				var walk func(m *node)
				walk = func(m *node) {
					for _, sub := range m.Kids {
						if !strings.HasPrefix(sub.Name, "chassis-sub") {
							continue
						}
						pm := picModule.FindStringSubmatch(sub.text("name"))
						if pm == nil {
							walk(sub)
							continue
						}
						for _, x := range sub.Kids {
							if xm := xcvrModule.FindStringSubmatch(x.text("name")); xm != nil {
								known[fm[1]+"/"+pm[1]+"/"+xm[1]] = xcvr{part: x.text("part-number"), serial: x.text("serial-number"), kind: x.text("description")}
							}
						}
					}
				}
				walk(f)
			}
			r.mu.Lock()
			r.xcvr, r.xcvrAt = known, r.now()
			r.mu.Unlock()
		} else if !errors.Is(err, errSkipped) {
			notes = append(notes, fmt.Sprintf("transceivers not read: %v", err))
		}
	}
	found := false
	for i := range snap.Ports {
		p := &snap.Ports[i]
		if id, ok := parsePort(p.NativeID); ok {
			if x, ok := known[fmt.Sprintf("%d/%d/%d", id.fpc, id.pic, id.port)]; ok {
				// the inventory has no vendor name; its description is the type ("SFP+-10G-SR")
				p.SFPPart, p.SFPSerial = x.part, x.serial
				if p.SFPPart == "" {
					p.SFPPart = x.kind
				}
				found = true
			}
		}
	}
	if !found {
		return notes, nil
	}
	diag, err := r.optional(ctx, "get-interface-optics-diagnostics-information")
	if err != nil {
		if !tolerable(err) {
			return nil, err
		}
		if !errors.Is(err, errSkipped) {
			notes = append(notes, fmt.Sprintf("transceiver diagnostics not read: %v", err))
		}
		return notes, nil
	}
	by := map[string]*node{}
	for _, n := range diag.find("physical-interface") {
		by[n.text("name")] = n.at("optics-diagnostics")
	}
	for i := range snap.Ports {
		p := &snap.Ports[i]
		d := by[p.NativeID]
		if d == nil || p.SFPSerial == "" && p.SFPPart == "" {
			continue
		}
		p.SFPTempC, p.SFPVolt = number(d.text("module-temperature")), number(d.text("module-voltage"))
		p.SFPCurrentMA = number(d.text("laser-bias-current"))
		p.SFPTxDBm, p.SFPRxDBm = number(d.text("laser-output-power-dbm")), number(d.text("rx-signal-avg-optical-power-dbm"))
	}
	return notes, nil
}

// macTable adds the learned addresses. A table that cannot be read stays "not
// read" (never an empty table).
func (r *Reader) macTable(ctx context.Context, snap *model.SwitchSnapshot, inLayout map[string]int, vlanIDs map[string]int) ([]string, error) {
	reply, err := r.optional(ctx, "get-ethernet-switching-table-information")
	if err != nil {
		if !tolerable(err) {
			return nil, err
		}
		if errors.Is(err, errSkipped) {
			return nil, nil
		}
		return []string{fmt.Sprintf("MAC table not read (reported as unknown, not empty): %v", err)}, nil
	}
	aggs := map[string]int{}
	for i, a := range snap.Aggregates {
		aggs[a.Name] = i
	}
	type row struct {
		mac, iface string
		vlan       int
		static     bool
	}
	var rows []row
	// ELS: an entry is the group itself (extensive) or an <l2ng-mac-entry>
	// inside it (brief); the VLAN id is on either, or found by the VLAN's name
	for _, g := range reply.find("l2ng-l2ald-mac-entry-vlan") {
		entries := g.kids("l2ng-mac-entry")
		if len(entries) == 0 {
			entries = []*node{g}
		}
		for _, e := range entries {
			// The VLAN. In the extensive form the entry is the group and
			// carries its own id. In the brief form one group holds the
			// entries of every VLAN and carries the id of the first only
			// (seen on a vJunos-switch 24.4R2): there the entry's VLAN name
			// is looked up in the VLAN list, and the VLAN stays unknown (0)
			// when that list was not read.
			name := e.text("l2ng-l2-mac-vlan-name")
			vlan := 0
			if id, err := strconv.Atoi(e.text("l2ng-l2-vlan-id")); err == nil && (e == g || e.has("l2ng-l2-vlan-id")) {
				vlan = id
			} else if id, ok := vlanIDs[name]; ok {
				vlan = id
			}
			flags := strings.Split(e.text("l2ng-l2-mac-flags"), ",")
			static := false
			for _, f := range flags {
				static = static || strings.TrimSpace(f) == "S"
			}
			rows = append(rows, row{mac: e.text("l2ng-l2-mac-address"), iface: e.text("l2ng-l2-mac-logical-interface"), vlan: vlan, static: static})
		}
	}
	// the older form
	for _, e := range reply.find("mac-table-entry") {
		vlan, err := strconv.Atoi(e.text("mac-vlan-tag"))
		if err != nil {
			vlan = vlanIDs[e.text("mac-vlan")]
		}
		iface := e.text("mac-interfaces-list", "mac-interfaces")
		if iface == "" {
			iface = e.text("mac-interface")
		}
		rows = append(rows, row{mac: e.text("mac-address"), iface: iface, vlan: vlan, static: strings.EqualFold(e.text("mac-type"), "Static")})
	}
	var notes []string
	other, bad := 0, 0
	for i, e := range rows {
		if i >= maxMACRows {
			notes = append(notes, fmt.Sprintf("MAC table has %d rows, reading the first %d", len(rows), maxMACRows))
			break
		}
		port := physical(e.iface)
		_, shown := inLayout[port]
		agg, isAgg := aggs[port]
		if !shown && !isAgg {
			other++ // a flood entry, irb, a port not shown, an aggregate with no member shown
			continue
		}
		mac, ok := model.NormalizeMAC(e.mac)
		if !ok {
			bad++
			continue
		}
		me := model.MACEntry{Port: port, MAC: mac, VLAN: e.vlan, Static: e.static}
		if isAgg {
			snap.Aggregates[agg].MACs = append(snap.Aggregates[agg].MACs, me)
			continue
		}
		snap.MACs = append(snap.MACs, me)
	}
	snap.MACsKnown, snap.AggregateMACsKnown = true, true
	if other > 0 || bad > 0 {
		notes = append(notes, "MAC table: rows on interfaces this persona does not show, and unreadable addresses, were left out")
	}
	return notes, nil
}

var lldpSubtypes = map[string]string{
	"chassis component": "chassisComponent",
	"interface alias":   "interfaceAlias",
	"port component":    "portComponent",
	"mac address":       "macAddress",
	"network address":   "networkAddress",
	"interface name":    "interfaceName",
	"locally assigned":  "local",
}

// lldpCapNames are Junos's capability words and the LLDP-MIB names, in
// LLDP-MIB order. Only "Bridge", "Router", "WLAN Access Point" and "Station
// Only" were seen in a recording; the rest are the obvious words, assumed.
var lldpCapNames = [][2]string{{"other", "other"}, {"repeater", "repeater"}, {"bridge", "bridge"}, {"wlan access point", "wlanAccessPoint"},
	{"router", "router"}, {"telephone", "telephone"}, {"docsis", "docsisCableDevice"}, {"station only", "stationOnly"}}

func lldpCaps(s string) []string {
	l := strings.ToLower(s)
	var out []string
	for _, c := range lldpCapNames {
		if strings.Contains(l, c[0]) {
			out = append(out, c[1])
		}
	}
	return out
}

func neighborOf(port string, e *node) model.Neighbor {
	n := model.Neighbor{Port: port, ChassisID: e.text("lldp-remote-chassis-id"), PortID: e.text("lldp-remote-port-id"),
		Name: e.text("lldp-remote-system-name"), PortDescription: e.text("lldp-remote-port-description"),
		Description: e.first("lldp-remote-system-description").text()}
	n.ChassisIDSubtype = lldpSubtypes[strings.ToLower(e.text("lldp-remote-chassis-id-subtype"))]
	n.PortIDSubtype = lldpSubtypes[strings.ToLower(e.text("lldp-remote-port-id-subtype"))]
	if n.ChassisIDSubtype == "macAddress" {
		if mac, ok := model.NormalizeMAC(n.ChassisID); ok {
			n.ChassisID = mac
		}
	}
	if n.PortIDSubtype == "macAddress" {
		if mac, ok := model.NormalizeMAC(n.PortID); ok {
			n.PortID = mac
		}
	}
	n.CapsSupported = lldpCaps(e.text("lldp-remote-system-capabilities-supported"))
	n.CapsEnabled = lldpCaps(e.text("lldp-remote-system-capabilities-enabled"))
	// directly under the neighbour in older releases, inside an
	// <lldp-remote-management-address-info> in newer ones; a management
	// address can also be a MAC ("802 MAC(6)"), which is not an IP
	for _, a := range e.find("lldp-remote-management-address") {
		if ip := net.ParseIP(a.Text); ip != nil {
			n.MgmtIPs = append(n.MgmtIPs, a.Text)
		}
	}
	return n
}

// the two names of the per-port neighbour request and their argument: the
// current one, and the one of the older software style
var lldpDetailRPCs = [][2]string{{"get-lldp-interface-neighbors", "interface-device"}, {"get-lldp-interface-neighbors-information", "interface-name"}}

// neighbors adds the LLDP neighbours: the list, then each port's detail
// (system description, capabilities, management address), which only the
// per-port request gives. A port whose detail cannot be read keeps what the
// list says.
func (r *Reader) neighbors(ctx context.Context, snap *model.SwitchSnapshot, inLayout map[string]int) ([]string, error) {
	reply, err := r.optional(ctx, "get-lldp-neighbors-information")
	if err != nil {
		if !tolerable(err) {
			return nil, err
		}
		if errors.Is(err, errSkipped) {
			return nil, nil
		}
		return []string{fmt.Sprintf("LLDP neighbours not read (reported as unknown, not none): %v", err)}, nil
	}
	var notes []string
	brief := map[string][]*node{}
	var order []string
	asked := map[string]string{} // the port's name as the device wrote it, for the per-port request
	for _, e := range reply.find("lldp-neighbor-information") {
		local := e.text("lldp-local-interface")
		if local == "" {
			local = e.text("lldp-local-port-id")
		}
		port := physical(local)
		if _, ok := inLayout[port]; !ok {
			continue
		}
		if brief[port] == nil {
			order = append(order, port)
		}
		asked[port] = strings.TrimSuffix(local, "*")
		brief[port] = append(brief[port], e)
	}
	for _, port := range order {
		detail, err := r.lldpPort(ctx, asked[port])
		if err != nil {
			return nil, err
		}
		list := brief[port]
		if detail != nil {
			if d := detail.find("lldp-neighbor-information"); len(d) > 0 {
				list = d
			}
		}
		for _, e := range list {
			snap.Neighbors = append(snap.Neighbors, neighborOf(port, e))
		}
	}
	snap.NeighborsKnown = true
	r.mu.Lock()
	if r.lldpDetail == "-" {
		notes = append(notes, "LLDP: the per-port neighbour request is refused; system description, capabilities and management address are not read")
	}
	r.mu.Unlock()
	return notes, nil
}

// lldpPort asks for one port's neighbours in detail, with whichever of the
// two requests this device has. nil, nil: neither works.
func (r *Reader) lldpPort(ctx context.Context, port string) (*node, error) {
	r.mu.Lock()
	which := r.lldpDetail
	r.mu.Unlock()
	if which == "-" {
		return nil, nil
	}
	for _, c := range lldpDetailRPCs {
		if which != "" && which != c[0] {
			continue
		}
		reply, err := r.C.Get(ctx, c[0], Arg{Name: c[1], Value: port})
		var re *RPCError
		if err == nil {
			r.mu.Lock()
			r.lldpDetail = c[0]
			r.mu.Unlock()
			return reply, nil
		}
		if !errors.As(err, &re) {
			return nil, err
		}
		if which != "" {
			// the request that worked before was refused for this port: keep the list's row
			return nil, nil
		}
	}
	r.mu.Lock()
	r.lldpDetail = "-"
	r.mu.Unlock()
	return nil, nil
}

// Close ends the NETCONF session. It is safe to call twice.
func (r *Reader) Close(ctx context.Context) error { return r.C.Close(ctx) }
