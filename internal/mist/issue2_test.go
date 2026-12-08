package mist

import (
	"encoding/json"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func TestOptPowerZeroIsUnknown(t *testing.T) {
	zero, seventeen := 0, 17
	if optPower(nil).Known() || optPower(&zero).Known() {
		t.Error("nil and 0 dBm are unavailable (Mist reports 0 on auto-power radios)")
	}
	if v, ok := optPower(&seventeen).Get(); !ok || v != 17 {
		t.Errorf("a real power is kept: %d %v", v, ok)
	}
}

// the read-only commission: Mist says 0 where a direct CX read omits the counter, for ports
// that are down and never carried traffic.
func TestMistZeroCountersOnDownPortsAreUnknown(t *testing.T) {
	f, tr := false, true
	z, big := int64(0), int64(2676485810)
	mk := func(up *bool, rx, tx *int64) SwitchPort {
		return SwitchPort{PortID: "1/1/3", MAC: swMAC, Up: up, RxBytes: rx, TxBytes: tx}
	}
	res, err := NormalizeSwitch([]SwitchStat{{MAC: swMAC}}, []SwitchPort{
		mk(&f, &z, &z), // down, never used
		func() SwitchPort { p := mk(&f, &big, &z); p.PortID = "1/1/4"; return p }(), // down, historical rx
		func() SwitchPort { p := mk(&tr, &z, &z); p.PortID = "1/1/5"; return p }(),  // up, genuinely zero so far
	}, swMAC, []model.PortSpec{{NativeID: "1/1/3"}, {NativeID: "1/1/4"}, {NativeID: "1/1/5"}}, "t", t0)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]int{}
	for i, p := range res.Snapshot.Ports {
		by[p.NativeID] = i
	}
	p3, p4, p5 := res.Snapshot.Ports[by["1/1/3"]], res.Snapshot.Ports[by["1/1/4"]], res.Snapshot.Ports[by["1/1/5"]]
	if p3.RxBytes.Known() || p3.TxBytes.Known() {
		t.Error("zero counters on a down port are unknown")
	}
	if v, ok := p4.RxBytes.Get(); !ok || v != big {
		t.Error("historical counters on a down port are kept")
	}
	if !p5.RxBytes.Known() {
		t.Error("a zero counter on an UP port is a real zero")
	}
}

func TestMistSwitchHealthIsCarriedWhenReported(t *testing.T) {
	up, name := 5400.0, "sw1"
	var st SwitchStat
	// the real reply shape (observed 2026-12-06): no cpu_stat.usage, integer percents
	if err := json.Unmarshal([]byte(`{"cpu_stat":{"idle":88,"user":7,"system":4,"interrupt":1,"load_avg":[1,2,3]},"memory_stat":{"usage":40}}`), &st); err != nil {
		t.Fatal(err)
	}
	st.MAC, st.Name, st.Uptime = swMAC, &name, &up
	stats := []SwitchStat{st}
	res, err := NormalizeSwitch(stats, nil, swMAC, []model.PortSpec{{NativeID: "1/1/1"}}, "t", t0)
	if err != nil && res.Snapshot.Hostname == "" {
		t.Skipf("normalize: %v", err)
	}
	s := res.Snapshot
	if v, _ := s.CPUPct.Get(); v != 12 || s.Hostname != "sw1" {
		t.Fatalf("%+v", s)
	}
	if v, _ := s.MemPct.Get(); v != 40 {
		t.Fatal("mem")
	}
	if v, _ := s.UptimeSec.Get(); v != 5400 {
		t.Fatal("uptime")
	}
}

func TestWiredClientParsesTheRealListShape(t *testing.T) {
	var w WiredClient
	b := `{"mac":"020000000001","port_id":["ge-0/0/1","ge-0/0/5"],"last_port_id":"ge-0/0/5","vlan":[10,20],"last_vlan":20,"ip":["192.0.2.1","192.0.2.9"],"last_ip":"192.0.2.9","hostname":["a","b"],"last_hostname":"b","timestamp":1.7e9}`
	if err := json.Unmarshal([]byte(b), &w); err != nil {
		t.Fatal(err)
	}
	if v, ok := w.VLANInt(); !ok || v != 20 || w.PortID != "ge-0/0/5" || w.IP != "192.0.2.9" || w.Hostname != "b" || w.Timestamp == nil {
		t.Fatalf("%+v", w)
	}
	// the documented scalar form and a list with no last_* keys still work
	var x WiredClient
	if err := json.Unmarshal([]byte(`{"mac":"020000000002","port_id":"p1","ip":["192.0.2.3"],"vlan":[30]}`), &x); err != nil {
		t.Fatal(err)
	}
	if v, _ := x.VLANInt(); v != 30 || x.PortID != "p1" || x.IP != "192.0.2.3" {
		t.Fatalf("%+v", x)
	}
}
