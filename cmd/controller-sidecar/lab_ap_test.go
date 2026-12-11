package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/obs"
	"github.com/alexpitcher/controller-sidecar/internal/poller"
)

const mistDir = "../../testdata/mist"

func apOpts(t *testing.T) labOpts {
	o := goodOpts(t)
	o.WithAP, o.APIP, o.APMAC, o.MistFixtureDir = true, "10.0.0.10", "02:00:00:aa:00:08", mistDir
	return o
}

func TestAPPlanRefusals(t *testing.T) {
	if _, err := planLab(apOpts(t)); err != nil {
		t.Fatalf("good AP options must plan: %v", err)
	}
	seed := filepath.Join(t.TempDir(), "seed")
	os.WriteFile(seed, []byte("an-example-seed-value\n"), 0o600)

	cases := map[string]struct {
		mut  func(*labOpts)
		want string
	}{
		"no ap ip":            {func(o *labOpts) { o.APIP = "" }, "-ap-ip"},
		"no source":           {func(o *labOpts) { o.MistFixtureDir = "" }, "exactly one of -mist-fixture"},
		"both sources":        {func(o *labOpts) { o.LiveMist = true }, "exactly one of -mist-fixture"},
		"live without ack":    {func(o *labOpts) { o.MistFixtureDir, o.LiveMist = "", true }, "ack-read-only-access"},
		"live, source off":    {func(o *labOpts) { o.MistFixtureDir, o.LiveMist, o.AckReadOnly = "", true, true }, "ap_mac"},
		"real vendor MAC":     {func(o *labOpts) { o.APMAC = "00:11:22:33:44:55" }, "locally administered"},
		"same MAC as switch":  {func(o *labOpts) { o.APMAC = o.MAC }, "need different MACs"},
		"no mac, no seed":     {func(o *labOpts) { o.APMAC = "" }, "-seed-file"},
		"ap flags w/o -with":  {func(o *labOpts) { o.WithAP = false }, "without -with-ap"},
		"missing fixture dir": {func(o *labOpts) { o.MistFixtureDir = t.TempDir() }, "no such file"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			o := apOpts(t)
			tc.mut(&o)
			_, err := planLab(o)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
	// derived AP MAC from the seed works and differs from the switch's
	o := apOpts(t)
	o.APMAC, o.MAC, o.SeedFile = "", "", seed
	if _, err := planLab(o); err != nil {
		t.Fatalf("seed-derived MACs must plan: %v", err)
	}
}

func TestLabBothDevicesAdoptAndReportObservedState(t *testing.T) {
	mini := newMini(t)
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "lab.yaml")
	b, _ := os.ReadFile("../../config.lab.example.yaml")
	cfg := strings.Replace(string(b), "http://192.0.2.10:8080/inform", mini.srv.URL+"/inform", 1)
	os.WriteFile(cfgPath, []byte(cfg), 0o600)

	o := apOpts(t)
	o.ConfigPath = cfgPath
	o.Duration = 2500 * time.Millisecond

	var out bytes.Buffer
	if err := runLab(context.Background(), o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, want := range []string{"AP persona E7", "UAPA697", "SYNTHETIC", "USWF001"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("banner missing %q:\n%s", want, out.String())
		}
	}

	ap := mini.latestModel("UAPA697")
	if ap == nil {
		t.Fatalf("the E7 never informed; saw models %v", mini.byModel)
	}
	if ap["default"] == true {
		t.Error("the E7 should have completed adoption")
	}
	rt, _ := ap["radio_table"].([]any)
	if len(rt) != 3 {
		t.Fatalf("radio_table rows = %d", len(rt))
	}
	byName := map[string]map[string]any{}
	for _, r := range rt {
		m := r.(map[string]any)
		byName[m["name"].(string)] = m
	}
	if byName["wifi-ng"]["channel"] != float64(11) || byName["wifi-na"]["channel"] != float64(36) {
		t.Errorf("observed channels must be reported: %v %v", byName["wifi-ng"], byName["wifi-na"])
	}
	if _, has := byName["wifi-6e"]["channel"]; has {
		t.Errorf("the replayed AP has no 6 GHz radio; the E7's must carry no channel: %v", byName["wifi-6e"])
	}
	if byName["wifi-na"]["nss"] != float64(4) || byName["wifi-ng"]["nss"] != float64(2) {
		t.Errorf("corrected E7 spatial streams 2/4/4: %v", byName)
	}
	vt, _ := ap["vap_table"].([]any)
	if len(vt) != 1 {
		t.Fatalf("exactly the one observed BSSID: %v", vt)
	}
	vap := vt[0].(map[string]any)
	stas, _ := vap["sta_table"].([]any)
	if vap["radio"] != "na" || len(stas) != 1 || stas[0].(map[string]any)["mac"] != "da:db:fc:12:34:56" {
		t.Errorf("vap: %v", vap)
	}
	// client insight is ON by default: the hostname Mist reports reaches the
	// station row (the lab replays the vendor's example, so this is not a real name)
	if !strings.Contains(string(mustJSONMap(ap)), "android-9b228dc33690") {
		t.Error("client hostnames are part of the default client insight")
	}
	// and the station carries the documented radio details
	sta := stas[0].(map[string]any)
	for _, k := range []string{"signal", "rssi", "noise", "tx_rate", "rx_rate", "uptime", "radio_proto"} {
		if sta[k] == nil {
			t.Errorf("station lacks %s: %v", k, sta)
		}
	}

	sw := mini.latestModel("USWF001")
	if sw == nil || len(sw["port_table"].([]any)) != 29 {
		t.Fatalf("the EAV must also be informing alongside the E7")
	}
	// Issue #3: adopted personas given real-looking addresses (10.0.0.9, 10.0.0.10)
	// report placeholders: nothing here attaches the real MACs to them.
	for name, dev := range map[string]map[string]any{"switch": sw, "access point": ap} {
		ip, _ := dev["ip"].(string)
		if !config.IsDocumentationIP(ip) {
			t.Errorf("the %s persona reports %q with the default settings", name, ip)
		}
	}
}

func TestLabNoVAPFlag(t *testing.T) {
	mini := newMini(t)
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "lab.yaml")
	b, _ := os.ReadFile("../../config.lab.example.yaml")
	os.WriteFile(cfgPath, []byte(strings.Replace(string(b), "http://192.0.2.10:8080/inform", mini.srv.URL+"/inform", 1)), 0o600)
	o := apOpts(t)
	o.ConfigPath, o.NoVAP, o.Duration = cfgPath, true, 2*time.Second
	if err := runLab(context.Background(), o, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	ap := mini.latestModel("UAPA697")
	if vt, _ := ap["vap_table"].([]any); len(vt) != 0 {
		t.Fatalf("-no-vap must clear VAPs: %v", vt)
	}
	if rt, _ := ap["radio_table"].([]any); len(rt) != 3 {
		t.Fatal("radios are unaffected by -no-vap")
	}
}

// The opt-out: telemetry.include_real_client_names: false keeps the client rows
// and radio details but drops hostnames and IPs.
func TestLabClientNamesOptOut(t *testing.T) {
	mini := newMini(t)
	o := apOpts(t)
	cfg := labConfigFor(t, mini.srv.URL+"/inform")
	b, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, []byte(strings.Replace(string(b), "include_real_client_names: true", "include_real_client_names: false", 1)), 0o600)
	o.ConfigPath = cfg
	o.Duration = 2500 * time.Millisecond
	if err := runLab(context.Background(), o, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	ap := mini.latestModel("UAPA697")
	text := string(mustJSONMap(ap))
	if strings.Contains(text, "android-9b228dc33690") {
		t.Error("the opt-out must drop client hostnames")
	}
	if !strings.Contains(text, "da:db:fc:12:34:56") {
		t.Error("the station itself stays")
	}
}

func TestReplayAPModelReadsTheFixture(t *testing.T) {
	m, err := replayAPModel("../../testdata/mist")
	if err != nil || m != "AP43" {
		t.Fatalf("model=%q err=%v", m, err)
	}
	if _, err := replayAPModel(t.TempDir()); err == nil {
		t.Fatal("a directory without the fixture must be an error")
	}
}

// A replayed fixture's AP gets the persona its model maps to, exactly as a live
// AP's does; a fixture with no model is refused rather than guessed.
func TestFixtureAPPersonaComesFromItsModel(t *testing.T) {
	cfg, err := config.Load("../../config.lab.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Personas.AP.UnifiModel = "auto"
	o := labOpts{APIP: "192.0.2.10", APMAC: "02:00:00:00:00:02", MistFixtureDir: "../../testdata/mist", AckUnadopted: true}
	if _, err := planAP(o, cfg, "02:00:00:00:00:01", nil); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Personas.AP.UnifiModel; got != "U6-LR" {
		t.Fatalf("the AP43 example chose %q", got)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ap-device-stats.example.json"), []byte(`{"data":[{"mac":"5c5b35d0077b"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "wireless-clients.example.json"), []byte(`{"data":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg2, _ := config.Load("../../config.lab.example.yaml")
	cfg2.Personas.AP.UnifiModel = "auto"
	o.MistFixtureDir = dir
	if _, err := planAP(o, cfg2, "02:00:00:00:00:01", nil); err == nil || !strings.Contains(err.Error(), "no model") {
		t.Fatalf("a fixture without a model must be refused: %v", err)
	}
}

// D-126: with personas.<role>.identity: device the personas present the real
// devices' MACs; without it a vendor MAC is still refused (TestAPPlanRefusals).
func TestPlanWithDeviceIdentity(t *testing.T) {
	b, err := os.ReadFile("../../config.lab.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c := strings.Replace(string(b), "    unifi_model: \"EAV-XG-24-PoE\"", "    identity: device\n    device_mac: \"00:11:22:33:44:55\"\n    unifi_model: \"EAV-XG-24-PoE\"", 1)
	c = strings.Replace(c, "    unifi_model: \"E7\"", "    identity: device\n    device_mac: \"00:1b:44:11:3a:b7\"\n    unifi_model: \"E7\"", 1)
	p := filepath.Join(t.TempDir(), "lab.yaml")
	if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
		t.Fatal(err)
	}
	seed := filepath.Join(t.TempDir(), "seed")
	os.WriteFile(seed, []byte("an-example-seed-value\n"), 0o600)

	o := apOpts(t)
	o.ConfigPath, o.MAC, o.APMAC, o.SeedFile = p, "", "", seed
	plan, err := planLab(o)
	if err != nil {
		t.Fatal(err)
	}
	if plan.mac != "00:11:22:33:44:55" || plan.ap.mac != "00:1b:44:11:3a:b7" {
		t.Fatalf("switch %q, ap %q", plan.mac, plan.ap.mac)
	}
	if len(plan.pm.MACAlias) != 0 {
		t.Errorf("no MAC is rewritten when the AP persona is the real AP: %v", plan.pm.MACAlias)
	}

	o.MAC, o.SeedFile = "02:00:00:aa:00:07", ""
	if _, err := planLab(o); err == nil || !strings.Contains(err.Error(), "remove one") {
		t.Fatalf("a virtual MAC flag and identity: device contradict each other: %v", err)
	}
}

// D-131: which identity a persona gets when the configuration does not say.
func TestResolveIdentity(t *testing.T) {
	const dev = "00:11:22:33:44:55"
	seed := filepath.Join(t.TempDir(), "seed")
	os.WriteFile(seed, []byte("an-example-seed-value\n"), 0o600)
	known := func() (string, bool) { return dev, true }
	unknown := func() (string, bool) { return "", false }
	req := func(dir string, read func() (string, bool)) identityRequest {
		return identityRequest{Role: "switch", FlagName: "-mac", SeedFile: seed, StateDir: dir, ReadMAC: read}
	}
	virt, _, _, err := resolveIdentity(req("", known))
	if err != nil || virt == dev {
		t.Fatalf("no state directory: virtual, got %q %v", virt, err)
	}

	// a new install whose source knows the device's MAC: the device's MAC, for good
	dir := t.TempDir()
	mac, device, _, err := resolveIdentity(req(dir, known))
	if err != nil || !device || mac != dev {
		t.Fatalf("new install: %q %v %v", mac, device, err)
	}
	mac, device, _, _ = resolveIdentity(req(dir, unknown))
	if !device || mac != dev {
		t.Fatalf("the choice is kept even when the MAC cannot be read at a later start: %q %v", mac, device)
	}
	mac, device, _, _ = resolveIdentity(req(dir, func() (string, bool) { return "00:1b:44:11:3a:b7", true }))
	if !device || mac != dev {
		t.Fatalf("a different MAC read later does not change an adopted persona's identity: %q", mac)
	}

	// a new install whose source does not know it: virtual, for good
	dir = t.TempDir()
	if mac, device, _, _ = resolveIdentity(req(dir, unknown)); device || mac != virt {
		t.Fatalf("unknown MAC: %q %v", mac, device)
	}
	if mac, device, _, _ = resolveIdentity(req(dir, known)); device || mac != virt {
		t.Fatalf("it does not become a device identity at a later start: %q %v", mac, device)
	}

	// an install from before: the persona has adoption state under its virtual MAC
	dir = t.TempDir()
	os.WriteFile(filepath.Join(dir, strings.ReplaceAll(virt, ":", "-")+".json"), []byte("{}"), 0o600)
	mac, device, why, _ := resolveIdentity(req(dir, known))
	if device || mac != virt || !strings.Contains(why, "before") {
		t.Fatalf("an upgrade must not change an adopted persona's identity: %q %v %q", mac, device, why)
	}

	// the configuration and the flag win, in every mode
	r := req(t.TempDir(), unknown)
	r.Configured, r.ConfiguredMAC = "device", dev
	if mac, device, _, err = resolveIdentity(r); err != nil || !device || mac != dev {
		t.Fatalf("identity: device: %q %v %v", mac, device, err)
	}
	r = req(t.TempDir(), known)
	r.Configured = "virtual"
	if mac, device, _, _ = resolveIdentity(r); device || mac != virt {
		t.Fatalf("identity: virtual: %q %v", mac, device)
	}
	r = req(t.TempDir(), known)
	r.SeedFile, r.FlagMAC = "", "02:00:00:aa:00:07"
	if mac, device, _, _ = resolveIdentity(r); device || mac != "02:00:00:aa:00:07" {
		t.Fatalf("-mac: %q %v", mac, device)
	}
	// a vendor MAC is still refused as a virtual one
	r.FlagMAC = dev
	if _, _, _, err = resolveIdentity(r); err == nil || !strings.Contains(err.Error(), "locally administered") {
		t.Fatalf("want a refusal, got %v", err)
	}
}

// Issue #3: with the defaults, a persona given its device's real address starts
// on a placeholder; "always" is the old behaviour; a configured placeholder is kept.
func TestStartAddressWithTheDefaultsIsNeverTheRealOne(t *testing.T) {
	cfg, err := config.Load("../../config.lab.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e := emu.New("http://127.0.0.1:1/inform")
	for _, role := range []string{"switch", "ap"} {
		g := newAddressGate(cfg, e, role, "02:00:00:aa:00:07", "10.0.0.9", "", false)
		if got := startAddress(g, "10.0.0.9"); got == "10.0.0.9" || !config.IsDocumentationIP(got) {
			t.Errorf("%s starts on %q", role, got)
		}
		if g.Allow(time.Now().Add(24*time.Hour), "02:00:00:00:00:99") {
			t.Errorf("%s: a persona the controller has not adopted reports no real address", role)
		}
	}
	if g := newAddressGate(cfg, e, "switch", "02:00:00:aa:00:07", "192.0.2.50", "", false); g.Placeholder != "192.0.2.50" {
		t.Errorf("a configured documentation address is the placeholder, got %q", g.Placeholder)
	}
	cfg.Telemetry.RealAddress = "always"
	if got := startAddress(newAddressGate(cfg, e, "switch", "02:00:00:aa:00:07", "10.0.0.9", "", false), "10.0.0.9"); got != "10.0.0.9" {
		t.Errorf("always: %q", got)
	}
}

// The access point's source is judged stale by the limit its telemetry uses,
// not by the configured minute: a 60 s poll with jitter is up to 66 s apart.
func TestAPSourceIsJudgedByItsEffectiveMaxAge(t *testing.T) {
	h := &apHandles{maxAge: effectiveMaxAge(time.Minute, 60*time.Second)}
	limit := h.sourceMaxAge(time.Minute)
	if limit != 3*time.Minute {
		t.Fatalf("limit %s", limit)
	}
	if got := (&apHandles{maxAge: time.Minute}).sourceMaxAge(5 * time.Minute); got != 5*time.Minute {
		t.Fatalf("a longer configured limit stands: %s", got)
	}
	stale := func(maxAge time.Duration) bool {
		reg := &obs.Registry{}
		registerSource(reg, "mist", func() poller.Status { return poller.Status{} }, func() (time.Time, bool) {
			return time.Now().Add(-65 * time.Second), true
		}, maxAge)
		rec := httptest.NewRecorder()
		reg.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
		return rec.Code != 200
	}
	if !stale(time.Minute) {
		t.Fatal("the check must be able to fail: 65 s old against one minute is stale")
	}
	if stale(limit) {
		t.Fatal("a snapshot 65 s old must not make the service unhealthy when polls are 60 s apart")
	}
}

func TestDoctorIdentityLine(t *testing.T) {
	dir := t.TempDir()
	if identityLine("switch", "", dir, "switch") != "" {
		t.Fatal("nothing decided yet: nothing said")
	}
	os.WriteFile(identityChoicePath(dir, "switch"), []byte(`{"mode":"virtual","why":"an install from before"}`), 0o600)
	if got := identityLine("switch", "auto", dir, "switch"); !strings.Contains(got, "virtual MAC: an install from before") || !strings.Contains(got, "docs/34") {
		t.Fatal(got)
	}
	os.WriteFile(identityChoicePath(dir, "ap"), []byte(`{"mode":"device","mac":"00:11:22:33:44:55","why":"a new install"}`), 0o600)
	got := identityLine("access point", "", dir, "ap")
	if !strings.Contains(got, "own MAC") || !strings.Contains(got, "a new install") || strings.Contains(got, "00:11") {
		t.Fatalf("the line names the kind and the reason, never the MAC: %s", got)
	}
	if got := identityLine("switch", "device", dir, "switch"); !strings.Contains(got, "identity: device") {
		t.Fatal(got)
	}
}

// doctor finds the kept choice whether the service ran as `run` (state in
// <state-dir>/adoption) or as `lab -state-dir` (state in the directory itself):
// a lab run printed no identity line (2026-12-11).
func TestDoctorFindsTheIdentityChoiceOfALabRun(t *testing.T) {
	for _, sub := range []string{"adoption", ""} {
		dir := t.TempDir()
		at := filepath.Join(dir, sub)
		os.MkdirAll(at, 0o700)
		os.WriteFile(identityChoicePath(at, "switch"), []byte(`{"mode":"virtual","why":"an install from before"}`), 0o600)
		var out bytes.Buffer
		runDoctor(context.Background(), "../../config.lab.example.yaml", "127.0.0.1:1", dir, &out)
		if !strings.Contains(out.String(), "the switch persona's identity is a virtual MAC: an install from before") {
			t.Fatalf("state in %q: no identity line:\n%s", sub, out.String())
		}
	}
}

// One address line per persona at a start: which one depends on the kept clock.
func TestAddressStartLinesSayWhichCaseApplies(t *testing.T) {
	cfg, err := config.Load("../../config.lab.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e := emu.New("http://127.0.0.1:1/inform")
	const mac = "02:00:00:aa:00:07"
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	start := func(dir, adoption string) string {
		buf.Reset()
		g := newAddressGate(cfg, e, "switch", mac, "10.0.0.9", dir, true)
		g.Adoption = func() string { return adoption }
		g.Allow(time.Now(), "identity")
		return buf.String()
	}
	const until, ended, again = "reports a placeholder address until", "had ended before this start", "a placeholder address again"

	dir := t.TempDir()
	if got := start(dir, "a1"); strings.Count(got, "address:") != 1 || !strings.Contains(got, until) {
		t.Fatalf("a first start: the placeholder line only:\n%s", got)
	}
	// the kept clock says the hold ended long ago
	path := filepath.Join(dir, "address-hold-switch-"+strings.ReplaceAll(mac, ":", "")+".json")
	old, _ := json.Marshal(map[string]any{"since": time.Now().Add(-time.Hour), "adoption": "a1", "attached": "identity"})
	os.WriteFile(path, old, 0o600)
	if got := start(dir, "a1"); strings.Count(got, "address:") != 1 || !strings.Contains(got, ended) || strings.Contains(got, until) {
		t.Fatalf("a restart after the hold: only the line saying it had ended:\n%s", got)
	}
	// the same file, but the persona was adopted anew while the service was stopped
	os.WriteFile(path, old, 0o600)
	if got := start(dir, "a2"); strings.Count(got, "address:") != 1 || !strings.Contains(got, again) || strings.Contains(got, ended) {
		t.Fatalf("a new adoption found at start: only the line saying the hold runs again:\n%s", got)
	}
}

// Found on a lab install (2026-12-11): -state-dir named a directory that did
// not exist yet, the choice was silently not written, and the next start
// decided again. A choice that is not kept could change an adopted persona's MAC.
func TestIdentityChoiceIsKeptEvenInADirectoryThatDoesNotExistYet(t *testing.T) {
	const dev = "00:11:22:33:44:55"
	seed := filepath.Join(t.TempDir(), "seed")
	os.WriteFile(seed, []byte("an-example-seed-value\n"), 0o600)
	dir := filepath.Join(t.TempDir(), "not", "yet")
	r := identityRequest{Role: "switch", FlagName: "-mac", SeedFile: seed, StateDir: dir, ReadMAC: func() (string, bool) { return dev, true }}
	if mac, device, _, err := resolveIdentity(r); err != nil || !device || mac != dev {
		t.Fatalf("%q %v %v", mac, device, err)
	}
	if c, ok := readIdentityChoice(dir, "switch"); !ok || c.Mode != "device" || c.MAC != dev {
		t.Fatalf("the choice must be on disk after the first start: %+v %v", c, ok)
	}
	// the next start cannot read the MAC: the kept choice stands
	r.ReadMAC = func() (string, bool) { return "", false }
	if mac, device, why, _ := resolveIdentity(r); !device || mac != dev || !strings.Contains(why, "earlier start") {
		t.Fatalf("%q %v %q", mac, device, why)
	}
	// a choice that cannot be written stops the start, whichever it is
	blocked := filepath.Join(t.TempDir(), "file")
	os.WriteFile(blocked, []byte("x"), 0o600)
	for _, read := range []func() (string, bool){func() (string, bool) { return dev, true }, func() (string, bool) { return "", false }} {
		r = identityRequest{Role: "switch", FlagName: "-mac", SeedFile: seed, StateDir: blocked, ReadMAC: read}
		if _, _, _, err := resolveIdentity(r); err == nil || !strings.Contains(err.Error(), "could not be kept") {
			t.Fatalf("want a refusal, got %v", err)
		}
	}
}
