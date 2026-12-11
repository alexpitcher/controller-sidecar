package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/alexpitcher/controller-sidecar/internal/secret"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/aoss"
	"github.com/alexpitcher/controller-sidecar/internal/aruba"
	"github.com/alexpitcher/controller-sidecar/internal/central"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/hp1910"
	"github.com/alexpitcher/controller-sidecar/internal/junos"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/nokia"
	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c"
)

// The built-in connectors. A new vendor adds its package and one line here
// (docs/23): nothing else in the service names a vendor to build a reader.
func init() {
	connector.RegisterSwitch("aoscx", newAOSCXReader)
	connector.RegisterSwitch("mist-switch", newMistSwitchReader)
	connector.RegisterSwitch(aoss.VendorName, newAOSSReader)
	connector.RegisterSwitchWriters(aoss.VendorName, newAOSSWriters)
	subsetSettings[aoss.VendorName] = "settings.slots, the line cards to show"
	connector.RegisterSwitch("hp1910", newHP1910Reader)
	connector.RegisterSwitchWriters("hp1910", newHP1910Writers)
	connector.RegisterSwitch(junos.VendorName, newJunosReader)
	connector.RegisterSwitchWriters(junos.VendorName, newJunosWriters)
	subsetSettings[junos.VendorName] = "settings.member, the virtual chassis member (or line card) to show"
	connector.RegisterAP("mist-ap", newMistAPReader)
	connector.RegisterAPWriters("mist-ap", newMistAPWriters)
	connector.RegisterAP("aruba-instant", newArubaInstantReader)
	connector.RegisterAP("aruba-aos8", newArubaAOS8Reader)
	connector.RegisterAP("nokia-beacon", newNokiaBeaconReader)
	connector.RegisterAP(central.VendorAP, newCentralAPReader)
	connector.RegisterSwitch(central.VendorSwitch, newCentralSwitchReader)
	connector.RegisterAPWriters(central.VendorAP, newCentralAPWriters)
}

// pollFloor is, per connector type, the poll interval used when the device's
// entry sets none, and the least one accepted. Aruba Central refused the first
// service run, which read four paths of one access point every 60 seconds,
// after about sixteen polls (docs/11); the lab reads the same paths every 30
// minutes without refusal. Until the real limit is known: every 30 minutes,
// and never more often than every five.
var pollFloor = map[string]struct {
	unset, least time.Duration
	cost         string // what one poll sends
}{
	central.VendorAP:     {30 * time.Minute, 5 * time.Minute, "3 requests to Central (AP details, radios, clients), and a fourth (BSSIDs) once an hour"},
	central.VendorSwitch: {30 * time.Minute, 5 * time.Minute, "3 requests to Central (switch details, interfaces, PoE)"},
}

// pollIntervalFor applies pollFloor to a device's poll interval: configured is
// its own poll_seconds (0 when unset), fallback the service's default.
func pollIntervalFor(typ string, configured int, fallback time.Duration) time.Duration {
	d := fallback
	if configured > 0 {
		d = time.Duration(configured) * time.Second
	}
	f, ok := pollFloor[typ]
	if !ok {
		return d
	}
	switch {
	case configured <= 0:
		d = f.unset
	case d < f.least:
		log.Printf("%s: poll_seconds %d is below this connector's floor; polling every %s (the vendor's rate limit is shared and low: docs/37)", typ, configured, f.least)
		d = f.least
	}
	log.Printf("%s: polling every %s; one poll is %s", typ, d, f.cost)
	return d
}

// streamRead is how often the service takes the picture a streaming reader
// keeps in memory. It costs no request: the reader's REST reads follow the
// poll interval (pollFloor), and events arrive on their own.
const streamRead = 30 * time.Second

// streamingReader is a reader whose telemetry arrives as events.
type streamingReader interface {
	Streaming() bool
	SetRESTEvery(time.Duration)
}

// streamInterval is the service's read interval for r: rest (the vendor
// poll interval) unless r streams, in which case r reads the vendor every
// rest and the service reads r every streamRead.
func streamInterval(typ string, r any, rest time.Duration) time.Duration {
	s, ok := r.(streamingReader)
	if !ok || !s.Streaming() {
		return rest
	}
	s.SetRESTEvery(rest)
	log.Printf("%s: telemetry comes from the vendor's event stream; the poll above is the REST read that reconciles it, and the service reads the stream's picture every %s", typ, streamRead)
	return streamRead
}

// centralClients holds one client per Central account of this process, so the
// access point and the switch of one account share its request budget and,
// for Classic Central, its token.
var (
	centralMu      sync.Mutex
	centralClients = map[string]*central.Client{}
)

// centralClient builds the Aruba Central client (docs/37). base_url (the
// account's API host), settings.api ("new" or "classic": the two Centrals take
// different credentials and there is no default), settings.client_id, and the
// client secret as the first line of the credential_ref file.
//
//   - new: optional settings.glp_workspace_id (a GreenLake-platform
//     credential), settings.hourly_budget.
//   - classic: settings.refresh_token_ref (a file: reference to the refresh
//     token of a token made in Central's API Gateway), settings.token_state_file
//     (where each renewed token is kept, 0600, in the state directory);
//     optional settings.daily_budget and settings.daily_reserve.
func centralOptions(s connector.Settings) (central.Options, error) {
	var none central.Options
	if err := need(s, "base_url", "api", "client_id"); err != nil {
		return none, err
	}
	sec := strings.TrimSpace(s["secret"])
	if sec == "" {
		return none, errors.New("missing the client secret: set credential_ref to a file holding it")
	}
	o := central.Options{API: central.API(strings.TrimSpace(s["api"])), BaseURL: s["base_url"], ClientID: strings.TrimSpace(s["client_id"]), ClientSecret: sec,
		GLPWorkspaceID: strings.TrimSpace(s["glp_workspace_id"]), TokenStateFile: strings.TrimSpace(s["token_state_file"]), TokenURL: s["token_url"]}
	// a refusal by Central is remembered across restarts: in the service's
	// state directory, or where settings.hold_file says (a probe command)
	o.HoldFile = strings.TrimSpace(s["hold_file"])
	if o.HoldFile == "" && sessionLedgerDir != "" {
		o.HoldFile = filepath.Join(sessionLedgerDir, "central-hold.json")
	}
	// streaming connections need an id of their own, the same across restarts
	// (docs/39): kept in the state directory
	o.SubscriberID = strings.TrimSpace(s["subscriber_id"])
	if o.SubscriberID == "" && sessionLedgerDir != "" {
		id, err := centralSubscriberID(filepath.Join(sessionLedgerDir, "central-subscriber-id"))
		if err != nil {
			return none, err
		}
		o.SubscriberID = id
	}
	for key, dst := range map[string]*int{"daily_budget": &o.DailyBudget, "daily_reserve": &o.DailyReserve, "hourly_budget": &o.HourlyBudget} {
		if v := strings.TrimSpace(s[key]); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				return none, errors.New("settings." + key + " must be a positive number")
			}
			*dst = n
		}
	}
	if o.API == central.APIClassic {
		if err := need(s, "refresh_token_ref", "token_state_file"); err != nil {
			return none, err
		}
		if !strings.HasPrefix(s["refresh_token_ref"], "file:") {
			return none, errors.New("settings.refresh_token_ref must be a file: reference")
		}
		rt, err := secret.Read(s["refresh_token_ref"])
		if err != nil {
			return none, err
		}
		o.RefreshToken = strings.TrimSpace(rt)
	}
	return o, nil
}

// centralSubscriberID reads the service's streaming subscriber id from path,
// making it on first use. It is not a secret, but it is this install's own.
func centralSubscriberID(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil {
		if id := strings.TrimSpace(string(b)); id != "" {
			return id, nil // NewClient refuses one that is not a UUID
		}
	}
	id := central.NewSubscriberID()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("central: cannot keep the streaming subscriber id: %w", err)
	}
	if err := os.WriteFile(path, []byte(id+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("central: cannot keep the streaming subscriber id: %w", err)
	}
	return id, nil
}

// centralClient is the process's one read-only client of an account.
func centralClient(s connector.Settings) (*central.Client, error) {
	o, err := centralOptions(s)
	if err != nil {
		return nil, err
	}
	// one client per account; the key holds no secret
	key := string(o.API) + "|" + o.BaseURL + "|" + o.ClientID + "|" + o.TokenStateFile
	centralMu.Lock()
	defer centralMu.Unlock()
	if c, ok := centralClients[key]; ok {
		return c, nil
	}
	c, err := central.NewClient(o)
	if err != nil {
		return nil, err
	}
	centralClients[key] = c
	return c, nil
}

// newCentralAPReader: an access point managed by HPE Aruba Networking Central,
// read through Central's API (docs/37). The settings of centralClient plus
// settings.serial (the AP's serial number); optional include_names=true.
// Built from HPE's documentation; never run against Central.
func newCentralAPReader(_ context.Context, s connector.Settings) (connector.APReader, error) {
	if err := need(s, "serial"); err != nil {
		return nil, err
	}
	serial := strings.TrimSpace(s["serial"])
	if err := central.CheckSerial(serial); err != nil {
		return nil, err
	}
	c, err := centralClient(s)
	if err != nil {
		return nil, err
	}
	stream, err := centralStream(s, c)
	if err != nil {
		return nil, err
	}
	return &central.APReader{Client: c, Serial: serial, Names: s["include_names"] == "true", Stream: stream}, nil
}

// centralStream reads settings.stream: Central's streaming API as the source
// of telemetry (docs/39). New Central only, and off unless asked for until it
// has run on Central.
func centralStream(s connector.Settings, c *central.Client) (bool, error) {
	switch v := strings.TrimSpace(s["stream"]); v {
	case "", "false":
		return false, nil
	case "true":
		if c.API() != central.APINew {
			return false, errors.New("settings.stream: streaming is built for new Central only (api: new)")
		}
		return true, nil
	}
	return false, errors.New(`settings.stream must be "true" or "false"`)
}

// centralTestSSIDPrefix is the only kind of Wi-Fi network a Central writer can
// name: the project's test prefix (the same one the guard enforces).
const centralTestSSIDPrefix = "hpen-test-"

// newCentralAPWriters: the write transports of ONE access point in new
// Central (docs/37, "Writes"): its LED, a static channel or transmit power,
// and Wi-Fi networks whose name has the test prefix, each as a profile of
// this project's own at the access point's own (device) scope, removed again
// on restore. The reader's settings plus:
//
//   - settings.write_serial: the serial number of the access point that may be
//     written. It must be given and must equal settings.serial: an entry that
//     only reads an access point (one that serves people) names no
//     write_serial and can never be written, whatever flag is passed.
//   - allow: led, radio, wlan (set by the command, not by the config).
//
// The device's scope id is read from Central's inventory; the client then
// built can send, besides GET and the token request, only POST and DELETE of
// those profiles at that scope (central.WriteScope). Classic Central has no
// writers. Built from HPE's documentation; never run against Central.
func newCentralAPWriters(ctx context.Context, s connector.Settings) (connector.APWriters, error) {
	none := connector.APWriters{}
	if err := need(s, "serial", "write_serial", "allow"); err != nil {
		return none, err
	}
	serial := strings.TrimSpace(s["serial"])
	if strings.TrimSpace(s["write_serial"]) != serial {
		return none, errors.New("settings.write_serial must name the same access point as settings.serial: nothing is written to any other")
	}
	if central.API(strings.TrimSpace(s["api"])) != central.APINew {
		return none, errors.New("Aruba Central writes are built for new Central only (settings.api: new); see docs/37")
	}
	read, err := centralClient(s)
	if err != nil {
		return none, err
	}
	rctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	scopeID, err := central.DeviceScopeID(rctx, read, serial)
	if err != nil {
		return none, err
	}
	ws := &central.WriteScope{ScopeID: scopeID}
	if s.Allowed("wlan") {
		ws.WLANPrefix = centralTestSSIDPrefix
	}
	o, err := centralOptions(s)
	if err != nil {
		return none, err
	}
	o.Write = ws
	wc, err := central.NewClient(o)
	if err != nil {
		return none, err
	}
	w, err := central.NewWriters(wc, serial)
	if err != nil {
		return none, err
	}
	out := connector.APWriters{DeviceID: serial}
	if s.Allowed("led") {
		out.LED = central.LEDWriter{W: w}
	}
	if s.Allowed("radio") {
		out.Radio = central.RadioWriter{W: w}
	}
	if s.Allowed("wlan") {
		out.WLAN = central.WLANWriter{W: w}
	}
	return out, nil
}

// newCentralSwitchReader: a switch managed by Aruba Central, read through
// Central's API. The settings of centralClient plus settings.serial. Central's
// documented API has no port counters and no MAC table: a switch that can be
// read directly (aoscx, aos-s) shows more that way (docs/37).
func newCentralSwitchReader(_ context.Context, s connector.Settings) (connector.SwitchReader, error) {
	if err := need(s, "serial"); err != nil {
		return nil, err
	}
	serial := strings.TrimSpace(s["serial"])
	if err := central.CheckSerial(serial); err != nil {
		return nil, err
	}
	c, err := centralClient(s)
	if err != nil {
		return nil, err
	}
	stream, err := centralStream(s, c)
	if err != nil {
		return nil, err
	}
	return &central.SwitchReader{Client: c, Serial: serial, Stream: stream}, nil
}

func arubaOptions(s connector.Settings) (aruba.Options, error) {
	pw := s["password"]
	if pw == "" {
		pw = strings.TrimSpace(s["secret"])
	}
	if pw == "" {
		return aruba.Options{}, errors.New("missing the password: set credential_ref")
	}
	if err := need(s, "base_url", "username"); err != nil {
		return aruba.Options{}, err
	}
	return aruba.Options{BaseURL: s["base_url"], Username: s["username"], Password: pw, CAFile: s["ca_file"], PinnedCertSHA256: s["pinned_cert_sha256"]}, nil
}

// newArubaInstantReader: an Aruba AP in Instant mode, read through its own
// REST API. base_url (https://<AP or cluster conductor>:4343), username, the
// password (credential_ref), ap_ip (the AP to report, as "show aps" lists it);
// optional pinned_cert_sha256 or ca_file, include_names=true.
func newArubaInstantReader(_ context.Context, s connector.Settings) (connector.APReader, error) {
	if err := need(s, "ap_ip"); err != nil {
		return nil, err
	}
	o, err := arubaOptions(s)
	if err != nil {
		return nil, err
	}
	c, err := aruba.NewInstantClient(o)
	if err != nil {
		return nil, err
	}
	return &aruba.InstantReader{Client: c, APIP: strings.TrimSpace(s["ap_ip"]), Names: s["include_names"] == "true"}, nil
}

// newArubaAOS8Reader: an Aruba AP managed by an ArubaOS 8 mobility controller,
// read through the controller's API. base_url (https://<controller>:4343),
// username, the password (credential_ref), ap_name (the AP's name on the
// controller); optional pinned_cert_sha256 or ca_file.
func newArubaAOS8Reader(_ context.Context, s connector.Settings) (connector.APReader, error) {
	if err := need(s, "ap_name"); err != nil {
		return nil, err
	}
	o, err := arubaOptions(s)
	if err != nil {
		return nil, err
	}
	c, err := aruba.NewAOS8Client(o)
	if err != nil {
		return nil, err
	}
	return &aruba.AOS8Reader{Client: c, APName: strings.TrimSpace(s["ap_name"])}, nil
}

// newNokiaBeaconReader: a Nokia WiFi Beacon read through its local web
// interface (docs/28). base_url (https://<the Beacon's LAN address>), username
// (the web interface's admin user), the password (credential_ref), and
// pinned_cert_sha256 or ca_file (a Beacon's certificate is self-signed);
// optional ap_mac (another Beacon of the same mesh to report instead of the
// one connected to), include_names=true, password_form (plain or hashed; by
// default decided from the device's login challenge).
func newNokiaBeaconReader(_ context.Context, s connector.Settings) (connector.APReader, error) {
	pw := s["password"]
	if pw == "" {
		pw = strings.TrimSpace(s["secret"])
	}
	if pw == "" {
		return nil, errors.New("missing the password: set credential_ref")
	}
	if err := need(s, "base_url", "username"); err != nil {
		return nil, err
	}
	c, err := nokia.NewClient(nokia.Options{BaseURL: s["base_url"], Username: s["username"], Password: pw, PasswordForm: strings.TrimSpace(s["password_form"]), CAFile: s["ca_file"], PinnedCertSHA256: s["pinned_cert_sha256"]})
	if err != nil {
		return nil, err
	}
	return &nokia.Reader{Client: c, APMAC: strings.TrimSpace(s["ap_mac"]), Names: s["include_names"] == "true"}, nil
}

func need(s connector.Settings, keys ...string) error {
	var missing []string
	for _, k := range keys {
		if strings.TrimSpace(s[k]) == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return errors.New("missing setting(s): " + strings.Join(missing, ", "))
	}
	return nil
}

// newAOSCXReader: base_url, api_version, username, password; optional pinned_cert_sha256 or ca_file.
func newAOSCXReader(_ context.Context, s connector.Settings) (connector.SwitchReader, error) {
	if err := need(s, "base_url", "api_version", "username", "password"); err != nil {
		return nil, err
	}
	sess, err := aoscx.NewSession(aoscx.Options{BaseURL: s["base_url"], Version: s["api_version"], Username: s["username"], Password: s["password"], CAFile: s["ca_file"], PinnedCertSHA256: s["pinned_cert_sha256"]})
	if err != nil {
		return nil, err
	}
	return aoscx.NewReader(sess), nil
}

// newAOSSReader (ArubaOS-Switch, e.g. the 2530): base_url, api_version, and
// username with the credential secret (or settings.password), or neither for a
// switch with no user configured. Optional: pinned_cert_sha256 or ca_file,
// allow_http=true (plain HTTP to an isolated lab switch; the password is then
// sent in clear text), client_insight=false (leave out the MAC table and LLDP).
func newAOSSReader(_ context.Context, s connector.Settings) (connector.SwitchReader, error) {
	if err := need(s, "base_url", "api_version"); err != nil {
		return nil, err
	}
	sess, err := aoss.NewSession(aossOptions(s))
	if err != nil {
		return nil, err
	}
	r := &aoss.Reader{S: sess, Clients: s["client_insight"] != "false"}
	// settings.slots: "A" or "A,B" shows only those line cards of a modular chassis
	for sl := range commaSet(s["slots"]) {
		r.Slots = append(r.Slots, sl)
	}
	// opt-in: settings.snmp_community_ref (a file: reference) turns on the
	// SNMPv2c reads for uptime, CPU, memory and PoE budget; snmp_address
	// defaults to the host of base_url
	if ref := s["snmp_community_ref"]; ref != "" {
		if !strings.HasPrefix(ref, "file:") {
			return nil, errors.New("settings.snmp_community_ref must be a file: reference")
		}
		community, err := secret.Read(ref)
		if err != nil {
			return nil, err
		}
		addr := s["snmp_address"]
		if addr == "" {
			u, err := url.Parse(s["base_url"])
			if err != nil || u.Hostname() == "" {
				return nil, errors.New("settings.snmp_address is needed: base_url has no host")
			}
			addr = u.Hostname()
		}
		c, err := snmpv2c.Dial(snmpv2c.Options{Address: addr, Community: strings.TrimSpace(community)})
		if err != nil {
			return nil, err
		}
		r.SNMP = &aoss.Health{C: c}
	}
	return r, nil
}

// newHP1910Reader: settings.address (host or host:port, SNMP over UDP) and the
// SNMPv2c read community as the first line of the credential_ref file;
// optional settings.model (HPE product number) and settings.client_tables=true
// (report the MAC table and LLDP neighbours).
func newHP1910Reader(_ context.Context, s connector.Settings) (connector.SwitchReader, error) {
	if err := need(s, "address"); err != nil {
		return nil, err
	}
	if strings.TrimSpace(s["secret"]) == "" {
		return nil, errors.New("missing the SNMP read community: set credential_ref to a file holding it")
	}
	r, err := hp1910.New(hp1910.Options{Address: s["address"], Community: strings.TrimSpace(s["secret"]), Model: s["model"], Clients: s["client_tables"] == "true"})
	if err != nil {
		return nil, err
	}
	// optional: fill what SNMP lacks (CPU, memory, PoE power) with display commands
	if s["cli_reads"] == "true" {
		if r.CLI, err = hp1910CLI(s); err != nil {
			r.Close(context.Background())
			return nil, err
		}
	}
	return r, nil
}

// hp1910CLI builds the command-line transport from settings: cli_username,
// cli_host_key_sha256 ("SHA256:..."), three file references (cli_password_ref,
// cli_unlock_command_ref, cli_unlock_password_ref) and optionally cli_address
// (the reader's host, port 22, when omitted).
func hp1910CLI(s connector.Settings) (*hp1910.CLI, error) {
	// cli_unlock: "none" is for a switch whose login already lands in the full
	// command line (Comware 7): no unlock command or password is read or sent.
	noUnlock := false
	switch s["cli_unlock"] {
	case "":
	case "none":
		noUnlock = true
	default:
		return nil, errors.New(`settings.cli_unlock must be "none" or absent`)
	}
	refs := []string{"cli_password_ref"}
	if noUnlock {
		if s["cli_unlock_command_ref"] != "" || s["cli_unlock_password_ref"] != "" {
			return nil, errors.New(`settings.cli_unlock is "none": give no cli_unlock_command_ref or cli_unlock_password_ref`)
		}
	} else {
		refs = append(refs, "cli_unlock_command_ref", "cli_unlock_password_ref")
	}
	if err := need(s, append([]string{"address", "cli_username", "cli_host_key_sha256"}, refs...)...); err != nil {
		return nil, err
	}
	secrets := map[string]string{}
	for _, k := range refs {
		if !strings.HasPrefix(s[k], "file:") {
			return nil, errors.New("settings." + k + " must be a file: reference")
		}
		v, err := secret.Read(s[k])
		if err != nil {
			return nil, err
		}
		secrets[k] = v
	}
	cliAddr := s["cli_address"]
	if cliAddr == "" {
		cliAddr = s["address"]
		if h, _, err := net.SplitHostPort(cliAddr); err == nil {
			cliAddr = h
		}
	}
	return hp1910.NewCLI(hp1910.CLIOptions{Address: cliAddr, Username: s["cli_username"], Password: secrets["cli_password_ref"],
		HostKeySHA256: s["cli_host_key_sha256"], UnlockCommand: secrets["cli_unlock_command_ref"], UnlockPassword: secrets["cli_unlock_password_ref"], NoUnlock: noUnlock})
}

// newHP1910Writers: the reader's settings plus the command line the writes go
// through (docs/31): cli_username, cli_host_key_sha256 ("SHA256:..."), three
// file references (cli_password_ref, cli_unlock_command_ref,
// cli_unlock_password_ref), write_ports (comma list of the only ports that may
// be written) and optionally cli_address (the reader's host, port 22, when
// omitted). Only port name, admin state and PoE can be written; the uplink
// ports never, whatever write_ports says.
func newHP1910Writers(ctx context.Context, s connector.Settings) (connector.SwitchWriters, error) {
	none := connector.SwitchWriters{}
	if err := need(s, "write_ports"); err != nil {
		return none, err
	}
	cli, err := hp1910CLI(s)
	if err != nil {
		return none, err
	}
	r, err := newHP1910Reader(ctx, s)
	if err != nil {
		return none, err
	}
	id, err := r.Identify(ctx)
	if err != nil {
		r.Close(ctx)
		return none, err
	}
	if hr := r.(*hp1910.Reader); hr.Product().NoCLI {
		r.Close(ctx)
		return none, errors.New(hr.Product().Name + " has no command line: it can only be read")
	}
	access := map[string]bool{}
	for _, p := range id.Layout {
		access[p.NativeID] = p.Kind == model.KindAccess
	}
	writable := map[string]bool{}
	for _, p := range strings.Split(s["write_ports"], ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !access[p] {
			r.Close(ctx)
			return none, errors.New("settings.write_ports: " + p + " is not an access port of this switch (the uplink ports are never written)")
		}
		writable[p] = true
	}
	return connector.SwitchWriters{
		Port: &hp1910.PortWriter{R: r.(*hp1910.Reader), CLI: cli},
		Link: &hp1910.LinkWriter{R: r.(*hp1910.Reader), CLI: cli},
		VLAN: &hp1910.VLANWriter{R: r.(*hp1910.Reader), CLI: cli},
		Scope: connector.Scope{
			VLANMin: 3900, VLANMax: 3999, Reserved: map[int]bool{1: true},
			Writable: func(p string) bool { return writable[p] },
			Denied:   func(p string) bool { return !access[p] },
		},
		Close: func(c context.Context) { r.Close(c) },
	}, nil
}

// junosOptions: settings.address (host or host:port; the NETCONF port 830 when
// omitted), username, the password (the credential secret, or
// settings.password) and settings.host_key_sha256, the device's SSH host key
// fingerprint as ssh-keygen -lf prints it ("SHA256:...").
func junosOptions(s connector.Settings) (junos.Options, error) {
	pw := s["password"]
	if pw == "" {
		pw = strings.TrimSpace(s["secret"])
	}
	if pw == "" {
		return junos.Options{}, errors.New("missing the password: set credential_ref")
	}
	if err := need(s, "address", "username", "host_key_sha256"); err != nil {
		return junos.Options{}, err
	}
	return junos.Options{Address: strings.TrimSpace(s["address"]), Username: s["username"], Password: pw, HostKeySHA256: strings.TrimSpace(s["host_key_sha256"])}, nil
}

// newJunosReader (a Junos switch read directly over NETCONF on SSH, docs/38):
// the settings of junosOptions, and optionally settings.member (the virtual
// chassis member, or line card, to show: required when several members are
// present), client_insight=false (leave out the MAC table and LLDP) and
// allow_non_switch=true (read a device that does not say it is an EX or QFX
// switch; without it such a device is refused at start). The
// predefined read-only login class is enough. Not run on a device.
func newJunosReader(_ context.Context, s connector.Settings) (connector.SwitchReader, error) {
	o, err := junosOptions(s)
	if err != nil {
		return nil, err
	}
	c, err := junos.NewClient(o)
	if err != nil {
		return nil, err
	}
	return &junos.Reader{C: c, Clients: s["client_insight"] != "false", Member: strings.TrimSpace(s["member"]), AllowNonSwitch: s["allow_non_switch"] == "true"}, nil
}

// newJunosWriters: the reader's settings, with a login that may configure
// (docs/38), plus write_ports, a comma list of the front-panel ports that may
// be written. There is no default: a port not named there is never written.
// Ports named in uplink_ports (the service passes personas.switch.uplink_ports)
// and members of an aggregate are refused even if listed; an aggregate or a
// management interface cannot be named at all. VLANs: the project's test range
// 3900-3999, narrowed by write_vlans. confirm_minutes (1 to 10, default 2) is
// the rollback deadline of each confirmed commit. No link (speed/duplex)
// writer. Not run on a device.
func newJunosWriters(ctx context.Context, s connector.Settings) (connector.SwitchWriters, error) {
	none := connector.SwitchWriters{}
	if err := need(s, "write_ports"); err != nil {
		return none, err
	}
	o, err := junosOptions(s)
	if err != nil {
		return none, err
	}
	listed, uplinks := commaSet(s["write_ports"]), commaSet(s["uplink_ports"])
	for p := range listed {
		if !junos.IsPort(p) {
			return none, fmt.Errorf("settings.write_ports: %s is not a front-panel port (ge-, mge-, xe- or et-fpc/pic/port); aggregates and management interfaces are never written", p)
		}
	}
	vmin, vmax := connector.TestVLANMin, connector.TestVLANMax
	if v := strings.TrimSpace(s["write_vlans"]); v != "" {
		lo, hi, _ := strings.Cut(v, "-")
		if hi == "" {
			hi = lo
		}
		a, errA := strconv.Atoi(strings.TrimSpace(lo))
		b, errB := strconv.Atoi(strings.TrimSpace(hi))
		if errA != nil || errB != nil || a > b || a < vmin || b > vmax {
			return none, fmt.Errorf("settings.write_vlans %q must be one id or a range inside %d-%d", v, vmin, vmax)
		}
		vmin, vmax = a, b
	}
	minutes := 0
	if v := strings.TrimSpace(s["confirm_minutes"]); v != "" {
		if minutes, err = strconv.Atoi(v); err != nil || minutes < 1 || minutes > 10 {
			return none, fmt.Errorf("settings.confirm_minutes %q must be 1 to 10", v)
		}
	}
	ports := map[string]bool{}
	for p := range listed {
		if !uplinks[p] {
			ports[p] = true
		}
	}
	c, err := junos.NewClient(o)
	if err != nil {
		return none, err
	}
	scope := &junos.WriteScope{Ports: ports, VLANMin: vmin, VLANMax: vmax, ConfirmMinutes: minutes}
	// settings.poe=false says the switch has no PoE (a virtual one): the PoE
	// setting is then unsupported instead of failing on the switch
	w := &junos.Writer{C: c, Scope: scope, PoE: s["poe"] != "false"}
	// Aggregate members are read from the switch the first time a listed port
	// is asked about. A port that is not listed, or is an uplink, is refused
	// without contacting the switch. If the read fails every port is refused.
	var once sync.Once
	var members map[string]bool
	denied := func(p string) bool {
		if uplinks[p] {
			return true
		}
		if !listed[p] {
			return false // not writable anyway: Writable refuses it
		}
		once.Do(func() {
			rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if m, err := w.AggregateMembers(rctx); err == nil {
				members = m
				scope.Forbid(m)
			}
		})
		return members == nil || members[p]
	}
	return connector.SwitchWriters{
		Port: w, VLAN: w,
		Scope: connector.Scope{VLANMin: vmin, VLANMax: vmax, Reserved: map[int]bool{1: true},
			Writable: func(p string) bool { return listed[p] }, Denied: denied},
		Close: func(cc context.Context) { _ = c.Close(cc) },
	}, nil
}

func aossOptions(s connector.Settings) aoss.Options {
	pw := s["password"]
	if pw == "" {
		pw = strings.TrimSpace(s["secret"])
	}
	return aoss.Options{BaseURL: s["base_url"], Version: s["api_version"], Username: s["username"], Password: pw,
		CAFile: s["ca_file"], PinnedCertSHA256: s["pinned_cert_sha256"], AllowHTTP: s["allow_http"] == "true"}
}

func commaSet(v string) map[string]bool {
	out := map[string]bool{}
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out[p] = true
		}
	}
	return out
}

// newAOSSWriters: the reader's settings (a manager login is needed) plus
// write_ports, a comma list of the front-panel ports that may be written.
// There is no default: a port not named there is never written. Ports named in
// uplink_ports (the service passes personas.switch.uplink_ports) and members of
// a trunk group are refused even if listed. VLANs: the project's test range
// 3900-3999 only. No link (speed/duplex) writer: the API has no documented
// shape for it. Not run on a real switch (docs/29).
func newAOSSWriters(ctx context.Context, s connector.Settings) (connector.SwitchWriters, error) {
	if err := need(s, "base_url", "api_version", "username", "write_ports"); err != nil {
		return connector.SwitchWriters{}, err
	}
	listed, uplinks := commaSet(s["write_ports"]), commaSet(s["uplink_ports"])
	// settings.write_vlans ("3900" or "3900-3905") narrows the VLANs that may be
	// written; it can never widen them beyond the project's test range
	vmin, vmax := connector.TestVLANMin, connector.TestVLANMax
	if v := strings.TrimSpace(s["write_vlans"]); v != "" {
		lo, hi, _ := strings.Cut(v, "-")
		if hi == "" {
			hi = lo
		}
		a, errA := strconv.Atoi(strings.TrimSpace(lo))
		b, errB := strconv.Atoi(strings.TrimSpace(hi))
		if errA != nil || errB != nil || a > b || a < vmin || b > vmax {
			return connector.SwitchWriters{}, fmt.Errorf("settings.write_vlans %q must be one id or a range inside %d-%d", v, vmin, vmax)
		}
		vmin, vmax = a, b
	}
	ports := map[string]bool{}
	for p := range listed {
		if !uplinks[p] {
			ports[p] = true
		}
	}
	o := aossOptions(s)
	o.Write = &aoss.WriteScope{Ports: ports, VLANMin: vmin, VLANMax: vmax}
	ws, err := aoss.NewSession(o)
	if err != nil {
		return connector.SwitchWriters{}, err
	}
	// Trunk members are read from the switch the first time a listed port is
	// asked about, through the same session (one login per run). A port that
	// is not listed, or is an uplink, is refused without contacting the switch.
	// If the read fails every port is refused.
	var once sync.Once
	var trunked map[string]bool
	denied := func(p string) bool {
		if uplinks[p] {
			return true
		}
		if !listed[p] {
			return false // not writable anyway: Writable refuses it
		}
		once.Do(func() {
			rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if t, err := ws.TrunkMembers(rctx); err == nil {
				trunked = t
				ws.Forbid(t)
			}
		})
		return trunked == nil || trunked[p]
	}
	w := &aoss.Writer{S: ws}
	return connector.SwitchWriters{
		Port: w, VLAN: w,
		Scope: connector.Scope{VLANMin: vmin, VLANMax: vmax, Reserved: map[int]bool{1: true},
			Writable: func(p string) bool { return listed[p] }, Denied: denied},
		Close: func(c context.Context) { _ = ws.Close(c) },
	}, nil
}

func mistClient(s connector.Settings) (*mist.Client, error) {
	if err := need(s, "base_url", "token", "site_id"); err != nil {
		return nil, err
	}
	return mist.NewClient(mist.Options{BaseURL: s["base_url"], Token: s["token"], SiteID: s["site_id"]})
}

// newMistAPReader: base_url, token, site_id, mac; optional include_names=true.
func newMistAPReader(_ context.Context, s connector.Settings) (connector.APReader, error) {
	if err := need(s, "mac"); err != nil {
		return nil, err
	}
	c, err := mistClient(s)
	if err != nil {
		return nil, err
	}
	return &mist.APReader{Client: c, MAC: s["mac"], Names: s["include_names"] == "true"}, nil
}

// newMistSwitchReader: base_url, token, site_id, mac. Mist reports no port
// layout, so the caller must set it on the returned reader before use.
func newMistSwitchReader(_ context.Context, s connector.Settings) (connector.SwitchReader, error) {
	if err := need(s, "mac"); err != nil {
		return nil, err
	}
	c, err := mistClient(s)
	if err != nil {
		return nil, err
	}
	return &mist.SwitchReader{Client: c, MAC: s["mac"], Layout: []model.PortSpec(nil)}, nil
}

// newMistAPWriters: base_url, token (or the credential secret), site_id, mac, and
// allow = comma list of led, radio, wlan, wlan-lab, actions. Only the allowed
// capabilities are built, on a client that can do only those writes.
func newMistAPWriters(ctx context.Context, s connector.Settings) (connector.APWriters, error) {
	if err := need(s, "base_url", "site_id", "mac", "allow"); err != nil {
		return connector.APWriters{}, err
	}
	tok := s["token"]
	if tok == "" {
		tok = strings.TrimSpace(s["secret"])
	}
	if tok == "" {
		return connector.APWriters{}, errors.New("missing the Mist token: set credential_ref or settings.token")
	}
	read, err := mist.NewClient(mist.Options{BaseURL: s["base_url"], Token: tok, SiteID: s["site_id"]})
	if err != nil {
		return connector.APWriters{}, err
	}
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	id, err := read.FindAPDeviceID(rctx, s["mac"])
	if err != nil {
		return connector.APWriters{}, err
	}
	o := mist.Options{BaseURL: s["base_url"], Token: tok, SiteID: s["site_id"]}
	if s.Allowed("led") {
		o.AllowLEDWrite = id
	}
	if s.Allowed("radio") {
		o.AllowRadioWrite = id
	}
	if s.Allowed("actions") {
		o.AllowAPActions = id
	}
	if s.Allowed("wlan") || s.Allowed("wlan-lab") {
		o.AllowWLANWrite = true
		o.LabWLAN = s.Allowed("wlan-lab")
	}
	wc, err := mist.NewClient(o)
	if err != nil {
		return connector.APWriters{}, err
	}
	w := connector.APWriters{DeviceID: id}
	if s.Allowed("led") {
		w.LED = mist.NewLEDWriter(wc, id)
	}
	if s.Allowed("radio") {
		w.Radio = mist.NewRadioWriter(wc, id)
	}
	if s.Allowed("wlan") || s.Allowed("wlan-lab") {
		w.WLAN = mist.NewWLANWriter(wc)
	}
	if s.Allowed("actions") {
		w.Actions = mist.Actions{C: wc, DeviceID: id}
	}
	return w, nil
}
