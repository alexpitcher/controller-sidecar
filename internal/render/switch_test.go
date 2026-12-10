package render

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

var update = flag.Bool("update", false, "rewrite golden files")

var at = time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)

func snapshot(t *testing.T) model.SwitchSnapshot {
	t.Helper()
	b, err := os.ReadFile("../../testdata/aoscx/synthetic-24sr10.json")
	if err != nil {
		t.Fatal(err)
	}
	var raw aoscx.RawObservation
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	return aoscx.Normalize(raw, aoscx.Layout24SR10(), "fixture:synthetic-24sr10", "synthetic", at).Snapshot
}

func eavMap(t *testing.T) *PortMap {
	t.Helper()
	pm, err := LoadPortMap("../../mapping/cx6300m-24sr10-to-eav-xg-24-poe.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return pm
}

func TestEAVGolden(t *testing.T) {
	res := Switch(snapshot(t), eavMap(t), at.Add(10*time.Second), time.Minute)
	got, _ := json.MarshalIndent(res.Rows, "", " ") // map keys marshal sorted
	got = append(got, '\n')
	const golden = "../../testdata/golden/eav-xg-24-poe-ports.json"
	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("golden mismatch; run: go test ./internal/render -update (and review the diff)\n%s", got)
	}
}

func TestEAVSpecificMappings(t *testing.T) {
	res := Switch(snapshot(t), eavMap(t), at, time.Minute)
	if res.Stale || len(res.Unmapped) != 0 || len(res.Dropped) != 0 {
		t.Fatalf("unexpected: %+v", res)
	}
	row := func(idx int) map[string]any { return res.Rows[idx-1] }

	r1 := row(1)
	if r1["up"] != true || r1["speed"] != int64(10000) || r1["poe_power"] != "23.10" || r1["poe_good"] != true {
		t.Errorf("port 1: %v", r1)
	}
	// disabled port: known down, no speed, poe disabled
	r4 := row(4)
	if r4["up"] != false || r4["enable"] != false || r4["poe_enable"] != false {
		t.Errorf("port 4: %v", r4)
	}
	if _, has := r4["speed"]; has {
		t.Error("down port must not report speed")
	}
	// PoE denied: enabled but not good
	r5 := row(5)
	if r5["poe_enable"] != true || r5["poe_good"] != false {
		t.Errorf("port 5: %v", r5)
	}
	// unavailable data is OMITTED rather than rendered as down / 0
	for _, idx := range []int{23, 24} {
		for _, k := range []string{"up", "speed", "enable", "poe_power"} {
			if _, has := row(idx)[k]; has {
				t.Errorf("port %d: %q must be absent when unavailable", idx, k)
			}
		}
	}
	// the uplink mismatch is never hidden: observed 25G stays 25G
	if row(27)["speed"] != int64(25000) || row(27)["is_uplink"] != true {
		t.Errorf("port 27: %v", row(27))
	}
	for _, r := range res.Rows {
		if s, ok := r["speed"].(int64); ok && s >= 100000 {
			t.Errorf("fabricated 100G: %v", r)
		}
	}
}

func TestStaleKeepsLastKnownValues(t *testing.T) {
	res := Switch(snapshot(t), eavMap(t), at.Add(time.Hour), time.Minute)
	if !res.Stale {
		t.Fatal("must be flagged stale")
	}
	if res.Rows[0]["up"] != true {
		t.Fatal("stale data must not be rewritten to down")
	}
}

func TestUnreachableSourceNeverMakesPortsDown(t *testing.T) {
	s := model.SwitchSnapshot{Health: model.SourceUnreachable, ObservedAt: at} // no ports at all
	res := Switch(s, eavMap(t), at, time.Minute)
	if !res.Stale {
		t.Fatal("unreachable must be stale")
	}
	for _, r := range res.Rows {
		if _, has := r["up"]; has {
			t.Fatalf("no observation => no up/down claim: %v", r)
		}
	}
}

func TestFallbackPersonaDropsPoEAndReportsUnmapped(t *testing.T) {
	pm, err := LoadPortMap("../../mapping/cx6300m-24sr10-to-usw-enterprisexg-24.yaml")
	if err != nil {
		t.Fatal(err)
	}
	res := Switch(snapshot(t), pm, at, time.Minute)
	if len(res.Rows) != 26 {
		t.Fatalf("rows = %d", len(res.Rows))
	}
	if len(res.Unmapped) != 2 || res.Unmapped[0] != "1/1/27" || res.Unmapped[1] != "1/1/28" {
		t.Errorf("unmapped = %v", res.Unmapped)
	}
	if len(res.Dropped) == 0 {
		t.Error("PoE drop must be reported")
	}
	for _, r := range res.Rows {
		if _, has := r["poe_power"]; has {
			t.Fatal("no-PoE persona must not carry PoE")
		}
	}
}

func TestMapsCoverEveryLayoutPort(t *testing.T) {
	for _, f := range []string{"eav-xg-24-poe", "usw-enterprisexg-24"} {
		pm, err := LoadPortMap("../../mapping/cx6300m-24sr10-to-" + f + ".yaml")
		if err != nil {
			t.Fatal(err)
		}
		have := map[string]bool{}
		for _, e := range pm.Ports {
			have[e.Native] = true
		}
		missing := 0
		for _, spec := range aoscx.Layout24SR10() {
			if !have[spec.NativeID] {
				missing++
			}
		}
		// EAV covers all 28; fallback intentionally omits the last two.
		if (f == "eav-xg-24-poe" && missing != 0) || (f != "eav-xg-24-poe" && missing != 2) {
			t.Errorf("%s: missing %d layout ports", f, missing)
		}
	}
}

func TestCountersRenderedOnlyWhenObserved(t *testing.T) {
	res := Switch(snapshot(t), eavMap(t), at, time.Minute)
	row := func(i int) map[string]any { return res.Rows[i-1] }
	if row(1)["rx_bytes"] != int64(123456789012) || row(1)["tx_bytes"] != int64(987654321098) {
		t.Errorf("port 1 counters: %v", row(1))
	}
	if v, has := row(3)["tx_bytes"]; !has || v != int64(0) {
		t.Errorf("a reported zero counter must be rendered as 0: %v", row(3))
	}
	for _, i := range []int{4, 5, 23, 24} {
		for _, k := range []string{"rx_bytes", "tx_bytes"} {
			if _, has := row(i)[k]; has {
				t.Errorf("port %d has no statistics: %s must be absent, not 0", i, k)
			}
		}
	}
	if row(27)["rx_bytes"] != int64(9999999999) {
		t.Errorf("uplink counters: %v", row(27))
	}
}

func TestSetUplinksMarksOnlyTheConfiguredPorts(t *testing.T) {
	pm := eavMap(t)
	if err := pm.SetUplinks([]string{"1/1/25"}); err != nil {
		t.Fatal(err)
	}
	res := Switch(snapshot(t), pm, at, time.Minute)
	for _, r := range res.Rows {
		want := r["port_idx"] == 25
		if r["is_uplink"] != want {
			t.Errorf("port %v: is_uplink = %v, want %v (only the site's real uplink is flagged)", r["port_idx"], r["is_uplink"], want)
		}
	}
	// replacing the set clears the previous one
	if err := pm.SetUplinks([]string{"1/1/27", "1/1/28"}); err != nil {
		t.Fatal(err)
	}
	for _, e := range pm.Ports {
		if e.Uplink != (e.Native == "1/1/27" || e.Native == "1/1/28") {
			t.Errorf("%s uplink=%v", e.Native, e.Uplink)
		}
	}
	// a typo is an error, never "no uplink at all"
	before := append([]PortMapEntry(nil), pm.Ports...)
	if err := pm.SetUplinks([]string{"1/1/250"}); err == nil || !strings.Contains(err.Error(), "1/1/250") {
		t.Fatalf("unknown port must be an error: %v", err)
	}
	for i := range before {
		if before[i] != pm.Ports[i] {
			t.Fatal("a failed SetUplinks must not change the map")
		}
	}
}

// Two independent sources describe the same synthetic switch. Wherever both can
// express a value, the rendered EAV panel must be identical: that is what makes
// them usable as cross-checks of each other (docs/07 M2: compare against an
// independent observation). Differences are limited to what Mist cannot say
// (PoE searching/denied, admin state of ports it has no record for).
func TestMistAndCXRenderTheSamePanel(t *testing.T) {
	cx := Switch(snapshot(t), eavMap(t), at, time.Minute)

	b, err := os.ReadFile("../../testdata/mist/switch-ports.synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	var pf struct {
		Data struct {
			Results []mist.SwitchPort `json:"results"`
		} `json:"data"`
	}
	json.Unmarshal(b, &pf)
	b, _ = os.ReadFile("../../testdata/mist/switch-devices.synthetic.json")
	var df struct {
		Data []mist.SwitchStat `json:"data"`
	}
	json.Unmarshal(b, &df)
	mr, err := mist.NormalizeSwitch(df.Data, pf.Data.Results, "02:00:00:00:0c:01", expectedLayout(), "mist", at)
	if err != nil {
		t.Fatal(err)
	}
	ms := Switch(mr.Snapshot, eavMap(t), at, time.Minute)

	shared := []string{"port_idx", "is_uplink", "up", "speed", "enable", "rx_bytes", "tx_bytes", "poe_power"}
	for i := range cx.Rows {
		for _, k := range shared {
			cv, cOK := cx.Rows[i][k]
			mv, mOK := ms.Rows[i][k]
			if cOK != mOK || cv != mv {
				t.Errorf("port %v key %s: CX=%v(%v) Mist=%v(%v)", cx.Rows[i]["port_idx"], k, cv, cOK, mv, mOK)
			}
		}
	}
	// the documented difference: CX knows searching/denied, Mist does not
	if cx.Rows[2]["poe_enable"] != true || cx.Rows[2]["poe_good"] != false {
		t.Errorf("CX port 3 (searching): %v", cx.Rows[2])
	}
	if _, has := ms.Rows[2]["poe_good"]; has {
		t.Errorf("Mist cannot tell searching from absent; poe_good must be absent: %v", ms.Rows[2])
	}
}

func expectedLayout() []model.PortSpec { return aoscx.Layout24SR10() }

func TestDisconnectedMistSwitchRendersUnknown(t *testing.T) {
	b, _ := os.ReadFile("../../testdata/mist/switch-ports.synthetic.json")
	var pf struct {
		Data struct {
			Results []mist.SwitchPort `json:"results"`
		} `json:"data"`
	}
	json.Unmarshal(b, &pf)
	b, _ = os.ReadFile("../../testdata/mist/switch-devices.synthetic.json")
	var df struct {
		Data []mist.SwitchStat `json:"data"`
	}
	json.Unmarshal(b, &df)
	d := "disconnected"
	df.Data[0].Status = &d
	mr, _ := mist.NormalizeSwitch(df.Data, pf.Data.Results, "02:00:00:00:0c:01", expectedLayout(), "mist", at)
	if res := Switch(mr.Snapshot, eavMap(t), at, time.Minute); !res.Stale {
		t.Fatal("a switch Mist reports disconnected cannot vouch for its ports: the render must be stale")
	}
}

func TestAPMACAliasJoinsTheRealAPToItsPersona(t *testing.T) {
	pm := &PortMap{Persona: "p", Ports: []PortMapEntry{{Native: "1/1/1", Idx: 1}}, MACAlias: map[string]string{"02:aa:bb:cc:dd:01": "02:00:00:aa:00:07"}}
	snap := model.SwitchSnapshot{
		MACs:           []model.MACEntry{{MAC: "02:AA:BB:CC:DD:01", VLAN: 1, Port: "1/1/1"}, {MAC: "02:aa:bb:cc:dd:99", VLAN: 1, Port: "1/1/1"}},
		MACsKnown:      true,
		Neighbors:      []model.Neighbor{{Port: "1/1/1", ChassisID: "02:aa:bb:cc:dd:01", PortID: "eth0"}},
		NeighborsKnown: true,
	}
	res := Switch(snap, pm, time.Now(), time.Minute)
	rows := res.Rows[0]["mac_table"].([]map[string]any)
	if rows[0]["mac"] != "02:00:00:aa:00:07" || rows[1]["mac"] != "02:aa:bb:cc:dd:99" {
		t.Fatalf("%v", rows)
	}
	if res.LLDP[0]["chassis_id"] != "02:00:00:aa:00:07" || res.LLDP[0]["port_id"] != "eth0" {
		t.Fatalf("%v", res.LLDP)
	}
}

// poe_current is milliamps as a two-decimal string; AOS-CX measures amperes.
func TestPoECurrentIsMilliamps(t *testing.T) {
	row := map[string]any{}
	renderPoE(row, &model.PoE{Amps: model.Some(0.223), Volts: model.Some(54.99)})
	if row["poe_current"] != "223.00" {
		t.Fatalf("poe_current = %v", row["poe_current"])
	}
	row = map[string]any{}
	renderPoE(row, &model.PoE{})
	if _, has := row["poe_class"]; has {
		t.Fatal("a class that was not read was rendered")
	}
	renderPoE(row, &model.PoE{Class: model.Some(4)})
	if row["poe_class"] != "Class 4" {
		t.Fatalf("poe_class = %v", row["poe_class"])
	}
	delete(row, "poe_class")
	if _, has := row["poe_current"]; has {
		t.Fatal("an unmeasured current must be absent, not zero")
	}
}
