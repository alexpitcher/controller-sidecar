package inform

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func adoptedSwitch(t *testing.T) *Session {
	t.Helper()
	d := Descriptor{
		MAC: "02:00:00:00:00:01", Model: "USWF001", Type: "usw", IP: "10.0.0.2",
		Ports: []Port{
			{IfName: "eth0", Name: "Port 1", PortIdx: 1, Media: "GE", PoECaps: 7},
			{IfName: "eth1", Name: "Port 2", PortIdx: 2, Media: "GE", PoECaps: 7},
			{IfName: "eth2", Name: "Port 3", PortIdx: 3, Media: "GE", PoECaps: 7},
		},
	}
	s := NewSession(d, "http://x/inform", time.Unix(0, 0))
	s.Apply(time.Unix(1, 0), []byte(`{"_type":"cmd","cmd":"set-adopt","key":"00112233445566778899aabbccddeeff"}`))
	return s
}

func portTableOf(t *testing.T, s *Session) []map[string]any {
	t.Helper()
	var m struct {
		PortTable []map[string]any `json:"port_table"`
	}
	if err := json.Unmarshal(s.BuildPayload(time.Unix(10, 0)), &m); err != nil {
		t.Fatal(err)
	}
	return m.PortTable
}

func TestWithoutTelemetryUpstreamDefaultsUnchanged(t *testing.T) {
	for _, r := range portTableOf(t, adoptedSwitch(t)) {
		if r["up"] != true || r["speed"] != float64(1000) {
			t.Fatalf("upstream default behaviour must be untouched without telemetry: %v", r)
		}
	}
}

func TestTelemetryStripsFabricatedStateAndOverlaysObserved(t *testing.T) {
	s := adoptedSwitch(t)
	s.SetTelemetry(&Telemetry{Ports: []map[string]any{
		{"port_idx": 1, "up": true, "speed": 10000, "poe_power": 23.1},
		{"port_idx": 2, "up": false},
		// port 3: no observation at all
		{"port_idx": 99, "up": true}, // not a port of this persona: must be dropped
	}})
	rows := portTableOf(t, s)
	if len(rows) != 3 {
		t.Fatalf("telemetry must not add ports: got %d rows", len(rows))
	}
	r1, r2, r3 := rows[0], rows[1], rows[2]
	if r1["up"] != true || r1["speed"] != float64(10000) || r1["poe_power"] != 23.1 {
		t.Errorf("port 1: %v", r1)
	}
	if r1["media"] != "GE" || r1["poe_caps"] != float64(7) || r1["ifname"] != "eth0" {
		t.Errorf("identity keys must survive the overlay: %v", r1)
	}
	if r2["up"] != false {
		t.Errorf("port 2 observed down: %v", r2)
	}
	if _, has := r2["speed"]; has {
		t.Errorf("port 2: upstream default speed must be stripped: %v", r2)
	}
	for _, k := range []string{"up", "speed", "full_duplex", "rx_bytes", "tx_bytes"} {
		if _, has := r3[k]; has {
			t.Errorf("port 3 unobserved: %q must be absent, got %v", k, r3[k])
		}
	}
}

func TestTelemetryWinsOverControllerEchoedPortTable(t *testing.T) {
	s := adoptedSwitch(t)
	echo := `{"_type":"setstate","cfgversion":"abc","port_table":[{"port_idx":1,"up":true,"speed":1000,"name":"ctl-name"},{"port_idx":2},{"port_idx":3}]}`
	s.Apply(time.Unix(2, 0), []byte(echo))
	s.SetTelemetry(&Telemetry{Ports: []map[string]any{{"port_idx": 1, "up": false}}})
	r := portTableOf(t, s)[0]
	if r["up"] != false {
		t.Errorf("observed state must win over the controller echo: %v", r)
	}
	if _, has := r["speed"]; has {
		t.Errorf("echoed speed is a controller claim, not an observation: %v", r)
	}
	if r["name"] != "ctl-name" {
		t.Errorf("non-state keys from the echo should survive: %v", r)
	}
}

func TestDetachRestoresDefaults(t *testing.T) {
	s := adoptedSwitch(t)
	s.SetTelemetry(&Telemetry{})
	s.SetTelemetry(nil)
	if portTableOf(t, s)[0]["up"] != true {
		t.Fatal("nil telemetry must restore upstream behaviour")
	}
}

func TestInformURLPolicy(t *testing.T) {
	s := NewSession(Descriptor{MAC: "02:00:00:00:00:01", Model: "X", Type: "usw"}, "http://good/inform", time.Unix(0, 0))
	s.SetInformURLPolicy(func(u string) bool { return u == "http://ok/inform" })
	eff := s.Apply(time.Unix(1, 0), []byte(`{"_type":"cmd","cmd":"set-adopt","key":"k","uri":"http://bad/inform"}`))
	if s.InformURL() != "http://good/inform" || !s.Adopted() {
		t.Fatalf("url=%s adopted=%v", s.InformURL(), s.Adopted())
	}
	found := false
	for _, e := range eff {
		if e.Kind == EffectInformURLRejected && e.Text == "http://bad/inform" {
			found = true
		}
	}
	if !found {
		t.Fatalf("effects: %+v", eff)
	}
	s.Apply(time.Unix(2, 0), []byte(`{"_type":"cmd","cmd":"set-adopt","key":"k","uri":"http://ok/inform"}`))
	if s.InformURL() != "http://ok/inform" {
		t.Fatal("allowed URI must be accepted")
	}
	// nil policy = upstream behaviour
	s.SetInformURLPolicy(nil)
	s.Apply(time.Unix(3, 0), []byte(`{"_type":"cmd","cmd":"set-adopt","key":"k","uri":"http://anything/inform"}`))
	if s.InformURL() != "http://anything/inform" {
		t.Fatal("nil policy must accept any URI")
	}
}

func adoptedAP(t *testing.T) *Session {
	t.Helper()
	d := Descriptor{
		MAC: "02:00:00:00:00:02", Model: "UAPA697", Type: "uap", IP: "10.0.0.3",
		Ports: []Port{{IfName: "eth0", Name: "eth0", PortIdx: 1, Media: "GE", IsUplink: true}},
		Radios: []Radio{
			{Name: "wifi-ng", Radio: "ng", Channel: 1, HT: "20", MinTxPower: 5, MaxTxPower: 22, NSS: 2, AntennaGain: 4},
			{Name: "wifi-na", Radio: "na", Channel: 36, HT: "40", MinTxPower: 5, MaxTxPower: 29, NSS: 4, AntennaGain: 6},
			{Name: "wifi-6e", Radio: "6e", Channel: 5, HT: "80", MinTxPower: 5, MaxTxPower: 29, NSS: 4, AntennaGain: 6},
		},
		SSIDs: []string{"default-ssid"}, // upstream would invent a vap per radio
	}
	s := NewSession(d, "http://x/inform", time.Unix(0, 0))
	s.Apply(time.Unix(1, 0), []byte(`{"_type":"cmd","cmd":"set-adopt","key":"00112233445566778899aabbccddeeff"}`))
	return s
}

func apPayload(t *testing.T, s *Session) map[string][]map[string]any {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(s.BuildPayload(time.Unix(10, 0)), &raw); err != nil {
		t.Fatal(err)
	}
	m := map[string][]map[string]any{}
	for _, k := range []string{"radio_table", "radio_table_stats", "vap_table", "port_table"} {
		var rows []map[string]any
		json.Unmarshal(raw[k], &rows)
		m[k] = rows
	}
	return m
}

func TestAPWithoutTelemetryKeepsUpstreamDefaults(t *testing.T) {
	p := apPayload(t, adoptedAP(t))
	if p["radio_table"][1]["channel"] != float64(36) || p["radio_table_stats"][0]["num_sta"] != float64(0) {
		t.Fatalf("upstream defaults must be untouched: %v", p["radio_table"][1])
	}
	if len(p["vap_table"]) != 3 {
		t.Fatalf("upstream invents a vap per radio when SSIDs are set: %d", len(p["vap_table"]))
	}
}

func TestAPTelemetryStripsInventedRadioStateAndVAPs(t *testing.T) {
	s := adoptedAP(t)
	s.SetTelemetry(&Telemetry{
		Radios:     []map[string]any{{"name": "wifi-na", "channel": 149, "tx_power": 17, "ht": "80"}, {"name": "wifi-xx", "channel": 9}},
		RadioStats: []map[string]any{{"name": "wifi-na", "channel": 149, "num_sta": 2, "cu_total": 13, "noise": -90}},
		VAPs:       []map[string]any{{"essid": "real-ssid", "bssid": "02:11:22:33:44:55", "radio": "na", "sta_table": []any{}}},
	})
	p := apPayload(t, s)
	na, ng := p["radio_table"][1], p["radio_table"][0]
	if na["channel"] != float64(149) || na["tx_power"] != float64(17) || na["ht"] != "80" {
		t.Errorf("observed 5 GHz radio: %v", na)
	}
	for _, k := range []string{"channel", "tx_power"} {
		if _, has := ng[k]; has {
			t.Errorf("unobserved 2.4 GHz radio must not claim %s (upstream default was invented): %v", k, ng)
		}
	}
	if ng["nss"] != float64(2) || ng["antenna_gain"] != float64(4) || ng["max_txpower"] != float64(22) {
		t.Errorf("capability keys must survive: %v", ng)
	}
	if len(p["radio_table"]) != 3 {
		t.Errorf("a telemetry row can never add a radio: %d", len(p["radio_table"]))
	}
	rs := p["radio_table_stats"]
	if rs[1]["num_sta"] != float64(2) || rs[1]["cu_total"] != float64(13) || rs[1]["noise"] != float64(-90) {
		t.Errorf("observed stats: %v", rs[1])
	}
	for _, k := range []string{"num_sta", "cu_total", "noise", "channel", "tx_power", "cu_self_tx"} {
		if _, has := rs[0][k]; has {
			t.Errorf("unobserved radio stats must not carry %s=%v (an invented zero)", k, rs[0][k])
		}
	}
	if len(p["vap_table"]) != 1 || p["vap_table"][0]["essid"] != "real-ssid" {
		t.Errorf("vap_table must be exactly the observed VAPs: %v", p["vap_table"])
	}
}

func TestAPEmptyObservedVAPsMeansNone(t *testing.T) {
	s := adoptedAP(t)
	s.SetTelemetry(&Telemetry{VAPs: []map[string]any{}})
	if n := len(apPayload(t, s)["vap_table"]); n != 0 {
		t.Fatalf("non-nil empty VAPs must clear invented ones, got %d", n)
	}
	s.SetTelemetry(&Telemetry{}) // nil VAPs: leave the table alone
	if n := len(apPayload(t, s)["vap_table"]); n != 3 {
		t.Fatalf("nil VAPs must not touch the table, got %d", n)
	}
}

func TestAPTelemetryStripsWiredPortDefaults(t *testing.T) {
	s := adoptedAP(t)
	s.SetTelemetry(&Telemetry{Ports: []map[string]any{{"port_idx": 1, "up": true, "speed": 1000}}})
	r := apPayload(t, s)["port_table"][0]
	if r["up"] != true || r["speed"] != float64(1000) {
		t.Fatalf("%v", r)
	}
	if _, has := r["rx_bytes"]; has {
		t.Errorf("unobserved counters must be absent: %v", r)
	}
}

func TestSessionStateRoundTrip(t *testing.T) {
	a := adoptedSwitch(t)
	a.Apply(time.Unix(2, 0), []byte(`{"_type":"setparam","mgmt_cfg":"cfgversion=abc\nuse_aes_gcm=true"}`))
	a.Apply(time.Unix(3, 0), []byte(`{"_type":"setstate","cfgversion":"def","port_overrides":[{"port_idx":1}]}`))
	a.Apply(time.Unix(4, 0), []byte(`{"_type":"upgrade","version":"9.9.9"}`))
	st := a.State()
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	var back SessionState
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}

	b := NewSession(Descriptor{MAC: "02:00:00:00:00:01", Model: "USWF001", Type: "usw", IP: "10.0.0.2", Version: "1.0.0"}, "http://x/inform", time.Unix(100, 0))
	b.Restore(back)
	if !b.Adopted() || b.AuthKey() != a.AuthKey() || b.UseAESGCM() != a.UseAESGCM() {
		t.Fatalf("restore lost state: %+v", b.State())
	}
	if b.State().Version != "9.9.9" || b.State().Cfgversion != "def" {
		t.Fatalf("version/cfgversion: %+v", b.State())
	}
	if string(b.State().Setstate["port_overrides"]) == "" {
		t.Fatal("controller-pushed setstate must survive a restart")
	}
	// the restored session informs on the adopted key, not the default one
	if _, err := Decode(mustEncode(t, b), b.AuthKey()); err != nil {
		t.Fatalf("restored session must encrypt with the adopted key: %v", err)
	}
	if _, err := Decode(mustEncode(t, b), DefaultKey); err == nil {
		t.Fatal("restored session must NOT inform on the default key")
	}
}

func mustEncode(t *testing.T, s *Session) []byte {
	t.Helper()
	b, err := s.EncodeInform(time.Unix(200, 0))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRestoreIgnoresPendingAndNeverTakesTheSavedURL(t *testing.T) {
	s := NewSession(Descriptor{MAC: "02:00:00:00:00:01", Model: "X", Type: "usw"}, "http://configured/inform", time.Unix(0, 0))
	s.Restore(SessionState{Adopted: false, Key: "k"})
	if s.Adopted() || s.AuthKey() != DefaultKey {
		t.Fatal("a pending state must restore nothing")
	}
	s.Restore(SessionState{Adopted: true, Key: ""})
	if s.Adopted() {
		t.Fatal("an adopted state without a key is invalid")
	}
	// even with no URL policy at all, the saved URL is never applied: the
	// operator's configured controller always wins on restart
	s.Restore(SessionState{Adopted: true, Key: "k", InformURL: "http://old-or-evil/inform"})
	if !s.Adopted() || s.InformURL() != "http://configured/inform" {
		t.Fatalf("the saved inform URL must be ignored: %s", s.InformURL())
	}
}

func TestLLDPTableOverlayIsSwitchOnlyAndNilLeavesItOut(t *testing.T) {
	sw := NewSession(Descriptor{MAC: "02:00:00:aa:00:07", Type: "usw", Model: "USWF001", Ports: []Port{{IfName: "eth0", Name: "Port 1", PortIdx: 1, Media: "GE"}}}, testInformURL, testClock)
	sw.SetTelemetry(&Telemetry{LLDP: []map[string]any{{"chassis_id": "x", "local_port_idx": 1}}})
	var m map[string]any
	b := sw.BuildPayload(testClock)
	json.Unmarshal(b, &m)
	if l, _ := m["lldp_table"].([]any); len(l) != 1 {
		t.Fatalf("lldp_table: %v", m["lldp_table"])
	}
	sw.SetTelemetry(&Telemetry{})
	m = nil
	json.Unmarshal(sw.BuildPayload(testClock), &m)
	if _, has := m["lldp_table"]; has {
		t.Fatal("a nil LLDP leaves the key out")
	}
	// an empty, non-nil list means "none seen"
	sw.SetTelemetry(&Telemetry{LLDP: []map[string]any{}})
	m = nil
	json.Unmarshal(sw.BuildPayload(testClock), &m)
	if l, has := m["lldp_table"].([]any); !has || len(l) != 0 {
		t.Fatalf("empty means none seen: %v", m["lldp_table"])
	}
}

// Invented health (placeholder sys_stats, system-stats, emulated uptime) must
// not survive when a Telemetry is attached; observed health replaces it.
func TestObservedHealthReplacesInventedHealth(t *testing.T) {
	d := Descriptor{MAC: "02:00:00:aa:00:07", Type: "usw", Model: "USWF001", Ports: []Port{{IfName: "eth0", Name: "Port 1", PortIdx: 1, Media: "GE"}}}
	s := NewSession(d, testInformURL, testClock)
	s.adopted = true
	var m map[string]any
	json.Unmarshal(s.BuildPayload(testClock), &m)
	if m["sys_stats"] == nil {
		t.Fatal("precondition: upstream sends placeholder sys_stats")
	}
	s.SetTelemetry(&Telemetry{System: &SystemObs{}})
	m = nil
	json.Unmarshal(s.BuildPayload(testClock), &m)
	if _, has := m["sys_stats"]; has {
		t.Error("placeholder sys_stats must go")
	}
	if _, has := m["system-stats"]; has {
		t.Error("nothing observed: no system-stats")
	}
	up, cpu, mem := int64(5400), 12.34, 56.7
	s.SetTelemetry(&Telemetry{System: &SystemObs{UptimeSec: &up, CPUPct: &cpu, MemPct: &mem}})
	m = nil
	json.Unmarshal(s.BuildPayload(testClock), &m)
	ss, _ := m["system-stats"].(map[string]any)
	if ss["cpu"] != "12.3" || ss["mem"] != "56.7" || ss["uptime"] != "5400" || m["uptime"] != float64(5400) {
		t.Fatalf("observed health: %v uptime=%v", ss, m["uptime"])
	}
}

// A source that knows the uptime but neither CPU nor memory (a switch read
// over SNMP without those objects) sends the uptime in system-stats, as the
// numeric string real devices use, and no other health key: not a zero.
func TestUptimeAloneIsSentInSystemStats(t *testing.T) {
	d := Descriptor{MAC: "02:00:00:aa:00:07", Type: "usw", Model: "USWF001", Ports: []Port{{IfName: "eth0", Name: "Port 1", PortIdx: 1, Media: "GE"}}}
	s := NewSession(d, testInformURL, testClock)
	s.adopted = true
	up := int64(86400)
	s.SetTelemetry(&Telemetry{System: &SystemObs{UptimeSec: &up}})
	var m map[string]any
	json.Unmarshal(s.BuildPayload(testClock), &m)
	ss, ok := m["system-stats"].(map[string]any)
	if !ok || len(ss) != 1 || ss["uptime"] != "86400" {
		t.Fatalf("system-stats %v, want only uptime \"86400\"", m["system-stats"])
	}
	if m["uptime"] != float64(86400) {
		t.Errorf("top-level uptime %v", m["uptime"])
	}
	for _, k := range []string{"sys_stats", "general_temperature", "temperatures"} {
		if _, has := m[k]; has {
			t.Errorf("%s must not be sent: nothing was observed for it", k)
		}
	}
	// memory alone: no cpu key and no uptime key appear from nowhere
	mem := 40.0
	s.SetTelemetry(&Telemetry{System: &SystemObs{MemPct: &mem}})
	m = nil
	json.Unmarshal(s.BuildPayload(testClock), &m)
	if ss, _ := m["system-stats"].(map[string]any); len(ss) != 1 || ss["mem"] != "40.0" {
		t.Errorf("memory alone: %v", m["system-stats"])
	}
}

func TestSanitizeHostname(t *testing.T) {
	for in, want := range map[string]string{
		"core-sw-01":            "core-sw-01",
		"Living Room AP":        "Living-Room-AP",
		" ap!! ":                "ap",
		"":                      "",
		"---":                   "",
		"a_b.c":                 "a_b.c",
		strings.Repeat("x", 80): strings.Repeat("x", 63),
	} {
		if got := SanitizeHostname(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestEncodeNotifCarriesTheEventAndNotTheTables(t *testing.T) {
	s := NewSession(Descriptor{MAC: "aa:bb:cc:00:00:01", Model: "UAPA697", Type: "uap"}, "http://127.0.0.1:1/inform", time.Unix(0, 0))
	enc, err := s.EncodeNotif(time.Unix(10, 0), map[string]any{"event_string": "EVT_AP_QuickScanEvent", "channel": 36})
	if err != nil || len(enc) == 0 {
		t.Fatalf("%v", err)
	}
	dec, err := Decode(enc, s.AuthKey())
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(dec.Payload, &m); err != nil {
		t.Fatal(err)
	}
	if m["inform_as_notif"] != true || m["inform_url"] != "http://127.0.0.1:1/inform" || m["notif_payload"] == nil {
		t.Fatalf("%v", m)
	}
}

func TestSwitchInformCarriesTheRealPoEBudget(t *testing.T) {
	s := NewSession(Descriptor{MAC: "aa:bb:cc:00:00:02", Model: "USWF001", Type: "usw"}, "http://127.0.0.1:1/inform", time.Unix(0, 0))
	w := 370.0
	s.SetTelemetry(&Telemetry{TotalMaxPower: &w})
	var m map[string]any
	if err := json.Unmarshal(s.BuildPayload(time.Unix(5, 0)), &m); err != nil {
		t.Fatal(err)
	}
	if m["total_max_power"] != 370.0 {
		t.Fatalf("total_max_power %v", m["total_max_power"])
	}
}

// Issue #2: an observed address replaces the descriptor's, before and after adoption.
func TestTelemetryIPReplacesTheDescriptorIP(t *testing.T) {
	s := NewSession(Descriptor{MAC: "02:00:00:00:00:02", Model: "UAPA697", Type: "uap", IP: "10.0.0.3", Version: "1.0.0"}, "http://x/inform", time.Unix(100, 0))
	ip := func() any {
		var m map[string]any
		if err := json.Unmarshal(s.BuildPayload(time.Unix(200, 0)), &m); err != nil {
			t.Fatal(err)
		}
		return m["ip"]
	}
	for _, c := range []struct{ tel, want string }{{"", "10.0.0.3"}, {"not an address", "10.0.0.3"}, {"fe80::1", "10.0.0.3"}, {"10.0.0.77", "10.0.0.77"}} {
		s.SetTelemetry(&Telemetry{IP: c.tel})
		if got := ip(); got != c.want {
			t.Errorf("telemetry ip %q: payload ip %v, want %s", c.tel, got, c.want)
		}
	}
}
