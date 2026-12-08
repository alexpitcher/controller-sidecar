package writeguard

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
)

// fakeRadioMist keeps one AP device with a radio_config and serves GET/PUT of
// it. mergeNested emulates a server that deep-merges nested objects (so a
// dropped leaf cannot be removed).
type fakeRadioMist struct {
	mu          sync.Mutex
	dev         map[string]any
	puts        []string
	mergeNested bool
}

func newRadioMist(rc map[string]any) *fakeRadioMist {
	d := map[string]any{"id": apDev, "mac": apMAC, "name": "ap-test", "notes": "n", "type": "ap", "modified_time": 1.0}
	if rc != nil {
		d["radio_config"] = rc
	}
	return &fakeRadioMist{dev: d}
}

func deepMerge(dst, src map[string]any) {
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				deepMerge(dm, sm)
				continue
			}
		}
		dst[k] = v
	}
}

func (f *fakeRadioMist) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	base := "/api/v1/sites/" + apSite + "/devices/" + apDev
	switch {
	case r.Method == http.MethodGet && r.URL.Path == base:
		json.NewEncoder(w).Encode(f.dev)
	case r.Method == http.MethodPut && r.URL.Path == base:
		b, _ := io.ReadAll(r.Body)
		f.puts = append(f.puts, string(b))
		var body map[string]any
		json.Unmarshal(b, &body)
		if rc, ok := body["radio_config"].(map[string]any); ok {
			if cur, ok := f.dev["radio_config"].(map[string]any); ok && f.mergeNested {
				deepMerge(cur, rc)
			} else {
				f.dev["radio_config"] = rc
			}
		}
		f.dev["modified_time"] = f.dev["modified_time"].(float64) + 1
		json.NewEncoder(w).Encode(f.dev)
	default:
		w.WriteHeader(404)
	}
}

func radioWriter(t *testing.T, f *fakeRadioMist, accept bool) *RadioWriter {
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	c, err := mist.NewClient(mist.Options{BaseURL: srv.URL, Token: "t0ken", SiteID: apSite, AllowRadioWrite: apDev})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	return &RadioWriter{R: mist.NewRadioWriter(c, apDev), Audit: filepath.Join(dir, "a.jsonl"), Backup: filepath.Join(dir, "bk"), AcceptOverrideLeft: accept}
}

func existingRC() map[string]any {
	return map[string]any{
		"band_24": map[string]any{"channel": 11.0, "bandwidth": 20.0, "power": nil},
		"band_5":  map[string]any{"channel": 157.0, "bandwidth": 40.0, "power": 12.0},
		"band_6":  map[string]any{"channel": 85.0, "bandwidth": 160.0},
	}
}

func TestRadioWriteIsAFullReadModifyWriteAndRevertsExactly(t *testing.T) {
	f := newRadioMist(existingRC())
	w := radioWriter(t, f, false)
	res := w.Do(context.Background(), RadioOp{"5", "channel", "36"}, false)
	if res.Err != nil || !res.Verified || !res.OthersUnchanged {
		t.Fatalf("%+v", res)
	}
	// the PUT carried the WHOLE radio_config, other bands untouched
	var sent struct {
		RC map[string]map[string]any `json:"radio_config"`
	}
	json.Unmarshal([]byte(f.puts[0]), &sent)
	if sent.RC["band_5"]["channel"] != 36.0 || sent.RC["band_24"]["channel"] != 11.0 || sent.RC["band_6"]["bandwidth"] != 160.0 || sent.RC["band_5"]["power"] != 12.0 {
		t.Fatalf("a partial radio_config could wipe other bands: %s", f.puts[0])
	}
	rv := w.Revert(context.Background(), res)
	if rv.Err != nil || !rv.Reverted || rv.OverrideLeft {
		t.Fatalf("%+v", rv)
	}
	got := f.dev["radio_config"].(map[string]any)["band_5"].(map[string]any)
	if got["channel"] != 157.0 {
		t.Fatalf("not restored exactly: %v", got)
	}
}

func TestRadioDryRunAndAlreadySetWriteNothing(t *testing.T) {
	f := newRadioMist(existingRC())
	w := radioWriter(t, f, false)
	if r := w.Do(context.Background(), RadioOp{"5", "channel", "36"}, true); r.Err != nil || !r.DryRun || len(f.puts) != 0 || r.Before != "157" {
		t.Fatalf("%+v puts=%v", r, f.puts)
	}
	if r := w.Do(context.Background(), RadioOp{"5", "channel", "157"}, false); r.Err != nil || !r.AlreadySet || len(f.puts) != 0 {
		t.Fatalf("%+v puts=%v", r, f.puts)
	}
}

func TestRadioRefusalsSendNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		op   RadioOp
		rc   map[string]any
		acc  bool
		want string
	}{
		"bandwidth auto is refused":  {RadioOp{"5", "bandwidth", "auto"}, existingRC(), true, "not valid for band 5"},
		"channel out of range":       {RadioOp{"24", "channel", "36"}, existingRC(), true, "1..13"},
		"bad bandwidth":              {RadioOp{"24", "bandwidth", "80"}, existingRC(), true, "not valid for band 24"},
		"unknown setting":            {RadioOp{"5", "country", "GB"}, existingRC(), true, "not allowlisted"},
		"bad band":                   {RadioOp{"7", "channel", "36"}, existingRC(), true, "band"},
		"rrm managed":                {RadioOp{"5", "channel", "36"}, map[string]any{"rrm_managed": true, "band_5": map[string]any{"channel": 36.0}}, true, "RRM"},
		"full automatic rrm":         {RadioOp{"5", "channel", "40"}, map[string]any{"full_automatic_rrm": true}, true, "RRM"},
		"no device-level, no accept": {RadioOp{"5", "channel", "36"}, nil, false, "cannot delete"},
		"new leaf, no accept":        {RadioOp{"24", "power", "10"}, map[string]any{"band_5": map[string]any{"channel": 36.0}}, false, "cannot delete"},
	} {
		f := newRadioMist(tc.rc)
		w := radioWriter(t, f, tc.acc)
		r := w.Do(context.Background(), tc.op, false)
		if r.Err == nil || !strings.Contains(r.Err.Error(), tc.want) || r.Applied || len(f.puts) != 0 {
			t.Errorf("%s: want refusal containing %q, got %+v puts=%v", name, tc.want, r, f.puts)
		}
	}
}

func TestRadioOverrideAcceptedLeavesNeutralValueAfterRevert(t *testing.T) {
	f := newRadioMist(nil) // the AP inherits everything
	w := radioWriter(t, f, true)
	res := w.Do(context.Background(), RadioOp{"5", "channel", "36"}, false)
	if res.Err != nil || !res.Verified || !res.OverrideLeft {
		t.Fatalf("%+v", res)
	}
	rv := w.Revert(context.Background(), res)
	if rv.Err != nil || !rv.Reverted || !rv.OverrideLeft {
		t.Fatalf("%+v", rv)
	}
	leaf := f.dev["radio_config"].(map[string]any)["band_5"].(map[string]any)["channel"]
	if leaf != nil {
		t.Fatalf("the leftover override must be the neutral value (null = auto), got %v", leaf)
	}
}

func TestRadioNestedMergeServerIsHandled(t *testing.T) {
	// a server that deep-merges cannot drop a leaf that did not exist before;
	// revert falls back to the neutral value and says an override is left
	f := newRadioMist(map[string]any{"band_5": map[string]any{"bandwidth": 40.0}})
	f.mergeNested = true
	w := radioWriter(t, f, true)
	res := w.Do(context.Background(), RadioOp{"5", "channel", "36"}, false)
	if res.Err != nil || !res.Verified {
		t.Fatalf("%+v", res)
	}
	rv := w.Revert(context.Background(), res)
	if rv.Err != nil || !rv.Reverted || !rv.OverrideLeft {
		t.Fatalf("%+v", rv)
	}
}

func TestRadioWriteWithoutAnAuditTrailWritesNothing(t *testing.T) {
	f := newRadioMist(existingRC())
	w := radioWriter(t, f, false)
	w.Audit = filepath.Join(t.TempDir(), "missing", "a.jsonl")
	if r := w.Do(context.Background(), RadioOp{"5", "channel", "36"}, false); r.Err == nil || len(f.puts) != 0 {
		t.Fatalf("%+v puts=%v", r, f.puts)
	}
}

// UniFi channel/power "auto" clears the device-level leaf (null) so the AP goes
// back to its RF template / device profile; the read-back may omit the null.
func TestAutoClearsTheLeafAndIsAlreadySetWhenAbsent(t *testing.T) {
	f := newRadioMist(existingRC())
	w := radioWriter(t, f, true)
	r := w.Do(context.Background(), RadioOp{"5", "channel", "auto"}, false)
	if r.Err != nil || !r.Verified || len(f.puts) != 1 || !strings.Contains(f.puts[0], `"channel":null`) {
		t.Fatalf("%+v puts=%v", r, f.puts)
	}
	f2 := newRadioMist(nil)
	w2 := radioWriter(t, f2, true)
	if r := w2.Do(context.Background(), RadioOp{"5", "channel", "auto"}, false); r.Err != nil || !r.AlreadySet || len(f2.puts) != 0 {
		t.Fatalf("an AP with no override is already automatic: %+v puts=%v", r, f2.puts)
	}
}

func TestMistRadioWriterPassesTheConnectorSuite(t *testing.T) {
	conformance.RunRadioWriter(t, func(t *testing.T) (connector.RadioWriter, string, string, string) {
		return radioWriter(t, newRadioMist(existingRC()), false).rw(), "5", "channel", "36"
	})
}

func TestWidth320IsAllowedOnSixGHzOnly(t *testing.T) {
	if err := ValidateRadio(RadioOp{Band: "6", Setting: "bandwidth", Value: "320"}); err != nil {
		t.Fatalf("6 GHz 320 MHz: %v", err)
	}
	for _, band := range []string{"24", "5"} {
		if err := ValidateRadio(RadioOp{Band: band, Setting: "bandwidth", Value: "320"}); err == nil {
			t.Fatalf("band %s must refuse 320 MHz", band)
		}
	}
}

func TestBandwidth160IsAllowedOnFiveGHz(t *testing.T) {
	for _, c := range []struct {
		band, v string
		ok      bool
	}{{"5", "160", true}, {"6", "160", true}, {"6", "320", true}, {"5", "320", false}, {"24", "160", false}} {
		err := ValidateRadio(RadioOp{Band: c.band, Setting: "bandwidth", Value: c.v})
		if (err == nil) != c.ok {
			t.Errorf("band %s bandwidth %s: ok=%v err=%v", c.band, c.v, c.ok, err)
		}
	}
}

func TestBandwidth240IsOnlyOnFiveGHz(t *testing.T) {
	for _, c := range []struct {
		band string
		ok   bool
	}{{"5", true}, {"6", false}, {"24", false}} {
		if err := ValidateRadio(RadioOp{Band: c.band, Setting: "bandwidth", Value: "240"}); (err == nil) != c.ok {
			t.Errorf("band %s 240: err=%v", c.band, err)
		}
	}
}
