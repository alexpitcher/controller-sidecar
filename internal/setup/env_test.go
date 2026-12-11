package setup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/config"
)

func envMap(over map[string]string) func(string) string {
	m := map[string]string{
		EnvController: "192.0.2.50", EnvControllerKind: "isolated", EnvProdControllers: "192.0.2.60",
		EnvSwitchHost: "192.0.2.11", EnvSwitchPassword: "swpass", EnvSwitchPin: strings.Repeat("ab", 32),
		EnvMistToken: "misttoken", EnvMistAPMAC: "02:AA:BB:CC:DD:01",
	}
	for k, v := range over {
		m[k] = v
	}
	return func(k string) string { return m[k] }
}

// The environment alone yields the same kind of config the wizard writes: the
// REST version and the AP's site, model and address are discovered.
func TestFromEnvWritesAValidConfig(t *testing.T) {
	e, _ := env(t, "")
	r, err := FromEnv(context.Background(), e, envMap(map[string]string{EnvUplinkPorts: "1/1/25, 1/1/26"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(r, e.ConfigDir); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(e.ConfigDir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	sv, mi := cfg.Service, cfg.Sources.Mist
	if sv.DeviceIP != "192.0.2.11" || sv.APIP != "192.0.2.12" || !sv.AckIsolatedController || sv.ManagedCX || sv.AckWriteAccess {
		t.Fatalf("%+v", sv)
	}
	if cfg.Sources.AOSCX.APIVersion != "v10.17" || cfg.Sources.AOSCX.Username != "monitor" || mi.APMAC != "02aabbccdd01" || mi.SiteID != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("%+v %+v", cfg.Sources.AOSCX, mi)
	}
	if got := cfg.Personas.Switch.UplinkPorts; len(got) != 2 || got[1] != "1/1/26" || cfg.Controller.ProductionHosts[0] != "192.0.2.60" {
		t.Fatalf("%v %v", got, cfg.Controller.ProductionHosts)
	}
	if b, _ := os.ReadFile(filepath.Join(e.ConfigDir, "aoscx-password")); strings.TrimSpace(string(b)) != "swpass" {
		t.Fatalf("password file %q", b)
	}
	if cfg.Personas.Switch.Identity != "" || cfg.Personas.AP.Identity != "" {
		t.Fatalf("unset: the service decides the identity, got %q %q", cfg.Personas.Switch.Identity, cfg.Personas.AP.Identity)
	}

	// SIDECAR_IDENTITY=virtual keeps the virtual MACs; anything else is refused
	e2, _ := env(t, "")
	r, err = FromEnv(context.Background(), e2, envMap(map[string]string{EnvIdentity: "virtual"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(r, e2.ConfigDir); err != nil {
		t.Fatal(err)
	}
	if cfg, err = config.Load(filepath.Join(e2.ConfigDir, "config.yaml")); err != nil || cfg.Personas.Switch.Identity != "virtual" || cfg.Personas.AP.Identity != "virtual" {
		t.Fatalf("%v %+v", err, cfg)
	}
	e3, _ := env(t, "")
	if _, err = FromEnv(context.Background(), e3, envMap(map[string]string{EnvIdentity: "device"})); err == nil || !strings.Contains(err.Error(), EnvIdentity) {
		t.Fatalf("want a refusal naming the variable, got %v", err)
	}
}

// Without a pinned fingerprint nothing is trusted: the error shows the
// certificate the switch presented so a person can check it and set it.
func TestFromEnvRefusesUnpinnedSwitchAndShowsTheFingerprint(t *testing.T) {
	e, _ := env(t, "")
	_, err := FromEnv(context.Background(), e, envMap(map[string]string{EnvSwitchPin: ""}))
	if err == nil || !strings.Contains(err.Error(), strings.Repeat("ab", 32)) || !strings.Contains(err.Error(), EnvSwitchPin) {
		t.Fatalf("%v", err)
	}
}

func TestFromEnvReportsEveryProblemAndNeverGuessesTheControllerKind(t *testing.T) {
	e, _ := env(t, "")
	_, err := FromEnv(context.Background(), e, envMap(map[string]string{
		EnvControllerKind: "", EnvSwitchPassword: "", EnvWriteMode: "yes", EnvMistAPMAC: "", EnvManagementVLANs: "10",
	}))
	if err == nil {
		t.Fatal("accepted")
	}
	for _, want := range []string{EnvControllerKind, EnvSwitchPassword, EnvWriteMode, EnvMistAPMAC, EnvManagementVLANs} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %s in: %v", want, err)
		}
	}
	if _, err := FromEnv(context.Background(), e, envMap(map[string]string{EnvProdControllers: "192.0.2.50"})); err == nil {
		t.Fatal("a controller listed as production was accepted as isolated")
	}
}

func TestFromEnvLiveProductionWithSecretFiles(t *testing.T) {
	e, _ := env(t, "")
	pw := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(pw, []byte("filepass\nignored\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := FromEnv(context.Background(), e, envMap(map[string]string{
		EnvControllerKind: "production", EnvProdControllers: "", EnvSwitchPassword: "", EnvSwitchPassword + "_FILE": pw,
		EnvWriteMode: "live", EnvManageAP: "true", EnvManagementVLANs: "10,20",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(r, e.ConfigDir); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(e.ConfigDir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	sv := cfg.Service
	if !cfg.Production() || !sv.ManagedCX || !sv.ManagedAP || !sv.ManagedApply || !sv.AckWriteAccess || r.CXPass != "filepass" || len(cfg.Personas.Switch.ManagementVLANs) != 2 {
		t.Fatalf("%+v pass=%q", sv, r.CXPass)
	}
	if _, err := FromEnv(context.Background(), e, envMap(map[string]string{EnvSwitchPassword + "_FILE": pw})); err == nil {
		t.Fatal("a password given twice was accepted")
	}
}

func TestFromEnvRejectsAnAPMistDoesNotHaveOrCannotMatch(t *testing.T) {
	e, _ := env(t, "")
	if _, err := FromEnv(context.Background(), e, envMap(map[string]string{EnvMistAPMAC: "02aabbccdd09"})); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("%v", err)
	}
	if _, err := FromEnv(context.Background(), e, envMap(map[string]string{EnvMistAPMAC: "02aabbccdd02"})); err == nil || !strings.Contains(err.Error(), "AP99") {
		t.Fatalf("unsupported model: %v", err)
	}
}

// No switch at all: a Mist access point on its own is a complete configuration.
func TestFromEnvAccessPointOnly(t *testing.T) {
	e, _ := env(t, "")
	r, err := FromEnv(context.Background(), e, envMap(map[string]string{EnvSwitchHost: "", EnvSwitchPassword: "", EnvSwitchPin: ""}))
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(r, e.ConfigDir); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(e.ConfigDir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sources.AOSCX.Enabled || !cfg.Sources.Mist.Enabled || cfg.Service.DeviceIP != "" || cfg.Service.APIP != "192.0.2.12" || cfg.Service.ManagedCX {
		t.Fatalf("%+v %+v", cfg.Sources, cfg.Service)
	}
	if _, err := os.Stat(filepath.Join(e.ConfigDir, "aoscx-password")); err == nil {
		t.Fatal("a switch password file was written without a switch")
	}
	for name, over := range map[string]map[string]string{
		"nothing to show":              {EnvSwitchHost: "", EnvSwitchPassword: "", EnvSwitchPin: "", EnvMistToken: "", EnvMistAPMAC: ""},
		"switch setting, no switch":    {EnvSwitchHost: "", EnvSwitchPin: ""},
		"write mode, nothing to write": {EnvSwitchHost: "", EnvSwitchPassword: "", EnvSwitchPin: "", EnvWriteMode: "live"},
	} {
		if _, err := FromEnv(context.Background(), e, envMap(over)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
