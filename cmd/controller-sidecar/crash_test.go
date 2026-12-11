package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/central"
	"github.com/alexpitcher/controller-sidecar/internal/central/centraltest"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/hp1910/hp1910test"
	"github.com/alexpitcher/controller-sidecar/internal/junos/junostest"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/nokia/nokiatest"
	"github.com/alexpitcher/controller-sidecar/internal/obs"
	"github.com/alexpitcher/controller-sidecar/internal/poller"
	"github.com/alexpitcher/controller-sidecar/internal/render"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

// Fake identifiers of an invented site, used by the tests below.
const (
	fakeHost      = "core-sw-iden"
	fakeAddr      = "10.20.30.40"
	fakeSerial    = "CN12ABC345"
	fakeCommunity = "s3cr3t-community"
)

// crashConfig is a valid config with one hp1910 device whose community is in a
// file, informing nothing reachable.
func crashConfig(t *testing.T, dir string) string {
	t.Helper()
	cred := filepath.Join(dir, "community")
	if err := os.WriteFile(cred, []byte(fakeCommunity+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "config.yaml")
	text := `mode: lab
read_only: true
controller:
  inform_url: "http://127.0.0.1:1/inform"
  discovery: false
  production_controller_allowed: false
personas:
  switch:
    unifi_model: "auto"
    uplink_ports: ["8"]
    real_vendor: "hpe"
    real_model: "1910-24G"
sources:
  devices:
    - type: hp1910
      enabled: true
      credential_ref: "file:` + cred + `"
      poll_seconds: 45
      settings:
        address: "` + fakeAddr + `:161"
polling:
  aoscx_seconds: 30
  mist_seconds: 60
  backoff_on_429: true
telemetry:
  client_insights: false
  redact_sensitive_log_fields: true
`
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(p); err != nil {
		t.Fatalf("the test's config must be valid: %v", err)
	}
	return p
}

// The child of TestAPanicInAnyGoroutineLeavesACrashReport: a service run that
// logs, then panics in a goroutine no deferred function in main can see.
func TestCrashChild(t *testing.T) {
	dir := os.Getenv("SIDECAR_TEST_CRASH_DIR")
	if dir == "" {
		t.Skip("only run as a child process")
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	cr, err := startCrashReporting(filepath.Join(dir, "state"), cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "child:", err)
		os.Exit(3)
	}
	log.SetOutput(io.MultiWriter(os.Stderr, cr.tee))
	cfg, _ := config.Load(cfgPath)
	cr.configure(cfgPath, cfg)
	cr.setPersona("switch", "USMINI")
	cr.learn("hp1910", model.SwitchSnapshot{Hostname: fakeHost, Ports: []model.Port{{NativeID: "1", SFPSerial: fakeSerial, Description: "Idens desk"}}})
	log.Printf("hp1910: read %s at %s, transceiver %s, port 1 is \"Idens desk\"", fakeHost, fakeAddr, fakeSerial)
	log.Printf("heartbeat: switch=CONNECTED")
	go func() {
		panic(fmt.Sprintf("unexpected reply from %s (%s)", fakeHost, fakeAddr))
	}()
	time.Sleep(10 * time.Second)
	os.Exit(4)
}

func onlyCrashFile(t *testing.T, state, kind string) string {
	t.Helper()
	var got []crashFile
	for _, f := range crashFiles(state) {
		if f.Kind == kind {
			got = append(got, f)
		}
	}
	if len(got) != 1 {
		t.Fatalf("want one %s report, have %v", kind, crashFiles(state))
	}
	b, err := os.ReadFile(got[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func bundleOf(t *testing.T, state, cfgPath string) string {
	t.Helper()
	var out bytes.Buffer
	if err := bundleMain([]string{"-state-dir", state, "-config", cfgPath, "-metrics-addr", "127.0.0.1:1", "-o", "-"}, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// A panic in a goroutine kills the process whatever main defers. The runtime's
// output survives in the state directory, the next start files it as a report
// with what the run was and its last log lines, and the bundle shows it masked.
func TestAPanicInAnyGoroutineLeavesACrashReport(t *testing.T) {
	dir := t.TempDir()
	cfgPath := crashConfig(t, dir)
	state := filepath.Join(dir, "state")
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashChild$")
	cmd.Env = append(os.Environ(), "SIDECAR_TEST_CRASH_DIR="+dir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 {
		t.Fatalf("the child must die of its panic (exit 2): %v\n%s", err, stderr.String())
	}
	if !strings.Contains(stderr.String(), "panic: unexpected reply") {
		t.Fatalf("the panic must still reach standard error:\n%s", stderr.String())
	}

	// before the next start: the bundle already shows the runtime's output
	early := bundleOf(t, state, cfgPath)
	if !strings.Contains(early, "panic: unexpected reply from") || !strings.Contains(early, "TestCrashChild") {
		t.Fatalf("a bundle made before the restart lacks the panic:\n%s", early)
	}
	if strings.Contains(early, fakeHost) || strings.Contains(early, fakeAddr) {
		t.Fatalf("a bundle made before the restart must mask the runtime output:\n%s", early)
	}

	// the next start files the report
	cr, err := startCrashReporting(state, cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	defer cr.finish(nil, true)
	rep := onlyCrashFile(t, state, "panic")
	t.Logf("crash file:\n%s", rep)
	first, rest, _ := strings.Cut(rep, "\n")
	if !strings.Contains(first, "Masked as a bundle is") || !strings.Contains(first, "never read") {
		t.Errorf("the first line must say what the file is: %s", first)
	}
	head, raw, ok := strings.Cut(rest, "----- runtime output (masked) -----\n")
	if !ok {
		t.Fatalf("no runtime output:\n%s", rep)
	}
	for _, want := range []string{"version: " + version, "go: go", "started: ", "ended: ", "uptime: ", "hp1910 (switch, enabled, poll 45s", "settings: address", "personas: switch=USMINI",
		"what: panic: unexpected reply from", "heartbeat: switch=CONNECTED", "hp1910: read <host> at <address>, transceiver <serial>"} {
		if !strings.Contains(head, want) {
			t.Errorf("the report's own part lacks %q", want)
		}
	}
	// every goroutine's stack as the runtime wrote it, masked when it was filed:
	// the file on disk holds no identifier the service knew
	for _, want := range []string{"panic: unexpected reply from <host> (<address>)", "goroutine ", "TestCrashChild", "crash_test.go", "time.Sleep"} {
		if !strings.Contains(raw, want) {
			t.Errorf("the runtime output lacks %q", want)
		}
	}
	for _, never := range []string{fakeHost, fakeAddr, fakeSerial, fakeCommunity, "Idens desk"} {
		if strings.Contains(rep, never) {
			t.Errorf("%q is in the crash file on disk", never)
		}
	}
	if fileExists(filepath.Join(crashDir(state), "running.stack")) && func() bool { b, _ := os.ReadFile(filepath.Join(crashDir(state), "running.stack")); return len(b) > 0 }() {
		t.Error("the unmasked runtime output must not outlive the start that files it")
	}
	if l := cr.loop.Last; l == nil || l.Kind != "panic" || !fileExists(l.Report) {
		t.Errorf("the start must know how the previous run ended: %+v", l)
	}

	b := bundleOf(t, state, cfgPath)
	a := strings.Index(b, "===== crash reports")
	z := strings.Index(b, "===== doctor")
	if a < 0 || z < a {
		t.Fatalf("no crash section:\n%s", b)
	}
	t.Logf("bundle crash section:\n%s", b[a:z])
	for _, want := range []string{"-panic.txt", "panic: unexpected reply from <host> (<address>)", "goroutine ", "TestCrashChild", "personas: switch=USMINI",
		"device: hp1910 (switch, enabled, poll 45s", "telemetry: real_address=safe", "every line around a panic"} {
		if !strings.Contains(b, want) {
			t.Errorf("the bundle lacks %q", want)
		}
	}
	for _, never := range []string{fakeHost, fakeAddr, fakeSerial, fakeCommunity, "Idens desk"} {
		if strings.Contains(b, never) {
			t.Errorf("%q is in the bundle", never)
		}
	}
	// doctor says so
	var d bytes.Buffer
	doctorCrashes(state, time.Now(), func(string, ...any) { t.Error("doctor must not say all is well") },
		func(what, fix string) { fmt.Fprintln(&d, what, fix) }, func(string, ...any) {})
	if !strings.Contains(d.String(), "the service crashed") || !strings.Contains(d.String(), "bundle") {
		t.Errorf("doctor: %q", d.String())
	}
	// and the metrics
	reg := &obs.Registry{}
	registerProcess(reg)
	var m bytes.Buffer
	reg.WriteMetrics(&m)
	if !strings.Contains(m.String(), `sidecar_previous_run{ended="panic"} 1`) || !strings.Contains(m.String(), "sidecar_crashes_in_a_row 1") {
		t.Errorf("metrics:\n%s", m.String())
	}
}

// A fatal error is reported on the way out; the same one three times in a row
// is a crash loop and delays the next start; a changed config or a clean stop
// ends it. Old reports are removed.
func TestFatalErrorsAreReportedAndALoopBacksOff(t *testing.T) {
	dir := t.TempDir()
	cfgPath := crashConfig(t, dir)
	state := filepath.Join(dir, "state")
	for i := 1; i <= crashKeep+3; i++ {
		cr, err := startCrashReporting(state, cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := startCrashReporting(state, cfgPath); !errors.Is(err, errStateDirInUse) {
			t.Fatalf("a second instance on one state directory must be refused: %v", err)
		}
		wantWait := i > crashLoopAfter
		if d := startDelay(cr.loop, cr.facts.Fingerprint, time.Now()); (d > 0) != wantWait || d > crashBackoffMax {
			t.Fatalf("start %d: delay %s", i, d)
		}
		if d := startDelay(cr.loop, "another config", time.Now()); d != 0 {
			t.Fatalf("a changed config must start at once: %s", d)
		}
		cr.markStarted() // the service was up: what follows is a fatal error, not a refused start
		log.SetOutput(cr.tee)
		log.Printf("switch not readable yet at %s", fakeAddr)
		log.SetOutput(os.Stderr)
		cr.finish(fmt.Errorf("login to https://%s:%d refused for %s", fakeAddr, 4000+i, fakeHost), false)
	}
	files := crashFiles(state)
	if len(files) != crashKeep {
		t.Fatalf("%d reports kept, want %d", len(files), crashKeep)
	}
	rep, _ := os.ReadFile(files[0].Path)
	for _, want := range []string{"Masked as a bundle is", "what: error: login to https://<address>:", fmt.Sprintf("in a row: %d", crashKeep+3), "switch not readable yet at <address>"} {
		if !strings.Contains(string(rep), want) {
			t.Errorf("the fatal report lacks %q:\n%s", want, rep)
		}
	}
	if strings.Contains(string(rep), fakeAddr) {
		t.Errorf("address in the report:\n%s", rep)
	}
	var d bytes.Buffer
	doctorCrashes(state, time.Now(), func(string, ...any) {}, func(what, fix string) { fmt.Fprintln(&d, what) }, func(string, ...any) {})
	if !strings.Contains(d.String(), "crash loop") {
		t.Errorf("doctor must name the loop: %q", d.String())
	}
	// a waiting start can be stopped
	cr, _ := startCrashReporting(state, cfgPath)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := cr.backoff(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("backoff must wait and honour a stop: %v", err)
	}
	cr.finish(context.Canceled, true) // a clean stop
	if l := readLoop(crashDir(state)); l.Count != 0 {
		t.Fatalf("a clean stop ends the loop: %+v", l)
	}
	if fileExists(filepath.Join(crashDir(state), "running.json")) {
		t.Fatal("a clean stop leaves no marker")
	}
}

// A run that was killed leaves no stack; the next start says so.
func TestAKilledRunIsReportedAtTheNextStart(t *testing.T) {
	dir := t.TempDir()
	cfgPath := crashConfig(t, dir)
	state := filepath.Join(dir, "state")
	cr, err := startCrashReporting(state, cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cr.tee.Write([]byte("2026/12/10 heartbeat: last words\n"))
	// the process vanishes: no finish. Only its lock goes, as the kernel would do it.
	cr.tee.close()
	cr.stack.Close()
	cr.unlock()
	cr2, err := startCrashReporting(state, cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	defer cr2.finish(nil, true)
	rep := onlyCrashFile(t, state, "killed")
	if !strings.Contains(rep, "it was killed") || !strings.Contains(rep, "last words") {
		t.Fatalf("%s", rep)
	}
	if cr2.loop.Count != 0 {
		t.Fatalf("a kill is not a crash loop: %+v", cr2.loop)
	}
}

type panicWriter struct{ calls int }

func (p *panicWriter) Do(context.Context, writeguard.Op, bool) writeguard.Result {
	p.calls++
	panic("write transport broke on " + fakeHost)
}

// A panic on the write path is never recovered to carry on: the worker stops
// for the rest of the run, takes nothing more, and health says so.
func TestAWriteWorkerThatPanicsStopsAndFailsClosed(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	cr, err := startCrashReporting(state, crashConfig(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	defer cr.finish(nil, true)
	cr.learn("", model.SwitchSnapshot{Hostname: fakeHost})
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)

	pm, err := render.LoadPortMap("../../mapping/cx6300m-24sr10-to-eav-xg-24-poe.yaml")
	if err != nil {
		t.Fatal(err)
	}
	w := &panicWriter{}
	iw := newIntentWorker(pm, w, true, "")
	iw.device = swPersonaMAC
	iw.logf = func(string, ...any) {}
	reg := &obs.Registry{}
	registerIntent(reg, iw)
	done := make(chan struct{})
	go func() { iw.run(context.Background()); close(done) }()
	iw.Setstate(swPersonaMAC, setstate(map[string]any{"port_idx": 5.0, "name": "a"})) // baseline
	iw.Setstate(swPersonaMAC, setstate(map[string]any{"port_idx": 5.0, "name": "b"})) // a write: panics
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the worker must stop")
	}
	if !iw.stopped.Load() || w.calls != 1 {
		t.Fatalf("stopped=%v calls=%d", iw.stopped.Load(), w.calls)
	}
	before := iw.Counts()["dropped"]
	iw.Setstate(swPersonaMAC, setstate(map[string]any{"port_idx": 5.0, "name": "c"}))
	if iw.Counts()["dropped"] != before+1 || len(iw.ch) != 0 || w.calls != 1 {
		t.Fatalf("a stopped worker must take nothing more: dropped %d->%d queued %d calls %d", before, iw.Counts()["dropped"], len(iw.ch), w.calls)
	}
	if !strings.Contains(logged.String(), "WRITE WORKER STOPPED") || !strings.Contains(logged.String(), "not reverted") {
		t.Errorf("the log must say so:\n%s", logged.String())
	}
	var m bytes.Buffer
	reg.WriteMetrics(&m)
	if !strings.Contains(m.String(), `sidecar_write_worker_stopped{worker="switch"} 1`) {
		t.Errorf("metrics:\n%s", m.String())
	}
	rep := onlyCrashFile(t, state, "write-panic")
	if !strings.Contains(rep, "panicWriter") || strings.Contains(rep, fakeHost) {
		t.Errorf("the report must hold the stack, masked:\n%s", rep)
	}

	// the access point worker: the same rule
	aw := newAPWorker(panicAP{}, true, "", func(string, ...any) {})
	adone := make(chan struct{})
	go func() { aw.run(context.Background()); close(adone) }()
	on, off := true, false
	aw.enqueueAction(apAction{kind: "setparam", led: &on})  // baseline
	aw.enqueueAction(apAction{kind: "setparam", led: &off}) // a write: panics
	select {
	case <-adone:
	case <-time.After(5 * time.Second):
		t.Fatal("the AP worker must stop")
	}
	aw.enqueue("x")
	aw.enqueueAction(apAction{kind: "setparam", led: &on})
	if !aw.stopped.Load() || len(aw.ch) != 0 || len(aw.actCh) != 0 {
		t.Fatalf("the AP worker must take nothing more: stopped=%v queued=%d/%d", aw.stopped.Load(), len(aw.ch), len(aw.actCh))
	}

	// The change in progress may be half-applied: that outlives the run. The
	// next start warns and doctor says so, until the operator acknowledges it
	// or a run of ten minutes stops cleanly without a worker stopping.
	pending := func() string { return writeCheckText(state) }
	if !strings.Contains(pending(), "the switch write worker panicked") || !strings.Contains(pending(), "the ap write worker panicked") {
		t.Fatalf("both workers must be recorded: %q", pending())
	}
	cr.finish(nil, true) // the run in which it happened stops cleanly: not cleared
	if pending() == "" {
		t.Fatal("the run in which the worker panicked must not clear the warning")
	}
	logged.Reset()
	cr2, err := startCrashReporting(state, filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cr2.announce()
	if !strings.Contains(logged.String(), "WARNING: ") || !strings.Contains(logged.String(), "switch write worker panicked") || !strings.Contains(logged.String(), "-ack-write-check") {
		t.Errorf("the next start must warn:\n%s", logged.String())
	}
	var d bytes.Buffer
	doctorCrashes(state, time.Now(), func(string, ...any) {}, func(what, fix string) { fmt.Fprintln(&d, what, fix) }, func(string, ...any) {})
	if !strings.Contains(d.String(), "switch write worker panicked") || !strings.Contains(d.String(), "compare the device") {
		t.Errorf("doctor: %q", d.String())
	}
	cr2.finish(nil, true) // a short clean run: not cleared
	if pending() == "" {
		t.Fatal("a short run must not clear the warning")
	}
	cr3, _ := startCrashReporting(state, filepath.Join(dir, "config.yaml"))
	cr3.facts.Started = time.Now().Add(-writeCheckClearAfter - time.Minute)
	cr3.finish(errors.New("boom"), false) // a long run that ends on an error: not cleared
	if pending() == "" {
		t.Fatal("a run that ended on an error must not clear the warning")
	}
	cr4, _ := startCrashReporting(state, filepath.Join(dir, "config.yaml"))
	cr4.facts.Started = time.Now().Add(-writeCheckClearAfter - time.Minute)
	cr4.finish(nil, true) // a long clean run: the switch's warning goes, and the log says what that is worth
	if strings.Contains(pending(), "switch write worker") || !strings.Contains(logged.String(), "not proof") {
		t.Fatalf("a long clean run clears the switch's warning and says so: %q\n%s", pending(), logged.String())
	}
	// the access point's stays: nothing compares an access point with UniFi
	if !strings.Contains(pending(), "the ap write worker panicked") {
		t.Fatalf("only the operator clears the access point's warning: %q", pending())
	}
	var out bytes.Buffer
	if err := doctorMain([]string{"-state-dir", state, "-ack-write-check"}, &out); err != nil || pending() != "" {
		t.Fatalf("the acknowledgement clears it: %v %q", err, pending())
	}
}

// The operator's acknowledgement clears the warning at once.
func TestDoctorAcknowledgesAWriteCheck(t *testing.T) {
	state := t.TempDir()
	os.MkdirAll(crashDir(state), 0o700)
	os.WriteFile(writeCheckPath(state), []byte(`{"ap":{"stopped":"2026-12-10T10:00:00Z","version":"x"}}`), 0o600)
	var out bytes.Buffer
	if err := doctorMain([]string{"-state-dir", state, "-ack-write-check"}, &out); err != nil || !strings.Contains(out.String(), "acknowledged and cleared: the ap write worker panicked") {
		t.Fatalf("%v %s", err, out.String())
	}
	if writeCheckText(state) != "" {
		t.Fatal("not cleared")
	}
	out.Reset()
	if err := doctorMain([]string{"-state-dir", state, "-ack-write-check"}, &out); err != nil || !strings.Contains(out.String(), "nothing to acknowledge") {
		t.Fatalf("%v %s", err, out.String())
	}
}

type panicAP struct{}

func (panicAP) Radio(context.Context, string, string, string, bool) (string, error) { return "", nil }
func (panicAP) WLAN(context.Context, writeguard.WLANOp, bool) (string, error)       { return "", nil }
func (panicAP) LED(context.Context, bool, bool) (string, error)                     { panic("LED write broke") }
func (panicAP) Locate(context.Context, bool, bool) error                            { return nil }
func (panicAP) KickClient(context.Context, string, bool) error                      { return nil }
func (panicAP) SyncBlocked(context.Context, []string, bool) (bool, int, error)      { return false, 0, nil }

// A read that panics is a failed poll: reported with its stack, and the
// service keeps polling.
func TestAPanicInAReadIsContainedAndReported(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	cr, err := startCrashReporting(state, crashConfig(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	defer cr.finish(nil, true)
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	n := 0
	p := &poller.Poller[model.SwitchSnapshot]{Name: "hp1910", Interval: time.Millisecond, MaxBackoff: 2 * time.Millisecond,
		Fetch: func(context.Context) (model.SwitchSnapshot, error) {
			if n++; n == 2 {
				panic("bad table row from " + fakeHost)
			}
			return model.SwitchSnapshot{Hostname: fakeHost}, nil
		}}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	p.Run(ctx)
	if st := p.Status(); st.Panics != 1 || st.Successes < 2 {
		t.Fatalf("%+v", st)
	}
	rep := onlyCrashFile(t, state, "read-panic")
	if !strings.Contains(rep, "panic in the hp1910 read: bad table row from <host>") || !strings.Contains(rep, "crash_test.go") || strings.Contains(rep, fakeHost) {
		t.Errorf("%s", rep)
	}
	if !strings.Contains(logged.String(), "PANIC CONTAINED") {
		t.Errorf("log:\n%s", logged.String())
	}
	if cr.contained.Load() != 1 {
		t.Errorf("contained = %d", cr.contained.Load())
	}
}

// A bundle built after a run against the fake of EVERY registered connector
// holds none of that fake's identifiers or secrets, although the run logged
// everything it read. A connector registered without a case here fails the test.
func TestBundleHoldsNoIdentifierOfAnyRegisteredConnectorsFake(t *testing.T) {
	type fake struct {
		// settings, for a built-in type: its fake is not named by a config's
		// sources.devices entry, so the reader is built from these directly
		settings func(t *testing.T) connector.Settings
		prep     func(r connector.SwitchReader)
		cfg      func(t *testing.T) string // a config naming the fake
		never    []string                  // what must not be in the bundle
		expect   string                    // one identifier the snapshot must hold (the test is not empty)
	}
	noFake := map[string]string{} // a registered type with no fake run and the reason; none today
	plainCfg := func(t *testing.T) string {
		ex, _ := os.ReadFile("../../config.lab.example.yaml")
		p := filepath.Join(t.TempDir(), "config.yaml")
		os.WriteFile(p, ex, 0o600)
		return p
	}
	mistAP := func(t *testing.T) *httptest.Server {
		rd := func(name string, edit func(map[string]any)) []map[string]any {
			b, _ := os.ReadFile("../../testdata/mist/" + name)
			var f struct {
				Data []map[string]any `json:"data"`
			}
			json.Unmarshal(b, &f)
			edit(f.Data[0])
			return f.Data
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/stats/devices"):
				json.NewEncoder(w).Encode(rd("ap-device-stats.example.json", func(d map[string]any) { d["mac"] = "5c5b358e6fea" }))
			case strings.HasSuffix(r.URL.Path, "/stats/clients"):
				json.NewEncoder(w).Encode(rd("wireless-clients.example.json", func(d map[string]any) { d["last_seen"] = float64(time.Now().Unix()) }))
			default:
				w.Write([]byte("[]"))
			}
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	fakes := map[string]fake{
		// the built-in three, through the same registry: the TLS AOS-CX and the
		// Mist servers the other tests of this package already use
		"aoscx": {
			cfg: plainCfg,
			settings: func(t *testing.T) connector.Settings {
				l := newLiveSwitch(t)
				sum := sha256.Sum256(l.srv.Certificate().Raw)
				return connector.Settings{"base_url": l.srv.URL, "api_version": "v10.18", "username": "monitor", "password": "live-pw-123", "pinned_cert_sha256": hex.EncodeToString(sum[:])}
			},
			never: []string{"real-cx", "ap-live", "live-pw-123", "02:aa:00:00:00:01", "02:aa:00:00:00:fe", "192.0.2.20"}, expect: "real-cx",
		},
		"mist-switch": {
			cfg: plainCfg,
			settings: func(t *testing.T) connector.Settings {
				return connector.Settings{"base_url": newFakeMist(t).srv.URL, "token": testToken, "site_id": testSite, "mac": testSwitchMAC}
			},
			prep:  func(r connector.SwitchReader) { r.(*mist.SwitchReader).Layout = cxDefaultLayout() },
			never: []string{"sw-test", testToken, testSite, testSwitchMAC}, expect: "sw-test",
		},
		"mist-ap": {
			cfg: plainCfg,
			settings: func(t *testing.T) connector.Settings {
				return connector.Settings{"base_url": mistAP(t).URL, "token": "tok-1234567890", "site_id": testSite, "mac": "5c5b358e6fea", "include_names": "true"}
			},
			never:  []string{"Phoenix", "A0703200709E6", "192.168.95.3", "66.129.234.28", "android-9b228dc33690", "Live_demo_only", "10.100.0.47", "tok-1234567890", "5c5b358e6fea", "5c5b358298f2", testSite},
			expect: "Live_demo_only",
		},
		"aos-s": {
			cfg: func(t *testing.T) string {
				srv := fakeAOSS(t)
				ex, _ := os.ReadFile("../../config.lab.example.yaml")
				src := string(ex)
				a, z := strings.Index(src, "sources:"), strings.Index(src, "polling:")
				src = src[:a] + "sources:\n  devices:\n    - type: aos-s\n      enabled: true\n      base_url: \"" + srv.URL + "\"\n      api_version: \"v4\"\n" + src[z:]
				p := filepath.Join(t.TempDir(), "config.yaml")
				os.WriteFile(p, []byte(src), 0o600)
				return p
			},
			never: []string{"synthetic-2530", "synthetic-ap"}, expect: "synthetic-2530",
		},
		"hp1910": {
			cfg: func(t *testing.T) string {
				f := hp1910test.New(t, "JE006A")
				f.AddClients()
				dir := t.TempDir()
				cred := filepath.Join(dir, "community")
				os.WriteFile(cred, []byte(hp1910test.Community+"\n"), 0o600)
				ex, _ := os.ReadFile("../../config.lab.example.yaml")
				src := string(ex)
				a, z := strings.Index(src, "sources:"), strings.Index(src, "polling:")
				src = src[:a] + "sources:\n  devices:\n    - type: hp1910\n      enabled: true\n      credential_ref: \"file:" + cred + "\"\n      settings:\n        address: \"" + f.Addr() + "\"\n        client_tables: \"true\"\n" + src[z:]
				p := filepath.Join(dir, "config.yaml")
				os.WriteFile(p, []byte(src), 0o600)
				return p
			},
			never: []string{"lab-1910", hp1910test.Community, "a test device"}, expect: "lab-1910",
		},
		"junos": {
			cfg:    func(t *testing.T) string { return junosConfig(t, junostest.New(t)) },
			never:  []string{junostest.Hostname, junostest.Password, "synthetic-ap", "synthetic-core", "a test access point", "a test core switch", "SYNTHETICXCVR1", "192.0.2.21", "02:00:00:00:aa:01"},
			expect: junostest.Hostname,
		},
		"nokia-beacon": {
			cfg: func(t *testing.T) string {
				p := nokiaConfig(t, nokiatest.New(t).URL(), "http://127.0.0.1:1/inform")
				b, _ := os.ReadFile(p)
				os.WriteFile(p, bytes.Replace(b, []byte("      username:"), []byte("      settings:\n        include_names: \"true\"\n      username:"), 1), 0o600)
				return p
			},
			never: []string{nokiatest.RootSerial, "SERIAL_2", "beacon-1", "beacon-2", "SSID_1", "host-1", nokiatest.WiFiPass, nokiatest.AdminPass,
				nokiatest.Client24, nokiatest.Client5, nokiatest.BSSID24, nokiatest.RootMAC, "192.168.0.11", "192.168.0.12"},
			expect: "SSID_1",
		},
	}
	// Aruba Central, both generations: the access point through new Central,
	// the switch through Classic Central (its token state file is in the
	// fake's directory, not in the state directory the bundle is made from)
	centralCfg := func(typ, api, serial string) func(t *testing.T) string {
		return func(t *testing.T) string {
			f := centraltest.New(t, api)
			cred := filepath.Join(f.Dir, "client-secret")
			os.WriteFile(cred, []byte(centraltest.ClientCred+"\n"), 0o600)
			own := "        token_url: \"" + f.TokenURL() + "\"\n        include_names: \"true\"\n"
			if api == "classic" {
				seed := filepath.Join(f.Dir, "refresh-token")
				os.WriteFile(seed, []byte(centraltest.SeedRefresh+"\n"), 0o600)
				own = "        refresh_token_ref: \"file:" + seed + "\"\n        token_state_file: \"" + filepath.Join(f.Dir, "central-token.json") + "\"\n"
			}
			ex, _ := os.ReadFile("../../config.lab.example.yaml")
			src := string(ex)
			a, z := strings.Index(src, "sources:"), strings.Index(src, "polling:")
			src = src[:a] + "sources:\n  devices:\n    - type: " + typ + "\n      enabled: true\n      base_url: \"" + f.URL() + "\"\n      credential_ref: \"file:" + cred + "\"\n" +
				"      settings:\n        api: \"" + api + "\"\n        client_id: \"" + centraltest.ClientID + "\"\n        serial: \"" + serial + "\"\n" + own + src[z:]
			p := filepath.Join(f.Dir, "config.yaml")
			os.WriteFile(p, []byte(src), 0o600)
			return p
		}
	}
	centralNever := []string{centraltest.ClientCred, centraltest.SeedRefresh, "SYNTH-ACCESS-TOKEN", "SYNTH-REFRESH-TOKEN", centraltest.ClientID,
		centraltest.APSerial, centraltest.SwitchSerial, centraltest.APName, centraltest.SwitchName, centraltest.SSID, centraltest.GuestSSID,
		centraltest.HostName, centraltest.ClientIP, centraltest.APIP, centraltest.Client5, centraltest.BSSID5, centraltest.Radio5, centraltest.SwitchMAC,
		centraltest.NeighborName, "synthetic-desk", "02:00:00:5c:00:99"}
	fakes[central.VendorAP] = fake{cfg: centralCfg(central.VendorAP, "new", centraltest.APSerial), never: centralNever, expect: centraltest.SSID}
	fakes[central.VendorSwitch] = fake{cfg: centralCfg(central.VendorSwitch, "classic", centraltest.SwitchSerial), never: centralNever, expect: centraltest.SwitchName}

	aruba := func(typ string) fake {
		return fake{
			cfg: func(t *testing.T) string {
				p := arubaConfig(t, typ, newFakeAruba(t).srv.URL, "http://127.0.0.1:1/inform")
				b, _ := os.ReadFile(p)
				os.WriteFile(p, bytes.Replace(b, []byte("      settings:\n"), []byte("      settings:\n        include_names: \"true\"\n"), 1), 0o600)
				return p
			},
			never:  []string{"lab-ap-315", "lab-ap-other", "SYNTHETIC01", "lab-net", "lab-guest", "laptop-one", "192.0.2.101", "192.0.2.10", "example-password", "02:00:00:00:01:01"},
			expect: "lab-net",
		}
	}
	fakes["aruba-instant"], fakes["aruba-aos8"] = aruba("aruba-instant"), aruba("aruba-aos8")

	types := append(append([]string{}, connector.SwitchTypes()...), connector.APTypes()...)
	for _, typ := range types {
		f, ok := fakes[typ]
		if !ok {
			if noFake[typ] == "" {
				t.Errorf("connector %q is registered but this test has no fake run for it: add one, so that what it reads is known to be masked", typ)
			}
			continue
		}
		t.Run(typ, func(t *testing.T) {
			cfgPath := f.cfg(t)
			cfg, err := config.Load(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			state := filepath.Join(t.TempDir(), "state")
			cr, err := startCrashReporting(state, cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			log.SetOutput(cr.tee)
			defer log.SetOutput(os.Stderr)
			cr.configure(cfgPath, cfg)
			var dev config.Device
			for _, d := range cfg.Sources.Other {
				if d.Type == typ {
					dev = d
				}
			}
			var settings connector.Settings
			if f.settings != nil {
				settings = f.settings(t)
			} else if settings, err = deviceSettings(dev); err != nil {
				t.Fatal(err)
			}
			log.Printf("%s: settings %v", typ, settings) // the worst a careless log line could do
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			var raw []byte
			once := func(fetch func(context.Context) (any, error)) {
				p := &poller.Poller[any]{Name: typ, Interval: time.Hour, Fetch: fetch}
				pctx, stop := context.WithCancel(ctx)
				go p.Run(pctx)
				for pctx.Err() == nil {
					if v, ok := p.Latest(); ok {
						raw, _ = json.Marshal(v)
						log.Printf("%s: read %s", typ, raw)
						log.Printf("%s: read %+v", typ, v)
						break
					}
					if st := p.Status(); st.LastError != nil {
						t.Fatalf("the fake could not be read: %v", st.LastError)
					}
					time.Sleep(5 * time.Millisecond)
				}
				stop()
			}
			if slices.Contains(connector.SwitchTypes(), typ) {
				r, err := connector.NewSwitch(ctx, typ, settings)
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close(ctx)
				if f.prep != nil {
					f.prep(r)
				}
				id, err := r.Identify(ctx)
				if err != nil {
					t.Fatal(err)
				}
				log.Printf("%s: identity %+v", typ, id)
				once(func(ctx context.Context) (any, error) { return r.Fetch(ctx) })
			} else {
				r, err := connector.NewAP(ctx, typ, settings)
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close(ctx)
				if _, err := r.Identify(ctx); err != nil {
					t.Fatal(err)
				}
				once(func(ctx context.Context) (any, error) { return r.Fetch(ctx) })
			}
			if !bytes.Contains(raw, []byte(f.expect)) {
				t.Fatalf("the fake's snapshot does not hold %q, so this test would prove nothing:\n%s", f.expect, raw)
			}
			cr.markStarted()
			cr.finish(fmt.Errorf("%s: gave up after reading %s", typ, raw), false)
			log.SetOutput(os.Stderr)

			b := bundleOf(t, state, cfgPath)
			if !strings.Contains(b, typ+": read") || !strings.Contains(b, "-fatal.txt") {
				t.Fatalf("the bundle lacks the run's log or its crash report:\n%s", b)
			}
			for _, never := range f.never {
				if i := strings.Index(strings.ToLower(b), strings.ToLower(never)); i >= 0 {
					t.Errorf("%q is in the bundle: ...%s...", never, b[max(0, i-120):min(len(b), i+120)])
				}
			}
			// the files a user could also send by hand
			for _, name := range []string{"log/service.log"} {
				data, _ := os.ReadFile(filepath.Join(state, name))
				for _, never := range f.never {
					if bytes.Contains(bytes.ToLower(data), []byte(strings.ToLower(never))) {
						t.Errorf("%q is in %s", never, name)
					}
				}
			}
		})
	}
}

// "Both switches" means two instances: a second device of a kind is refused
// with what to do about it, whatever the two types are.
func TestASecondSwitchOrAccessPointIsRefusedWithWhatToDo(t *testing.T) {
	two := func(devices string) string {
		ex, _ := os.ReadFile("../../config.lab.example.yaml")
		src := string(ex)
		a, z := strings.Index(src, "sources:"), strings.Index(src, "polling:")
		p := filepath.Join(t.TempDir(), "config.yaml")
		os.WriteFile(p, []byte(src[:a]+"sources:\n  devices:\n"+devices+src[z:]), 0o600)
		return p
	}
	dev := func(typ string) string {
		return "    - type: " + typ + "\n      enabled: true\n      base_url: \"https://192.0.2.20\"\n      api_version: \"v4\"\n      settings:\n        address: \"192.0.2.21:161\"\n"
	}
	// the same type twice: refused when the config is read
	_, err := config.Load(two(dev("hp1910") + dev("hp1910")))
	for _, want := range []string{"a second \"hp1910\" device", "its own state directory", "its own health port", "docs/22-container.md"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("config.Load: %v; want %q", err, want)
		}
	}
	// two switches of different types: refused by run, not half-served
	p := two(dev("hp1910") + dev("aos-s"))
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	_, err = runOptsFromConfig(cfg, runFlags{Config: p, StateDir: t.TempDir(), MappingDir: "../../mapping", DeviceIP: "192.0.2.11"})
	for _, want := range []string{"more than one switch is configured (aos-s, hp1910)", "its own state directory", "SIDECAR_METRICS_ADDR"} {
		if err == nil || !strings.Contains(strings.ReplaceAll(err.Error(), "hp1910, aos-s", "aos-s, hp1910"), want) {
			t.Errorf("run: %v; want %q", err, want)
		}
	}
	// the health port of a second instance comes from the environment too
	t.Setenv(envMetricsAddr, "127.0.0.1:9110")
	if defaultMetricsAddr() != "127.0.0.1:9110" {
		t.Error("SIDECAR_METRICS_ADDR must set the default health address")
	}
}

// A refused start is not a crash. Each class of expected refusal prints its
// message and fails the command, and leaves no crash report and no request
// for a bundle; the same refusal three times still delays the next start,
// because a supervisor repeats it at restart speed.
func TestARefusedStartIsNotACrash(t *testing.T) {
	type refusal struct {
		cfg   func(t *testing.T) string
		extra []string
		want  string // part of the message
	}
	edit := func(t *testing.T, p string, f func(string) string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if out := f(string(b)); out == string(b) {
			t.Fatalf("the test's edit of %s changed nothing", p)
		} else if err := os.WriteFile(p, []byte(out), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	classes := map[string]refusal{
		"configuration": {
			cfg: func(t *testing.T) string {
				return edit(t, crashConfig(t, t.TempDir()), func(s string) string { return strings.Replace(s, "poll_seconds: 45", "poll_seconds: 2", 1) })
			},
			want: "poll_seconds 2 below floor",
		},
		"a second device": {
			cfg: func(t *testing.T) string {
				return edit(t, crashConfig(t, t.TempDir()), func(s string) string {
					return strings.Replace(s, "polling:", "    - type: aos-s\n      enabled: true\n      base_url: \"https://192.0.2.20\"\n      api_version: \"v4\"\npolling:", 1)
				})
			},
			want: "more than one switch is configured",
		},
		"acknowledgement": { // a start without the owner's statements is refused
			cfg:   func(t *testing.T) string { return crashConfig(t, t.TempDir()) },
			extra: []string{"-ack-read-only-access=false"},
			want:  "ack",
		},
		"identity": { // the real MAC as identity, with no MAC to use
			cfg: func(t *testing.T) string {
				return edit(t, crashConfig(t, t.TempDir()), func(s string) string {
					return strings.Replace(s, `unifi_model: "auto"`, "unifi_model: \"auto\"\n    identity: device", 1)
				})
			},
			want: "identity: device needs the real device's MAC",
		},
		"catalogue": { // an access point model no persona is paired with
			cfg: func(t *testing.T) string {
				f := newFakeAruba(t)
				back, _ := url.Parse(f.srv.URL)
				px := httputil.NewSingleHostReverseProxy(back)
				px.ModifyResponse = func(r *http.Response) error {
					b, _ := io.ReadAll(r.Body)
					b = bytes.ReplaceAll(bytes.ReplaceAll(b, []byte("MODEL: 315"), []byte("MODEL: 999")), []byte("315(indoor)"), []byte("999(indoor)"))
					r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
					r.Header.Set("Content-Length", fmt.Sprint(len(b)))
					return nil
				}
				srv := httptest.NewServer(px)
				t.Cleanup(srv.Close)
				return arubaConfig(t, "aruba-instant", srv.URL, "http://127.0.0.1:1/inform")
			},
			want: "999",
		},
		"no such access point": { // the controller answers, and lists no access point of that name
			cfg: func(t *testing.T) string {
				back, _ := url.Parse(newFakeAruba(t).srv.URL)
				px := httputil.NewSingleHostReverseProxy(back)
				direct := px.Director
				px.Director = func(r *http.Request) {
					direct(r)
					r.URL.RawQuery = strings.ReplaceAll(r.URL.RawQuery, "lab-ap-none", "lab-ap-315") // the fake's fixtures are per name
				}
				srv := httptest.NewServer(px)
				t.Cleanup(srv.Close)
				return edit(t, arubaConfig(t, "aruba-aos8", srv.URL, "http://127.0.0.1:1/inform"), func(s string) string {
					return strings.Replace(s, "lab-ap-315", "lab-ap-none", 1)
				})
			},
			want: "lists no access point, active or not, with the name",
		},
		"sign-in refused": {
			cfg: func(t *testing.T) string {
				p := nokiaConfig(t, nokiatest.New(t).URL(), "http://127.0.0.1:1/inform")
				cfg, _ := config.Load(p)
				os.WriteFile(strings.TrimPrefix(cfg.Sources.Other[0].CredentialRef, "file:"), []byte("not-the-password\n"), 0o600)
				return p
			},
			want: "login",
		},
	}
	for name, r := range classes {
		t.Run(name, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "state")
			cfgPath := r.cfg(t)
			var logged bytes.Buffer
			log.SetOutput(&logged)
			defer log.SetOutput(os.Stderr)
			args := append([]string{"-config", cfgPath, "-state-dir", state, "-device-ip", "192.0.2.50", "-ap-ip", "192.0.2.51", "-metrics-addr", "off",
				"-ack-isolated-controller", "-ack-read-only-access"}, r.extra...)
			// a class that gets as far as reading its device must name a fake on loopback
			if b, _ := os.ReadFile(cfgPath); bytes.Contains(b, []byte(fakeAddr)) && !slices.Contains([]string{"configuration", "a second device", "acknowledgement", "identity"}, name) {
				t.Fatalf("this class reads its device: its config must not name %s", fakeAddr)
			}
			var err error
			for i := 0; i < crashLoopAfter; i++ {
				err = runMain(args)
				if err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(r.want)) {
					t.Fatalf("the start must be refused with a message naming %q: %v", r.want, err)
				}
			}
			if files := crashFiles(state); len(files) != 0 {
				t.Errorf("a refused start must leave no crash report: %v", files)
			}
			for _, never := range []string{"crash report", "bundle", "crashed"} {
				if strings.Contains(logged.String(), never) {
					t.Errorf("a refused start must not speak of %q:\n%s", never, logged.String())
				}
			}
			if !strings.Contains(logged.String(), "the previous start was refused") {
				t.Errorf("the next start says the previous one was refused:\n%s", logged.String())
			}
			// not a crash for doctor either, but the repeated refusal is named and delays the start
			var d bytes.Buffer
			doctorCrashes(state, time.Now(), func(f string, a ...any) { fmt.Fprintf(&d, "OK "+f+"\n", a...) },
				func(what, fix string) { fmt.Fprintln(&d, "WARN", what, fix) }, func(string, ...any) {})
			if !strings.Contains(d.String(), "start has been refused 3 times") || strings.Contains(d.String(), "bundle") || strings.Contains(d.String(), "crash loop") {
				t.Errorf("doctor: %s", d.String())
			}
			l := readLoop(crashDir(state))
			if l.Last == nil || l.Last.Kind != "refused" || startDelay(l, l.Fingerprint, time.Now()) <= 0 {
				t.Errorf("three identical refusals must delay the next start: %+v", l)
			}
			if fileExists(filepath.Join(crashDir(state), "running.json")) {
				t.Error("a refused start leaves no marker of a run in progress")
			}
		})
	}
	// the state directory in use by another instance: refused before anything is recorded
	state := filepath.Join(t.TempDir(), "state")
	cr, err := startCrashReporting(state, "")
	if err != nil {
		t.Fatal(err)
	}
	defer cr.finish(nil, true)
	if err := runMain([]string{"-config", crashConfig(t, t.TempDir()), "-state-dir", state}); !errors.Is(err, errStateDirInUse) || len(crashFiles(state)) != 0 {
		t.Fatalf("lock held: %v %v", err, crashFiles(state))
	}
}

// An error after the service is up is unexpected: that one is reported.
func TestAnErrorAfterTheStartIsStillReported(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	cr, err := startCrashReporting(state, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = newRunReport(time.Now()) // what runLab does once it has started
	cr.finish(errors.New("the state store failed"), false)
	if rep := onlyCrashFile(t, state, "fatal"); !strings.Contains(rep, "the state store failed") {
		t.Fatal(rep)
	}
}
