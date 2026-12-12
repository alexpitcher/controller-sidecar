package central

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// The switch stream (docs/39): `switch-events`, whose every event is a
// StreamSwitchMessage (switch_state 1, interface_state 2, lldp_state 3,
// vlan_state 4, vsx_state 5, device_stats 6, interface_stats 7, stack_state
// 8). Field numbers: HPE's SW Monitoring .proto (docs/SOURCES.md 78).
//
// NOT VERIFIED: nothing here has met Central, and the lab's workspace has no
// switch. Used: the switch's state and statistics, an interface's state and
// its counters. Not used: LLDP (the event has no chassis id), VLANs, VSX,
// stacks; those stay as REST gave them.

// The switch event types the reader asks for.
var switchEventTypes = []string{"switch.state", "switch-interface.state", "switch.stats", "switch-interface.stats"}

// SPEED_TYPE_* in Mb/s; AUTO (1) and unspecified name no speed.
var switchSpeeds = map[uint64]int64{2: 10, 3: 100, 4: 1000, 5: 10000, 6: 25000, 7: 40000, 8: 50000, 9: 100000, 10: 2500, 11: 5000}

type swPortSt struct {
	oper, admin, speed, duplex uint64 // Status: 1 up, 2 down; Duplex: 1 half, 2 full
	stateAt                    time.Time
	deleted                    bool

	txBytes, rxBytes, inErr, outErr, inDisc, outDisc, inPkts, outPkts int64
	have                                                              map[int]bool // which counters were present
	power                                                             int
	hasPower                                                          bool
	statAt                                                            time.Time
}

// maxStreamPorts bounds what is kept for one switch (a stack of ten 48-port
// members with uplinks is under it).
const maxStreamPorts = 1024

// switchStream is what a switch reader has learned from the stream about its
// one switch. Events about any other device are not kept.
type switchStream struct {
	serial string
	now    func() time.Time

	mu        sync.Mutex
	name      string
	status    uint64
	uptimeMs  int64
	hasUptime bool
	devAt     time.Time
	cpu, mem  int
	hasCPU    bool
	hasMem    bool
	poeAvail  int
	hasPoE    bool
	sysAt     time.Time
	ports     map[string]*swPortSt // by interface name
	fields    map[string]int
	gaps      map[string][]time.Duration
	lastOf    map[string]time.Time
	outOfDate int
}

func newSwitchStream(serial string, now func() time.Time) *switchStream {
	return &switchStream{serial: serial, now: now, ports: map[string]*swPortSt{}, fields: map[string]int{}, gaps: map[string][]time.Duration{}, lastOf: map[string]time.Time{}}
}

func (s *switchStream) note(kind string) {
	now := s.now()
	if last, ok := s.lastOf[kind]; ok && len(s.gaps[kind]) < 512 {
		s.gaps[kind] = append(s.gaps[kind], now.Sub(last))
	}
	s.lastOf[kind] = now
}

func (s *switchStream) port(name string) *swPortSt {
	p := s.ports[name]
	if p == nil && len(s.ports) < maxStreamPorts {
		p = &swPortSt{have: map[int]bool{}}
		s.ports[name] = p
	}
	return p
}

// apply takes one event; it reports whether the event concerned this switch.
func (s *switchStream) apply(ev event) bool {
	if !strings.HasPrefix(ev.typ, evPrefixSwitch+"switch") {
		return false
	}
	var which int
	var body []byte
	pbEach(ev.data, func(f pbField) bool {
		if f.Type == 2 && f.Num >= 1 && f.Num <= 8 {
			which, body = f.Num, f.Data
		}
		return true
	})
	serialField := 4 // the state messages
	if which == 6 || which == 7 {
		serialField = 3 // the statistics messages
	}
	serial, _ := pbString(body, serialField)
	if which == 0 || !strings.EqualFold(serial, s.serial) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	at := ev.at
	switch which {
	case 1: // Switch: operation 1, timestamp 2, uptime_in_millis 6, device_name 7, status 12
		kind := "switch.state"
		s.note(kind)
		var name string
		var status uint64
		var up int64
		hasUp := false
		pbEach(body, func(f pbField) bool {
			switch f.Num {
			case 2:
				if t := pbTimestamp(f.Data); !t.IsZero() {
					at = t
				}
			case 6:
				up, hasUp = int64(f.Val), true
				s.fields[kind+".uptime_in_millis"]++
			case 7:
				name = f.str()
				s.fields[kind+".device_name"]++
			case 12:
				status = f.Val
				s.fields[kind+".status"]++
			}
			return true
		})
		if at.Before(s.devAt) {
			s.outOfDate++
			return true
		}
		s.devAt, s.status = at, status
		if name != "" {
			s.name = name
		}
		s.uptimeMs, s.hasUptime = up, hasUp
	case 2: // Interface: operation 1, timestamp 2, name 6, duplex 10, oper_status 17, admin_status 18, speed 19
		kind := "switch-interface.state"
		s.note(kind)
		var p swPortSt
		var name string
		var op uint64
		pbEach(body, func(f pbField) bool {
			switch f.Num {
			case 1:
				op = f.Val
			case 2:
				if t := pbTimestamp(f.Data); !t.IsZero() {
					at = t
				}
			case 6:
				name = f.str()
			case 10:
				p.duplex = f.Val
				s.fields[kind+".duplex"]++
			case 17:
				p.oper = f.Val
				s.fields[kind+".oper_status"]++
			case 18:
				p.admin = f.Val
				s.fields[kind+".admin_status"]++
			case 19:
				p.speed = f.Val
				s.fields[kind+".speed"]++
			}
			return true
		})
		cur := s.port(name)
		if name == "" || cur == nil {
			return true
		}
		if at.Before(cur.stateAt) {
			s.outOfDate++
			return true
		}
		// this .proto's EventOperation: ADD 1, DELETE 2, UPDATE 3 (not the access point page's order)
		cur.oper, cur.admin, cur.speed, cur.duplex, cur.stateAt, cur.deleted = p.oper, p.admin, p.speed, p.duplex, at, op == 2
	case 6: // DeviceStats: timestamp 1, cpu_utilization 5, mem_utilization 8, poe_available 15
		kind := "switch.stats"
		s.note(kind)
		cpu, mem, poe := -1, -1, -1
		pbEach(body, func(f pbField) bool {
			switch f.Num {
			case 1:
				if t := pbTimestamp(f.Data); !t.IsZero() {
					at = t
				}
			case 5:
				cpu = int(f.Val)
				s.fields[kind+".cpu_utilization"]++
			case 8:
				mem = int(f.Val)
				s.fields[kind+".mem_utilization"]++
			case 14:
				s.fields[kind+".poe_consumption"]++
			case 15:
				poe = int(f.Val)
				s.fields[kind+".poe_available"]++
			}
			return true
		})
		if at.Before(s.sysAt) {
			s.outOfDate++
			return true
		}
		s.sysAt = at
		s.cpu, s.hasCPU, s.mem, s.hasMem, s.poeAvail, s.hasPoE = cpu, cpu >= 0, mem, mem >= 0, poe, poe >= 0
	case 7: // InterfaceStats: timestamp 1, tx_bytes 6, rx_bytes 7, in_errors 8, out_errors 9, in_discards 10, out_discards 11, in_packets 12, out_packets 13, port_name 31, power_consumption 33
		kind := "switch-interface.stats"
		s.note(kind)
		p := swPortSt{have: map[int]bool{}}
		var name string
		pbEach(body, func(f pbField) bool {
			switch f.Num {
			case 1:
				if t := pbTimestamp(f.Data); !t.IsZero() {
					at = t
				}
			case 6, 7, 8, 9, 10, 11, 12, 13:
				p.have[f.Num] = true
				*map[int]*int64{6: &p.txBytes, 7: &p.rxBytes, 8: &p.inErr, 9: &p.outErr, 10: &p.inDisc, 11: &p.outDisc, 12: &p.inPkts, 13: &p.outPkts}[f.Num] = int64(f.Val)
			case 31:
				name = f.str()
			case 33:
				p.power, p.hasPower = int(f.Val), true
				s.fields[kind+".power_consumption"]++
			}
			return true
		})
		for num, field := range map[int]string{6: "tx_bytes", 7: "rx_bytes", 8: "in_errors", 9: "out_errors", 10: "in_discards", 11: "out_discards", 12: "in_packets", 13: "out_packets"} {
			if p.have[num] {
				s.fields[kind+"."+field]++
			}
		}
		if name == "" {
			s.fields[kind+".(no port_name)"]++
			return true
		}
		cur := s.port(name)
		if cur == nil {
			return true
		}
		if at.Before(cur.statAt) {
			s.outOfDate++
			return true
		}
		cur.txBytes, cur.rxBytes, cur.inErr, cur.outErr, cur.inDisc, cur.outDisc, cur.inPkts, cur.outPkts = p.txBytes, p.rxBytes, p.inErr, p.outErr, p.inDisc, p.outDisc, p.inPkts, p.outPkts
		cur.have, cur.power, cur.hasPower, cur.statAt = p.have, p.power, p.hasPower, at
	default:
		s.note("other")
	}
	return true
}

// overlay puts what the stream said after baseAt onto a copy of the REST
// read. Only ports of the layout are touched; nothing is invented.
func (s *switchStream) overlay(snap *model.SwitchSnapshot, baseAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.devAt.After(baseAt) {
		if s.name != "" {
			snap.Hostname = s.name
		}
		if s.status == 1 || s.status == 2 {
			snap.Connected = model.Some(s.status == 1)
		}
		if s.hasUptime && s.uptimeMs >= 0 {
			// the uptime at the event, carried forward to now
			snap.UptimeSec = model.Some(s.uptimeMs/1000 + int64(s.now().Sub(s.devAt).Seconds()))
		}
	}
	if s.sysAt.After(baseAt) {
		if s.hasCPU && s.cpu <= 100 {
			snap.CPUPct = model.Some(float64(s.cpu))
		}
		if s.hasMem && s.mem <= 100 {
			snap.MemPct = model.Some(float64(s.mem))
		}
		if s.hasPoE && s.poeAvail > 0 {
			snap.PoEBudgetW = model.Some(float64(s.poeAvail))
		}
	}
	for i := range snap.Ports {
		p := &snap.Ports[i]
		st := s.ports[p.NativeID]
		if st == nil {
			continue
		}
		if st.stateAt.After(baseAt) && !st.deleted {
			if st.admin == 1 || st.admin == 2 {
				p.AdminUp = model.Some(st.admin == 1)
			}
			if st.oper == 1 || st.oper == 2 {
				p.LinkUp = model.Some(st.oper == 1)
				p.SpeedMbps, p.FullDuplex = model.None[int64](), model.None[bool]()
				// "negotiated/configured port speed": on a link that is up both are the link's speed
				if mbps, ok := switchSpeeds[st.speed]; ok && st.oper == 1 {
					p.SpeedMbps = model.Some(mbps)
				}
				if st.oper == 1 && (st.duplex == 1 || st.duplex == 2) {
					p.FullDuplex = model.Some(st.duplex == 2)
				}
			}
		}
		// REST gives no counters at all: the stream's are used whenever it has them
		for num, dst := range map[int]*model.Optional[int64]{6: &p.TxBytes, 7: &p.RxBytes, 8: &p.RxErrors, 9: &p.TxErrors, 10: &p.RxDropped, 11: &p.TxDropped, 12: &p.RxPackets, 13: &p.TxPackets} {
			if st.have[num] {
				*dst = model.Some(map[int]int64{6: st.txBytes, 7: st.rxBytes, 8: st.inErr, 9: st.outErr, 10: st.inDisc, 11: st.outDisc, 12: st.inPkts, 13: st.outPkts}[num])
			}
		}
		if st.hasPower && st.statAt.After(baseAt) && p.PoE != nil { // only a port REST says has PoE
			p.PoE.DrawnWatts = model.Some(float64(st.power))
		}
	}
}

func (s *switchStream) probeLines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := noteLines(s.lastOf, s.gaps, s.fields)
	return append(out, fmt.Sprintf("held now: %d interface(s); %d event(s) older than what was held were dropped", len(s.ports), s.outOfDate))
}

// ---- the reader's side ----

// Streaming reports whether this reader takes its telemetry from the stream.
func (r *SwitchReader) Streaming() bool { return r.Stream && r.Client != nil && r.Client.api == APINew }

// SetRESTEvery sets how often REST is read in streaming mode.
func (r *SwitchReader) SetRESTEvery(d time.Duration) {
	r.fetching.Lock()
	r.RESTEvery = d
	r.fetching.Unlock()
}

// StreamConnected reports whether the reader's stream is connected now.
func (r *SwitchReader) StreamConnected() bool {
	r.mu.Lock()
	f := r.feed
	r.mu.Unlock()
	return f != nil && f.isConnected()
}

func (r *SwitchReader) startStream() *switchStream {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.st == nil {
		r.st = newSwitchStream(r.Serial, r.now)
		r.feed = r.Client.subscribe(StreamSwitch, switchEventTypes, evPrefixSwitch, r.st)
	}
	return r.st
}

// fetchStreaming is Fetch in streaming mode: the REST read (rest) at start
// and every RESTEvery, the stream laid over it in between.
func (r *SwitchReader) fetchStreaming(ctx context.Context, rest func(context.Context) (model.SwitchSnapshot, error)) (model.SwitchSnapshot, error) {
	st := r.startStream()
	r.fetching.Lock()
	defer r.fetching.Unlock()
	every := r.RESTEvery
	if every <= 0 {
		every = 30 * time.Minute
	}
	now := r.now()
	if !r.hasBase || now.Sub(r.baseAt) >= every {
		snap, err := rest(ctx)
		switch {
		case err == nil:
			r.rest, r.baseAt, r.hasBase, r.baseErr = snap, now, true, ""
		case !r.hasBase || ctx.Err() != nil:
			return model.SwitchSnapshot{}, err
		default:
			if msg := err.Error(); msg != r.baseErr {
				r.baseErr = msg
				log.Printf("central: the REST reconcile failed (%v); the stream continues", err)
			}
		}
	}
	snap := r.rest
	snap.Ports = make([]model.Port, len(r.rest.Ports))
	for i, p := range r.rest.Ports {
		if p.PoE != nil {
			poe := *p.PoE
			p.PoE = &poe
		}
		snap.Ports[i] = p
	}
	st.overlay(&snap, r.baseAt.Add(-streamSkew))
	snap.Provenance = "HPE Aruba Networking Central (new): streaming API over a REST read"
	snap.ObservedAt = r.baseAt
	r.mu.Lock()
	f := r.feed
	r.mu.Unlock()
	if f != nil && f.isConnected() {
		snap.ObservedAt = now // a quiet stream means nothing changed
	}
	return snap, nil
}

// ProbeStream listens to the switch stream for d and describes what arrived;
// no value, and no REST request (connector.StreamProber).
func (r *SwitchReader) ProbeStream(ctx context.Context, d time.Duration) []string {
	if err := r.ready(ctx); err != nil {
		return []string{"failed: " + err.Error()}
	}
	if r.Client.api != APINew {
		return []string{"streaming is built for new Central only (docs/39)"}
	}
	st := r.startStream()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
	r.mu.Lock()
	f := r.feed
	r.mu.Unlock()
	out := append(feedLines(f), "this switch:")
	for _, l := range st.probeLines() {
		out = append(out, "  "+l)
	}
	return out
}
