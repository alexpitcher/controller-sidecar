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
	"regexp"
	"strings"
	"time"
)

var (
	macRE    = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?::[0-9a-f]{2}){5}\b`)
	secretRE = regexp.MustCompile(`(?i)((?:password|passwd|secret|token|api[_-]?key|authorization|cookie|psk|passphrase)["']?\s*[:=]\s*)("[^"]*"|(?:bearer\s+|basic\s+)?\S+)`)
	bearerRE = regexp.MustCompile(`(?i)(bearer|token)\s+[A-Za-z0-9._~+/=-]{12,}`)
)

// redact masks MACs (keeping the first byte so the type is still visible) and
// anything that looks like a credential.
var ipv4RE = regexp.MustCompile(`\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b`)

func redact(s string) string {
	s = macRE.ReplaceAllStringFunc(s, func(m string) string { return m[:2] + ":xx:xx:xx:xx:xx" })
	s = secretRE.ReplaceAllString(s, `${1}<redacted>`)
	s = bearerRE.ReplaceAllString(s, `${1} <redacted>`)
	s = ipv4RE.ReplaceAllStringFunc(s, func(m string) string {
		if strings.HasPrefix(m, "127.") {
			return m // the service's own loopback endpoints say nothing about the site
		}
		return "<address>"
	})
	return s
}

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
			strings.Contains(ll, "controller command") || strings.Contains(ll, "never written") || strings.Contains(ll, "started") {
			b.WriteString(l + "\n")
			keep++
		}
	}
	fmt.Fprintf(&b, "(%d line(s) kept)\n", keep)
	return b.String()
}

func bundleMain(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("bundle", flag.ContinueOnError)
	fs.SetOutput(out)
	cfgPath := fs.String("config", defaultConfigPath(), "the config written by setup, or built from the SIDECAR_* environment by the running service")
	hours := fs.Int("hours", 6, "how many hours of service log to include")
	stateDir := fs.String("state-dir", defaultStateDir(), "where the service keeps its audit log and journal")
	logFile := fs.String("log", "", "read the service log from this file instead of journalctl (a service started from a shell)")
	dest := fs.String("o", fmt.Sprintf("controller-sidecar-bundle-%s.txt", time.Now().Format("20060102-1504")), "file to write; - writes to standard output (in a container: ... bundle -o - > bundle.txt)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var b bytes.Buffer
	sec := func(t string) { fmt.Fprintf(&b, "\n===== %s =====\n", t) }
	fmt.Fprintf(&b, "controller-sidecar bundle, version %s, %s\n", version, time.Now().UTC().Format(time.RFC3339))

	sec("config (secrets are never in it; addresses are masked below)")
	if c, err := config.Load(*cfgPath); err != nil {
		fmt.Fprintf(&b, "(config not readable: %v)\n", err)
	} else {
		fmt.Fprintf(&b, "mode=%s production=%v managed_cx=%v managed_ap=%v managed_apply=%v\nswitch_persona=%s ap_persona=%s uplink_ports=%v\nmist_enabled=%v aoscx_enabled=%v\n",
			c.Mode, c.Production(), c.Service.ManagedCX, c.Service.ManagedAP, c.Service.ManagedApply,
			c.Personas.Switch.UnifiModel, c.Personas.AP.UnifiModel, c.Personas.Switch.UplinkPorts, c.Sources.Mist.Enabled, c.Sources.AOSCX.Enabled)
	}
	sec("state files (names and sizes only)")
	if ents, err := os.ReadDir(*stateDir); err == nil {
		for _, e := range ents {
			if info, err := e.Info(); err == nil && !e.IsDir() {
				fmt.Fprintf(&b, "%s %d bytes, changed %s\n", e.Name(), info.Size(), info.ModTime().UTC().Format(time.RFC3339))
			}
		}
	} else {
		fmt.Fprintf(&b, "(not readable: %v)\n", err)
	}
	sec("doctor")
	var d bytes.Buffer
	if err := runDoctor(context.Background(), *cfgPath, "127.0.0.1:9109", &d); err != nil {
		fmt.Fprintf(&d, "(doctor reported: %v)\n", err)
	}
	b.WriteString(d.String())

	sec(fmt.Sprintf("service log, last %d h (intent, heartbeat, warnings and errors only)", *hours))
	if *logFile != "" {
		if data, err := os.ReadFile(*logFile); err != nil {
			fmt.Fprintf(&b, "log file not readable: %v\n", err)
		} else {
			b.WriteString(filterLog(tailLines(data, 5000)))
		}
	} else if _, err := exec.LookPath("journalctl"); err != nil {
		b.WriteString("journalctl not found (a container has none); send the output of `docker compose logs controller-sidecar` by hand\n")
	} else if o, err := exec.Command("journalctl", "-u", "controller-sidecar", "--no-pager", "-o", "short-iso", "--since", fmt.Sprintf("%d hours ago", *hours)).CombinedOutput(); err != nil {
		fmt.Fprintf(&b, "journalctl failed: %v\n%s\n", err, tailLines(o, 20))
	} else {
		keep := 0
		for _, l := range strings.Split(string(o), "\n") {
			ll := strings.ToLower(l)
			if strings.Contains(ll, "intent:") || strings.Contains(ll, "heartbeat") || strings.Contains(ll, "failed") ||
				strings.Contains(ll, "warn") || strings.Contains(ll, "error") || strings.Contains(ll, "production") ||
				strings.Contains(ll, "controller command") || strings.Contains(ll, "never written") || strings.Contains(ll, "started") {
				b.WriteString(l + "\n")
				keep++
			}
		}
		fmt.Fprintf(&b, "(%d line(s) kept)\n", keep)
	}

	for _, f := range []struct {
		name, file string
		n          int
	}{
		{"audit log (last 200 lines)", *stateDir + "/cx-write-audit.jsonl", 200},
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
	if *dest == "-" {
		_, err := io.WriteString(out, redact(b.String()))
		return err
	}
	if err := os.WriteFile(*dest, []byte(redact(b.String())), 0o600); err != nil {
		return err
	}
	fmt.Fprintf(out, "Wrote %s (MACs and secrets masked). Send that file; read it first if you like.\n", *dest)
	return nil
}
