package render

// Usage scenarios (docs/17-usage-scenarios.md): each test plays two consecutive
// polls of the real sources and asserts what the controller would be shown.
// Offline: no device is contacted.

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func rowsByIdx(res Result) map[int]map[string]any {
	m := map[int]map[string]any{}
	for _, r := range res.Rows {
		m[r["port_idx"].(int)] = r
	}
	return m
}

func macsOn(r map[string]any) map[string]int {
	out := map[string]int{}
	l, _ := r["mac_table"].([]map[string]any)
	for _, e := range l {
		out[e["mac"].(string)] = e["vlan"].(int)
	}
	return out
}

// S1: a new device is plugged into an access port.
func TestScenarioNewDeviceOnAnAccessPort(t *testing.T) {
	before := clientSnap()
	after := clientSnap()
	after.MACs = append(after.MACs, model.MACEntry{Port: "1/1/3", MAC: "02:aa:00:00:00:77", VLAN: 40})
	if len(macsOn(rowsByIdx(Switch(before, testMap(), time.Now(), time.Minute))[3])) != 0 {
		t.Fatal("nothing before")
	}
	got := macsOn(rowsByIdx(Switch(after, testMap(), time.Now(), time.Minute))[3])
	if got["02:aa:00:00:00:77"] != 40 {
		t.Fatalf("the new device is on port 3 in VLAN 40: %v", got)
	}
}

// S2: a client port's VLAN changes (a write the maintainer approved): the same MAC
// shows the new VLAN on the next poll, and the port's VLAN configuration moves.
func TestScenarioPortVLANChangeShowsOnTheNextPoll(t *testing.T) {
	a := clientSnap()
	b := clientSnap()
	b.MACs[0].VLAN = 3901
	cfgA := map[string]aoscx.PortConfig{"1/1/1": {Name: "1/1/1", VLANMode: "access", NativeVLAN: 10}}
	cfgB := map[string]aoscx.PortConfig{"1/1/1": {Name: "1/1/1", VLANMode: "access", NativeVLAN: 3901}}
	aoscx.ApplyPortConfig(&a, cfgA)
	aoscx.ApplyPortConfig(&b, cfgB)
	if a.Ports[0].NativeVLAN != 10 || b.Ports[0].NativeVLAN != 3901 {
		t.Fatal("port config applied")
	}
	if macsOn(rowsByIdx(Switch(b, testMap(), time.Now(), time.Minute))[1])["02:aa:00:00:00:01"] != 3901 {
		t.Fatal("the client's VLAN follows")
	}
}

// S4: a Wi-Fi client roams from 2.4 GHz to 5 GHz on the same AP.
func TestScenarioWiFiClientRoamsBetweenBands(t *testing.T) {
	now := time.Now()
	snap := model.APSnapshot{
		Health: model.SourceOK, ObservedAt: now, Connected: model.Some(true),
		Radios: []model.APRadio{
			{Band: "2.4", Channel: model.Some(6), NumClients: model.Some(1)},
			{Band: "5", Channel: model.Some(36), NumClients: model.Some(0)},
		},
		Clients: []model.APClient{{MAC: "02:cc:00:00:00:01", Band: "2.4", BSSID: "02:00:00:00:10:01", SSID: "net", Channel: model.Some(6), LastSeen: now}},
	}
	res := AP(snap, e7(), now, time.Minute, APOptions{VAPs: true})
	mac := snap.Clients[0].MAC
	home := stationBand(res, mac)
	if home == "" {
		t.Fatalf("client not placed: vaps=%v warnings=%v", res.VAPs, res.Warnings)
	}
	moved := snap
	moved.Clients = []model.APClient{{MAC: mac, Band: "5", BSSID: "02:00:00:00:10:02", SSID: "net", Channel: model.Some(36), LastSeen: now}}
	moved.Radios = []model.APRadio{
		{Band: "2.4", Channel: model.Some(6), NumClients: model.Some(0)},
		{Band: "5", Channel: model.Some(36), NumClients: model.Some(1)},
	}
	got := stationBand(AP(moved, e7(), now, time.Minute, APOptions{VAPs: true}), mac)
	if got == "" || got == home {
		t.Fatalf("after the roam the client is on the other radio: before=%q after=%q", home, got)
	}
}

func stationBand(r APResult, mac string) string {
	for _, v := range r.VAPs {
		b, _ := json.Marshal(v["sta_table"])
		if strings.Contains(string(b), mac) {
			return v["radio"].(string)
		}
	}
	return ""
}

// S6: the switch reboots. Counters restart from zero and are passed through,
// never smoothed; ports that are down are down and the uptime is the real one.
func TestScenarioSwitchRebootCountersResetAreNotSmoothed(t *testing.T) {
	a := clientSnap()
	a.Ports[0].RxBytes = model.Some(int64(9_000_000))
	b := clientSnap()
	b.Ports[0].RxBytes = model.Some(int64(1_200))
	b.Ports[1].LinkUp = model.Some(false)
	b.UptimeSec = model.Some(int64(35))
	ra := rowsByIdx(Switch(a, testMap(), time.Now(), time.Minute))
	rb := rowsByIdx(Switch(b, testMap(), time.Now(), time.Minute))
	if ra[1]["rx_bytes"] != int64(9_000_000) || rb[1]["rx_bytes"] != int64(1_200) {
		t.Fatalf("raw counters: %v %v", ra[1]["rx_bytes"], rb[1]["rx_bytes"])
	}
	if rb[2]["up"] != false {
		t.Fatal("a port that is down after the reboot is reported down")
	}
}

// S7: Mist says the switch is disconnected (cloud outage or switch off): every
// port is unknown, not down, and MAC data is not presented as current.
func TestScenarioMistReportsTheSwitchDisconnected(t *testing.T) {
	s := clientSnap()
	s.Connected = model.Some(false)
	res := Switch(s, testMap(), time.Now(), time.Minute)
	if !res.Stale {
		t.Fatal("must be flagged stale")
	}
	for _, r := range res.Rows {
		if r["up"] == false {
			t.Fatalf("a disconnected source never makes a port down: %v", r)
		}
	}
}

// S8: the CX REST API is unreachable: no claims at all, nothing zeroed.
func TestScenarioCXRestUnreachable(t *testing.T) {
	s := model.SwitchSnapshot{Health: model.SourceUnreachable, ObservedAt: time.Now()}
	res := Switch(s, testMap(), time.Now(), time.Minute)
	if !res.Stale {
		t.Fatal("stale")
	}
	for _, r := range res.Rows {
		for _, k := range []string{"up", "rx_bytes", "mac_table", "speed"} {
			if _, has := r[k]; has {
				t.Fatalf("%s claimed with no source: %v", k, r)
			}
		}
	}
	if res.LLDP != nil {
		t.Fatal("no neighbours either")
	}
}

// S11: a wired client moves from port 1 to port 3: it appears on exactly one
// port per poll.
func TestScenarioClientMovesBetweenWiredPorts(t *testing.T) {
	a := clientSnap()
	b := clientSnap()
	b.MACs[0].Port = "1/1/3"
	count := func(s model.SwitchSnapshot) (n int, on int) {
		for idx, r := range rowsByIdx(Switch(s, testMap(), time.Now(), time.Minute)) {
			if _, ok := macsOn(r)["02:aa:00:00:00:01"]; ok {
				n++
				on = idx
			}
		}
		return
	}
	if n, on := count(a); n != 1 || on != 1 {
		t.Fatalf("before: %d on %d", n, on)
	}
	if n, on := count(b); n != 1 || on != 3 {
		t.Fatalf("after: %d on %d", n, on)
	}
}

// S12: one LAG member goes blocked/down: each member keeps its own state and
// both stay labelled with the aggregate.
func TestScenarioLAGMemberFlap(t *testing.T) {
	s := clientSnap()
	s.Ports = append(s.Ports, model.Port{NativeID: "1/1/27", Kind: model.KindUplink, LinkUp: model.Some(true)}, model.Port{NativeID: "1/1/28", Kind: model.KindUplink, LinkUp: model.Some(true)})
	cfg := map[string]aoscx.PortConfig{"lag2": {Name: "lag2", Members: []string{"1/1/27", "1/1/28"}, LACP: "active"}}
	aoscx.ApplyPortConfig(&s, cfg)
	s.Ports[len(s.Ports)-2].LinkUp = model.Some(false)
	var down, up int
	for _, p := range s.Ports {
		if p.LAG == "lag2" {
			if v, _ := p.LinkUp.Get(); v {
				up++
			} else {
				down++
			}
		}
	}
	if down != 1 || up != 1 {
		t.Fatalf("members keep their own link state: down=%d up=%d", down, up)
	}
}

// S13: data goes stale and then fresh again: last-known values are shown and
// flagged while stale, and the flag clears on the next good poll.
func TestScenarioStaleThenFresh(t *testing.T) {
	s := clientSnap()
	old := Switch(s, testMap(), s.ObservedAt.Add(time.Hour), time.Minute)
	if !old.Stale || rowsByIdx(old)[1]["up"] != true {
		t.Fatal("stale keeps last-known values")
	}
	s.ObservedAt = time.Now()
	if Switch(s, testMap(), time.Now(), time.Minute).Stale {
		t.Fatal("fresh again")
	}
}

// S14: the operator opts out of client data: no tables, no neighbours.
func TestScenarioOptOutOfClientData(t *testing.T) {
	s := clientSnap()
	s.MACs, s.MACsKnown, s.Neighbors, s.NeighborsKnown = nil, false, nil, false
	res := Switch(s, testMap(), time.Now(), time.Minute)
	for _, r := range res.Rows {
		if _, has := r["mac_table"]; has {
			t.Fatalf("opt-out must carry no client table: %v", r)
		}
	}
	if res.LLDP != nil {
		t.Fatal("no LLDP")
	}
}
