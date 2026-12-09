package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/emu"
)

// ---- run report arithmetic ----

func TestRunReportMeasuresTimeInStateAndLongestConnected(t *testing.T) {
	t0 := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	r := newRunReport(t0)
	r.add("switch", "USWF001")
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	for _, step := range []struct {
		sec   int
		state string
	}{
		{0, "PENDING"}, {5, "PENDING"}, {10, "ADOPTING"}, {12, "CONNECTED"}, {100, "CONNECTED"},
		{112, "PENDING"}, // controller factory-reset it
		{120, "ADOPTING"}, {121, "CONNECTED"}, {300, "CONNECTED"},
	} {
		r.sample("switch", step.state, at(step.sec))
	}
	r.finish(at(310), func(string) map[string]int { return map[string]int{"noop": 12, "set-adopt": 2, "reboot": 1} })

	d := r.devs[0]
	if got := d.TimeInStateSec["PENDING"]; got != 10+8 {
		t.Errorf("PENDING = %v", got)
	}
	if got := d.TimeInStateSec["CONNECTED"]; got != 100+189 { // 12..112 and 121..310
		t.Errorf("CONNECTED = %v", got)
	}
	if d.LongestConnectedSec != 189 {
		t.Errorf("longest continuous CONNECTED = %v, want 189", d.LongestConnectedSec)
	}
	if len(d.Transitions) != 6 {
		t.Errorf("transitions = %d: %+v", len(d.Transitions), d.Transitions)
	}
	var out bytes.Buffer
	r.Text(&out, at(310))
	text := out.String()
	for _, want := range []string{"LAB RUN REPORT", "switch (USWF001)", "longest continuous CONNECTED: 3m9s", "non-routine controller commands seen", "reboot", "set-adopt",
		">= 1h0m0s continuously CONNECTED: NO", "REAL controller"} {
		if !strings.Contains(text, want) {
			t.Errorf("report text missing %q:\n%s", want, text)
		}
	}
	// the gate verdict flips when the evidence is there
	r2 := newRunReport(t0)
	r2.add("ap", "UAPA697")
	r2.sample("ap", "CONNECTED", t0)
	r2.finish(t0.Add(61*time.Minute), nil)
	var o2 bytes.Buffer
	r2.Text(&o2, t0.Add(61*time.Minute))
	if !strings.Contains(o2.String(), "continuously CONNECTED: YES") {
		t.Errorf("61 minutes connected must satisfy the 60 minute gate:\n%s", o2.String())
	}
	// unknown roles are ignored, never panic
	r2.sample("nobody", "CONNECTED", t0)
}

// ---- preflight ----

func listener(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln.Addr().String(), func() { ln.Close() }
}

func TestPreflight(t *testing.T) {
	addr, closeLn := listener(t)
	cfg := labConfigFor(t, "http://"+addr+"/inform")
	o := preflightOpts{ConfigPath: cfg, AckIsolated: true, DialTimeout: time.Second}

	var out bytes.Buffer
	if err := runPreflight(context.Background(), o, &out); err != nil {
		t.Fatalf("a valid lab setup must pass: %v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{"PASS  config validates", "PASS  mode: lab", "PASS  TCP connect", "USWF001", "UAPA697", "controller-db", "9.2.87", "production_hosts is empty", "nothing was sent"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}

	// nothing listening: FAIL and non-zero
	closeLn()
	out.Reset()
	err := runPreflight(context.Background(), o, &out)
	if err == nil || !strings.Contains(out.String(), "FAIL  cannot open a TCP connection") {
		t.Fatalf("an unreachable controller must fail: %v\n%s", err, out.String())
	}

	// refuses without the acknowledgement, before doing anything
	o.AckIsolated = false
	if err := runPreflight(context.Background(), o, &out); err == nil || !strings.Contains(err.Error(), "ack-isolated-controller") {
		t.Fatalf("%v", err)
	}
}

func TestPreflightRefusesProductionAndPublicAndWrongMode(t *testing.T) {
	addr, closeLn := listener(t)
	defer closeLn()
	host := addr[:strings.LastIndex(addr, ":")]
	base := labConfigFor(t, "http://"+addr+"/inform")
	b, _ := readFile(base)

	prod := filepath.Join(t.TempDir(), "prod.yaml")
	writeFile(t, prod, strings.Replace(b, "production_hosts: []", `production_hosts: ["`+host+`"]`, 1))
	var out bytes.Buffer
	if err := runPreflight(context.Background(), preflightOpts{ConfigPath: prod, AckIsolated: true, AckPub: true, DialTimeout: time.Second}, &out); err == nil || !strings.Contains(out.String(), "production controller") {
		t.Fatalf("a listed production controller must fail even with every acknowledgement:\n%s", out.String())
	}

	research := filepath.Join(t.TempDir(), "r.yaml")
	writeFile(t, research, strings.Replace(b, "mode: lab", "mode: research", 1))
	out.Reset()
	if err := runPreflight(context.Background(), preflightOpts{ConfigPath: research, AckIsolated: true, DialTimeout: time.Second}, &out); err == nil || !strings.Contains(out.String(), "need mode: lab") {
		t.Fatalf("research mode must fail: %s", out.String())
	}

	pub := filepath.Join(t.TempDir(), "p.yaml")
	writeFile(t, pub, strings.Replace(b, "http://"+addr+"/inform", "http://8.8.8.8:8080/inform", 1))
	out.Reset()
	if err := runPreflight(context.Background(), preflightOpts{ConfigPath: pub, AckIsolated: true, DialTimeout: 300 * time.Millisecond}, &out); err == nil || !strings.Contains(out.String(), "not on a private") {
		t.Fatalf("a public address must fail without the extra ack: %s", out.String())
	}
}

// ---- capture-check command ----

func TestCaptureCheckCommand(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cap")
	os.MkdirAll(dir, 0o700)
	var out bytes.Buffer
	if err := captureCheckMain([]string{dir}, &out); err == nil || !strings.Contains(err.Error(), "no capture") {
		t.Fatalf("an empty directory is an error, not a pass: %v", err)
	}
	clean := `{"mac":"02:aa:bb:cc:dd:ee","ip":"10.254.1.2"}` + "\n"
	os.WriteFile(filepath.Join(dir, "capture-20260101T000000Z.jsonl"), []byte(clean), 0o600)
	if err := captureCheckMain([]string{dir}, &out); err != nil || !strings.Contains(out.String(), "passed the share-check") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	dirty := `{"x":"` + "00:15:6d" + `:00:00:01"}` + "\n"
	os.WriteFile(filepath.Join(dir, "capture-20260101T000001Z.jsonl"), []byte(dirty), 0o600)
	out.Reset()
	err := captureCheckMain([]string{dir}, &out)
	if err == nil || !strings.Contains(err.Error(), "NOT safe to share") || strings.Contains(out.String(), "00:15:6d") {
		t.Fatalf("a dirty capture must fail without repeating the value: %v\n%s", err, out.String())
	}
	if err := captureCheckMain(nil, &out); err == nil {
		t.Error("usage error")
	}
}

// ---- a full lab run produces a report and a capture, both free of identifiers ----

func TestLabRunProducesReportAndSafeCapture(t *testing.T) {
	mini := newMini(t)
	o := apOpts(t)
	o.ConfigPath = labConfigFor(t, mini.srv.URL+"/inform")
	tmp := t.TempDir()
	o.CaptureDir = filepath.Join(tmp, "capture")
	o.ReportPath = filepath.Join(tmp, "report.json")
	o.Duration = 2500 * time.Millisecond

	var out bytes.Buffer
	if err := runLab(context.Background(), o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{"sanitized capture:", "LAB RUN REPORT", "switch (USWF001)", "ap (UAPA697)", "passed the share-check", "run report written", "continuously CONNECTED: NO"} {
		if !strings.Contains(text, want) {
			t.Errorf("lab output missing %q:\n%s", want, text)
		}
	}

	// the report: machine readable, both devices, adopted, replies counted, no identifiers
	rb, err := os.ReadFile(o.ReportPath)
	if err != nil {
		t.Fatal(err)
	}
	var rep struct {
		Devices []struct {
			Role              string             `json:"role"`
			TimeInState       map[string]float64 `json:"time_in_state_sec"`
			ControllerReplies map[string]int     `json:"controller_replies"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(rb, &rep); err != nil || len(rep.Devices) != 2 {
		t.Fatalf("report: %v\n%s", err, rb)
	}
	for _, d := range rep.Devices {
		if d.TimeInState["CONNECTED"] <= 0 || d.ControllerReplies["set-adopt"] < 1 {
			t.Errorf("%s: expected adoption in the report: %+v", d.Role, d)
		}
	}
	if st, _ := os.Stat(o.ReportPath); st.Mode().Perm() != 0o600 {
		t.Errorf("report mode %v", st.Mode().Perm())
	}
	ident := regexp.MustCompile(`(?i)([0-9a-f]{2}[:-]){5}[0-9a-f]{2}|\b\d{1,3}(\.\d{1,3}){3}\b`)
	if m := ident.FindString(string(rb)); m != "" {
		t.Errorf("the report must contain no MAC or IP address, found %q", m)
	}

	// the capture: passes the check and shows the exchange by role
	if err := captureCheckMain([]string{o.CaptureDir}, &bytes.Buffer{}); err != nil {
		t.Fatalf("the lab's own capture must pass capture-check: %v", err)
	}
	files, _ := filepath.Glob(filepath.Join(o.CaptureDir, "capture-*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("capture files: %v", files)
	}
	cb, _ := os.ReadFile(files[0])
	cs := string(cb)
	for _, leak := range []string{"02:00:00:aa:00:07", "02:00:00:aa:00:08", "10.0.0.9", "10.0.0.10", "00112233445566778899aabbccddeeff"} {
		if strings.Contains(cs, leak) {
			t.Errorf("the capture leaks %q", leak)
		}
	}
	for _, want := range []string{`"device":"switch"`, `"device":"ap"`, `"cmd":"set-adopt"`, `"radio_table"`, `"port_table"`, `"vap_table"`} {
		if !strings.Contains(cs, want) {
			t.Errorf("capture lacks %q", want)
		}
	}
	// the AP's observed SSID (from the replayed Mist example) is pseudonymized
	if strings.Contains(cs, "Live_demo_only") {
		t.Error("an SSID reached the capture")
	}
}

// A controller that stops answering must show up in the report and health as
// UNREACHABLE, not as CONNECTED (found in the first real M0 run).
func TestEffectiveStateShowsUnreachableController(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := dead.URL + "/inform"
	dead.Close() // nothing listens: every inform is a connection error

	e := emu.New(url, emu.WithInformInterval(10*time.Millisecond))
	mac := "02:00:00:aa:00:21"
	if err := e.Add(emu.DeviceSpec{MAC: mac, Model: "USXG24", IP: "192.0.2.21"}); err != nil {
		t.Skipf("spec not accepted in this form: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.Start(ctx)
	defer e.Stop()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := e.State(mac)
		if effectiveState(e, mac, st) == "UNREACHABLE" {
			// the periodic log line must say so too, not the adoption state
			if l := stateLine(e, mac); !strings.HasPrefix(l, "state=UNREACHABLE ") {
				t.Fatalf("the state line says %q while the controller is unreachable", l)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("a controller that refuses connections must make the device UNREACHABLE")
}

// Full-reply capture: the command schema is documentable (command name and
// fields visible), the adoption key is not, and the capture still passes the
// share-check. capture-commands lists non-noop commands in order.
func TestFullReplyCaptureAndCommandListing(t *testing.T) {
	mini := newMini(t)
	o := apOpts(t)
	o.ConfigPath = labConfigFor(t, mini.srv.URL+"/inform")
	o.CaptureDir = filepath.Join(t.TempDir(), "capture")
	o.CaptureFullReplies = true
	o.Duration = 2500 * time.Millisecond
	var out bytes.Buffer
	if err := runLab(context.Background(), o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "kept WHOLE") || !strings.Contains(out.String(), "LOCAL ONLY") {
		t.Fatalf("banner/check:\n%s", out.String())
	}
	var cmds bytes.Buffer
	if err := captureCommandsMain([]string{o.CaptureDir}, &cmds); err != nil {
		t.Fatal(err)
	}
	text := cmds.String()
	for _, want := range []string{`command="cmd"`, `"cmd": "set-adopt"`, "non-noop controller command(s)", `"uri"`} {
		if !strings.Contains(text, want) {
			t.Errorf("listing missing %q:\n%s", want, text)
		}
	}
	for _, leak := range []string{"00112233445566778899aabbccddeeff", "192.0.2.77"} {
		if strings.Contains(text, leak) {
			t.Errorf("listing leaks %q", leak)
		}
	}
	if err := captureCommandsMain(nil, &cmds); err == nil {
		t.Error("usage error")
	}
}

func TestCfgDiffListsAddedRemovedAndChangedKeys(t *testing.T) {
	prev := []string{"# switch", "switch.port.5.name=Port 5", "switch.port.2.poe.mode=auto", "switch.old=1"}
	cur := []string{"# switch", "switch.port.5.name=Desk", "switch.port.2.poe.mode=auto", "switch.port.5.disable=1", "# new"}
	add, rem, chg := cfgDiff(prev, cur)
	if strings.Join(add, "|") != "switch.port.5.disable=1|# new" || strings.Join(rem, "|") != "switch.old=1" || strings.Join(chg, "|") != "switch.port.5.name: Port 5 -> Desk" {
		t.Fatalf("add=%v rem=%v chg=%v", add, rem, chg)
	}
	if a, r, c := cfgDiff(cur, cur); len(a)+len(r)+len(c) != 0 {
		t.Fatalf("identical configs differ: %v %v %v", a, r, c)
	}
}

func TestCaptureCommandsCfgDiffOverAFullCapture(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cap")
	os.MkdirAll(dir, 0o700)
	line := func(ms int, dev string, cfg []string) string {
		b, _ := json.Marshal(map[string]any{"t_ms": ms, "device": dev, "dir": "controller->device", "local_only": true,
			"body": map[string]any{"_type": "setparam", "cfgversion": "v" + strings.Repeat("x", ms%3+1), "system_cfg": cfg}})
		return string(b)
	}
	body := strings.Join([]string{
		line(1, "switch", []string{"# switch", "switch.port.5.name=Port 5"}),
		line(2, "ap", []string{"# wireless", "radio.1.channel=auto"}),
		line(3, "switch", []string{"# switch", "switch.port.5.name=Desk"}),
		line(4, "ap", []string{"# wireless", "radio.1.channel=36"}),
		`{"t_ms":5,"device":"switch","dir":"controller->device","body":{"_type":"noop"}}`,
	}, "\n") + "\n"
	os.WriteFile(filepath.Join(dir, "capture-20260101T000000Z.jsonl"), []byte(body), 0o600)
	var out bytes.Buffer
	if err := captureCommandsMain([]string{"-cfg-diff", dir}, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"first system_cfg seen", "~ switch.port.5.name: Port 5 -> Desk", "~ radio.1.channel: auto -> 36", "4 setparam message(s)"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	if err := captureCommandsMain([]string{"-cfg-diff"}, &out); err == nil {
		t.Error("usage error")
	}
}
