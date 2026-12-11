package unifictl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/tlspin"
)

type fake struct {
	mu      sync.Mutex
	devs    map[string]*Device
	puts    []string
	ignore  bool // accept the PUT but do not change anything
	badKey  bool
	hostnam string
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("X-API-KEY") != "k" {
		w.WriteHeader(401)
		return
	}
	switch {
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/proxy/network/api/s/default/stat/device/"):
		mac := strings.TrimPrefix(r.URL.Path, "/proxy/network/api/s/default/stat/device/")
		d, ok := f.devs[mac]
		out := []Device{}
		if ok {
			out = append(out, *d)
		}
		json.NewEncoder(w).Encode(map[string]any{"meta": map[string]string{"rc": "ok"}, "data": out})
	case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/proxy/network/api/s/default/rest/device/"):
		id := strings.TrimPrefix(r.URL.Path, "/proxy/network/api/s/default/rest/device/")
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if len(body) != 1 {
			w.WriteHeader(400)
			return
		}
		f.puts = append(f.puts, id+"="+body["name"])
		for _, d := range f.devs {
			if d.ID == id && !f.ignore {
				d.Name = body["name"]
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"meta": map[string]string{"rc": "ok"}, "data": []any{}})
	default:
		w.WriteHeader(404)
	}
}

func setup(t *testing.T, f *fake) *Client {
	t.Helper()
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(srv.Certificate().Raw)
	c, err := NewClient(srv.URL, "", "k", hex.EncodeToString(sum[:]), "", tlspin.Named)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var liveName = "ap-real"

func tgt() Target {
	return Target{Role: "ap", MAC: "aa:bb:cc:00:00:01", DefaultNames: []string{"UAPA697", "E7", "hpen-lab-ap"}, WantName: func() string { return liveName }}
}

func TestRenamesOnlyWhenDefaultAndVerifies(t *testing.T) {
	liveName = "ap-real"
	f := &fake{devs: map[string]*Device{"aa:bb:cc:00:00:01": {ID: "uuid-1", MAC: "aa:bb:cc:00:00:01", Name: "E7", Hostname: "ap-real"}}}
	c := setup(t, f)
	var audit []map[string]any
	r := NewRenamer(c, func(m map[string]any) { audit = append(audit, m) }, nil, nil)
	res, err := r.Check(context.Background(), tgt(), true)
	if err != nil || res != Renamed || f.devs["aa:bb:cc:00:00:01"].Name != "ap-real" {
		t.Fatalf("res=%v err=%v name=%q", res, err, f.devs["aa:bb:cc:00:00:01"].Name)
	}
	if res, _ = r.Check(context.Background(), tgt(), true); res != AlreadyNow || len(f.puts) != 1 {
		t.Fatalf("second check wrote again: %v %v", res, f.puts)
	}
	if len(audit) == 0 || audit[0]["action"] != "renamed" {
		t.Fatalf("audit: %v", audit)
	}
}

func TestNeverOverwritesAnOwnersName(t *testing.T) {
	f := &fake{devs: map[string]*Device{"aa:bb:cc:00:00:01": {ID: "u", MAC: "aa:bb:cc:00:00:01", Name: "Living room AP", Hostname: "ap-real"}}}
	r := NewRenamer(setup(t, f), nil, nil, nil)
	res, err := r.Check(context.Background(), tgt(), true)
	if err != nil || res != OwnerNamed || len(f.puts) != 0 {
		t.Fatalf("res=%v err=%v puts=%v", res, err, f.puts)
	}
}

func TestEmptyNameIsDefaultAndDryRunWritesNothing(t *testing.T) {
	f := &fake{devs: map[string]*Device{"aa:bb:cc:00:00:01": {ID: "u", MAC: "aa:bb:cc:00:00:01", Name: "", Hostname: "ap-real"}}}
	r := NewRenamer(setup(t, f), nil, nil, nil)
	if res, _ := r.Check(context.Background(), tgt(), false); res != DryRun || len(f.puts) != 0 {
		t.Fatalf("dry run wrote: %v %v", res, f.puts)
	}
	if res, _ := r.Check(context.Background(), tgt(), true); res != Renamed {
		t.Fatalf("res=%v", res)
	}
}

func TestMismatchRestoresPreviousName(t *testing.T) {
	f := &fake{ignore: true, devs: map[string]*Device{"aa:bb:cc:00:00:01": {ID: "u", MAC: "aa:bb:cc:00:00:01", Name: "E7", Hostname: "ap-real"}}}
	r := NewRenamer(setup(t, f), nil, nil, nil)
	res, err := r.Check(context.Background(), tgt(), true)
	if err == nil || res != Reverted || len(f.puts) != 2 || f.puts[1] != "u=E7" {
		t.Fatalf("res=%v err=%v puts=%v", res, err, f.puts)
	}
	if r.Decided(tgt().MAC) {
		t.Fatal("a failed rename must be retried later")
	}
}

func TestWaitsForHostnameAndListing(t *testing.T) {
	f := &fake{devs: map[string]*Device{}}
	r := NewRenamer(setup(t, f), nil, nil, nil)
	if res, _ := r.Check(context.Background(), tgt(), true); res != NotListed {
		t.Fatalf("res=%v", res)
	}
	liveName = ""
	f.devs["aa:bb:cc:00:00:01"] = &Device{ID: "u", MAC: "aa:bb:cc:00:00:01", Name: "E7", Hostname: "ap-real"}
	if res, _ := r.Check(context.Background(), tgt(), true); res != NoHostname || len(f.puts) != 0 {
		t.Fatalf("res=%v puts=%v", res, f.puts)
	}
	liveName = "E7" // the default name is never "renamed" to itself
	if res, _ := r.Check(context.Background(), tgt(), true); res != NoHostname || len(f.puts) != 0 {
		t.Fatalf("res=%v puts=%v", res, f.puts)
	}
}

func TestRefusedKeyAndWrongPin(t *testing.T) {
	f := &fake{devs: map[string]*Device{}}
	srv := httptest.NewTLSServer(f)
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	c, _ := NewClient(srv.URL, "", "wrong", hex.EncodeToString(sum[:]), "", tlspin.Named)
	if _, err := c.Get(context.Background(), "aa:bb:cc:00:00:01"); err == nil || !strings.Contains(err.Error(), "API key") {
		t.Fatalf("want key error, got %v", err)
	}
	bad := strings.Repeat("00", 32)
	c, _ = NewClient(srv.URL, "", "k", bad, "", tlspin.Named)
	if _, err := c.Get(context.Background(), "aa:bb:cc:00:00:01"); err == nil || !strings.Contains(err.Error(), "pinned") {
		t.Fatalf("want pin error, got %v", err)
	}
}

func TestURLAndNameRules(t *testing.T) {
	for _, u := range []string{"http://x", "https://u:p@x", "", "https://x?a=b"} {
		if _, err := NewClient(u, "", "k", "", "", tlspin.Named); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
	for _, n := range []string{"", " a", "a\nb", `a"b`, strings.Repeat("x", 65)} {
		if ValidName(n) {
			t.Errorf("%q valid", n)
		}
	}
	if !ValidName("ap-real.example") {
		t.Error("plain hostname rejected")
	}
}

func TestAnyKnownDefaultNameCountsAsUnnamed(t *testing.T) {
	tg := Target{DefaultNames: []string{"USWF001", "EAV-XG-24-PoE", "EAV XG 24 PoE"}}
	for _, n := range []string{"uswf001", "EAV-XG-24-PoE", "eav xg 24 poe"} {
		if !tg.isDefault(n) {
			t.Errorf("%q not recognised", n)
		}
	}
	if tg.isDefault("Basement switch") || (Target{}).isDefault("") {
		t.Error("an owner name or an empty list must not count as default")
	}
}

func TestCheckReportsSuperAdmin(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-KEY") != "k" || r.URL.Path != "/proxy/network/api/self" {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`{"data":[{"is_super":true}]}`))
	}))
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	c, _ := NewClient(srv.URL, "", "k", hex.EncodeToString(sum[:]), "", tlspin.Named)
	if super, err := c.Check(context.Background()); err != nil || !super {
		t.Fatalf("super=%v err=%v", super, err)
	}
	c.Key = "bad"
	if _, err := c.Check(context.Background()); err == nil {
		t.Fatal("bad key accepted")
	}
}

// The controller's own hostname field (latched from the first inform, a placeholder)
// must never be the name that is written.
func TestNeverUsesTheControllersHostnameField(t *testing.T) {
	liveName = "ap-real"
	f := &fake{devs: map[string]*Device{"aa:bb:cc:00:00:01": {ID: "u", MAC: "aa:bb:cc:00:00:01", Name: "E7", Hostname: "hpen-lab-ap"}}}
	r := NewRenamer(setup(t, f), nil, nil, nil)
	if res, err := r.Check(context.Background(), tgt(), true); err != nil || res != Renamed || f.devs["aa:bb:cc:00:00:01"].Name != "ap-real" {
		t.Fatalf("res=%v err=%v name=%q", res, err, f.devs["aa:bb:cc:00:00:01"].Name)
	}
	// before the first live read nothing is written
	liveName = ""
	f2 := &fake{devs: map[string]*Device{"aa:bb:cc:00:00:01": {ID: "u", MAC: "aa:bb:cc:00:00:01", Name: "E7", Hostname: "hpen-lab-ap"}}}
	r2 := NewRenamer(setup(t, f2), nil, nil, nil)
	if res, _ := r2.Check(context.Background(), tgt(), true); res != NoHostname || len(f2.puts) != 0 {
		t.Fatalf("wrote before the live name was known: %v %v", res, f2.puts)
	}
	// a device already carrying the sidecar placeholder is upgraded
	liveName = "ap-real"
	f3 := &fake{devs: map[string]*Device{"aa:bb:cc:00:00:01": {ID: "u", MAC: "aa:bb:cc:00:00:01", Name: "hpen-lab-ap", Hostname: "hpen-lab-ap"}}}
	r3 := NewRenamer(setup(t, f3), nil, nil, nil)
	if res, _ := r3.Check(context.Background(), tgt(), true); res != Renamed {
		t.Fatalf("placeholder not upgraded: %v", res)
	}
}

func TestVersionReadsSysinfoAndFailsQuietly(t *testing.T) {
	body := `{"data":[{"version":"11.1.61"}]}`
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-KEY") != "k" || r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/stat/sysinfo") {
			w.WriteHeader(404)
			return
		}
		w.Write([]byte(body))
	}))
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	c, _ := NewClient(srv.URL, "default", "k", hex.EncodeToString(sum[:]), "", tlspin.Named)
	if v, err := c.Version(context.Background()); err != nil || v != "11.1.61" {
		t.Fatalf("%q %v", v, err)
	}
	body = `{"data":[]}`
	if _, err := c.Version(context.Background()); err == nil {
		t.Fatal("an empty sysinfo must be an error")
	}
}

// A device taken for owner-named by an earlier version, whose name is now a
// known default, is renamed at the next start; a real owner's name is kept.
func TestRecheckOfAnEarlierOwnerDecision(t *testing.T) {
	liveName = "ap-real"
	mac := "aa:bb:cc:00:00:01"
	f := &fake{devs: map[string]*Device{mac: {ID: "u", MAC: mac, Name: "E7", Hostname: "ap-real"}}}
	c := setup(t, f)
	plain := tgt()
	if r := NewRenamer(c, nil, map[string]string{mac: "owner"}, nil); true {
		if res, _ := r.Check(context.Background(), plain, true); res != AlreadyNow || len(f.puts) != 0 {
			t.Fatalf("without Recheck an owner decision stands: %v %v", res, f.puts)
		}
	}
	again := tgt()
	again.Recheck = true
	r := NewRenamer(c, nil, map[string]string{mac: "owner"}, nil)
	if res, err := r.Check(context.Background(), again, true); err != nil || res != Renamed || f.devs[mac].Name != "ap-real" {
		t.Fatalf("res=%v err=%v name=%q", res, err, f.devs[mac].Name)
	}
	f.devs[mac].Name = "Mine"
	r = NewRenamer(c, nil, map[string]string{mac: "owner"}, nil)
	for i := 0; i < 2; i++ {
		if res, _ := r.Check(context.Background(), again, true); (i == 0 && res != OwnerNamed) || (i == 1 && res != AlreadyNow) || f.devs[mac].Name != "Mine" {
			t.Fatalf("an owner's name is kept, and looked at once: %d %v", i, res)
		}
	}
}
