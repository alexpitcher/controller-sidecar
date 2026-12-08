package aoscx

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func fixtureIfaces(t *testing.T) map[string]Interface { return load(t).Interfaces }

func TestDiscoverOnSyntheticFixture(t *testing.T) {
	r, err := Discover(fixtureIfaces(t), Layout24SR10())
	if err != nil {
		t.Fatal(err)
	}
	if r.Physical != 27 { // 1/1/1-22, 1/1/25-28, 2/1/1
		t.Errorf("physical = %d", r.Physical)
	}
	if strings.Join(r.Missing, ",") != "1/1/23,1/1/24" {
		t.Errorf("missing = %v", r.Missing)
	}
	if strings.Join(r.Extra, ",") != "2/1/1" || len(r.VSFMembers) != 1 || r.VSFMembers[0] != 2 {
		t.Errorf("extra=%v vsf=%v", r.Extra, r.VSFMembers)
	}
	if len(r.SpeedMismatch) != 0 {
		t.Errorf("fixture speeds match the layout: %v", r.SpeedMismatch)
	}
	if len(r.Warnings) != 3 || r.OK() {
		t.Errorf("warnings: %v", r.Warnings)
	}
	joined := strings.Join(r.Warnings, "|")
	for _, want := range []string{"state unknown, not down", "VSF members [2]", "stack must not become two synthetic devices"} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings missing %q: %v", want, r.Warnings)
		}
	}
}

func TestDiscoverIgnoresNonPhysicalInterfaces(t *testing.T) {
	ifs := fixtureIfaces(t)
	ifs["lag1"] = Interface{Type: "system"} // a LAG: name is not member/slot/port
	ifs["vlan10"] = Interface{Type: "vlan"}
	ifs["1/1/5"] = Interface{Type: "vlan", AdminState: "up", LinkState: "up"} // right name, wrong type
	r, _ := Discover(ifs, Layout24SR10())
	for _, m := range r.Missing {
		if m == "1/1/5" {
			return // 1/1/5 became missing because it is no longer a physical interface
		}
	}
	t.Fatalf("an interface that is not type=system must not count as a physical port: missing=%v", r.Missing)
}

func TestDiscoverCleanSwitchHasNoWarnings(t *testing.T) {
	ifs := map[string]Interface{}
	for _, s := range Layout24SR10() {
		ifs[s.NativeID] = Interface{Type: "system"}
	}
	r, err := Discover(ifs, Layout24SR10())
	if err != nil || !r.OK() || r.Physical != 28 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestDiscoverRefusesTheWrongDevice(t *testing.T) {
	ifs := map[string]Interface{}
	for i := 1; i <= 10; i++ { // a 10-port box
		ifs["1/1/"+string(rune('0'+i%10))] = Interface{Type: "system"}
	}
	if _, err := Discover(ifs, Layout24SR10()); !errors.Is(err, ErrLayoutMismatch) {
		t.Fatalf("a device with few of the expected ports must be refused: %v", err)
	}
	if _, err := Discover(map[string]Interface{}, Layout24SR10()); !errors.Is(err, ErrLayoutMismatch) {
		t.Fatalf("an empty interface list is not a switch: %v", err)
	}
}

func TestDiscoverSpeedMismatchAndLenientParsing(t *testing.T) {
	ifs := map[string]Interface{}
	for _, s := range Layout24SR10() {
		ifs[s.NativeID] = Interface{Type: "system"}
	}
	var raw Interface
	json.Unmarshal([]byte(`{"type":"system","hw_intf_info":{"max_speed":"2500","speeds":"1000,2500"}}`), &raw)
	ifs["1/1/1"] = raw
	// max_speed as a JSON number (flexString) and speeds as a list when max_speed is absent
	var num, list, junk Interface
	json.Unmarshal([]byte(`{"type":"system","hw_intf_info":{"max_speed":10000}}`), &num)
	json.Unmarshal([]byte(`{"type":"system","hw_intf_info":{"speeds":"100,1000,2500,5000,10000"}}`), &list)
	json.Unmarshal([]byte(`{"type":"system","hw_intf_info":{"max_speed":"n/a"}}`), &junk)
	ifs["1/1/2"], ifs["1/1/3"], ifs["1/1/4"] = num, list, junk
	r, _ := Discover(ifs, Layout24SR10())
	if len(r.SpeedMismatch) != 1 || !strings.Contains(r.SpeedMismatch[0], "1/1/1") || !strings.Contains(r.SpeedMismatch[0], "2500") {
		t.Fatalf("exactly 1/1/1 should mismatch: %v", r.SpeedMismatch)
	}
}

func TestCountersMapAndAbsentStaysUnavailable(t *testing.T) {
	res := Normalize(load(t), Layout24SR10(), "t", "t", at)
	by := map[string]model_Port{}
	for _, p := range res.Snapshot.Ports {
		by[p.NativeID] = model_Port(p)
	}
	if v, ok := by["1/1/1"].RxBytes.Get(); !ok || v != 123456789012 {
		t.Errorf("1/1/1 rx = %d %v", v, ok)
	}
	if v, ok := by["1/1/1"].TxBytes.Get(); !ok || v != 987654321098 {
		t.Errorf("1/1/1 tx = %d", v)
	}
	if v, ok := by["1/1/3"].TxBytes.Get(); !ok || v != 0 {
		t.Errorf("a reported zero is a KNOWN zero: %d %v", v, ok)
	}
	if by["1/1/4"].RxBytes.Known() || by["1/1/4"].TxBytes.Known() {
		t.Error("a port with no statistics must have unavailable counters, not zero")
	}
}

func TestFetchSurfacesLayoutReportAndRefusesWrongDevice(t *testing.T) {
	f := newSwitch(t)
	res, err := f.session(t).FetchSwitch(context.Background(), Layout24SR10(), "t", at)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Layout.VSFMembers) != 1 || len(res.Layout.Missing) != 2 {
		t.Fatalf("layout report not surfaced: %+v", res.Layout)
	}
	// a switch that is not the expected one
	for name := range f.raw.Interfaces {
		if strings.HasPrefix(name, "1/1/") {
			delete(f.raw.Interfaces, name)
		}
	}
	_, err = f.session(t).FetchSwitch(context.Background(), Layout24SR10(), "t", at)
	if !errors.Is(err, ErrLayoutMismatch) {
		t.Fatalf("the wrong device must fail the poll: %v", err)
	}
}
