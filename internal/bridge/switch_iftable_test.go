package bridge

import "testing"

func TestUplinkIfTable(t *testing.T) {
	s := &Switch{MAC: "aa:bb:cc:00:00:02", IP: "192.0.2.5"}
	rows := []map[string]any{
		{"port_idx": 1, "is_uplink": false, "up": true, "speed": int64(1000)},
		{"port_idx": 25, "is_uplink": true, "up": true, "speed": int64(25000)},
	}
	got := s.uplinkIfTable(rows)
	if len(got) != 1 || got[0]["name"] != "eth0" || got[0]["mac"] != "aa:bb:cc:00:00:02" || got[0]["speed"] != int64(25000) {
		t.Fatalf("got %v", got)
	}
	rows[1]["up"] = false
	if s.uplinkIfTable(rows) != nil {
		t.Fatal("a down uplink must send no if_table")
	}
	if (&Switch{}).uplinkIfTable([]map[string]any{{"is_uplink": true, "up": true}}) != nil {
		t.Fatal("no MAC, no table")
	}
}
