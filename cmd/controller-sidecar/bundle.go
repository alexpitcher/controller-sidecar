package main

// bundle collects what is needed to find a defect into ONE text file a person
// can send: version, doctor output, the service log (last N hours), the audit
// log tail and the journal. Everything passes through redact first: MAC
// addresses, bearer/token-looking values, and password/secret lines are masked.
// It only reads local files and runs `journalctl`; it contacts nothing.

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func tailLines(b []byte, n int) string {
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// filterLog keeps the lines that say what the service decided.
func filterLog(text string) string {
	var b strings.Builder
	keep := 0
	for _, l := range strings.Split(text, "\n") {
		ll := strings.ToLower(l)
		if strings.Contains(ll, "intent:") || strings.Contains(ll, "heartbeat") || strings.Contains(ll, "failed") || strings.Contains(ll, "drift") ||
			strings.Contains(ll, "warn") || strings.Contains(ll, "error") || strings.Contains(ll, "production mode") ||
			strings.Contains(ll, "controller command") || strings.Contains(ll, "never written") || strings.Contains(ll, "started") ||
			strings.Contains(ll, "panic") || strings.Contains(ll, "fatal") || strings.Contains(ll, "crash") || strings.Contains(ll, "starting") {
			b.WriteString(l + "\n")
			keep++
		}
	}
	fmt.Fprintf(&b, "(%d line(s) kept)\n", keep)
	return b.String()
}

// fatalLine marks a line that says the process died, or that a panic was contained.
var fatalLine = regexp.MustCompile(`^(?:\S+ +\S+ +)?(?:panic: |fatal error: |error: |SIGSEGV|\[signal )|PANIC CONTAINED|WRITE WORKER STOPPED|unexpected fault address|crash report written|the previous run (?:crashed|did not)`)

const (
	aroundBefore = 40  // unfiltered lines kept before a panic or fatal line
	aroundAfter  = 160 // and after it (a goroutine stack)
	aroundMax    = 1200
)

// aroundFatal returns, unfiltered, the lines around every panic or fatal line
// and the last tail lines: the filtered view drops a stack trace by design.
func aroundFatal(text string, tail int) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	keep := make([]bool, len(lines))
	hits := 0
	for i, l := range lines {
		if fatalLine.MatchString(l) {
			hits++
			for k := max(0, i-aroundBefore); k < min(len(lines), i+aroundAfter+1); k++ {
				keep[k] = true
			}
		}
	}
	for k := max(0, len(lines)-tail); k < len(lines); k++ {
		keep[k] = true
	}
	// too much: the newest lines win
	n := 0
	for i := len(lines) - 1; i >= 0; i-- {
		if keep[i] {
			if n++; n > aroundMax {
				keep[i] = false
			}
		}
	}
	var b strings.Builder
	gap := false
	for i, l := range lines {
		if !keep[i] {
			gap = true
			continue
		}
		if gap && b.Len() > 0 {
			b.WriteString("  [...]\n")
		}
		gap = false
		b.WriteString(l + "\n")
	}
	fmt.Fprintf(&b, "(%d panic or fatal line(s) found; the last %d line(s) are always included)\n", hits, tail)
	return b.String()
}

// describeConfig is the config as a bundle shows it: types, models and
// switches of behaviour, never an address, a name or a value of a setting.
func describeConfig(c *config.Config) string {
	var b strings.Builder
	fmt.Fprintf(&b, "mode=%s production=%v managed_cx=%v managed_ap=%v managed_apply=%v\n",
		c.Mode, c.Production(), c.Service.ManagedCX, c.Service.ManagedAP, c.Service.ManagedApply)
	devs := describeDevices(c)
	if len(devs) == 0 {
		devs = []string{"(none)"}
	}
	for _, d := range devs {
		fmt.Fprintf(&b, "device: %s\n", d)
	}
	ident := func(s string) string {
		if s == "" {
			return "virtual"
		}
		return s
	}
	sw, ap := c.Personas.Switch, c.Personas.AP
	fmt.Fprintf(&b, "switch persona: unifi_model=%s fallback_model=%s real_vendor=%s real_model=%q identity=%s uplink_ports=%v management_vlans=%d allow_medium_mismatch=%v\n",
		sw.UnifiModel, sw.FallbackModel, sw.RealVendor, sw.RealModel, ident(sw.Identity), sw.UplinkPorts, len(sw.ManagementVLANs), sw.AllowMediumMismatch)
	fmt.Fprintf(&b, "ap persona: unifi_model=%s real_vendor=%s real_model=%q identity=%s takeover_ssids=%d\n",
		ap.UnifiModel, ap.RealVendor, ap.RealModel, ident(ap.Identity), len(ap.TakeoverSSIDs))
	for i, h := range c.Personas.Hypervisors {
		fmt.Fprintf(&b, "hypervisor persona %d: unifi_model=%s switch_port=%s\n", i+1, h.Model(), h.SwitchPort)
	}
	t := c.Telemetry
	fmt.Fprintf(&b, "telemetry: real_address=%s real_address_hold=%s ap_address_from_source=%v uplink_chassis_mac=%v ap_device_mac=%v join_ap_to_switch=%v client_insights=%v include_real_client_names=%v\n",
		t.RealAddressMode(), t.RealAddressHold(), t.APAddressFromSource, t.UplinkChassisMAC, t.APDeviceMAC, t.JoinAP(), t.Insights(), t.Names())
	fmt.Fprintf(&b, "polling: aoscx=%ds mist=%ds; service addresses set: device_ip=%v ap_ip=%v\n",
		c.Polling.AOSCXSeconds, c.Polling.MistSeconds, c.Service.DeviceIP != "", c.Service.APIP != "")
	return b.String()
}

const (
	bundleCrashes   = 3   // newest reports of a run that ended
	bundleContained = 2   // newest reports of a contained panic
	bundleCrashMax  = 900 // lines of one report
)

func bundleMain(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("bundle", flag.ContinueOnError)
	fs.SetOutput(out)
	cfgPath := fs.String("config", defaultConfigPath(), "the config written by setup, or built from the SIDECAR_* environment by the running service")
	hours := fs.Int("hours", 6, "how many hours of the systemd journal to include")
	stateDir := fs.String("state-dir", defaultStateDir(), "where the service keeps its state, its own log file and its crash reports")
	logFile := fs.String("log", "", "also read a service log from this file (a service started from a shell with its output redirected)")
	metrics := fs.String("metrics-addr", defaultMetricsAddr(), "where the running service answers /healthz")
	dest := fs.String("o", fmt.Sprintf("controller-sidecar-bundle-%s.txt", time.Now().Format("20060102-1504")), "file to write; - writes to standard output (in a container: ... bundle -o - > bundle.txt)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// what the service learned about this site, and what the config names
	sc := &scrubber{}
	sc.load(filepath.Join(logDir(*stateDir), "identifiers.json"))
	sc.learnConfig(*cfgPath, os.Environ())

	var b bytes.Buffer
	sec := func(t string) { fmt.Fprintf(&b, "\n===== %s =====\n", t) }
	fmt.Fprintf(&b, "controller-sidecar bundle, version %s, %s %s, %s\n", version, goVersion(), platform(), time.Now().UTC().Format(time.RFC3339))
	b.WriteString("Masked: MAC addresses (first byte kept), IPv4 and IPv6 addresses, host names in URLs, UUIDs, passwords, tokens, SNMP communities and Wi-Fi passphrases, and every serial number, host name, SSID, client name and port label the service read from its devices or its config. Not masked: models, part numbers, port numbers, software versions, certificate fingerprints. Read it before sending if you like.\n")

	sec("config (types and models only; no address, name or setting value)")
	if c, err := config.Load(*cfgPath); err != nil {
		fmt.Fprintf(&b, "(config not readable: %v)\n", err)
	} else {
		b.WriteString(describeConfig(c))
	}
	sec("state files (names and sizes only)")
	for _, dir := range []string{*stateDir, crashDir(*stateDir), logDir(*stateDir)} {
		ents, err := os.ReadDir(dir)
		if err != nil {
			if dir == *stateDir {
				fmt.Fprintf(&b, "(not readable: %v)\n", err)
			}
			continue
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(dir, *stateDir), "/")
		for _, e := range ents {
			if info, err := e.Info(); err == nil && !e.IsDir() {
				fmt.Fprintf(&b, "%s %d bytes, changed %s\n", filepath.Join(rel, e.Name()), info.Size(), info.ModTime().UTC().Format(time.RFC3339))
			}
		}
	}

	sec(fmt.Sprintf("crash reports (the newest %d of a run that ended, the newest %d of a contained panic; masked here)", bundleCrashes, bundleContained))
	if running, err := os.ReadFile(filepath.Join(crashDir(*stateDir), "running.json")); err == nil {
		fmt.Fprintf(&b, "a run is recorded as in progress: %s\n", running)
		if st, err := os.ReadFile(filepath.Join(crashDir(*stateDir), "running.stack")); err == nil && len(bytes.TrimSpace(st)) > 0 {
			fmt.Fprintf(&b, "--- that run has ended on a panic that the next start will file; the runtime's output (masked here, not yet in the file running.stack):\n%s\n", tailLines(st, bundleCrashMax))
		}
	}
	if t := writeCheckText(*stateDir); t != "" {
		fmt.Fprintf(&b, "WRITE CHECK PENDING: %s\n", t)
	}
	if l := readLoop(crashDir(*stateDir)); l.Last != nil {
		fmt.Fprintf(&b, "the run before the current one ended: %s; crashes in a row: %d\n", l.Last.Kind, l.Count)
	}
	nEnded, nContained, shown := 0, 0, 0
	for _, f := range crashFiles(*stateDir) {
		if f.contained() {
			if nContained++; nContained > bundleContained {
				continue
			}
		} else if nEnded++; nEnded > bundleCrashes {
			continue
		}
		data, err := os.ReadFile(f.Path)
		if err != nil {
			continue
		}
		shown++
		lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		cut := ""
		if len(lines) > bundleCrashMax {
			cut = fmt.Sprintf("\n[... %d more line(s) in the file]", len(lines)-bundleCrashMax)
			lines = lines[:bundleCrashMax]
		}
		// the file's first line speaks about the file on disk; here it is masked
		fmt.Fprintf(&b, "--- %s (%d bytes)\n%s%s\n", f.Name, f.Size, strings.Join(lines[min(1, len(lines)):], "\n"), cut)
	}
	if shown == 0 {
		b.WriteString("(no crash report: the service has not crashed, or it has not run with this state directory)\n")
	}

	sec("doctor")
	var d bytes.Buffer
	if err := runDoctor(context.Background(), *cfgPath, *metrics, *stateDir, &d); err != nil {
		fmt.Fprintf(&d, "(doctor reported: %v)\n", err)
	}
	b.WriteString(d.String())

	// the log: every source there is. The service's own file exists wherever it
	// can write its state directory (a container has no journal).
	type src struct {
		name string
		text string
	}
	var logs []src
	if *logFile != "" {
		if data, err := os.ReadFile(*logFile); err != nil {
			fmt.Fprintf(&b, "\nlog file %s not readable: %v\n", *logFile, err)
		} else {
			logs = append(logs, src{"the file given with -log", tailLines(data, 5000)})
		}
	}
	if own := readServiceLog(*stateDir); len(own) > 0 {
		logs = append(logs, src{"the service's own log file (state directory, log/service.log; masked as it is written)", tailLines(own, 5000)})
	}
	if _, err := exec.LookPath("journalctl"); err == nil {
		if o, err := exec.Command("journalctl", "-u", "controller-sidecar", "--no-pager", "-o", "short-iso", "--since", fmt.Sprintf("%d hours ago", *hours)).CombinedOutput(); err != nil {
			fmt.Fprintf(&b, "\njournalctl failed: %v\n%s\n", err, tailLines(o, 20))
		} else if len(bytes.TrimSpace(o)) > 0 {
			logs = append(logs, src{fmt.Sprintf("the systemd journal, last %d h", *hours), tailLines(o, 5000)})
		}
	}
	if len(logs) == 0 {
		sec("service log")
		b.WriteString("no log found: the service has not run with this state directory (it keeps its own log there), there is no journal, and no -log file was given. In a container, run this inside the service's container: docker compose exec controller-sidecar controller-sidecar bundle -o - > bundle.txt\n")
	}
	for _, l := range logs {
		sec("service log, " + l.name + ": intent, heartbeat, warnings and errors only")
		b.WriteString(filterLog(l.text))
		sec("service log, " + l.name + ": every line around a panic or fatal error, and the last 200 lines")
		b.WriteString(aroundFatal(l.text, 200))
	}

	for _, f := range []struct {
		name, file string
		n          int
	}{
		{"audit log (last 200 lines)", *stateDir + "/cx-write-audit.jsonl", 200},
		{"managed switch audit log (last 200 lines)", *stateDir + "/cx-managed-audit.jsonl", 200},
		{"AP audit log (last 200 lines)", *stateDir + "/ap-managed-audit.jsonl", 200},
		{"remembered BSSIDs", *stateDir + "/ap-bssids.json", 100},
		{"intent journal", *stateDir + "/intent-journal.json", 200},
	} {
		sec(f.name)
		if data, err := os.ReadFile(f.file); err != nil {
			fmt.Fprintf(&b, "(not readable: %v)\n", err)
		} else {
			b.WriteString(tailLines(data, f.n) + "\n")
		}
	}
	text := sc.apply(b.String())
	if *dest == "-" {
		_, err := io.WriteString(out, text)
		return err
	}
	if err := os.WriteFile(*dest, []byte(text), 0o600); err != nil {
		return err
	}
	fmt.Fprintf(out, "Wrote %s (addresses, MACs, names and secrets masked). Send that file; read it first if you like.\n", *dest)
	return nil
}
