package bridge

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/render"
)

const swID, hvID = "02:00:00:00:00:01", "02:00:00:00:00:02"

func macsOf(rows any) []string {
	var out []string
	list, _ := rows.([]map[string]any)
	for _, r := range list {
		out = append(out, r["mac"].(string))
	}
	return out
}

func hvPorts(n int) []HypervisorPort {
	var p []HypervisorPort
	for i := 1; i <= n; i++ {
		p = append(p, HypervisorPort{Idx: i, Name: "Port " + string(rune('0'+i))})
	}
	return p
}

func guest(n string) string { return "02:00:00:00:01:" + n }

func testMap() *render.PortMap {
	return &render.PortMap{Ports: []render.PortMapEntry{
		{Native: "1/1/6", Idx: 6}, {Native: "1/1/7", Idx: 7}, {Native: "1/1/25", Idx: 25}, {Native: "1/1/26", Idx: 26},
	}}
}

// swRows is what render gives the switch persona: access ports carry the MAC
// table of the snapshot.
func swRows(snap model.SwitchSnapshot) []map[string]any {
	rows := []map[string]any{
		{"port_idx": 6, "up": true, "speed": 1000, "mac_table": []map[string]any{}},
		{"port_idx": 7, "up": true, "speed": 2500, "full_duplex": true, "mac_table": []map[string]any{}},
		{"port_idx": 25, "up": true, "speed": 25000, "mac_table": []map[string]any{}},
		{"port_idx": 26, "up": true, "speed": 25000, "mac_table": []map[string]any{}},
	}
	for _, m := range snap.MACs {
		for _, e := range testMap().Ports {
			if e.Native == m.Port {
				r := rowOf(rows, e.Idx)
				r["mac_table"] = append(r["mac_table"].([]map[string]any), map[string]any{"mac": m.MAC, "vlan": m.VLAN, "static": m.Static})
			}
		}
	}
	return rows
}

func onPort7(macs ...string) model.SwitchSnapshot {
	s := model.SwitchSnapshot{MACsKnown: true, MACs: []model.MACEntry{{Port: "1/1/6", MAC: "02:00:00:00:09:09", VLAN: 1}}}
	for i, m := range macs {
		s.MACs = append(s.MACs, model.MACEntry{Port: "1/1/7", MAC: m, VLAN: 30 - 10*(i%2)})
	}
	return s
}

func total(tel []map[string]any) (n int) {
	for _, r := range tel {
		n += len(macsOf(r["mac_table"]))
	}
	return n
}

func TestHypervisorTakesWhatTheSwitchLearnedOnItsPort(t *testing.T) {
	var said []string
	link := &Downlink{SwitchMAC: swID, MAC: hvID, Native: "1/1/7", OnChange: func(s string) { said = append(said, s) }}
	h := &Hypervisor{Link: link, Name: "pve1", IP: "203.0.113.9", Ports: hvPorts(5), Uplink: 5}
	now := time.Unix(1_700_000_000, 0)

	// Before the switch has reported: unknown, not down, and no uplink claimed.
	tel := h.Telemetry(now)
	if _, has := rowOf(tel.Ports, 1)["up"]; has || len(tel.LLDP) != 0 || tel.Extra != nil {
		t.Fatalf("nothing is known yet: %+v", tel)
	}

	snap := onPort7(guest("0b"), guest("0a"))
	snap.MACs = append(snap.MACs, model.MACEntry{Port: "1/1/7", MAC: guest("0a"), VLAN: 5}) // one MAC in two VLANs
	rows := swRows(snap)
	link.take(rows, snap, testMap())
	// The switch port now holds the persona only; other ports are untouched.
	if got := rowOf(rows, 7)["mac_table"].([]map[string]any); len(got) != 1 || got[0]["mac"] != hvID || got[0]["vlan"] != 5 {
		t.Fatalf("switch port 7: %v", got)
	}
	if got := macsOf(rowOf(rows, 6)["mac_table"]); !reflect.DeepEqual(got, []string{"02:00:00:00:09:09"}) {
		t.Fatalf("switch port 6: %v", got)
	}
	tel = h.Telemetry(now)
	p1, p2, up := rowOf(tel.Ports, 1), rowOf(tel.Ports, 2), rowOf(tel.Ports, 5)
	if !reflect.DeepEqual(macsOf(p1["mac_table"]), []string{guest("0a")}) || !reflect.DeepEqual(macsOf(p2["mac_table"]), []string{guest("0b")}) {
		t.Fatalf("one MAC per port, in MAC order, a MAC in two VLANs once: %v %v", p1, p2)
	}
	if p1["mac_table"].([]map[string]any)[0]["vlan"] != 5 || p1["speed"] != 2500 || p1["up"] != true {
		t.Fatalf("the entry is carried as learned, on the switch port's observed link: %v", p1)
	}
	if up["is_uplink"] != true || up["up"] != true || up["mac_table"] != nil || p1["is_uplink"] != false {
		t.Fatalf("uplink port: %v", up)
	}
	if rowOf(tel.Ports, 3)["up"] != false {
		t.Fatal("a port with no MAC is down")
	}
	l := tel.LLDP[0]
	if l["chassis_id"] != swID || l["port_id"] != "Port 7" || l["local_port_idx"] != 5 || l["local_port_name"] != "Port 5" {
		t.Fatalf("lldp row: %v", l)
	}
	eth := tel.Extra["if_table"].([]map[string]any)
	if len(eth) != 1 || eth[0]["mac"] != hvID || eth[0]["ip"] != "203.0.113.9" || tel.IP != "203.0.113.9" || tel.Hostname != "pve1" {
		t.Fatalf("if_table: %v", eth)
	}
	if s := tel.System; s == nil || s.CPUPct != nil || s.MemPct != nil || s.UptimeSec != nil {
		t.Fatal("a persona with no device reports no health")
	}
	if len(said) != 1 || !strings.Contains(said[0], "attached to switch persona port 7 with 2") {
		t.Fatalf("status: %v", said)
	}

	// Ageing: a MAC the switch no longer lists is not reported, and comes back
	// on the port it had; meanwhile a new MAC does not take that port.
	step := func(d time.Duration, macs ...string) []map[string]any {
		now = now.Add(d)
		s := onPort7(macs...)
		link.take(swRows(s), s, testMap())
		return h.Telemetry(now).Ports
	}
	ports := step(time.Minute, guest("0b"), guest("01"))
	if total(ports) != 2 || len(macsOf(rowOf(ports, 1)["mac_table"])) != 0 || rowOf(ports, 1)["up"] != false {
		t.Fatalf("an aged-out MAC is not reported, and its port is not given away: %v", ports)
	}
	if got := macsOf(rowOf(ports, 3)["mac_table"]); !reflect.DeepEqual(got, []string{guest("01")}) {
		t.Fatalf("the new MAC takes a port nobody holds: %v", ports)
	}
	ports = step(time.Minute, guest("0b"), guest("01"), guest("0a"))
	if got := macsOf(rowOf(ports, 1)["mac_table"]); !reflect.DeepEqual(got, []string{guest("0a")}) || !reflect.DeepEqual(macsOf(rowOf(ports, 2)["mac_table"]), []string{guest("0b")}) {
		t.Fatalf("a returning MAC must be where it was: %v", ports)
	}
	// With no port left, the port of the MAC absent longest is taken.
	ports = step(time.Minute, guest("0b"), guest("01"), guest("02")) // 0a absent, holds port 1; 02 takes port 4
	ports = step(time.Minute, guest("0b"), guest("02"), guest("03")) // 01 absent too; 03 takes 0a's port 1
	if got := macsOf(rowOf(ports, 1)["mac_table"]); !reflect.DeepEqual(got, []string{guest("03")}) || total(ports) != 3 {
		t.Fatalf("the longest-absent MAC's port is reused: %v", ports)
	}
	// After the hold a place is forgotten.
	ports = step(HypervisorHold+time.Minute, guest("04"))
	if got := macsOf(rowOf(ports, 1)["mac_table"]); !reflect.DeepEqual(got, []string{guest("04")}) {
		t.Fatalf("places are forgotten after the hold: %v", ports)
	}

	// More MACs than ports: the rest share the last port, none is dropped.
	ports = step(time.Minute, guest("04"), guest("11"), guest("12"), guest("13"), guest("14"), guest("15"))
	if total(ports) != 6 || len(macsOf(rowOf(ports, 4)["mac_table"])) != 3 || rowOf(ports, 5)["mac_table"] != nil {
		t.Fatalf("six MACs on four ports, none on the uplink: %v", ports)
	}
}

// The home case: the hypervisor is on a link aggregation group. Its MACs are
// in no port's table; the edge names one member port.
func TestHypervisorOnAnAggregate(t *testing.T) {
	agg := func(macs ...string) model.SwitchSnapshot {
		s := model.SwitchSnapshot{MACsKnown: true, AggregateMACsKnown: true,
			Aggregates: []model.Aggregate{{Name: "lag1", Members: []string{"1/1/25", "1/1/26"}}}}
		for _, m := range macs {
			s.Aggregates[0].MACs = append(s.Aggregates[0].MACs, model.MACEntry{Port: "lag1", MAC: m, VLAN: 20})
		}
		return s
	}
	link := &Downlink{SwitchMAC: swID, MAC: hvID, Native: "lag1"}
	h := &Hypervisor{Link: link, IP: "203.0.113.9", Ports: hvPorts(5), Uplink: 5}
	edge := func(rows []map[string]any, snap model.SwitchSnapshot) string {
		link.take(rows, snap, testMap())
		tel := h.Telemetry(time.Unix(1_700_000_000, 0))
		if len(tel.LLDP) == 0 {
			return ""
		}
		return tel.LLDP[0]["port_id"].(string)
	}

	snap := agg(guest("01"), guest("02"))
	rows := swRows(snap)
	if got := edge(rows, snap); got != "Port 25" {
		t.Fatalf("the lowest member that is up: %q", got)
	}
	if got := macsOf(rowOf(rows, 25)["mac_table"]); !reflect.DeepEqual(got, []string{hvID}) || len(macsOf(rowOf(rows, 26)["mac_table"])) != 0 {
		t.Fatalf("only the named member holds the persona: %v", rows)
	}
	if tel := h.Telemetry(time.Unix(1_700_000_000, 0)); total(tel.Ports) != 2 || rowOf(tel.Ports, 1)["speed"] != 25000 {
		t.Fatalf("the aggregate's MACs are below the persona: %v", tel.Ports)
	}

	// The named member goes down: the edge moves to the other, and stays
	// there when the first returns (no flapping back).
	rows = swRows(snap)
	rowOf(rows, 25)["up"] = false
	if got := edge(rows, snap); got != "Port 26" {
		t.Fatalf("the member that is up: %q", got)
	}
	if got := edge(swRows(snap), snap); got != "Port 26" {
		t.Fatalf("the edge stays on a member that is still up: %q", got)
	}

	// The switch says which member is forwarding: that one is named, not the
	// lower one that merely has link; and the edge follows a failover.
	act := agg(guest("01"))
	act.Aggregates[0].ActiveMembers = []string{"1/1/26"}
	fresh := &Downlink{SwitchMAC: swID, MAC: hvID, Native: "lag1"}
	fh := &Hypervisor{Link: fresh, IP: "203.0.113.9", Ports: hvPorts(5), Uplink: 5}
	named := func(s model.SwitchSnapshot) any {
		fresh.take(swRows(s), s, testMap())
		return fh.Telemetry(time.Unix(1_700_000_000, 0)).LLDP[0]["port_id"]
	}
	if got := named(act); got != "Port 26" {
		t.Fatalf("the forwarding member: %v", got)
	}
	act.Aggregates[0].ActiveMembers = []string{"1/1/25"}
	if got := named(act); got != "Port 25" {
		t.Fatalf("after a failover: %v", got)
	}
	act.Aggregates[0].ActiveMembers = []string{"1/1/99"} // names no port of the persona: ignored
	if got := named(act); got != "Port 25" {
		t.Fatalf("fallback to a linked member: %v", got)
	}

	// A member flagged as an uplink is never named (lab, 2026-12-11: such an
	// edge took the switch persona's own uplink away from the gateway). With
	// one member flagged the other is used; with both, nothing is claimed.
	rows = swRows(snap)
	rowOf(rows, 26)["is_uplink"] = true
	delete(rowOf(rows, 26), "mac_table")
	if got := edge(rows, snap); got != "Port 25" {
		t.Fatalf("the member that is not an uplink: %q", got)
	}
	var said string
	link.OnChange = func(s string) { said = s }
	rows = swRows(snap)
	for _, i := range []int{25, 26} {
		r := rowOf(rows, i)
		r["is_uplink"] = true
		delete(r, "mac_table")
	}
	if got := edge(rows, snap); got != "" || total(h.Telemetry(time.Time{}).Ports) != 0 || !strings.Contains(said, "uplink_ports") {
		t.Fatalf("no edge to an uplink port (edge %q, status %q)", got, said)
	}
	if _, has := rowOf(rows, 26)["mac_table"]; has {
		t.Fatal("an uplink row never gains a MAC table")
	}
	link.OnChange = nil

	// What is not known is not shown.
	for name, mut := range map[string]func(s *model.SwitchSnapshot, rows []map[string]any){
		"aggregate MACs not read": func(s *model.SwitchSnapshot, _ []map[string]any) { s.AggregateMACsKnown = false },
		"no such aggregate":       func(s *model.SwitchSnapshot, _ []map[string]any) { s.Aggregates[0].Name = "lag2" },
		"members not read":        func(s *model.SwitchSnapshot, _ []map[string]any) { s.Aggregates[0].Members = nil },
		"no member up": func(_ *model.SwitchSnapshot, rows []map[string]any) {
			rowOf(rows, 25)["up"], rowOf(rows, 26)["up"] = false, false
		},
		"nothing learned": func(s *model.SwitchSnapshot, _ []map[string]any) { s.Aggregates[0].MACs = nil },
	} {
		s := agg(guest("01"))
		rows := swRows(s)
		mut(&s, rows)
		if got := edge(rows, s); got != "" || total(h.Telemetry(time.Time{}).Ports) != 0 {
			t.Errorf("%s: nothing may be claimed (edge %q)", name, got)
		}
		for _, i := range []int{25, 26} {
			if len(macsOf(rowOf(rows, i)["mac_table"])) != 0 {
				t.Errorf("%s: the switch rows must be left alone", name)
			}
		}
	}
}

// What cannot be moved is left exactly as the switch rendered it, and the
// persona then claims no uplink and no client.
func TestHypervisorLeavesWhatItCannotPlace(t *testing.T) {
	cases := map[string]struct {
		mut   func(s *model.SwitchSnapshot, row map[string]any)
		known bool
	}{
		"uplink":          {func(_ *model.SwitchSnapshot, r map[string]any) { r["is_uplink"] = true }, false},
		"table not read":  {func(s *model.SwitchSnapshot, _ map[string]any) { s.MACsKnown = false }, false},
		"state unknown":   {func(_ *model.SwitchSnapshot, r map[string]any) { delete(r, "up") }, false},
		"down":            {func(_ *model.SwitchSnapshot, r map[string]any) { r["up"] = false }, true},
		"nothing learned": {func(s *model.SwitchSnapshot, _ map[string]any) { s.MACs = s.MACs[:1] }, true},
	}
	for name, tc := range cases {
		link := &Downlink{SwitchMAC: swID, MAC: hvID, Native: "1/1/7"}
		h := &Hypervisor{Link: link, IP: "203.0.113.9", Ports: hvPorts(5), Uplink: 5}
		first := onPort7(guest("09"))
		link.take(swRows(first), first, testMap()) // a state to be replaced
		snap := onPort7(guest("01"))
		rows := swRows(snap)
		tc.mut(&snap, rowOf(rows, 7))
		before := map[string]any{}
		for k, v := range rowOf(rows, 7) {
			before[k] = v
		}
		link.take(rows, snap, testMap())
		if !reflect.DeepEqual(rowOf(rows, 7), before) {
			t.Errorf("%s: the switch row was changed: %v", name, rowOf(rows, 7))
		}
		tel := h.Telemetry(time.Time{})
		if len(tel.LLDP) != 0 || tel.Extra != nil || total(tel.Ports) != 0 {
			t.Errorf("%s: no uplink and no client may be claimed", name)
		}
		for _, r := range tel.Ports {
			if _, has := r["up"]; has != tc.known {
				t.Errorf("%s: port state known=%v: %v", name, tc.known, r)
			}
		}
	}
}

// A stale switch makes the hypervisor persona unknown too, through the bridge.
func TestSwitchBridgeFeedsAndClearsTheDownlink(t *testing.T) {
	link := &Downlink{SwitchMAC: swID, MAC: hvID, Native: "1/1/7"}
	link.set(downlinkState{known: true, port: 7, clients: []map[string]any{{"mac": guest("01")}}}, "")
	s := &Switch{Snapshot: func() model.SwitchSnapshot { return model.SwitchSnapshot{} }, Map: testMap(), MaxAge: time.Minute, Downlinks: []*Downlink{link}}
	s.Telemetry(time.Now())
	if st := link.get(); st.known || len(st.clients) != 0 {
		t.Fatalf("a stale switch knows nothing about the hypervisor's port: %+v", st)
	}
}

// With the host's MAC configured, the host is the node: not a client below,
// and declared as the persona's second interface once the switch lists it.
func TestHypervisorHostIsTheNode(t *testing.T) {
	host := guest("aa")
	link := &Downlink{SwitchMAC: swID, MAC: hvID, Native: "1/1/7", HostMAC: host}
	h := &Hypervisor{Link: link, IP: "203.0.113.9", Ports: hvPorts(5), Uplink: 5}
	now := time.Unix(1_700_000_000, 0)
	ifaces := func(macs ...string) []string {
		s := onPort7(macs...)
		rows := swRows(s)
		link.take(rows, s, testMap())
		if got := macsOf(rowOf(rows, 7)["mac_table"]); len(macs) > 0 && !reflect.DeepEqual(got, []string{hvID}) {
			t.Fatalf("switch port 7 holds the persona only: %v", got)
		}
		tel := h.Telemetry(now)
		for _, r := range tel.Ports {
			for _, m := range macsOf(r["mac_table"]) {
				if m == host {
					t.Fatal("the host must not be a client below the persona")
				}
			}
		}
		if tel.Extra == nil {
			return nil
		}
		return macsOf(tel.Extra["if_table"])
	}
	// Not declared before the switch has listed it there: a mistyped address
	// must not be attached to the persona.
	if got := ifaces(guest("01")); !reflect.DeepEqual(got, []string{hvID}) {
		t.Fatalf("not yet seen: %v", got)
	}
	if got := ifaces(guest("01"), host); !reflect.DeepEqual(got, []string{hvID, host}) {
		t.Fatalf("seen: %v", got)
	}
	if n := total(h.Telemetry(now).Ports); n != 1 {
		t.Fatalf("one guest below, the host not among them: %d", n)
	}
	// The switch forgets a quiet host: still declared, no flapping.
	if got := ifaces(guest("01")); !reflect.DeepEqual(got, []string{hvID, host}) {
		t.Fatalf("kept once seen: %v", got)
	}
	// Only the host is learned there: the edge is still made, with nothing below.
	if got := ifaces(host); !reflect.DeepEqual(got, []string{hvID, host}) || len(h.Telemetry(now).LLDP) != 1 || total(h.Telemetry(now).Ports) != 0 {
		t.Fatalf("host alone: %v", got)
	}
	// Not attached: nothing is declared at all.
	if got := ifaces(); got != nil {
		t.Fatalf("not attached: %v", got)
	}
}

// One port cannot hold the access point persona and a hypervisor persona.
func TestHypervisorNeverAttachesWhereTheAccessPointIs(t *testing.T) {
	const ap = "02:00:00:00:00:03"
	var said string
	link := &Downlink{SwitchMAC: swID, MAC: hvID, Native: "1/1/7", APMAC: ap, OnChange: func(s string) { said = s }}
	h := &Hypervisor{Link: link, IP: "203.0.113.9", Ports: hvPorts(5), Uplink: 5}
	// the switch persona shows the access point persona on port 7 (render has
	// already replaced the real access point's MAC with the persona's)
	snap := onPort7(ap, guest("01"))
	rows := swRows(snap)
	before := macsOf(rowOf(rows, 7)["mac_table"])
	link.take(rows, snap, testMap())
	tel := h.Telemetry(time.Unix(1_700_000_000, 0))
	if len(tel.LLDP) != 0 || tel.Extra != nil || total(tel.Ports) != 0 || !strings.Contains(said, "access point persona") {
		t.Fatalf("must not attach (status %q): %+v", said, tel)
	}
	if got := macsOf(rowOf(rows, 7)["mac_table"]); !reflect.DeepEqual(got, before) {
		t.Fatalf("the switch row must be left alone: %v", got)
	}
	// the access point is elsewhere: attached as usual
	snap = onPort7(guest("01"))
	link.take(swRows(snap), snap, testMap())
	if tel := h.Telemetry(time.Unix(1_700_000_000, 0)); len(tel.LLDP) != 1 {
		t.Fatal("attached when the access point is not on the port")
	}
}

// The opt-in row: the switch persona names the hypervisor persona on the port
// it is attached to, only while attached, and never without the option.
func TestSyntheticLLDPRowIsOptIn(t *testing.T) {
	snap := onPort7(guest("01"))
	snap.ObservedAt = time.Now()
	for _, on := range []bool{false, true} {
		link := &Downlink{SwitchMAC: swID, MAC: hvID, Native: "1/1/7", SyntheticLLDP: on, UplinkPort: 48}
		link.take(swRows(snap), snap, testMap())
		row := link.lldpRow()
		if !on {
			if row != nil {
				t.Fatal("no row without the option")
			}
			continue
		}
		if row == nil || row["chassis_id"] != hvID || row["port_id"] != "Port 48" || row["local_port_idx"] != 7 || row["local_port_name"] != "Port 7" {
			t.Fatalf("row: %v", row)
		}
		down := onPort7()
		link.take(swRows(down), down, testMap())
		if link.lldpRow() != nil {
			t.Fatal("no row while not attached")
		}
	}
	// on a cage port of the 28-port persona the controller's own name is used
	agg := model.SwitchSnapshot{MACsKnown: true, AggregateMACsKnown: true, Aggregates: []model.Aggregate{{Name: "lag1", Members: []string{"1/1/26"}, MACs: []model.MACEntry{{Port: "lag1", MAC: guest("01"), VLAN: 1}}}}}
	link := &Downlink{MAC: hvID, Native: "lag1", SyntheticLLDP: true, UplinkPort: 48}
	link.take(swRows(agg), agg, testMap())
	if row := link.lldpRow(); row == nil || row["local_port_name"] != "QSFP28 2" {
		t.Fatalf("cage port name: %v", row)
	}
}

// The log says once why the port number will not appear, without naming a MAC.
func TestHypervisorLLDPHintInTheLog(t *testing.T) {
	host, other := guest("aa"), "02:00:00:00:07:07"
	run := func(hostMAC, chassis, port string, known bool) string {
		var said []string
		link := &Downlink{SwitchMAC: swID, MAC: hvID, Native: "1/1/7", HostMAC: hostMAC, OnChange: func(s string) { said = append(said, s) }}
		snap := onPort7(guest("01"), host)
		snap.NeighborsKnown = known
		if chassis != "" {
			snap.Neighbors = []model.Neighbor{{Port: port, ChassisID: chassis}}
		}
		for i := 0; i < 3; i++ { // the same state three times is said once
			link.take(swRows(snap), snap, testMap())
		}
		if len(said) != 1 {
			t.Fatalf("said %d times: %v", len(said), said)
		}
		if strings.Contains(said[0], other) || strings.Contains(said[0], host) {
			t.Fatalf("the log line names an address: %s", said[0])
		}
		return said[0]
	}
	if got := run(host, other, "1/1/7", true); !strings.Contains(got, "is not host_mac") || !strings.Contains(got, "lldpd: -C") || !strings.Contains(got, "not the bond itself") {
		t.Fatalf("another chassis id: %s", got)
	}
	if got := run("", other, "1/1/7", true); !strings.Contains(got, "only if host_mac is set") {
		t.Fatalf("no host_mac: %s", got)
	}
	for name, got := range map[string]string{
		"matching chassis":    run(host, strings.ToUpper(host), "1/1/7", true),
		"no neighbour":        run(host, "", "", true),
		"another port":        run(host, other, "1/1/6", true),
		"neighbours not read": run(host, other, "1/1/7", false),
	} {
		if strings.Contains(got, "LLDP") {
			t.Errorf("%s: no hint wanted: %s", name, got)
		}
	}
	// on an aggregate the members count
	link := &Downlink{MAC: hvID, Native: "lag1", HostMAC: host}
	snap := model.SwitchSnapshot{NeighborsKnown: true, Aggregates: []model.Aggregate{{Name: "lag1", Members: []string{"1/1/25", "1/1/26"}}}, Neighbors: []model.Neighbor{{Port: "1/1/26", ChassisID: other}}}
	if !strings.Contains(link.lldpNote(snap), "is not host_mac") {
		t.Fatal("a neighbour on a member port counts")
	}
}

// A hypervisor on a real UniFi device's port (docs/36 section 8): only listed
// MACs the switch has behind its uplink are shown, the persona names that
// device's port, and the switch persona's rows are left alone.
func TestHypervisorBelowAnUpstreamDevice(t *testing.T) {
	const gw, host = "02:00:00:00:0f:01", "02:00:00:00:01:aa"
	pm := &render.PortMap{Ports: []render.PortMapEntry{{Native: "1/1/6", Idx: 6}, {Native: "1/1/25", Idx: 25, Uplink: true}}}
	rows := func() []map[string]any {
		return []map[string]any{
			{"port_idx": 6, "up": true, "is_uplink": false, "mac_table": []map[string]any{{"mac": guest("03")}}},
			{"port_idx": 25, "up": true, "is_uplink": true, "speed": 1000},
		}
	}
	snap := model.SwitchSnapshot{MACsKnown: true, MACs: []model.MACEntry{
		{Port: "1/1/25", MAC: guest("01"), VLAN: 1}, {Port: "1/1/25", MAC: guest("02"), VLAN: 1},
		{Port: "1/1/25", MAC: "02:00:00:00:09:09", VLAN: 1}, // behind the uplink, not listed
		{Port: "1/1/6", MAC: guest("03"), VLAN: 1},          // listed, but on an access port of the switch
		{Port: "1/1/25", MAC: host, VLAN: 1},
	}}
	var said []string
	d := &Downlink{SwitchMAC: swID, MAC: hvID, UpstreamMAC: gw, UpstreamPort: 4, HostMAC: host,
		Guests:   map[string]bool{guest("01"): true, guest("02"): true, guest("03"): true, guest("04"): true},
		OnChange: func(s string) { said = append(said, s) }}
	h := &Hypervisor{Link: d, Name: "pve1", IP: "192.0.2.9", Ports: hvPorts(5), Uplink: 5}
	r := rows()
	before := reflect.ValueOf(r).Len()
	d.take(r, snap, pm)
	if !reflect.DeepEqual(r, rows()) || before != len(r) {
		t.Fatalf("the switch persona's rows must not change: %v", r)
	}
	tel := h.Telemetry(time.Unix(1000, 0))
	if got := append(macsOf(tel.Ports[0]["mac_table"]), macsOf(tel.Ports[1]["mac_table"])...); !reflect.DeepEqual(got, []string{guest("01"), guest("02")}) || total(tel.Ports) != 2 {
		t.Fatalf("below the persona: %v (%d in all)", got, total(tel.Ports))
	}
	if l := tel.LLDP[0]; len(tel.LLDP) != 1 || l["chassis_id"] != gw || l["port_id"] != "Port 4" || l["local_port_idx"] != 5 {
		t.Fatalf("lldp_table: %v", tel.LLDP)
	}
	ift := tel.Extra["if_table"].([]map[string]any)
	if len(ift) != 2 || ift[0]["mac"] != hvID || ift[1]["mac"] != host {
		t.Fatalf("if_table: %v", ift)
	}
	if _, has := ift[0]["speed"]; has {
		t.Fatal("the upstream port's speed was not observed and must not be reported")
	}
	if len(said) != 1 || !strings.Contains(said[0], "attached below port 4") || !strings.Contains(said[0], "2 of 4") || strings.Contains(said[0], "02:") {
		t.Fatalf("status: %v", said)
	}
	// Nothing listed is behind the uplink: no edge, nothing below, never invented.
	d.take(rows(), model.SwitchSnapshot{MACsKnown: true, MACs: []model.MACEntry{{Port: "1/1/25", MAC: "02:00:00:00:09:09"}}}, pm)
	if tel := h.Telemetry(time.Unix(1060, 0)); len(tel.LLDP) != 0 || total(tel.Ports) != 0 || !strings.Contains(said[len(said)-1], "none of the listed") {
		t.Fatalf("with no listed address seen: lldp %v, %d clients, %v", tel.LLDP, total(tel.Ports), said)
	}
	// Unknown is not absent.
	d.take(rows(), model.SwitchSnapshot{}, pm)
	if tel := h.Telemetry(time.Unix(1120, 0)); tel.Ports[0]["up"] != nil || !strings.Contains(said[len(said)-1], "unknown") {
		t.Fatalf("with no MAC table read: %v %v", tel.Ports[0], said)
	}
}

// The speed of an aggregate (issue #5, the maintainer's 2x25G host shown as
// 25G): what forwards is the sum over the members the switch reports as
// forwarding, what is installed is the sum over every member with link, and
// neither is one member's rate unless that is all that is known. The switch
// persona's own ports keep their negotiated rates.
func TestHypervisorAggregateSpeed(t *testing.T) {
	for name, tc := range map[string]struct {
		active       []string
		down         int
		speed, max   any
		port1, wants string
	}{
		"both forward":            {[]string{"1/1/25", "1/1/26"}, 0, 50000, 50000, "", "2 of 2 member link(s) with link are forwarding: 50000 of 50000 Mbit/s"},
		"active-backup":           {[]string{"1/1/26"}, 0, 25000, 50000, "", "1 of 2 member link(s) with link are forwarding: 25000 of 50000 Mbit/s"},
		"one member lost":         {[]string{"1/1/26"}, 25, 25000, 25000, "", "1 of 1 member link(s) with link are forwarding: 25000 of 25000 Mbit/s"},
		"forwarding not reported": {nil, 0, 25000, 50000, "", "does not say which of the 2 member link(s) with link forward"},
	} {
		snap := model.SwitchSnapshot{MACsKnown: true, AggregateMACsKnown: true, Aggregates: []model.Aggregate{{
			Name: "lag1", Members: []string{"1/1/25", "1/1/26"}, ActiveMembers: tc.active,
			MACs: []model.MACEntry{{Port: "lag1", MAC: guest("01"), VLAN: 1}},
		}}}
		rows := swRows(snap)
		if tc.down != 0 {
			r := rowOf(rows, tc.down)
			r["up"] = false
			delete(r, "speed")
		}
		var said string
		d := &Downlink{SwitchMAC: swID, MAC: hvID, Native: "lag1", OnChange: func(s string) { said = s }}
		h := &Hypervisor{Link: d, IP: "203.0.113.9", Ports: hvPorts(5), Uplink: 5}
		d.take(rows, snap, testMap())
		tel := h.Telemetry(time.Unix(1_700_000_000, 0))
		eth0 := tel.Extra["if_table"].([]map[string]any)[0]
		if up := rowOf(tel.Ports, 5); up["speed"] != tc.speed || eth0["speed"] != tc.speed || eth0["max_speed"] != tc.max || rowOf(tel.Ports, 1)["speed"] != tc.speed {
			t.Errorf("%s: uplink port %v, eth0 %v of %v, client port %v; want %v of %v", name, up["speed"], eth0["speed"], eth0["max_speed"], rowOf(tel.Ports, 1)["speed"], tc.speed, tc.max)
		}
		if !strings.Contains(said, tc.wants) {
			t.Errorf("%s: status %q", name, said)
		}
		for _, i := range []int{25, 26} {
			if r := rowOf(rows, i); i != tc.down && r["speed"] != 25000 {
				t.Errorf("%s: the switch persona's port %d must keep its own rate: %v", name, i, r["speed"])
			}
		}
	}
	// A member whose speed was not read: no sum is claimed.
	snap := model.SwitchSnapshot{MACsKnown: true, AggregateMACsKnown: true, Aggregates: []model.Aggregate{{
		Name: "lag1", Members: []string{"1/1/25", "1/1/26"}, ActiveMembers: []string{"1/1/25", "1/1/26"},
		MACs: []model.MACEntry{{Port: "lag1", MAC: guest("01"), VLAN: 1}},
	}}}
	rows := swRows(snap)
	delete(rowOf(rows, 26), "speed")
	d := &Downlink{SwitchMAC: swID, MAC: hvID, Native: "lag1"}
	h := &Hypervisor{Link: d, IP: "203.0.113.9", Ports: hvPorts(5), Uplink: 5}
	d.take(rows, snap, testMap())
	if eth0 := h.Telemetry(time.Unix(1_700_000_000, 0)).Extra["if_table"].([]map[string]any)[0]; eth0["speed"] != 25000 || eth0["max_speed"] != 25000 {
		t.Errorf("with one speed unread only the named member's rate is known: %v of %v", eth0["speed"], eth0["max_speed"])
	}
	// A single port is its own rate, with no capacity beside it.
	p := onPort7(guest("01"))
	d = &Downlink{SwitchMAC: swID, MAC: hvID, Native: "1/1/7"}
	h = &Hypervisor{Link: d, IP: "203.0.113.9", Ports: hvPorts(5), Uplink: 5}
	d.take(swRows(p), p, testMap())
	if eth0 := h.Telemetry(time.Unix(1_700_000_000, 0)).Extra["if_table"].([]map[string]any)[0]; eth0["speed"] != 2500 || eth0["max_speed"] != 2500 {
		t.Errorf("a port: %v of %v", eth0["speed"], eth0["max_speed"])
	}
}
