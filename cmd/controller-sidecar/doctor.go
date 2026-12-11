package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/catalog"
	"github.com/alexpitcher/controller-sidecar/internal/compat"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/secret"
	"github.com/alexpitcher/controller-sidecar/internal/setup"
	"github.com/alexpitcher/controller-sidecar/internal/tlspin"
	"github.com/alexpitcher/controller-sidecar/internal/unifictl"
)

// doctor checks an installed setup end to end and says, in plain words, what is
// wrong and what to do about it. It sends nothing to the controller and only
// reads from the switch and Mist.
func doctorMain(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(out)
	cfgPath := fs.String("config", defaultConfigPath(), "the config written by setup, or built from the SIDECAR_* environment by the running service")
	metrics := fs.String("metrics-addr", defaultMetricsAddr(), "where the running service answers /healthz")
	stateDir := fs.String("state-dir", defaultStateDir(), "the service's state directory (crash reports are looked for there)")
	ackWrite := fs.Bool("ack-write-check", false, "say that the device was compared with UniFi after a write worker panicked, and clear that warning; checks nothing else")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *ackWrite {
		t := writeCheckText(*stateDir)
		if t == "" {
			fmt.Fprintln(out, "no write check is pending: nothing to acknowledge")
			return nil
		}
		if err := os.Remove(writeCheckPath(*stateDir)); err != nil {
			return fmt.Errorf("the warning could not be cleared (run this as the service's user): %w", err)
		}
		fmt.Fprintf(out, "acknowledged and cleared: %s\n", t)
		return nil
	}
	return runDoctor(context.Background(), *cfgPath, *metrics, *stateDir, out)
}

func runDoctor(ctx context.Context, cfgPath, metrics, stateDir string, out io.Writer) error {
	fails := 0
	ok := func(f string, a ...any) { fmt.Fprintf(out, "  OK    "+f+"\n", a...) }
	bad := func(what, fix string) { fails++; fmt.Fprintf(out, "  FAIL  %s\n        Fix: %s\n", what, fix) }
	note := func(f string, a ...any) { fmt.Fprintf(out, "  note  "+f+"\n", a...) }
	warns := 0
	warn := func(what, fix string) { warns++; fmt.Fprintf(out, "  WARN  %s\n        Fix: %s\n", what, fix) }
	// report prints one persona's address line (see personaAddress).
	report := func(a addressReport) {
		switch {
		case a.Warn != "":
			warn(a.Warn, a.Fix)
		case a.OK != "":
			ok("%s", a.OK)
		}
		if a.Note != "" {
			note("%s", a.Note)
		}
	}

	// Where a fix is made: the wizard, or the container's environment.
	redo, listProd := "run `sudo controller-sidecar setup` again", "add it in setup"
	fromEnv := strings.HasPrefix(cfgPath, envConfigDir(defaultStateDir()))
	if fromEnv {
		redo, listProd = "correct the SIDECAR_* variables and start the container again (`docker compose up -d`)", "set "+setup.EnvProdControllers
	}
	fmt.Fprintln(out, "controller-sidecar doctor")
	cfg, err := config.Load(cfgPath)
	if err != nil {
		bad("the config "+cfgPath+" is not valid: "+err.Error(), redo+", or fix the line it names")
		return fmt.Errorf("%d problem(s) found", fails)
	}
	ok("config is valid")
	for _, d := range cfg.Sources.Other {
		if d.Enabled && (d.Type == "central-ap" || d.Type == "central-switch") {
			warn("the "+d.Type+" source reads Aruba Central with an API client whose rate limit is shared with every other tool that uses the same client, and Central's limit is lower than HPE documents: a refusal stops those tools too, for as long as Central says (docs/37)",
				"give this service an API client of its own, and leave poll_seconds unset (every 30 minutes)")
		}
	}

	// controller
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	informURL, err := emu.ResolveInformURL(rctx, cfg.Controller.InformURL)
	cancel()
	if err != nil {
		bad("the controller address does not resolve: "+err.Error(), "use the controller's IP address: "+redo)
	} else if cfg.Production() {
		if herr := checkProduction(informURL, cfg.Controller.ProductionHosts); herr != nil {
			bad("production mode: "+herr.Error(), "the controller must be a private IP address that production_hosts names")
		} else {
			ok("PRODUCTION MODE: the controller is your real home controller, write scope only")
		}
	} else if berr := checkControllerBoundary(informURL, cfg.Controller.ProductionHosts, false); berr != nil {
		bad("controller address refused: "+berr.Error(), "this must be your TEST controller on a private address; it must not be listed as production")
	} else {
		u, _ := url.Parse(informURL)
		port := u.Port()
		if port == "" {
			port = "80"
		}
		c, derr := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
		if derr != nil {
			bad("cannot connect to the controller at "+net.JoinHostPort(u.Hostname(), port), "check the address, that the controller is running, and that no firewall blocks port "+port)
		} else {
			c.Close()
			ok("the test controller answers on %s", net.JoinHostPort(u.Hostname(), port))
		}
	}
	if len(cfg.Controller.ProductionHosts) == 0 {
		note("no production controller address is listed; %s so it can never be contacted", listProd)
	}

	// secrets
	for name, ref := range map[string]string{"switch password": cfg.Sources.AOSCX.CredentialRef, "Mist token": cfg.Sources.Mist.CredentialRef} {
		if ref == "" || (name == "Mist token" && !cfg.Sources.Mist.Enabled) {
			continue
		}
		if _, err := secret.Read(ref); err != nil {
			bad("cannot read the "+name+": "+err.Error(), "the file must exist and be readable only by its owner (chmod 600); to rewrite it correctly, "+redo)
		} else {
			ok("%s file is present and private", name)
		}
	}

	// controller REST API (optional: only for naming the two persona devices)
	if k := cfg.Controller; k.APIURL != "" {
		if key, kerr := secret.Read(k.APIKeyRef); kerr != nil {
			bad("cannot read the controller API key: "+kerr.Error(), "the file must exist and be readable only by its owner (chmod 600)")
		} else if uc, uerr := unifictl.NewClient(k.APIURL, k.Site, key, k.APIPinnedCertSHA, k.APICAFile, tlspin.Named); uerr != nil {
			bad("controller API settings: "+uerr.Error(), "fix controller.api_url / api_pinned_cert_sha256 / api_ca_file")
		} else {
			cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			super, cerr := uc.Check(cctx)
			cancel()
			switch {
			case cerr != nil:
				bad("controller API: "+humanize(cerr), "check controller.api_url, that the certificate pin still matches, and create a new API key in Network > Settings > Control Plane > Integrations if it was revoked")
			case !super:
				bad("the controller API key is valid but is not a full administrator, so it cannot rename devices", "create the key while signed in as a local administrator")
			default:
				ok("controller API key works; the two persona devices will be named after their hostnames when unnamed")
				vctx, vcancel := context.WithTimeout(ctx, 15*time.Second)
				ver, verr := uc.Version(vctx)
				vcancel()
				if verr != nil {
					note("controller version could not be read (%s), so its support level is unknown", humanize(verr))
				} else if r := compat.Classify(ver); r.Level == compat.Verified {
					ok("%s", r.Message)
				} else {
					note("%s", r.Message)
				}
			}
		}
	}

	mistIP := "" // the access point's address as Mist reports it now
	// switch
	if cfg.Sources.AOSCX.Enabled {
		s, err := newAOSCXSession(cfg)
		if err == nil {
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			var ifaces map[string]aoscx.Interface
			ifaces, err = s.FetchInterfaces(cctx)
			var layout []aoscx.PortSpec
			var fp catalog.Fingerprint
			if err == nil {
				layout = aoscx.DeriveLayout(ifaces)
				fp = catalog.ProbeFingerprint(cctx, s, layout)
			}
			_ = s.Close(cctx)
			cancel()
			if err == nil {
				if ch, cerr := catalog.ChooseSwitchOpt(fp, layout, "", switchChoiceOptions(cfg.Personas.Switch)); cerr != nil {
					hint := "this switch is larger than any supported persona; see the project notes for supported hardware"
					var mm *catalog.MediumMismatchError
					if errors.As(cerr, &mm) {
						hint = "no UniFi model has this switch's mix of copper ports and cages; personas.switch.allow_medium_mismatch: true accepts ports drawn as the other kind"
					}
					bad("the switch cannot be shown: "+cerr.Error(), hint)
				} else {
					ok("switch login works; %d ports; it shows in UniFi as %s", len(layout), ch.Persona.Name)
				}
			}
		}
		if err != nil {
			bad("cannot read the switch: "+humanize(err), "check the address and password, that the REST API is enabled on the right VRF, and that the certificate pin still matches (a replaced certificate needs a new pin: "+redo+")"+"")
		}
	}

	// Mist
	if cfg.Sources.Mist.Enabled {
		c, err := newMistClient(cfg)
		if err == nil {
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			var stats []mist.APStat
			stats, err = c.GetAPStats(cctx)
			cancel()
			if err == nil {
				found := false
				want, _ := model.NormalizeMAC(cfg.Sources.Mist.APMAC)
				for _, st := range stats {
					if m, _ := model.NormalizeMAC(st.MAC); m == want {
						found = true
						mdl := ""
						if st.Model != nil {
							mdl = *st.Model
						}
						if _, cerr := catalog.ChooseAP(mdl); cerr != nil {
							bad("the access point model "+mdl+" is not supported yet", "see the project notes for supported access points")
						} else {
							ok("Mist token works; the access point (%s) is found and supported", mdl)
							mistWriteRoleNote(ctx, cfg, note)
						}
						mistIP = st.IP
					}
				}
				if !found {
					bad("the configured access point was not found at that Mist site", "check the AP MAC and site: "+redo)
				}
			}
		}
		if err != nil {
			bad("cannot read Mist: "+humanize(err), "check the API token (it may have expired or lack access to the site) and that the cloud region is the one you log in to")
		}
	}

	// which identity each persona has, and why: the configuration when it says,
	// else what the service decided and kept in its state directory
	for _, p := range []struct{ role, name, configured string }{
		{"switch", "switch", cfg.Personas.Switch.Identity}, {"ap", "access point", cfg.Personas.AP.Identity},
	} {
		// `run` keeps adoption state in <state-dir>/adoption; a unit that runs
		// `lab -state-dir` keeps it in the directory itself
		for _, dir := range []string{filepath.Join(stateDir, "adoption"), stateDir} {
			if msg := identityLine(p.name, p.configured, dir, p.role); msg != "" {
				ok("%s", msg)
				break
			}
		}
	}

	// the address each persona reports: what the running service says it sends when it
	// answers, what the config would make it send otherwise
	running, answered := serviceAddresses("http://" + metrics + "/metrics")
	// without the service's own word, the config decides: unless real_address is
	// "always" a persona starts on a placeholder, which is not a fault
	heldByConfig := func(dev string) bool { return running[dev] == nil && cfg.Telemetry.RealAddressMode() != "always" }
	holdLine := func(persona string) addressReport {
		return addressReport{OK: "the " + persona + " persona starts on a placeholder address and reports its real one only once that is safe (telemetry.real_address: " + cfg.Telemetry.RealAddressMode() + ", issue #3); the running service did not say which it reports now"}
	}
	hasAP := cfg.Sources.Mist.Enabled && cfg.Sources.Mist.APMAC != ""
	hasSwitch := cfg.Sources.AOSCX.Enabled || (cfg.Sources.Mist.Enabled && cfg.Sources.Mist.SwitchMAC != "")
	if _, ok := running["switch"]; ok || hasSwitch {
		if heldByConfig("switch") {
			report(holdLine("switch"))
		} else {
			report(personaAddress("switch", cfg.Service.DeviceIP, "", false, fromEnv, running["switch"], answered, metrics))
		}
	}
	if _, ok := running["ap"]; ok || hasAP {
		// the source's address counts only when the service is told to report it
		follow := cfg.Telemetry.APAddressFromSource
		if !follow {
			mistIP = ""
		}
		if heldByConfig("ap") {
			report(holdLine("access point"))
		} else {
			report(personaAddress("access point", cfg.Service.APIP, mistIP, hasAP && follow, fromEnv, running["ap"], answered, metrics))
		}
	}

	// the running service: the health port is the truth; systemd is only asked when it does not answer
	healthy := false
	hc := http.Client{Timeout: 3 * time.Second}
	if resp, herr := hc.Get("http://" + metrics + "/healthz"); herr == nil {
		resp.Body.Close()
		healthy = true
		if resp.StatusCode == http.StatusOK {
			ok("the service is running and reports healthy: devices connected, sources fresh")
		} else {
			bad(fmt.Sprintf("the service is running but unhealthy (HTTP %d)", resp.StatusCode), "adopt the devices in the controller (Devices > Adopt) and wait a minute; the service log (`journalctl -u controller-sidecar -e`, or `docker compose logs controller-sidecar`) says which source is stale")
		}
	}
	if !healthy {
		if _, lerr := exec.LookPath("systemctl"); lerr == nil {
			if o, _ := exec.Command("systemctl", "is-active", "controller-sidecar").Output(); strings.TrimSpace(string(o)) == "active" {
				ok("the service is running (systemd) but its health page %s did not answer", metrics)
			} else {
				bad("the service is not running", "start it with `sudo systemctl start controller-sidecar`; see why it stopped in the service log (`journalctl -u controller-sidecar -e`, or `docker compose logs controller-sidecar`)")
			}
		} else {
			note("the service's health page is not reachable from here (%s); that is fine if the service is not running yet", metrics)
		}
	}

	doctorCrashes(stateDir, time.Now(), ok, warn, note)

	if fails > 0 {
		fmt.Fprintf(out, "\n%d problem(s) found.\n", fails)
		return errors.New("doctor found problems")
	}
	if warns > 0 {
		fmt.Fprintf(out, "\nNo problems found; %d warning(s) above.\n", warns)
		return nil
	}
	fmt.Fprintln(out, "\nEverything checked is fine.")
	return nil
}

// addressReport is what doctor says about the address one persona reports to UniFi:
// an OK line or a warning with its fix, and optionally a note.
type addressReport struct{ OK, Warn, Fix, Note string }

// serviceAddress is what the running service says about the address one persona
// reports: where it comes from and whether it is in a documentation range. The
// service does not publish the address itself (no identifiers in metrics).
type serviceAddress struct {
	FromSource    bool
	Documentation bool
	// Held: a placeholder is reported on purpose (issue #3); Release is
	// "pending" (the real address follows) or "never".
	Held    bool
	Release string
}

var addressLine = regexp.MustCompile(`^` + addressMetric + `\{(.*)\} 1$`)
var labelPair = regexp.MustCompile(`(\w+)="([^"]*)"`)

// serviceAddresses reads that from the running service's metrics page, keyed
// "switch" / "ap". answered is false when the page did not answer.
func serviceAddresses(url string) (out map[string]*serviceAddress, answered bool) {
	out = map[string]*serviceAddress{}
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Get(url)
	if err != nil {
		return out, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, false
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		m := addressLine.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		l := map[string]string{}
		for _, p := range labelPair.FindAllStringSubmatch(m[1], -1) {
			l[p[1]] = p[2]
		}
		if l["device"] != "" {
			out[l["device"]] = &serviceAddress{FromSource: l["origin"] == "source", Documentation: l["documentation"] == "true", Held: l["origin"] == "held", Release: l["release"]}
		}
	}
	return out, true
}

// personaAddress works out which address a persona reports and whether it can be
// right. When the running service answered (running != nil) its own statement is
// judged: that covers an address given on the service's command line, which the
// config does not hold. Otherwise the config is judged: the address the source
// reports now when it has one (hasLive: Mist's access point), the configured one if
// not. When neither is known that is said, not passed over. fromEnv picks the
// wording of the fix; answered and metrics describe the service's health port.
func personaAddress(persona, configured, live string, hasLive, fromEnv bool, running *serviceAddress, answered bool, metrics string) addressReport {
	key, env, flag := "service.device_ip", setup.EnvSwitchIP, "-device-ip"
	if persona != "switch" {
		key, env, flag = "service.ap_ip", setup.EnvMistAPIP, "-ap-ip"
	}
	configured = strings.TrimSpace(configured)
	liveIP := ""
	if ip := net.ParseIP(strings.TrimSpace(live)).To4(); ip != nil && !ip.IsUnspecified() {
		liveIP = ip.String()
	}
	var r addressReport
	if running != nil && running.Held {
		r.OK = "the " + persona + " persona reports a placeholder address to UniFi for now (the running service says so): its real address follows once the real device's MAC has been attached to the persona for long enough that UniFi no longer lists the device as a separate client (issue #3)"
		if running.Release == "never" {
			r.OK = "the " + persona + " persona reports a placeholder address to UniFi, on purpose (the running service says so): UniFi would see the real address on two devices and raise an alarm (issue #3)"
			r.Note = "to show the " + persona + "'s real address, attach the real device's MAC to the persona: docs/34-device-identity.md"
		}
		return r
	}
	// what is reported (an address, or words for one doctor cannot see), where it
	// comes from, and whether it is a documentation address
	var reported, where string
	var doc, fromCommandLine, usesFallback bool
	switch {
	case running != nil && running.FromSource:
		reported, doc = liveIP, running.Documentation
		if reported == "" {
			reported = "the address its source reports"
		}
		where = "the running service says so: read from the access point's source; " + key + " is a fallback, used only when the source reports none"
	case running != nil:
		usesFallback = true
		reported, doc = configured, running.Documentation
		where = "the running service says so: the configured " + key
		// the service's address is not this config's when the config has none, or when
		// the two disagree on being a documentation address: it was given as a flag
		if configured == "" || config.IsDocumentationIP(configured) != doc {
			fromCommandLine = true
			reported = "an address that is not reserved for documentation"
			if doc {
				reported = "an address reserved for documentation"
			}
			where = "the running service says so: given to it as " + flag + " on its command line, not " + key + " from this config; doctor cannot see the value"
		}
		if hasLive {
			where += "; the source has reported no address for it yet"
		}
	default:
		usesFallback = liveIP == ""
		reported, where = configured, "the configured "+key
		if liveIP != "" {
			reported, where = liveIP, "read from Mist now; "+key+" is a fallback, used only when Mist reports none"
		} else if hasLive {
			where += "; Mist reports no address for it"
		}
		doc = config.IsDocumentationIP(reported)
		if reported != "" && answered {
			where += "; the running service does not say what it sends (an older version), so this is what the config makes it send"
		} else if reported != "" {
			where += "; the running service did not answer on " + metrics + ", so this is what the config makes it send"
		}
	}
	fix := "set " + key + " in the config to the " + persona + "'s real address and restart the service"
	switch {
	case fromCommandLine:
		fix = "change " + flag + " on the service's command line (the systemd unit's ExecStart) to the " + persona + "'s real address, or remove it and set " + key + " in the config, then restart the service"
	case fromEnv:
		fix = "set " + env + " to the " + persona + "'s real address and start the container again (`docker compose up -d`)"
	}
	if !usesFallback && config.IsDocumentationIP(configured) {
		r.Note = key + " is " + configured + ", an address reserved for documentation; it is not used while the source reports the " + persona + "'s address"
	}
	switch {
	case reported == "":
		r.Warn = "the " + persona + " persona's address could NOT be checked: it is not in this config (" + key + "), so it is given as " + flag + " on the service's command line, and the running service did not answer on " + metrics + " to say what it sends"
		if answered {
			r.Warn = "the " + persona + " persona's address could NOT be checked: it is not in this config (" + key + ") and the running service does not say what it sends (an older version)"
		}
		r.Fix = "run doctor on the machine where the service runs, with -metrics-addr set to the service's -metrics-addr; or look at " + flag + " in the service's command line"
	case doc:
		r.Warn = "the " + persona + " persona reports " + reported + " to UniFi (" + where + "): UniFi shows an address in a range reserved for documentation, which the device does not have"
		r.Fix = fix
	default:
		r.OK = "the " + persona + " persona reports " + reported + " to UniFi (" + where + ")"
	}
	return r
}

// humanize turns transport errors into a sentence a person can act on.
func humanize(err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "pinned"), strings.Contains(s, "does not match"):
		return "the switch's certificate is not the one that was trusted"
	case strings.Contains(s, "401"), strings.Contains(s, "403"), strings.Contains(s, "rejected"):
		return "the login or token was rejected"
	case strings.Contains(s, "timeout"), strings.Contains(s, "deadline"):
		return "it did not answer in time"
	case strings.Contains(s, "refused"):
		return "the connection was refused"
	}
	return s
}

// mistWriteRoleNote tells the maintainer when the Mist token is read-only: reading works
// (so the check above passed) but managed mode's Wi-Fi writes would be refused (lab
// agent A9, 2026-12-08). It never fails doctor: read-only mode is a valid choice, and
// a token whose role cannot be read is simply not judged.
func mistWriteRoleNote(ctx context.Context, cfg *config.Config, note func(string, ...any)) {
	tok, err := secret.Read(cfg.Sources.Mist.CredentialRef)
	if err != nil {
		return
	}
	d, err := mist.NewDiscoverer(cfg.Sources.Mist.BaseURL, tok, nil)
	if err != nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	role, err := d.HighestRole(cctx)
	if err != nil || role == "" {
		return
	}
	if role == "read" || role == "helpdesk" {
		note("the Mist token's role is %q: it can read but not write, so managed mode's Wi-Fi changes will be refused; create a token with write access if you want managed mode", role)
	}
}

// doctorCrashes says whether the service has crashed lately, and whether it is
// in a crash loop: a supervisor restarts it, so nothing else shows it.
func doctorCrashes(stateDir string, now time.Time, ok func(string, ...any), warn func(what, fix string), note func(string, ...any)) {
	const send = "send the output of `controller-sidecar bundle` (in a container: `docker compose exec controller-sidecar controller-sidecar bundle -o - > bundle.txt`); it includes the reports, masked"
	files := crashFiles(stateDir)
	if _, err := os.Stat(crashDir(stateDir)); err != nil {
		note("no crash reports can be looked for: %s is not readable from here (run doctor as the service's user, or with -state-dir)", crashDir(stateDir))
		return
	}
	if t := writeCheckText(stateDir); t != "" {
		warn(t, writeCheckAck)
	}
	loop := readLoop(crashDir(stateDir))
	if loop.Count >= crashLoopAfter && loop.Last != nil && loop.Last.Kind == "refused" {
		warn(fmt.Sprintf("the service's start has been refused %d times in a row, so each start now waits before it signs in to a device. The refusal: %s", loop.Count, loop.Last.What),
			"correct what the message names; a start after a change to the config, a secret file or the binary is immediate")
		return
	}
	if loop.Count >= crashLoopAfter {
		warn(fmt.Sprintf("the service is in a crash loop: its last %d runs ended the same way soon after starting, so each start now waits before it signs in to a device (newest report: %s)", loop.Count, crashDir(stateDir)), send+"; after a change to the config the next start is immediate")
		return
	}
	recent := 0
	var newest crashFile
	for _, f := range files {
		if now.Sub(f.Mod) < 7*24*time.Hour {
			if recent == 0 {
				newest = f
			}
			recent++
		}
	}
	switch {
	case recent == 0 && len(files) == 0:
		ok("no crash report: the service has not crashed")
	case recent == 0:
		ok("no crash in the last 7 days (%d older report(s) in %s)", len(files), crashDir(stateDir))
	default:
		what := map[string]string{"panic": "the service crashed", "fatal": "the service stopped on an error", "killed": "the service was killed without shutting down",
			"read-panic": "a panic while reading a device was contained (the service kept running)", "write-panic": "a write worker panicked and was stopped"}[newest.Kind]
		warn(fmt.Sprintf("%s %s ago; %d report(s) in the last 7 days, the newest %s", what, now.Sub(newest.Mod).Round(time.Minute), recent, newest.Path), send)
	}
}
