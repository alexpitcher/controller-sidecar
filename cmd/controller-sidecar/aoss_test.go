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
	var p1, p25 string
	for _, l := range strings.Split(got, "\n") {
		if strings.HasPrefix(l, "1 ") {
			p1 = strings.Join(strings.Fields(l), " ")
		}
		if strings.HasPrefix(l, "25 ") {
			p25 = strings.Join(strings.Fields(l), " ")
		}
	}
	// the transceiver's serial is said to be read, never printed
	if !strings.HasSuffix(p25, "- - 1000SX serial DOM native-untagged 1 +10,20") {
		t.Errorf("port 25 line: %q", p25)
	}
	if p1 != "1 access up up 1000 full delivering 6.2 54.1 64000 150000 2 0 - - - access 1" {
		t.Errorf("port 1 line: %q", p1)
	}
	for _, leak := range []string{"02:00:5e", "02005e", "synthetic-ap", "synthetic-2530", "192.0.2.", "SYNTHSFP01"} {
		if strings.Contains(got, leak) {
			t.Errorf("client or device identifier %q in the probe output", leak)
		}
	}
}

// The aos-s writers' scope: only the listed ports, never an uplink, test VLANs only.
func TestAOSSWritersScope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/rest/v4/login-sessions" && r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"cookie":"sessionId=synthetic"}`))
		case r.URL.Path == "/rest/v4/login-sessions":
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/rest/v4/ports" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"port_element":[{"id":"1","trunk_group":""},{"id":"2","trunk_group":""},{"id":"3","trunk_group":"Trk1"},{"id":"24","trunk_group":""}]}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base := connector.Settings{"base_url": srv.URL, "api_version": "v4", "username": "u", "secret": "p"}
	if _, err := connector.NewSwitchWriters(t.Context(), "aos-s", base); err == nil || !strings.Contains(err.Error(), "write_ports") {
		t.Fatalf("writers without an explicit port list: %v", err)
	}
	base["write_ports"], base["uplink_ports"] = "2, 3, 24", "24"
	sw, err := connector.NewSwitchWriters(t.Context(), "aos-s", base)
	if err != nil {
		t.Fatal(err)
	}
	defer sw.Close(t.Context())
	if sw.Port == nil || sw.VLAN == nil || sw.Link != nil {
		t.Fatalf("capabilities: port=%v vlan=%v link=%v", sw.Port, sw.VLAN, sw.Link)
	}
	if err := missingWriter(labOpts{LiveSwitch: "aos-s", CXLinks: true}, sw); err == nil || !strings.Contains(err.Error(), "speed or duplex") {
		t.Fatalf("-cx-links with a connector that has no link writer: %v", err)
	}
	if err := missingWriter(labOpts{LiveSwitch: "aos-s", CXVLANs: true}, sw); err != nil {
		t.Fatal(err)
	}
	for port, want := range map[string]bool{"2": true, "1": false, "3": false, "24": false, "Trk1": false} {
		if got := sw.Scope.PortOK(port); got != want {
			t.Errorf("port %s writable=%v, want %v", port, got, want)
		}
	}
	// write_vlans narrows the VLAN scope and can never widen it
	base["write_vlans"] = "3900"
	narrow, err := connector.NewSwitchWriters(t.Context(), "aos-s", base)
	if err != nil {
		t.Fatal(err)
	}
	defer narrow.Close(t.Context())
	if !narrow.Scope.VLANOK(3900) || narrow.Scope.VLANOK(3901) {
		t.Errorf("write_vlans 3900: 3900=%v 3901=%v", narrow.Scope.VLANOK(3900), narrow.Scope.VLANOK(3901))
	}
	for _, bad := range []string{"10", "3900-4001", "3950-3900", "x"} {
		base["write_vlans"] = bad
		if _, err := connector.NewSwitchWriters(t.Context(), "aos-s", base); err == nil {
			t.Errorf("write_vlans %q accepted", bad)
		}
	}
	delete(base, "write_vlans")
	for id, want := range map[int]bool{3900: true, 3999: true, 1: false, 10: false, 4000: false} {
		if got := sw.Scope.VLANOK(id); got != want {
			t.Errorf("VLAN %d writable=%v, want %v", id, got, want)
		}
	}
}

// cx-write -type aos-s: the operator path drives the connector's writers
// through the guard, inside the connector's scope, dry run unless -apply.
func TestCXWriteThroughARegisteredConnector(t *testing.T) {
	var puts []string
	name, logins, vlanName := "", 0, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/rest/v4/login-sessions" && r.Method == http.MethodPost:
			logins++
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"cookie":"sessionId=synthetic"}`))
		case r.URL.Path == "/rest/v4/login-sessions":
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/rest/v4/ports" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"port_element":[{"id":"5","trunk_group":""},{"id":"24","trunk_group":""}]}`))
		case r.URL.Path == "/rest/v4/vlans/3900" && r.Method == http.MethodGet && vlanName != "":
			_ = json.NewEncoder(w).Encode(map[string]any{"vlan_id": 3900, "name": vlanName})
		case r.URL.Path == "/rest/v4/vlans/3900" && r.Method == http.MethodGet:
			http.NotFound(w, r)
		case r.URL.Path == "/rest/v4/vlans" && r.Method == http.MethodPost:
			vlanName = "hpen-test"
			w.WriteHeader(http.StatusCreated)
		case r.URL.Path == "/rest/v4/vlans/3900" && r.Method == http.MethodDelete:
			vlanName = ""
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/rest/v4/vlans-ports" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"vlan_port_element":[{"vlan_id":1,"port_id":"5","port_mode":"POM_UNTAGGED"}]}`))
		case r.URL.Path == "/rest/v4/ports/5" && r.Method == http.MethodPut:
			var in struct{ Name string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			name = in.Name
			puts = append(puts, in.Name)
			fallthrough
		case r.URL.Path == "/rest/v4/ports/5":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "5", "name": name, "is_port_enabled": true, "trunk_group": ""})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ex, err := os.ReadFile("../../config.lab.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cred := filepath.Join(dir, "cred")
	if err := os.WriteFile(cred, []byte("synthetic-pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := string(ex)
	a, z := strings.Index(src, "sources:"), strings.Index(src, "polling:")
	src = src[:a] + "sources:\n  devices:\n    - type: aos-s\n      enabled: true\n      base_url: \"" + srv.URL + "\"\n      api_version: \"v4\"\n" +
		"      username: \"u\"\n      credential_ref: \"file:" + cred + "\"\n      settings:\n        write_ports: \"5,24\"\n" + src[z:]
	src = strings.Replace(src, `uplink_ports: ["1/1/25"]`, `uplink_ports: ["24"]`, 1)
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	audit := filepath.Join(dir, "audit.jsonl")
	run := func(args ...string) (string, error) {
		var out strings.Builder
		err := cxWriteMain(append([]string{"-config", cfgPath, "-type", "aos-s", "-ack-write-access", "-audit-log", audit}, args...), &out)
		return out.String(), err
	}
	if out, err := run("-port", "5", "-set", "description=desk"); err != nil || !strings.Contains(out, "DRY RUN") || len(puts) != 0 {
		t.Fatalf("dry run: %v %q puts=%v", err, out, puts)
	}
	if logins != 1 {
		t.Fatalf("%d logins for one command, want 1", logins)
	}
	if out, err := run("-port", "5", "-set", "description=desk", "-apply", "-revert-after", "10ms"); err != nil ||
		!strings.Contains(out, "APPLIED and verified") || !strings.Contains(out, "restored description") || strings.Join(puts, ",") != "desk," {
		t.Fatalf("apply and revert: %v %q puts=%q", err, out, puts)
	}
	logins = 0
	for _, port := range []string{"24", "6"} { // the uplink although listed; a port not listed
		if _, err := run("-port", port, "-set", "description=x", "-apply"); err == nil {
			t.Errorf("port %s was accepted", port)
		}
	}
	if logins != 0 {
		t.Errorf("a port refused by the settings alone contacted the switch (%d logins)", logins)
	}
	if _, err := run("-port", "5", "-set", "vlan-access=10", "-apply"); err == nil {
		t.Error("a VLAN outside the test range was accepted")
	}
	if len(puts) != 2 {
		t.Fatalf("writes after the refusals: %q", puts)
	}
	// VLAN steps say what was there before, and a delete names what it deletes
	if out, err := run("-set", "vlan-create=3900:hpen-test", "-apply"); err != nil || !strings.Contains(out, "vlan 3900: before=absent") {
		t.Fatalf("create: %v %q", err, out)
	}
	if out, err := run("-port", "5", "-set", "vlan-trunk-add=3900"); err != nil || !strings.Contains(out, "port 5: before=untagged 1, tagged []") || !strings.Contains(out, "DRY RUN") {
		t.Fatalf("membership dry run: %v %q", err, out)
	}
	if out, err := run("-set", "vlan-delete=3900"); err != nil || !strings.Contains(out, `vlan 3900: before="hpen-test"`) || !strings.Contains(out, `would vlan delete 3900 "hpen-test"`) {
		t.Fatalf("delete dry run: %v %q", err, out)
	}
	if out, err := run("-set", "vlan-delete=3900", "-apply"); err != nil || !strings.Contains(out, `APPLIED and verified by read-back: vlan delete 3900 "hpen-test"`) {
		t.Fatalf("delete: %v %q", err, out)
	}
	if b, err := os.ReadFile(audit); err != nil || !strings.Contains(string(b), "desk") {
		t.Fatalf("audit log: %v %q", err, b)
	}
}
