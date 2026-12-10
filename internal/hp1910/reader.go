package hp1910

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c"
)

// ErrLayoutMismatch means the device's Ethernet interfaces are not the
// documented front panel of the model, so no state is reported for it.
var ErrLayoutMismatch = errors.New("hp1910: device does not match the model's documented port layout")

// Reader is the HP 1910-24 implementation of connector.SwitchReader.
type Reader struct {
	C *snmpv2c.Client
	// Model is the HPE product number the operator configured ("" = read it
	// from the device). A device that reports a different supported product
	// number is refused.
	Model string
	// Clients adds the MAC table and LLDP neighbours to each snapshot. They
	// are real client identifiers, so this is off unless the operator asks.
	Clients bool
	// CLI, when set, fills in what SNMP does not carry: CPU, memory and per-port
	// PoE power, with display commands only. A failure leaves them unavailable.
	CLI *CLI
	// Source labels snapshots ("hp1910-live" when empty).
	Source string
	// Now is the clock (time.Now when nil); tests set it.
	Now func() time.Time

	mu      sync.Mutex
	ports   []portRef
	product Product
	partial []string
	lastKey string
	// prev is each port's byte counters at the previous poll, for throughput.
	prev   map[string]counterSample
	prevAt time.Time
}

type counterSample struct{ rx, tx model.Optional[int64] }

// rate is bytes per second between two readings of a counter. It is
// unavailable when either reading is, when no time has passed, or when the
// counter went backwards (a reset or a wrap): never zero by default.
func rate(prev, cur model.Optional[int64], seconds float64) model.Optional[float64] {
	a, ok1 := prev.Get()
	b, ok2 := cur.Get()
	if !ok1 || !ok2 || seconds <= 0 || b < a {
		return model.None[float64]()
	}
	return model.Some(float64(b-a) / seconds)
}

// Options are what New needs.
type Options struct {
	// Address is the switch's host or host:port (UDP; port 161 when omitted).
	Address string
	// Community is the SNMPv2c read community.
	Community string
	Model     string
	Clients   bool
}

// New opens the SNMP socket; nothing is sent until Identify or Fetch.
func New(o Options) (*Reader, error) {
	c, err := snmpv2c.Dial(snmpv2c.Options{Address: o.Address, Community: o.Community})
	if err != nil {
		return nil, err
	}
	return &Reader{C: c, Model: o.Model, Clients: o.Clients}, nil
}

type portRef struct {
	ifIndex string // the ifIndex, as the row index of ifTable
	descr   string // ifDescr, for matching LLDP local ports
	spec    model.PortSpec
}

var _ connector.SwitchReader = (*Reader)(nil)

func (r *Reader) Vendor() string { return "hp1910" }

func (r *Reader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// table is one walked column: row index (the OID suffix, dotted) to value.
type table map[string]snmpv2c.Value

func (r *Reader) column(ctx context.Context, root snmpv2c.OID) (table, error) {
	vbs, err := r.C.Walk(ctx, root)
	if err != nil {
		return nil, fmt.Errorf("hp1910: reading %s: %w", root, err)
	}
	t := make(table, len(vbs))
	for _, vb := range vbs {
		t[snmpv2c.OID(vb.OID[len(root):]).String()] = vb.Value
	}
	return t, nil
}

func (t table) num(idx string) model.Optional[int64] {
	if v, ok := t[idx]; ok {
		if n, ok := v.Number(); ok {
			return model.Some(n)
		}
	}
	return model.None[int64]()
}

func (t table) text(idx string) string {
	s, _ := t[idx].Text()
	return strings.TrimSpace(s)
}

// Identify finds the model and derives the port layout from the device's own
// Ethernet interfaces. PoE and the product number are the documented ones for
// the model found.
func (r *Reader) Identify(ctx context.Context) (connector.Identity, error) {
	sys, err := r.C.Get(ctx, oidSysDescr)
	if err != nil {
		return connector.Identity{}, fmt.Errorf("hp1910: %w", err)
	}
	sysDescr, _ := sys[0].Value.Text()
	product, err := r.findProduct(ctx, sysDescr)
	if err != nil {
		return connector.Identity{}, err
	}
	types, err := r.column(ctx, oidIfType)
	if err != nil {
		return connector.Identity{}, err
	}
	names, err := r.column(ctx, oidIfName)
	if err != nil {
		return connector.Identity{}, err
	}
	descrs, err := r.column(ctx, oidIfDescr)
	if err != nil {
		return connector.Identity{}, err
	}
	var idx []int
	for k, v := range types {
		if n, ok := v.Number(); ok && isEthernetType(n) {
			if i, err := strconv.Atoi(k); err == nil {
				idx = append(idx, i)
			}
		}
	}
	sort.Ints(idx)
	// A device may also type logical interfaces as Ethernet. When the count is
	// not the model's, keep only the interfaces the device itself lists as
	// bridge ports (BRIDGE-MIB); the count is then checked as before.
	if len(idx) != product.Access+product.Uplinks {
		base, err := r.column(ctx, oidBasePortIfIndex)
		if err != nil {
			return connector.Identity{}, err
		}
		if len(base) > 0 {
			isBridge := map[string]bool{}
			for _, ifx := range bridgePorts(base) {
				isBridge[ifx] = true
			}
			var kept []int
			for _, i := range idx {
				if isBridge[strconv.Itoa(i)] {
					kept = append(kept, i)
				}
			}
			idx = kept
		}
	}
	refs := make([]portRef, 0, len(idx))
	ids := make([]string, 0, len(idx))
	seen := map[string]bool{}
	for _, i := range idx {
		k := strconv.Itoa(i)
		ref := portRef{ifIndex: k, descr: descrs.text(k)}
		id := names.text(k)
		if id == "" {
			id = ref.descr
		}
		if id == "" || seen[id] {
			return connector.Identity{}, fmt.Errorf("hp1910: Ethernet interface with ifIndex %s has no unique name (ifName %q, ifDescr %q)", k, names.text(k), ref.descr)
		}
		seen[id] = true
		refs = append(refs, ref)
		ids = append(ids, id)
	}
	layout, err := product.layout(ids)
	if err != nil {
		return connector.Identity{}, err
	}
	for i := range refs {
		refs[i].spec = layout[i]
	}
	r.mu.Lock()
	r.ports, r.product = refs, product
	r.mu.Unlock()
	poe := product.PoE
	return connector.Identity{Layout: layout, PoE: &poe, SKU: product.Number}, nil
}

// findProduct decides which model this is: the product number the device
// reports (ENTITY-MIB, then sysDescr), checked against the configured one.
// Whether a real 1910 reports its product number in those objects has not been
// observed; when it does not, the operator names the model.
func (r *Reader) findProduct(ctx context.Context, sysDescr string) (Product, error) {
	var reported []string
	for _, root := range []snmpv2c.OID{oidEntModelName, oidEntDescr} {
		t, err := r.column(ctx, root)
		if err != nil {
			return Product{}, err
		}
		for _, v := range t {
			s, _ := v.Text()
			reported = append(reported, productNumbersIn(s)...)
		}
	}
	reported = append(reported, productNumbersIn(sysDescr)...)
	var found *Product
	for _, n := range reported {
		p, ok := LookupProduct(n)
		if !ok {
			continue
		}
		if found != nil && found.Number != p.Number {
			return Product{}, fmt.Errorf("hp1910: the device reports two supported product numbers (%s and %s); set settings.model to the right one", found.Number, p.Number)
		}
		found = &p
	}
	if r.Model != "" {
		want, ok := LookupProduct(r.Model)
		if !ok {
			return Product{}, fmt.Errorf("hp1910: settings.model %q is not a supported product number (supported: %s)", r.Model, strings.Join(Products(), ", "))
		}
		if found != nil && found.Number != want.Number {
			return Product{}, fmt.Errorf("hp1910: settings.model is %s but the device reports %s", want.Number, found.Number)
		}
		return want, nil
	}
	if found != nil {
		return *found, nil
	}
	if len(reported) > 0 {
		return Product{}, fmt.Errorf("hp1910: the device reports product number %s, which is not a supported 1910-24 (supported: %s)", reported[0], strings.Join(Products(), ", "))
	}
	return Product{}, fmt.Errorf("hp1910: the device does not report its product number over SNMP; set settings.model to one of %s", strings.Join(Products(), ", "))
}

// ownLabel is a port's ifAlias when somebody set one. A Comware switch
// answers "<interface name> Interface" for a port nobody has labelled (seen in
// the SNMP walk the owner of a real 1910-24G sent); that is the switch's default, not a
// label, and is reported as no description.
func ownLabel(alias string, ref portRef) string {
	alias = strings.TrimSpace(alias)
	if alias == ref.spec.NativeID+" Interface" || (ref.descr != "" && alias == ref.descr+" Interface") {
		return ""
	}
	return alias
}

// Fetch reads one observation against the layout found by Identify (which it
// calls first if nobody has). Any table that cannot be read fails the poll; an
// object the agent does not have is left unavailable.
func (r *Reader) Fetch(ctx context.Context) (model.SwitchSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.SwitchSnapshot{}, err
	}
	r.mu.Lock()
	ports, product := r.ports, r.product
	r.mu.Unlock()
	if ports == nil {
		if _, err := r.Identify(ctx); err != nil {
			return model.SwitchSnapshot{}, err
		}
		r.mu.Lock()
		ports, product = r.ports, r.product
		r.mu.Unlock()
	}
	sys, err := r.C.Get(ctx, oidSysUpTime, oidSysName)
	if err != nil {
		return model.SwitchSnapshot{}, fmt.Errorf("hp1910: %w", err)
	}
	cols := map[string]table{}
	for _, c := range []struct {
		name string
		oid  snmpv2c.OID
	}{
		{"admin", oidIfAdminStatus}, {"oper", oidIfOperStatus}, {"highSpeed", oidIfHighSpeed}, {"speed", oidIfSpeed}, {"alias", oidIfAlias},
		{"hcIn", oidIfHCInOctets}, {"hcOut", oidIfHCOutOctets}, {"in", oidIfInOctets}, {"out", oidIfOutOctets},
		{"hcInU", oidIfHCInUcast}, {"hcInM", oidIfHCInMcast}, {"hcInB", oidIfHCInBcast},
		{"hcOutU", oidIfHCOutUcast}, {"hcOutM", oidIfHCOutMcast}, {"hcOutB", oidIfHCOutBcast},
		{"inU", oidIfInUcast}, {"inM", oidIfInMcast}, {"inB", oidIfInBcast},
		{"outU", oidIfOutUcast}, {"outM", oidIfOutMcast}, {"outB", oidIfOutBcast},
		{"inErr", oidIfInErrors}, {"outErr", oidIfOutErrors}, {"inDisc", oidIfInDiscards}, {"outDisc", oidIfOutDiscards},
		{"duplex", oidDot3Duplex}, {"autoneg", oidMauAutoNeg}, {"basePort", oidBasePortIfIndex}, {"pvid", oidDot1qPvid},
	} {
		if cols[c.name], err = r.column(ctx, c.oid); err != nil {
			return model.SwitchSnapshot{}, err
		}
	}
	if len(cols["oper"]) == 0 {
		return model.SwitchSnapshot{}, errors.New("hp1910: the agent returned no interface status (ifOperStatus is empty); is the community's MIB view restricted?")
	}
	var partial []string
	bridge := bridgePorts(cols["basePort"])
	pvidOf := map[string]int{}
	for bp, v := range cols["pvid"] {
		if n, ok := v.Number(); ok && n > 0 && n < 4095 {
			if ifx, ok := bridge[bp]; ok {
				pvidOf[ifx] = int(n)
			}
		}
	}
	autoneg := map[string]model.Optional[bool]{}
	for k, v := range cols["autoneg"] {
		ifx, _, _ := strings.Cut(k, ".")
		if n, ok := v.Number(); ok && (n == 1 || n == 2) {
			autoneg[ifx] = model.Some(n == 1)
		}
	}
	var poe map[string]*model.PoE
	if product.PoE {
		var note string
		if poe, note, err = r.fetchPoE(ctx, ports); err != nil {
			return model.SwitchSnapshot{}, err
		} else if note != "" {
			partial = append(partial, note)
		}
	}

	src := r.Source
	if src == "" {
		src = "hp1910-live"
	}
	snap := model.SwitchSnapshot{Source: src, Provenance: "SNMPv2c read of " + product.Name + " " + product.Number, ObservedAt: r.now(), Health: model.SourceOK}
	snap.Hostname, _ = sys[1].Value.Text()
	if ticks, ok := sys[0].Value.Number(); ok && sys[0].Value.Type == snmpv2c.TagTimeTicks {
		snap.UptimeSec = model.Some(ticks / 100) // sysUpTime: hundredths of a second since the agent started
	}
	for _, ref := range ports {
		i := ref.ifIndex
		p := model.Port{NativeID: ref.spec.NativeID, Kind: ref.spec.Kind, Description: ownLabel(cols["alias"].text(i), ref), Autoneg: autoneg[i], NativeVLAN: pvidOf[i], PoE: poe[i]}
		if n, ok := cols["admin"].num(i).Get(); ok && (n == 1 || n == 2) {
			p.AdminUp = model.Some(n == 1)
		}
		// ifOperStatus: up(1), down(2), notPresent(6) and lowerLayerDown(7) are a
		// definite answer; testing, unknown and dormant are not.
		if n, ok := cols["oper"].num(i).Get(); ok {
			switch n {
			case 1:
				p.LinkUp = model.Some(true)
			case 2, 6, 7:
				p.LinkUp = model.Some(false)
			}
		}
		if up, _ := p.LinkUp.Get(); up {
			if n, ok := cols["highSpeed"].num(i).Get(); ok && n > 0 {
				p.SpeedMbps = model.Some(n)
			} else if n, ok := cols["speed"].num(i).Get(); ok && n >= 1_000_000 {
				p.SpeedMbps = model.Some(n / 1_000_000)
			}
			if n, ok := cols["duplex"].num(i).Get(); ok && (n == 2 || n == 3) {
				p.FullDuplex = model.Some(n == 3)
			}
		}
		p.RxBytes = first(cols["hcIn"].num(i), cols["in"].num(i))
		p.TxBytes = first(cols["hcOut"].num(i), cols["out"].num(i))
		p.RxPackets = first(sum(cols["hcInU"].num(i), cols["hcInM"].num(i), cols["hcInB"].num(i)), sum(cols["inU"].num(i), cols["inM"].num(i), cols["inB"].num(i)))
		p.TxPackets = first(sum(cols["hcOutU"].num(i), cols["hcOutM"].num(i), cols["hcOutB"].num(i)), sum(cols["outU"].num(i), cols["outM"].num(i), cols["outB"].num(i)))
		p.RxErrors, p.TxErrors = cols["inErr"].num(i), cols["outErr"].num(i)
		p.RxDropped, p.TxDropped = cols["inDisc"].num(i), cols["outDisc"].num(i)
		snap.Ports = append(snap.Ports, p)
	}
	// Throughput: SNMP has no rate object, so it is computed here from the byte
	// counters of this poll and the previous one. Unavailable on the first poll.
	r.mu.Lock()
	prev, prevAt := r.prev, r.prevAt
	r.mu.Unlock()
	next := make(map[string]counterSample, len(snap.Ports))
	dt := snap.ObservedAt.Sub(prevAt).Seconds()
	for i := range snap.Ports {
		p := &snap.Ports[i]
		next[p.NativeID] = counterSample{p.RxBytes, p.TxBytes}
		if old, ok := prev[p.NativeID]; ok && !prevAt.IsZero() {
			p.RxBps, p.TxBps = rate(old.rx, p.RxBytes, dt), rate(old.tx, p.TxBytes, dt)
		}
	}
	r.mu.Lock()
	r.prev, r.prevAt = next, snap.ObservedAt
	r.mu.Unlock()
	if product.PoE {
		if w, err := r.poeBudget(ctx); err != nil {
			return model.SwitchSnapshot{}, err
		} else if w > 0 {
			snap.PoEBudgetW = model.Some(w)
		}
	}
	if r.CLI != nil {
		if note := r.fetchHealth(ctx, product, &snap); note != "" {
			partial = append(partial, note)
		}
	}
	if r.Clients {
		// a client table that cannot be read is reported as unknown, never as empty
		if notes, err := r.fetchClients(ctx, ports, bridge, &snap); err != nil {
			partial = append(partial, "client tables not read this poll: "+err.Error())
			snap.MACs, snap.MACsKnown, snap.Neighbors, snap.NeighborsKnown = nil, false, nil, false
		} else {
			partial = append(partial, notes...)
		}
	}
	r.mu.Lock()
	r.partial = partial
	key := strings.Join(partial, "\n")
	changed := key != r.lastKey
	r.lastKey = key
	r.mu.Unlock()
	if changed {
		for _, n := range partial {
			log.Printf("hp1910 partial: %s", n)
		}
	}
	return snap, nil
}

// Product is the model found by Identify (the zero value before it).
func (r *Reader) Product() Product {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.product
}

// fetchHealth adds what the command line reports. On any failure nothing is
// set: a half-read result is not used.
func (r *Reader) fetchHealth(ctx context.Context, product Product, snap *model.SwitchSnapshot) string {
	var poePorts []string
	if product.PoE {
		for _, p := range snap.Ports {
			if p.Kind == model.KindAccess {
				poePorts = append(poePorts, p.NativeID)
			}
		}
	}
	h, err := r.CLI.Health(ctx, poePorts)
	if err != nil {
		return "CPU, memory and PoE power were not read from the command line this poll: " + err.Error()
	}
	snap.CPUPct, snap.MemPct = model.Some(h.CPUPct), model.Some(h.MemPct)
	for i := range snap.Ports {
		rd, ok := h.PoE[snap.Ports[i].NativeID]
		if !ok {
			continue
		}
		poe := snap.Ports[i].PoE
		if poe == nil {
			poe = &model.PoE{}
			// the status in the model's vocabulary; a state it has no word for is kept as displayed
			st := model.PoEStatus(rd.Detection)
			switch {
			case !rd.Enabled:
				st = "disabled"
			case rd.Detection == "delivering-power":
				st = "delivering"
			}
			poe.Status = model.Some(st)
			snap.Ports[i].PoE = poe
		}
		poe.DrawnWatts, poe.Volts, poe.Amps = model.Some(rd.Watts), model.Some(rd.Volts), model.Some(rd.Amps)
	}
	return ""
}

// Partial lists what the last Fetch could not report, for the caller's log.
func (r *Reader) Partial() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.partial...)
}

// Close releases the socket. It is safe to call twice.
func (r *Reader) Close(context.Context) error { return r.C.Close() }

// bridgePorts maps a bridge port number to an ifIndex (both as row indexes).
func bridgePorts(t table) map[string]string {
	out := map[string]string{}
	for bp, v := range t {
		if n, ok := v.Number(); ok && n > 0 {
			out[bp] = strconv.FormatInt(n, 10)
		}
	}
	return out
}

func first(a, b model.Optional[int64]) model.Optional[int64] {
	if a.Known() {
		return a
	}
	return b
}

// sum adds counters; if any one is unavailable so is the total.
func sum(vs ...model.Optional[int64]) model.Optional[int64] {
	var t int64
	for _, v := range vs {
		n, ok := v.Get()
		if !ok {
			return model.None[int64]()
		}
		t += n
	}
	return model.Some(t)
}

// fetchPoE reads POWER-ETHERNET-MIB port rows. The MIB indexes a port by
// (group, port) and does not say how that relates to ifIndex, so the rows are
// used only when every one of them names the ifIndex of a port of this switch;
// otherwise PoE is left unavailable and the reason is returned as a note.
func (r *Reader) fetchPoE(ctx context.Context, ports []portRef) (map[string]*model.PoE, string, error) {
	det, err := r.column(ctx, oidPethDetection)
	if err != nil {
		return nil, "", err
	}
	if len(det) == 0 {
		return nil, "PoE state is not available: the agent has no POWER-ETHERNET-MIB port table", nil
	}
	adm, err := r.column(ctx, oidPethAdmin)
	if err != nil {
		return nil, "", err
	}
	known := map[string]bool{}
	for _, p := range ports {
		known[p.ifIndex] = true
	}
	out := map[string]*model.PoE{}
	for k, v := range det {
		_, port, ok := strings.Cut(k, ".")
		if !ok || !known[port] || out[port] != nil {
			return nil, "PoE state is not reported: the POWER-ETHERNET-MIB port numbers are not this switch's interface numbers, so they cannot be matched to ports", nil
		}
		poe := &model.PoE{}
		if n, ok := v.Number(); ok {
			// pethPsePortDetectionStatus, in the model's vocabulary
			st := map[int64]model.PoEStatus{1: "disabled", 2: "searching", 3: "delivering", 4: "fault", 5: "test", 6: "fault"}[n]
			if a, ok := adm[k].Number(); ok && a == 2 {
				st = "disabled"
			}
			if st != "" {
				poe.Status = model.Some(st)
			}
		}
		out[port] = poe
	}
	return out, "", nil
}

// poeBudget is the sum of pethMainPsePower over the power groups, in watts (0 = not reported).
func (r *Reader) poeBudget(ctx context.Context) (float64, error) {
	t, err := r.column(ctx, oidPethMainPower)
	if err != nil {
		return 0, err
	}
	var w float64
	for _, v := range t {
		if n, ok := v.Number(); ok {
			w += float64(n)
		}
	}
	return w, nil
}
