package render

import (
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func TestLLDPRowNamesCagesTheWayTheControllerDoes(t *testing.T) {
	for idx, want := range map[int]string{1: "Port 1", 24: "Port 24", 25: "QSFP28 1", 28: "QSFP28 4"} {
		if got := controllerPortName(idx); got != want {
			t.Errorf("%d: %q want %q", idx, got, want)
		}
	}
}

// The controller numbers the upstream port of an uplink only from a port_id
// like "Port 11" (docs/11 R-TOPO-1). A gateway that advertises a MAC there and
// names the port eth10 is reported as "Port 11" on an uplink port; access
// ports and neighbours that say nothing usable keep what they advertised.
func TestUplinkNeighbourPortIsGivenInTheFormTheControllerNumbers(t *testing.T) {
	by := map[string]PortMapEntry{
		"1/1/25": {Idx: 25, Native: "1/1/25", Uplink: true},
		"1/1/26": {Idx: 26, Native: "1/1/26", Uplink: true},
		"1/1/27": {Idx: 27, Native: "1/1/27", Uplink: true},
		"1/1/3":  {Idx: 3, Native: "1/1/3"},
	}
	rows := LLDPRows([]model.Neighbor{
		{Port: "1/1/25", ChassisID: "02:00:00:aa:00:01", PortID: "02:00:00:aa:00:0b", PortDescription: "eth10"},
		{Port: "1/1/26", ChassisID: "02:00:00:aa:00:02", PortID: "02:00:00:aa:00:0c", PortDescription: "SFP+ 2"},
		{Port: "1/1/27", ChassisID: "02:00:00:aa:00:03", PortID: "Port 7", PortDescription: "eth0"},
		{Port: "1/1/3", ChassisID: "02:00:00:aa:00:04", PortID: "02:00:00:aa:00:0d", PortDescription: "eth0"},
	}, by, nil)
	got := map[int]any{}
	for _, r := range rows {
		got[r["local_port_idx"].(int)] = r["port_id"]
	}
	want := map[int]any{25: "Port 11", 26: "02:00:00:aa:00:0c", 27: "Port 7", 3: "02:00:00:aa:00:0d"}
	for idx, w := range want {
		if got[idx] != w {
			t.Errorf("port %d: port_id %v, want %v", idx, got[idx], w)
		}
	}
	if rows[0]["port_desc"] != "eth10" {
		t.Errorf("what the neighbour advertised must stay in port_desc: %v", rows[0])
	}
}
