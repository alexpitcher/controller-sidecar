package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// fakeAOSS serves the synthetic 2530-24G-PoE+ fixture without a login, as a
// switch with no user configured does.
func fakeAOSS(t *testing.T) *httptest.Server {
	t.Helper()
	b, err := os.ReadFile("../../testdata/aoss/synthetic-2530-24g-poep.json")
	if err != nil {
		t.Fatal(err)
	}
	var res map[string]json.RawMessage
	if err := json.Unmarshal(b, &res); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := res[strings.TrimPrefix(r.URL.Path, "/rest/v4/")]
		if !ok || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A sources.devices entry of type aos-s is enough to run against an
// ArubaOS-Switch: the reader is built from config, and the persona comes from
// the pairing table through the part number the switch reports (synthetic
// 2530-24G-PoE+ fixture).
func TestAnAOSSwitchIsSelectedFromConfigAndPairedBySKU(t *testing.T) {
	srv := fakeAOSS(t)

	ex, err := os.ReadFile("../../config.lab.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	src := string(ex)
	a, z := strings.Index(src, "sources:"), strings.Index(src, "polling:")
	src = src[:a] + "sources:\n  devices:\n    - type: aos-s\n      enabled: true\n      base_url: \"" + srv.URL + "\"\n      api_version: \"v4\"\n" + src[z:]
	src = strings.Replace(src, `unifi_model: "EAV-XG-24-PoE"`, `unifi_model: "auto"`, 1)
	src = strings.Replace(src, `uplink_ports: ["1/1/25"]`, `uplink_ports: ["25"]`, 1) // the 2530 names its ports 1..28
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	o := goodOpts(t)
	o.FixturePath, o.MapPath = "", ""
	o.ConfigPath, o.LiveSwitch, o.AckReadOnly = cfgPath, "aos-s", true
	plan, err := planLab(o)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.reader.Close(t.Context())
	if plan.reader.Vendor() != "aos-s" || len(plan.layout) != 28 {
		t.Fatalf("reader=%s ports=%d", plan.reader.Vendor(), len(plan.layout))
	}
	if plan.persona.ModelCode != "USWED72" {
		t.Fatalf("J9773A is paired with USWED72 in the table, got %s (%s)", plan.persona.ModelCode, plan.persona.Name)
	}
}

func TestAOSSFactoryNamesWhatIsMissing(t *testing.T) {
	if _, err := connector.NewSwitch(t.Context(), "aos-s", connector.Settings{"base_url": "https://192.0.2.20"}); err == nil || !strings.Contains(err.Error(), "api_version") {
		t.Fatalf("%v", err)
	}
	r, err := connector.NewSwitch(t.Context(), "aos-s", connector.Settings{"base_url": "https://192.0.2.20", "api_version": "v4", "username": "u", "secret": "p\n"})
	if err != nil || r.Vendor() != "aos-s" {
		t.Fatalf("%v", err)
	}
}

// probe-switch prints what the connector read, and no client identifier.
func TestProbeSwitchPrintsStateWithoutClientIdentifiers(t *testing.T) {
	srv := fakeAOSS(t)
	r, err := connector.NewSwitch(t.Context(), "aos-s", connector.Settings{"base_url": srv.URL, "api_version": "v4"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(t.Context())
	var out strings.Builder
	if err := probeSwitch(t.Context(), r, "", &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"aos-s: part number J9773A, 24 access + 4 cage ports, PoE yes",
		"persona: USW-Pro-HD-24-PoE (USWED72)",
		"MAC table: read, 3 address(es) on 3 port(s); LLDP: read, 2 neighbour(s)",
		"uptime: not read",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	var p1 string
	for _, l := range strings.Split(got, "\n") {
		if strings.HasPrefix(l, "1 ") {
			p1 = strings.Join(strings.Fields(l), " ")
		}
	}
	if p1 != "1 access up up 1000 full delivering 6.2 54.1 64000 150000 2 0 -" {
		t.Errorf("port 1 line: %q", p1)
	}
	for _, leak := range []string{"02:00:5e", "02005e", "synthetic-ap", "synthetic-2530", "192.0.2."} {
		if strings.Contains(got, leak) {
			t.Errorf("client or device identifier %q in the probe output", leak)
		}
	}
}
