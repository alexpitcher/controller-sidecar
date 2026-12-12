package identscan

import (
	"fmt"
	"strings"
	"testing"
)

func TestLocallyAdministeredMACsAreAlwaysFine(t *testing.T) {
	for _, mac := range []string{"02:00:00:aa:00:01", "06:11:22:33:44:55", "0a:11:22:33:44:55", "0E:11:22:33:44:55", "da:db:fc:12:34:56"} {
		if f := ScanFile("x.go", []byte(`m := "`+mac+`"`), nil); len(f) != 0 {
			t.Errorf("%s is locally administered and must pass: %v", mac, f)
		}
	}
}

func TestVendorMACsAreFindingsUnlessAllowlisted(t *testing.T) {
	// hardware-looking addresses (universally administered) in every spelling
	for _, mac := range []string{"00:1b:44:11:3a:b7", "00-1B-44-11-3A-B7", "00:1b:44:11:3a:b7", "00:1b:44:11:3a:b7"} {
		f := ScanFile("docs/a.md", []byte("the switch is "+mac+" ok"), nil)
		if len(f) != 1 || f[0].Kind != KindMAC || f[0].Line != 1 {
			t.Errorf("%s must be a finding: %v", mac, f)
		}
		if strings.Contains(f[0].String(), strings.ToLower(mac)[:12]) || strings.Contains(f[0].String(), mac[:12]) {
			t.Errorf("a report must not spread the value it flags: %s", f[0])
		}
	}
}

// mac assembles an address at runtime so no vendor-looking literal sits in this
// file: the scanner scans its own tests too.
func mac(oui, tail string) string { return oui + ":" + tail }

func TestAllowlistIsPathAndValueScoped(t *testing.T) {
	rules, err := ParseAllowlist("# comment\n\ninternal/emu/*_test.go\t(00:15:6d|dc:9f:db):[0-9a-f:]+\n**\t" + mac("00:11:22", "33:44:55") + "\ntestdata/**\t5c:5b:35:[0-9a-f:]+\n")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		path, mac string
		ok        bool
	}{
		{"internal/emu/loop_test.go", mac("00:15:6d", "00:00:01"), true},
		{"internal/emu/loop_test.go", mac("DC:9F:DB", "00:00:01"), true},   // case-insensitive
		{"internal/emu/loop_test.go", mac("00:1b:44", "11:3a:b7"), false},  // right path, wrong value
		{"cmd/main.go", mac("00:15:6d", "00:00:01"), false},                // right value, wrong path
		{"internal/emu/sub/x_test.go", mac("00:15:6d", "00:00:01"), false}, // * does not cross /
		{"anything/at/all.md", mac("00:11:22", "33:44:55"), true},
		{"testdata/mist/a.json", mac("5c:5b:35", "82:98:f2"), true},
		{"testdata/mist/a.json", mac("5c:5b:99", "82:98:f2"), false},
	}
	for _, c := range cases {
		got := len(ScanFile(c.path, []byte(c.mac), rules)) == 0
		if got != c.ok {
			t.Errorf("%s in %s: allowed=%v want %v", c.mac, c.path, got, c.ok)
		}
	}
	if _, err := ParseAllowlist("no-tab-here"); err == nil {
		t.Error("malformed allowlist must be rejected")
	}
	if _, err := ParseAllowlist("a\t("); err == nil {
		t.Error("bad regexp must be rejected")
	}
}

func TestSecretShapes(t *testing.T) {
	for name, line := range map[string]string{
		"private key": "-----BEGIN RSA " + "PRIVATE KEY-----",
		"aws":         "k := AKIA" + "ABCDEFGHIJKLMNOP",
		"github":      "t = ghp_" + strings.Repeat("a", 36),
		"slack":       "xox" + "b-1234567890-abcdef",
		"assignment":  "api_" + "key = \"abcdefghijklmnopqrstuvwxyz012345\"",
	} {
		if f := ScanFile("a.go", []byte(line), nil); len(f) == 0 || f[0].Kind != KindSecret {
			t.Errorf("%s must be flagged: %v", name, f)
		}
	}
	for _, ok := range []string{`token = "short"`, `password: "TOKEN-do-not-leak-1234"`, "just prose about a token", `key := "00112233445566778899aabbccddeeff"`} {
		if f := ScanFile("a.go", []byte(ok), nil); len(f) != 0 {
			t.Errorf("%q must not be flagged: %v", ok, f)
		}
	}
}

func TestDenylist(t *testing.T) {
	terms, err := ParseDenylist("# my real values\n00:1b:44:11:3a:b7\nSGXXXX00001\n")
	if err != nil || len(terms) != 2 {
		t.Fatal(terms, err)
	}
	for _, text := range []string{"mac 00:1b:44:11:3a:b7", "MAC 00-1B-44-11-3A-B7", "bare 001b44113ab7 here", "serial SGXXXX00001"} {
		if f := ScanDenylist("x", []byte(text), terms); len(f) != 1 || f[0].Kind != KindDenylist {
			t.Errorf("%q must hit the denylist: %v", text, f)
		}
	}
	if f := ScanDenylist("x", []byte("nothing private here"), terms); len(f) != 0 {
		t.Errorf("false positive: %v", f)
	}
	if _, err := ParseDenylist("abc"); err == nil {
		t.Error("a 3-character term would match everything and must be rejected")
	}
}

func TestLineNumbers(t *testing.T) {
	f := ScanFile("x", []byte("ok\nok\nbad 00:1b:44:11:3a:b7\n"), nil)
	if len(f) != 1 || f[0].Line != 3 {
		t.Fatalf("%v", f)
	}
}

// leDecimal writes a MAC as the decimal integer some devices use as a JSON key:
// the address read little-endian, first octet in the low byte.
func leDecimal(t *testing.T, m string) string {
	t.Helper()
	var n uint64
	for i, part := range strings.Split(m, ":") {
		var b uint64
		if _, err := fmt.Sscanf(part, "%02x", &b); err != nil {
			t.Fatal(err)
		}
		n |= b << (8 * i)
	}
	return fmt.Sprint(n)
}

func TestDecimalLittleEndianMACs(t *testing.T) {
	real, virtual := mac("00:1b:44", "11:3a:b7"), "02:00:00:00:00:07"
	for _, tc := range []struct {
		name, line string
		findings   int
	}{
		{"vendor address as a JSON key", `{"aps": [{"` + leDecimal(t, real) + `": {"role": "root"}}]}`, 1},
		{"vendor address as router-id", `"router-id": ` + leDecimal(t, real) + `,`, 1},
		{"vendor address as router-id-str", `"router-id-str": "` + leDecimal(t, real) + `"`, 1},
		{"locally administered as a JSON key", `{"` + leDecimal(t, virtual) + `": {}}`, 0},
		{"a counter is not a key", `"total-rx-bytes": ` + leDecimal(t, real), 0},
		{"too large for 48 bits", `{"999999999999999": {}}`, 0},
	} {
		f := ScanFile("testdata/nokia/a.json", []byte(tc.line), nil)
		if len(f) != tc.findings {
			t.Errorf("%s: %d findings, want %d: %v", tc.name, len(f), tc.findings, f)
		}
		for _, x := range f {
			if x.Kind != KindMAC || strings.Contains(x.String(), leDecimal(t, real)) {
				t.Errorf("%s: finding must be a masked mac: %s", tc.name, x)
			}
		}
	}
	rules, err := ParseAllowlist("testdata/**\t" + real + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if f := ScanFile("testdata/nokia/a.json", []byte(`{"`+leDecimal(t, real)+`": {}}`), rules); len(f) != 0 {
		t.Errorf("an allowlisted address is allowed in decimal too: %v", f)
	}
}

func TestDenylistMatchesDecimalMACs(t *testing.T) {
	real := mac("00:1b:44", "11:3a:b7")
	terms, err := ParseDenylist(real + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if f := ScanDenylist("a.json", []byte(`"backhaul": `+leDecimal(t, real)), terms); len(f) != 1 {
		t.Errorf("little-endian decimal must match the denylist: %v", f)
	}
	be := leDecimal(t, mac("b7:3a:11", "44:1b:00")) // the same address, big-endian
	if f := ScanDenylist("a.json", []byte("id="+be), terms); len(f) != 1 {
		t.Errorf("big-endian decimal must match the denylist: %v", f)
	}
}

func TestWiFiPasswordInADeviceReplyIsAFinding(t *testing.T) {
	// assembled at runtime: the scanner scans its own tests too
	pair := func(key, value string) string { return `"` + key + `": "` + value + `"` }
	for _, tc := range []struct {
		line     string
		findings int
	}{
		{`{"psks": [{` + pair("PreSharedKey", "correct horse") + `}]}`, 1},
		{`{` + pair("radiusPassword", "x") + `, ` + pair("KeyPassphrase", "y") + `}`, 2},
		{`{` + pair("presharedkey", "lower case key") + `}`, 1},
		{`{` + pair("PreSharedKey", "<REDACTED>") + `}`, 0},
		{`{` + pair("PreSharedKey", "") + `}`, 0},
		{`{` + pair("SSID", "SSID_1") + `}`, 0},
		{"the reply has a `PreSharedKey` field", 0},
	} {
		f := ScanFile("testdata/nokia/wlan.json", []byte(tc.line), nil)
		if len(f) != tc.findings {
			t.Errorf("%s: %d findings, want %d", tc.line, len(f), tc.findings)
		}
		for _, x := range f {
			if x.Kind != KindSecret || strings.Contains(x.String(), "horse") || strings.Contains(x.String(), "lower case") {
				t.Errorf("finding must be a masked secret: %s", x)
			}
		}
	}
}

// pfx assembles a prefix at runtime so no private network literal sits in
// this file: the scanner scans its own tests too.
func pfx(parts ...string) string { return strings.Join(parts, "") }

// A private network written the way Junos prints it, with fewer than four
// octets and a length, is a finding. One went into a published fixture
// because the scrub of the time looked for four octets (2026-12-11).
func TestShortFormPrivatePrefixIsAFinding(t *testing.T) {
	for _, p := range []string{
		pfx("10.", "20.30", "/24"), pfx("10.", "200", "/16"), pfx("172.", "20.4", "/24"), pfx("172.", "31", "/16"),
		pfx("192.", "168.7", "/24"), pfx("192.", "168", "/17"), pfx("10.", "0.0", "/24"),
	} {
		for _, line := range []string{
			"<ifa-destination>" + p + "</ifa-destination>",
			"Destination: " + p + ", Local: x",
			p,
			"net=" + p + ";",
			`"dest": "` + p + `"`,
			"(" + p + ")",
		} {
			f := ScanFile("testdata/x.xml", []byte("first line\n"+line), nil)
			if len(f) != 1 || f[0].Kind != KindPrefix || f[0].Line != 2 {
				t.Errorf("%q must be one prefix finding: %v", line, f)
				continue
			}
			if strings.Contains(f[0].String(), p) {
				t.Errorf("a report must not spread the value it flags: %s", f[0])
			}
		}
	}
	// two on one line are two findings
	if f := ScanFile("a", []byte(pfx("10.", "1.2", "/24")+" "+pfx("10.", "3.4", "/24")), nil); len(f) != 2 {
		t.Errorf("two prefixes: %v", f)
	}
	// not findings: documentation and public prefixes, the private blocks
	// themselves, the four-octet form (another rule's business, and the form
	// every scrub already looks for), port names, dates, fractions, versions
	for _, line := range []string{
		"192.0.2/24", "198.51.100/24", "203.0.113/24", "8.8.8/24", "128/2", "10/8", pfx("172.", "16", "/12"), pfx("192.", "168", "/16"),
		"ge-10/0/8", "xe-10/1/24", "1/1/10/8", "port 10/24 of the card", "10.18/1010 firmware", "v10.17/next", "172.32.1/24", "192.169.1/24", "11.20.30/24",
		pfx("10.", "20.30", "/24") + "/extra", pfx("10.", "20.30", "/24") + ".5", "x" + pfx("10.", "20.30", "/24"), pfx("10.", "20.30", "/99"), pfx("10.", "999.1", "/24"),
		"2026/12/11", "22/22 passed",
	} {
		if f := ScanFile("docs/a.md", []byte(line), nil); len(f) != 0 {
			t.Errorf("%q must not be a finding: %v", line, f)
		}
	}
	// a number that only looks like one is still flagged: the scan cannot tell
	// "10.5 out of 20" from a network, and a false alarm is the cheaper error
	if f := ScanFile("docs/a.md", []byte("ratio "+pfx("10.", "5", "/20")), nil); len(f) != 1 {
		t.Errorf("a look-alike: %v", f)
	}
	// the allowlist is path and value scoped for prefixes too
	rules, err := ParseAllowlist("docs/notes.md\t10\\.254/16\n")
	if err != nil {
		t.Fatal(err)
	}
	own := pfx("10.", "254", "/16")
	if f := ScanFile("docs/notes.md", []byte(own), rules); len(f) != 0 {
		t.Errorf("allowlisted: %v", f)
	}
	if f := ScanFile("docs/other.md", []byte(own), rules); len(f) != 1 {
		t.Errorf("another file: %v", f)
	}
	if f := ScanFile("docs/notes.md", []byte(pfx("10.", "253", "/16")), rules); len(f) != 1 {
		t.Errorf("another value: %v", f)
	}
}
