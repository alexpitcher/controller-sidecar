package unifictl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/tlspin"
)

type fake struct {
	mu     sync.Mutex
	devs   map[string]*Device
	puts   []string
	ignore bool // accept the PUT but do not change anything
	// stale: after a PUT, this many GETs still return the name from before it,
	// as UniFi Network 11.1.61 does. other, when set, is the name shown after a
	// PUT in place of the one written (somebody else renamed it meanwhile).
	stale     int
	staleLeft int
	staleName string
	other     string
	gets      int
	badKey    bool
	hostnam   string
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
		f.gets++
		if ok {
			cp := *d
			if f.staleLeft > 0 {
				f.staleLeft--
				cp.Name = f.staleName
			}
			out = append(out, cp)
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
				f.staleLeft, f.staleName = f.stale, d.Name
				d.Name = body["name"]
				if f.other != "" {
					d.Name = f.other
				}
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

const dev1 = "aa:bb:cc:00:00:01"

func fastRenamer(c *Client, audit *[]map[string]any, done map[string]string, saved *map[string]string) *Renamer {
	r := NewRenamer(c, func(m map[string]any) {
		if audit != nil {
			*audit = append(*audit, m)
		}
	}, done, func(m map[string]string) {
		if saved != nil {
			*saved = m
		}
	})
	r.ReadBackTries, r.ReadBackWait = 4, time.Millisecond
	return r
}

func actions(audit []map[string]any) (out []string) {
	for _, a := range audit {
		out = append(out, a["action"].(string))
	}
	return out
}

// The controller's device list lags a write (11.1.61). The read-back waits for
// it; one write, confirmed, nothing undone.
func TestReadBackWaitsForALaggingController(t *testing.T) {
	f := &fake{stale: 2, devs: map[string]*Device{dev1: {ID: "u", MAC: dev1, Name: "E7"}}}
	var audit []map[string]any
	r := fastRenamer(setup(t, f), &audit, nil, nil)
	res, err := r.Check(context.Background(), tgt(), true)
	if err != nil || res != Renamed || !reflect.DeepEqual(f.puts, []string{"u=ap-real"}) || f.devs[dev1].Name != "ap-real" {
		t.Fatalf("res=%v err=%v puts=%v name=%q", res, err, f.puts, f.devs[dev1].Name)
	}
	if !reflect.DeepEqual(actions(audit), []string{"renamed"}) || !r.Decided(dev1) {
		t.Fatalf("audit %v", actions(audit))
	}
}

// A lag longer than the read-back: the write is NOT undone. It is recorded as
// unconfirmed, stays undecided, and the next pass finds the name in place
// without writing again.
func TestAnUnconfirmedWriteIsNotUndoneAndIsConfirmedLater(t *testing.T) {
	f := &fake{stale: 10, devs: map[string]*Device{dev1: {ID: "u", MAC: dev1, Name: "E7"}}}
	var audit []map[string]any
	var saved map[string]string
	r := fastRenamer(setup(t, f), &audit, nil, &saved)
	res, err := r.Check(context.Background(), tgt(), true)
	if err != nil || res != Unconfirmed || !reflect.DeepEqual(f.puts, []string{"u=ap-real"}) {
		t.Fatalf("res=%v err=%v puts=%v", res, err, f.puts)
	}
	if f.devs[dev1].Name != "ap-real" || r.Decided(dev1) || !reflect.DeepEqual(actions(audit), []string{"unconfirmed"}) {
		t.Fatalf("the name must stay written and the device undecided: %q %v", f.devs[dev1].Name, actions(audit))
	}
	f.staleLeft = 0 // the controller has caught up by the next pass
	res, err = r.Check(context.Background(), tgt(), true)
	if err != nil || res != AlreadyNow || len(f.puts) != 1 || saved[dev1] != "already" {
		t.Fatalf("second pass: res=%v err=%v puts=%v saved=%v", res, err, f.puts, saved)
	}
}

// A controller that never takes the name: a bounded number of writes in a run,
// none of them an undo, then nothing more until the next start.
func TestAControllerThatNeverChangesIsGivenUpOnForTheRun(t *testing.T) {
	f := &fake{ignore: true, devs: map[string]*Device{dev1: {ID: "u", MAC: dev1, Name: "E7"}}}
	var audit []map[string]any
	c := setup(t, f)
	r := fastRenamer(c, &audit, nil, nil)
	var got []Result
	for i := 0; i < 6; i++ {
		res, err := r.Check(context.Background(), tgt(), true)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, res)
	}
	if !reflect.DeepEqual(got, []Result{Unconfirmed, Unconfirmed, Unconfirmed, GaveUp, GaveUp, GaveUp}) {
		t.Fatalf("results %v", got)
	}
	if !reflect.DeepEqual(f.puts, []string{"u=ap-real", "u=ap-real", "u=ap-real"}) {
		t.Fatalf("three writes of the wanted name and no other: %v", f.puts)
	}
	if !reflect.DeepEqual(actions(audit), []string{"unconfirmed", "unconfirmed", "unconfirmed", "gave-up"}) || r.Decided(dev1) {
		t.Fatalf("audit %v", actions(audit))
	}
	gets := f.gets
	r.Check(context.Background(), tgt(), true)
	if f.gets != gets {
		t.Fatal("a device given up on is not read again in this run")
	}
	// the next start tries again
	if res, _ := fastRenamer(c, nil, nil, nil).Check(context.Background(), tgt(), true); res != Unconfirmed {
		t.Fatalf("next start: %v", res)
	}
}

// Somebody else's name appears after the write: it is left alone, not
// overwritten with the old default or anything else.
func TestAThirdNameAfterTheWriteIsLeftAlone(t *testing.T) {
	f := &fake{other: "Rack 2", devs: map[string]*Device{dev1: {ID: "u", MAC: dev1, Name: "E7"}}}
	var audit []map[string]any
	var saved map[string]string
	r := fastRenamer(setup(t, f), &audit, nil, &saved)
	res, err := r.Check(context.Background(), tgt(), true)
	if err != nil || res != OwnerNamed || len(f.puts) != 1 || f.devs[dev1].Name != "Rack 2" || saved[dev1] != "owner" {
		t.Fatalf("res=%v err=%v puts=%v name=%q saved=%v", res, err, f.puts, f.devs[dev1].Name, saved)
	}
	if !reflect.DeepEqual(actions(audit), []string{"keep"}) {
		t.Fatalf("audit %v", actions(audit))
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

// The recheck of a decision an earlier version persisted as "owner" (the home
// install's state file, 0.3.0-alpha.2). Every path out of it.
func TestRecheckOfAPersistedOwnerDecision(t *testing.T) {
	again := tgt()
	again.Recheck = true
	owner := func() map[string]string { return map[string]string{dev1: "owner"} }

	t.Run("without Recheck the decision stands and nothing is read", func(t *testing.T) {
		f := &fake{devs: map[string]*Device{dev1: {ID: "u", MAC: dev1, Name: "E7"}}}
		r := fastRenamer(setup(t, f), nil, owner(), nil)
		if res, _ := r.Check(context.Background(), tgt(), true); res != AlreadyNow || f.gets != 0 || len(f.puts) != 0 {
			t.Fatalf("%v gets=%d puts=%v", res, f.gets, f.puts)
		}
	})
	t.Run("owner, default name, confirmed: renamed", func(t *testing.T) {
		f := &fake{stale: 1, devs: map[string]*Device{dev1: {ID: "u", MAC: dev1, Name: "E7"}}}
		var saved map[string]string
		r := fastRenamer(setup(t, f), nil, owner(), &saved)
		if res, err := r.Check(context.Background(), again, true); err != nil || res != Renamed || saved[dev1] != "renamed" || len(f.puts) != 1 {
			t.Fatalf("res=%v err=%v saved=%v puts=%v", res, err, saved, f.puts)
		}
	})
	t.Run("owner, default name, unconfirmed: undecided, then confirmed at the next pass", func(t *testing.T) {
		f := &fake{stale: 10, devs: map[string]*Device{dev1: {ID: "u", MAC: dev1, Name: "E7"}}}
		var saved map[string]string
		var audit []map[string]any
		r := fastRenamer(setup(t, f), &audit, owner(), &saved)
		res, err := r.Check(context.Background(), again, true)
		if err != nil || res != Unconfirmed || r.Decided(dev1) {
			t.Fatalf("res=%v err=%v decided=%v", res, err, r.Decided(dev1))
		}
		if _, still := saved[dev1]; still || saved == nil {
			t.Fatalf("the wrong owner decision must be withdrawn in the file: %v", saved)
		}
		if f.devs[dev1].Name != "ap-real" || !reflect.DeepEqual(f.puts, []string{"u=ap-real"}) {
			t.Fatalf("nothing may be undone: %q %v", f.devs[dev1].Name, f.puts)
		}
		f.staleLeft = 0
		if res, _ := r.Check(context.Background(), again, true); res != AlreadyNow || saved[dev1] != "already" || len(f.puts) != 1 {
			t.Fatalf("next pass: %v %v %v", res, saved, f.puts)
		}
		if !reflect.DeepEqual(actions(audit), []string{"unconfirmed"}) {
			t.Fatalf("audit %v", actions(audit))
		}
	})
	t.Run("owner, a real owner's name: kept, looked at once per run", func(t *testing.T) {
		f := &fake{devs: map[string]*Device{dev1: {ID: "u", MAC: dev1, Name: "Mine"}}}
		var saved map[string]string
		r := fastRenamer(setup(t, f), nil, owner(), &saved)
		for i, want := range []Result{OwnerNamed, AlreadyNow, AlreadyNow} {
			if res, _ := r.Check(context.Background(), again, true); res != want {
				t.Fatalf("pass %d: %v", i, res)
			}
		}
		if f.gets != 1 || len(f.puts) != 0 || f.devs[dev1].Name != "Mine" || saved[dev1] != "owner" {
			t.Fatalf("gets=%d puts=%v saved=%v", f.gets, f.puts, saved)
		}
	})
	t.Run("owner, already the wanted name: recorded, no write", func(t *testing.T) {
		f := &fake{devs: map[string]*Device{dev1: {ID: "u", MAC: dev1, Name: "ap-real"}}}
		var saved map[string]string
		r := fastRenamer(setup(t, f), nil, owner(), &saved)
		if res, _ := r.Check(context.Background(), again, true); res != AlreadyNow || saved[dev1] != "already" || len(f.puts) != 0 {
			t.Fatalf("%v %v %v", res, saved, f.puts)
		}
	})
}
