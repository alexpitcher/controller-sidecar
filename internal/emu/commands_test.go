package emu

import (
	"bytes"
	"go/parser"
	"go/token"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

func TestControllerRepliesCountedAndClassified(t *testing.T) {
	buf := captureLog(t)
	d, err := newDevice(eavSpec(), "http://10.0.0.5:8080/inform")
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"_type":"noop","interval":10}`,
		`{"_type":"noop"}`,
		`{"_type":"setparam","mgmt_cfg":"cfgversion=1"}`,
		`{"_type":"setstate","cfgversion":"2"}`,
		`{"_type":"cmd","cmd":"reboot"}`,
		`{"_type":"upgrade","version":"9.9.9"}`,
		`{"_type":"cmd","cmd":"wipe-flash"}`,
		`not json`,
	} {
		d.applyResponse([]byte(body))
	}
	d.mu.Lock()
	got := d.cmdCounts
	d.mu.Unlock()
	want := map[string]int{"noop": 2, "setparam": 1, "setstate": 1, "reboot": 1, "upgrade": 1, "wipe-flash": 1, "(undecodable)": 1}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("count[%s] = %d, want %d (all: %v)", k, got[k], v, got)
		}
	}
	out := buf.String()
	for _, w := range []string{`"reboot" class=lifecycle disposition=ack-virtual`, `"upgrade" class=lifecycle disposition=ack-virtual`, `"wipe-flash" class=unknown disposition=reject`} {
		if !strings.Contains(out, w) {
			t.Errorf("log missing %q:\n%s", w, out)
		}
	}
	if strings.Contains(out, `"noop" class`) || strings.Contains(out, `"setparam" class`) {
		t.Errorf("keepalive/config must be counted silently:\n%s", out)
	}
}

func TestCommandCountsViaEmu(t *testing.T) {
	e := New("http://10.0.0.5:8080/inform")
	if err := e.Add(eavSpec()); err != nil {
		t.Fatal(err)
	}
	e.devices[eavSpec().MAC].applyResponse([]byte(`{"_type":"noop"}`))
	c, ok := e.CommandCounts(eavSpec().MAC)
	if !ok || c["noop"] != 1 {
		t.Fatalf("counts = %v %v", c, ok)
	}
	if _, ok := e.CommandCounts("02:00:00:ff:ff:ff"); ok {
		t.Error("unknown device must report ok=false")
	}
}

func TestInformURLGuardIsExact(t *testing.T) {
	e := New("http://10.0.0.5:8080/inform", WithAllowedInformURLs("https://Lab-Ctl.example.invalid/inform"))
	for raw, want := range map[string]bool{
		"http://10.0.0.5:8080/inform":                 true,
		"HTTP://10.0.0.5:8080/inform":                 true,  // scheme and host are case-insensitive
		"http://10.0.0.5:8080/inform/":                true,  // trailing slash normalizes away
		"https://10.0.0.5:8443/inform":                false, // same host, other scheme and port
		"http://10.0.0.5:8081/inform":                 false, // same host, other PORT: another listener
		"http://10.0.0.5:8080/other":                  false, // other path
		"http://10.0.0.5:8080/inform?x=1":             false, // query
		"http://10.0.0.5:8080/inform#f":               false, // fragment
		"http://10.0.0.5:8080/../inform":              true,  // cleans to /inform
		"http://10.0.0.5/inform":                      false, // default port 80 is not 8080
		"http://10.0.0.6:8080/inform":                 false,
		"https://lab-ctl.example.invalid/inform":      true, // explicit allowance, default 443
		"https://lab-ctl.example.invalid:443/inform":  true,
		"https://lab-ctl.example.invalid:8443/inform": false,
		"http://10.0.0.5@evil.example.invalid/inf":    false, // userinfo trick
		"http://user:pw@10.0.0.5:8080/inform":         false, // credentials
		"http://10.0.0.5:99999/inform":                false, // bad port
		"ftp://10.0.0.5:8080/inform":                  false,
		"//10.0.0.5:8080/inform":                      false,
		"::::":                                        false,
		"":                                            false,
	} {
		if got := e.informURLAllowed(raw); got != want {
			t.Errorf("informURLAllowed(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestSetAdoptCannotRedirectDevice(t *testing.T) {
	buf := captureLog(t)
	e := New("http://10.0.0.5:8080/inform")
	if err := e.Add(eavSpec()); err != nil {
		t.Fatal(err)
	}
	d := e.devices[eavSpec().MAC]
	for _, uri := range []string{"http://192.0.2.99:8080/inform", "http://10.0.0.5:8081/inform", "https://10.0.0.5:8080/inform"} {
		d.applyResponse([]byte(`{"_type":"cmd","cmd":"set-adopt","key":"00112233445566778899aabbccddeeff","uri":"` + uri + `"}`))
		if got := d.session.InformURL(); got != "http://10.0.0.5:8080/inform" {
			t.Fatalf("device was redirected to %s by %s", got, uri)
		}
	}
	if !d.session.Adopted() || d.session.AuthKey() != "00112233445566778899aabbccddeeff" {
		t.Error("adoption itself must still proceed with the configured controller")
	}
	if !strings.Contains(buf.String(), "REFUSED controller-supplied inform URL") {
		t.Errorf("refusal not logged:\n%s", buf.String())
	}
	// the exact configured URL, and an explicitly allowed one, are still honoured
	d2, _ := newDevice(DeviceSpec{MAC: "02:00:00:aa:00:02", Model: "USWF001", IP: "10.0.0.8"}, "http://10.0.0.5:8080/inform")
	e2 := New("http://10.0.0.5:8080/inform", WithAllowedInformURLs("http://10.0.0.5:8081/inform"))
	d2.session.SetInformURLPolicy(e2.informURLAllowed)
	d2.applyResponse([]byte(`{"_type":"cmd","cmd":"set-adopt","key":"00112233445566778899aabbccddeeff","uri":"http://10.0.0.5:8081/inform"}`))
	if got := d2.session.InformURL(); got != "http://10.0.0.5:8081/inform" {
		t.Errorf("an explicitly allowed URL must be honoured: %s", got)
	}
}

// Structural guarantee behind "no controller command can touch a real device":
// the emulator and protocol packages cannot even import a vendor adapter.
func TestEmulatorPackagesNeverImportVendorAdapters(t *testing.T) {
	forbidden := []string{"internal/aoscx", "internal/mist"}
	for _, dir := range []string{".", "../inform"} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range af.Imports {
				for _, bad := range forbidden {
					if strings.Contains(imp.Path.Value, bad) {
						t.Errorf("%s imports %s", f, imp.Path.Value)
					}
				}
			}
		}
	}
}
