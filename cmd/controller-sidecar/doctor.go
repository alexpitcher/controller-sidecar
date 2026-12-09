package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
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
	"github.com/alexpitcher/controller-sidecar/internal/unifictl"
)

// doctor checks an installed setup end to end and says, in plain words, what is
// wrong and what to do about it. It sends nothing to the controller and only
// reads from the switch and Mist.
func doctorMain(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(out)
	cfgPath := fs.String("config", defaultConfigPath(), "the config written by setup, or built from the SIDECAR_* environment by the running service")
	metrics := fs.String("metrics-addr", "127.0.0.1:9109", "where the running service answers /healthz")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return runDoctor(context.Background(), *cfgPath, *metrics, out)
}

func runDoctor(ctx context.Context, cfgPath, metrics string, out io.Writer) error {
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
		} else if uc, uerr := unifictl.NewClient(k.APIURL, k.Site, key, k.APIPinnedCertSHA, k.APICAFile, aoscx.PinnedTLS); uerr != nil {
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
				if ch, cerr := catalog.ChooseSwitchFP(fp, layout, ""); cerr != nil {
					bad("the switch cannot be shown: "+cerr.Error(), "this switch is larger than any supported persona; see the project notes for supported hardware")
				} else {
					ok("switch login works; %d ports; it shows in UniFi as %s", len(layout), ch.Persona.Name)
				}
			}
		}
		report(personaAddress("switch", cfg.Service.DeviceIP, "", false, fromEnv))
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
						report(personaAddress("access point", cfg.Service.APIP, st.IP, true, fromEnv))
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

// personaAddress works out which address a persona reports (the one the source
// reports now when it has one, the configured one otherwise) and whether it can be
// right. hasLive says the persona's source can report an address at all: the access
// point's can, the switch's is not read. fromEnv picks the wording of the fix.
func personaAddress(persona, configured, live string, hasLive, fromEnv bool) addressReport {
	key, env := "service.device_ip", setup.EnvSwitchIP
	if hasLive {
		key, env = "service.ap_ip", setup.EnvMistAPIP
	}
	fix := "set " + key + " in the config to the " + persona + "'s real address and restart the service"
	if fromEnv {
		fix = "set " + env + " to the " + persona + "'s real address and start the container again (`docker compose up -d`)"
	}
	var r addressReport
	reported, where := strings.TrimSpace(configured), "the configured "+key
	if ip := net.ParseIP(strings.TrimSpace(live)).To4(); ip != nil && !ip.IsUnspecified() {
		reported, where = ip.String(), "read from Mist now; "+key+" is used only when Mist reports none"
		if config.IsDocumentationIP(configured) {
			r.Note = key + " is " + strings.TrimSpace(configured) + ", an address reserved for documentation; it is not used while Mist reports the " + persona + "'s address"
		}
	} else if hasLive {
		where += "; Mist reports no address for it"
	}
	switch {
	case reported == "":
		r.Note = "the " + persona + " persona's address is not in this config (" + key + "), so it comes from the command line of the service"
	case config.IsDocumentationIP(reported):
		r.Warn = "the " + persona + " persona reports " + reported + " to UniFi (" + where + "): an address reserved for documentation, so UniFi shows an address the device does not have"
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
