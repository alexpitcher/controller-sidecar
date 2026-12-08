package aoscx

import (
	"encoding/json"
	"testing"
)

func port(mode string, tag int, trunks ...int) map[string]json.RawMessage {
	m := map[string]json.RawMessage{"vlan_mode": json.RawMessage(`"` + mode + `"`)}
	tb, _ := json.Marshal(map[string]string{itoa(tag): "/rest/v10.09/system/vlans/" + itoa(tag)})
	m["vlan_tag"] = tb
	tr := map[string]string{}
	for _, t := range trunks {
		tr[itoa(t)] = "/rest/v10.09/system/vlans/" + itoa(t)
	}
	trb, _ := json.Marshal(tr)
	m["vlan_trunks"] = trb
	return m
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func TestAccessOnATrunkPortNeverTurnsItIntoAccess(t *testing.T) {
	// the lab's regression: native 3902 + tagged 26, 3901, already right -> nothing to write
	if _, noop := planAccess(port("native-untagged", 3902, 26, 3901), "v10.09", 3902); !noop {
		t.Fatal("a trunk port already native in the VLAN must be left alone")
	}
	// left as access by an earlier run: put back to native-untagged, tag unchanged
	b, noop := planAccess(port("access", 3902, 26, 3901), "v10.09", 3902)
	if noop || string(b["vlan_mode"]) != `"native-untagged"` || b["vlan_tag"] != nil {
		t.Fatalf("want only the mode repaired: noop=%v body=%v", noop, b)
	}
	// native VLAN changes on a trunk port: mode stays native, only the tag is written
	b, _ = planAccess(port("native-untagged", 3902, 26), "v10.09", 3903)
	if b["vlan_mode"] != nil || b["vlan_tag"] == nil {
		t.Fatalf("a trunk port keeps its mode: %v", b)
	}
	// a plain access port still becomes access in the VLAN
	b, noop = planAccess(port("access", 1), "v10.09", 3901)
	if noop || string(b["vlan_mode"]) != `"access"` {
		t.Fatalf("plain access change: %v", b)
	}
	if _, noop := planAccess(port("access", 3901), "v10.09", 3901); !noop {
		t.Fatal("plain access already right")
	}
}
