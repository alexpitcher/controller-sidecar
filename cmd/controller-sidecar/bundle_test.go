package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedactMasksMACsAndSecrets(t *testing.T) {
	in := `port aa:bb:cc:dd:ee:ff password: hunter2 token=abcdefghijklmnop Authorization: Bearer abcdefghijklmnopqrstuv intent: APPLIED poe`
	got := redact(in)
	for _, bad := range []string{"bb:cc:dd:ee:ff", "hunter2", "abcdefghijklmnop"} {
		if strings.Contains(got, bad) {
			t.Fatalf("%q leaked in %q", bad, got)
		}
	}
	if !strings.Contains(got, "intent: APPLIED poe") {
		t.Fatalf("lost the useful text: %q", got)
	}
}

// The bundle says addresses are masked: a site address is, and versions and the
// service's own loopback endpoint are left readable.
func TestRedactMasksAddressesButNotVersions(t *testing.T) {
	got := redact("controller 192.0.2.50:8080 ok; UniFi Network 11.1.61; REST v10.17; health http://127.0.0.1:9109/healthz")
	if strings.Contains(got, "192.0.2.50") {
		t.Fatalf("address leaked: %q", got)
	}
	for _, keep := range []string{"11.1.61", "v10.17", "127.0.0.1:9109"} {
		if !strings.Contains(got, keep) {
			t.Fatalf("lost %q: %q", keep, got)
		}
	}
}

// What the connectors added in 0.3.0 can put in a log or a config.
func TestRedactMasksWhatTheNewConnectorsEmit(t *testing.T) {
	for in, never := range map[string][]string{
		`snmp community: n0t-public`:                                             {"n0t-public"},
		`community="n0t public"`:                                                 {"n0t public"},
		`hp1910: snmp get 10.1.2.3:161 timed out`:                                {"10.1.2.3"},
		`dial tcp [2001:db8:5::17]:443: connect: refused`:                        {"2001:db8:5::17"},
		`neighbour fe80::1ff:fe23:4567:890a on port 3`:                           {"fe80::1ff"},
		`Get "https://admin:hunter2@switch.example.net/rest/v4/system": EOF`:     {"hunter2", "admin:", "switch.example.net"},
		`Get "https://core-sw.lan:4343/v1/api/login": EOF`:                       {"core-sw.lan"},
		`serial number: CN12ABC345, serial=SG9ZZZ0001 SerialNumber: "ALCLB123"`:  {"CN12ABC345", "SG9ZZZ0001", "ALCLB123"},
		`hostname: core-sw-iden sysName="lab 1910" host_name=ap-kitchen`:         {"core-sw-iden", "lab 1910", "ap-kitchen"},
		`wlan {ssid="Iden Home" enabled=true} ssid: Guest-Net essid "Garage 5G"`: {"Iden Home", "Guest-Net", "Garage 5G"},
		`"PreShared` + `Key": "correct horse battery"`:                           {"correct horse"},
		`passphrase: correct horse battery staple`:                               {"correct", "staple"},
		`wpa.psk=hunter2hunter2`:                                                 {"hunter2hunter2"},
		`mac 0011-2233-4455 on GE1/0/3, 001122-334455, 00-11-22-33-44-55`:        {"2233-4455", "334455", "22-33-44-55"},
		`ap_mac 5c5b358e6fea site 96c348a9-d6d7-4732-b4f5-23350a2843cd`:          {"5b358e6fea", "96c348a9"},
		`cookie: sessionId=abc123def456; session_id=zzz999`:                      {"abc123def456", "zzz999"},
	} {
		got := redact(in)
		for _, n := range never {
			if strings.Contains(got, n) {
				t.Errorf("%q leaked: %q -> %q", n, in, got)
			}
		}
	}
	// what must stay readable
	for _, keep := range []string{
		"goroutine 17 [running]:", "main.runLab(0xc000123456, {0x10, 0x20})", "/src/cmd/controller-sidecar/lab.go:912 +0x1a4",
		"2026/12/10 16:21:53 heartbeat: switch=CONNECTED", "pin SHA256:" + strings.Repeat("ab", 32), "port 1/1/5 GigabitEthernet1/0/3",
		"USW-Pro-24-PoE US24PRO J9854A YA.16.11.0002", "rx_bytes 123456789012", "http://127.0.0.1:9109/healthz", "[::1]:9109",
		"time 16:21:53.018", "created by main.runLab in goroutine 1", "sync.(*Mutex).Lock(...)", "map[applied:1 failed:0]",
	} {
		if got := redact(keep); got != keep {
			t.Errorf("%q must stay as it is, became %q", keep, got)
		}
	}
}

// Known values are masked wherever they appear, whatever they look like; words
// the service itself prints and interface names are not.
func TestScrubberMasksKnownValuesOnly(t *testing.T) {
	sc := &scrubber{}
	sc.add("<redacted>", "p w", true)
	type snap struct {
		Hostname string
		Ports    []struct{ NativeID, Description, SFPSerial string }
		WLANs    []struct{ SSID string }
		Model    string
	}
	s := snap{Hostname: "Core-SW", Model: "J9854A"}
	s.Ports = []struct{ NativeID, Description, SFPSerial string }{{"1/1/5", "uplink", "CN0XYZ"}, {"eth0", "Kitchen AP", ""}}
	s.WLANs = []struct{ SSID string }{{"Iden Home"}}
	if !sc.learn(s) || sc.learn(s) {
		t.Fatal("learn reports whether something was new")
	}
	got := sc.apply(`poll of core-sw failed: "Kitchen AP" on 1/1/5 (uplink, eth0) J9854A sfp CN0XYZ joins Iden Home; login p w refused; corelation`)
	want := `poll of <host> failed: "<name>" on 1/1/5 (uplink, eth0) J9854A sfp <serial> joins <ssid>; login <redacted> refused; corelation`
	if got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
	// saved for `bundle`, which is another process
	p := filepath.Join(t.TempDir(), "ids.json")
	if err := sc.save(p); err != nil {
		t.Fatal(err)
	}
	sc2 := &scrubber{}
	sc2.load(p)
	if sc2.apply("Core-SW") != "<host>" {
		t.Fatal("loaded values must mask")
	}
}

// The unfiltered view keeps a panic's stack, which the filtered one drops.
func TestAroundFatalKeepsTheStackTheFilterDrops(t *testing.T) {
	var lines []string
	for i := 0; i < 400; i++ {
		lines = append(lines, fmt.Sprintf("2026/12/10 10:00:00 state=CONNECTED tick %d", i))
	}
	lines = append(lines, "panic: runtime error: index out of range [3] with length 3", "", "goroutine 52 [running]:", "main.learnUplinks(...)", "\t/src/lab.go:1200 +0x1c")
	for i := 0; i < 300; i++ {
		lines = append(lines, fmt.Sprintf("2026/12/10 10:01:00 state=PENDING tick %d", i))
	}
	text := strings.Join(lines, "\n")
	if strings.Contains(filterLog(text), "main.learnUplinks") {
		t.Fatal("the filter is expected to drop stack lines; if it no longer does, this test can go")
	}
	got := aroundFatal(text, 20)
	for _, want := range []string{"panic: runtime error", "goroutine 52 [running]:", "main.learnUplinks(...)", "state=CONNECTED tick 399", "state=PENDING tick 299", "[...]", "(1 panic or fatal line(s) found"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q", want)
		}
	}
	if strings.Contains(got, "state=CONNECTED tick 100\n") || strings.Contains(got, "state=PENDING tick 200\n") {
		t.Error("lines far from the panic and from the end must be left out")
	}
}
