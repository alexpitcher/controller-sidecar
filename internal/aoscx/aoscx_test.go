package aoscx

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func load(t *testing.T) RawObservation {
	t.Helper()
	b, err := os.ReadFile("../../testdata/aoscx/synthetic-24sr10.json")
	if err != nil {
		t.Fatal(err)
	}
	var r RawObservation
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestNormalizeLayoutAndStates(t *testing.T) {
	at := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	res := Normalize(load(t), Layout24SR10(), "fixture:synthetic-24sr10", "synthetic", at)
	ports := res.Snapshot.Ports
	if len(ports) != 28 {
		t.Fatalf("want 28 ports, got %d", len(ports))
	}
	byID := map[string]model.Port{}
	for _, p := range ports {
		byID[p.NativeID] = p
	}
	// native IDs, in layout order, never array-index derived
	if ports[0].NativeID != "1/1/1" || ports[27].NativeID != "1/1/28" {
		t.Fatalf("order wrong: %s .. %s", ports[0].NativeID, ports[27].NativeID)
	}

	p1 := byID["1/1/1"]
	if v, _ := p1.SpeedMbps.Get(); v != 10000 {
		t.Errorf("1/1/1 speed = %d", v)
	}
	if v, _ := p1.PoE.DrawnWatts.Get(); v != 23.1 {
		t.Errorf("1/1/1 drawn = %v", v)
	}
	if v, _ := p1.PoE.AllocatedWatts.Get(); v != 30.0 {
		t.Errorf("1/1/1 alloc = %v", v)
	}
	if v, _ := p1.PoE.Status.Get(); v != "delivering" {
		t.Errorf("1/1/1 poe status = %q", v)
	}
	if v, _ := byID["1/1/2"].SpeedMbps.Get(); v != 2500 {
		t.Errorf("1/1/2 speed = %d", v)
	}

	// no client: admin up, link down, speed unavailable (not 0)
	p3 := byID["1/1/3"]
	if up, ok := p3.LinkUp.Get(); !ok || up {
		t.Error("1/1/3 should be known link-down")
	}
	if p3.SpeedMbps.Known() {
		t.Error("link-down port must not carry a speed")
	}
	// disabled port
	if a, ok := byID["1/1/4"].AdminUp.Get(); !ok || a {
		t.Error("1/1/4 should be known admin-down")
	}
	if s, _ := byID["1/1/4"].PoE.Status.Get(); s != "disabled" {
		t.Errorf("1/1/4 poe status = %q", s)
	}
	// PoE denied
	if s, _ := byID["1/1/5"].PoE.Status.Get(); s != "denied" {
		t.Errorf("1/1/5 poe status = %q", s)
	}
	// partial PoE data: drawn known, status/allocated unavailable
	p6 := byID["1/1/6"].PoE
	if !p6.DrawnWatts.Known() || p6.Status.Known() || p6.AllocatedWatts.Known() {
		t.Error("1/1/6 partial PoE data must stay partial")
	}
	// ports without any PoE source have nil PoE, not 0 W
	if byID["1/1/7"].PoE != nil {
		t.Error("1/1/7 has no PoE data; must be nil")
	}

	// absent from observation: everything unavailable, NOT down
	for _, id := range []string{"1/1/23", "1/1/24"} {
		p := byID[id]
		if p.AdminUp.Known() || p.LinkUp.Known() || p.SpeedMbps.Known() {
			t.Errorf("%s absent from data must be all-unavailable: %+v", id, p)
		}
	}

	// uplinks keep REAL negotiated speed; no 100G invention
	if v, _ := byID["1/1/27"].SpeedMbps.Get(); v != 25000 {
		t.Errorf("1/1/27 speed = %d", v)
	}
	if byID["1/1/25"].Kind != model.KindUplink || byID["1/1/24"].Kind != model.KindAccess {
		t.Error("kinds wrong")
	}

	// out-of-layout interfaces are surfaced, not dropped
	if len(res.Unmapped) != 2 || res.Unmapped[0] != "2/1/1" || res.Unmapped[1] != "lag1" {
		t.Errorf("unmapped = %v", res.Unmapped)
	}
}

func TestUnknownStateStringStaysUnavailable(t *testing.T) {
	raw := RawObservation{Interfaces: map[string]Interface{"1/1/1": {AdminState: "weird", LinkState: ""}}}
	res := Normalize(raw, Layout24SR10()[:1], "t", "t", time.Now())
	p := res.Snapshot.Ports[0]
	if p.AdminUp.Known() || p.LinkUp.Known() {
		t.Fatal("unrecognised state strings must stay unavailable")
	}
}

func TestStaleSnapshot(t *testing.T) {
	at := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	s := Normalize(load(t), Layout24SR10(), "t", "t", at).Snapshot
	if !s.Fresh(at.Add(20*time.Second), time.Minute) {
		t.Error("should be fresh")
	}
	if s.Fresh(at.Add(5*time.Minute), time.Minute) {
		t.Error("should be stale")
	}
	s.Health = model.SourceUnreachable
	if s.Fresh(at, time.Minute) {
		t.Error("unreachable source is never fresh")
	}
}

// model_Port aliases model.Port so test helpers read naturally.
type model_Port = model.Port

// the read-only commission (real FL.10.18.1002): an unplugged port that is not shut down
// reports admin_state "down" with admin null; only a configured shutdown has
// admin "down". The former must not read as administratively disabled.
func TestAdminStateDownAloneIsUnknownNotDisabled(t *testing.T) {
	down, up := "down", "up"
	cases := []struct {
		name string
		in   Interface
		want string // "up", "down" or "unknown"
	}{
		{"unplugged, not shut down", Interface{AdminState: "down", LinkState: "down"}, "unknown"},
		{"configured shutdown", Interface{AdminState: "down", Admin: &down}, "down"},
		{"shutdown via user_config", Interface{AdminState: "down", UserConfig: &struct {
			Admin *string `json:"admin"`
		}{Admin: &down}}, "down"},
		{"explicit admin up", Interface{AdminState: "down", Admin: &up}, "up"},
		{"admin_state up proves enabled", Interface{AdminState: "up"}, "up"},
		{"nothing reported", Interface{}, "unknown"},
	}
	for _, c := range cases {
		got := "unknown"
		if v, ok := adminUp(c.in).Get(); ok {
			got = map[bool]string{true: "up", false: "down"}[v]
		}
		if got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestNormalizeCarriesPacketErrorAndDropCounters(t *testing.T) {
	var in Interface
	if err := json.Unmarshal([]byte(`{"name":"1/1/1","type":"system","link_state":"up","statistics":{"rx_bytes":1,"tx_bytes":2,"rx_packets":10,"tx_packets":20,"rx_errors":0,"tx_dropped":3}}`), &in); err != nil {
		t.Fatal(err)
	}
	res := Normalize(RawObservation{Interfaces: map[string]Interface{"1/1/1": in}}, []PortSpec{{NativeID: "1/1/1", Kind: model.KindAccess}}, "t", "t", time.Now())
	p := res.Snapshot.Ports[0]
	if v, _ := p.RxPackets.Get(); v != 10 {
		t.Errorf("%v", p.RxPackets)
	}
	if v, ok := p.RxErrors.Get(); !ok || v != 0 {
		t.Errorf("a reported zero is a known zero: %v %v", v, ok)
	}
	if v, _ := p.TxDropped.Get(); v != 3 {
		t.Errorf("%v", p.TxDropped)
	}
	if p.TxErrors.Known() || p.RxDropped.Known() {
		t.Error("keys the switch did not send stay unavailable")
	}
}

func TestDeriveLayoutFromDevice(t *testing.T) {
	mk := func(max string) Interface {
		in := Interface{Type: "system"}
		in.HWIntfInfo = &struct {
			MaxSpeed  flexString `json:"max_speed"`
			Speeds    flexString `json:"speeds"`
			Connector flexString `json:"connector"`
		}{MaxSpeed: flexString(max)}
		return in
	}
	ifs := map[string]Interface{
		"1/1/2": mk("5000"), "1/1/1": mk("5000"), "1/1/3": mk("50000"),
		"2/1/1": mk("5000"), "lag1": {Type: "lag"}, "vlan1": {Type: "vlan"},
	}
	l := DeriveLayout(ifs)
	if len(l) != 3 || l[0].NativeID != "1/1/1" || l[2].NativeID != "1/1/3" ||
		l[1].Kind != model.KindAccess || l[2].Kind != model.KindUplink || l[0].CapableMbps != 5000 {
		t.Fatalf("%+v", l)
	}
}

func TestDetectUplinksFromTheSwitchItself(t *testing.T) {
	layout := []PortSpec{{NativeID: "1/1/1"}, {NativeID: "1/1/2"}, {NativeID: "1/1/3"}, {NativeID: "1/1/4"}, {NativeID: "1/1/25", Kind: model.KindUplink}}
	cfg := map[string]PortConfig{
		"lag1":  {Name: "lag1", Members: []string{"1/1/3"}},
		"1/1/2": {Name: "1/1/2", VLANMode: "native-untagged", Trunks: []int{10, 20}},
		"1/1/1": {Name: "1/1/1", VLANMode: "access"},
		"1/1/4": {Name: "1/1/4", VLANMode: "native-untagged"},
	}
	got := strings.Join(DetectUplinks(layout, cfg), ",")
	if got != "1/1/2,1/1/25,1/1/3" {
		t.Fatalf("got %s", got)
	}
}

func TestPortsOfMACsFindsTheWayOut(t *testing.T) {
	macs := []model.MACEntry{{MAC: "02:AA:BB:CC:DD:01", Port: "1/1/24"}, {MAC: "02:aa:bb:cc:dd:50", Port: "1/1/5"}}
	got := strings.Join(PortsOfMACs(macs, []string{"02:aa:bb:cc:dd:01", "", "02:aa:bb:cc:dd:99"}), ",")
	if got != "1/1/24" {
		t.Fatal(got)
	}
}

func TestUplinkSetIsLearnedAndNeverForgets(t *testing.T) {
	u := NewUplinkSet(nil, false)
	sc := LabScopeSet(u, nil)
	if sc.PortOK("1/1/5") {
		t.Fatal("a lab switch must be held until the way out is known")
	}
	u.Replace([]string{"1/1/24"}, true)
	if !sc.PortOK("1/1/5") || sc.PortOK("1/1/24") {
		t.Fatal("once learned: everything but the uplink")
	}
	u.Replace([]string{"1/1/23"}, false) // a blind later read
	if sc.PortOK("1/1/24") || sc.PortOK("1/1/23") {
		t.Fatal("a later read that finds less must not forget the way out")
	}
}

// As a CX 6300M answered (docs/11, 2026-12-10): the powered device's class is
// pd_information.port.power_classification, "ClassN"; a port with nothing
// attached has empty pair objects and no such key.
func TestPoEClassOnlyForADeliveringPortWithAReadableClass(t *testing.T) {
	for body, want := range map[string]int{
		`{"status":{"port":{"powering_status":"delivering"}},"pd_information":{"port":{"power_classification":"Class6"}}}`:  6,
		`{"status":{"port":{"powering_status":"delivering"}},"pd_information":{"port":{"power_classification":"Class3"}}}`:  3,
		`{"status":{"port":{"powering_status":"delivering"}},"pd_information":{"port":{"power_classification":"unknown"}}}`: -1,
		`{"status":{"port":{"powering_status":"delivering"}},"pd_information":{"port":{"power_classification":"Class12"}}}`: -1,
		`{"status":{"port":{"powering_status":"delivering"}}}`:                                                              -1,
		`{"status":{"port":{"powering_status":"searching"}},"pd_information":{"pair-a":{},"pair-b":{}},"power_mgmt":{}}`:    -1,
		`{"status":{"port":{"powering_status":"searching"}},"pd_information":{"port":{"power_classification":"Class4"}}}`:   -1,
	} {
		var in PoEInterface
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			t.Fatal(err)
		}
		c, ok := normalizePoE(in).Class.Get()
		if (want < 0) == ok || (ok && c != want) {
			t.Errorf("%s: class %d known=%v, want %d", body, c, ok, want)
		}
	}
}
