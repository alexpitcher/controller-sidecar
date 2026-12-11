package main

// Crash reports for the unattended service (`run`).
//
// What dies how, and what is left behind in <state>/crash:
//
//   - a Go panic or a runtime fatal error in any goroutine: no deferred
//     function in main sees it, so the runtime itself is told to write its
//     output to a file opened at start (runtime/debug.SetCrashOutput) as well
//     as to standard error. The next start files it as crash-<time>-panic.txt
//     with what that run recorded about itself and the last lines of its log;
//   - a fatal error (the service was up and then returned an error): the report
//     is written on the way out, crash-<time>-fatal.txt. A start that is
//     refused (configuration, catalogue, identity, a device that is
//     unreachable or says no) is NOT a crash: its message is printed, the
//     exit code is 1, and no report is written;
//   - killed (out of memory, kill -9, power loss): nothing can be written at
//     the time; the next start finds the run's marker and files
//     crash-<time>-killed.txt with the log's last lines;
//   - a panic that was contained (a device read, a write worker that stopped):
//     crash-<time>-read-panic.txt / -write-panic.txt, the service keeps running.
//
// Everything in a report is masked. The runtime's own output cannot be masked
// as it is written: it sits unmasked in crash/running.stack until the next
// start, which masks it with the identifiers the service had saved and files
// it. Nothing here contacts anything.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/obs"
	"github.com/alexpitcher/controller-sidecar/internal/poller"
	"github.com/alexpitcher/controller-sidecar/internal/setup"
)

const (
	crashKeep     = 5 // reports of a run that ended (panic, fatal, killed)
	containedKeep = 3 // reports of a contained panic
	// A crash loop: the service ended the same way crashLoopAfter times in a
	// row, each time within crashQuick of starting. From then on a start waits
	// before it touches a device: 30 s, 1 min, 2 min ... crashBackoffMax.
	crashQuick      = 10 * time.Minute
	crashLoopAfter  = 3
	crashBackoffMin = 30 * time.Second
	crashBackoffMax = 15 * time.Minute
	crashStackMax   = 2 << 20
	containedEvery  = time.Hour // at most one report file per source in this time
	idsSaveEvery    = 30 * time.Second
)

func crashDir(stateDir string) string { return filepath.Join(stateDir, "crash") }

// errStateDirInUse: two instances must not share a state directory.
var errStateDirInUse = errors.New("another controller-sidecar is running on this state directory. Each instance needs its own: give the second one its own -state-dir (in a container, its own volume) and its own health port (-metrics-addr or SIDECAR_METRICS_ADDR); see \"More than one switch or access point\" in docs/22-container.md")

// runFacts is what a run records about itself at start, so that the report of
// a crash it does not survive can still say what it was.
type runFacts struct {
	Version     string            `json:"version"`
	Go          string            `json:"go"`
	Platform    string            `json:"platform"`
	Started     time.Time         `json:"started"`
	Devices     []string          `json:"devices,omitempty"`
	Personas    map[string]string `json:"personas,omitempty"`
	Fingerprint string            `json:"fingerprint,omitempty"`
}

// lastEnd is how the previous run ended.
type lastEnd struct {
	Kind   string    `json:"kind"` // panic, fatal, killed
	Report string    `json:"report"`
	Ended  time.Time `json:"ended"`
	What   string    `json:"what"`
}

// loopState survives restarts (crash/loop.json); a clean stop removes it.
type loopState struct {
	Signature   string    `json:"signature"`
	Count       int       `json:"count"`
	LastEnd     time.Time `json:"last_end"`
	Fingerprint string    `json:"fingerprint"`
	Last        *lastEnd  `json:"last,omitempty"`
}

type crashReporter struct {
	stateDir, dir string
	sc            *scrubber
	tee           *logTee
	lock, stack   *os.File

	mu            sync.Mutex
	facts         runFacts
	loop          loopState
	lastContained map[string]time.Time
	idsSaved      time.Time
	idsPending    bool
	done          bool
	workerStopped bool // a write worker panicked in this run

	// up is set once the service has started (markStarted). An error before
	// that is a refused start, not a crash.
	up atomic.Bool

	contained atomic.Int64
}

// crashRep is the running service's reporter; nil in every other command and
// when the state directory cannot be written.
var crashRep atomic.Pointer[crashReporter]

func goVersion() string { return runtime.Version() }
func platform() string  { return runtime.GOOS + "/" + runtime.GOARCH }

// startCrashReporting takes the state directory for this process, files what
// the previous run left behind, and arranges for this run's end to be
// recorded. configPath is where the config is expected (it may not exist yet).
// The only error that must stop the service is errStateDirInUse.
func startCrashReporting(stateDir, configPath string) (*crashReporter, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, err
	}
	dir := crashDir(stateDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	c := &crashReporter{stateDir: stateDir, dir: dir, sc: &scrubber{}, lastContained: map[string]time.Time{}}
	if lf, err := os.OpenFile(filepath.Join(stateDir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600); err == nil {
		if ferr := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(ferr, syscall.EWOULDBLOCK) {
			lf.Close()
			return nil, errStateDirInUse
		}
		c.lock = lf // a filesystem without locks: carry on without one
	}
	c.sc.load(c.idsPath())
	guess := configPath
	if guess == "" {
		guess = defaultConfigPath()
	}
	c.sc.learnConfig(guess, os.Environ())
	c.facts = runFacts{Version: version, Go: goVersion(), Platform: platform(), Started: time.Now().UTC(), Fingerprint: runFingerprint(configPath)}
	c.loop = readLoop(dir)
	c.filePrevious()

	if os.Getenv("GOTRACEBACK") == "" {
		debug.SetTraceback("all") // every goroutine, not only the one that panicked
	}
	f, err := os.OpenFile(c.stackPath(), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		c.unlock()
		return nil, err
	}
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		f.Close()
		c.unlock()
		return nil, err
	}
	c.stack = f
	c.saveFacts()
	tee, terr := newLogTee(c.sc, logDir(stateDir))
	c.tee = tee
	pruneReports(dir)
	crashRep.Store(c)
	poller.SetHooks(poller.Hooks{Panic: c.readPanicked, Value: c.learn})
	return c, terr
}

func (c *crashReporter) idsPath() string {
	return filepath.Join(logDir(c.stateDir), "identifiers.json")
}
func (c *crashReporter) stackPath() string { return filepath.Join(c.dir, "running.stack") }
func (c *crashReporter) factsPath() string { return filepath.Join(c.dir, "running.json") }

func (c *crashReporter) unlock() {
	if c.lock != nil {
		c.lock.Close() // closing releases the lock
		c.lock = nil
	}
}

func (c *crashReporter) saveFacts() {
	b, _ := json.Marshal(c.facts)
	_ = writeFileAtomic(c.factsPath(), b)
}

func writeFileAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readLoop(dir string) loopState {
	var l loopState
	if b, err := os.ReadFile(filepath.Join(dir, "loop.json")); err == nil {
		_ = json.Unmarshal(b, &l)
	}
	return l
}

func (c *crashReporter) saveLoop() {
	b, _ := json.Marshal(c.loop)
	_ = writeFileAtomic(filepath.Join(c.dir, "loop.json"), b)
}

// configure records what the loaded config says this run serves.
func (c *crashReporter) configure(cfgPath string, cfg *config.Config) {
	if c == nil {
		return
	}
	c.sc.learnConfig(cfgPath, os.Environ())
	c.mu.Lock()
	defer c.mu.Unlock()
	c.facts.Devices = describeDevices(cfg)
	c.saveFacts()
}

// setPersona records the UniFi model a role presents.
func (c *crashReporter) setPersona(role, model string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.facts.Personas == nil {
		c.facts.Personas = map[string]string{}
	}
	c.facts.Personas[role] = model
	c.saveFacts()
}

// describeDevices lists the configured devices by type: no address, no value.
func describeDevices(cfg *config.Config) []string {
	var out []string
	s := cfg.Sources
	onoff := func(b bool) string {
		if b {
			return "enabled"
		}
		return "disabled"
	}
	if s.AOSCX.Enabled || s.AOSCX.BaseURL != "" {
		out = append(out, fmt.Sprintf("aoscx (switch, %s, poll %ds)", onoff(s.AOSCX.Enabled), cfg.Polling.AOSCXSeconds))
	}
	if s.Mist.Enabled || s.Mist.BaseURL != "" {
		var what []string
		if s.Mist.APMAC != "" {
			what = append(what, "access point")
		}
		if s.Mist.SwitchMAC != "" {
			what = append(what, "switch")
		}
		out = append(out, fmt.Sprintf("mist (%s, %s, poll %ds)", strings.Join(what, " and "), onoff(s.Mist.Enabled), cfg.Polling.MistSeconds))
	}
	for _, d := range s.Other {
		kind := "not a registered connector"
		for _, t := range connector.SwitchTypes() {
			if t == d.Type {
				kind = "switch"
			}
		}
		for _, t := range connector.APTypes() {
			if t == d.Type {
				kind = "access point"
			}
		}
		keys := make([]string, 0, len(d.Settings))
		for k := range d.Settings {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		poll := "poll default"
		if d.PollSeconds > 0 {
			poll = fmt.Sprintf("poll %ds", d.PollSeconds)
		}
		set := func(v string) string {
			if v == "" {
				return "no"
			}
			return "yes"
		}
		out = append(out, fmt.Sprintf("%s (%s, %s, %s, base_url set: %s, username set: %s, credential_ref set: %s, settings: %s)",
			d.Type, kind, onoff(d.Enabled), poll, set(d.BaseURL), set(d.Username), set(d.CredentialRef), strings.Join(keys, " ")))
	}
	return out
}

// runFingerprint changes when the settings, a secret file they name, or the
// binary changes: a crash loop is only "the same crash again" while it stays.
// With SIDECAR_* settings the environment is the source (the config file is
// rebuilt from it on every start); otherwise the config file is.
func runFingerprint(cfgPath string) string {
	h := sha256.New()
	fmt.Fprintln(h, version)
	if cfgPath == "" && setup.EnvConfigured(os.Getenv) {
		fmt.Fprintln(h, setup.EnvFingerprint(os.Getenv))
		return hex.EncodeToString(h.Sum(nil))[:16]
	}
	if cfgPath == "" {
		cfgPath = fileConfigPath
	}
	b, _ := os.ReadFile(cfgPath)
	h.Write(b)
	for _, m := range fileRefRE.FindAllStringSubmatch(string(b), -1) {
		if st, err := os.Stat(m[1]); err == nil {
			fmt.Fprintf(h, "%s %d %d\n", m[1], st.Size(), st.ModTime().UnixNano())
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

var digitsRE = regexp.MustCompile(`\d+`)

// signature reduces a first line to what is the same when the crash is.
func signature(kind, what string) string {
	s := kind + ": " + digitsRE.ReplaceAllString(what, "#")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

// record notes how a run ended. Only a panic or a fatal error that came
// quickly after the start counts towards a crash loop.
func (c *crashReporter) record(kind, what, report string, ended time.Time, uptime time.Duration, fingerprint string) {
	sig := signature(kind, what)
	switch {
	case kind == "killed":
		// says nothing about a loop either way
	case uptime >= 0 && uptime < crashQuick && sig == c.loop.Signature && fingerprint == c.loop.Fingerprint:
		c.loop.Count++
	default:
		c.loop.Count = 1
	}
	if kind != "killed" {
		c.loop.Signature, c.loop.Fingerprint, c.loop.LastEnd = sig, fingerprint, ended
	}
	c.loop.Last = &lastEnd{Kind: kind, Report: report, Ended: ended, What: what}
	c.saveLoop()
}

// filePrevious turns what a run that did not end cleanly left behind into a
// report. Called before this run opens its own files.
func (c *crashReporter) filePrevious() {
	fb, err := os.ReadFile(c.factsPath())
	if err != nil {
		return // the previous run ended cleanly, or this is the first
	}
	var facts runFacts
	_ = json.Unmarshal(fb, &facts)
	var stack []byte
	ended := time.Time{}
	if f, err := os.Open(c.stackPath()); err == nil {
		stack, _ = io.ReadAll(io.LimitReader(f, crashStackMax))
		if st, err := f.Stat(); err == nil && len(stack) > 0 {
			ended = st.ModTime().UTC()
		}
		f.Close()
	}
	logText := readServiceLog(c.stateDir)
	kind, what := "panic", c.sc.apply(firstLine(string(stack)))
	if len(strings.TrimSpace(string(stack))) == 0 {
		kind, what = "killed", "the process ended without shutting down and without a Go panic: it was killed (out of memory, kill -9, power loss, or a stop that ran out of time)"
		if st, err := os.Stat(filepath.Join(logDir(c.stateDir), logFileName)); err == nil {
			ended = st.ModTime().UTC() // its last log line
		}
	}
	uptime := time.Duration(-1)
	if !ended.IsZero() && !facts.Started.IsZero() {
		uptime = ended.Sub(facts.Started)
	}
	when := ended
	if when.IsZero() {
		when = time.Now().UTC()
	}
	prevCount := c.loop.Count
	c.record(kind, what, "", ended, uptime, facts.Fingerprint)
	var tail []string
	if len(logText) > 0 {
		tail = strings.Split(tailLines(logText, ringLines), "\n")
	}
	path, err := c.write(report{kind: kind, when: when, facts: facts, ended: ended, uptime: uptime, what: what,
		inARow: c.loop.Count, logLines: tail, body: string(stack), runtime: true})
	if err != nil {
		c.loop.Count = prevCount
		log.Printf("the previous run did not end cleanly, and its report could not be written: %v", err)
		return
	}
	c.loop.Last.Report = path
	c.saveLoop()
	_ = os.Remove(c.factsPath())
	_ = os.Remove(c.stackPath())
}

type report struct {
	kind     string
	when     time.Time
	facts    runFacts
	ended    time.Time
	uptime   time.Duration
	what     string
	inARow   int
	logLines []string
	body     string
	runtime  bool // body is the runtime's own output (masked when the report is filed)
}

var kindWords = map[string]string{
	"panic":       "the service ended on a Go panic or a runtime fatal error",
	"fatal":       "the service stopped on an error",
	"killed":      "the service was killed",
	"read-panic":  "a panic while reading a device was contained; the service kept running",
	"write-panic": "a write worker panicked and was stopped; the service kept running without it",
}

// write formats one report. Everything in it is masked with what the service
// knows at this moment: the runtime's output of a panic too, which was written
// unmasked as the process died and is masked here, when the next start files
// it. The only unmasked copy is running.stack, between the crash and that start.
func (c *crashReporter) write(r report) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "controller-sidecar crash report: %s. Masked as a bundle is (addresses, MACs, secrets, and the names, serial numbers and SSIDs the service had read); a name it never read cannot be recognised, so read it before posting it publicly. `controller-sidecar bundle` includes it.\n", kindWords[r.kind])
	var h strings.Builder
	fmt.Fprintf(&h, "version: %s\ngo: %s %s\n", r.facts.Version, r.facts.Go, r.facts.Platform)
	if !r.facts.Started.IsZero() {
		fmt.Fprintf(&h, "started: %s\n", r.facts.Started.Format(time.RFC3339))
	}
	if !r.ended.IsZero() {
		fmt.Fprintf(&h, "ended: %s\n", r.ended.Format(time.RFC3339))
	}
	if r.uptime >= 0 {
		fmt.Fprintf(&h, "uptime: %s\n", r.uptime.Round(time.Second))
	} else {
		fmt.Fprintf(&h, "uptime: not known\n")
	}
	devs := "none recorded (it ended before the config was read)"
	if len(r.facts.Devices) > 0 {
		devs = strings.Join(r.facts.Devices, "; ")
	}
	fmt.Fprintf(&h, "devices: %s\n", devs)
	pers := "none chosen yet"
	if len(r.facts.Personas) > 0 {
		var ps []string
		for role, m := range r.facts.Personas {
			ps = append(ps, role+"="+m)
		}
		sort.Strings(ps)
		pers = strings.Join(ps, " ")
	}
	fmt.Fprintf(&h, "personas: %s\n", pers)
	fmt.Fprintf(&h, "what: %s\n", r.what)
	if r.inARow > 0 {
		fmt.Fprintf(&h, "in a row: %d (the same way, each within %s of starting)\n", r.inARow, crashQuick)
	}
	fmt.Fprintf(&h, "----- the last %d log line(s) before it (masked) -----\n", len(r.logLines))
	for _, l := range r.logLines {
		h.WriteString(l + "\n")
	}
	b.WriteString(c.sc.apply(h.String()))
	if strings.TrimSpace(r.body) != "" {
		title := "stack"
		if r.runtime {
			title = "runtime output"
		}
		b.WriteString("----- " + title + " (masked) -----\n" + c.sc.apply(r.body))
		if !strings.HasSuffix(r.body, "\n") {
			b.WriteString("\n")
		}
	}
	base := filepath.Join(c.dir, fmt.Sprintf("crash-%s-%s", r.when.UTC().Format("20060102T150405Z"), r.kind))
	path := base + ".txt"
	for i := 2; fileExists(path); i++ {
		path = fmt.Sprintf("%s-%d.txt", base, i)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return "", err
	}
	pruneReports(c.dir)
	return path, nil
}

type crashFile struct {
	Path, Name, Kind string
	Mod              time.Time
	Size             int64
}

func (f crashFile) contained() bool { return strings.HasSuffix(f.Kind, "-panic") }

var crashNameRE = regexp.MustCompile(`^crash-\d{8}T\d{6}Z-([a-z-]+?)(?:-\d+)?\.txt$`)

// crashFiles lists the reports in a state directory, newest first.
func crashFiles(stateDir string) []crashFile {
	ents, err := os.ReadDir(crashDir(stateDir))
	if err != nil {
		return nil
	}
	var out []crashFile
	for _, e := range ents {
		m := crashNameRE.FindStringSubmatch(e.Name())
		info, ierr := e.Info()
		if m == nil || ierr != nil {
			continue
		}
		out = append(out, crashFile{Path: filepath.Join(crashDir(stateDir), e.Name()), Name: e.Name(), Kind: m[1], Mod: info.ModTime(), Size: info.Size()})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Mod.Equal(out[j].Mod) {
			return out[i].Mod.After(out[j].Mod)
		}
		return out[i].Name > out[j].Name
	})
	return out
}

// pruneReports keeps the newest few of each sort, never an unbounded number.
func pruneReports(dir string) {
	ended, kept := 0, 0
	for _, f := range crashFiles(filepath.Dir(dir)) {
		if f.contained() {
			if kept++; kept > containedKeep {
				_ = os.Remove(f.Path)
			}
		} else if ended++; ended > crashKeep {
			_ = os.Remove(f.Path)
		}
	}
}

// announce logs, once, how the previous run ended, and what an earlier run
// may have left half-written.
func (c *crashReporter) announce() {
	if c == nil {
		return
	}
	if t := writeCheckText(c.stateDir); t != "" {
		log.Printf("WARNING: %s; %s", t, writeCheckAck)
	}
	if c.loop.Last == nil {
		return
	}
	l := c.loop.Last
	switch l.Kind {
	case "refused":
		log.Printf("the previous start was refused (%d in a row): %s", c.loop.Count, l.What)
	case "killed":
		log.Printf("the previous run did not shut down and left no Go panic: it was killed (out of memory, kill -9, power loss, or a stop that ran out of time). Report: %s", l.Report)
	default:
		log.Printf("the previous run crashed (%s; %d in a row): %s. Report: %s. To report it, send the output of `controller-sidecar bundle -o -`", l.Kind, c.loop.Count, l.What, l.Report)
	}
}

// startDelay is how long a start waits because the service is in a crash loop.
func startDelay(l loopState, fingerprint string, now time.Time) time.Duration {
	if l.Count < crashLoopAfter || l.Fingerprint != fingerprint {
		return 0
	}
	d := crashBackoffMin
	for i := crashLoopAfter; i < l.Count && d < crashBackoffMax; i++ {
		d *= 2
	}
	if d > crashBackoffMax {
		d = crashBackoffMax
	}
	if since := now.Sub(l.LastEnd); since > 0 {
		d -= since
	}
	if d < 0 {
		d = 0
	}
	return d
}

// backoff waits out a crash loop before the service signs in to anything. A
// supervisor restarts a crashed service within seconds, for ever; each start
// signs in to the switch and the access point, and a device that locks an
// account after failed sign-ins, or has few sessions, is not to be met at
// that rate. A changed config, secret file or binary starts at once.
func (c *crashReporter) backoff(ctx context.Context) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	d := startDelay(c.loop, c.facts.Fingerprint, time.Now())
	n := c.loop.Count
	c.mu.Unlock()
	if d <= 0 {
		return nil
	}
	c.mu.Lock()
	what := "crash loop: the last %d runs ended the same way within %s of starting"
	if c.loop.Last != nil && c.loop.Last.Kind == "refused" {
		what = "the last %d starts were refused the same way (within %s of starting)"
	}
	c.mu.Unlock()
	log.Printf(what+". Waiting %s before starting again, so that the devices are not signed in to at restart speed. It starts at once after a change to the config, a secret file or the binary; to start now without one, delete %s", n, crashQuick, d.Round(time.Second), filepath.Join(c.dir, "loop.json"))
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// markStarted says the service is up: the personas are informing and the
// sources are polled. From here on an error that ends the run is unexpected.
func (c *crashReporter) markStarted() {
	if c != nil {
		c.up.Store(true)
	}
}

// finish records how this run ended. err is what the service returned;
// stopped is true when it was asked to stop.
func (c *crashReporter) finish(err error, stopped bool) {
	if c == nil {
		return
	}
	poller.SetHooks(poller.Hooks{})
	crashRep.CompareAndSwap(c, nil)
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now().UTC()
	if err != nil && !stopped && !errors.Is(err, context.Canceled) && !c.up.Load() {
		// A refused start: the configuration, the catalogue, an identity rule, or a
		// device that said no (unreachable, sign-in refused, no such access point).
		// The message is the whole story and main prints it: no crash report and
		// no request for a bundle. It still counts towards the wait before the
		// next start, because a supervisor repeats a refused start at restart
		// speed and each one may be a sign-in on a device.
		c.record("refused", c.sc.apply("error: "+err.Error()), "", now, now.Sub(c.facts.Started), c.facts.Fingerprint)
	} else if err != nil && !stopped && !errors.Is(err, context.Canceled) {
		what := c.sc.apply("error: " + err.Error())
		uptime := now.Sub(c.facts.Started)
		c.record("fatal", what, "", now, uptime, c.facts.Fingerprint)
		path, werr := c.write(report{kind: "fatal", when: now, facts: c.facts, ended: now, uptime: uptime, what: what,
			inARow: c.loop.Count, logLines: c.tee.lines()})
		if werr == nil {
			c.loop.Last.Report = path
			c.saveLoop()
			log.Printf("crash report written: %s (send the output of `controller-sidecar bundle -o -`)", path)
		}
	} else {
		_ = os.Remove(filepath.Join(c.dir, "loop.json")) // a clean stop ends any loop
		if up := now.Sub(c.facts.Started); !c.workerStopped && up >= writeCheckClearAfter {
			c.clearComparedWriteChecks(up)
		}
	}
	c.done = true
	_ = c.sc.save(c.idsPath())
	_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
	if c.stack != nil {
		c.stack.Close()
	}
	_ = os.Remove(c.stackPath())
	_ = os.Remove(c.factsPath())
	c.tee.close()
	c.unlock()
}

// learn remembers the identifiers in a value a device read returned, so that
// no report shows them. They are saved for `bundle` and for the next start
// (which masks a panic's output with them): at once when 30 s have passed
// since the last save, otherwise by a timer at the end of those 30 s.
func (c *crashReporter) learn(_ string, v any) {
	if !c.sc.learn(v) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if wait := idsSaveEvery - time.Since(c.idsSaved); wait > 0 {
		if !c.idsPending {
			c.idsPending = true
			time.AfterFunc(wait, c.saveIDs)
		}
		return
	}
	c.idsSaved = time.Now()
	_ = c.sc.save(c.idsPath())
}

func (c *crashReporter) saveIDs() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done {
		return
	}
	c.idsPending, c.idsSaved = false, time.Now()
	_ = c.sc.save(c.idsPath())
}

// readPanicked is the poller's panic hook: the read failed, the service goes on.
func (c *crashReporter) readPanicked(name string, value any, stack []byte) {
	c.contained.Add(1)
	what := fmt.Sprintf("panic in the %s read: %v", name, value)
	log.Printf("PANIC CONTAINED: %s. The poll counts as failed and is tried again; the service keeps running. Stack:\n%s", what, stack)
	c.containedReport("read-panic", name, what, stack)
}

// writerPanicked records that a write worker stopped for good, and leaves a
// marker that outlives this run: the change it was making may be half-applied.
func (c *crashReporter) writerPanicked(name string, value any, stack []byte) {
	c.containedReport("write-panic", name, fmt.Sprintf("panic in the %s write worker: %v", name, value), stack)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.workerStopped = true
	m := readWriteCheck(c.stateDir)
	if m == nil {
		m = map[string]writeCheck{}
	}
	m[name] = writeCheck{Stopped: time.Now().UTC(), Version: version}
	b, _ := json.Marshal(m)
	_ = writeFileAtomic(writeCheckPath(c.stateDir), b)
}

// writeCheck is one write worker that panicked while it may have been changing
// a device. It stays (crash/write-check.json) across restarts until the device
// has been compared with UniFi, which only a person can know. It is cleared
//   - by the operator: `controller-sidecar doctor -ack-write-check`, or
//   - for the switch worker only, by a later run that lasted at least
//     writeCheckClearAfter without a write worker stopping and then stopped
//     cleanly. Such a run has compared the switch with the controller's
//     configuration and logged every difference (the drift check); it has not
//     proven that nothing was left behind, and the log line that clears the
//     warning says so. Nothing compares an access point with UniFi, so the
//     access point worker's warning waits for the operator.
type writeCheck struct {
	Stopped time.Time `json:"stopped"`
	Version string    `json:"version"`
}

const writeCheckClearAfter = crashQuick

// comparedWorkers are the write workers whose device this service compares
// with UniFi while it runs (the switch's drift check). Only their warning can
// go after a clean run; the access point worker's is cleared by the operator
// alone, because nothing compares radios or Wi-Fi networks with UniFi.
var comparedWorkers = map[string]bool{"switch": true}

// clearComparedWriteChecks: called with c.mu held, after a long clean run.
func (c *crashReporter) clearComparedWriteChecks(up time.Duration) {
	m := readWriteCheck(c.stateDir)
	cleared := false
	for name := range m {
		if comparedWorkers[name] {
			delete(m, name)
			cleared = true
			log.Printf("the warning about the %s write worker that panicked in an earlier run is cleared: this run lasted %s and stopped cleanly without a write worker stopping. That is not proof that the device matches UniFi", name, up.Round(time.Second))
		}
	}
	switch {
	case !cleared:
	case len(m) == 0:
		_ = os.Remove(writeCheckPath(c.stateDir))
	default:
		b, _ := json.Marshal(m)
		_ = writeFileAtomic(writeCheckPath(c.stateDir), b)
	}
}

func writeCheckPath(stateDir string) string {
	return filepath.Join(crashDir(stateDir), "write-check.json")
}

func readWriteCheck(stateDir string) map[string]writeCheck {
	var m map[string]writeCheck
	if b, err := os.ReadFile(writeCheckPath(stateDir)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// writeCheckText names the workers and what to do; "" when none is pending.
func writeCheckText(stateDir string) string {
	m := readWriteCheck(stateDir)
	if len(m) == 0 {
		return ""
	}
	device := map[string]string{"switch": "the switch", "ap": "the access point"}
	var parts []string
	for name, w := range m {
		d := device[name]
		if d == "" {
			d = "the device"
		}
		parts = append(parts, fmt.Sprintf("the %s write worker panicked on %s while it may have been changing %s", name, w.Stopped.Format(time.RFC3339), d))
	}
	sort.Strings(parts)
	return strings.Join(parts, "; ") + ". The change in progress may be half-applied and was not reverted: compare the device's settings with what UniFi shows, and the audit log's last lines with the device"
}

const writeCheckAck = "then run `controller-sidecar doctor -ack-write-check`. For the switch worker the warning also goes after a run of 10 minutes or more that stops cleanly without a write worker stopping; for the access point worker only the acknowledgement clears it"

func (c *crashReporter) containedReport(kind, name, what string, stack []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if last, ok := c.lastContained[kind+name]; ok && time.Since(last) < containedEvery {
		return // logged every time; one file an hour is enough
	}
	c.lastContained[kind+name] = time.Now()
	now := time.Now().UTC()
	path, err := c.write(report{kind: kind, when: now, facts: c.facts, ended: now, uptime: now.Sub(c.facts.Started),
		what: c.sc.apply(what), logLines: c.tee.lines(), body: string(stack)})
	if err == nil {
		log.Printf("crash report written: %s (send the output of `controller-sidecar bundle -o -`)", path)
	}
}

// writeWorkerPanic is deferred first in a write worker's goroutine. A panic on
// the write path is never recovered to carry on: the worker is stopped for the
// rest of the run (fail closed), the change it was making is NOT assumed to be
// complete or reverted, and that is said in the log, in /healthz and in a
// crash report. stopped is set before anything else so nothing more is queued.
func writeWorkerPanic(name string, stopped *atomic.Bool) {
	r := recover()
	if r == nil {
		return
	}
	stack := debug.Stack()
	stopped.Store(true)
	log.Printf("WRITE WORKER STOPPED: the %s write worker panicked (%v). Nothing more is written to the device by this run: changes made in UniFi are no longer applied. The change being made when it happened may be incomplete and was not reverted: compare the device with UniFi before restarting the service. Stack:\n%s", name, r, stack)
	if c := crashRep.Load(); c != nil {
		c.writerPanicked(name, r, stack)
	}
}

// registerProcess exposes what a restart otherwise hides: how the previous run
// ended, how many times in a row it crashed, and what this run contained.
func registerProcess(reg *obs.Registry) {
	cr := crashRep.Load()
	if cr == nil {
		return
	}
	started := cr.facts.Started
	prev, inARow, rep := "clean", cr.loop.Count, ""
	if cr.loop.Last != nil {
		prev, rep = cr.loop.Last.Kind, cr.loop.Last.Report
	}
	refused := 0
	if prev == "refused" {
		refused = inARow
	}
	if prev == "killed" || prev == "clean" || prev == "refused" {
		inARow = 0
	}
	reg.AddCollector(func() []obs.Sample {
		return []obs.Sample{
			g("sidecar_start_time_seconds", "When this run started (Unix time); it changes on every restart.", float64(started.Unix())),
			g("sidecar_previous_run", "How the run before this one ended (1 = that way): clean (or first start), panic, fatal, killed, or refused (a start that was refused: not a crash).", 1, "ended", prev),
			g("sidecar_crashes_in_a_row", "Runs in a row that crashed the same way soon after starting; 3 or more is a crash loop and delays the start.", float64(inARow)),
			g("sidecar_refused_starts_in_a_row", "Starts in a row that were refused the same way (configuration, catalogue, a device that said no); 3 or more delays the start.", float64(refused)),
			g("sidecar_crash_reports", "Crash reports kept in the state directory.", float64(len(crashFiles(cr.stateDir)))),
			g("sidecar_write_check_pending", "Write workers that panicked in this or an earlier run and whose device has not been compared with UniFi since (doctor says how to clear it).", float64(len(readWriteCheck(cr.stateDir)))),
			c("sidecar_contained_panics_total", "Panics in a device read that were contained (the poll failed, the service kept running).", float64(cr.contained.Load())),
		}
	})
	reg.AddHealth(func() []obs.Check {
		d := "ended: " + prev
		if rep != "" {
			d += "; report " + filepath.Base(rep)
		}
		return []obs.Check{{Name: "previous_run", Healthy: true, Detail: d}}
	})
}

// workerStopped is the metric and the health finding of one write worker: a
// worker stopped by a panic makes /healthz fail until the service is restarted.
func workerStopped(reg *obs.Registry, name string, stopped *atomic.Bool) {
	reg.AddCollector(func() []obs.Sample {
		v := 0.0
		if stopped.Load() {
			v = 1
		}
		return []obs.Sample{g("sidecar_write_worker_stopped", "1 when this write worker was stopped by a panic; it stays stopped until the service is restarted.", v, "worker", name)}
	})
	reg.AddHealth(func() []obs.Check {
		if !stopped.Load() {
			return nil
		}
		return []obs.Check{{Name: "write_worker_" + name, Healthy: false, Detail: "stopped by a panic: nothing more is written; compare the device with UniFi, then restart the service"}}
	})
}
