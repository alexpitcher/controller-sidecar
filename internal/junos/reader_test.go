package junos

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/junos/junostest"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// Every test here runs against junostest, a fake built from documentation
// (docs/38): they prove the connector against the documented shapes, not
// against a device.

func clientFor(t *testing.T, f *junostest.Fake) *Client {
	t.Helper()
	c, err := NewClient(Options{Address: f.Addr(), Username: junostest.User, Password: junostest.Password, HostKeySHA256: f.HostKey(), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(context.Background()) })
	return c
}

func readerFor(t *testing.T, f *junostest.Fake) *Reader { return NewReader(clientFor(t, f)) }

func fetch(t *testing.T, r *Reader) (connector.Identity, model.SwitchSnapshot) {
	t.Helper()
	ctx := context.Background()
	id, err := r.Identify(ctx)
	if err != nil {
		t.Fatalf("Identify: %v", err)
	}
	snap, err := r.Fetch(ctx)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	return id, snap
}

func port(t *testing.T, snap model.SwitchSnapshot, name string) model.Port {
	t.Helper()
	for _, p := range snap.Ports {
		if p.NativeID == name {
			return p
		}
	}
	t.Fatalf("no port %s in the snapshot", name)
	return model.Port{}
}

func TestReaderPassesTheConnectorSuite(t *testing.T) {
	for name, set := range map[string]func(*junostest.State){
		"ELS":              func(*junostest.State) {},
		"older software":   func(s *junostest.State) { s.ELS, s.OldLLDP = false, true },
		"virtual switch":   virtualSwitch,
		"nothing optional": func(s *junostest.State) { refuseEverythingOptional(s) },
	} {
		t.Run(name, func(t *testing.T) {
			conformance.RunSwitch(t, func(t *testing.T) connector.SwitchReader {
				f := junostest.New(t)
				f.Set(set)
				return readerFor(t, f)
			})
		})
	}
}

// virtualSwitch makes the fake look like the vJunos-switch 24.4R2 read in the
// lab on 2026-12-11 (testdata/junos): an EX9214 chassis description, ge-
// ports that report the medium "Fiber" and 1000mbps with no duplex, a PoE
// request answered with a warning and no data, no transceiver.
func virtualSwitch(s *junostest.State) {
	s.Model = "EX9214"
	s.Ports = s.Ports[:10]
	for _, p := range s.Ports {
		p.PoE, p.Media, p.Speed, p.Duplex = nil, "Fiber", "1000mbps", ""
		p.LocalSpeed, p.PartnerSpeed = "", ""
	}
	for n := range s.Cfg.Ifaces {
		if strings.HasPrefix(n, "xe-") || n == "ae0" || n == "ge-0/0/22" || n == "ge-0/0/23" {
			delete(s.Cfg.Ifaces, n)
		}
	}
	s.MACs, s.Neighbors = s.MACs[:2], s.Neighbors[:1]
}

func refuseEverythingOptional(s *junostest.State) {
	// (the device still says what it is: without that it is refused, see
	// TestADeviceThatIsNotASwitchIsRefused)
	for _, n := range []string{"get-route-engine-information", "get-lldp-local-info", "get-vlan-information", "get-poe-interface-information",
		"get-chassis-inventory", "get-ethernet-switching-table-information", "get-lldp-neighbors-information", "get-virtual-chassis-information"} {
		s.Refuse[n] = "permission denied"
	}
}

func TestIdentifyReadsLayoutPartNumberAndPoE(t *testing.T) {
	f := junostest.New(t)
	id, err := readerFor(t, f).Identify(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(id.Layout) != 28 || id.Layout[0].NativeID != "ge-0/0/0" || id.Layout[23].NativeID != "ge-0/0/23" || id.Layout[24].NativeID != "xe-0/1/0" || id.Layout[27].NativeID != "xe-0/1/3" {
		t.Fatalf("layout: %+v", id.Layout)
	}
	for i, p := range id.Layout {
		want, mbps := model.KindAccess, int64(1000)
		if i >= 24 {
			want, mbps = model.KindUplink, 10000
		}
		if p.Kind != want || p.CapableMbps != mbps {
			t.Errorf("%s: kind %s, capable %d", p.NativeID, p.Kind, p.CapableMbps)
		}
	}
	if id.SKU != "EX2300-24P" || id.PoE == nil || !*id.PoE {
		t.Fatalf("SKU %q PoE %v", id.SKU, id.PoE)
	}
}

func TestLayoutOrderIsNumericAndMediumDecidesTheKind(t *testing.T) {
	f := junostest.New(t)
	f.Set(func(s *junostest.State) {
		// listed out of order, with a fibre port on PIC 0 and two-digit numbers
		s.Ports = []*junostest.Port{{Name: "ge-0/0/10", Media: "Copper"}, {Name: "ge-0/0/2", Media: "Copper"}, {Name: "ge-0/0/3", Media: "Fiber"}, {Name: "et-0/2/0"}, {Name: "mge-0/0/1", Media: "Copper"}}
	})
	id, err := readerFor(t, f).Identify(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range id.Layout {
		got = append(got, p.NativeID+":"+string(p.Kind))
	}
	want := []string{"mge-0/0/1:access", "ge-0/0/2:access", "ge-0/0/3:uplink", "ge-0/0/10:access", "et-0/2/0:uplink"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("layout %v, want %v", got, want)
	}
}

func TestFetchReadsPortsFieldByField(t *testing.T) {
	f := junostest.New(t)
	_, snap := fetch(t, readerFor(t, f))
	if snap.Source != "junos-live" || snap.Hostname != junostest.Hostname || snap.ChassisMAC != "02:00:00:00:10:00" {
		t.Fatalf("source %q host %q chassis %q", snap.Source, snap.Hostname, snap.ChassisMAC)
	}
	if v, ok := snap.UptimeSec.Get(); !ok || v != 86400 {
		t.Errorf("uptime %v %v", v, ok)
	}
	if v, ok := snap.CPUPct.Get(); !ok || v != 7 {
		t.Errorf("cpu %v %v", v, ok)
	}
	if v, ok := snap.MemPct.Get(); !ok || v != 41 {
		t.Errorf("mem %v %v", v, ok)
	}
	if v, ok := snap.PoEBudgetW.Get(); !ok || v != 370 {
		t.Errorf("PoE budget %v %v", v, ok)
	}

	p := port(t, snap, "ge-0/0/0")
	if a, _ := p.AdminUp.Get(); !a {
		t.Error("ge-0/0/0 admin")
	}
	if l, _ := p.LinkUp.Get(); !l {
		t.Error("ge-0/0/0 link")
	}
	// "Auto" is not a speed: the negotiated one is read
	if v, ok := p.SpeedMbps.Get(); !ok || v != 1000 {
		t.Errorf("speed %v %v", v, ok)
	}
	if d, ok := p.FullDuplex.Get(); !ok || !d {
		t.Errorf("duplex %v %v", d, ok)
	}
	if a, ok := p.Autoneg.Get(); !ok || !a {
		t.Error("autoneg")
	}
	if p.Description != "synthetic-ap" {
		t.Errorf("description %q", p.Description)
	}
	for name, got := range map[string]model.Optional[int64]{"rx": p.RxBytes, "tx": p.TxBytes, "rxp": p.RxPackets, "txp": p.TxPackets} {
		want := map[string]int64{"rx": 1000000, "tx": 2000000, "rxp": 10000, "txp": 20000}[name]
		if v, ok := got.Get(); !ok || v != want {
			t.Errorf("%s = %v %v, want %d", name, v, ok, want)
		}
	}
	// bits per second on the device, bytes per second in the model
	if v, ok := p.RxBps.Get(); !ok || v != 1000 {
		t.Errorf("rx rate %v %v", v, ok)
	}
	if v, ok := p.TxBps.Get(); !ok || v != 2000 {
		t.Errorf("tx rate %v %v", v, ok)
	}
	if p.PoE == nil {
		t.Fatal("no PoE on ge-0/0/0")
	}
	if st, _ := p.PoE.Status.Get(); st != "delivering" {
		t.Errorf("PoE status %q", st)
	}
	if w, _ := p.PoE.DrawnWatts.Get(); w != 5.3 {
		t.Errorf("PoE drawn %v", w)
	}
	if w, _ := p.PoE.AllocatedWatts.Get(); w != 30 {
		t.Errorf("PoE limit %v", w)
	}
	if c, ok := p.PoE.Class.Get(); !ok || c != 4 {
		t.Errorf("PoE class %v %v", c, ok)
	}
	if p.VLANMode != "access" || p.NativeVLAN != 1 || p.TrunkVLANs != nil {
		t.Errorf("VLAN %q %d %v", p.VLANMode, p.NativeVLAN, p.TrunkVLANs)
	}

	p = port(t, snap, "ge-0/0/1")
	if e, _ := p.RxErrors.Get(); e != 3 {
		t.Errorf("rx errors %d", e)
	}
	if d, _ := p.TxDropped.Get(); d != 7 {
		t.Errorf("tx drops %d", d)
	}
	if p.NativeVLAN != 20 {
		t.Errorf("ge-0/0/1 VLAN %d", p.NativeVLAN)
	}

	// a port that is down: no speed, no duplex, and searching is not a class
	p = port(t, snap, "ge-0/0/2")
	if l, ok := p.LinkUp.Get(); !ok || l {
		t.Error("ge-0/0/2 should be down")
	}
	if p.SpeedMbps.Known() || p.FullDuplex.Known() {
		t.Error("a down port has no speed or duplex")
	}
	if st, _ := p.PoE.Status.Get(); st != "searching" || p.PoE.Class.Known() {
		t.Errorf("PoE of a port with no device: %q, class known %v", st, p.PoE.Class.Known())
	}

	p = port(t, snap, "ge-0/0/5")
	if a, ok := p.AdminUp.Get(); !ok || a {
		t.Error("ge-0/0/5 is disabled")
	}
	if st, _ := port(t, snap, "ge-0/0/6").PoE.Status.Get(); st != "disabled" {
		t.Errorf("ge-0/0/6 PoE %q", st)
	}

	p = port(t, snap, "xe-0/1/0")
	if v, _ := p.SpeedMbps.Get(); v != 10000 {
		t.Errorf("xe speed %d", v)
	}
	if p.PoE != nil {
		t.Error("a cage has no PoE")
	}
	if p.VLANMode != "native-untagged" || p.NativeVLAN != 1 || !reflect.DeepEqual(p.TrunkVLANs, []int{20, 30}) {
		t.Errorf("trunk %q %d %v", p.VLANMode, p.NativeVLAN, p.TrunkVLANs)
	}
	if p.SFPPart != "740-000000" || p.SFPSerial != "SYNTHETICXCVR1" {
		t.Errorf("transceiver %q %q", p.SFPPart, p.SFPSerial)
	}
	for name, got := range map[string]model.Optional[float64]{"temp": p.SFPTempC, "volt": p.SFPVolt, "bias": p.SFPCurrentMA, "tx": p.SFPTxDBm, "rx": p.SFPRxDBm} {
		want := map[string]float64{"temp": 45, "volt": 3.315, "bias": 44.298, "tx": -1.35, "rx": -3.42}[name]
		if v, ok := got.Get(); !ok || v != want {
			t.Errorf("optics %s = %v %v, want %v", name, v, ok, want)
		}
	}
	if q := port(t, snap, "xe-0/1/1"); q.SFPSerial != "" || q.SFPTempC.Known() {
		t.Error("an empty cage has no transceiver")
	}
}

func TestAggregatesMembersActiveMembersAndTheirMACs(t *testing.T) {
	f := junostest.New(t)
	_, snap := fetch(t, readerFor(t, f))
	if len(snap.Aggregates) != 1 {
		t.Fatalf("aggregates: %+v", snap.Aggregates)
	}
	a := snap.Aggregates[0]
	if a.Name != "ae0" || !reflect.DeepEqual(a.Members, []string{"ge-0/0/22", "ge-0/0/23"}) || !reflect.DeepEqual(a.ActiveMembers, []string{"ge-0/0/22"}) {
		t.Fatalf("aggregate %+v", a)
	}
	if len(a.MACs) != 1 || a.MACs[0].MAC != "02:00:00:00:00:03" || a.MACs[0].Port != "ae0" || a.MACs[0].VLAN != 20 || !snap.AggregateMACsKnown {
		t.Fatalf("aggregate MACs %+v", a.MACs)
	}
	p := port(t, snap, "ge-0/0/22")
	if p.LAG != "ae0" || p.LACP != "active" {
		t.Errorf("member: LAG %q LACP %q", p.LAG, p.LACP)
	}
	// a member carries no VLAN of its own, and the aggregate's address is on no port
	if p.VLANMode != "" || p.NativeVLAN != 0 {
		t.Errorf("member VLAN %q %d", p.VLANMode, p.NativeVLAN)
	}
	for _, m := range snap.MACs {
		if m.MAC == "02:00:00:00:00:03" || m.MAC == "02:00:00:00:00:04" {
			t.Errorf("%s must not be on a physical port: %+v", m.MAC, m)
		}
	}

	// a static aggregate: the device says nothing about who forwards
	f.Set(func(s *junostest.State) { delete(s.LACP, "ae0") })
	_, snap = fetch(t, readerFor(t, f))
	if a := snap.Aggregates[0]; a.ActiveMembers != nil || port(t, snap, "ge-0/0/22").LACP != "" {
		t.Fatalf("static aggregate: active %v", a.ActiveMembers)
	}
}

func TestMACTableInEveryForm(t *testing.T) {
	want := []model.MACEntry{{Port: "ge-0/0/0", MAC: "02:00:00:00:00:01", VLAN: 1}, {Port: "ge-0/0/1", MAC: "02:00:00:00:00:02", VLAN: 20, Static: true}}
	for name, set := range map[string]func(*junostest.State){
		"ELS extensive": func(*junostest.State) {},
		"ELS brief":     func(s *junostest.State) { s.BriefMAC = true },
		"older":         func(s *junostest.State) { s.ELS, s.OldLLDP = false, true },
	} {
		t.Run(name, func(t *testing.T) {
			f := junostest.New(t)
			f.Set(set)
			_, snap := fetch(t, readerFor(t, f))
			if !snap.MACsKnown || !reflect.DeepEqual(snap.MACs, want) {
				t.Fatalf("MACs %+v", snap.MACs)
			}
		})
	}
}

func TestOlderSoftwareReadsVLANsAndNeighbours(t *testing.T) {
	f := junostest.New(t)
	f.Set(func(s *junostest.State) { s.ELS, s.OldLLDP = false, true })
	_, snap := fetch(t, readerFor(t, f))
	if p := port(t, snap, "xe-0/1/0"); p.VLANMode != "native-untagged" || !reflect.DeepEqual(p.TrunkVLANs, []int{20, 30}) {
		t.Errorf("trunk %q %v", p.VLANMode, p.TrunkVLANs)
	}
	if len(snap.Neighbors) != 2 || snap.Neighbors[0].Description != "a test access point" {
		t.Fatalf("neighbours %+v", snap.Neighbors)
	}
}

func TestNeighboursCarrySubtypesAndCapabilities(t *testing.T) {
	f := junostest.New(t)
	_, snap := fetch(t, readerFor(t, f))
	if !snap.NeighborsKnown || len(snap.Neighbors) != 2 {
		t.Fatalf("neighbours %+v", snap.Neighbors)
	}
	want := model.Neighbor{Port: "ge-0/0/0", ChassisID: "02:00:00:00:aa:01", PortID: "02:00:00:00:aa:01", Name: "synthetic-ap", Description: "a test access point",
		PortDescription: "eth0", MgmtIPs: []string{"192.0.2.21"}, ChassisIDSubtype: "macAddress", PortIDSubtype: "macAddress",
		CapsSupported: []string{"bridge", "wlanAccessPoint", "router"}, CapsEnabled: []string{"bridge", "wlanAccessPoint"}}
	if !reflect.DeepEqual(snap.Neighbors[0], want) {
		t.Errorf("neighbour\n got %+v\nwant %+v", snap.Neighbors[0], want)
	}
	if n := snap.Neighbors[1]; n.Port != "xe-0/1/0" || n.PortIDSubtype != "interfaceName" || n.PortID != "xe-0/0/47" {
		t.Errorf("second neighbour %+v", n)
	}

	// neither per-port request: the list's own fields are kept, nothing invented
	f.Set(func(s *junostest.State) {
		s.Refuse["get-lldp-interface-neighbors"], s.Refuse["get-lldp-interface-neighbors-information"] = "syntax error", "syntax error"
	})
	_, snap = fetch(t, readerFor(t, f))
	if n := snap.Neighbors[0]; n.Name != "synthetic-ap" || n.ChassisIDSubtype != "macAddress" || n.Description != "" || n.CapsSupported != nil || n.MgmtIPs != nil {
		t.Errorf("list-only neighbour %+v", n)
	}
}

func TestWhatTheDeviceRefusesStaysUnavailable(t *testing.T) {
	f := junostest.New(t)
	f.Set(refuseEverythingOptional)
	r := readerFor(t, f)
	id, snap := fetch(t, r)
	if id.SKU != "" || id.PoE != nil {
		t.Errorf("identity invented: SKU %q PoE %v", id.SKU, id.PoE)
	}
	if snap.UptimeSec.Known() || snap.CPUPct.Known() || snap.MemPct.Known() || snap.PoEBudgetW.Known() || snap.ChassisMAC != "" {
		t.Errorf("health invented: %+v", snap)
	}
	if snap.MACsKnown || snap.NeighborsKnown || snap.AggregateMACsKnown {
		t.Error("a table that was refused must be \"not read\", not empty")
	}
	p := port(t, snap, "ge-0/0/0")
	if p.PoE != nil || p.VLANMode != "" || p.NativeVLAN != 0 {
		t.Errorf("port invented: %+v", p)
	}
	if l, _ := p.LinkUp.Get(); !l {
		t.Error("the interface list itself is still read")
	}
	// a refusal is asked once, not on every poll
	before := len(f.Requests())
	if _, err := r.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, n := range f.Requests()[before:] {
		if n != "get-interface-information" && n != "get-lacp-interface-information" && n != "get-software-information" {
			t.Errorf("%s was asked again after it was refused", n)
		}
	}
}

func TestBriefVLANRowsLeaveMembershipUnknown(t *testing.T) {
	f := junostest.New(t)
	r := readerFor(t, f)
	ifs, err := r.interfaces(context.Background())
	if err != nil || len(ifs) == 0 {
		t.Fatal(err)
	}
	// the brief form has no tagged/untagged word: nothing is guessed from it
	reply, err := r.C.Get(context.Background(), "get-vlan-information")
	if err != nil {
		t.Fatal(err)
	}
	snap := model.SwitchSnapshot{Ports: []model.Port{{NativeID: "ge-0/0/0"}}}
	ids, notes := vlans(reply, &snap)
	if snap.Ports[0].VLANMode != "" || snap.Ports[0].NativeVLAN != 0 || len(notes) != 1 || ids["users"] != 20 {
		t.Fatalf("port %+v notes %v ids %v", snap.Ports[0], notes, ids)
	}
}

func TestVirtualChassisNeedsAMember(t *testing.T) {
	f := junostest.New(t)
	f.Set(func(s *junostest.State) {
		s.Members = []junostest.Member{{ID: 0, Status: "Prsnt", Model: "ex4300-48p", Role: "Master*"}, {ID: 1, Status: "Prsnt", Model: "ex4300-24t", Role: "Backup"}, {ID: 2, Status: "NotPrsnt", Model: "ex4300-24t"}}
		s.Ports = append(s.Ports, &junostest.Port{Name: "ge-1/0/0", Media: "Copper"}, &junostest.Port{Name: "ge-1/0/1", Media: "Copper"})
	})
	ctx := context.Background()
	if _, err := readerFor(t, f).Identify(ctx); !errors.Is(err, ErrVirtualChassis) || !strings.Contains(err.Error(), "[0 1]") {
		t.Fatalf("want a refusal naming the members, got %v", err)
	}
	r := readerFor(t, f)
	r.Member = "1"
	id, snap := fetch(t, r)
	if len(id.Layout) != 2 || id.Layout[0].NativeID != "ge-1/0/0" || id.SKU != "EX4300-24T" || len(snap.Ports) != 2 {
		t.Fatalf("member 1: %+v SKU %q", id.Layout, id.SKU)
	}
	// rows on the other member are left out
	if len(snap.MACs) != 0 || len(snap.Neighbors) != 0 || len(snap.Aggregates) != 0 {
		t.Errorf("member 1 shows another member's rows: %+v %+v", snap.MACs, snap.Neighbors)
	}
	for _, bad := range []string{"2", "7", "x", "-1"} {
		r := readerFor(t, f)
		r.Member = bad
		if _, err := r.Identify(ctx); err == nil {
			t.Errorf("member %q was accepted", bad)
		}
	}
	// one member present: shown without being asked for
	f.Set(func(s *junostest.State) { s.Members = s.Members[:1] })
	if id, err := readerFor(t, f).Identify(ctx); err != nil || len(id.Layout) != 28 || id.SKU != "EX4300-48P" {
		t.Fatalf("single member: %v %d %q", err, len(id.Layout), id.SKU)
	}
}

func TestAVirtualSwitchIsReadWithoutWhatItLacks(t *testing.T) {
	f := junostest.New(t)
	f.Set(virtualSwitch)
	id, snap := fetch(t, readerFor(t, f))
	// the PoE request is answered, with a warning and no port: that is "no PoE"
	if id.SKU != "EX9214" || id.PoE == nil || *id.PoE || len(id.Layout) != 10 {
		t.Fatalf("identity %+v", id)
	}
	// the switch says its ports are fibre: they are cages, as reported
	for _, p := range id.Layout {
		if p.Kind != model.KindUplink {
			t.Errorf("%s: %s", p.NativeID, p.Kind)
		}
	}
	p := port(t, snap, "ge-0/0/0")
	if v, _ := p.SpeedMbps.Get(); v != 1000 || p.PoE != nil || snap.PoEBudgetW.Known() || p.FullDuplex.Known() {
		t.Errorf("port %+v", p)
	}
	if len(snap.MACs) != 2 || len(snap.Neighbors) != 1 {
		t.Errorf("tables %d %d", len(snap.MACs), len(snap.Neighbors))
	}
}

// The replies a vJunos-switch 24.4R2.23 gave in the lab on 2026-12-11
// (testdata/junos, taken with "show ... | display xml"), replayed through the
// fake's transport and read by the reader. This is the first test here that
// rests on a device's own answers.
func TestRecordedVJunosSwitchIsReadAsItsConsoleShowedIt(t *testing.T) {
	f := junostest.New(t)
	f.Set(func(s *junostest.State) {
		s.Replies = junostest.LoadReplies(t, "../../testdata/junos/vjunos-switch-24.4R2")
	})
	r := readerFor(t, f)
	id, snap := fetch(t, r)
	var names []string
	for _, p := range id.Layout {
		if p.Kind != model.KindUplink || p.CapableMbps != 1000 {
			t.Errorf("%s: %s %d", p.NativeID, p.Kind, p.CapableMbps)
		}
		names = append(names, p.NativeID)
	}
	want := []string{"ge-0/0/0", "ge-0/0/1", "ge-0/0/2", "ge-0/0/3", "ge-0/0/4", "ge-0/0/5", "ge-0/0/6", "ge-0/0/7", "ge-0/0/8", "ge-0/0/9"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("layout %v (lc-, pfe-, pfh-, ae0, fxp0, em1, irb and the rest are not ports)", names)
	}
	if id.SKU != "EX9214" || id.PoE == nil || *id.PoE {
		t.Fatalf("SKU %q PoE %v", id.SKU, id.PoE)
	}
	if snap.Hostname != "sidecar-junos-1" || snap.ChassisMAC != "02:00:00:00:00:04" {
		t.Errorf("host %q chassis %q", snap.Hostname, snap.ChassisMAC)
	}
	if v, _ := snap.UptimeSec.Get(); v != 385 {
		t.Errorf("uptime %d", v)
	}
	if v, _ := snap.CPUPct.Get(); v != 22 { // 100 minus the 1 minute idle figure, 78
		t.Errorf("cpu %v", v)
	}
	if v, _ := snap.MemPct.Get(); v != 33 {
		t.Errorf("memory %v", v)
	}
	if snap.PoEBudgetW.Known() {
		t.Error("a PoE budget on a switch without PoE")
	}
	type row struct {
		admin, link bool
		speed       int64
		vlanMode    string
		native      int
		trunk       []int
		lag, lacp   string
	}
	for name, w := range map[string]row{
		"ge-0/0/0": {admin: true},
		"ge-0/0/1": {admin: true, link: true, speed: 1000, vlanMode: "access", native: 20},
		"ge-0/0/2": {admin: true, link: true, speed: 1000, vlanMode: "access", native: 20},
		"ge-0/0/3": {admin: true, link: true, speed: 1000, lag: "ae0", lacp: "active"},
		"ge-0/0/4": {admin: true, link: true, speed: 1000, lag: "ae0", lacp: "active"},
		"ge-0/0/5": {admin: true, link: true, speed: 1000, vlanMode: "native-untagged", native: 20, trunk: []int{30}},
		"ge-0/0/6": {admin: true, link: true, speed: 1000, vlanMode: "access", native: 30},
		"ge-0/0/7": {vlanMode: "access", native: 30},
		"ge-0/0/9": {admin: true},
	} {
		p := port(t, snap, name)
		a, aok := p.AdminUp.Get()
		l, lok := p.LinkUp.Get()
		sp, _ := p.SpeedMbps.Get()
		got := row{admin: a, link: l, speed: sp, vlanMode: p.VLANMode, native: p.NativeVLAN, trunk: p.TrunkVLANs, lag: p.LAG, lacp: p.LACP}
		if !aok || !lok || !reflect.DeepEqual(got, w) {
			t.Errorf("%s: got %+v, want %+v", name, got, w)
		}
		// the switch prints no duplex for these ports: none is claimed
		if p.FullDuplex.Known() || p.PoE != nil || p.SFPSerial != "" {
			t.Errorf("%s: duplex known %v, PoE %v, transceiver %q", name, p.FullDuplex.Known(), p.PoE, p.SFPSerial)
		}
	}
	p := port(t, snap, "ge-0/0/1")
	if p.Description != "host one" {
		t.Errorf("description %q", p.Description)
	}
	if rx, _ := p.RxBytes.Get(); rx != 35546 {
		t.Errorf("rx bytes %d", rx)
	}
	if tx, _ := p.TxBytes.Get(); tx != 37321 {
		t.Errorf("tx bytes %d", tx)
	}
	if v, _ := p.RxBps.Get(); v != 374 { // 2992 bit/s
		t.Errorf("rx rate %v", v)
	}
	if e, ok := p.RxErrors.Get(); !ok || e != 0 {
		t.Errorf("rx errors %v %v", e, ok)
	}
	if a, ok := p.Autoneg.Get(); !ok || !a {
		t.Error("autonegotiation")
	}
	if len(snap.Aggregates) != 1 {
		t.Fatalf("aggregates %+v", snap.Aggregates)
	}
	a := snap.Aggregates[0]
	if a.Name != "ae0" || !reflect.DeepEqual(a.Members, []string{"ge-0/0/3", "ge-0/0/4"}) || !reflect.DeepEqual(a.ActiveMembers, []string{"ge-0/0/4", "ge-0/0/3"}) {
		t.Errorf("aggregate %+v", a)
	}
	if len(a.MACs) != 1 || a.MACs[0] != (model.MACEntry{Port: "ae0", MAC: "02:00:00:00:00:0c", VLAN: 20}) {
		t.Errorf("aggregate MACs %+v", a.MACs)
	}
	wantMACs := []model.MACEntry{{Port: "ge-0/0/1", MAC: "02:00:00:00:00:13", VLAN: 20}, {Port: "ge-0/0/2", MAC: "02:00:00:00:00:14", VLAN: 20}, {Port: "ge-0/0/6", MAC: "02:00:00:00:00:15", VLAN: 30}}
	if !snap.MACsKnown || !reflect.DeepEqual(snap.MACs, wantMACs) {
		t.Errorf("MACs %+v", snap.MACs)
	}
	if !snap.NeighborsKnown || len(snap.Neighbors) != 1 {
		t.Fatalf("neighbours %+v", snap.Neighbors)
	}
	n := snap.Neighbors[0]
	if n.Port != "ge-0/0/5" || n.ChassisID != "02:00:00:00:00:16" || n.ChassisIDSubtype != "macAddress" || n.PortID != "525" || n.PortIDSubtype != "local" ||
		n.PortDescription != "ge-0/0/5" || n.Name != "sidecar-junos-2" || !strings.HasPrefix(n.Description, "Juniper Networks, Inc. ex9214 Ethernet Switch") ||
		!reflect.DeepEqual(n.CapsSupported, []string{"bridge", "router"}) || !reflect.DeepEqual(n.CapsEnabled, []string{"bridge", "router"}) {
		t.Errorf("neighbour %+v", n)
	}
	// its management address is a MAC ("802 MAC(6)"), not an IP: not reported as one
	if n.MgmtIPs != nil {
		t.Errorf("management addresses %v", n.MgmtIPs)
	}
	// the requests the reader sends are all ones the switch answered or refused cleanly
	for _, req := range f.Requests() {
		if !strings.HasPrefix(req, "get-") {
			t.Errorf("request %s", req)
		}
	}
}

func TestNoPortsIsRefused(t *testing.T) {
	f := junostest.New(t)
	f.Set(func(s *junostest.State) { s.Ports = nil })
	if _, err := readerFor(t, f).Identify(context.Background()); !errors.Is(err, ErrNoPorts) {
		t.Fatalf("got %v", err)
	}
}

func TestPortsThatVanishAreUnknownNotDown(t *testing.T) {
	f := junostest.New(t)
	r := readerFor(t, f)
	if _, err := r.Identify(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.Set(func(s *junostest.State) { s.Ports = s.Ports[:27] })
	snap, err := r.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p := port(t, snap, "xe-0/1/3"); p.LinkUp.Known() || p.AdminUp.Known() {
		t.Errorf("a missing port must be unknown: %+v", p)
	}
	f.Set(func(s *junostest.State) { s.Ports = s.Ports[:5] })
	if _, err := r.Fetch(context.Background()); !errors.Is(err, ErrPortNaming) {
		t.Fatalf("most ports missing: %v", err)
	}
}

func TestValueForms(t *testing.T) {
	for in, want := range map[string]int64{"1000mbps": 1000, "10Gbps": 10000, "2.5Gbps": 2500, "100mbps": 100, "1000 Mbps": 1000, "100Gbps": 100000} {
		if v, ok := mbps(in); !ok || v != want {
			t.Errorf("mbps(%q) = %d %v", in, v, ok)
		}
	}
	for _, in := range []string{"Auto", "Unspecified", "Unlimited", "", "0mbps", "fast"} {
		if _, ok := mbps(in); ok {
			t.Errorf("mbps(%q) must be unknown", in)
		}
	}
	if d, ok := duplexOf("Half-duplex").Get(); !ok || d {
		t.Error("half duplex")
	}
	if duplexOf("Auto").Known() {
		t.Error("Auto is not a duplex")
	}
	if got := lldpCaps("Bridge WLAN Access Point Router Station Only "); !reflect.DeepEqual(got, []string{"bridge", "wlanAccessPoint", "router", "stationOnly"}) {
		t.Errorf("caps %v", got)
	}
	for in, want := range map[string]bool{"ge-0/0/0": true, "xe-10/2/47": true, "mge-0/0/1": true, "et-0/1/0": true, "ae0": false, "me0": false, "fxp0": false, "vme": false,
		"irb": false, "ge-0/0/0.0": false, "em0": false, "lo0": false, "vcp-255/1/0": false, "ge-0/0": false, "ge-0/0/0 ": false} {
		if IsPort(in) != want {
			t.Errorf("IsPort(%q) != %v", in, want)
		}
	}
	// the dual-signature class has no single number; a single-signature one does
	e, _ := parseXML([]byte("<i><interface-status>ON</interface-status><interface-class>5/5</interface-class></i>"))
	if poeOf(e).Class.Known() {
		t.Error("5/5 is not one class")
	}
	e, _ = parseXML([]byte("<i><interface-status>ON</interface-status><interface-class>5/-</interface-class><interface-power>12.5W</interface-power></i>"))
	if c, ok := poeOf(e).Class.Get(); !ok || c != 5 {
		t.Error("5/- is class 5")
	}
	e, _ = parseXML([]byte("<i><interface-status>Overload</interface-status></i>"))
	if st, _ := poeOf(e).Status.Get(); st != "overload" {
		t.Errorf("an unknown status is kept verbatim: %q", st)
	}
}

func TestCPUIsTheOneMinuteFigureWhereTheDeviceGivesIt(t *testing.T) {
	f := junostest.New(t)
	_, snap := fetch(t, readerFor(t, f))
	if v, _ := snap.CPUPct.Get(); v != 7 { // 1 minute idle 93, although the 5 second idle is 40
		t.Fatalf("cpu %v", v)
	}
	f.Set(func(s *junostest.State) { s.NoCPUAverages = true })
	_, snap = fetch(t, readerFor(t, f))
	if v, _ := snap.CPUPct.Get(); v != 60 {
		t.Fatalf("cpu without the averages %v", v)
	}
}

func TestASwitchWithoutPoEIsAskedAboutItOnce(t *testing.T) {
	f := junostest.New(t)
	f.Set(virtualSwitch)
	r := readerFor(t, f)
	if _, err := r.Identify(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := r.Fetch(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	for _, req := range f.Requests() {
		if req == "get-poe-interface-information" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the PoE request was sent %d times", n)
	}
}

func TestMemoryFromEitherElement(t *testing.T) {
	re, _ := parseXML([]byte(`<r><route-engine><mastership-state>master</mastership-state><memory-system-total-util>22</memory-system-total-util><cpu-idle>47</cpu-idle></route-engine></r>`))
	var snap model.SwitchSnapshot
	routeEngine(re, &snap)
	if m, ok := snap.MemPct.Get(); !ok || m != 22 {
		t.Fatalf("memory %v %v", m, ok)
	}
	if c, _ := snap.CPUPct.Get(); c != 53 {
		t.Fatalf("cpu %v", c)
	}
}

// A firewall or a router is not shown as a switch unless the operator says so
// (a vSRX 26.2R1.7 was read as a three-port switch in the lab, 2026-12-11).
func TestADeviceThatIsNotASwitchIsRefused(t *testing.T) {
	ctx := context.Background()
	asVSRX := func(s *junostest.State) {
		s.Model, s.ProductModel, s.OSName = "VSRX", "vSRX", "junos-es"
		s.Ports = s.Ports[:3]
	}
	f := junostest.New(t)
	f.Set(asVSRX)
	_, err := readerFor(t, f).Identify(ctx)
	if !errors.Is(err, ErrNotASwitch) || !strings.Contains(err.Error(), `"vSRX"`) || !strings.Contains(err.Error(), `"junos-es"`) || !strings.Contains(err.Error(), "allow_non_switch") {
		t.Fatalf("got %v", err)
	}
	// nothing but the question was asked
	if got := f.Requests(); !reflect.DeepEqual(got, []string{"get-software-information"}) {
		t.Fatalf("requests %v", got)
	}
	// Fetch without Identify is refused the same way
	if _, err := readerFor(t, f).Fetch(ctx); !errors.Is(err, ErrNotASwitch) {
		t.Fatalf("Fetch: %v", err)
	}
	// allowed: read as before
	r := readerFor(t, f)
	r.AllowNonSwitch = true
	id, snap := fetch(t, r)
	if len(id.Layout) != 3 || len(snap.Ports) != 3 {
		t.Fatalf("allowed: %d ports", len(id.Layout))
	}
	for name, set := range map[string]func(*junostest.State){
		"a router":                     func(s *junostest.State) { s.ProductModel = "mx480" },
		"a firewall with an ex name":   func(s *junostest.State) { s.ProductModel, s.OSName = "ex-like", "junos-es" },
		"a device that does not say":   func(s *junostest.State) { s.Refuse["get-software-information"] = "permission denied" },
		"a device with an empty model": func(s *junostest.State) { s.ProductModel = " " },
	} {
		f := junostest.New(t)
		f.Set(set)
		if _, err := readerFor(t, f).Identify(ctx); !errors.Is(err, ErrNotASwitch) {
			t.Errorf("%s: %v", name, err)
		}
		r := readerFor(t, f)
		r.AllowNonSwitch = true
		if _, err := r.Identify(ctx); err != nil {
			t.Errorf("%s, allowed: %v", name, err)
		}
	}
	for model, want := range map[string]bool{"ex9214": true, "EX2300-24P": true, "ex4300-48p": true, "qfx5120-48y": true, "QFX10002": true, "vSRX": false, "srx320": false, "mx204": false, "acx7100": false, "": false} {
		if isSwitch(model, "junos") != want {
			t.Errorf("isSwitch(%q) != %v", model, want)
		}
	}
}
