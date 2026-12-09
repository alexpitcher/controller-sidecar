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
	if len(got["if_table"].([]map[string]any)) != 1 {
		t.Fatalf("one interface unless a device MAC is declared: %v", got["if_table"])
	}
	// Way B of docs/34: the real access point's MAC as a second interface.
	a.DeviceMAC = "02:00:00:00:00:99"
	ift := a.uplinkTables(snap, false)["if_table"].([]map[string]any)
	if len(ift) != 2 || ift[0]["mac"] != "02:00:00:00:00:03" || ift[1]["name"] != "eth1" || ift[1]["mac"] != "02:00:00:00:00:99" || ift[1]["speed"] != 5000 {
		t.Fatalf("if_table: %v", ift)
	}
	if _, has := ift[1]["ip"]; has {
		t.Fatal("the declared interface claims no address")
	}
	a.DeviceMAC = p.APMAC
	if n := len(a.uplinkTables(snap, false)["if_table"].([]map[string]any)); n != 1 {
		t.Fatalf("the persona's own MAC is not listed twice: %d rows", n)
	}
	a.DeviceMAC = ""
	if a.uplinkTables(snap, true) != nil {
		t.Fatal("a stale snapshot reports no uplink")
	}
	snap.Ports[0].Up = model.Some(false)
	if a.uplinkTables(snap, false) != nil {
		t.Fatal("an eth0 that Mist says is down reports no uplink")
	}
}
