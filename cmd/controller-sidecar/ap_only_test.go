package main

import (
	"bytes"
	"context"
	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An access point with no switch configured: the AP persona adopts and reports,
// and no switch device is ever shown to the controller.
func TestAccessPointOnItsOwnAdoptsAndNoSwitchIsShown(t *testing.T) {
	mini := newMini(t)
	cfgPath := filepath.Join(t.TempDir(), "lab.yaml")
	b, _ := os.ReadFile("../../config.lab.example.yaml")
	os.WriteFile(cfgPath, []byte(strings.Replace(string(b), "http://192.0.2.10:8080/inform", mini.srv.URL+"/inform", 1)), 0o600)

	o := apOpts(t)
	o.ConfigPath, o.Duration = cfgPath, 2500*time.Millisecond
	o.NoSwitch, o.FixturePath, o.MapPath, o.IP = true, "", "", ""

	var out bytes.Buffer
	if err := runLab(context.Background(), o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "access point only") {
		t.Errorf("banner:\n%s", out.String())
	}
	ap := mini.latestModel("UAPA697")
	if ap == nil || ap["default"] == true {
		t.Fatalf("the AP persona must adopt on its own; saw models %v", mini.byModel)
	}
	if rt, _ := ap["radio_table"].([]any); len(rt) != 3 {
		t.Fatalf("radio_table rows = %d", len(rt))
	}
	for m := range mini.byModel {
		if m != "UAPA697" {
			t.Errorf("a device other than the AP informed: %s", m)
		}
	}
}

// run accepts a config with only a Mist access point, and refuses switch writes without a switch.
func TestRunWithOnlyAnAccessPoint(t *testing.T) {
	cfg, p := runCfg(t, func(s string) string {
		s = strings.Replace(s, "REPLACE_WITH_AP47_MAC", "5c5b358e6fea", 1)
		s = strings.Replace(s, "REPLACE_WITH_SITE_UUID", "96c348a9-d6d7-4732-b4f5-23350a2843cd", 1)
		return strings.Replace(s, "enabled: false\n    base_url: \"https://api.mist.com\"", "enabled: true\n    base_url: \"https://api.mist.com\"", 1)
	})
	rf := runFlags{Config: p, StateDir: filepath.Join(t.TempDir(), "state"), MappingDir: "../../mapping", APIP: "192.0.2.12", Metrics: "off", AckIsolated: true, AckReadOnly: true}
	o, err := runOptsFromConfig(cfg, rf)
	if err != nil || !o.NoSwitch || !o.WithAP || !o.LiveMist || o.LiveAOSCX {
		t.Fatalf("%v %+v", err, o)
	}
	rf.CXManaged = true
	if _, err := runOptsFromConfig(cfg, rf); err == nil {
		t.Fatal("switch writes without a switch were accepted")
	}
}

// The two lab experiments for an access point that stands alone (docs/11,
// 2026-12-11: a controller showed no wired link for such a persona): without
// them the inform is what that run sent (the profile's media name, no
// if_table); with them the media name is the one given and an if_table holds
// the access point's own eth0, and still no lldp_table.
func TestAPOnlyExperimentsChangeOnlyWhatTheyName(t *testing.T) {
	run := func(media string, ifTable bool) map[string]any {
		mini := newMini(t)
		cfgPath := filepath.Join(t.TempDir(), "lab.yaml")
		b, _ := os.ReadFile("../../config.lab.example.yaml")
		src := strings.Replace(string(b), "http://192.0.2.10:8080/inform", mini.srv.URL+"/inform", 1)
		src = strings.Replace(src, `unifi_model: "E7"`, `unifi_model: "U6-Enterprise"`, 1)
		os.WriteFile(cfgPath, []byte(src), 0o600)
		o := apOpts(t)
		o.ConfigPath, o.Duration = cfgPath, 2500*time.Millisecond
		o.NoSwitch, o.FixturePath, o.MapPath, o.IP = true, "", "", ""
		o.ExpAPMedia, o.ExpAPIfTable = media, ifTable
		var out bytes.Buffer
		if err := runLab(context.Background(), o, &out); err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
		ap := mini.latestModel("U6ENT")
		if ap == nil || ap["default"] == true {
			t.Fatalf("the persona must adopt; saw %v", mini.byModel)
		}
		return ap
	}
	mediaOf := func(ap map[string]any) string {
		pt, _ := ap["port_table"].([]any)
		if len(pt) == 0 {
			t.Fatal("no port_table")
		}
		m, _ := pt[0].(map[string]any)["media"].(string)
		return m
	}

	plain := run("", false)
	if mediaOf(plain) != "2.5GbE" || plain["if_table"] != nil || plain["lldp_table"] != nil {
		t.Fatalf("without the experiments: media %q if_table %v lldp_table %v", mediaOf(plain), plain["if_table"], plain["lldp_table"])
	}
	defer emu.OverridePorts("U6ENT", 1, 64, "2.5GbE", 0) // the override is process-wide: put the profile's value back

	exp := run("2.5GE", true)
	if mediaOf(exp) != "2.5GE" {
		t.Errorf("media %q", mediaOf(exp))
	}
	ift, _ := exp["if_table"].([]any)
	if len(ift) != 1 || exp["lldp_table"] != nil {
		t.Fatalf("if_table %v lldp_table %v", exp["if_table"], exp["lldp_table"])
	}
	row := ift[0].(map[string]any)
	if row["name"] != "eth0" || row["up"] != true || row["speed"] != float64(1000) || row["mac"] != "02:00:00:aa:00:08" {
		t.Errorf("if_table row %v", row)
	}
}
