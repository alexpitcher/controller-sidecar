package bridge

import "testing"

func TestUplinkIfTable(t *testing.T) {
	s := &Switch{MAC: "aa:bb:cc:00:00:02", IP: "192.0.2.5"}
	rows := []map[string]any{
		{"port_idx": 1, "is_uplink": false, "up": true, "speed": int64(1000)},
		{"port_idx": 25, "is_uplink": true, "up": true, "speed": int64(25000)},
	}
	got := s.uplinkIfTable(rows, "")
	if len(got) != 1 || got[0]["name"] != "eth0" || got[0]["mac"] != "aa:bb:cc:00:00:02" || got[0]["speed"] != int64(25000) {
		t.Fatalf("got %v", got)
	}
	rows[1]["up"] = false
	if s.uplinkIfTable(rows, "") != nil {
		t.Fatal("a down uplink must send no if_table")
	}
	if (&Switch{}).uplinkIfTable([]map[string]any{{"is_uplink": true, "up": true}}, "") != nil {
		t.Fatal("no MAC, no table")
	}
}

func TestUplinkIfTableListsTheRealBaseMAC(t *testing.T) {
	rows := []map[string]any{{"port_idx": 25, "is_uplink": true, "up": true, "speed": int64(10000)}}
	s := &Switch{MAC: "02:00:00:aa:00:02", IP: "192.0.2.5", ChassisIface: true}
	got := s.uplinkIfTable(rows, "02:00:00:aa:00:99")
	if len(got) != 2 || got[0]["mac"] != s.MAC || got[1]["name"] != "eth1" || got[1]["mac"] != "02:00:00:aa:00:99" || got[1]["speed"] != int64(10000) {
		t.Fatalf("got %v", got)
	}
	if got := s.uplinkIfTable(rows, ""); len(got) != 1 {
		t.Fatalf("a base MAC that was not read adds nothing: %v", got)
	}
	if got := s.uplinkIfTable(rows, s.MAC); len(got) != 1 {
		t.Fatalf("the persona's own MAC is not listed twice: %v", got)
	}
	s.ChassisIface = false
	if got := s.uplinkIfTable(rows, "02:00:00:aa:00:99"); len(got) != 1 {
		t.Fatalf("opted out: %v", got)
	}
}
