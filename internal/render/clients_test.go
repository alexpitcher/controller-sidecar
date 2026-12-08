package render

import (
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func clientSnap() model.SwitchSnapshot {
	mk := func(id string, kind model.PortKind) model.Port {
		return model.Port{NativeID: id, Kind: kind, LinkUp: model.Some(true)}
	}
	return model.SwitchSnapshot{
		Health: model.SourceOK, ObservedAt: time.Now(),
		Ports: []model.Port{mk("1/1/1", model.KindAccess), mk("1/1/2", model.KindAccess), mk("1/1/3", model.KindAccess), mk("1/1/25", model.KindUplink)},
		MACs: []model.MACEntry{
			{Port: "1/1/1", MAC: "02:aa:00:00:00:01", VLAN: 10},
			{Port: "1/1/1", MAC: "02:aa:00:00:00:02", VLAN: 20, Static: true},
			{Port: "1/1/25", MAC: "02:aa:00:00:00:03", VLAN: 10}, // learned behind the uplink
		},
		MACsKnown:      true,
		Neighbors:      []model.Neighbor{{Port: "1/1/2", ChassisID: "02:bb:00:00:00:01", PortID: "eth0", Name: "sw-a", MgmtIPs: []string{"192.0.2.5"}}},
		NeighborsKnown: true,
	}
}

func testMap() *PortMap {
	return &PortMap{Persona: "p", Ports: []PortMapEntry{{Native: "1/1/1", Idx: 1}, {Native: "1/1/2", Idx: 2}, {Native: "1/1/3", Idx: 3}, {Native: "1/1/25", Idx: 25, Uplink: true}}}
}

func TestMACTablesAreAttachedToAccessPortsOnly(t *testing.T) {
	res := Switch(clientSnap(), testMap(), time.Now(), time.Minute)
	row := map[int]map[string]any{}
	for _, r := range res.Rows {
		row[r["port_idx"].(int)] = r
	}
	mt, _ := row[1]["mac_table"].([]map[string]any)
	if len(mt) != 2 || mt[0]["mac"] != "02:aa:00:00:00:01" || mt[1]["static"] != true {
		t.Fatalf("port 1 mac_table: %v", row[1]["mac_table"])
	}
	if l, ok := row[3]["mac_table"].([]map[string]any); !ok || len(l) != 0 {
		t.Fatalf("a port with nothing learned carries an EMPTY list (read, none): %v", row[3]["mac_table"])
	}
	if _, has := row[25]["mac_table"]; has {
		t.Fatal("the uplink must carry no mac_table: every client is learned behind it")
	}
}

func TestUnreadTablesAreOmittedNeverEmpty(t *testing.T) {
	s := clientSnap()
	s.MACsKnown, s.NeighborsKnown = false, false
	s.MACs, s.Neighbors = nil, nil
	res := Switch(s, testMap(), time.Now(), time.Minute)
	for _, r := range res.Rows {
		if _, has := r["mac_table"]; has {
			t.Fatalf("an unread MAC table must not render at all: %v", r)
		}
	}
	if res.LLDP != nil {
		t.Fatal("unread LLDP must not render an empty table")
	}
}

func TestOverCapPortCarriesNoTable(t *testing.T) {
	s := clientSnap()
	s.MACs = nil
	for i := 0; i <= MaxMACsPerPort; i++ {
		s.MACs = append(s.MACs, model.MACEntry{Port: "1/1/1", MAC: "02:aa:00:00:" + hex2(i/256) + ":" + hex2(i%256), VLAN: 10})
	}
	res := Switch(s, testMap(), time.Now(), time.Minute)
	if _, has := res.Rows[0]["mac_table"]; has {
		t.Fatal("a port over the cap is unknown, not a truncated list")
	}
}

func hex2(n int) string {
	const h = "0123456789abcdef"
	return string([]byte{h[(n>>4)&15], h[n&15]})
}

func TestLLDPRowsUsePersonaIndexes(t *testing.T) {
	res := Switch(clientSnap(), testMap(), time.Now(), time.Minute)
	if len(res.LLDP) != 1 {
		t.Fatalf("%v", res.LLDP)
	}
	r := res.LLDP[0]
	if r["local_port_idx"] != 2 || r["local_port_name"] != "Port 2" || r["chassis_name"] != "sw-a" || r["is_wired"] != true || r["port_id"] != "eth0" {
		t.Fatalf("%v", r)
	}
}

func TestPortPacketErrorAndDropCountersRenderOnlyWhenObserved(t *testing.T) {
	s := clientSnap()
	s.Ports[0].RxPackets, s.Ports[0].TxErrors = model.Some[int64](12), model.Some[int64](0)
	res := Switch(s, testMap(), time.Now(), time.Minute)
	r0, r1 := res.Rows[0], res.Rows[1]
	if r0["rx_packets"] != int64(12) || r0["tx_errors"] != int64(0) {
		t.Fatalf("observed counters render (a reported zero is a real zero): %v", r0)
	}
	for _, k := range []string{"tx_packets", "rx_errors", "rx_dropped", "tx_dropped"} {
		if _, has := r0[k]; has {
			t.Errorf("%s was not observed and must be absent, not zero", k)
		}
	}
	if _, has := r1["rx_packets"]; has {
		t.Error("a port with no statistics carries none")
	}
}

func TestPortLabelDuplexAndAutonegCarryTheRealSwitchsValues(t *testing.T) {
	s := clientSnap()
	s.Ports[0].Description = "  Office AP  "
	s.Ports[0].FullDuplex = model.Some(true)
	s.Ports[0].Autoneg = model.Some(false)
	s.Ports[1].FullDuplex = model.Some(false) // half duplex, link up
	res := Switch(s, testMap(), time.Now(), time.Minute)
	r0, r1, r2 := res.Rows[0], res.Rows[1], res.Rows[2]
	if r0["name"] != "Office AP" || r0["full_duplex"] != true || r0["autoneg"] != false {
		t.Fatalf("%v", r0)
	}
	if r1["full_duplex"] != false || r1["name"] != "Port 2" {
		t.Fatalf("half duplex is reported as false: %v", r1)
	}
	if _, has := r2["full_duplex"]; has {
		t.Fatalf("unobserved duplex is absent, not invented: %v", r2)
	}
}

func TestThroughputAndOpticsRenderOnlyWhenObserved(t *testing.T) {
	s := clientSnap()
	s.Ports[0].RxBps, s.Ports[0].TxBps = model.Some(1500.5), model.Some(500.0)
	s.Ports[0].SFPVendor, s.Ports[0].SFPPart, s.Ports[0].SFPSerial = "ACME", "SFP-10G", "SN1"
	s.Ports[1].RxBps = model.Some(10.0) // only one direction: no combined rate
	res := Switch(s, testMap(), time.Now(), time.Minute)
	r0, r1, r2 := res.Rows[0], res.Rows[1], res.Rows[2]
	if r0["rx_bytes-r"] != 1500.5 || r0["tx_bytes-r"] != 500.0 || r0["bytes-r"] != 2000.5 || r0["sfp_found"] != true || r0["sfp_part"] != "SFP-10G" {
		t.Fatalf("%v", r0)
	}
	if _, has := r1["bytes-r"]; has || r1["rx_bytes-r"] != 10.0 {
		t.Fatalf("%v", r1)
	}
	for _, k := range []string{"rx_bytes-r", "bytes-r", "sfp_found"} {
		if _, has := r2[k]; has {
			t.Fatalf("%s must be absent when unobserved: %v", k, r2)
		}
	}
}
