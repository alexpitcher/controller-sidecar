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
	"testing"
	"time"
)

// fakeAruba serves the documentation-shaped fixtures in testdata/aruba the way
// the two real APIs are documented to: an Instant AP's REST API and an
// ArubaOS 8 controller's API. It counts logins and logouts.
type fakeAruba struct {
	srv             *httptest.Server
	logins, logouts int
}

func newFakeAruba(t *testing.T) *fakeAruba {
	t.Helper()
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "aruba", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	file := func(cmd string) string {
		cmd = strings.TrimSuffix(cmd, " ap-name lab-ap-315")
		cmd = strings.TrimSuffix(cmd, " 192.0.2.10")
		return strings.ReplaceAll(cmd, " ", "-") + ".json"
	}
	f := &fakeAruba{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/login":
			f.logins++
			w.Write([]byte(`{"Status": "Success", "sid": "s1"}`))
		case "/rest/logout", "/v1/api/logout":
			f.logouts++
			w.Write([]byte(`{}`))
		case "/rest/show-cmd":
			w.Write(read("instant/" + file(r.URL.Query().Get("cmd"))))
		case "/v1/api/login":
			f.logins++
			w.Write([]byte(`{"_global_result": {"status": "0", "UIDARUBA": "u1"}}`))
		case "/v1/configuration/showcommand":
			w.Write(read("aos8/" + file(r.URL.Query().Get("command"))))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// arubaConfig is the lab example with its sources replaced by one Aruba access
// point of the given type, informing the given controller.
func arubaConfig(t *testing.T, typ, apURL, informURL string) string {
	t.Helper()
	b, err := os.ReadFile("../../config.lab.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	a, z := strings.Index(src, "sources:"), strings.Index(src, "polling:")
	dir := t.TempDir()
	cred := filepath.Join(dir, "cred")
	os.WriteFile(cred, []byte("example-password\n"), 0o600)
	own := "ap_ip: \"192.0.2.10\""
	if typ == "aruba-aos8" {
		own = "ap_name: \"lab-ap-315\""
	}
	src = src[:a] + "sources:\n  devices:\n    - type: " + typ + "\n      enabled: true\n      base_url: \"" + apURL + "\"\n" +
		"      username: \"monitor\"\n      credential_ref: \"file:" + cred + "\"\n      settings:\n        " + own + "\n" + src[z:]
	if informURL != "" {
		src = strings.Replace(src, "http://192.0.2.10:8080/inform", informURL, 1)
	}
	if !strings.Contains(src, `ap:`) || !strings.Contains(src, `unifi_model: "E7"`) {
		t.Fatal("the lab example no longer names the AP persona this test replaces")
	}
	src = strings.Replace(src, `unifi_model: "E7"`, `unifi_model: "auto"`, 1)
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// An Aruba AP 315, in either mode and with no switch, is shown to the
// controller as the persona the pairing table gives it, reporting the radios,
// Wi-Fi networks and clients the AP (or its controller) reported.
func TestArubaAccessPointIsReportedThroughItsPersona(t *testing.T) {
	for _, typ := range []string{"aruba-instant", "aruba-aos8"} {
		t.Run(typ, func(t *testing.T) {
			mini, ap := newMini(t), newFakeAruba(t)
			o := goodOpts(t)
			o.ConfigPath = arubaConfig(t, typ, ap.srv.URL, mini.srv.URL+"/inform")
			o.NoSwitch, o.FixturePath, o.MapPath, o.IP = true, "", "", ""
			o.WithAP, o.LiveAP, o.AckReadOnly = true, typ, true
			o.APIP, o.APMAC = "10.0.0.10", "02:00:00:aa:00:08"
			o.Duration, o.pollInterval = 2500*time.Millisecond, 100*time.Millisecond

			var out bytes.Buffer
			if err := runLab(context.Background(), o, &out); err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			if !strings.Contains(out.String(), "LIVE read-only "+typ) {
				t.Errorf("banner:\n%s", out.String())
			}
			inf := mini.latestModel("U7NHD") // UAP-nanoHD, the AP-315's row in mapping/ap-mapping.csv
			if inf == nil || inf["default"] == true {
				t.Fatalf("the persona must adopt; saw models %v\n%s", mini.byModel, out.String())
			}
			js, _ := json.Marshal(inf)
			if os.Getenv("DUMP_INFORM") != "" {
				t.Logf("%s", js)
			}
			channels := map[string]float64{}
			rts, _ := inf["radio_table_stats"].([]any)
			for _, row := range rts {
				m := row.(map[string]any)
				name, _ := m["name"].(string)
				channels[name], _ = m["channel"].(float64)
			}
			want := map[string]float64{"wifi-na": 149, "wifi-ng": 1}
			if typ == "aruba-aos8" {
				want = map[string]float64{"wifi-na": 36, "wifi-ng": 6}
			}
			for radio, ch := range want {
				if channels[radio] != ch {
					t.Errorf("radio %s reports channel %v, want %v (radio_table_stats %v)", radio, channels[radio], ch, inf["radio_table_stats"])
				}
			}
			for _, must := range []string{`"essid":"lab-net"`, "02:00:00:00:01:01"} {
				if typ == "aruba-aos8" {
					must = strings.Replace(must, "02:00:00:00:01:01", "02:00:00:00:05:01", 1)
				}
				if !bytes.Contains(js, []byte(must)) {
					t.Errorf("the inform lacks %s", must)
				}
			}
			if ap.logins != 1 || ap.logouts != 1 {
				t.Errorf("logins %d logouts %d: want one session, logged out at stop", ap.logins, ap.logouts)
			}
		})
	}
}

// run picks an Aruba access point up from sources.devices, on its own.
func TestRunSelectsAnArubaAccessPoint(t *testing.T) {
	p := arubaConfig(t, "aruba-instant", "https://ap.example.invalid:4343", "")
	cfg, _ := runCfg(t, func(string) string { b, _ := os.ReadFile(p); return string(b) })
	rf := runFlags{Config: p, StateDir: filepath.Join(t.TempDir(), "state"), MappingDir: "../../mapping", APIP: "192.0.2.12", Metrics: "off", AckIsolated: true, AckReadOnly: true}
	o, err := runOptsFromConfig(cfg, rf)
	if err != nil || !o.NoSwitch || !o.WithAP || o.LiveAP != "aruba-instant" || o.LiveMist {
		t.Fatalf("%v %+v", err, o)
	}
	rf.APManaged = true
	if _, err := runOptsFromConfig(cfg, rf); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("managed mode must be refused for a read-only access point type: %v", err)
	}
	rf.APManaged, rf.APIP = false, ""
	if _, err := runOptsFromConfig(cfg, rf); err == nil {
		t.Fatal("an access point without -ap-ip was accepted")
	}
}

// probe-shape -aruba prints what a reply is made of and none of its values,
// and refuses anything that is not an allowlisted show command.
func TestProbeShapeArubaPrintsStructureOnly(t *testing.T) {
	for typ, tc := range map[string]struct{ cmds, want string }{
		"aruba-instant": {"show aps,show clients,reload", `table "Client List": 3 row(s)`},
		"aruba-aos8":    {"show ap bss-table ap-name lab-ap-315,write memory", "== Aruba show ap bss-table ap-name <name>\n  $ object\n  $.Aruba AP BSS Table array"},
	} {
		ap := newFakeAruba(t)
		var out bytes.Buffer
		err := probeShapeMain([]string{"-config", arubaConfig(t, typ, ap.srv.URL, ""), "-" + ackReadOnlyAccess, "-aruba", tc.cmds}, &out)
		got := out.String()
		if err != nil || !strings.Contains(got, tc.want) || strings.Count(got, "REFUSED") != 1 {
			t.Errorf("%s: err %v\n%s", typ, err, got)
		}
		for _, leak := range []string{"02:00:00", "192.0.2", "lab-ap-315", "lab-net", "laptop-one"} {
			if strings.Contains(got, leak) {
				t.Errorf("%s: output leaks %q:\n%s", typ, leak, got)
			}
		}
		if ap.logins != 1 || ap.logouts != 1 {
			t.Errorf("%s: logins %d logouts %d", typ, ap.logins, ap.logouts)
		}
	}
}

// A command that was allowed and did not come back makes probe-shape fail,
// after printing which one (found on a real controller: a refused sign-in
// exited 0).
func TestProbeShapeArubaFailsWhenACommandFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"_global_result": {"status":"1", "status_str": "Unauthorized request, authentication failed"}}`))
	}))
	defer srv.Close()
	var out bytes.Buffer
	err := probeShapeMain([]string{"-config", arubaConfig(t, "aruba-aos8", srv.URL, ""), "-" + ackReadOnlyAccess, "-aruba", "show ap active"}, &out)
	if err == nil || !strings.Contains(out.String(), "login failed (HTTP 401)") {
		t.Fatalf("err %v\n%s", err, out.String())
	}
}
