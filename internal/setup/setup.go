// Package setup is the interactive installer: it asks a person a few plain
// questions, checks each answer against the real device or service where it
// can, and writes a validated config plus secret files. Nothing here needs an
// AI or any hand-editing of YAML.
package setup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/catalog"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// Env is everything setup does to the outside world, so tests can replace it.
type Env struct {
	In         *bufio.Reader
	Out        io.Writer
	ReadSecret func(prompt string) (string, error) // no echo on a terminal

	FetchFingerprint func(ctx context.Context, hostport string) (fp, subject string, err error)
	// CXPorts logs in with the given credentials and returns the derived port
	// layout (the login is a real, read-only session).
	CXPorts func(ctx context.Context, base, version, user, pass, fp string) ([]model.PortSpec, catalog.Fingerprint, error)
	// CXVersion asks the switch which REST versions it serves and returns the newest verified one.
	CXVersion func(ctx context.Context, base, fp string) (string, error)
	// MistSites / MistAPs are read-only discovery.
	MistSites func(ctx context.Context, base, token string) ([]mist.Site, error)
	MistAPs   func(ctx context.Context, base, token, site string) ([]mist.AP, error)

	ConfigDir string // where config.yaml and the secret files go
}

// Result is what was decided; Render turns it into files.
type Result struct {
	Production        bool // the controller is the maintainer's real one: mode production, write scope only
	InformHost        string
	ProductionHosts   []string
	CXBase, CXUser    string
	CXVersion         string
	CXPass, CXPin     string
	CXHost            string
	SwitchRealModel   string
	MistBase          string
	MistToken         string
	MistSite          string
	APMAC, APIP       string
	APModel           string
	DeviceIP          string
	ManagedCX         bool
	ManagedAP         bool
	ManagedApply      bool
	ReadOnlyOnly      bool
	CXSecretPath      string
	MistSecretPath    string
	ConfigPath        string
	ManagementVLANs   []int
	UplinkPorts       []string // real ports facing the gateway (environment configuration; the wizard does not ask)
	APIKey, APIPin    string   // optional: rename the two persona devices (production only)
	APIKeyPath        string
	NotesForTheReader []string
}

type asker struct{ e Env }

func (a asker) say(f string, args ...any) { fmt.Fprintf(a.e.Out, f+"\n", args...) }

func (a asker) line() (string, error) {
	s, err := a.e.In.ReadString('\n')
	if err != nil && (err != io.EOF || s == "") {
		return "", errors.New("input ended before the setup was finished (nothing was written)")
	}
	return strings.TrimSpace(s), nil
}

// ask repeats until validate accepts. A blank answer takes def when there is one.
func (a asker) ask(label, def string, validate func(string) error) (string, error) {
	for {
		if def != "" {
			fmt.Fprintf(a.e.Out, "%s [%s]: ", label, def)
		} else {
			fmt.Fprintf(a.e.Out, "%s: ", label)
		}
		s, err := a.line()
		if err != nil {
			return "", err
		}
		if s == "" {
			s = def
		}
		if validate != nil {
			if err := validate(s); err != nil {
				a.say("  That will not work: %v", err)
				continue
			}
		}
		return s, nil
	}
}

func (a asker) yes(label string, def bool) (bool, error) {
	d := "y/N"
	if def {
		d = "Y/n"
	}
	for {
		fmt.Fprintf(a.e.Out, "%s [%s]: ", label, d)
		s, err := a.line()
		if err != nil {
			return false, err
		}
		switch strings.ToLower(s) {
		case "":
			return def, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
		a.say("  Please answer y or n.")
	}
}

func (a asker) pick(label string, options []string) (int, error) {
	for i, o := range options {
		a.say("  %d) %s", i+1, o)
	}
	s, err := a.ask(label, "1", func(v string) error {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > len(options) {
			return fmt.Errorf("enter a number from 1 to %d", len(options))
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	n, _ := strconv.Atoi(s)
	return n - 1, nil
}

func validHost(s string) error {
	h := s
	if i := strings.LastIndex(s, ":"); i > 0 && !strings.Contains(s[i+1:], ":") && net.ParseIP(s) == nil {
		h = s[:i]
	}
	if net.ParseIP(h) != nil {
		return nil
	}
	if h == "" || strings.ContainsAny(h, " /\t@?#") {
		return errors.New("enter an IP address or host name, for example 192.168.1.10")
	}
	return nil
}

func hostOnly(s string) string {
	if h, _, err := net.SplitHostPort(s); err == nil {
		return h
	}
	return s
}

// Run asks the questions and returns the decisions. It writes nothing.
func Run(ctx context.Context, e Env) (*Result, error) {
	a := asker{e}
	r := &Result{}
	a.say("controller-sidecar setup")
	a.say("==================")
	a.say("This makes your Aruba switch and Mist access point appear in a UniFi controller.")
	a.say("It asks a few questions, checks each answer, and writes the files. Nothing is changed")
	a.say("on your switch or access point unless you say so at the end.\n")

	// 1. controller
	a.say("1. The UniFi controller to show them in")
	host, err := a.ask("   Address of the controller (IP address)", "", validHost)
	if err != nil {
		return nil, err
	}
	r.InformHost = hostOnly(host)
	prodNet, err := a.yes("   Is this the controller that runs your real network (production)?", false)
	if err != nil {
		return nil, err
	}
	if prodNet {
		a.say("\n   Production: two devices appear in your real UniFi site. With managed mode on, changes you")
		a.say("   make to them in UniFi are written to the real switch and access point, and only inside the")
		a.say("   write scope: any VLAN except VLAN 1 and your management VLANs, switch ports other than the uplinks and the port facing this")
		a.say("   host (learned from the network), and Wi-Fi networks you create in UniFi (a Wi-Fi network that already exists on the AP is never touched). Everything else is read only.")
		ok, err := a.yes("   Run in production mode?", false)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("not confirmed; setup stops here")
		}
		r.Production = true
		r.ProductionHosts = []string{r.InformHost}
		a.say("\n   Optional: show the real hostnames in UniFi. The two devices appear there as \"EAV XG 24 PoE\" and \"E7\".")
		a.say("   With a UniFi Network API key (Network > Settings > Control Plane > Integrations > Create API Key) this tool")
		a.say("   renames just those two devices to their real hostnames, and only while you have not named them yourself.")
		want, err := a.yes("   Give the two devices their real hostnames?", false)
		if err != nil {
			return nil, err
		}
		if want {
			if r.APIKey, err = e.ReadSecret("   The API key (typing is hidden): "); err != nil {
				return nil, err
			}
			if strings.TrimSpace(r.APIKey) == "" {
				return nil, errors.New("no API key given")
			}
			fctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			cfp, csubj, cerr := e.FetchFingerprint(fctx, net.JoinHostPort(r.InformHost, "443"))
			cancel()
			if cerr != nil {
				return nil, fmt.Errorf("cannot reach the controller's HTTPS interface at %s:443: %v", r.InformHost, cerr)
			}
			a.say("   The controller presented a certificate: %s", csubj)
			a.say("   SHA-256 fingerprint: %s", cfp)
			trust, err := a.yes("   Trust exactly this certificate for the controller?", false)
			if err != nil {
				return nil, err
			}
			if !trust {
				return nil, errors.New("controller certificate not trusted; setup stops here")
			}
			r.APIPin = cfp
		}
	} else {
		a.say("   A test controller is expected here, not the one that runs your real network.")
		prod, err := a.ask("   Address(es) of your real/production controller, comma separated, so this tool refuses to ever talk to them (blank if you have none)", "", nil)
		if err != nil {
			return nil, err
		}
		for _, p := range strings.Split(prod, ",") {
			if p = strings.TrimSpace(p); p != "" {
				r.ProductionHosts = append(r.ProductionHosts, p)
			}
		}
		for _, p := range r.ProductionHosts {
			if p == r.InformHost {
				return nil, errors.New("that address is listed as your production controller; answer yes to the production question above if you mean to use it")
			}
		}
		a.say("   Type the word ISOLATED to confirm %s is a test controller and not your production one.", r.InformHost)
		word, err := a.ask("   Confirm", "", nil)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(word, "isolated") {
			return nil, errors.New("not confirmed; setup stops here so nothing can reach a production controller")
		}
	}

	// 2. switch
	a.say("\n2. The Aruba CX switch")
	sw, err := a.ask("   Switch address (IP or name)", "", validHost)
	if err != nil {
		return nil, err
	}
	r.CXHost = hostOnly(sw)
	r.CXUser, err = a.ask("   User name on the switch (read-only is enough to watch; managed mode that writes needs a user that may write)", "monitor", nil)
	if err != nil {
		return nil, err
	}
	if r.CXPass, err = e.ReadSecret("   Password for that user (typing is hidden): "); err != nil {
		return nil, err
	}
	hp := net.JoinHostPort(r.CXHost, "443")
	fctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	fp, subj, ferr := e.FetchFingerprint(fctx, hp)
	cancel()
	if ferr != nil {
		return nil, fmt.Errorf("cannot reach the switch's HTTPS interface at %s: %v (is the REST API enabled on the management VRF? see docs/21-production-runbook.md)", hp, ferr)
	}
	a.say("   The switch presented a certificate: %s", subj)
	a.say("   SHA-256 fingerprint: %s", fp)
	a.say("   Check it against the switch (`show https-server` or its web page). A match means you are talking to your switch.")
	ok, err := a.yes("   Trust exactly this certificate?", false)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("certificate not trusted; setup stops here")
	}
	r.CXPin = fp
	r.CXBase = "https://" + hp
	if hp2 := strings.TrimSuffix(hp, ":443"); hp2 != hp {
		r.CXBase = "https://" + hp2
	}
	vctx, vcancel := context.WithTimeout(ctx, 15*time.Second)
	ver, verr := e.CXVersion(vctx, r.CXBase, r.CXPin)
	vcancel()
	if verr != nil {
		return nil, fmt.Errorf("cannot choose a REST version for the switch: %v (open https://<switch>/rest to see what it serves; this release is verified on %s)", verr, strings.Join(aoscx.VerifiedVersions, " and "))
	}
	r.CXVersion = ver
	a.say("   The switch serves REST %s; using it.", ver)
	cctx, cancel2 := context.WithTimeout(ctx, 30*time.Second)
	layout, cfp, cerr := e.CXPorts(cctx, r.CXBase, r.CXVersion, r.CXUser, r.CXPass, r.CXPin)
	cancel2()
	if cerr != nil {
		hint := ""
		if strings.Contains(cerr.Error(), "HTTP 404") {
			hint = ` (HTTP 404 on login usually means the switch's REST API does not serve the version chosen; open https://<switch>/rest in a browser to see the versions it offers, and see "Before you start" in docs/21-production-runbook.md)`
		}
		return nil, fmt.Errorf("could not log in and read the switch: %v%s", cerr, hint)
	}
	ch, cherr := catalog.ChooseSwitchFP(cfp, layout, "")
	if cherr != nil {
		return nil, cherr
	}
	a.say("   Logged in. It has %d ports; it will appear in UniFi as the model %s.", len(layout), ch.Persona.Name)
	r.SwitchRealModel = "auto-detected"
	r.DeviceIP = r.CXHost
	if net.ParseIP(r.DeviceIP) == nil {
		if r.DeviceIP, err = a.ask("   IP address the switch should show in UniFi", "", func(v string) error {
			if net.ParseIP(v) == nil {
				return errors.New("enter an IP address")
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}

	// 3. Mist
	a.say("\n3. The Mist access point (optional)")
	withAP, err := a.yes("   Show a Mist access point too?", true)
	if err != nil {
		return nil, err
	}
	r.MistBase = "https://api.mist.com"
	if withAP {
		hosts := append([]string(nil), config.MistHosts...)
		a.say("   Which Mist cloud do you log in to? Match your Mist portal address, e.g. manage.eu.mist.com -> api.eu.mist.com, manage.gc3.mist.com -> api.gc3.mist.com.")
		labels := make([]string, len(hosts))
		for i, h := range hosts {
			labels[i] = h
		}
		i, err := a.pick("   Number", labels)
		if err != nil {
			return nil, err
		}
		r.MistBase = "https://" + hosts[i]
		if r.MistToken, err = e.ReadSecret("   Mist API token (Organization > Settings > API tokens; typing is hidden): "); err != nil {
			return nil, err
		}
		if err := a.chooseMistAP(ctx, r); err != nil {
			return nil, err
		}
	}

	// 4. write mode
	a.say("\n4. Changing things from UniFi")
	a.say("   Read-only (default): UniFi only displays your devices.")
	if r.Production {
		a.say("   Managed: settings you change in UniFi (port names, PoE, port VLANs on switch ports 2-24, forced speed;")
		a.say("   and on the AP: Wi-Fi networks you create in UniFi, channel, power) are written to the real devices, verified, and undone if they fail.")
	} else {
		a.say("   Managed: settings you change in UniFi (port names, PoE, test VLANs 3900-3999, forced speed;")
		a.say("   and on the AP: SSIDs, channel, power) are written to the real devices, verified, and undone if they fail.")
	}
	mode, err := a.pick("   Choose", []string{"read-only (recommended first)", "managed, DRY RUN (logs what it would write, writes nothing)", "managed, LIVE (writes to the real devices)"})
	if err != nil {
		return nil, err
	}
	if mode > 0 && r.Production {
		a.say("   Your management VLAN(s) are never created or deleted by this tool.")
		v, err := a.ask("   VLAN id(s) that carry switch management, comma separated (blank if you do not use one)", "", func(v string) error {
			_, err := parseVLANs(v)
			return err
		})
		if err != nil {
			return nil, err
		}
		r.ManagementVLANs, _ = parseVLANs(v)
	}
	if mode > 0 {
		r.ManagedCX = true
		r.ManagedApply = mode == 2
		if withAP && r.APMAC != "" {
			q := "   May UniFi change the access point's settings? Say yes ONLY if this AP is yours to experiment on"
			if r.Production {
				q = "   May UniFi create Wi-Fi networks on, and change the radios of, your access point? (existing Wi-Fi networks are never touched)"
			}
			own, err := a.yes(q, false)
			if err != nil {
				return nil, err
			}
			r.ManagedAP = own
		}
		if r.ManagedApply {
			a.say("   LIVE managed mode writes to the real devices. Type WRITE to confirm.")
			w, err := a.ask("   Confirm", "", nil)
			if err != nil {
				return nil, err
			}
			if w != "WRITE" {
				r.ManagedApply = false
				a.say("   Not confirmed: staying with a dry run.")
			}
		}
	} else {
		r.ReadOnlyOnly = true
	}
	return r, nil
}

// parseVLANs reads "10, 20" into ids 2..4094 (blank = none).
func parseVLANs(s string) ([]int, error) {
	var out []int
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		n, err := strconv.Atoi(f)
		if err != nil || n < 2 || n > 4094 {
			return nil, fmt.Errorf("%q is not a VLAN id between 2 and 4094", f)
		}
		out = append(out, n)
	}
	return out, nil
}

func (a asker) chooseMistAP(ctx context.Context, r *Result) error {
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	sites, err := a.e.MistSites(sctx, r.MistBase, r.MistToken)
	if err != nil || len(sites) == 0 {
		a.say("   Could not list your Mist sites (%v). Enter them by hand.", firstErr(err, errors.New("none found")))
		if r.MistSite, err = a.ask("   Mist site ID (the long id in the Mist portal URL)", "", nonEmpty); err != nil {
			return err
		}
		if r.APMAC, err = a.ask("   AP MAC address", "", nonEmpty); err != nil {
			return err
		}
		r.APIP, err = a.ask("   IP address the AP should show in UniFi", "", func(v string) error {
			if net.ParseIP(v) == nil {
				return errors.New("enter an IP address")
			}
			return nil
		})
		return err
	}
	sort.Slice(sites, func(i, j int) bool { return sites[i].Name < sites[j].Name })
	labels := make([]string, len(sites))
	for i, s := range sites {
		labels[i] = s.Name
		if s.Org != "" {
			labels[i] += "  (" + s.Org + ")"
		}
	}
	a.say("   Which site is the access point in?")
	i, err := a.pick("   Number", labels)
	if err != nil {
		return err
	}
	r.MistSite = sites[i].ID
	aps, err := a.e.MistAPs(sctx, r.MistBase, r.MistToken, r.MistSite)
	if err != nil || len(aps) == 0 {
		a.say("   No access points could be listed at that site; the AP will be skipped.")
		return nil
	}
	labels = labels[:0]
	var usable []mist.AP
	for _, ap := range aps {
		if _, cerr := catalog.ChooseAP(ap.Model); cerr != nil {
			a.say("   (skipping %s %s: %v)", ap.Name, ap.Model, cerr)
			continue
		}
		usable = append(usable, ap)
		name := ap.Name
		if name == "" {
			name = "(unnamed " + ap.MAC + ")"
		}
		labels = append(labels, fmt.Sprintf("%s  %s", name, ap.Model))
	}
	if len(usable) == 0 {
		a.say("   None of the access points at that site has a supported UniFi persona yet.")
		r.MistSite = ""
		return nil
	}
	a.say("   Which access point?")
	k, err := a.pick("   Number", labels)
	if err != nil {
		return err
	}
	ap := usable[k]
	r.APMAC, r.APModel, r.APIP = ap.MAC, ap.Model, ap.IP
	if net.ParseIP(r.APIP) == nil {
		if r.APIP, err = a.ask("   IP address the AP should show in UniFi", "", func(v string) error {
			if net.ParseIP(v) == nil {
				return errors.New("enter an IP address")
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func nonEmpty(s string) error {
	if strings.TrimSpace(s) == "" {
		return errors.New("this cannot be empty")
	}
	return nil
}
func firstErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

var cfgTmpl = template.Must(template.New("cfg").Parse(`# Written by controller-sidecar setup. Safe to edit; run "controller-sidecar doctor" afterwards.
mode: {{if .Production}}production{{else}}lab{{end}}
read_only: true
controller:
  inform_url: "http://{{.InformHost}}:8080/inform"
  discovery: false
  production_controller_allowed: false
  production_hosts: [{{range $i, $h := .ProductionHosts}}{{if $i}}, {{end}}"{{$h}}"{{end}}]
{{- if .APIKey}}
  api_url: "https://{{.InformHost}}"
  site: "default"
  api_key_ref: "file:{{.APIKeyPath}}"
  api_pinned_cert_sha256: "{{.APIPin}}"
{{- end}}
personas:
  switch:
    unifi_model: "auto"
    real_vendor: "hpe-aruba"
    real_model: "{{.SwitchRealModel}}"
{{- if .UplinkPorts}}
    uplink_ports: [{{range $i, $p := .UplinkPorts}}{{if $i}}, {{end}}"{{$p}}"{{end}}]
{{- end}}
{{- if .ManagementVLANs}}
    management_vlans: [{{range $i, $v := .ManagementVLANs}}{{if $i}}, {{end}}{{$v}}{{end}}]
{{- end}}
  ap:
    unifi_model: "auto"
    real_vendor: "juniper-mist"
    real_model: "{{if .APModel}}{{.APModel}}{{else}}auto-detected{{end}}"
sources:
  aoscx:
{{- if .CXHost}}
    enabled: true
    base_url: "{{.CXBase}}"
    api_version: "{{.CXVersion}}"
    username: "{{.CXUser}}"
    credential_ref: "file:{{.CXSecretPath}}"
    pinned_cert_sha256: "{{.CXPin}}"
    session_login: true
{{- else}}
    enabled: false
{{- end}}
    allow_http_mutations: false
  mist:
    enabled: {{if .APMAC}}true{{else}}false{{end}}
    base_url: "{{.MistBase}}"
{{- if .APMAC}}
    site_id: "{{.MistSite}}"
    ap_mac: "{{.APMAC}}"
    credential_ref: "file:{{.MistSecretPath}}"
{{- end}}
    allow_http_mutations: false
polling:
  aoscx_seconds: 30
  mist_seconds: 60
  backoff_on_429: true
telemetry:
  client_insights: true
  include_real_client_names: true
  redact_sensitive_log_fields: true
{{- if and .ManagedAP .APMAC (not .Production)}}
lab_owned:
  ap_mac: "{{.APMAC}}"
{{- end}}
service:
{{- if .CXHost}}
  device_ip: "{{.DeviceIP}}"
{{- end}}
{{- if .APMAC}}
  ap_ip: "{{.APIP}}"
{{- end}}
  ack_isolated_controller: {{if .Production}}false{{else}}true{{end}}
  ack_unadopted_model_code: true
  ack_read_only_access: true
  ack_write_access: {{if or .ManagedCX .ManagedAP}}true{{else}}false{{end}}
  managed_cx: {{.ManagedCX}}
  managed_ap: {{.ManagedAP}}
  managed_apply: {{.ManagedApply}}
`))

// Render builds and validates the config text.
func Render(r *Result) (string, error) {
	var sb strings.Builder
	if err := cfgTmpl.Execute(&sb, struct {
		*Result
	}{r}); err != nil {
		return "", err
	}
	if _, err := config.Parse([]byte(sb.String())); err != nil {
		return "", fmt.Errorf("setup produced a config that does not validate (a bug): %w", err)
	}
	return sb.String(), nil
}

// Write stores the config and the two secret files (0600) under dir.
func Write(r *Result, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	r.CXSecretPath = filepath.Join(dir, "aoscx-password")
	r.MistSecretPath = filepath.Join(dir, "mist-token")
	r.ConfigPath = filepath.Join(dir, "config.yaml")
	r.APIKeyPath = filepath.Join(dir, "unifi-api-key")
	text, err := Render(r)
	if err != nil {
		return err
	}
	if r.CXHost != "" {
		if err := os.WriteFile(r.CXSecretPath, []byte(r.CXPass+"\n"), 0o600); err != nil {
			return err
		}
	}
	if r.MistToken != "" {
		if err := os.WriteFile(r.MistSecretPath, []byte(r.MistToken+"\n"), 0o600); err != nil {
			return err
		}
	}
	if r.APIKey != "" {
		if err := os.WriteFile(r.APIKeyPath, []byte(r.APIKey+"\n"), 0o600); err != nil {
			return err
		}
	}
	return os.WriteFile(r.ConfigPath, []byte(text), 0o600)
}

// CXPortsViaREST is the production CXPorts: a real, read-only AOS-CX session.
func CXPortsViaREST(ctx context.Context, base, version, user, pass, fp string) ([]model.PortSpec, catalog.Fingerprint, error) {
	s, err := aoscx.NewSession(aoscx.Options{BaseURL: base, Version: version, Username: user, Password: pass, PinnedCertSHA256: fp})
	if err != nil {
		return nil, catalog.Fingerprint{}, err
	}
	defer s.Close(ctx)
	ifaces, err := s.FetchInterfaces(ctx)
	if err != nil {
		return nil, catalog.Fingerprint{}, err
	}
	layout := aoscx.DeriveLayout(ifaces)
	return layout, catalog.ProbeFingerprint(ctx, s, layout), nil
}
