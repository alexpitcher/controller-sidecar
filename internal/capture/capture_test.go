package capture

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Real-looking values are assembled at runtime: the repository's own scanner
// scans this file too.
func vendorMAC() string { return "5c" + ":5b:35:" + "82:98:f2" }
func bareMAC() string   { return "5c5b35" + "8298f2" }

func san() *Sanitizer { return NewSanitizerWithSalt([]byte("test-salt-0123456789abcdef012345")) }

func TestPayloadPseudonymizesIdentifiersAndDropsCredentials(t *testing.T) {
	in := `{"mac":"` + vendorMAC() + `","serial":"SN1234567","hostname":"core-sw","ip":"192.168.1.5",` +
		`"inform_url":"http://192.168.1.9:8080/inform","x_authkey":"` + strings.Repeat("ab", 16) + `",` +
		`"vap_table":[{"essid":"HomeWiFi","bssid":"` + vendorMAC() + `","sta_table":[{"mac":"da:db:fc:12:34:56","rssi":-39}]}],` +
		`"port_table":[{"port_idx":1,"up":true,"speed":10000,"rx_bytes":123}],"version":"7.5.2.16967"}`
	out, err := san().Payload([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, leak := range []string{vendorMAC(), "SN1234567", "core-sw", "192.168.1.5", "192.168.1.9", "HomeWiFi", strings.Repeat("ab", 16), "da:db:fc"} {
		if strings.Contains(s, leak) {
			t.Fatalf("payload leaks %q: %s", leak, s)
		}
	}
	var m map[string]any
	json.Unmarshal(out, &m)
	// structure and numbers are the evidence and must survive
	pt := m["port_table"].([]any)[0].(map[string]any)
	if pt["port_idx"] != float64(1) || pt["up"] != true || pt["speed"] != float64(10000) || pt["rx_bytes"] != float64(123) {
		t.Errorf("observed values must survive: %v", pt)
	}
	if m["version"] != "7.5.2.16967" {
		t.Errorf("a version string is not an IP address and must be kept: %v", m["version"])
	}
	if m["x_authkey"] != "<dropped>" {
		t.Errorf("credentials are dropped: %v", m["x_authkey"])
	}
	if !strings.HasPrefix(m["mac"].(string), "02:") {
		t.Errorf("MAC pseudonyms are locally administered: %v", m["mac"])
	}
	if !strings.HasPrefix(m["inform_url"].(string), "http://10.254.") {
		t.Errorf("addresses inside URLs are pseudonymized: %v", m["inform_url"])
	}
}

func TestPseudonymsAreStableWithinACaptureAndDifferAcrossValues(t *testing.T) {
	s := san()
	a, _ := s.Payload([]byte(`{"a":"` + vendorMAC() + `","b":"` + vendorMAC() + `","c":"da:db:fc:12:34:56"}`))
	var m map[string]string
	json.Unmarshal(a, &m)
	if m["a"] != m["b"] {
		t.Error("the same MAC must map to the same pseudonym (relationships survive)")
	}
	if m["a"] == m["c"] {
		t.Error("different MACs must map to different pseudonyms")
	}
	// a different salt (another capture) gives different pseudonyms: nothing links captures
	other, _ := NewSanitizerWithSalt([]byte("another-salt-0123456789abcdef012")).Payload([]byte(`{"a":"` + vendorMAC() + `"}`))
	var o map[string]string
	json.Unmarshal(other, &o)
	if o["a"] == m["a"] {
		t.Error("pseudonyms must not be linkable across captures")
	}
	r1, _ := NewSanitizer()
	r2, _ := NewSanitizer()
	if string(r1.salt) == string(r2.salt) {
		t.Error("random salts must differ")
	}
}

func TestReplyKeepsShapeNotContent(t *testing.T) {
	in := `{"_type":"setparam","interval":10,"cfgversion":"abc123","server_time_in_utc":"2026-11-13T12:00:00Z",` +
		`"mgmt_cfg":"cfgversion=abc123\nauthkey=` + strings.Repeat("cd", 16) + `\nuse_aes_gcm=true\nled_enabled=true\nstat_url=http://10.0.0.5:8080/x",` +
		`"wlan_table":[{"ssid":"HomeWiFi","x_passphrase":"hunter2-passphrase","vlan":30},{"ssid":"Guest"},{"ssid":"IoT"},{"ssid":"Four"}],` +
		`"cmd":"set-adopt","key":"` + strings.Repeat("ef", 16) + `","uri":"http://10.0.0.5:8080/inform"}`
	out, err := san().Reply([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, leak := range []string{"HomeWiFi", "Guest", "hunter2", strings.Repeat("cd", 16), strings.Repeat("ef", 16), "10.0.0.5", "2026-11-13T12"} {
		if strings.Contains(s, leak) {
			t.Fatalf("reply leaks %q: %s", leak, s)
		}
	}
	var m map[string]any
	json.Unmarshal(out, &m)
	if m["_type"] != "setparam" || m["cmd"] != "set-adopt" || m["interval"] != float64(10) {
		t.Errorf("protocol vocabulary and numbers are kept: %v", m)
	}
	mg := m["mgmt_cfg"].([]any)
	joined := ""
	for _, x := range mg {
		joined += x.(string) + "|"
	}
	for _, want := range []string{"cfgversion=abc123", "use_aes_gcm=true", "authkey=<redacted>", "led_enabled=<redacted>", "stat_url=<redacted>"} {
		if !strings.Contains(joined, want) {
			t.Errorf("mgmt_cfg summary lacks %q: %s", want, joined)
		}
	}
	wt := m["wlan_table"].([]any)
	if len(wt) != maxShapeItems+1 || !strings.Contains(wt[maxShapeItems].(string), "+1 more") {
		t.Errorf("long arrays are cut with a count: %v", wt)
	}
	first := wt[0].(map[string]any)
	if first["ssid"] != "<string>" || first["x_passphrase"] != "<dropped>" || first["vlan"] != float64(30) {
		t.Errorf("shape of a nested record: %v", first)
	}
	if _, err := san().Reply([]byte("not json")); err == nil {
		t.Error("non-JSON must be an error, never passed through")
	}
}

func newRec(t *testing.T) (*Recorder, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "cap")
	r, err := NewRecorder(dir, san(), map[string]string{vendorMAC(): "switch"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r, dir
}

func TestRecorderWritesPrivateSanitizedJSONL(t *testing.T) {
	r, dir := newRec(t)
	r.Record(vendorMAC(), DirInform, []byte(`{"mac":"`+vendorMAC()+`","ip":"192.168.1.5","port_table":[{"port_idx":1}]}`))
	r.Record(vendorMAC(), DirReply, []byte(`{"_type":"cmd","cmd":"set-adopt","key":"`+strings.Repeat("ab", 16)+`"}`))
	r.Record(vendorMAC(), DirEvent, []byte("inform HTTP 404 from 192.168.1.9"))
	r.Close()

	fi, _ := os.Stat(r.Path())
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("capture file mode %v", fi.Mode().Perm())
	}
	if d, _ := os.Stat(dir); d.Mode().Perm() != 0o700 {
		t.Errorf("capture dir mode %v", d.Mode().Perm())
	}
	b, _ := os.ReadFile(r.Path())
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 3 {
		t.Fatalf("%d lines", len(lines))
	}
	for _, l := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("each line is JSON: %v", err)
		}
		if m["device"] != "switch" {
			t.Errorf("devices appear by role only: %v", m["device"])
		}
	}
	for _, leak := range []string{vendorMAC(), "192.168.1.5", "192.168.1.9", strings.Repeat("ab", 16)} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("capture leaks %q", leak)
		}
	}
	findings, n, err := Check(dir)
	if err != nil || n != 1 || len(findings) != 0 {
		t.Fatalf("a freshly written capture must pass the check: %v %d %v", findings, n, err)
	}
}

func TestRecorderSamplesInformsButKeepsEveryReply(t *testing.T) {
	r, _ := newRec(t)
	for i := 0; i < 100; i++ {
		r.Record(vendorMAC(), DirInform, []byte(`{"port_table":[]}`))
	}
	for i := 0; i < 10; i++ {
		r.Record(vendorMAC(), DirReply, []byte(`{"_type":"noop"}`))
	}
	r.Close()
	b, _ := os.ReadFile(r.Path())
	informs := strings.Count(string(b), `"dir":"device->controller"`)
	replies := strings.Count(string(b), `"dir":"controller->device"`)
	// first 20, then every 30th (30, 60, 90)
	if informs != 23 || replies != 10 {
		t.Fatalf("informs=%d replies=%d", informs, replies)
	}
}

func TestCheckCatchesWhatSanitizingMissed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cap")
	os.MkdirAll(dir, 0o700)
	bad := map[string]string{
		"a MAC address that is not a capture pseudonym": `{"x":"` + vendorMAC() + `"}`,
		"an IPv4 address outside the pseudonym range":   `{"x":"192.168.7.7"}`,
		"32 hex digits":                   `{"x":"` + strings.Repeat("0a", 16) + `"}`,
		"12 bare hex digits":              `{"x":"` + bareMAC() + `"}`,
		"a credential-looking assignment": `{"x":"password=hunter2hunter2"}`,
		"a private key block":             "-----BEGIN RSA " + "PRIVATE KEY-----",
	}
	i := 0
	for want, line := range bad {
		i++
		p := filepath.Join(dir, "capture-2026010"+string(rune('0'+i))+"T000000Z.jsonl")
		os.WriteFile(p, []byte(line+"\n"), 0o600)
		f, _, err := Check(dir)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, x := range f {
			if strings.Contains(x.What, strings.SplitN(want, " ", 3)[0]) || strings.Contains(x.What, want) {
				found = true
			}
			if strings.Contains(x.String(), vendorMAC()) || strings.Contains(x.String(), "192.168.7.7") {
				t.Fatalf("a finding must never repeat the matched value: %s", x)
			}
		}
		if !found {
			t.Errorf("%q not detected: %v", want, f)
		}
		os.Remove(p)
	}
	// pseudonyms are fine
	os.WriteFile(filepath.Join(dir, "capture-20260101T000000Z.jsonl"), []byte(`{"mac":"02:aa:bb:cc:dd:ee","ip":"10.254.3.4","v":"7.5.2.16967"}`+"\n"), 0o600)
	if f, _, _ := Check(dir); len(f) != 0 {
		t.Errorf("pseudonyms must pass: %v", f)
	}
	_ = regexp.MustCompile
}

func TestBareHexRulesApplyOnlyInsideStrings(t *testing.T) {
	// a 12-digit decimal COUNTER is a number, not a MAC
	dir := filepath.Join(t.TempDir(), "cap")
	os.MkdirAll(dir, 0o700)
	p := filepath.Join(dir, "capture-20260101T000000Z.jsonl")
	os.WriteFile(p, []byte(`{"rx_bytes":123456789012,"tx_bytes":987654321098}`+"\n"), 0o600)
	if f, _, _ := Check(dir); len(f) != 0 {
		t.Fatalf("decimal counters must not be flagged: %v", f)
	}
	os.WriteFile(p, []byte(`{"v":"`+bareMAC()+`"}`+"\n"), 0o600)
	if f, _, _ := Check(dir); len(f) != 1 {
		t.Fatalf("the same digits inside a string are flagged: %v", f)
	}
}

func TestSanitizerPseudonymizesBareHexMACsInStrings(t *testing.T) {
	out, _ := san().Payload([]byte(`{"ap_mac":"` + bareMAC() + `","note":"seen by ` + bareMAC() + `","rx_bytes":123456789012}`))
	s := string(out)
	if strings.Contains(s, bareMAC()) {
		t.Fatalf("a bare-hex MAC survived: %s", s)
	}
	if !strings.Contains(s, "123456789012") {
		t.Fatalf("a numeric counter must be untouched: %s", s)
	}
}

func TestReplyFullKeepsTheSchemaButNotTheSecrets(t *testing.T) {
	s := NewSanitizerWithSalt([]byte("salt"))
	reply := `{"_type":"setparam","interval":10,"port_overrides":[{"port_idx":5,"name":"Desk","poe_mode":"off","op_mode":"switch","portconf_id":"abc123"}],` +
		`"mgmt_cfg":"cfgversion=1a2b\nauthkey=` + "00112233445566778899aabbccddeeff" + `\nuse_aes_gcm=true\nled_enabled=true",` +
		`"x_passphrase":"hunter2hunter2","wlan":{"x_psk":"topsecret","essid":"HomeNet","bssid":"` + bareMAC()[:0] + `aa:bb:cc:dd:ee:ff"},"gateway":"192.168.1.1"}`
	out, err := s.ReplyFull([]byte(reply))
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	for _, keep := range []string{`"_type":"setparam"`, `"poe_mode":"off"`, `"op_mode":"switch"`, `"port_idx":5`, `"name":"Desk"`, "led_enabled=true", "cfgversion=1a2b", "use_aes_gcm=true"} {
		if !strings.Contains(text, keep) {
			t.Errorf("a full reply must keep %q:\n%s", keep, text)
		}
	}
	for _, gone := range []string{"00112233445566778899aabbccddeeff", "hunter2", "topsecret", "HomeNet", "aa:bb:cc:dd:ee:ff", "192.168.1.1"} {
		if strings.Contains(text, gone) {
			t.Errorf("%q must not survive:\n%s", gone, text)
		}
	}
	// and the shape-only mode still reduces it
	short, _ := s.Reply([]byte(reply))
	if strings.Contains(string(short), `"poe_mode":"off"`) {
		t.Error("shape mode must keep hiding values")
	}
}

// A change made late in a run must be recorded even though sampling would skip
// that inform; counters and clocks changing alone must not be.
func TestRecorderKeepsAnInformWhoseStateChanged(t *testing.T) {
	r, err := NewRecorder(filepath.Join(t.TempDir(), "cap"), san(), map[string]string{vendorMAC(): "switch"})
	if err != nil {
		t.Fatal(err)
	}
	inf := func(poe bool, rx int) []byte {
		b, _ := json.Marshal(map[string]any{"uptime": rx, "port_table": []any{map[string]any{"port_idx": 3, "poe_enable": poe, "rx_bytes": rx}}})
		return b
	}
	for i := 0; i < 100; i++ { // volatile-only changes: sampling decides (23 of 100)
		r.Record(vendorMAC(), DirInform, inf(true, i))
	}
	before := strings.Count(readFile(t, r.Path()), `"dir":"device->controller"`)
	r.Record(vendorMAC(), DirInform, inf(false, 101)) // PoE switched off, inform #101 (not sampled)
	r.Record(vendorMAC(), DirInform, inf(false, 102)) // same state again, counters only
	r.Close()
	text := readFile(t, r.Path())
	after := strings.Count(text, `"dir":"device->controller"`)
	if after != before+1 || !strings.Contains(text, `"poe_enable":false`) {
		t.Fatalf("the state change must be recorded exactly once: before=%d after=%d", before, after)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Review finding (an external review): a full reply carrying a domain, an IPv6 address
// and an arbitrary label must not pass on a green check alone.
func TestFullReplyRedactsDomainsAndIPv6AndTheCheckAgrees(t *testing.T) {
	s := NewSanitizerWithSalt([]byte("salt"))
	reply := `{"_type":"setstate","domain":"private.example.internal","ipv6_dns":"2001:db8::1","note":"see fe80::1%eth0 and host.corp.lan","time":"12:30:45","fw":"firmware.bin","version":"7.2.3-rc1"}`
	out, err := s.ReplyFull([]byte(reply))
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	for _, gone := range []string{"private.example.internal", "2001:db8::1", "fe80::1", "host.corp.lan", "corp.lan"} {
		if strings.Contains(text, gone) {
			t.Errorf("%q survived: %s", gone, text)
		}
	}
	for _, keep := range []string{"12:30:45", "firmware.bin", "7.2.3-rc1", ".invalid", "2001:db8:ffff::"} {
		if !strings.Contains(text, keep) {
			t.Errorf("%q should be kept or pseudonymized as %q: %s", keep, keep, text)
		}
	}
	// the check flags the unsanitized forms
	dir := filepath.Join(t.TempDir(), "cap")
	os.MkdirAll(dir, 0o700)
	p := filepath.Join(dir, "capture-20260101T000000Z.jsonl")
	for name, line := range map[string]string{
		"ipv6":   `{"v":"2001:db8::1"}`,
		"domain": `{"v":"private.example.internal"}`,
	} {
		os.WriteFile(p, []byte(line+"\n"), 0o600)
		if f, _, _ := Check(dir); len(f) != 1 {
			t.Errorf("%s must be flagged by the check: %v", name, f)
		}
	}
	// pseudonyms pass
	os.WriteFile(p, []byte(string(out)), 0o600)
	if f, _, _ := Check(dir); len(f) != 0 {
		t.Errorf("sanitized output must pass: %v", f)
	}
}

func TestFullReplyCaptureIsLocalOnlyUntilReviewed(t *testing.T) {
	r, err := NewRecorder(filepath.Join(t.TempDir(), "cap"), san(), map[string]string{vendorMAC(): "switch"})
	if err != nil {
		t.Fatal(err)
	}
	r.FullReplies = true
	r.Record(vendorMAC(), DirReply, []byte(`{"_type":"setstate","port_overrides":[{"port_idx":5,"name":"Desk"}]}`))
	r.Close()
	dir := filepath.Dir(r.Path())
	f, _, _ := Check(dir)
	if len(f) != 1 || !strings.Contains(f[0].What, "LOCAL ONLY") {
		t.Fatalf("a full-reply capture must be reported as local only: %v", f)
	}
	if f, _, _ := CheckWith(dir, Options{AllowFull: true}); len(f) != 0 {
		t.Fatalf("after review it passes the pattern checks: %v", f)
	}
}

// Review finding (an external review): a change only in radio statistics is state and
// must be recorded even at an unsampled inform; counters alone must not be.
func TestRecorderKeepsRadioStatChangesButNotCounters(t *testing.T) {
	r, err := NewRecorder(filepath.Join(t.TempDir(), "cap"), san(), map[string]string{vendorMAC(): "ap"})
	if err != nil {
		t.Fatal(err)
	}
	inf := func(numSta int, rx int) []byte {
		b, _ := json.Marshal(map[string]any{
			"radio_table":       []any{map[string]any{"name": "wifi0", "channel": 36}},
			"radio_table_stats": []any{map[string]any{"name": "wifi0", "num_sta": numSta, "cu_total": 10, "noise": -95}},
			"port_table":        []any{map[string]any{"port_idx": 1, "rx_bytes": rx}},
			"uptime":            rx,
		})
		return b
	}
	for i := 0; i < 100; i++ {
		r.Record(vendorMAC(), DirInform, inf(3, i))
	}
	before := strings.Count(readFile(t, r.Path()), `"dir":"device->controller"`)
	r.Record(vendorMAC(), DirInform, inf(3, 1000)) // counters only: not recorded
	mid := strings.Count(readFile(t, r.Path()), `"dir":"device->controller"`)
	r.Record(vendorMAC(), DirInform, inf(7, 1001)) // a station joined
	r.Close()
	after := strings.Count(readFile(t, r.Path()), `"dir":"device->controller"`)
	if mid != before || after != before+1 || !strings.Contains(readFile(t, r.Path()), `"num_sta":7`) {
		t.Fatalf("before=%d mid=%d after=%d", before, mid, after)
	}
}

// the read-only commission: a real controller's system_cfg is multiline key=value text. Keys
// are the schema and must survive, credentials and key-shaped hex must not,
// and capture-check must not mistake dotted keys for host names.
func TestSystemCfgKeepsKeysAndRedactsSecrets(t *testing.T) {
	s := NewSanitizerWithSalt([]byte("salt"))
	cfg := "# unifi\nswitch.port.5.name=Desk\nswitch.port.2.poe.mode=off\nwireless.1.ssid=HomeNet\nwireless.1.name=wlan0\n" +
		"users.1.password=$6$abcdef\nmgmt.device_key=" + strings.Repeat("ab", 16) + "\nmgmt_url=https://printer.corp.lan:8443/manage\nswitch.routing_enabled=false\n# site label private\n"
	reply, _ := json.Marshal(map[string]any{"_type": "setparam", "cfgversion": "1", "system_cfg": cfg, "mgmt_cfg": "cfgversion=1\nauthkey=" + strings.Repeat("cd", 16)})
	out, err := s.ReplyFull(reply)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	for _, keep := range []string{"switch.port.5.name=Desk", "switch.port.2.poe.mode=off", "wireless.1.name=wlan0", "switch.routing_enabled=false", "# unifi", "cfgversion=1"} {
		if !strings.Contains(text, keep) {
			t.Errorf("a schema line must survive: %q\n%s", keep, text)
		}
	}
	for _, gone := range []string{"HomeNet", "$6$abcdef", strings.Repeat("ab", 16), strings.Repeat("cd", 16), "printer.corp.lan", "site label private"} {
		if strings.Contains(text, gone) {
			t.Errorf("%q must not survive\n%s", gone, text)
		}
	}
	// the sanitized capture passes the check (dotted keys are not host names)
	dir := filepath.Join(t.TempDir(), "cap")
	os.MkdirAll(dir, 0o700)
	line := `{"t_ms":1,"device":"switch","dir":"controller->device","local_only":true,"body":` + text
	os.WriteFile(filepath.Join(dir, "capture-20260101T000000Z.jsonl"), []byte(strings.TrimSpace(line)+"}\n"), 0o600)
	if f, _, _ := CheckWith(dir, Options{AllowFull: true}); len(f) != 0 {
		t.Fatalf("a sanitized config text must pass: %v", f)
	}
	// but a raw host name in a VALUE is still caught
	os.WriteFile(filepath.Join(dir, "capture-20260101T000000Z.jsonl"), []byte(`{"body":{"system_cfg":["mgmt_url=https://printer.corp.lan/x"]}}`+"\n"), 0o600)
	if f, _, _ := CheckWith(dir, Options{AllowFull: true}); len(f) == 0 {
		t.Fatal("a real host name in a value must be flagged")
	}
}

// Client insight carries real MACs and neighbour names; a capture of it must
// not.
func TestPayloadSanitizerPseudonymizesMACTablesAndLLDPNames(t *testing.T) {
	s := NewSanitizerWithSalt([]byte("salt"))
	payload := `{"port_table":[{"port_idx":1,"mac_table":[{"mac":"` + vendorMAC() + `","vlan":10}]}],"lldp_table":[{"chassis_id":"` + vendorMAC() + `","chassis_name":"Dave's Switch","port_desc":"office desk","local_port_idx":1}]}`
	out, err := s.Payload([]byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	for _, leak := range []string{vendorMAC(), "Dave's Switch", "office desk"} {
		if strings.Contains(text, leak) {
			t.Errorf("%q survived: %s", leak, text)
		}
	}
	if !strings.Contains(text, `"vlan":10`) || !strings.Contains(text, `"local_port_idx":1`) {
		t.Errorf("structure must survive: %s", text)
	}
}
