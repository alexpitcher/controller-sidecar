package clients

import (
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func TestJoinMergesSourcesAndFlagsDisagreements(t *testing.T) {
	sw := model.SwitchSnapshot{
		MACsKnown: true, NeighborsKnown: true,
		MACs: []model.MACEntry{
			{Port: "1/1/5", MAC: "02:aa:00:00:00:01", VLAN: 10},
			{Port: "1/1/6", MAC: "02:aa:00:00:00:02", VLAN: 20},
			{Port: "1/1/25", MAC: "02:aa:00:00:00:03", VLAN: 10}, // behind the uplink
			{Port: "1/1/1", MAC: "02:aa:00:00:00:09", VLAN: 1},   // the AP itself
			{Port: "1/1/7", MAC: "02:aa:00:00:00:04", VLAN: 10},  // Mist will say it is on another VLAN
		},
		Neighbors: []model.Neighbor{{Port: "1/1/1", ChassisID: "02:aa:00:00:00:09", PortID: "eth0", Name: "ap-test"}},
	}
	ap := model.APSnapshot{Clients: []model.APClient{{
		MAC: "02:bb:00:00:00:01", Band: "5", SSID: "Home", Proto: "ax", IP: "192.0.2.77", Hostname: "phone",
		SNR: model.Some(40.0), VLAN: model.Some(20),
	}}}
	rep := Join(Inputs{
		Switch:  sw,
		Uplinks: map[string]bool{"1/1/25": true},
		ARP:     []IPBinding{{IP: "192.0.2.10", MAC: "02:aa:00:00:00:01"}, {IP: "192.0.2.11", MAC: "02:aa:00:00:00:02"}},
		Wired: []WiredHint{
			{MAC: "02:aa:00:00:00:01", IP: "192.0.2.10", Hostname: "desk-pc", VendorClass: "MSFT 5.0", VLAN: 10, HasVLAN: true},
			{MAC: "02:aa:00:00:00:02", IP: "192.0.2.99", Hostname: "printer", VLAN: 20, HasVLAN: true}, // IP disagrees with ARP
			{MAC: "02:aa:00:00:00:04", VLAN: 30, HasVLAN: true},                                        // VLAN disagrees
		},
		AP: ap, APReadOK: true,
	})
	by := map[string]Client{}
	for _, c := range rep.Clients {
		by[c.MAC] = c
	}
	if c := by["02:aa:00:00:00:01"]; c.Medium != "wired" || c.Port != "1/1/5" || c.VLAN != 10 || c.Hostname != "desk-pc" || len(c.IPs) != 1 || len(c.Sources) != 3 || len(c.Notes) != 0 {
		t.Fatalf("a client all three sources agree on: %+v", c)
	}
	if c := by["02:aa:00:00:00:02"]; len(c.Notes) != 1 || c.IPs[0] != "192.0.2.11" {
		t.Fatalf("an IP disagreement is reported, ARP stays first: %+v", c)
	}
	if c := by["02:aa:00:00:00:04"]; len(c.Notes) != 1 || c.VLAN != 10 {
		t.Fatalf("the switch's VLAN wins and the difference is reported: %+v", c)
	}
	if c := by["02:aa:00:00:00:03"]; c.Port != "1/1/25 (behind uplink)" || c.Medium != "wired" {
		t.Fatalf("a client behind the uplink is not attached to an access port: %+v", c)
	}
	if c := by["02:aa:00:00:00:09"]; c.Medium != "infrastructure" || c.Neighbor != "ap-test" {
		t.Fatalf("an LLDP chassis is infrastructure: %+v", c)
	}
	if c := by["02:bb:00:00:00:01"]; c.Medium != "wireless" || c.SSID != "Home" || c.SNR != 40 || c.VLAN != 20 || c.IPs[0] != "192.0.2.77" {
		t.Fatalf("%+v", c)
	}
	if rep.Wired != 4 || rep.Wireless != 1 || rep.Infrastructure != 1 || rep.Mismatches != 2 {
		t.Fatalf("summary: %+v", rep)
	}
	if rep.PerPort["1/1/5"] != 1 || rep.PerVLAN[10] != 3 {
		t.Fatalf("counts: %v %v", rep.PerPort, rep.PerVLAN)
	}
	if len(rep.Unread) != 0 {
		t.Fatalf("%v", rep.Unread)
	}
}

func TestUnreadSourcesAreNamedNotAssumedEmpty(t *testing.T) {
	rep := Join(Inputs{Switch: model.SwitchSnapshot{}, ARP: []IPBinding{{IP: "192.0.2.1", MAC: "02:aa:00:00:00:01"}}})
	if len(rep.Clients) != 0 {
		t.Fatalf("an ARP entry alone has no known attachment, so it is not a client row: %+v", rep.Clients)
	}
	want := map[string]bool{"cx-mac": true, "cx-lldp": true, "mist-wireless": true}
	for _, u := range rep.Unread {
		delete(want, u)
	}
	if len(want) != 0 {
		t.Fatalf("unread sources must be listed: %v", rep.Unread)
	}
}

func TestWirelessWinsWhenSwitchAlsoSawTheMACOnAnAccessPort(t *testing.T) {
	rep := Join(Inputs{
		Switch: model.SwitchSnapshot{MACsKnown: true, NeighborsKnown: true, MACs: []model.MACEntry{{Port: "1/1/5", MAC: "02:bb:00:00:00:01", VLAN: 10}}},
		AP:     model.APSnapshot{Clients: []model.APClient{{MAC: "02:bb:00:00:00:01", SSID: "x", Band: "5"}}}, APReadOK: true,
	})
	if rep.Clients[0].Medium != "wireless" || len(rep.Clients[0].Notes) != 1 {
		t.Fatalf("%+v", rep.Clients[0])
	}
}
