package identscan

import (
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
