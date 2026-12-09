package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/setup"
)

// run with no -config builds its config from the environment into the state
// directory, replaces it on every start, and an explicit -config still wins.
func TestRunConfigFromEnvironment(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	e := setup.Env{CXVersion: func(context.Context, string, string) (string, error) { return "v10.17", nil }}
	vars := map[string]string{
		setup.EnvController: "192.0.2.50", setup.EnvControllerKind: "isolated",
		setup.EnvSwitchHost: "192.0.2.11", setup.EnvSwitchPassword: "one", setup.EnvSwitchPin: strings.Repeat("ab", 32),
	}
	getenv := func(k string) string { return vars[k] }
	p, err := resolveRunConfig(context.Background(), "", state, e, getenv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err := config.Load(p); err != nil || cfg.Sources.Mist.Enabled || cfg.Service.DeviceIP != "192.0.2.11" {
		t.Fatalf("%v %+v", err, cfg)
	}
	if st, _ := os.Stat(filepath.Dir(p)); st.Mode().Perm() != 0o700 {
		t.Fatalf("config directory mode %v", st.Mode().Perm())
	}
	stale := filepath.Join(filepath.Dir(p), "mist-token")
	if err := os.WriteFile(stale, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	vars[setup.EnvSwitchPassword] = "two"
	if _, err := resolveRunConfig(context.Background(), "", state, e, getenv); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(filepath.Dir(p), "aoscx-password")); strings.TrimSpace(string(b)) != "two" {
		t.Fatalf("password not refreshed: %q", b)
	}
	if fileExists(stale) {
		t.Fatal("a secret no longer in the environment was left on disk")
	}
	// The switch does not answer the version lookup at a later start: the same
	// settings run on the last good config; changed settings are refused.
	e.CXVersion = func(context.Context, string, string) (string, error) { return "", errors.New("no route to host") }
	if got, err := resolveRunConfig(context.Background(), "", state, e, getenv); err != nil || got != p {
		t.Fatalf("unchanged settings and a failed lookup: %q %v", got, err)
	}
	vars[setup.EnvSwitchUser] = "other"
	if _, err := resolveRunConfig(context.Background(), "", state, e, getenv); err == nil {
		t.Fatal("changed settings ran on a config built from the old ones")
	}
	// Settings that are wrong (a write mode that does not exist) leave no secrets of earlier settings behind.
	vars[setup.EnvWriteMode] = "sometimes"
	if _, err := resolveRunConfig(context.Background(), "", state, e, getenv); err == nil || fileExists(filepath.Join(filepath.Dir(p), "aoscx-password")) {
		t.Fatalf("refused settings kept the earlier secrets on disk (err %v)", err)
	}
	delete(vars, setup.EnvWriteMode)
	if got, _ := resolveRunConfig(context.Background(), "/x/config.yaml", state, e, getenv); got != "/x/config.yaml" {
		t.Fatalf("explicit -config did not win: %s", got)
	}
}
