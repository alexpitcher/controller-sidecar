package config

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func exampleBytes(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestExampleConfigIsValid(t *testing.T) {
	if _, err := Parse([]byte(exampleBytes(t))); err != nil {
		t.Fatalf("shipped example must validate: %v", err)
	}
}

func TestUnsafeSettingsRejected(t *testing.T) {
	cases := []struct{ name, from, to, wantErr string }{
		{"read_only off", "read_only: true", "read_only: false", "read_only"},
		{"production allowed", "production_controller_allowed: false", "production_controller_allowed: true", "production_controller_allowed"},
		{"discovery on", "discovery: false", "discovery: true", "discovery"},
		{"aoscx mutations", "allow_http_mutations: false", "allow_http_mutations: true", "allow_http_mutations"},
		{"bad mode", "mode: research", "mode: yolo", "mode"},
		{"ecs persona", "unifi_model: \"auto\"", "unifi_model: \"ECS-24S-PoE\"", "D-006"},
		{"redaction off", "redact_sensitive_log_fields: true", "redact_sensitive_log_fields: false", "redact"},
		{"no 429 backoff", "backoff_on_429: true", "backoff_on_429: false", "429"},
		{"poll too fast", "aoscx_seconds: 30", "aoscx_seconds: 1", "floor"},
		{"inform creds", "http://unifi-test", "http://admin:pw@unifi-test", "inform_url"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := exampleBytes(t)
			if !strings.Contains(src, tc.from) {
				t.Fatalf("test fixture drifted: %q not in example", tc.from)
			}
			_, err := Parse([]byte(strings.Replace(src, tc.from, tc.to, 1)))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestEnabledSourceRules(t *testing.T) {
	src := exampleBytes(t)
	// enabled aoscx with plaintext http and an inline-looking secret
	bad := strings.Replace(src, "enabled: false\n    base_url: \"https://cx-test.example.invalid\"", "enabled: true\n    base_url: \"http://cx-test.example.invalid\"", 1)
	bad = strings.Replace(bad, "file:/run/secrets/aoscx-password", "hunter2", 1)
	_, err := Parse([]byte(bad))
	if err == nil || !strings.Contains(err.Error(), "https") || !strings.Contains(err.Error(), "credential_ref") {
		t.Fatalf("want https and credential_ref errors, got %v", err)
	}
	// mist enabled with the placeholder site id
	mist := strings.Replace(src, "enabled: false\n    base_url: \"https://api.mist.com\"", "enabled: true\n    base_url: \"https://api.mist.com\"", 1)
	if _, err := Parse([]byte(mist)); err == nil || !strings.Contains(err.Error(), "site_id") {
		t.Fatalf("want site_id error, got %v", err)
	}
}

func TestUnknownKeyRejected(t *testing.T) {
	_, err := Parse([]byte(exampleBytes(t) + "\nallow_writes: true\n"))
	if err == nil {
		t.Fatal("unknown key must be rejected")
	}
}

func enable(t *testing.T, src, which string) string {
	t.Helper()
	i := strings.Index(src, "  "+which+":\n    enabled: false")
	if i < 0 {
		t.Fatalf("no disabled %s block", which)
	}
	return src[:i] + strings.Replace(src[i:], "enabled: false", "enabled: true", 1)
}

func TestEnabledAOSCXRules(t *testing.T) {
	good := enable(t, exampleBytes(t), "aoscx")
	if _, err := Parse([]byte(good)); err != nil {
		t.Fatalf("a fully specified aoscx source must validate: %v", err)
	}
	for name, tc := range map[string]struct{ from, to, want string }{
		"no session ack": {"session_login: true", "session_login: false", "session_login"},
		"no username":    {`username: "REPLACE_WITH_READ_ONLY_USER"`, `username: ""`, "username"},
		"discover":       {`api_version: "v10.18"`, `api_version: "discover"`, "api_version"},
		"bare version":   {`api_version: "v10.18"`, `api_version: "10.18"`, "api_version"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(good, tc.from) {
				t.Fatalf("fixture drift: %q", tc.from)
			}
			_, err := Parse([]byte(strings.Replace(good, tc.from, tc.to, 1)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestEnabledMistRules(t *testing.T) {
	good := enable(t, exampleBytes(t), "mist")
	good = strings.Replace(good, "REPLACE_WITH_SITE_UUID", "96c348a9-d6d7-4732-b4f5-23350a2843cd", 1)
	good = strings.Replace(good, "REPLACE_WITH_AP47_MAC", "5c5b35d0077b", 1)
	if _, err := Parse([]byte(good)); err != nil {
		t.Fatalf("a fully specified mist source must validate: %v", err)
	}
	for name, tc := range map[string]struct{ from, to, want string }{
		"placeholder ap mac": {"5c5b35d0077b", "REPLACE_WITH_AP47_MAC", "ap_mac"},
		"bad ap mac":         {"5c5b35d0077b", "not-a-mac", "ap_mac"},
		"foreign host":       {`base_url: "https://api.mist.com"`, `base_url: "https://api.mist.com.evil.example"`, "official Mist API host"},
		"other host":         {`base_url: "https://api.mist.com"`, `base_url: "https://example.invalid"`, "official Mist API host"},
		"plain http":         {`base_url: "https://api.mist.com"`, `base_url: "http://api.mist.com"`, "https"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(strings.Replace(good, tc.from, tc.to, 1)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
	if !MistHostAllowed("API.EU.MIST.COM") || MistHostAllowed("mist.com") {
		t.Error("host allowlist wrong")
	}
}

func TestUplinkPortsValidation(t *testing.T) {
	src := exampleBytes(t)
	if !strings.Contains(src, `uplink_ports: ["1/1/25"]`) {
		t.Fatal("example must show the site-specific uplink setting")
	}
	for _, bad := range []string{`["1/25"]`, `["1/1/x"]`, `["1/1/25; rm"]`, `["Trk1"]`, `["Gigabit Ethernet1/0/25"]`, `["Ethernet"]`, `[""]`} {
		_, err := Parse([]byte(strings.Replace(src, `uplink_ports: ["1/1/25"]`, "uplink_ports: "+bad, 1)))
		if err == nil || !strings.Contains(err.Error(), "uplink_ports") {
			t.Errorf("%s must be rejected: %v", bad, err)
		}
	}
	if _, err := Parse([]byte(strings.Replace(src, `uplink_ports: ["1/1/25"]`, `uplink_ports: ["1/1/25", "1/1/26"]`, 1))); err != nil {
		t.Errorf("several uplinks are valid: %v", err)
	}
	if _, err := Parse([]byte(strings.Replace(src, `uplink_ports: ["1/1/25"]`, `uplink_ports: ["25", "A1"]`, 1))); err != nil {
		t.Errorf("the plain port names of an ArubaOS-Switch are valid: %v", err)
	}
	if _, err := Parse([]byte(strings.Replace(src, `uplink_ports: ["1/1/25"]`, `uplink_ports: ["GigabitEthernet1/0/25"]`, 1))); err != nil {
		t.Errorf("another vendor's port name is valid: %v", err)
	}
}

func TestPinnedCertRules(t *testing.T) {
	good := enable(t, exampleBytes(t), "aoscx")
	pin := strings.Repeat("ab", 32)
	withPin := strings.Replace(good, `ca_file: "/run/secrets/aoscx-ca.pem"`, `pinned_cert_sha256: "`+pin+`"`, 1)
	if withPin == good {
		t.Fatal("fixture drift: ca_file line")
	}
	if _, err := Parse([]byte(withPin)); err != nil {
		t.Fatalf("a pinned fingerprint without ca_file must validate: %v", err)
	}
	colon := strings.Replace(withPin, pin, strings.ToUpper(pin[:2]+":"+pin[2:4]+":"+pin[4:]), 1)
	if _, err := Parse([]byte(colon)); err != nil {
		t.Fatalf("colon-separated upper-case fingerprint must validate: %v", err)
	}
	for name, cfg := range map[string]string{
		"with ca_file": strings.Replace(good, `ca_file:`, `pinned_cert_sha256: "`+pin+`"
    ca_file:`, 1),
		"short":    strings.Replace(withPin, pin, pin[:60], 1),
		"not hex":  strings.Replace(withPin, pin, strings.Repeat("zz", 32), 1),
		"sha1 len": strings.Replace(withPin, pin, strings.Repeat("ab", 20), 1),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(cfg))
			if err == nil || !strings.Contains(err.Error(), "pinned_cert_sha256") {
				t.Fatalf("want a pinned_cert_sha256 error, got %v", err)
			}
		})
	}
}

func TestAutoPersonaIsAccepted(t *testing.T) {
	for _, v := range []string{"", "auto"} {
		if !IsAuto(v) {
			t.Fatal(v)
		}
	}
	if IsAuto("E7") {
		t.Fatal("a named persona is not auto")
	}
}

func TestModeProductionStaysNarrow(t *testing.T) {
	b, err := os.ReadFile("../../config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	base := strings.Replace(string(b), "mode: research", "mode: production", 1)
	c, err := Parse([]byte(base))
	if err != nil || !c.Production() {
		t.Fatalf("%v", err)
	}
	if _, err := Parse([]byte(strings.Replace(string(b), "mode: research", "mode: yolo", 1))); err == nil {
		t.Fatal("an unknown mode must be refused")
	}
	wide := strings.Replace(base, "lab_owned:", "lab_owned:\n  cx_serial: \"SG0000000\"", 1)
	if wide != base {
		if _, err := Parse([]byte(wide)); err == nil {
			t.Fatal("production must refuse the wide lab-owned scope")
		}
	}
}

func TestControllerAPISettings(t *testing.T) {
	src := exampleBytes(t)
	prod := strings.Replace(src, "mode: research", "mode: production", 1)
	_ = prod
	base := strings.Replace(src, "  production_hosts: []", "  api_url: \"https://192.0.2.1\"\n  api_key_ref: \"file:/tmp/k\"\n  production_hosts: []", 1)
	if _, err := Parse([]byte(base)); err == nil || !strings.Contains(err.Error(), "only used in mode production") {
		t.Fatalf("api_url outside production must be refused, got %v", err)
	}
	if _, err := Parse([]byte(strings.Replace(src, "  production_hosts: []", "  api_key_ref: \"file:/tmp/k\"\n  production_hosts: []", 1))); err == nil || !strings.Contains(err.Error(), "without controller.api_url") {
		t.Fatalf("a key without a URL must be refused, got %v", err)
	}
	for name, extra := range map[string]string{
		"http":       "  api_url: \"http://192.0.2.1\"\n  api_key_ref: \"file:/tmp/k\"\n",
		"no key":     "  api_url: \"https://192.0.2.1\"\n",
		"bad pin":    "  api_url: \"https://192.0.2.1\"\n  api_key_ref: \"file:/tmp/k\"\n  api_pinned_cert_sha256: \"abc\"\n",
		"creds":      "  api_url: \"https://u:p@192.0.2.1\"\n  api_key_ref: \"file:/tmp/k\"\n",
		"pin and ca": "  api_url: \"https://192.0.2.1\"\n  api_key_ref: \"file:/tmp/k\"\n  api_pinned_cert_sha256: \"" + strings.Repeat("ab", 32) + "\"\n  api_ca_file: \"/x\"\n",
	} {
		if _, err := Parse([]byte(strings.Replace(src, "  production_hosts: []", extra+"  production_hosts: []", 1))); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestTakeoverSSIDsRules(t *testing.T) {
	src := exampleBytes(t)
	add := strings.Replace(src, "    real_vendor: \"juniper-mist\"", "    takeover_ssids: [\"Home\"]\n    real_vendor: \"juniper-mist\"", 1)
	if add == src {
		t.Skip("example has no ap persona anchor")
	}
	if _, err := Parse([]byte(add)); err == nil || !strings.Contains(err.Error(), "only used in mode production") {
		t.Fatalf("takeover outside production must be refused, got %v", err)
	}
}

// withDevices swaps the example's fixed source slots for a sources.devices list.
func withDevices(t *testing.T, devices string) string {
	t.Helper()
	src := exampleBytes(t)
	a, b := strings.Index(src, "sources:\n"), strings.Index(src, "polling:\n")
	if a < 0 || b < a {
		t.Fatal("example layout drifted")
	}
	return src[:a] + "sources:\n  devices:\n" + devices + src[b:]
}

const devSwitch = `    - type: aoscx
      enabled: true
      base_url: "https://192.0.2.10"
      api_version: "v10.17"
      username: "monitor"
      credential_ref: "file:/run/secrets/aoscx-password"
      pinned_cert_sha256: "` + "abababababababababababababababababababababababababababababababab" + `"
      session_login: true
`
const devAP = `    - type: mist-ap
      enabled: true
      base_url: "https://api.mist.com"
      site_id: "96c348a9-d6d7-4732-b4f5-23350a2843cd"
      ap_mac: "5c5b35d0077b"
      credential_ref: "file:/run/secrets/mist-token"
`

func TestSourcesDevicesListMapsOntoTheSlots(t *testing.T) {
	c, err := Parse([]byte(withDevices(t, devSwitch+devAP)))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Sources.AOSCX.Enabled || c.Sources.AOSCX.APIVersion != "v10.17" || c.Sources.AOSCX.Username != "monitor" {
		t.Fatalf("%+v", c.Sources.AOSCX)
	}
	if !c.Sources.Mist.Enabled || c.Sources.Mist.APMAC != "5c5b35d0077b" || c.Sources.Mist.SiteID == "" {
		t.Fatalf("%+v", c.Sources.Mist)
	}
}

func TestSourcesDevicesRules(t *testing.T) {
	mistSwitch := strings.Replace(strings.Replace(devAP, "mist-ap", "mist-switch", 1), "ap_mac", "switch_mac", 1)
	for name, tc := range map[string]struct{ dev, want string }{
		"malformed type":         {strings.Replace(devSwitch, "type: aoscx", "type: Arista_X", 1), "registered connector"},
		"settings on a built-in": {strings.Replace(devSwitch, "type: aoscx", "type: aoscx\n      settings: {k: v}", 1), "settings are for"},
		"second of a type":       {devSwitch + devSwitch, "second"},
		"mist differs":           {devAP + strings.Replace(mistSwitch, "api.mist.com", "api.eu.mist.com", 1), "share base_url"},
		"bad inner setting":      {strings.Replace(devSwitch, `api_version: "v10.17"`, `api_version: "discover"`, 1), "api_version"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(withDevices(t, tc.dev)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
	// ap and switch through one Mist connection merge onto one slot
	c, err := Parse([]byte(withDevices(t, devAP+mistSwitch)))
	if err != nil || c.Sources.Mist.APMAC == "" || c.Sources.Mist.SwitchMAC == "" {
		t.Fatalf("%v %+v", err, c.Sources.Mist)
	}
	// the two forms cannot be mixed
	mixed := strings.Replace(withDevices(t, devSwitch), "  devices:\n", "  mist:\n    enabled: false\n    base_url: \"https://api.mist.com\"\n  devices:\n", 1)
	if _, err := Parse([]byte(mixed)); err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("%v", err)
	}
}

func TestOtherConnectorTypesKeepTheirSettings(t *testing.T) {
	dev := `
    - type: arista
      enabled: true
      base_url: "https://sw.example.net"
      credential_ref: "file:/run/secrets/x"
      settings:
        eapi_port: "443"
`
	c, err := Parse([]byte(withDevices(t, dev+devAP)))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Sources.Other) != 1 || c.Sources.Other[0].Type != "arista" || c.Sources.Other[0].Settings["eapi_port"] != "443" || c.Sources.Other[0].BaseURL == "" {
		t.Fatalf("%+v", c.Sources.Other)
	}
	if c.Sources.AOSCX.Enabled || !c.Sources.Mist.Enabled {
		t.Fatalf("a device of another type must not fill the built-in slots: %+v", c.Sources)
	}
}

// D-126: a persona uses the real device's MAC only when the operator says so.
func TestPersonaIdentityRules(t *testing.T) {
	base := strings.Replace(exampleBytes(t), "mode: research", "mode: lab", 1)
	with := func(sw, ap string) string {
		c := strings.Replace(base, "    unifi_model: \"auto\"   # chosen from the switch", sw+"    unifi_model: \"auto\"   # chosen from the switch", 1)
		return strings.Replace(c, "    unifi_model: \"auto\"   # chosen from the AP", ap+"    unifi_model: \"auto\"   # chosen from the AP", 1)
	}
	cfg, err := Parse([]byte(base))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.SwitchDeviceMAC(); ok {
		t.Error("the default identity must be virtual")
	}
	if _, ok := cfg.APDeviceMAC(); ok {
		t.Error("the default identity must be virtual")
	}
	cfg, err = Parse([]byte(with("    identity: device\n    device_mac: \"00-11-22-33-44-55\"\n", "    identity: device\n    device_mac: \"00:1b:44:11:3a:b7\"\n")))
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := cfg.SwitchDeviceMAC(); !ok || m != "00:11:22:33:44:55" {
		t.Errorf("switch: %q %v", m, ok)
	}
	if m, ok := cfg.APDeviceMAC(); !ok || m != "00:1b:44:11:3a:b7" {
		t.Errorf("ap: %q %v", m, ok)
	}
	for name, tc := range map[string]struct{ sw, ap, want string }{
		"unknown mode":         {"    identity: real\n", "", "\"virtual\" or \"device\""},
		"device without a MAC": {"    identity: device\n", "", "needs the real device's MAC"},
		"MAC without device":   {"    device_mac: \"00:11:22:33:44:55\"\n", "", "does nothing without"},
		"group address":        {"    identity: device\n    device_mac: \"01:00:5e:00:00:01\"\n", "", "unicast"},
		"not a MAC":            {"", "    identity: device\n    device_mac: \"nope\"\n", "must be a MAC address"},
		"same MAC twice":       {"    identity: device\n    device_mac: \"00:11:22:33:44:55\"\n", "    identity: device\n    device_mac: \"00:11:22:33:44:55\"\n", "same device MAC"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(with(tc.sw, tc.ap)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

// A registered connector's entry may set its own poll interval; the built-in
// types keep polling.*, and the floor is enforced when the config is read.
func TestDevicePollSeconds(t *testing.T) {
	dev := func(extra string) string {
		return "\n    - type: arista\n      enabled: true\n      base_url: \"https://sw.example.net\"\n      credential_ref: \"file:/run/secrets/x\"\n" + extra
	}
	c, err := Parse([]byte(withDevices(t, dev("      poll_seconds: 20\n")+devAP)))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Sources.PollSeconds("arista", 60); got != 20 {
		t.Errorf("poll interval %d, want the entry's 20", got)
	}
	if got := c.Sources.PollSeconds("other", 60); got != 60 {
		t.Errorf("another type got %d, want the fallback", got)
	}
	if c, err = Parse([]byte(withDevices(t, dev("")+devAP))); err != nil || c.Sources.PollSeconds("arista", 60) != 60 {
		t.Errorf("unset must fall back: %v", err)
	}
	for name, tc := range map[string]struct{ dev, want string }{
		"below the floor": {dev(fmt.Sprintf("      poll_seconds: %d\n", MinDevicePollSeconds-1)) + devAP, "below floor"},
		"negative":        {dev("      poll_seconds: -5\n") + devAP, "below floor"},
		"on a built-in":   {strings.Replace(devSwitch, "type: aoscx", "type: aoscx\n      poll_seconds: 30", 1), "polling.*"},
	} {
		if _, err := Parse([]byte(withDevices(t, tc.dev))); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want %q, got %v", name, tc.want, err)
		}
	}
}

func TestHypervisorPersonas(t *testing.T) {
	validLab := exampleBytes(t)
	with := func(block string) string {
		if !strings.Contains(validLab, "\npersonas:\n") {
			t.Fatal("the test config has no personas block")
		}
		return strings.Replace(validLab, "\npersonas:\n", "\npersonas:\n  hypervisors:\n"+block, 1)
	}
	c, err := Parse([]byte(with("    - {name: \"pve1\", switch_port: \"1/1/7\"}\n    - {name: \"pve 2\", switch_port: \"lag1\", unifi_model: \"USMINI\"}\n")))
	if err != nil {
		t.Fatal(err)
	}
	if h := c.Personas.Hypervisors; len(h) != 2 || h[0].Model() != DefaultHypervisorModel || h[1].Model() != "USMINI" {
		t.Fatalf("%+v", c.Personas.Hypervisors)
	}
	if c, err := Parse([]byte(with("    - {name: \"pve1\", upstream_mac: \"02:00:00:00:00:0f\", upstream_port: 4, guest_macs: [\"02:00:00:00:00:01\"], host_mac: \"02:00:00:00:00:02\"}\n    - {name: \"pve2\", switch_port: \"1/1/7\"}\n"))); err != nil || !c.Personas.Hypervisors[0].BelowUpstream() || c.Personas.Hypervisors[1].BelowUpstream() {
		t.Fatalf("a hypervisor below an upstream device: %v", err)
	}
	if c, err := Parse([]byte(validLab)); err != nil || len(c.Personas.Hypervisors) != 0 {
		t.Fatalf("off by default: %v", err)
	}
	many := ""
	for i := 0; i <= MaxHypervisors; i++ {
		many += fmt.Sprintf("    - {name: \"h%d\", switch_port: \"%d\"}\n", i, i+1)
	}
	for name, tc := range map[string]struct{ block, want string }{
		"no name":             {"    - {switch_port: \"7\"}\n", "name"},
		"bad name":            {"    - {name: \"a/b\", switch_port: \"7\"}\n", "name"},
		"same name":           {"    - {name: \"pve\", switch_port: \"7\"}\n    - {name: \"PVE\", switch_port: \"8\"}\n", "used twice"},
		"no port":             {"    - {name: \"pve\"}\n", "switch_port"},
		"same port":           {"    - {name: \"a\", switch_port: \"7\"}\n    - {name: \"b\", switch_port: \"7\"}\n", "one hypervisor per port"},
		"bad model":           {"    - {name: \"a\", switch_port: \"7\", unifi_model: \"US 48\"}\n", "unifi_model"},
		"an uplink":           {"    - {name: \"a\", switch_port: \"1/1/25\"}\n", "uplink_ports"},
		"unknown key":         {"    - {name: \"a\", switch_port: \"7\", bridge: \"vmbr0\"}\n", "bridge"},
		"bad host":            {"    - {name: \"a\", switch_port: \"7\", host_mac: \"01:00:5e:00:00:01\"}\n", "host_mac"},
		"not a MAC":           {"    - {name: \"a\", switch_port: \"7\", host_mac: \"pve1\"}\n", "host_mac"},
		"same host":           {"    - {name: \"a\", switch_port: \"7\", host_mac: \"02:00:00:00:00:01\"}\n    - {name: \"b\", switch_port: \"8\", host_mac: \"02-00-00-00-00-01\"}\n", "host_mac is used twice"},
		"good host":           {"    - {name: \"a\", switch_port: \"7\", host_mac: \"02:00:00:00:00:01\"}\n    - {name: \"a\", switch_port: \"8\"}\n", "used twice"},
		"too many":            {many, "at most"},
		"port and upstream":   {"    - {name: \"a\", switch_port: \"7\", upstream_mac: \"02:00:00:00:00:0f\", upstream_port: 4, guest_macs: [\"02:00:00:00:00:01\"]}\n", "both switch_port and upstream_mac"},
		"no upstream MAC":     {"    - {name: \"a\", upstream_port: 4, guest_macs: [\"02:00:00:00:00:01\"]}\n", "upstream_mac"},
		"no upstream port":    {"    - {name: \"a\", upstream_mac: \"02:00:00:00:00:0f\", guest_macs: [\"02:00:00:00:00:01\"]}\n", "upstream_port"},
		"no guests":           {"    - {name: \"a\", upstream_mac: \"02:00:00:00:00:0f\", upstream_port: 4}\n", "guest_macs"},
		"bad guest":           {"    - {name: \"a\", upstream_mac: \"02:00:00:00:00:0f\", upstream_port: 4, guest_macs: [\"vm1\"]}\n", "unicast MAC"},
		"guest twice":         {"    - {name: \"a\", upstream_mac: \"02:00:00:00:00:0f\", upstream_port: 4, guest_macs: [\"02:00:00:00:00:01\"]}\n    - {name: \"b\", upstream_mac: \"02:00:00:00:00:0f\", upstream_port: 5, guest_macs: [\"02-00-00-00-00-01\"]}\n", "listed twice"},
		"upstream as guest":   {"    - {name: \"a\", upstream_mac: \"02:00:00:00:00:0f\", upstream_port: 4, guest_macs: [\"02:00:00:00:00:0f\"]}\n", "not a guest"},
		"upstream port twice": {"    - {name: \"a\", upstream_mac: \"02:00:00:00:00:0f\", upstream_port: 4, guest_macs: [\"02:00:00:00:00:01\"]}\n    - {name: \"b\", upstream_mac: \"02:00:00:00:00:0f\", upstream_port: 4, guest_macs: [\"02:00:00:00:00:02\"]}\n", "one hypervisor per port"},
		"synthetic row":       {"    - {name: \"a\", upstream_mac: \"02:00:00:00:00:0f\", upstream_port: 4, guest_macs: [\"02:00:00:00:00:01\"], synthetic_lldp_row: true}\n", "synthetic_lldp_row"},
	} {
		if _, err := Parse([]byte(with(tc.block))); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want an error containing %q, got %v", name, tc.want, err)
		}
	}
}
