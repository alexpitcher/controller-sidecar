package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/config"
)

func runCfg(t *testing.T, edit func(string) string) (*config.Config, string) {
	t.Helper()
	b, _ := os.ReadFile("../../config.lab.example.yaml")
	p := filepath.Join(t.TempDir(), "c.yaml")
	os.WriteFile(p, []byte(edit(string(b))), 0o600)
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, p
}

func TestRunDerivesTheHarnessFromTheConfig(t *testing.T) {
	cfg, p := runCfg(t, func(s string) string {
		s = strings.Replace(s, "enabled: false\n    base_url: \"https://cx-test.example.invalid\"", "enabled: true\n    base_url: \"https://cx-test.example.invalid\"", 1)
		s = strings.Replace(s, "REPLACE_WITH_AP47_MAC", "5c5b358e6fea", 1)
		s = strings.Replace(s, "REPLACE_WITH_SITE_UUID", "96c348a9-d6d7-4732-b4f5-23350a2843cd", 1)
		return strings.Replace(s, "enabled: false\n    base_url: \"https://api.mist.com\"", "enabled: true\n    base_url: \"https://api.mist.com\"", 1)
	})
	dir := t.TempDir()
	rf := runFlags{Config: p, StateDir: filepath.Join(dir, "state"), MappingDir: "../../mapping", DeviceIP: "192.0.2.11", APIP: "192.0.2.12", Metrics: "127.0.0.1:9109",
		AckIsolated: true, AckUnadopted: true, AckReadOnly: true}
	o, err := runOptsFromConfig(cfg, rf)
	if err != nil {
		t.Fatal(err)
	}
	if !o.LiveAOSCX || !o.WithAP || !o.LiveMist || o.IP != "192.0.2.11" || o.APIP != "192.0.2.12" || o.MetricsAddr != "127.0.0.1:9109" {
		t.Fatalf("%+v", o)
	}
	if !strings.HasSuffix(o.MapPath, "cx6300m-24sr10-to-eav-xg-24-poe.yaml") {
		t.Fatalf("map %s", o.MapPath)
	}
	// the seed is created once, 0600, and stable
	b1, _ := os.ReadFile(o.SeedFile)
	st, _ := os.Stat(o.SeedFile)
	if st.Mode().Perm() != 0o600 || len(b1) < 16 {
		t.Fatalf("seed %v len %d", st.Mode().Perm(), len(b1))
	}
	o2, err := runOptsFromConfig(cfg, rf)
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := os.ReadFile(o2.SeedFile)
	if string(b1) != string(b2) {
		t.Fatal("the identity seed must be stable across starts")
	}
	if sd, _ := os.Stat(rf.StateDir); sd.Mode().Perm() != 0o700 {
		t.Fatalf("state dir mode %v", sd.Mode().Perm())
	}
	rf.Metrics = "off"
	if o3, _ := runOptsFromConfig(cfg, rf); o3.MetricsAddr != "" {
		t.Fatal("metrics can be switched off")
	}
}

func TestRunRefusesWithoutALiveSourceOrAddresses(t *testing.T) {
	cfg, p := runCfg(t, func(s string) string { return s })
	rf := runFlags{Config: p, StateDir: t.TempDir(), MappingDir: "../../mapping", DeviceIP: "192.0.2.11"}
	if _, err := runOptsFromConfig(cfg, rf); err == nil || !strings.Contains(err.Error(), "run needs a live source") {
		t.Fatalf("a config with no live source is for `lab`: %v", err)
	}
	cfg2, p2 := runCfg(t, func(s string) string {
		return strings.Replace(s, "enabled: false\n    base_url: \"https://cx-test.example.invalid\"", "enabled: true\n    base_url: \"https://cx-test.example.invalid\"", 1)
	})
	if _, err := runOptsFromConfig(cfg2, runFlags{Config: p2, StateDir: t.TempDir(), MappingDir: "../../mapping"}); err == nil || !strings.Contains(err.Error(), "-device-ip") {
		t.Fatalf("%v", err)
	}
	if err := runMain([]string{"-config", p2, "-device-ip", "192.0.2.11"}); err == nil {
		t.Fatal("run without the acknowledgements must refuse (planLab does)")
	}
}

func TestStateDirOwnedByUsButTooOpenIsTightened(t *testing.T) {
	cfg, p := runCfg(t, func(s string) string {
		s = strings.Replace(s, "enabled: false\n    base_url: \"https://cx-test.example.invalid\"", "enabled: true\n    base_url: \"https://cx-test.example.invalid\"", 1)
		s = strings.Replace(s, "REPLACE_WITH_AP47_MAC", "5c5b358e6fea", 1)
		s = strings.Replace(s, "REPLACE_WITH_SITE_UUID", "96c348a9-d6d7-4732-b4f5-23350a2843cd", 1)
		return strings.Replace(s, "enabled: false\n    base_url: \"https://api.mist.com\"", "enabled: true\n    base_url: \"https://api.mist.com\"", 1)
	})
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil { // defeat the umask
		t.Fatal(err)
	}
	rf := runFlags{Config: p, StateDir: dir, MappingDir: "../../mapping", DeviceIP: "192.0.2.11", APIP: "192.0.2.12", Metrics: "off",
		AckIsolated: true, AckUnadopted: true, AckReadOnly: true}
	if _, err := runOptsFromConfig(cfg, rf); err != nil {
		t.Fatal(err)
	}
	if sd, _ := os.Stat(dir); sd.Mode().Perm() != 0o700 {
		t.Fatalf("state dir mode %v, want 0700", sd.Mode().Perm())
	}
}
