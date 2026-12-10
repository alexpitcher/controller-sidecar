package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/catalog"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/nokia/nokiatest"
)

func TestNokiaBeaconIsRegisteredAndRefusesAnIncompleteEntry(t *testing.T) {
	ctx := context.Background()
	full := connector.Settings{"base_url": "https://192.0.2.10", "username": "admin", "secret": "x", "pinned_cert_sha256": strings.Repeat("ab", 32)}
	r, err := connector.NewAP(ctx, "nokia-beacon", full)
	if err != nil || r.Vendor() != "nokia-beacon" {
		t.Fatalf("%v", err)
	}
	for _, drop := range []string{"base_url", "username", "secret"} {
		s := connector.Settings{}
		for k, v := range full {
			if k != drop {
				s[k] = v
			}
		}
		if _, err := connector.NewAP(ctx, "nokia-beacon", s); err == nil {
			t.Errorf("an entry without %s must be refused", drop)
		}
	}
	plain := connector.Settings{"base_url": "http://192.0.2.10", "username": "admin", "secret": "x"}
	if _, err := connector.NewAP(ctx, "nokia-beacon", plain); err == nil {
		t.Error("a base URL that is not https must be refused")
	}
}

// The model strings the reader hands to the catalogue resolve to the personas
// the pairing table gives them.
func TestNokiaBeaconModelsResolveToTheirPersonas(t *testing.T) {
	for model, code := range map[string]string{
		"Nokia WiFi Beacon 3.1": "UAPL6", // U6+; the string reported from a real unit (docs/32)
		"Nokia WiFi Beacon 2":   "UAL6",  // U6-Lite; the string is an assumption
	} {
		c, err := catalog.ChooseAPPersona(model)
		if err != nil || c.Persona.ModelCode != code {
			t.Errorf("%s: persona %q, %v; want %s", model, c.Persona.ModelCode, err, code)
		}
		if c.Verified {
			t.Errorf("%s must not be marked verified: nothing has been adopted", model)
		}
	}
}

// nokiaConfig is the lab example with its sources replaced by one Nokia Beacon,
// informing the given controller.
func nokiaConfig(t *testing.T, beaconURL, informURL string) string {
	t.Helper()
	b, err := os.ReadFile("../../config.lab.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	a, z := strings.Index(src, "sources:"), strings.Index(src, "polling:")
	dir := t.TempDir()
	cred := filepath.Join(dir, "cred")
	os.WriteFile(cred, []byte(nokiatest.AdminPass+"\n"), 0o600)
	src = src[:a] + "sources:\n  devices:\n    - type: nokia-beacon\n      enabled: true\n      base_url: \"" + beaconURL + "\"\n" +
		"      username: \"" + nokiatest.AdminUser + "\"\n      credential_ref: \"file:" + cred + "\"\n" + src[z:]
	src = strings.Replace(src, "http://192.0.2.10:8080/inform", informURL, 1)
	if !strings.Contains(src, `unifi_model: "E7"`) {
		t.Fatal("the lab example no longer names the AP persona this test replaces")
	}
	src = strings.Replace(src, `unifi_model: "E7"`, `unifi_model: "auto"`, 1)
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A Beacon 3.1 (the FAKE in internal/nokia/nokiatest, not a real device), with
// no switch, is shown to the controller as the persona the pairing table gives
// it, reporting the radios, Wi-Fi network and clients the Beacon reported; the
// reader keeps one session, never asks for the path that ends it, and logs out.
func TestNokiaBeaconIsReportedThroughItsPersona(t *testing.T) {
	mini, beacon := newMini(t), nokiatest.New(t)
	o := goodOpts(t)
	o.ConfigPath = nokiaConfig(t, beacon.URL(), mini.srv.URL+"/inform")
	o.NoSwitch, o.FixturePath, o.MapPath, o.IP = true, "", "", ""
	o.WithAP, o.LiveAP, o.AckReadOnly = true, "nokia-beacon", true
	o.APIP, o.APMAC = "10.0.0.10", "02:00:00:aa:00:09"
	o.Duration, o.pollInterval = 2500*time.Millisecond, 100*time.Millisecond

	var out bytes.Buffer
	if err := runLab(context.Background(), o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	inf := mini.latestModel("UAPL6") // U6+, the Beacon 3.1's row in mapping/ap-mapping.csv
	if inf == nil || inf["default"] == true {
		t.Fatalf("the persona must adopt; saw models %v\n%s", mini.byModel, out.String())
	}
	js, _ := json.Marshal(inf)
	channels := map[string]float64{}
	rts, _ := inf["radio_table_stats"].([]any)
	for _, row := range rts {
		m := row.(map[string]any)
		name, _ := m["name"].(string)
		channels[name], _ = m["channel"].(float64)
	}
	for radio, ch := range map[string]float64{"wifi-na": 44, "wifi-ng": 6} {
		if channels[radio] != ch {
			t.Errorf("radio %s reports channel %v, want %v (radio_table_stats %v)", radio, channels[radio], ch, inf["radio_table_stats"])
		}
	}
	for _, must := range []string{`"essid":"SSID_1"`, nokiatest.Client24, nokiatest.Client5, nokiatest.BSSID24, nokiatest.BSSID5} {
		if !bytes.Contains(js, []byte(must)) {
			t.Errorf("the inform lacks %s", must)
		}
	}
	for _, never := range []string{nokiatest.WiFiPass, "PreSharedKey", nokiatest.AdminPass} {
		if bytes.Contains(js, []byte(never)) || strings.Contains(out.String(), never) {
			t.Errorf("%q reached the controller or the output", never)
		}
	}
	logins, hits := beacon.Seen()
	if logins != 1 {
		t.Errorf("%d logins over the run, want one session", logins)
	}
	for _, h := range hits {
		if strings.HasPrefix(h, "POST") && !strings.Contains(h, "/login_web_app.cgi") || strings.Contains(h, nokiatest.PathEndsSession) {
			t.Errorf("request sent that must never be: %s", h)
		}
	}
	if last := hits[len(hits)-1]; last != "GET "+nokiatest.PathLogout {
		t.Errorf("the run must end by logging out, last request was %s", last)
	}
}
