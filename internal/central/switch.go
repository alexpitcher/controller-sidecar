package central

import (
	"context"
	"errors"
	"log"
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

// SwitchReader reads one Central-managed switch; it implements
// connector.SwitchReader. A switch read through Central is thinner than one
// read directly (docs/37): Central's documented port objects carry no byte or
// packet counters and Central has no MAC table, so both stay unavailable.
//
// New Central (docs/SOURCES.md 63):
//
//	GET /network-monitoring/v1/switches/{serial}                getSwitchV1
//	GET /network-monitoring/v1/switches/{serial}/interfaces     listInterfacesV1
//	GET /network-monitoring/v1/switches/{serial}/interface-poe  getSwitchInterfacePoeV1
//
// Classic Central (docs/SOURCES.md 60):
//
//	GET /monitoring/v1/switches/{serial}                switch details; switch_type selects the port paths
//	GET /monitoring/v1/cx_switches/{serial}/ports       (ArubaCX)   or /monitoring/v1/switches/{serial}/ports
//	GET /monitoring/v1/cx_switches/{serial}/poe_details (ArubaCX)
//	GET /monitoring/v1/cx_switches/{serial}/neighbors   (ArubaCX; LLDP, read every NeighborsEvery)
//
// INFERENCE, not HPE's text: which rows of a port list are physical ports, and
// which of those are uplink cages (see physicalNew, physicalClassic).
type SwitchReader struct {
	Client *Client
	Serial string
	Source string // "central-switch-live" when empty
	Now    func() time.Time
	// Stream makes Central's streaming API the source of telemetry (new
	// Central only, docs/39): REST is then read at start and every RESTEvery
	// (30 minutes when zero), and the stream changes the picture in between.
	Stream    bool
	RESTEvery time.Duration
	// NeighborsEvery is how long the LLDP list of a Classic Central CX switch
	// is reused (five minutes when zero): every call counts against the
	// account's daily quota and neighbours change rarely.
	NeighborsEvery time.Duration

	mu          sync.Mutex
	closed      bool
	layout      []model.PortSpec // fixed by the first read
	poe         *bool
	sku         string
	warned      string
	neighbors   []model.Neighbor
	neighborsAt time.Time

	// streaming (stream_switch.go)
	st       *switchStream
	feed     *feed
	fetching sync.Mutex // guards the fields below
	rest     model.SwitchSnapshot
	baseAt   time.Time
	hasBase  bool
	baseErr  string
}

func (r *SwitchReader) Vendor() string { return VendorSwitch }

func (r *SwitchReader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *SwitchReader) ready(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.Client == nil {
		return errors.New("central: no client")
	}
	if err := CheckSerial(r.Serial); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errors.New("central: reader closed")
	}
	return nil
}

func (r *SwitchReader) Close(context.Context) error {
	r.mu.Lock()
	r.closed = true
	f, st := r.feed, r.st
	r.feed, r.st = nil, nil
	r.mu.Unlock()
	if f != nil {
		f.unsubscribe(st)
	}
	return nil
}

// swRead is one read of a switch in neutral terms, before the layout is applied.
type swRead struct {
	snap  model.SwitchSnapshot
	specs []model.PortSpec
	ports map[string]model.Port
	poe   *bool
	sku   string
}

func (r *SwitchReader) read(ctx context.Context) (swRead, error) {
	if r.Client.api == APINew {
		return r.readNew(ctx)
	}
	return r.readClassic(ctx)
}

// Identify reads the port layout, whether the switch can power devices, and
// its part number where Central gives one.
func (r *SwitchReader) Identify(ctx context.Context) (connector.Identity, error) {
	if err := r.ready(ctx); err != nil {
		return connector.Identity{}, err
	}
	r.mu.Lock()
	have := r.layout
	id := connector.Identity{Layout: append([]model.PortSpec(nil), r.layout...), PoE: r.poe, SKU: r.sku}
	r.mu.Unlock()
	if have != nil {
		return id, nil
	}
	rd, err := r.read(ctx)
	if err != nil {
		return connector.Identity{}, err
	}
	if len(rd.specs) == 0 {
		return connector.Identity{}, errors.New("central: Central lists no physical port for this switch")
	}
	r.fix(rd)
	return connector.Identity{Layout: append([]model.PortSpec(nil), rd.specs...), PoE: rd.poe, SKU: rd.sku}, nil
}

func (r *SwitchReader) fix(rd swRead) {
	r.mu.Lock()
	if r.layout == nil {
		r.layout, r.poe, r.sku = rd.specs, rd.poe, rd.sku
	}
	r.mu.Unlock()
}

// Fetch reads the switch and its ports. The ports follow the layout of the
// first read: a port Central no longer lists stays in place with everything
// unavailable, and a port that appears later is logged, not added.
func (r *SwitchReader) Fetch(ctx context.Context) (model.SwitchSnapshot, error) {
	if err := r.ready(ctx); err != nil {
		return model.SwitchSnapshot{}, err
	}
	if r.Streaming() {
		return r.fetchStreaming(ctx, r.fetchREST)
	}
	return r.fetchREST(ctx)
}

func (r *SwitchReader) fetchREST(ctx context.Context) (model.SwitchSnapshot, error) {
	rd, err := r.read(ctx)
	if err != nil {
		return model.SwitchSnapshot{}, err
	}
	if len(rd.specs) == 0 {
		return model.SwitchSnapshot{}, errors.New("central: Central lists no physical port for this switch")
	}
	r.fix(rd)
	r.mu.Lock()
	layout := r.layout
	r.mu.Unlock()
	snap := rd.snap
	known := map[string]bool{}
	for _, spec := range layout {
		known[spec.NativeID] = true
		p, ok := rd.ports[spec.NativeID]
		if !ok {
			p = model.Port{NativeID: spec.NativeID}
		}
		p.Kind = spec.Kind
		snap.Ports = append(snap.Ports, p)
	}
	extra := 0
	for id := range rd.ports {
		if !known[id] {
			extra++
		}
	}
	msg := ""
	if extra > 0 || len(rd.ports) < len(layout) {
		msg = "central-switch: Central's port list differs from the one read at start (" + strconv.Itoa(len(layout)) + " ports then, " + strconv.Itoa(len(rd.ports)) + " now); the layout read at start is kept"
	}
	r.mu.Lock()
	changed := msg != r.warned
	r.warned = msg
	r.mu.Unlock()
	if changed && msg != "" {
		log.Print(msg)
	}
	return snap, nil
}

func (r *SwitchReader) base(provenance string) model.SwitchSnapshot {
	src := r.Source
	if src == "" {
		src = "central-switch-live"
	}
	return model.SwitchSnapshot{Source: src, Provenance: provenance, ObservedAt: r.now(), Health: model.SourceOK}
}

// ---- new Central ----

type newSwitch struct {
	DeviceName text    `json:"deviceName"`
	MAC        text    `json:"macAddress"`
	Model      text    `json:"model"`
	JNumber    text    `json:"jNumber"`
	Status     text    `json:"status"` // Online
	Uptime     *lfloat `json:"uptimeInMillis"`
	LastSeenAt *lfloat `json:"lastSeenAt"`
	Trends     *struct {
		CPU          *lfloat `json:"cpuUtilization"`
		Mem          *lfloat `json:"memoryUtilization"`
		PoEAvailable *lfloat `json:"poeAvailable"`
	} `json:"switchTrends"`
}

type newInterface struct {
	ID          text    `json:"id"`
	Name        text    `json:"name"`
	Index       *lint   `json:"index"`
	Description text    `json:"description"`
	Admin       text    `json:"adminStatus"`
	Oper        text    `json:"operStatus"`
	Speed       *lfloat `json:"speed"` // Mb/s
	Connector   text    `json:"connector"`
	Duplex      text    `json:"duplex"`
	LAG         text    `json:"lag"`
	VLANMode    text    `json:"vlanMode"`
	AllowedIDs  []lint  `json:"allowedVlanIds"`
	NativeVLAN  *lint   `json:"nativeVlan"`
	PoEClass    text    `json:"poeClass"` // "Class4"
	Type        text    `json:"type"`
	XcvrModel   text    `json:"transceiverModel"`
	XcvrSerial  text    `json:"transceiverSerial"`
	XcvrProduct text    `json:"transceiverProductNumber"`
}

type newSwitchList[T any] struct {
	Items  []T  `json:"items"`
	Offset text `json:"offset"` // the offset of the next page; null at the end
}

type newPoE struct {
	ID    text    `json:"id"`
	Name  text    `json:"name"`
	Drawn *lfloat `json:"powerDrawnInWatts"`
}

// physicalNew: an interface row that names a connector is a physical port.
// HPE documents `connector` as "Type of connector used by the interface"
// (example RJ45) and does not say which rows are physical: aggregates, VLAN
// and loopback interfaces are assumed to carry none.
func physicalNew(i newInterface) bool {
	c := strings.ToLower(strings.TrimSpace(string(i.Connector)))
	if c == "" || c == "-" || c == "none" || c == "unknown" {
		return false
	}
	t := strings.ToLower(string(i.Type))
	return !strings.Contains(t, "lag") && !strings.Contains(t, "vlan") && !strings.Contains(t, "loopback")
}

func blank(s text) string {
	if v := strings.TrimSpace(string(s)); v != "-" {
		return v
	}
	return ""
}

func (r *SwitchReader) readNew(ctx context.Context) (swRead, error) {
	c := r.Client
	base := "/network-monitoring/v1/switches/" + r.Serial
	var sw newSwitch
	if err := c.get(ctx, "switch details", base, nil, &sw); err != nil {
		return swRead{}, err
	}
	var ifs []newInterface
	for page, offset := 0, "0"; page < maxPages; page++ {
		var l newSwitchList[newInterface]
		if err := c.get(ctx, "switch interfaces", base+"/interfaces", url.Values{"limit": {strconv.Itoa(pageSize)}, "offset": {offset}}, &l); err != nil {
			return swRead{}, err
		}
		ifs = append(ifs, l.Items...)
		if l.Offset == "" || len(l.Items) == 0 {
			break
		}
		offset = string(l.Offset)
	}
	var poe newSwitchList[newPoE]
	if err := c.get(ctx, "switch PoE", base+"/interface-poe", nil, &poe); err != nil {
		return swRead{}, err
	}
	drawn := map[string]float64{}
	for _, p := range poe.Items {
		if p.Drawn == nil || !(*p.Drawn >= 0) {
			continue
		}
		for _, key := range []string{string(p.Name), string(p.ID)} {
			if key != "" {
				drawn[key] = float64(*p.Drawn)
			}
		}
	}

	out := swRead{snap: r.base("HPE Aruba Networking Central (new) network-monitoring API"), ports: map[string]model.Port{}}
	out.snap.Hostname = string(sw.DeviceName)
	if mac, ok := model.NormalizeMAC(string(sw.MAC)); ok {
		out.snap.ChassisMAC = mac
	}
	if up, ok := upDown(string(sw.Status)); ok {
		out.snap.Connected = model.Some(up)
	}
	if sw.Uptime != nil && *sw.Uptime >= 0 {
		out.snap.UptimeSec = model.Some(int64(*sw.Uptime / 1000))
	}
	if t := sw.Trends; t != nil {
		if t.CPU != nil && *t.CPU >= 0 && *t.CPU <= 100 {
			out.snap.CPUPct = model.Some(float64(*t.CPU))
		}
		if t.Mem != nil && *t.Mem >= 0 && *t.Mem <= 100 {
			out.snap.MemPct = model.Some(float64(*t.Mem))
		}
		if t.PoEAvailable != nil && *t.PoEAvailable > 0 {
			out.snap.PoEBudgetW = model.Some(float64(*t.PoEAvailable))
			yes := true
			out.poe = &yes
		}
	}
	out.sku = string(sw.JNumber)
	if out.sku == "" {
		out.sku = string(sw.Model)
	}

	sort.SliceStable(ifs, func(a, b int) bool {
		if ifs[a].Index != nil && ifs[b].Index != nil && *ifs[a].Index != noInt && *ifs[b].Index != noInt {
			return *ifs[a].Index < *ifs[b].Index
		}
		return false
	})
	for _, i := range ifs {
		if !physicalNew(i) {
			continue
		}
		id := string(i.Name)
		if id == "" {
			id = string(i.ID)
		}
		if id == "" {
			continue
		}
		if _, dup := out.ports[id]; dup {
			continue
		}
		kind := model.KindUplink
		if strings.EqualFold(string(i.Connector), "RJ45") {
			kind = model.KindAccess
		}
		p := model.Port{NativeID: id, Kind: kind, Description: string(i.Description), LAG: blank(i.LAG),
			SFPPart: blank(i.XcvrProduct), SFPSerial: blank(i.XcvrSerial)}
		if p.SFPPart == "" {
			p.SFPPart = blank(i.XcvrModel)
		}
		if up, ok := upDown(string(i.Admin)); ok {
			p.AdminUp = model.Some(up)
		}
		link, linkKnown := upDown(string(i.Oper))
		if linkKnown {
			p.LinkUp = model.Some(link)
		}
		if linkKnown && link && i.Speed != nil && *i.Speed > 0 {
			p.SpeedMbps = model.Some(int64(*i.Speed))
			switch strings.ToLower(string(i.Duplex)) {
			case "full":
				p.FullDuplex = model.Some(true)
			case "half":
				p.FullDuplex = model.Some(false)
			}
		}
		if strings.EqualFold(string(i.VLANMode), "access") {
			p.VLANMode = "access"
		}
		if i.NativeVLAN != nil && *i.NativeVLAN > 0 && *i.NativeVLAN < 4095 {
			p.NativeVLAN = int(*i.NativeVLAN)
		}
		p.TrunkVLANs = vlanIDs(i.AllowedIDs)
		w, hasPoE := drawn[id]
		if !hasPoE {
			w, hasPoE = drawn[string(i.ID)]
		}
		if hasPoE {
			p.PoE = &model.PoE{DrawnWatts: model.Some(w)}
			if cl, ok := poeClass(string(i.PoEClass)); ok {
				p.PoE.Class = model.Some(cl)
			}
		}
		out.ports[id] = p
		out.specs = append(out.specs, model.PortSpec{NativeID: id, Kind: kind})
	}
	return out, nil
}

func vlanIDs(in []lint) []int {
	var out []int
	for _, v := range in {
		if v > 0 && v < 4095 {
			out = append(out, int(v))
		}
	}
	return out
}

var poeClassRe = regexp.MustCompile(`(?i)^class\s*([0-8])$`)

func poeClass(s string) (int, bool) {
	m := poeClassRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	n, _ := strconv.Atoi(m[1])
	return n, true
}

// ---- Classic Central ----

type classicSwitch struct {
	Name     text    `json:"name"`
	MAC      text    `json:"macaddr"`
	Model    text    `json:"model"`
	Status   text    `json:"status"`
	CPU      *lfloat `json:"cpu_utilization"`
	MemTotal *lfloat `json:"mem_total"`
	MemFree  *lfloat `json:"mem_free"`
	Type     text    `json:"switch_type"` // ArubaCX, ArubaSwitch, MAAS
}

type classicPorts struct {
	Ports []struct {
		Number     text  `json:"port_number"`
		Type       text  `json:"type"`
		HasPoE     text  `json:"has_poe"`
		Oper       text  `json:"oper_state"`
		Admin      text  `json:"admin_state"`
		Speed      text  `json:"speed"` // Mb/s, as a string
		VLAN       *lint `json:"vlan"`
		NativeVLAN *lint `json:"native_vlan"`
		VLANMode   text  `json:"vlan_mode"`
		Allowed    []any `json:"allowed_vlan"`
		Internal   text  `json:"internal"`
		PhyType    text  `json:"phy_type"`
		SubType    text  `json:"sub_type"`
		Duplex     text  `json:"duplex_mode"`
	} `json:"ports"`
}

type classicPoE struct {
	Data struct {
		Details []struct {
			Port     text    `json:"port"`
			Drawn    *lfloat `json:"power_drawn_in_watts"`
			Reserved *lfloat `json:"reserved_power_in_watts"`
			Volts    *lfloat `json:"port_voltage_in_volts"`
			MilliA   *lfloat `json:"amperage_drawn_in_milliamps"`
			Class    *lfloat `json:"power_class"`
		} `json:"poe_details"`
	} `json:"data"`
}

type classicNeighbors struct {
	Data []struct {
		ChassisID     text    `json:"chassis_id"`
		ChassisIDType *lfloat `json:"chassis_id_type"`
		IP            text    `json:"ip"`
		Name          text    `json:"name"`
		Port          text    `json:"port"`
		RemotePort    text    `json:"remote_port"`
		Supported     []text  `json:"sc_str"`
		Enabled       []text  `json:"ec_str"`
	} `json:"data"`
}

var partInParens = regexp.MustCompile(`\(([A-Z]{1,2}[0-9]{3,4}[A-Z])\)`)

func (r *SwitchReader) readClassic(ctx context.Context) (swRead, error) {
	c := r.Client
	var sw classicSwitch
	if err := c.get(ctx, "switch details", "/monitoring/v1/switches/"+r.Serial, nil, &sw); err != nil {
		return swRead{}, err
	}
	cx := strings.EqualFold(string(sw.Type), "ArubaCX")
	base := "/monitoring/v1/switches/" + r.Serial
	if cx {
		base = "/monitoring/v1/cx_switches/" + r.Serial
	}
	var ports classicPorts
	if err := c.get(ctx, "switch ports", base+"/ports", nil, &ports); err != nil {
		return swRead{}, err
	}
	out := swRead{snap: r.base("HPE Aruba Networking Central (Classic) monitoring API"), ports: map[string]model.Port{}}
	out.snap.Hostname = string(sw.Name)
	if mac, ok := model.NormalizeMAC(string(sw.MAC)); ok {
		out.snap.ChassisMAC = mac
	}
	if up, ok := upDown(string(sw.Status)); ok {
		out.snap.Connected = model.Some(up)
	}
	if sw.CPU != nil && *sw.CPU >= 0 && *sw.CPU <= 100 {
		out.snap.CPUPct = model.Some(float64(*sw.CPU))
	}
	if sw.MemTotal != nil && sw.MemFree != nil && *sw.MemTotal > 0 && *sw.MemFree >= 0 && *sw.MemFree <= *sw.MemTotal {
		out.snap.MemPct = model.Some(float64((*sw.MemTotal - *sw.MemFree) / *sw.MemTotal * 100))
	}
	// "HP2920-24G-PoE+ Switch(J9727A)": the part number is the bracketed part
	out.sku = string(sw.Model)
	if m := partInParens.FindStringSubmatch(out.sku); m != nil {
		out.sku = m[1]
	}

	type poeRow struct {
		drawn, reserved, volts, amps *lfloat
		class                        *lfloat
	}
	poe := map[string]poeRow{}
	if cx {
		var pd classicPoE
		if err := c.get(ctx, "switch PoE", base+"/poe_details", nil, &pd); err != nil {
			return swRead{}, err
		}
		for _, d := range pd.Data.Details {
			row := poeRow{drawn: d.Drawn, reserved: d.Reserved, volts: d.Volts, class: d.Class}
			if d.MilliA != nil {
				a := *d.MilliA / 1000 // NaN stays NaN
				row.amps = &a
			}
			poe[string(d.Port)] = row
		}
	}

	anyPoE, poeSaid := false, false
	for _, p := range ports.Ports {
		id := string(p.Number)
		// physicalClassic: a row that is not internal and whose type, when it
		// has one, is an Ethernet port. HPE's example values are "Ethernet"
		// and "Internal"; which other values exist is not documented.
		if id == "" || strings.EqualFold(string(p.Internal), "internal") {
			continue
		}
		if t := strings.ToLower(string(p.Type)); t != "" && !strings.Contains(t, "ethernet") {
			continue
		}
		if _, dup := out.ports[id]; dup {
			continue
		}
		// a cage is named by its interface type ("SFP+SR"); "100/1000T" is copper
		kind := model.KindAccess
		if phy := strings.ToUpper(string(p.PhyType) + " " + string(p.SubType)); strings.Contains(phy, "SFP") {
			kind = model.KindUplink
		}
		m := model.Port{NativeID: id, Kind: kind}
		if up, ok := upDown(string(p.Admin)); ok {
			m.AdminUp = model.Some(up)
		}
		link, linkKnown := upDown(string(p.Oper))
		if linkKnown {
			m.LinkUp = model.Some(link)
		}
		if v, ok := p.Speed.int(); ok && v > 0 && linkKnown && link {
			m.SpeedMbps = model.Some(int64(v))
			switch strings.ToLower(string(p.Duplex)) {
			case "full":
				m.FullDuplex = model.Some(true)
			case "half":
				m.FullDuplex = model.Some(false)
			}
		}
		if strings.EqualFold(string(p.VLANMode), "access") {
			m.VLANMode = "access"
		}
		switch {
		case p.NativeVLAN != nil && *p.NativeVLAN > 0 && *p.NativeVLAN < 4095:
			m.NativeVLAN = int(*p.NativeVLAN)
		case p.VLAN != nil && *p.VLAN > 0 && *p.VLAN < 4095:
			m.NativeVLAN = int(*p.VLAN)
		}
		for _, v := range p.Allowed {
			if n, ok := anyInt(v); ok && n > 0 && n < 4095 {
				m.TrunkVLANs = append(m.TrunkVLANs, n)
			}
		}
		hasPoE, poeKnown := p.HasPoE == "true", p.HasPoE == "true" || p.HasPoE == "false"
		if poeKnown {
			poeSaid = true
			anyPoE = anyPoE || hasPoE
		}
		if row, ok := poe[id]; ok && (!poeKnown || hasPoE) {
			m.PoE = &model.PoE{}
			if row.drawn != nil && *row.drawn >= 0 {
				m.PoE.DrawnWatts = model.Some(float64(*row.drawn))
			}
			if row.reserved != nil && *row.reserved >= 0 {
				m.PoE.AllocatedWatts = model.Some(float64(*row.reserved))
			}
			if row.volts != nil && *row.volts > 0 {
				m.PoE.Volts = model.Some(float64(*row.volts))
			}
			if row.amps != nil && *row.amps >= 0 {
				m.PoE.Amps = model.Some(float64(*row.amps))
			}
			if row.class != nil && *row.class >= 0 && *row.class <= 8 {
				m.PoE.Class = model.Some(int(*row.class))
			}
		}
		out.ports[id] = m
		out.specs = append(out.specs, model.PortSpec{NativeID: id, Kind: kind})
	}
	if poeSaid {
		out.poe = &anyPoE
	}

	if cx {
		nb, err := r.cachedNeighbors(ctx, base)
		if err != nil {
			return swRead{}, err
		}
		out.snap.Neighbors, out.snap.NeighborsKnown = nb, true
	}
	return out, nil
}

func anyInt(v any) (int, bool) {
	switch t := v.(type) {
	case float64:
		return int(t), t == float64(int(t))
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(t))
		return n, err == nil
	}
	return 0, false
}

func (r *SwitchReader) cachedNeighbors(ctx context.Context, base string) ([]model.Neighbor, error) {
	every := r.NeighborsEvery
	if every == 0 {
		every = 5 * time.Minute
	}
	r.mu.Lock()
	have, at := r.neighbors, r.neighborsAt
	r.mu.Unlock()
	if have != nil && r.now().Sub(at) < every {
		return have, nil
	}
	var l classicNeighbors
	if err := r.Client.get(ctx, "switch LLDP neighbours", base+"/neighbors", nil, &l); err != nil {
		return nil, err
	}
	out := []model.Neighbor{}
	for _, n := range l.Data {
		if n.Port == "" || n.ChassisID == "" {
			continue
		}
		m := model.Neighbor{Port: string(n.Port), ChassisID: string(n.ChassisID), PortID: string(n.RemotePort), Name: string(n.Name)}
		// LLDP-MIB LldpChassisIdSubtype 4 is macAddress
		if n.ChassisIDType != nil && *n.ChassisIDType == 4 {
			m.ChassisIDSubtype = "macAddress"
			if mac, ok := model.NormalizeMAC(m.ChassisID); ok {
				m.ChassisID = mac
			}
		}
		if n.IP != "" {
			m.MgmtIPs = []string{string(n.IP)}
		}
		out = append(out, m)
	}
	r.mu.Lock()
	r.neighbors, r.neighborsAt = out, r.now()
	r.mu.Unlock()
	return out, nil
}

var _ connector.SwitchReader = (*SwitchReader)(nil)
