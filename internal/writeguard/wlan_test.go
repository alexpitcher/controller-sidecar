package writeguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
)

const (
	wlanLabIoT = "11111111-1111-4111-8111-111111111111"
	wlanProd   = "22222222-2222-4222-8222-222222222222"
	wlanOrg    = "33333333-3333-4333-8333-333333333333"
)

// fakeWLANMist serves the site's WLANs and records every write.
type fakeWLANMist struct {
	mu     sync.Mutex
	wlans  map[string]map[string]any
	writes []string
	next   int
}

func newFakeWLANMist() *fakeWLANMist {
	return &fakeWLANMist{wlans: map[string]map[string]any{
		wlanLabIoT: {"id": wlanLabIoT, "ssid": "hpen-test-edit", "enabled": true, "hide_ssid": false, "vlan_enabled": true, "vlan_id": 40.0, "bands": []any{"24"}, "for_site": true, "auth": map[string]any{"type": "psk", "psk": "TOPSECRET-PSK"}},
		wlanProd:   {"id": wlanProd, "ssid": "HomeNet", "enabled": true, "for_site": true, "auth": map[string]any{"type": "psk", "psk": "OTHER-SECRET"}},
		wlanOrg:    {"id": wlanOrg, "ssid": "Guest", "enabled": true, "for_site": false},
	}}
}

func (f *fakeWLANMist) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	base := "/api/v1/sites/" + apSite + "/wlans"
	p := r.URL.Path
	switch {
	case r.Method == "GET" && p == base+"/derived":
		var l []any
		for _, x := range f.wlans {
			l = append(l, x)
		}
		json.NewEncoder(w).Encode(l)
	case r.Method == "GET" && strings.HasPrefix(p, base+"/"):
		if x, ok := f.wlans[strings.TrimPrefix(p, base+"/")]; ok {
			json.NewEncoder(w).Encode(x)
			return
		}
		http.NotFound(w, r)
	case r.Method == "POST" && p == base:
		b, _ := io.ReadAll(r.Body)
		f.writes = append(f.writes, "POST "+p)
		var m map[string]any
		json.Unmarshal(b, &m)
		f.next++
		id := "44444444-4444-4444-8444-44444444444" + string(rune('0'+f.next))
		m["id"], m["for_site"] = id, true
		f.wlans[id] = m
		w.WriteHeader(200)
		json.NewEncoder(w).Encode(m)
	case r.Method == "PUT" && strings.HasPrefix(p, base+"/"):
		b, _ := io.ReadAll(r.Body)
		f.writes = append(f.writes, "PUT "+p)
		var m map[string]any
		json.Unmarshal(b, &m)
		x := f.wlans[strings.TrimPrefix(p, base+"/")]
		for k, v := range m {
			x[k] = v
		}
		json.NewEncoder(w).Encode(x)
	case r.Method == "DELETE" && strings.HasPrefix(p, base+"/"):
		f.writes = append(f.writes, "DELETE "+p)
		delete(f.wlans, strings.TrimPrefix(p, base+"/"))
		w.WriteHeader(200)
	default:
		w.WriteHeader(404)
	}
}

func wlanWriter(t *testing.T, f *fakeWLANMist) *WLANWriter {
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	c, err := mist.NewClient(mist.Options{BaseURL: srv.URL, Token: "t0ken", SiteID: apSite, AllowWLANWrite: true})
	if err != nil {
		t.Fatal(err)
	}
	return &WLANWriter{T: mist.NewWLANWriter(c), APDeviceID: apDev, Audit: filepath.Join(t.TempDir(), "a.jsonl")}
}

func TestLabIoTToggleIsVerifiedAndRevertsExactly(t *testing.T) {
	f := newFakeWLANMist()
	w := wlanWriter(t, f)
	ctx := context.Background()
	if r := w.Do(ctx, WLANOp{Action: "set", SSID: "hpen-test-edit", Key: "enabled", Value: "false"}, true); r.Err != nil || !r.DryRun || len(f.writes) != 0 || r.Before != "true" {
		t.Fatalf("dry run: %+v writes=%v", r, f.writes)
	}
	r := w.Do(ctx, WLANOp{Action: "set", SSID: "hpen-test-edit", Key: "enabled", Value: "false"}, false)
	if r.Err != nil || !r.Verified || f.wlans[wlanLabIoT]["enabled"] != false {
		t.Fatalf("%+v", r)
	}
	rv := w.Revert(ctx, r)
	if rv.Err != nil || !rv.Reverted || f.wlans[wlanLabIoT]["enabled"] != true {
		t.Fatalf("%+v", rv)
	}
	// the VLAN and bands can be changed too, and the pre-shared key never moves
	if r := w.Do(ctx, WLANOp{Action: "set", SSID: "hpen-test-edit", Key: "vlan_id", Value: "3901"}, false); r.Err != nil || !r.Verified {
		t.Fatalf("%+v", r)
	}
	if f.wlans[wlanLabIoT]["auth"].(map[string]any)["psk"] != "TOPSECRET-PSK" {
		t.Fatal("the pre-shared key must be untouched")
	}
}

func TestWLANRefusalsSendNothing(t *testing.T) {
	f := newFakeWLANMist()
	w := wlanWriter(t, f)
	ctx := context.Background()
	for name, o := range map[string]WLANOp{
		"another production SSID":   {Action: "set", SSID: "HomeNet", Key: "enabled", Value: "false"},
		"auth is not editable":      {Action: "set", SSID: "hpen-test-edit", Key: "auth", Value: "x"},
		"bad key":                   {Action: "set", SSID: "hpen-test-edit", Key: "ssid", Value: "x"},
		"bad value":                 {Action: "set", SSID: "hpen-test-edit", Key: "enabled", Value: "maybe"},
		"vlan out of range":         {Action: "set", SSID: "hpen-test-edit", Key: "vlan_id", Value: "5000"},
		"create on a prod vlan":     {Action: "create", SSID: "hpen-test-a", VLAN: 40, Band: "5"},
		"create without the prefix": {Action: "create", SSID: "Lab", VLAN: 3901, Band: "5"},
		"delete a production SSID":  {Action: "delete", SSID: "production-ssid"},
		"unknown action":            {Action: "rename", SSID: "production-ssid"},
	} {
		if r := w.Do(ctx, o, false); r.Err == nil || r.Applied {
			t.Errorf("%s must be refused: %+v", name, r)
		}
	}
	if r := w.Do(ctx, WLANOp{Action: "set", SSID: "hpen-test-edit", Key: "max_num_clients", Value: "10"}, false); r.Err == nil || !strings.Contains(r.Err.Error(), "no explicit") {
		t.Errorf("a key with no explicit previous value cannot be restored exactly: %+v", r)
	}
	if len(f.writes) != 0 {
		t.Fatalf("refusals must send nothing: %v", f.writes)
	}
}

func TestOrganisationWLANIsRefusedWithAReason(t *testing.T) {
	f := newFakeWLANMist()
	f.wlans[wlanOrg]["ssid"] = "hpen-test-org" // an org-level WLAN that happens to carry a test name
	w := wlanWriter(t, f)
	r := w.Do(context.Background(), WLANOp{Action: "set", SSID: "hpen-test-org", Key: "enabled", Value: "false"}, false)
	if r.Err == nil || !strings.Contains(r.Err.Error(), "organisation template") || len(f.writes) != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestTestSSIDCreateRevertAndDeleteAreGuarded(t *testing.T) {
	f := newFakeWLANMist()
	w := wlanWriter(t, f)
	ctx := context.Background()
	r := w.Do(ctx, WLANOp{Action: "create", SSID: "hpen-test-iot", VLAN: 3901, Band: "5"}, false)
	if r.Err != nil || !r.Verified || r.ID == "" {
		t.Fatalf("%+v", r)
	}
	made := f.wlans[r.ID]
	if made["hide_ssid"] != true || made["vlan_id"] != 3901.0 || made["auth"].(map[string]any)["type"] != "open" || made["apply_to"] != "aps" {
		t.Fatalf("a test SSID is hidden, open, on a test VLAN and on one AP: %v", made)
	}
	if rv := w.Revert(ctx, r); rv.Err != nil || !rv.Reverted {
		t.Fatalf("%+v", rv)
	}
	if _, still := f.wlans[r.ID]; still {
		t.Fatal("the test WLAN must be gone")
	}
	// delete by name works for test SSIDs only, and a second create after delete is fine
	r2 := w.Do(ctx, WLANOp{Action: "create", SSID: "hpen-test-two", VLAN: 3902, Band: "24"}, false)
	if r2.Err != nil {
		t.Fatalf("%+v", r2)
	}
	if d := w.Do(ctx, WLANOp{Action: "delete", SSID: "hpen-test-two"}, false); d.Err != nil || !d.Verified {
		t.Fatalf("%+v", d)
	}
	// a production SSID can never be deleted, even by id through the client
	if err := w.T.(*mist.WLANWriter).C.DeleteWLAN(ctx, wlanLabIoT); err == nil {
		t.Fatal("the transport must refuse a DELETE of an unregistered WLAN")
	}
	if err := w.T.(*mist.WLANWriter).C.PutWLAN(ctx, wlanProd, []byte(`{"enabled":false}`)); err == nil {
		t.Fatal("the transport must refuse a PUT of an unregistered WLAN")
	}
	if f.wlans[wlanProd]["enabled"] != true || f.wlans[wlanLabIoT]["id"] == nil {
		t.Fatal("production WLANs must be untouched")
	}
}

func TestWLANTransportBodyShapes(t *testing.T) {
	ok := []string{`{"enabled":false}`, `{"vlan_id":3901,"vlan_enabled":true}`, `{"bands":["24","5"]}`, `{"hide_ssid":true,"max_num_clients":5}`}
	bad := []string{`{"auth":{"psk":"x"}}`, `{"ssid":"x"}`, `{"vlan_id":0}`, `{"bands":["9"]}`, `{}`, `{"enabled":"yes"}`, `{"apply_to":"site"}`}
	for _, b := range ok {
		if !mist.ValidWLANEditBody([]byte(b)) {
			t.Errorf("should be allowed: %s", b)
		}
	}
	for _, b := range bad {
		if mist.ValidWLANEditBody([]byte(b)) {
			t.Errorf("must be refused: %s", b)
		}
	}
	good := `{"ssid":"hpen-test-a","enabled":true,"hide_ssid":true,"vlan_enabled":true,"vlan_id":3901,"bands":["5"],"apply_to":"aps","ap_ids":["` + apDev + `"],"auth":{"type":"open"}}`
	if !mist.ValidWLANCreateBody([]byte(good)) {
		t.Fatal("a proper test WLAN must be allowed")
	}
	for _, mut := range []func(string) string{
		func(s string) string { return strings.Replace(s, `"hide_ssid":true`, `"hide_ssid":false`, 1) },
		func(s string) string { return strings.Replace(s, `3901`, `40`, 1) },
		func(s string) string { return strings.Replace(s, `"open"`, `"psk"`, 1) },
		func(s string) string { return strings.Replace(s, `"aps"`, `"site"`, 1) },
		func(s string) string { return strings.Replace(s, `hpen-test-a`, `production-ssid`, 1) },
		func(s string) string { return strings.Replace(s, `}`, `,"portal":{}}`, 1) },
	} {
		if mist.ValidWLANCreateBody([]byte(mut(good))) {
			t.Errorf("must be refused: %s", mut(good))
		}
	}
}

func labWriter(t *testing.T, f *fakeWLANMist) *WLANWriter {
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	c, err := mist.NewClient(mist.Options{BaseURL: srv.URL, Token: "t0ken", SiteID: apSite, AllowWLANWrite: true, LabWLAN: true})
	if err != nil {
		t.Fatal(err)
	}
	return &WLANWriter{T: mist.NewWLANWriter(c), APDeviceID: apDev, Audit: filepath.Join(t.TempDir(), "a.jsonl"), Lab: true}
}

func TestLabAPAcceptsAnySSIDButStaysOpenAndOnOneAP(t *testing.T) {
	f := newFakeWLANMist()
	w := labWriter(t, f)
	ctx := context.Background()
	r := w.Do(ctx, WLANOp{Action: "create", SSID: "LabNet", Bands: []string{"5", "24"}, Hide: false}, false)
	if r.Err != nil || !r.Verified {
		t.Fatalf("%+v", r)
	}
	made := f.wlans[r.ID]
	if made["hide_ssid"] != false || made["apply_to"] != "aps" || made["auth"].(map[string]any)["type"] != "open" {
		t.Fatalf("%v", made)
	}
	if made["vlan_enabled"] != false {
		t.Fatalf("no VLAN requested: vlan_enabled must be an explicit false, got %v", made["vlan_enabled"])
	}
	// disable (the managed-mode answer to UniFi removing a WLAN), then re-enable
	if d := w.Do(ctx, WLANOp{Action: "set", SSID: "LabNet", Key: "enabled", Value: "false"}, false); d.Err != nil || !d.Verified || f.wlans[r.ID]["enabled"] != false {
		t.Fatalf("%+v", d)
	}
	// a lab AP still cannot carry a PSK through this path, edit auth, or delete by action
	if d := w.Do(ctx, WLANOp{Action: "delete", SSID: "LabNet"}, false); d.Err == nil {
		t.Fatal("delete is refused")
	}
	if d := w.Do(ctx, WLANOp{Action: "set", SSID: "LabNet", Key: "auth", Value: "x"}, false); d.Err == nil {
		t.Fatal("auth is not editable")
	}
	// the same call on a client WITHOUT lab mode is refused by the transport
	prod := wlanWriter(t, f)
	prod.Lab = true // the writer says lab, the transport does not
	if p := prod.Do(ctx, WLANOp{Action: "create", SSID: "Another", Bands: []string{"5"}}, false); p.Err == nil {
		t.Fatalf("the transport must refuse a non-test create when LabWLAN is off: %+v", p)
	}
	// an organisation-template WLAN is still refused, lab or not
	if c := w.Do(ctx, WLANOp{Action: "set", SSID: "Guest", Key: "enabled", Value: "false"}, false); c.Err == nil {
		t.Fatalf("org-template WLANs are refused: %+v", c)
	}
}

func TestLabWPA2PSKCreateSendsPSKAndNeverAuditsIt(t *testing.T) {
	f := newFakeWLANMist()
	w := labWriter(t, f)
	const pass = "SYNTHETIC-PASS-1234"
	r := w.Do(context.Background(), WLANOp{Action: "create", SSID: "LabSecure", Bands: []string{"5"}, VLAN: 3901, PSK: pass}, false)
	if r.Err != nil || !r.Verified {
		t.Fatalf("%+v", r)
	}
	auth := f.wlans[r.ID]["auth"].(map[string]any)
	if auth["type"] != "psk" || auth["psk"] != pass {
		t.Fatalf("auth = %v", auth)
	}
	b, _ := os.ReadFile(w.Audit)
	if strings.Contains(string(b), pass) || strings.Contains(fmt.Sprintf("%v %+v", r.Op, r.Op), pass) {
		t.Fatal("the passphrase leaked into the audit log or the operation text")
	}
	for _, bad := range []string{"short", strings.Repeat("a", 64), "pass\nword12"} {
		if d := w.Do(context.Background(), WLANOp{Action: "create", SSID: "LabX", Bands: []string{"5"}, PSK: bad}, false); d.Err == nil {
			t.Fatalf("passphrase %q must be refused", bad)
		}
	}
}

func TestLabWPA3AndTransitionPairwiseSets(t *testing.T) {
	for sec, want := range map[string]string{"wpa2-psk": "wpa2-ccmp", "wpa2-wpa3-psk": "wpa2-ccmp,wpa3", "wpa3-psk": "wpa3"} {
		f := newFakeWLANMist()
		w := labWriter(t, f)
		r := w.Do(context.Background(), WLANOp{Action: "create", SSID: "S-" + sec, Bands: []string{"5", "6"}, PSK: "SYNTHETIC-PASS-1234", Security: sec}, false)
		if r.Err != nil {
			t.Fatalf("%s: %v", sec, r.Err)
		}
		var parts []string
		for _, x := range f.wlans[r.ID]["auth"].(map[string]any)["pairwise"].([]any) {
			parts = append(parts, x.(string))
		}
		got := strings.Join(parts, ",")
		if got != want {
			t.Fatalf("%s: pairwise %s, want %s", sec, got, want)
		}
	}
	w := labWriter(t, newFakeWLANMist())
	if r := w.Do(context.Background(), WLANOp{Action: "create", SSID: "X", Bands: []string{"5"}, PSK: "SYNTHETIC-PASS-1234", Security: "wpa1-tkip"}, false); r.Err == nil {
		t.Fatal("WPA1/TKIP must be refused")
	}
}

func TestLabAuthEditChangesPassphraseAndNeverAuditsIt(t *testing.T) {
	f := newFakeWLANMist()
	w := labWriter(t, f)
	ctx := context.Background()
	const old, nw = "SYNTHETIC-OLD-1111", "SYNTHETIC-NEW-2222"
	r := w.Do(ctx, WLANOp{Action: "create", SSID: "LabSecure", Bands: []string{"5"}, PSK: old, Security: "wpa2-psk"}, false)
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	e := w.Do(ctx, WLANOp{Action: "set", SSID: "LabSecure", Key: "auth", PSK: nw, Security: "wpa2-wpa3-psk"}, false)
	if e.Err != nil || !e.Verified {
		t.Fatalf("%+v", e)
	}
	auth := f.wlans[r.ID]["auth"].(map[string]any)
	if auth["psk"] != nw {
		t.Fatalf("auth = %v", auth)
	}
	b, _ := os.ReadFile(w.Audit)
	if strings.Contains(string(b), old) || strings.Contains(string(b), nw) {
		t.Fatal("a passphrase reached the audit log")
	}
	if bad := w.Do(ctx, WLANOp{Action: "set", SSID: "LabSecure", Key: "auth", PSK: "short", Security: "wpa2-psk"}, false); bad.Err == nil {
		t.Fatal("short passphrase must be refused")
	}
}

func TestLabVLANEditOnAWLANCreatedWithoutAVLAN(t *testing.T) {
	f := newFakeWLANMist()
	w := labWriter(t, f)
	ctx := context.Background()
	r := w.Do(ctx, WLANOp{Action: "create", SSID: "LabV", Bands: []string{"5"}}, false)
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	for _, k := range [][2]string{{"vlan_id", "3901"}, {"vlan_enabled", "true"}} {
		if d := w.Do(ctx, WLANOp{Action: "set", SSID: "LabV", Key: k[0], Value: k[1]}, false); d.Err != nil || !d.Verified {
			t.Fatalf("%v: %+v", k, d)
		}
	}
}

func TestProductionSSIDScopeTouchesOnlyWhatItCreated(t *testing.T) {
	f := newFakeWLANMist()
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	c, err := mist.NewClient(mist.Options{BaseURL: srv.URL, Token: "t0ken", SiteID: apSite, AllowWLANWrite: true, LabWLAN: true})
	if err != nil {
		t.Fatal(err)
	}
	w := &WLANWriter{T: mist.NewWLANWriter(c), APDeviceID: apDev, Audit: filepath.Join(t.TempDir(), "a.jsonl"), Lab: true, SSIDPrefix: "hpen-test-", OwnedPath: t.TempDir() + "/owned.json"}
	ctx := context.Background()
	// a real Mist network (HomeNet) is never edited or deleted
	for _, o := range []WLANOp{
		{Action: "set", SSID: "HomeNet", Key: "enabled", Value: "false"},
		{Action: "set", SSID: "HomeNet", Key: "auth", Security: "wpa2-psk", PSK: "12345678"},
		{Action: "delete", SSID: "HomeNet"},
	} {
		if r := w.Do(ctx, o, true); !errors.Is(r.Err, ErrDenied) {
			t.Errorf("%+v: want ErrDenied, got %v", o, r.Err)
		}
	}
	// creating one with the name of a real network is refused too (it exists)
	if r := w.Do(ctx, WLANOp{Action: "create", SSID: "HomeNet", Bands: []string{"5"}}, false); r.Err == nil || r.Applied {
		t.Fatalf("must not touch an existing network: %+v", r)
	}
	if len(f.writes) != 0 {
		t.Fatalf("writes to a real network: %v", f.writes)
	}
	// a new, non-test name is created, and only then may it be edited
	if r := w.Do(ctx, WLANOp{Action: "set", SSID: "Guest2", Key: "enabled", Value: "false"}, true); !errors.Is(r.Err, ErrDenied) {
		t.Fatalf("a network that is not ours yet: %v", r.Err)
	}
	if r := w.Do(ctx, WLANOp{Action: "create", SSID: "Guest2", Bands: []string{"5"}, Hide: false}, false); r.Err != nil || !r.Verified {
		t.Fatalf("create: %+v", r)
	}
	if r := w.Do(ctx, WLANOp{Action: "set", SSID: "Guest2", Key: "enabled", Value: "false"}, false); r.Err != nil || !r.Verified {
		t.Fatalf("an owned network must be editable: %+v", r)
	}
}

func TestSettingTheValueAlreadyThereWritesNothing(t *testing.T) {
	f := newFakeWLANMist()
	w := wlanWriter(t, f)
	ctx := context.Background()
	for _, o := range []WLANOp{
		{Action: "set", SSID: "hpen-test-edit", Key: "bands", Value: "24"},     // list
		{Action: "set", SSID: "hpen-test-edit", Key: "vlan_id", Value: "40"},   // number
		{Action: "set", SSID: "hpen-test-edit", Key: "enabled", Value: "true"}, // bool
	} {
		r := w.Do(ctx, o, false)
		if r.Err != nil || !r.Verified || r.Applied {
			t.Fatalf("%+v: %+v", o, r)
		}
	}
	if len(f.writes) != 0 {
		t.Fatalf("a no-op sent %v", f.writes)
	}
}

func TestProductionDeleteWorksOnlyForWhatThisServiceCreated(t *testing.T) {
	f := newFakeWLANMist()
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	c, err := mist.NewClient(mist.Options{BaseURL: srv.URL, Token: "t0ken", SiteID: apSite, AllowWLANWrite: true, LabWLAN: true})
	if err != nil {
		t.Fatal(err)
	}
	w := &WLANWriter{T: mist.NewWLANWriter(c), APDeviceID: apDev, Audit: filepath.Join(t.TempDir(), "a.jsonl"), Lab: true, SSIDPrefix: "hpen-test-", OwnedPath: t.TempDir() + "/owned.json"}
	ctx := context.Background()
	if r := w.Do(ctx, WLANOp{Action: "delete", SSID: "HomeNet"}, false); !errors.Is(r.Err, ErrDenied) {
		t.Fatalf("a real network must not be deleted: %+v", r)
	}
	if r := w.Do(ctx, WLANOp{Action: "create", SSID: "Guest3", Bands: []string{"5"}}, false); r.Err != nil {
		t.Fatalf("create: %+v", r)
	}
	if r := w.Do(ctx, WLANOp{Action: "delete", SSID: "Guest3"}, false); r.Err != nil || !r.Verified {
		t.Fatalf("delete of a network this service created: %+v", r)
	}
	// a lab AP (no owned file) still only disables
	lab := &WLANWriter{T: mist.NewWLANWriter(c), APDeviceID: apDev, Audit: filepath.Join(t.TempDir(), "b.jsonl"), Lab: true}
	if r := lab.Do(ctx, WLANOp{Action: "delete", SSID: "hpen-test-x"}, true); !errors.Is(r.Err, ErrDenied) {
		t.Fatalf("lab delete must stay refused: %+v", r)
	}
}

// D-122: a network handed to UniFi is created at site level only after the
// organisation template stopped serving it, and is then ours to edit.
func TestTakeoverCreatesOnlyAfterTheOrganisationTemplateLetsGo(t *testing.T) {
	f := newFakeWLANMist()
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	c, err := mist.NewClient(mist.Options{BaseURL: srv.URL, Token: "t0ken", SiteID: apSite, AllowWLANWrite: true, LabWLAN: true})
	if err != nil {
		t.Fatal(err)
	}
	w := &WLANWriter{T: mist.NewWLANWriter(c), APDeviceID: apDev, Audit: filepath.Join(t.TempDir(), "a.jsonl"), Lab: true, SSIDPrefix: "hpen-test-", OwnedPath: t.TempDir() + "/owned.json", Takeover: map[string]bool{"Guest": true}}
	ctx := context.Background()
	op := WLANOp{Action: "create", SSID: "Guest", Bands: []string{"5"}, Security: "wpa2-psk", PSK: "12345678"}
	// the template (for_site=false) still serves Guest: nothing is written
	if r := w.Do(ctx, op, false); !errors.Is(r.Err, ErrOrgTemplateStillServes) || r.Applied || len(f.writes) != 0 {
		t.Fatalf("must wait: %+v writes=%v", r, f.writes)
	}
	// a name that is NOT handed over keeps the old refusal
	if r := w.Do(ctx, WLANOp{Action: "create", SSID: "HomeNet", Bands: []string{"5"}}, false); r.Err == nil || errors.Is(r.Err, ErrOrgTemplateStillServes) || len(f.writes) != 0 {
		t.Fatalf("HomeNet: %+v", r)
	}
	// the template lets go
	f.mu.Lock()
	delete(f.wlans, wlanOrg)
	f.mu.Unlock()
	if r := w.Do(ctx, op, false); r.Err != nil || !r.Applied {
		t.Fatalf("create after detach: %+v", r)
	}
	if r := w.Do(ctx, WLANOp{Action: "set", SSID: "Guest", Key: "enabled", Value: "false"}, false); r.Err != nil || !r.Verified {
		t.Fatalf("an adopted network must be editable: %+v", r)
	}
}

func TestMistWLANWriterPassesTheConnectorSuite(t *testing.T) {
	conformance.RunWLANWriter(t, func(t *testing.T) (connector.WLANWriter, connector.WLANSpec) {
		return labWriter(t, newFakeWLANMist()).tw(), connector.WLANSpec{SSID: "conf-net", Bands: []string{"24"}, Hidden: true,
			Security: "wpa2-psk", PSK: "conformance-pass", APID: apDev}
	})
}

// The guard's own prefix constant and the vendor's must agree.
func TestSSIDPrefixMatchesTheVendor(t *testing.T) {
	if TestSSIDPrefix != mist.TestSSIDPrefix {
		t.Fatalf("%q vs %q", TestSSIDPrefix, mist.TestSSIDPrefix)
	}
}

// A guard built without a transport writes nothing and says so.
func TestAGuardWithoutATransportRefuses(t *testing.T) {
	ctx := context.Background()
	if r := (&APWriter{}).Do(ctx, APOp{Kind: KindLED, Value: "on"}, false); !errors.Is(r.Err, ErrNoTransport) {
		t.Fatalf("%+v", r)
	}
	if r := (&RadioWriter{}).Do(ctx, RadioOp{Band: "5", Setting: "channel", Value: "36"}, false); !errors.Is(r.Err, ErrNoTransport) {
		t.Fatalf("%+v", r)
	}
	if r := (&WLANWriter{}).Do(ctx, WLANOp{Action: "create", SSID: "hpen-test-x"}, false); !errors.Is(r.Err, ErrNoTransport) {
		t.Fatalf("%+v", r)
	}
}
