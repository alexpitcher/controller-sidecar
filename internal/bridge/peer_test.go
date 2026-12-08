package bridge

import (
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func TestAPReportsItsUplinkOnlyOnceTheSwitchSawIt(t *testing.T) {
	p := &Peer{SwitchMAC: "02:00:00:00:00:02", APMAC: "02:00:00:00:00:03"}
	snap := model.APSnapshot{Ports: []model.APPort{{Name: "eth0", Up: model.Some(true), SpeedMbps: model.Some(5000), FullDuplex: model.Some(true)}}}
	a := &AP{Peer: p, IP: "192.0.2.20"}
	if a.uplinkTables(snap, false) != nil {
		t.Fatal("nothing may be reported before the switch has seen the AP on a port")
	}
	p.set(1)
	got := a.uplinkTables(snap, false)
	l := got["lldp_table"].([]map[string]any)[0]
	if l["chassis_id"] != "02:00:00:00:00:02" || l["port_id"] != "Port 1" {
		t.Fatalf("lldp_table: %v", l)
	}
	if got["if_table"].([]map[string]any)[0]["speed"] != 5000 {
		t.Fatalf("if_table: %v", got["if_table"])
	}
	if a.uplinkTables(snap, true) != nil {
		t.Fatal("a stale snapshot reports no uplink")
	}
	snap.Ports[0].Up = model.Some(false)
	if a.uplinkTables(snap, false) != nil {
		t.Fatal("an eth0 that Mist says is down reports no uplink")
	}
}
