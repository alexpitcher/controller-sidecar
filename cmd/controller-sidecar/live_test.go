package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/clients"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
)

// liveSwitch is a minimal TLS AOS-CX: documented login, cookie+CSRF, interface
// collection at depth=2, PoE per port, logout.
type liveSwitch struct {
	srv *httptest.Server
	mu  sync.Mutex
	log []string
	// knobs, set before the first request
	extraIfaces map[string]any // added to the interface collection
	noSystemMAC bool           // the system resource carries no system_mac
}

func newLiveSwitch(t *testing.T) *liveSwitch {
	t.Helper()
	l := &liveSwitch{}
	l.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		l.log = append(l.log, r.Method+" "+r.URL.Path)
		l.mu.Unlock()
		base := "/rest/v10.18/"
		switch {
		case r.Method == "POST" && r.URL.Path == base+"login":
			q := r.URL.Query()
			if q.Get("username") != "monitor" || q.Get("password") != "live-pw-123" || r.Header.Get("x-use-csrf-token") != "true" {
				http.Error(w, "", 401)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "id", Value: "abc", Path: "/"})
			w.Header().Set("X-Csrf-Token", "tok")
		case r.Method == "POST" && r.URL.Path == base+"logout":
		default:
			if c, err := r.Cookie("id"); err != nil || c.Value != "abc" || r.Header.Get("x-csrf-token") != "tok" || r.Method != "GET" {
				http.Error(w, "", 401)
				return
			}
			switch {
			case r.URL.Path == base+"system/interfaces":
				out := map[string]any{}
				for i := 1; i <= 24; i++ {
					out["1/1/"+itoa(i)] = map[string]any{"type": "system", "admin_state": "up", "link_state": "down"}
				}
				out["1/1/1"] = map[string]any{"type": "system", "admin_state": "up", "link_state": "up", "link_speed": 10_000_000_000, "statistics": map[string]any{"rx_bytes": 1000, "tx_bytes": 2000}}
				out["1/1/2"] = map[string]any{"type": "system", "admin_state": "up", "link_state": "up", "link_speed": 2_500_000_000, "description": "Desk", "duplex": "full", "autonegotiation": "on"}
				out["1/1/25"] = map[string]any{"type": "system", "admin_state": "up", "link_state": "up", "link_speed": 25_000_000_000}
				// VLAN and LAG configuration live on the same resource (real firmware)
				out["1/1/2"].(map[string]any)["vlan_mode"] = "native-untagged"
				out["1/1/2"].(map[string]any)["vlan_tag"] = map[string]any{"10": base + "system/vlans/10"}
				out["1/1/2"].(map[string]any)["vlan_trunks"] = map[string]any{"20": base + "system/vlans/20", "30": base + "system/vlans/30"}
				out["1/1/27"] = map[string]any{"name": "1/1/27", "lacp": "active"}
				out["1/1/28"] = map[string]any{"name": "1/1/28", "lacp": "active"}
				out["lag2"] = map[string]any{"name": "lag2", "lacp": "active", "interfaces": []any{base + "system/interfaces/1%2F1%2F27", base + "system/interfaces/1%2F1%2F28"}, "vlan_mode": "native-untagged", "vlan_tag": 1}
				for k, v := range l.extraIfaces {
					out[k] = v
				}
				json.NewEncoder(w).Encode(out)
			case r.URL.EscapedPath() == base+"system/interfaces/1%2F1%2F1/poe_interface":
				json.NewEncoder(w).Encode(map[string]any{
					"measurements": map[string]any{"power_drawn": 18.5},
					"status":       map[string]any{"port": map[string]any{"powering_status": "delivering"}},
				})
			case r.URL.Path == base+"system":
				sys := map[string]any{"boot_time": time.Now().Add(-90 * time.Minute).Unix(), "applied_hostname": "real-cx", "software_version": "FL.10.18.1002", "system_mac": "02:AA:00:00:00:FE"}
				if l.noSystemMAC {
					delete(sys, "system_mac")
				}
				json.NewEncoder(w).Encode(sys)
			case r.URL.Path == base+"system/vlans":
				json.NewEncoder(w).Encode(map[string]any{"1": map[string]any{}, "10": map[string]any{}})
			case r.URL.Path == base+"system/vlans/10/macs":
				json.NewEncoder(w).Encode(map[string]any{
					"dynamic,02:aa:00:00:00:01": map[string]any{"mac_addr": "02:aa:00:00:00:01", "from": "dynamic", "port": base + "system/interfaces/1%2F1%2F2", "vlan": base + "system/vlans/10"},
					"dynamic,02:aa:00:00:00:02": map[string]any{"mac_addr": "02:aa:00:00:00:02", "from": "dynamic", "port": base + "system/interfaces/1%2F1%2F25", "vlan": base + "system/vlans/10"},
					"dynamic,02:aa:00:00:00:09": map[string]any{"mac_addr": "02:aa:00:00:00:09", "from": "dynamic", "port": base + "system/interfaces/1%2F1%2F1", "vlan": base + "system/vlans/10"},
				})
			case r.URL.Path == base+"system/vlans/1/macs":
				json.NewEncoder(w).Encode(map[string]any{})
			case strings.HasSuffix(r.URL.Path, "/lldp_neighbors") && r.URL.EscapedPath() == base+"system/interfaces/1%2F1%2F1/lldp_neighbors":
				json.NewEncoder(w).Encode(map[string]any{"02:aa:00:00:00:09,eth0": map[string]any{"chassis_id": "02:aa:00:00:00:09", "port_id": "eth0",
					"neighbor_info": map[string]any{"chassis_name": "ap-live", "chassis_description": "an AP", "port_description": "uplink"}}})
			case r.URL.Path == base+"system/vrfs":
				json.NewEncoder(w).Encode(map[string]any{"default": map[string]any{}})
			case r.URL.Path == base+"system/vrfs/default/neighbors":
				json.NewEncoder(w).Encode(map[string]any{"ipv4,192.0.2.20,vlan10": map[string]any{"ip_address": "192.0.2.20", "mac": "02:aa:00:00:00:01", "port": base + "system/interfaces/vlan10", "state": "reachable"}})
			default:
				http.NotFound(w, r)
			}
		}
	}))
	t.Cleanup(l.srv.Close)
	return l
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func (l *liveSwitch) count(prefix string) (n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.log {
		if strings.HasPrefix(s, prefix) {
			n++
		}
	}
	return
}

func (l *liveSwitch) nonGET() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, s := range l.log {
		if !strings.HasPrefix(s, "GET ") {
			out = append(out, s)
		}
	}
	return out
}

func writeLiveConfig(t *testing.T, sw *liveSwitch, informURL string) string {
	t.Helper()
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: sw.srv.Certificate().Raw}), 0o600)
	pw := filepath.Join(dir, "pw")
	os.WriteFile(pw, []byte("live-pw-123\n"), 0o600)
	b, _ := os.ReadFile("../../config.lab.example.yaml")
	c := string(b)
	c = strings.Replace(c, "http://192.0.2.10:8080/inform", informURL, 1)
	c = strings.Replace(c, "enabled: false\n    base_url: \"https://cx-test.example.invalid\"", "enabled: true\n    base_url: \""+sw.srv.URL+"\"", 1)
	c = strings.Replace(c, "REPLACE_WITH_READ_ONLY_USER", "monitor", 1)
	c = strings.Replace(c, "file:/run/secrets/aoscx-password", "file:"+pw, 1)
	c = strings.Replace(c, "/run/secrets/aoscx-ca.pem", ca, 1)
	p := filepath.Join(dir, "lab.yaml")
	if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLiveLabReportsRealSwitchStateEndToEnd(t *testing.T) {
	sw := newLiveSwitch(t)
	mini := newMini(t)
	o := goodOpts(t)
	o.ConfigPath = writeLiveConfig(t, sw, mini.srv.URL+"/inform")
	o.FixturePath, o.LiveAOSCX, o.AckReadOnly = "", true, true
	o.pollInterval, o.Duration = 100*time.Millisecond, 2500*time.Millisecond

	var out bytes.Buffer
	if err := runLab(context.Background(), o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "LIVE read-only AOS-CX") {
		t.Errorf("banner must say the data is live:\n%s", out.String())
	}
	p := mini.latest()
	rows, _ := p["port_table"].([]any)
	if len(rows) != 29 {
		t.Fatalf("rows = %d", len(rows))
	}
	row := func(i int) map[string]any { return rows[i-1].(map[string]any) }
	if row(1)["up"] != true || row(1)["speed"] != float64(10000) || row(1)["poe_power"] != "18.50" {
		t.Errorf("port 1 must carry the real switch's state: %v", row(1))
	}
	if row(1)["rx_bytes"] != float64(1000) || row(1)["tx_bytes"] != float64(2000) {
		t.Errorf("the switch's statistics.rx_bytes/tx_bytes must reach the controller payload: %v", row(1))
	}
	if _, has := row(2)["rx_bytes"]; has {
		t.Errorf("port 2 reported no statistics: counters must be absent, not zero: %v", row(2))
	}
	if row(2)["speed"] != float64(2500) {
		t.Errorf("port 2: %v", row(2))
	}
	// the real switch's own label, duplex and autonegotiation
	if row(2)["name"] != "Desk" || row(2)["full_duplex"] != true || row(2)["autoneg"] != true {
		t.Errorf("port 2 must carry the CX description, duplex and autonegotiation: %v", row(2))
	}
	if row(3)["name"] != "Port 3" {
		t.Errorf("an unlabelled port keeps Port N: %v", row(3))
	}
	// invented health is gone; the real uptime (about 90 minutes) replaces the emulator's
	if _, has := p["sys_stats"]; has {
		t.Errorf("the placeholder sys_stats must not be sent when telemetry is observed: %v", p["sys_stats"])
	}
	if ss, _ := p["system-stats"].(map[string]any); len(ss) != 1 || ss["uptime"] != "5400" {
		t.Errorf("no CPU or memory was observed (CX direct), so system-stats must carry the observed uptime and nothing invented: %v", p["system-stats"])
	}
	if up, _ := p["uptime"].(float64); up < 5300 || up > 5700 {
		t.Errorf("uptime must be the real switch's (~5400 s), got %v", p["uptime"])
	}
	if row(3)["up"] != false {
		t.Errorf("port 3 is link-down on the switch: %v", row(3))
	}
	for _, i := range []int{1, 2, 24, 26, 27, 28} {
		if row(i)["is_uplink"] != false {
			t.Errorf("port %d is not the site's uplink (uplink_ports: 1/1/25): %v", i, row(i))
		}
	}
	if row(25)["speed"] != float64(25000) || row(25)["is_uplink"] != true {
		t.Errorf("port 25 (CX 1/1/25) must report its real 25G: %v", row(25))
	}
	if _, has := row(26)["up"]; has {
		t.Errorf("1/1/26 absent from the switch reply must be unknown, not down: %v", row(26))
	}
	if _, has := row(29)["up"]; has {
		t.Errorf("port 29 has no CX counterpart: %v", row(29))
	}

	// client insight is ON by default with a live switch: no flag was given
	if mt, _ := row(2)["mac_table"].([]any); len(mt) != 1 || mt[0].(map[string]any)["mac"] != "02:aa:00:00:00:01" || mt[0].(map[string]any)["vlan"] != float64(10) {
		t.Errorf("port 2 must carry the MAC learned on 1/1/2 by default: %v", row(2)["mac_table"])
	}
	if _, has := row(25)["mac_table"]; has {
		t.Errorf("the uplink carries no mac_table: %v", row(25))
	}
	if l, _ := p["lldp_table"].([]any); len(l) != 1 || l[0].(map[string]any)["chassis_name"] != "ap-live" || l[0].(map[string]any)["local_port_idx"] != float64(1) {
		t.Errorf("the LLDP neighbour on 1/1/1 must be reported by default: %v", p["lldp_table"])
	}
	// the switch's base MAC is read, and by default it is not sent (issue #1:
	// listing it is an opt-in experiment)
	if ift, _ := p["if_table"].([]any); len(ift) != 1 || ift[0].(map[string]any)["mac"] != p["mac"] {
		t.Errorf("if_table must list the persona's MAC only by default: %v", p["if_table"])
	}
	if !strings.Contains(out.String(), "client insight ON") {
		t.Errorf("the banner must say real client data is being reported and how to opt out:\n%s", out.String())
	}

	// nothing but GET, one login and one logout reached the switch
	for _, m := range sw.nonGET() {
		if m != "POST /rest/v10.18/login" && m != "POST /rest/v10.18/logout" {
			t.Errorf("unexpected non-GET request reached the switch: %s", m)
		}
	}
	if sw.count("POST /rest/v10.18/login") != 1 || sw.count("POST /rest/v10.18/logout") != 1 {
		t.Errorf("want exactly one login and one logout: %v", sw.log)
	}
	if sw.count("GET ") < 4 {
		t.Errorf("poller should have polled several times: %d GETs", sw.count("GET "))
	}
}

func TestLiveLabRefusals(t *testing.T) {
	sw := newLiveSwitch(t)
	base := goodOpts(t)
	base.ConfigPath = writeLiveConfig(t, sw, "http://192.0.2.10:8080/inform")
	base.FixturePath, base.LiveAOSCX, base.AckReadOnly = "", true, true
	if _, err := planLab(base); err != nil {
		t.Fatalf("good live options must plan: %v", err)
	}
	o := base
	o.AckReadOnly = false
	if _, err := planLab(o); err == nil || !strings.Contains(err.Error(), "ack-read-only-access") {
		t.Errorf("live without the read-only ack must be refused: %v", err)
	}
	o = base
	o.FixturePath = fixture
	if _, err := planLab(o); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Errorf("fixture+live must be refused: %v", err)
	}
	o = goodOpts(t) // fixture mode with the default config: aoscx source disabled
	o.LiveAOSCX, o.FixturePath, o.AckReadOnly = true, "", true
	if _, err := planLab(o); err == nil || !strings.Contains(err.Error(), "enabled is false") {
		t.Errorf("live with the source disabled must be refused: %v", err)
	}
}

func TestProbeAOSCXPrintsSummaryWithoutWriting(t *testing.T) {
	sw := newLiveSwitch(t)
	cfgPath := writeLiveConfig(t, sw, "http://192.0.2.10:8080/inform")
	pool := x509.NewCertPool()
	pool.AddCert(sw.srv.Certificate())
	s, err := aoscx.NewSession(aoscx.Options{BaseURL: sw.srv.URL, Version: "v10.18", Username: "monitor", Password: "live-pw-123", RootCAs: pool})
	if err != nil {
		t.Fatal(err)
	}
	_ = cfgPath
	var out bytes.Buffer
	if err := probeAOSCX(context.Background(), s, "v10.18", &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"AOS-CX REST v10.18", "1/1/1", "delivering", "18.5", "unavailable is not down", "Nothing was written", "layout discovery:", "rxBytes", "1000", "2000"} {
		if !strings.Contains(text, want) {
			t.Errorf("probe output missing %q:\n%s", want, text)
		}
	}
	if err := probeAOSCXMainNeedsAck(); err == nil {
		t.Error("probe must refuse without the ack")
	}
	// The layout line says where the layout came from. One read from the
	// switch itself is not called a match with the 24SR10 (a 52-port virtual
	// switch was, 2026-12-11).
	if !strings.Contains(text, "layout: the built-in CX 6300M 24SR10 layout") || !strings.Contains(text, "maxMbps") {
		t.Errorf("a named persona's probe must say which layout it compares with:\n%s", text)
	}
	useDeviceLayout = true
	defer func() { useDeviceLayout = false }()
	out.Reset()
	if err := probeAOSCX(context.Background(), s, "v10.18", &out); err != nil {
		t.Fatal(err)
	}
	if text := out.String(); strings.Contains(text, "24SR10") || !strings.Contains(text, "layout: read from the switch itself") ||
		!strings.Contains(text, "layout check: the switch reports all 25 ports of the layout in use (25 access, 0 uplink-class)") {
		t.Errorf("a layout read from the switch must not be called a 24SR10 match:\n%s", text)
	}
	out.Reset()
	if err := probeAggregates(context.Background(), s, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "link aggregation groups:") || strings.Contains(out.String(), "02:") {
		t.Errorf("aggregate summary must print counts and no address:\n%s", out.String())
	}
	if sw.count("PUT")+sw.count("PATCH")+sw.count("DELETE") != 0 {
		t.Fatal("write reached the switch")
	}
}

func probeAOSCXMainNeedsAck() error { return probeAOSCXMain([]string{"-config", "x.yaml"}) }

func TestProbeMistSummary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/stats/devices"):
			b, _ := os.ReadFile("../../testdata/mist/ap-device-stats.example.json")
			var f struct {
				Data []map[string]any `json:"data"`
			}
			json.Unmarshal(b, &f)
			f.Data[0]["mac"] = "5c5b358e6fea"
			json.NewEncoder(w).Encode(f.Data)
		case strings.HasSuffix(r.URL.Path, "/stats/clients"):
			b, _ := os.ReadFile("../../testdata/mist/wireless-clients.example.json")
			var f struct {
				Data []map[string]any `json:"data"`
			}
			json.Unmarshal(b, &f)
			f.Data[0]["last_seen"] = float64(time.Now().Unix())
			json.NewEncoder(w).Encode(f.Data)
		}
	}))
	defer srv.Close()
	c, err := mist.NewClient(mist.Options{BaseURL: srv.URL, Token: "tok-123456", SiteID: "s"})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := probeMist(context.Background(), c, "5c5b358e6fea", false, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"configured AP found", "connected: true", "radio 5", "channel=36", "clients attributed to this AP: 1", "API requests used"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "da:db:fc") || strings.Contains(text, "android") {
		t.Errorf("probe output must not print client MACs or names:\n%s", text)
	}
	if err := probeMistMain([]string{"-config", "x.yaml"}); err == nil {
		t.Error("probe-mist must refuse without the ack")
	}
}

func mustJSONMap(m map[string]any) []byte { b, _ := json.Marshal(m); return b }

func TestWLANPlanListsSSIDsAndNeverKeys(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/wlans/derived"):
			w.Write([]byte(`[{"id":"w1","ssid":"Live_demo_only","enabled":true,"bands":["24","5"],"vlan_enabled":true,"vlan_id":"20","hide_ssid":false,"auth":{"type":"psk","psk":"TOPSECRET-PSK-VALUE"},"portal_api_secret":"PORTAL-SECRET"},` +
				`{"id":"w2","ssid":"Quiet","enabled":false,"bands":["6"],"vlan_enabled":false,"auth":{"type":"open"}}]`))
		case strings.HasSuffix(r.URL.Path, "/stats/devices"):
			b, _ := os.ReadFile("../../testdata/mist/ap-device-stats.example.json")
			var f struct {
				Data []map[string]any `json:"data"`
			}
			json.Unmarshal(b, &f)
			f.Data[0]["mac"] = "5c5b358e6fea"
			json.NewEncoder(w).Encode(f.Data)
		case strings.HasSuffix(r.URL.Path, "/stats/clients"):
			b, _ := os.ReadFile("../../testdata/mist/wireless-clients.example.json")
			var f struct {
				Data []map[string]any `json:"data"`
			}
			json.Unmarshal(b, &f)
			f.Data[0]["last_seen"] = float64(time.Now().Unix())
			json.NewEncoder(w).Encode(f.Data)
		}
	}))
	defer srv.Close()
	c, err := mist.NewClient(mist.Options{BaseURL: srv.URL, Token: "tok-123456", SiteID: "s"})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runWLANPlan(context.Background(), c, "5c5b358e6fea", &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"2 Mist WLAN(s)", "Live_demo_only", "psk", "24,5", "20", "Quiet", "untagged", "needs a WLAN with the same SSID"} {
		if !strings.Contains(strings.ToLower(text), strings.ToLower(want)) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	for _, leak := range []string{"TOPSECRET", "PORTAL-SECRET", "da:db:fc"} {
		if strings.Contains(text, leak) {
			t.Errorf("output leaks %q:\n%s", leak, text)
		}
	}
	if err := wlanPlanMain([]string{"-config", "x"}, &out); err == nil {
		t.Error("needs the read-only acknowledgement")
	}
}

// The unified client view joins the switch (MAC table, ARP, LLDP) and Mist
// (wired and wireless), reports disagreements, and never treats a failed source
// as empty.
func TestClientsCommandJoinsSwitchAndMist(t *testing.T) {
	sw := newLiveSwitch(t)
	mistSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/wired_clients/search"):
			json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{
				{"mac": "02:aa:00:00:00:01", "ip": "192.0.2.99", "vlan": 10, "port_id": "1/1/2", "dhcp_hostname": "desk-pc", "dhcp_vendor_class_identifier": "MSFT 5.0"},
			}})
		case strings.HasSuffix(r.URL.Path, "/stats/devices"):
			b, _ := os.ReadFile("../../testdata/mist/ap-device-stats.example.json")
			var f struct {
				Data []map[string]any `json:"data"`
			}
			json.Unmarshal(b, &f)
			f.Data[0]["mac"] = "5c5b358e6fea"
			json.NewEncoder(w).Encode(f.Data)
		case strings.HasSuffix(r.URL.Path, "/stats/clients"):
			b, _ := os.ReadFile("../../testdata/mist/wireless-clients.example.json")
			var f struct {
				Data []map[string]any `json:"data"`
			}
			json.Unmarshal(b, &f)
			f.Data[0]["last_seen"] = float64(time.Now().Unix())
			json.NewEncoder(w).Encode(f.Data)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mistSrv.Close()
	cfgPath := writeLiveConfig(t, sw, "http://192.0.2.10:8080/inform")
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	// point Mist at the fake and give it a token the secret reader accepts
	dir := t.TempDir()
	tok := filepath.Join(dir, "tok")
	os.WriteFile(tok, []byte("tok-123456\n"), 0o600)
	cfg.Sources.Mist.Enabled, cfg.Sources.Mist.BaseURL, cfg.Sources.Mist.CredentialRef = true, mistSrv.URL, "file:"+tok
	cfg.Sources.Mist.SiteID, cfg.Sources.Mist.APMAC, cfg.Sources.Mist.SwitchMAC = "s", "5c5b358e6fea", "020000000c01"

	in, notes := gatherClients(context.Background(), cfg)
	rep := clients.Join(in)
	if len(in.ARP) != 1 || !in.APReadOK || len(in.Wired) != 1 {
		t.Fatalf("sources: arp=%d ap=%v wired=%d notes=%v", len(in.ARP), in.APReadOK, len(in.Wired), notes)
	}
	by := map[string]clients.Client{}
	for _, c := range rep.Clients {
		by[c.MAC] = c
	}
	if c := by["02:aa:00:00:00:01"]; c.Port != "1/1/2" || c.Hostname != "desk-pc" || len(c.Notes) != 1 || !strings.Contains(c.Notes[0], "IP differs") {
		t.Errorf("switch ARP (192.0.2.20) and Mist (192.0.2.99) disagree and must say so: %+v", c)
	}
	if c := by["02:aa:00:00:00:09"]; c.Medium != "infrastructure" || c.Neighbor != "ap-live" {
		t.Errorf("%+v", c)
	}
	if c := by["02:aa:00:00:00:02"]; !strings.Contains(c.Port, "behind uplink") {
		t.Errorf("%+v", c)
	}
	if c := by["da:db:fc:12:34:56"]; c.Medium != "wireless" {
		t.Errorf("%+v", c)
	}
	var out bytes.Buffer
	if err := printClients(&out, rep, notes, false, true); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "02:aa") || strings.Contains(out.String(), "desk-pc") || strings.Contains(out.String(), "192.0.2") {
		t.Errorf("the summary must carry no identifiers:\n%s", out.String())
	}
	if sw.count("PUT")+sw.count("PATCH")+sw.count("DELETE") != 0 {
		t.Error("GET only")
	}
}

// probe-shape prints key paths and types, never values, and refuses any path
// outside its allowlist.
func TestProbeShapePrintsNoValuesAndCollapsesCollections(t *testing.T) {
	doc := map[string]any{
		"name": "SECRET-HOSTNAME", "serial": "SN12345", "temp": 41.5, "ok": true, "nothing": nil,
		"ports":  map[string]any{},
		"nested": map[string]any{"mac": "02:aa:bb:cc:dd:ee", "list": []any{map[string]any{"ip": "192.0.2.9"}, map[string]any{"ip": "192.0.2.10", "extra": 1}}},
	}
	coll := map[string]any{}
	for i := 0; i < 12; i++ {
		coll["02:aa:bb:cc:dd:"+fmt.Sprintf("%02x", i)] = map[string]any{"rx": 1, "port": "x"}
	}
	doc["ports"] = coll
	b, _ := json.Marshal(doc)
	var v any
	json.Unmarshal(b, &v)
	text := strings.Join(shapeLines(v), "\n")
	for _, want := range []string{"$.name string", "$.temp number", "$.ok bool", "$.nothing null", "$.nested.list[].extra number", "$.ports collection", "$.ports.*.rx number"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	for _, leak := range []string{"SECRET-HOSTNAME", "SN12345", "02:aa", "192.0.2", "41.5"} {
		if strings.Contains(text, leak) {
			t.Errorf("a value or an identifier leaked: %q\n%s", leak, text)
		}
	}
	for _, p := range []string{"system/interfaces/1%2F1%2F1", "system/subsystems?depth=2", "system/client_insights", "system"} {
		if !cxShapeAllowed(p) {
			t.Errorf("%s should be allowed", p)
		}
	}
	for _, p := range []string{"login", "system/../x", "system/radius_servers", "fullconfigs/running-config", "../etc"} {
		if cxShapeAllowed(p) {
			t.Errorf("%s must be refused", p)
		}
	}
	if mistShapeAllowed("/devices") || mistShapeAllowed("/setting") || !mistShapeAllowed("/stats/devices/abc") {
		t.Error("mist allowlist")
	}
	if err := probeShapeMain([]string{"-config", "x", "-cx", "system"}, &bytes.Buffer{}); err == nil {
		t.Error("needs the read-only acknowledgement")
	}
}

func TestSwitchConfigShowsVLANsAndLinkAggregation(t *testing.T) {
	sw := newLiveSwitch(t)
	cfg, err := config.Load(writeLiveConfig(t, sw, "http://192.0.2.10:8080/inform"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := newAOSCXSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runSwitchConfig(context.Background(), s, false, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{"2 in a LAG", "aggregates found: 1", "lag2(2 members, lacp active)", "Desk", "native-untagged/10", "20,30", "full"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	var sum bytes.Buffer
	if err := runSwitchConfig(context.Background(), s, true, &sum); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sum.String(), "Desk") || strings.Contains(sum.String(), "lag2") {
		t.Errorf("the summary carries no labels or names:\n%s", sum.String())
	}
	if sw.count("PUT")+sw.count("PATCH")+sw.count("DELETE") != 0 {
		t.Error("GET only")
	}
}
