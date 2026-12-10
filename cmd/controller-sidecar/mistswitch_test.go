package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/render"
)

const (
	testSwitchMAC = "02:00:00:00:0c:01"
	testSite      = "96c348a9-d6d7-4732-b4f5-23350a2843cd"
	testToken     = "mist-test-token-0123"
)

// fakeMist serves the two switch endpoints from the synthetic fixtures and
// records every request.
type fakeMist struct {
	srv       *httptest.Server
	mu        sync.Mutex
	hits      []string
	ports     json.RawMessage // the {"results": ..., "total": ...} object
	stats     json.RawMessage
	failPorts bool
	silent    bool
}

func newFakeMist(t *testing.T) *fakeMist {
	t.Helper()
	f := &fakeMist{}
	rd := func(name string) json.RawMessage {
		b, err := os.ReadFile("../../testdata/mist/" + name)
		if err != nil {
			t.Fatal(err)
		}
		var env struct {
			Data json.RawMessage `json:"data"`
		}
		json.Unmarshal(b, &env)
		return env.Data
	}
	f.ports, f.stats = rd("switch-ports.synthetic.json"), rd("switch-devices.synthetic.json")
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.hits = append(f.hits, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Token "+testToken {
			http.Error(w, "", 401)
			return
		}
		switch r.URL.Path {
		case "/api/v1/sites/" + testSite + "/stats/devices":
			if r.URL.Query().Get("type") == "switch" {
				if f.silent {
					w.Write(f.stats) // the fixture's last_seen is from 2025: a silent device
					return
				}
				var devs []map[string]any
				json.Unmarshal(f.stats, &devs)
				for _, d := range devs {
					d["last_seen"] = float64(time.Now().Unix()) // a healthy device was just heard from
				}
				json.NewEncoder(w).Encode(devs)
				return
			}
			w.Write([]byte("[]"))
		case "/api/v1/sites/" + testSite + "/stats/ports/search":
			if f.failPorts {
				http.Error(w, "", 500)
				return
			}
			w.Write(f.ports)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMist) count(sub string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, h := range f.hits {
		if strings.Contains(h, sub) {
			n++
		}
	}
	return
}

// allHits is a copy of the requests recorded so far. The handler appends under
// mu while a request is still in flight (the poller's last one may outlive
// runLab), so a test never reads hits directly: doing so was the data race
// that failed `make ci` now and then.
func (f *fakeMist) allHits() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.hits...)
}

func (f *fakeMist) client(t *testing.T) *mist.Client {
	c, err := mist.NewClient(mist.Options{BaseURL: f.srv.URL, Token: testToken, SiteID: testSite})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// mistConfig writes a valid lab config with sources.mist enabled and a token file.
func mistConfig(t *testing.T, informURL string) string {
	t.Helper()
	dir := t.TempDir()
	tok := filepath.Join(dir, "token")
	os.WriteFile(tok, []byte(testToken+"\n"), 0o600)
	b, _ := os.ReadFile("../../config.lab.example.yaml")
	c := string(b)
	c = strings.Replace(c, "http://192.0.2.10:8080/inform", informURL, 1)
	c = strings.Replace(c, "enabled: false\n    base_url: \"https://api.mist.com\"", "enabled: true\n    base_url: \"https://api.mist.com\"", 1)
	c = strings.Replace(c, "REPLACE_WITH_SITE_UUID", testSite, 1)
	c = strings.Replace(c, "REPLACE_WITH_AP47_MAC", "5c5b358e6fea", 1)
	c = strings.Replace(c, "    ap_mac:", "    switch_mac: \""+testSwitchMAC+"\"\n    ap_mac:", 1)
	c = strings.Replace(c, "file:/run/secrets/mist-token", "file:"+tok, 1)
	p := filepath.Join(dir, "lab.yaml")
	if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func mistSwitchOpts(t *testing.T, cfg string, fm *fakeMist) labOpts {
	o := goodOpts(t)
	o.ConfigPath, o.FixturePath = cfg, ""
	o.LiveMistSwitch, o.AckReadOnly = true, true
	o.mistOverride = fm.client(t)
	o.pollInterval, o.Duration = 100*time.Millisecond, 2500*time.Millisecond
	return o
}

func TestLiveMistSwitchEndToEnd(t *testing.T) {
	fm := newFakeMist(t)
	mini := newMini(t)
	o := mistSwitchOpts(t, mistConfig(t, mini.srv.URL+"/inform"), fm)

	var out bytes.Buffer
	if err := runLab(context.Background(), o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	p := mini.latestModel("USWF001")
	rows, _ := p["port_table"].([]any)
	if len(rows) != 29 {
		t.Fatalf("rows = %d", len(rows))
	}
	row := func(i int) map[string]any { return rows[i-1].(map[string]any) }
	if row(1)["up"] != true || row(1)["speed"] != float64(10000) || row(1)["poe_power"] != "23.10" ||
		row(1)["rx_bytes"] != float64(123456789012) || row(1)["tx_bytes"] != float64(987654321098) {
		t.Errorf("port 1 must carry the state Mist reported: %v", row(1))
	}
	if row(4)["enable"] != false || row(4)["poe_enable"] != false {
		t.Errorf("1/1/4 is admin-down with PoE disabled: %v", row(4))
	}
	for _, i := range []int{23, 24, 29} {
		if _, has := row(i)["up"]; has {
			t.Errorf("port %d has no Mist record (or no counterpart): no up/down claim: %v", i, row(i))
		}
	}
	if row(25)["is_uplink"] != true || row(26)["is_uplink"] != false {
		t.Errorf("only the configured uplink port is an uplink: 25=%v 26=%v", row(25)["is_uplink"], row(26)["is_uplink"])
	}
	if _, has := row(3)["poe_good"]; has {
		t.Errorf("Mist cannot tell searching from absent; poe_good must be absent: %v", row(3))
	}
	// only GETs, only the two documented endpoints
	if fm.count("GET /api/v1/sites/"+testSite+"/stats/devices") < 2 || fm.count("GET /api/v1/sites/"+testSite+"/stats/ports/search") < 2 {
		t.Errorf("the switch must have been polled repeatedly: %v", fm.allHits())
	}
	for _, h := range fm.allHits() {
		if !strings.HasPrefix(h, "GET ") {
			t.Fatalf("non-GET reached Mist: %s", h)
		}
	}
	if !strings.Contains(out.String(), "state=CONNECTED") {
		t.Errorf("device must be adopted:\n%s", out.String())
	}
}

func TestLiveMistSwitchRefusals(t *testing.T) {
	fm := newFakeMist(t)
	cfg := mistConfig(t, "http://192.0.2.10:8080/inform")
	good := mistSwitchOpts(t, cfg, fm)
	if _, err := planLab(good); err != nil {
		t.Fatalf("good options must plan: %v", err)
	}
	for name, tc := range map[string]struct {
		mut  func(*labOpts)
		want string
	}{
		"no ack":           {func(o *labOpts) { o.AckReadOnly = false }, "ack-read-only-access"},
		"with live aoscx":  {func(o *labOpts) { o.LiveAOSCX = true }, "mutually exclusive"},
		"with fixture":     {func(o *labOpts) { o.FixturePath = "x.json" }, "mutually exclusive"},
		"no source at all": {func(o *labOpts) { o.LiveMistSwitch = false }, "one switch source"},
		"config w/o mist":  {func(o *labOpts) { o.ConfigPath = "../../config.lab.example.yaml"; o.mistOverride = nil }, "enabled is false"},
	} {
		t.Run(name, func(t *testing.T) {
			o := good
			tc.mut(&o)
			_, err := planLab(o)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
	// switch_mac missing from an otherwise valid Mist config
	b, _ := os.ReadFile(cfg)
	noMAC := strings.Replace(string(b), "    switch_mac: \""+testSwitchMAC+"\"\n", "", 1)
	p := filepath.Join(t.TempDir(), "nomac.yaml")
	os.WriteFile(p, []byte(noMAC), 0o600)
	o := good
	o.ConfigPath = p
	if _, err := planLab(o); err == nil || !strings.Contains(err.Error(), "switch_mac") {
		t.Fatalf("switch_mac is required for -live-mist-switch: %v", err)
	}
}

func TestMistFailureNeverBecomesPortsDown(t *testing.T) {
	fm := newFakeMist(t)
	fm.failPorts = true // the ports endpoint always errors
	mini := newMini(t)
	o := mistSwitchOpts(t, mistConfig(t, mini.srv.URL+"/inform"), fm)
	o.Duration = 1500 * time.Millisecond
	if err := runLab(context.Background(), o, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	rows, _ := mini.latestModel("USWF001")["port_table"].([]any)
	if len(rows) != 29 {
		t.Fatalf("rows = %d", len(rows))
	}
	for i, r := range rows {
		if _, has := r.(map[string]any)["up"]; has {
			t.Fatalf("port %d reports a link state although Mist never delivered one: a failing source must produce UNKNOWN, never up or down", i+1)
		}
	}
}

// Regression: a freshness limit shorter than the poll interval makes a live,
// healthy source flap to "unknown" between polls.
func TestEffectiveMaxAgeIsAtLeastThreePollIntervals(t *testing.T) {
	for _, tc := range []struct{ configured, interval, want time.Duration }{
		{time.Minute, 60 * time.Second, 3 * time.Minute}, // Mist default: used to flap
		{time.Minute, 30 * time.Second, 90 * time.Second},
		{time.Minute, 10 * time.Second, time.Minute}, // a longer explicit limit is kept
		{10 * time.Minute, 60 * time.Second, 10 * time.Minute},
	} {
		if got := effectiveMaxAge(tc.configured, tc.interval); got != tc.want {
			t.Errorf("configured %s, poll %s: got %s, want %s", tc.configured, tc.interval, got, tc.want)
		}
	}
}

func TestProbeMistSwitchOutput(t *testing.T) {
	fm := newFakeMist(t)
	var out bytes.Buffer
	if err := probeMistSwitch(context.Background(), fm.client(t), testSwitchMAC, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{"1 switches at the site", "matched 26 of 28 expected ports", "1/1/23", "delivering", "23.1", "within the hour", "rxBytes"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "020000000c01") || strings.Contains(strings.ToLower(text), "02:00:00:00:0c") {
		t.Errorf("the switch's MAC must not be echoed:\n%s", text)
	}
}

func TestProbeMistSwitchReportsMistsRealPortNamesOnMismatch(t *testing.T) {
	fm := newFakeMist(t)
	var juniper []map[string]any
	for i := 0; i < 28; i++ {
		juniper = append(juniper, map[string]any{"port_id": "xe-0/0/" + itoa(i), "mac": "020000000c01", "up": true})
	}
	fm.ports, _ = json.Marshal(map[string]any{"results": juniper, "total": len(juniper)})
	var out bytes.Buffer
	err := probeMistSwitch(context.Background(), fm.client(t), testSwitchMAC, &out)
	if err == nil || !strings.Contains(out.String(), "port mapping FAILED") || !strings.Contains(out.String(), "xe-0/0/0") {
		t.Fatalf("the probe must show what Mist called the ports so the mapping can be corrected: %v\n%s", err, out.String())
	}
}

func TestSilentMistSwitchDegradesToUnknown(t *testing.T) {
	fm := newFakeMist(t)
	fm.silent = true // Mist still serves port data, but has not heard from the switch for a long time
	mini := newMini(t)
	o := mistSwitchOpts(t, mistConfig(t, mini.srv.URL+"/inform"), fm)
	o.Duration = 1500 * time.Millisecond
	if err := runLab(context.Background(), o, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	rows, _ := mini.latestModel("USWF001")["port_table"].([]any)
	if len(rows) != 29 {
		t.Fatalf("rows = %d", len(rows))
	}
	for i, r := range rows {
		m := r.(map[string]any)
		for _, k := range []string{"up", "speed", "rx_bytes", "tx_bytes", "poe_power"} {
			if _, has := m[k]; has {
				t.Fatalf("port %d: Mist data for a device it has not heard from in over %s must not be reported as current (%s present)", i+1, render.DeviceSilenceLimit, k)
			}
		}
	}
	if r := rows[24].(map[string]any); r["is_uplink"] != true {
		t.Errorf("the site's uplink designation must survive the unknown state: %v", r)
	}
	if r := rows[0].(map[string]any); r["is_uplink"] != false {
		t.Errorf("port 1 must not fall back to upstream's default uplink flag: %v", r)
	}
}
