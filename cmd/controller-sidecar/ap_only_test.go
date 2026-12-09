package main

import (
	"bytes"
	"context"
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
