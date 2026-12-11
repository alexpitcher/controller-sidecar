package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// autoLiveOpts is a `lab -live-aoscx` start with the persona chosen from the
// switch and a state directory, so its sessions are saved as the service's are.
func autoLiveOpts(t *testing.T, sw *liveSwitch, informURL string, edit func(string) string) labOpts {
	t.Helper()
	o := goodOpts(t)
	o.ConfigPath = writeLiveConfig(t, sw, informURL)
	b, _ := os.ReadFile(o.ConfigPath)
	c := strings.Replace(string(b), `unifi_model: "EAV-XG-24-PoE"`, `unifi_model: "auto"`, 1)
	if edit != nil {
		c = edit(c)
	}
	if err := os.WriteFile(o.ConfigPath, []byte(c), 0o600); err != nil {
		t.Fatal(err)
	}
	o.FixturePath, o.MapPath, o.LiveAOSCX, o.AckReadOnly = "", "", true, true
	o.StateDir = t.TempDir()
	if err := os.Chmod(o.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	o.pollInterval, o.Duration = 100*time.Millisecond, 300*time.Millisecond
	return o
}

// nothingLeftOpen: the start logged in at least once, logged out as often, and
// no session is left in the saved sessions.
func nothingLeftOpen(t *testing.T, sw *liveSwitch, stateDir string) {
	t.Helper()
	in, out := sw.count("POST /rest/v10.18/login"), sw.count("POST /rest/v10.18/logout")
	if in == 0 || in != out {
		t.Errorf("%d login(s) and %d logout(s): a refused start must log out of every session it opened", in, out)
	}
	var saved []any
	if b, err := os.ReadFile(filepath.Join(stateDir, "aoscx-sessions.json")); err == nil {
		_ = json.Unmarshal(b, &saved)
	}
	if len(saved) != 0 {
		t.Errorf("%d session(s) left in aoscx-sessions.json", len(saved))
	}
}

// A start that is refused after it logged in to the switch logs out again and
// leaves no saved session, whichever check refused it. AOS-CX gives a user six
// REST sessions with a 20-minute idle timeout: a few refused starts that
// stayed logged in would use them up.
func TestRefusedStartLogsOutOfTheSwitch(t *testing.T) {
	cage := map[string]any{"type": "system", "admin_state": "up", "link_state": "down", "hw_intf_info": map[string]any{"connector": "SFP+", "max_speed": "10000"}}
	cages := map[string]any{}
	for i := 26; i <= 40; i++ {
		cages["1/1/"+itoa(i)] = cage
	}
	for name, c := range map[string]struct {
		sw      func(*liveSwitch)
		cfg     func(string) string
		opts    func(*labOpts)
		inform  string
		wantErr string
	}{
		"the catalog refuses the switch": {
			sw:      func(l *liveSwitch) { l.extraIfaces = cages },
			wantErr: "allow_medium_mismatch",
		},
		"an option is refused after the switch was read": {
			opts:    func(o *labOpts) { o.APIP = "10.0.0.10" },
			wantErr: "without -with-ap",
		},
		"the identity cannot be settled": {
			opts: func(o *labOpts) {
				seed := filepath.Join(o.StateDir, "seed")
				os.WriteFile(seed, []byte("short"), 0o600)
				o.MAC, o.SeedFile = "", seed
			},
			wantErr: "seed",
		},
		"the controller is refused": {
			cfg: func(c string) string {
				return strings.Replace(c, "production_hosts: []", `production_hosts: ["192.0.2.10"]`, 1)
			},
			wantErr: "production controller",
		},
	} {
		t.Run(name, func(t *testing.T) {
			sw := newLiveSwitch(t)
			if c.sw != nil {
				c.sw(sw)
			}
			o := autoLiveOpts(t, sw, "http://192.0.2.10:8080/inform", c.cfg)
			if c.opts != nil {
				c.opts(&o)
			}
			var out bytes.Buffer
			err := runLab(context.Background(), o, &out)
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("want a refusal mentioning %q, got %v\n%v", c.wantErr, err, sw.log)
			}
			nothingLeftOpen(t, sw, o.StateDir)
		})
	}
}

// A panic that passes through the run after the plan is made still logs out.
func TestPanicAfterLoginLogsOutOfTheSwitch(t *testing.T) {
	sw := newLiveSwitch(t)
	mini := newMini(t)
	o := autoLiveOpts(t, sw, mini.srv.URL+"/inform", nil)
	afterPlanHook = func() { panic("test panic") }
	defer func() { afterPlanHook = nil }()
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the hook did not panic")
			}
		}()
		_ = runLab(context.Background(), o, &bytes.Buffer{})
	}()
	nothingLeftOpen(t, sw, o.StateDir)
}

// A run that starts and ends normally still logs in and out once each: the
// logout on the way out is not doubled.
func TestNormalRunLogsOutOnce(t *testing.T) {
	sw := newLiveSwitch(t)
	mini := newMini(t)
	o := autoLiveOpts(t, sw, mini.srv.URL+"/inform", nil)
	var out bytes.Buffer
	if err := runLab(context.Background(), o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	nothingLeftOpen(t, sw, o.StateDir)
	if n := sw.count("POST /rest/v10.18/logout"); n != 1 {
		t.Errorf("%d logouts, want 1", n)
	}
}

// `run` takes the state directory before anything else: a second instance on
// it is refused without a request to the switch.
func TestStateDirInUseIsRefusedBeforeAnyLogin(t *testing.T) {
	sw := newLiveSwitch(t)
	o := autoLiveOpts(t, sw, "http://192.0.2.10:8080/inform", nil)
	cr, err := startCrashReporting(o.StateDir, o.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	defer cr.unlock()
	err = runMain([]string{"-config", o.ConfigPath, "-state-dir", o.StateDir, "-device-ip", "10.0.0.9", "-metrics-addr", "off"})
	if !errors.Is(err, errStateDirInUse) {
		t.Fatalf("want errStateDirInUse, got %v", err)
	}
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if len(sw.log) != 0 {
		t.Errorf("requests reached the switch: %v", sw.log)
	}
}

// probe-shape prints no values. A small map keyed by an address (a virtual
// AOS-CX switch lists a neighbour's MAC as a key under an interface) printed
// that address; and a subsystem name such as "chassis,1" was split in two.
func TestProbeShapeHidesAddressKeysAndKeepsSubsystemNames(t *testing.T) {
	var v any
	json.Unmarshal([]byte(`{"lldp_network_port_client_info":{"02:aa:bb:cc:dd:ee":{"x":1}},"by_ip":{"192.0.2.7":true},"name":"a"}`), &v)
	text := strings.Join(shapeLines(v), "\n")
	if strings.Contains(text, "02:aa") || strings.Contains(text, "192.0.2.7") || !strings.Contains(text, "$.lldp_network_port_client_info.*.x number") || !strings.Contains(text, "$.name string") {
		t.Errorf("shape:\n%s", text)
	}
	got := shapePaths("system/subsystems/chassis,1, system/interfaces/ubt,system/subsystems/line_card,1/1?depth=1,system")
	want := []string{"system/subsystems/chassis,1", "system/interfaces/ubt", "system/subsystems/line_card,1/1?depth=1", "system"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("paths: %q", got)
	}
}
