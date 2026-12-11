package aoscx

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func clientSession(t *testing.T, f *fakeSwitch) *Session {
	s, err := NewSession(Options{BaseURL: f.srv.URL, Version: ver, Username: "monitor", Password: "s3cret-pw", RootCAs: f.pool(), now: func() time.Time { return time.Now() }})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFetchClientsReadsMACsAndLLDPAndPlacesThemOnPorts(t *testing.T) {
	f := newSwitch(t)
	f.vlans = map[int]map[string]any{
		1: {"dynamic,02:aa:bb:cc:00:01": map[string]any{"mac_addr": "02:AA:BB:CC:00:01", "from": "dynamic", "port": "/rest/v10.18/system/interfaces/1%2F1%2F5", "vlan": "/rest/v10.18/system/vlans/1"}},
		10: {
			"dynamic,02:aa:bb:cc:00:02": map[string]any{"mac_addr": "02:aa:bb:cc:00:02", "from": "dynamic", "port": "/rest/v10.18/system/interfaces/1%2F1%2F5", "vlan": "/rest/v10.18/system/vlans/10"},
			"static,02:aa:bb:cc:00:03":  map[string]any{"mac_addr": "02:aa:bb:cc:00:03", "from": "static", "port": map[string]any{"name": "1/1/6"}, "vlan": 10},
			"dynamic,02:aa:bb:cc:00:04": map[string]any{"mac_addr": "02:aa:bb:cc:00:04", "from": "dynamic", "port": "/rest/v10.18/system/interfaces/lag2", "vlan": "/rest/v10.18/system/vlans/10"},
		},
	}
	f.lldp = map[string]map[string]any{"1/1/1": {
		"02:00:00:00:00:99,eth0": map[string]any{"chassis_id": "02:00:00:00:00:99", "port_id": "eth0",
			"neighbor_info": map[string]any{"chassis_name": "ap-test", "chassis_description": "an AP", "port_description": "uplink", "mgmt_ip_list": []string{"192.0.2.9"}}},
	}}
	s := clientSession(t, f)
	ci, err := s.FetchClients(context.Background(), Layout24SR10())
	if err != nil {
		t.Fatal(err)
	}
	if !ci.MACsRead || !ci.NeighborsRead {
		t.Fatalf("both tables were read completely: %+v", ci)
	}
	got := map[string]string{}
	for _, m := range ci.MACs {
		got[m.MAC] = m.Port + "/" + strings.TrimSpace(map[bool]string{true: "static", false: "dyn"}[m.Static])
	}
	want := map[string]string{"02:aa:bb:cc:00:01": "1/1/5/dyn", "02:aa:bb:cc:00:02": "1/1/5/dyn", "02:aa:bb:cc:00:03": "1/1/6/static"}
	if len(got) != 3 {
		t.Fatalf("a MAC behind a LAG (not a layout port) must not be placed: %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q", k, got[k], v)
		}
	}
	if ci.MACs[1].VLAN != 10 && ci.MACs[0].VLAN != 10 {
		t.Errorf("vlan carried from the reference: %+v", ci.MACs)
	}
	// The MAC on the LAG is reported apart, under the LAG's own name, and joins
	// the members the interface read gave.
	if len(ci.LAGMACs) != 1 || ci.LAGMACs[0].Port != "lag2" || ci.LAGMACs[0].MAC != "02:aa:bb:cc:00:04" || ci.LAGMACs[0].VLAN != 10 {
		t.Fatalf("LAG MACs: %+v", ci.LAGMACs)
	}
	raw := RawObservation{Interfaces: map[string]Interface{
		"lag2":   {Interfaces: []byte(`{"1%2F1%2F26":"/rest/v10.18/system/interfaces/1%2F1%2F26","1%2F1%2F25":"/rest/v10.18/system/interfaces/1%2F1%2F25"}`)},
		"1/1/25": {BondStatus: []byte(`{"state":"blocked"}`)},
		"1/1/26": {BondStatus: []byte(`{"state":"up"}`)},
		"1/1/3":  {BondStatus: []byte(`"up"`)}, // another shape: not understood, so not claimed
		"lag9":   {Interfaces: []byte(`["/rest/v10.18/system/interfaces/1%2F1%2F3"]`)},
		"vlan10": {Interfaces: []byte(`["/rest/v10.18/system/interfaces/1%2F1%2F4"]`)},
	}}
	agg := Normalize(raw, Layout24SR10(), "t", "t", time.Now()).Snapshot
	ci.Apply(&agg)
	if !agg.AggregateMACsKnown || len(agg.Aggregates) != 2 {
		t.Fatalf("aggregates: %+v", agg.Aggregates)
	}
	if a := agg.Aggregates[0]; a.Name != "lag2" || strings.Join(a.Members, ",") != "1/1/25,1/1/26" || len(a.MACs) != 1 {
		t.Fatalf("lag2: %+v", a)
	}
	if a := agg.Aggregates[0].ActiveMembers; len(a) != 1 || a[0] != "1/1/26" {
		t.Fatalf("the forwarding member: %v", a)
	}
	if a := agg.Aggregates[1]; a.Name != "lag9" || len(a.MACs) != 0 || a.ActiveMembers != nil {
		t.Fatalf("lag9: %+v", a)
	}
	for _, m := range agg.MACs {
		if m.MAC == "02:aa:bb:cc:00:04" {
			t.Fatal("a LAG's MAC must never be in the per-port table")
		}
	}
	if len(ci.Neighbors) != 1 || ci.Neighbors[0].Port != "1/1/1" || ci.Neighbors[0].Name != "ap-test" || ci.Neighbors[0].PortID != "eth0" || len(ci.Neighbors[0].MgmtIPs) != 1 {
		t.Fatalf("neighbors: %+v", ci.Neighbors)
	}
	// only GETs left the process
	if f.count("PUT")+f.count("PATCH")+f.count("DELETE") != 0 {
		t.Error("client reads are GET only")
	}
	var snap model.SwitchSnapshot
	ci.Apply(&snap)
	if !snap.MACsKnown || len(snap.MACs) != 3 || !snap.NeighborsKnown {
		t.Errorf("snapshot: %+v", snap)
	}
}

// A failed MAC read is "not read", never an empty table that tells the
// controller nobody is connected.
func TestFailedMACReadIsNotReadNeverEmpty(t *testing.T) {
	f := newSwitch(t)
	f.vlans = map[int]map[string]any{1: {}}
	f.failMACs = true
	s := clientSession(t, f)
	ci, err := s.FetchClients(context.Background(), Layout24SR10())
	if err != nil {
		t.Fatal(err)
	}
	var snap model.SwitchSnapshot
	ci.Apply(&snap)
	if ci.MACsRead || snap.MACsKnown || snap.MACs != nil || len(ci.Partial) == 0 {
		t.Fatalf("a failed read must not look like an empty table: %+v / %+v", ci, snap)
	}
	if !snap.NeighborsKnown {
		t.Error("the LLDP read is independent and succeeded (no neighbours)")
	}
}
