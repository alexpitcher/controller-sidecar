package writeguard

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
)

const (
	apSite = "11111111-2222-3333-4444-555555555555"
	apDev  = "00000000-0000-0000-1000-aabbccddeeff"
	apMAC  = "aabbccddeeff"
)

// fakeMist models the parts of the Mist API this path touches. Behaviour knobs
// reproduce the cases the specification leaves open.
type fakeMist struct {
	mu         sync.Mutex
	dev        map[string]any // device configuration
	siteLED    map[string]any // inherited value (site setting)
	replace    bool           // PUT replaces the whole object instead of merging
	noStatsLED bool           // live stats carry no led (inherited value unknown)
	statsLag   int            // stats show the old effective state for this many reads
	puts       []string
	stats      int
}

func newFakeMist() *fakeMist {
	return &fakeMist{
		dev: map[string]any{
			"id": apDev, "mac": apMAC, "name": "ap-test", "notes": "n", "type": "ap",
			"deviceprofile_id": "p1", "map_id": "m1", "x": 1.5, "modified_time": 1.0,
		},
		siteLED: map[string]any{"enabled": true, "brightness": float64(255)},
	}
}

func (f *fakeMist) effective() map[string]any {
	if l, ok := f.dev["led"].(map[string]any); ok {
		out := map[string]any{"enabled": true, "brightness": float64(255)}
		for k, v := range l {
			out[k] = v
		}
		return out
	}
	return f.siteLED
}

func (f *fakeMist) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	base := "/api/v1/sites/" + apSite
	switch {
	case r.Method == http.MethodGet && r.URL.Path == base+"/devices":
		_ = json.NewEncoder(w).Encode([]any{f.dev})
	case r.Method == http.MethodGet && r.URL.Path == base+"/devices/"+apDev:
		_ = json.NewEncoder(w).Encode(f.dev)
	case r.Method == http.MethodGet && r.URL.Path == base+"/stats/devices/"+apDev:
		f.stats++
		eff := f.effective()
		if f.stats <= f.statsLag {
			eff = f.siteLED
		}
		out := map[string]any{"id": apDev, "led": eff}
		if f.noStatsLED {
			out["led"] = nil
		}
		_ = json.NewEncoder(w).Encode(out)
	case r.Method == http.MethodPut && r.URL.Path == base+"/devices/"+apDev:
		b, _ := io.ReadAll(r.Body)
		f.puts = append(f.puts, string(b))
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		if body["led"] == nil {
			// Observed on the real Mist API (2026-11-14): null is stored as a
			// literal null; the key is NOT deleted.
			f.dev["led"] = nil
		} else if f.replace {
			f.dev = map[string]any{"id": apDev, "mac": apMAC, "led": body["led"]}
		} else {
			f.dev["led"] = body["led"]
		}
		if mt, ok := f.dev["modified_time"].(float64); ok {
			f.dev["modified_time"] = mt + 1
		}
		_ = json.NewEncoder(w).Encode(f.dev)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func apWriter(t *testing.T, f *fakeMist) (*APWriter, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	c, err := mist.NewClient(mist.Options{BaseURL: srv.URL, Token: "t0ken", SiteID: apSite, AllowLEDWrite: apDev})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	return &APWriter{L: mist.NewLEDWriter(c, apDev), Audit: filepath.Join(dir, "audit.jsonl"), Backup: filepath.Join(dir, "bk"),
		Wait: 200 * time.Millisecond, Poll: 5 * time.Millisecond}, dir
}

func TestValidateAPAllowlist(t *testing.T) {
	for _, o := range []APOp{{KindLED, "on"}, {KindLED, "off"}} {
		if err := ValidateAP(o); err != nil {
			t.Errorf("%v: %v", o, err)
		}
	}
	for _, o := range []APOp{{"brightness", "10"}, {"name", "x"}, {"radio", "off"}, {KindLED, "dim"}, {KindLED, ""}, {KindLED, "ON"}, {"", "on"}} {
		if err := ValidateAP(o); !errors.Is(err, ErrDenied) {
			t.Errorf("%v: want ErrDenied, got %v", o, err)
		}
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	f := newFakeMist()
	w, _ := apWriter(t, f)
	res := w.Do(context.Background(), APOp{KindLED, "off"}, true)
	if res.Err != nil || !res.DryRun || res.Applied {
		t.Fatalf("%+v", res)
	}
	if !strings.Contains(res.Before, "inherited") {
		t.Errorf("before = %q", res.Before)
	}
	if len(f.puts) != 0 {
		t.Fatalf("a dry run must not PUT: %v", f.puts)
	}
	if _, err := os.Stat(w.Backup); err == nil {
		t.Error("a dry run must not write a backup")
	}
}

func TestApplyVerifyRevertWithoutOverride(t *testing.T) {
	f := newFakeMist()
	f.statsLag = 2
	w, dir := apWriter(t, f)
	res := w.Do(context.Background(), APOp{KindLED, "off"}, false)
	if res.Err != nil || !res.Applied || !res.Verified || !res.OthersUnchanged || res.HadOverride {
		t.Fatalf("%+v", res)
	}
	if en := f.dev["led"].(map[string]any)["enabled"]; en != false {
		t.Fatalf("led = %v", f.dev["led"])
	}
	if !strings.Contains(res.Effective, "after") {
		t.Errorf("effective = %q (stats lag should still be observed within the wait)", res.Effective)
	}
	if len(f.puts) != 1 || f.puts[0] != `{"led":{"enabled":false}}` {
		t.Fatalf("exactly one led PUT expected, got %v", f.puts)
	}
	// backup exists, 0600, holds the original device
	ents, _ := os.ReadDir(filepath.Join(dir, "bk"))
	if len(ents) != 1 {
		t.Fatalf("backup files: %d", len(ents))
	}
	if fi, _ := os.Stat(filepath.Join(dir, "bk", ents[0].Name())); fi.Mode().Perm() != 0o600 {
		t.Errorf("backup mode %v", fi.Mode().Perm())
	}
	rv := w.Revert(context.Background(), res)
	// Mist cannot delete the override the write created: the revert must write an
	// explicit value equal to the inherited one, say so, and never write null.
	if rv.Err != nil || !rv.Reverted || !rv.OverrideLeft {
		t.Fatalf("%+v", rv)
	}
	got, ok := f.dev["led"].(map[string]any)
	if !ok || got["enabled"] != true || got["brightness"] != float64(255) {
		t.Fatalf("revert must leave the inherited value explicitly, got %v", f.dev["led"])
	}
	for _, p := range f.puts {
		if strings.Contains(p, "null") {
			t.Fatalf("null must never be written to clear an override: %v", f.puts)
		}
	}
}

func TestRevertRestoresAnExistingOverrideExactly(t *testing.T) {
	f := newFakeMist()
	f.dev["led"] = map[string]any{"enabled": true, "brightness": float64(100)}
	w, _ := apWriter(t, f)
	res := w.Do(context.Background(), APOp{KindLED, "off"}, false)
	if res.Err != nil || !res.HadOverride || !res.Verified {
		t.Fatalf("%+v", res)
	}
	if rv := w.Revert(context.Background(), res); rv.Err != nil || !rv.Reverted {
		t.Fatalf("%+v", rv)
	}
	got := f.dev["led"].(map[string]any)
	if got["enabled"] != true || got["brightness"] != float64(100) {
		t.Fatalf("override not restored exactly: %v", got)
	}
}

// If Mist replaces the object instead of merging, the write must be reported
// as a failure naming the keys (not values) that changed.
func TestReplaceSemanticsAreDetected(t *testing.T) {
	f := newFakeMist()
	f.replace = true
	w, _ := apWriter(t, f)
	res := w.Do(context.Background(), APOp{KindLED, "off"}, false)
	if res.Err == nil || res.Verified || res.OthersUnchanged {
		t.Fatalf("a replacing PUT must fail verification: %+v", res)
	}
	for _, key := range []string{"name", "deviceprofile_id", "map_id"} {
		if !strings.Contains(res.Err.Error(), key) {
			t.Errorf("error should name the lost key %q: %v", key, res.Err)
		}
	}
	if strings.Contains(res.Err.Error(), "ap-test") {
		t.Error("error must not contain values")
	}
	if !strings.Contains(res.Err.Error(), "backup") {
		t.Error("error must point at the backup")
	}
}

// A device that already carries a literal null led key (as Mist stores it) is
// "has a device-level value": restore it as it was.
func TestExistingNullIsRestoredAsNull(t *testing.T) {
	f := newFakeMist()
	f.dev["led"] = nil
	w, _ := apWriter(t, f)
	res := w.Do(context.Background(), APOp{KindLED, "off"}, false)
	if res.Err != nil || !res.HadOverride || !strings.Contains(res.Before, "null") {
		t.Fatalf("a null key must count as present: %+v", res)
	}
	rv := w.Revert(context.Background(), res)
	if rv.Err != nil || !rv.Reverted || rv.OverrideLeft {
		t.Fatalf("%+v", rv)
	}
	if v, has := f.dev["led"]; !has || v != nil {
		t.Fatalf("the original null must be restored, got %v (present=%v)", v, has)
	}
}

// Review finding (an external review): with no device-level override and no known
// inherited value the write cannot be undone, so it must be refused BEFORE any
// PUT, in dry run too (so the operator learns it early).
func TestUnknownInheritedValueRefusesBeforeAnyPut(t *testing.T) {
	f := newFakeMist()
	f.noStatsLED = true
	w, _ := apWriter(t, f)
	res := w.Do(context.Background(), APOp{KindLED, "off"}, false)
	if res.Err == nil || !strings.Contains(res.Err.Error(), "refusing") || res.Applied || len(f.puts) != 0 {
		t.Fatalf("must refuse with zero PUTs: %+v puts=%v", res, f.puts)
	}
	if dry := w.Do(context.Background(), APOp{KindLED, "off"}, true); dry.Err == nil {
		t.Error("a dry run reports the same refusal")
	}
}

func TestAuditHasNoIdentifiersAndIsPrivate(t *testing.T) {
	f := newFakeMist()
	w, dir := apWriter(t, f)
	res := w.Do(context.Background(), APOp{KindLED, "off"}, false)
	w.Revert(context.Background(), res)
	p := filepath.Join(dir, "audit.jsonl")
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("audit file: %v %v", err, fi)
	}
	b, _ := os.ReadFile(p)
	for _, bad := range []string{apSite, apDev, apMAC, "t0ken", "ap-test"} {
		if strings.Contains(string(b), bad) {
			t.Errorf("audit log contains %q", bad)
		}
	}
	// intent (before the PUT), result, revert
	if n := strings.Count(string(b), "\n"); n != 3 {
		t.Errorf("want 3 audit lines (intent, result, revert), got %d", n)
	}
	if !strings.Contains(string(b), `"phase":"intent"`) {
		t.Error("a durable intent record must precede the change")
	}
}

func TestPolicyDenialDoesNothing(t *testing.T) {
	f := newFakeMist()
	w, _ := apWriter(t, f)
	res := w.Do(context.Background(), APOp{"brightness", "0"}, false)
	if !errors.Is(res.Err, ErrDenied) || res.Applied || len(f.puts) != 0 {
		t.Fatalf("%+v puts=%v", res, f.puts)
	}
}

func TestFindAPDeviceIDByMAC(t *testing.T) {
	f := newFakeMist()
	w, _ := apWriter(t, f)
	for _, mac := range []string{"aa:bb:cc:dd:ee:ff", "AABBCCDDEEFF", "aabbccddeeff"} {
		id, err := w.L.(*mist.LEDWriter).C.FindAPDeviceID(context.Background(), mac)
		if err != nil || id != apDev {
			t.Errorf("%s: %q %v", mac, id, err)
		}
	}
	if _, err := w.L.(*mist.LEDWriter).C.FindAPDeviceID(context.Background(), "aa:bb:cc:dd:ee:00"); err == nil {
		t.Error("an unknown MAC must not resolve")
	}
	if _, err := w.L.(*mist.LEDWriter).C.FindAPDeviceID(context.Background(), "not-a-mac"); err == nil {
		t.Error("a bad MAC must be an error")
	}
}

func TestMistLEDWriterPassesTheConnectorSuite(t *testing.T) {
	conformance.RunLEDWriter(t, func(t *testing.T) connector.LEDWriter {
		w, _ := apWriter(t, newFakeMist())
		return w.lw()
	})
}
