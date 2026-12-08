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

func labConfigFor(t *testing.T, informURL string) string {
	t.Helper()
	b, _ := os.ReadFile("../../config.lab.example.yaml")
	p := filepath.Join(t.TempDir(), "lab.yaml")
	os.WriteFile(p, []byte(strings.Replace(string(b), "http://192.0.2.10:8080/inform", informURL, 1)), 0o600)
	return p
}

// The M0-gate behaviour docs/07 asks for: "survives restart and reconnection".
func TestLabRestartKeepsBothDevicesAdopted(t *testing.T) {
	mini := newMini(t)
	o := apOpts(t)
	o.ConfigPath = labConfigFor(t, mini.srv.URL+"/inform")
	o.StateDir = filepath.Join(t.TempDir(), "state")
	o.Duration = 2 * time.Second

	var out1 bytes.Buffer
	if err := runLab(context.Background(), o, &out1); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if !strings.Contains(out1.String(), "adoption state persisted in") {
		t.Errorf("banner must say state is persisted:\n%s", out1.String())
	}
	firstSwitch, firstAP := mini.defaultInforms("USWF001"), mini.defaultInforms("UAPA697")
	if firstSwitch == 0 || firstAP == 0 {
		t.Fatalf("each device must have asked to be adopted on its first run (%d, %d)", firstSwitch, firstAP)
	}

	// files exist, private, and hold both devices
	ents, err := os.ReadDir(o.StateDir)
	if err != nil || len(ents) != 2 {
		t.Fatalf("want two state files, got %v %v", ents, err)
	}
	for _, e := range ents {
		fi, _ := e.Info()
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v", e.Name(), fi.Mode().Perm())
		}
	}

	// "restart the sidecar": same state dir, same identities, same controller
	var out2 bytes.Buffer
	if err := runLab(context.Background(), o, &out2); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if mini.defaultInforms("USWF001") != firstSwitch || mini.defaultInforms("UAPA697") != firstAP {
		t.Fatalf("after a restart neither device may ask to be adopted again (default-key informs: switch %d->%d, ap %d->%d); that would create duplicate devices",
			firstSwitch, mini.defaultInforms("USWF001"), firstAP, mini.defaultInforms("UAPA697"))
	}
	for _, m := range []string{"USWF001", "UAPA697"} {
		if mini.latestModel(m)["default"] == true {
			t.Errorf("%s reported itself as default/pending after the restart", m)
		}
	}
	if !strings.Contains(out2.String(), "state=CONNECTED") {
		t.Errorf("second run must reconnect without re-adoption:\n%s", out2.String())
	}
}

func TestLabWithoutStateDirReAdoptsEveryRun(t *testing.T) {
	mini := newMini(t)
	o := goodOpts(t)
	o.ConfigPath = labConfigFor(t, mini.srv.URL+"/inform")
	o.Duration = 1500 * time.Millisecond
	runLab(context.Background(), o, &bytes.Buffer{})
	n := mini.defaultInforms("USWF001")
	runLab(context.Background(), o, &bytes.Buffer{})
	if mini.defaultInforms("USWF001") <= n {
		t.Fatal("without -state-dir the previous behaviour (re-adopt after restart) must be unchanged")
	}
}

func TestLabRefusesAnInsecureStateDir(t *testing.T) {
	mini := newMini(t)
	o := goodOpts(t)
	o.ConfigPath = labConfigFor(t, mini.srv.URL+"/inform")
	dir := filepath.Join(t.TempDir(), "open")
	os.Mkdir(dir, 0o755)
	os.Chmod(dir, 0o755)
	o.StateDir, o.Duration = dir, time.Second
	if err := runLab(context.Background(), o, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "chmod 700") {
		t.Fatalf("a world-accessible state directory must be refused: %v", err)
	}
}

func TestLabRefusesCorruptState(t *testing.T) {
	mini := newMini(t)
	o := goodOpts(t)
	o.ConfigPath = labConfigFor(t, mini.srv.URL+"/inform")
	dir := filepath.Join(t.TempDir(), "state")
	os.Mkdir(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "02-00-00-aa-00-07.json"), []byte("garbage"), 0o600) // goodOpts' switch MAC
	o.StateDir, o.Duration = dir, time.Second
	if err := runLab(context.Background(), o, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "unusable") {
		t.Fatalf("corrupt state must fail closed rather than create a duplicate device: %v", err)
	}
}
