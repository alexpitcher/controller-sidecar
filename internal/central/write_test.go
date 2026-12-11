package central

// The writers against centraltest's profile API, which is built from HPE's
// documentation (docs/SOURCES.md 64, 65). Never run against Aruba Central.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/central/centraltest"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

const testPrefix = "hpen-test-"

func writers(t testing.TB, f *centraltest.Fake) *Writers {
	t.Helper()
	o := options(t, f)
	o.Write = &WriteScope{ScopeID: centraltest.DeviceScopeID, WLANPrefix: testPrefix}
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	w, err := NewWriters(c, centraltest.APSerial)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestLEDWriterPassesTheConnectorSuite(t *testing.T) {
	f := centraltest.New(t, "new")
	conformance.RunLEDWriter(t, func(t *testing.T) connector.LEDWriter { return LEDWriter{writers(t, f)} })
	// the suite restores: the device has no profile of ours left, and the inherited one was never touched
	if f.FindProfile("ap-system", "sidecar-led", centraltest.DeviceScopeID) != nil {
		t.Error("the LED profile is still there after the restore")
	}
	if p := f.FindProfile("ap-system", "default", ""); p == nil || p.Body["led"] != true {
		t.Error("the library profile was changed")
	}
}

func TestRadioWriterPassesTheConnectorSuite(t *testing.T) {
	f := centraltest.New(t, "new")
	// the suite needs a radio that already carries its own value
	f.Profiles = append(f.Profiles, &centraltest.Profile{Kind: "radios", Name: "sidecar-radio", Local: true, ScopeID: centraltest.DeviceScopeID, Function: "CAMPUS_AP",
		Body: map[string]any{"name": "sidecar-radio", "device": []any{map[string]any{"radio-type": "RADIO_5G", "channel-for-5GHz": "CHAN_36", "power": "15"}}}})
	conformance.RunRadioWriter(t, func(t *testing.T) (connector.RadioWriter, string, string, string) {
		return RadioWriter{writers(t, f)}, "5", "channel", "44"
	})
	p := f.FindProfile("radios", "sidecar-radio", centraltest.DeviceScopeID)
	if p == nil || fmt.Sprint(p.Body["device"]) != "[map[channel-for-5GHz:CHAN_36 power:15 radio-type:RADIO_5G]]" {
		t.Errorf("after the restore the profile is %+v", p)
	}
}

func TestWLANWriterPassesTheConnectorSuite(t *testing.T) {
	f := centraltest.New(t, "new")
	conformance.RunWLANWriter(t, func(t *testing.T) (connector.WLANWriter, connector.WLANSpec) {
		return WLANWriter{writers(t, f)}, connector.WLANSpec{SSID: testPrefix + "suite", Hidden: true, Bands: []string{"5", "24"}, VLAN: 3900,
			Security: "wpa2-psk", PSK: "synthetic-passphrase", APID: centraltest.APSerial}
	})
	for _, p := range f.Profiles {
		if p.Local {
			t.Errorf("a local profile is left: %+v", p)
		}
	}
	if f.FindProfile("wlan-ssids", centraltest.SSID, "") == nil {
		t.Error("the existing network is gone")
	}
}

// What every write request looks like: a LOCAL profile at the one device's
// scope, for the access point function, under this project's name.
func TestEveryWriteIsALocalProfileAtTheDevicesOwnScope(t *testing.T) {
	f := centraltest.New(t, "new")
	w := writers(t, f)
	ctx := context.Background()
	if err := (LEDWriter{w}).WriteLED(ctx, false); err != nil {
		t.Fatal(err)
	}
	rw := RadioWriter{w}
	cur, err := rw.ReadRadio(ctx, "24", "power")
	if err != nil || cur.HasValue || cur.Explicit {
		t.Fatalf("%+v %v", cur, err)
	}
	if already, creates, err := rw.PlanRadio(cur, "24", "power", "9"); already || creates || err != nil {
		t.Fatalf("plan: %v %v %v", already, creates, err)
	}
	if err := rw.ApplyRadio(ctx, cur, "24", "power", "9"); err != nil {
		t.Fatal(err)
	}
	ww := WLANWriter{w}
	id, err := ww.CreateWLAN(ctx, connector.WLANSpec{SSID: testPrefix + "one", Bands: []string{"5"}, Security: "open", APID: centraltest.APSerial})
	if err != nil {
		t.Fatal(err)
	}
	writes := f.Writes()
	if len(writes) != 3 {
		t.Fatalf("%d writes", len(writes))
	}
	want := []string{"/network-config/v1alpha1/ap-system/sidecar-led", "/network-config/v1alpha1/radios/sidecar-radio", "/network-config/v1alpha1/wlan-ssids/" + id}
	for i, r := range writes {
		if r.Method != "POST" || r.Path != want[i] || len(r.Query) != 3 || r.Query.Get("object-type") != "LOCAL" ||
			r.Query.Get("scope-id") != centraltest.DeviceScopeID || r.Query.Get("device-function") != "CAMPUS_AP" {
			t.Errorf("write %d: %s %s %v", i, r.Method, r.Path, r.Query)
		}
	}
	if writes[0].Body != `{"led":false,"name":"sidecar-led"}` {
		t.Errorf("LED body %s", writes[0].Body)
	}
	if writes[1].Body != `{"device":[{"power":"9","radio-type":"RADIO_2DOT4G"}],"name":"sidecar-radio"}` {
		t.Errorf("radio body %s", writes[1].Body)
	}
	for _, p := range f.Profiles {
		if !p.Local && (p.Name == "sidecar-led" || p.Name == "sidecar-radio" || strings.HasPrefix(p.Name, testPrefix)) {
			t.Errorf("a LIBRARY profile was created: %+v", p)
		}
	}
	// put back: the device is left with nothing of ours
	if _, err := (LEDWriter{w}).RestoreLED(ctx, connector.LEDState{Saved: map[string]json.RawMessage{"profile": json.RawMessage("null")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := rw.RestoreRadio(ctx, cur, "24", "power"); err != nil {
		t.Fatal(err)
	}
	if err := ww.DeleteWLAN(ctx, id); err != nil {
		t.Fatal(err)
	}
	for _, p := range f.Profiles {
		if p.Local {
			t.Errorf("left behind: %+v", p)
		}
	}
}

// An existing Wi-Fi network (one without the test prefix: every network this
// project did not create), a library profile, another scope and a group-level
// setting are refused before anything is sent.
func TestWritesOutsideTheScopeAreRefusedBeforeAnythingIsSent(t *testing.T) {
	f := centraltest.New(t, "new")
	w := writers(t, f)
	ww := WLANWriter{w}
	ctx := context.Background()
	if _, err := w.c.tokens.Token(ctx); err != nil { // the token request is not what is counted below
		t.Fatal(err)
	}
	before := len(f.Requests())
	mustBlock := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("%s: not refused: %v", what, err)
		}
	}
	existing := centraltest.SSID // the network the access point already carries
	mustBlock("delete an existing network", ww.DeleteWLAN(ctx, existing))
	mustBlock("edit an existing network", ww.WriteWLANSetting(ctx, existing, "enabled", "false"))
	mustBlock("change an existing network's passphrase", ww.WriteWLANAuth(ctx, existing, "wpa2-psk", "synthetic-passphrase"))
	mustBlock("restore onto an existing network", ww.RestoreWLANAuth(ctx, existing, connector.WLANSettingState{Saved: json.RawMessage(`{"opmode":"OPEN"}`)}))
	_, err := ww.CreateWLAN(ctx, connector.WLANSpec{SSID: existing, Bands: []string{"5"}, APID: centraltest.APSerial})
	mustBlock("create a network without the test prefix", err)
	_, err = ww.CreateWLAN(ctx, connector.WLANSpec{SSID: testPrefix + "x", Bands: []string{"5"}, APID: centraltest.OtherSerial})
	mustBlock("create a network for another access point", err)
	_, err = ww.CreateWLAN(ctx, connector.WLANSpec{SSID: testPrefix, Bands: []string{"5"}})
	mustBlock("the bare prefix as a name", err)
	if _, err := ww.ReadWLANSetting(ctx, existing, "enabled"); !errors.Is(err, safety.ErrMutationBlocked) {
		t.Errorf("an existing network's profile is not even read by the writer: %v", err)
	}
	// settings that exist only at group level, or that could raise an alert, have no writer
	rw := RadioWriter{w}
	for _, setting := range []string{"bandwidth", "disabled"} {
		if _, err := rw.ReadRadio(ctx, "5", setting); !errors.Is(err, connector.ErrUnsupported) {
			t.Errorf("%s: %v", setting, err)
		}
		if _, _, err := rw.PlanRadio(connector.RadioState{}, "5", setting, "40"); !errors.Is(err, connector.ErrUnsupported) {
			t.Errorf("plan %s: %v", setting, err)
		}
	}
	if _, _, err := rw.PlanRadio(connector.RadioState{}, "6", "channel", "37"); !errors.Is(err, connector.ErrUnsupported) {
		t.Errorf("6 GHz channel: %v", err)
	}
	if _, _, err := rw.PlanRadio(connector.RadioState{}, "5", "channel", "37"); err == nil {
		t.Error("a channel Central does not document for the band was accepted")
	}
	mustBlock("apply a channel that is not one", rw.ApplyRadio(ctx, connector.RadioState{Saved: map[string]json.RawMessage{"profile": json.RawMessage("null")}}, "5", "channel", "37"))
	if got := len(f.Requests()); got != before {
		t.Errorf("%d requests were sent by refused operations", got-before)
	}

	// the transport itself: nothing but POST and DELETE of this project's
	// profiles at the one device's scope, whatever code asks
	q := "?object-type=LOCAL&scope-id=" + centraltest.DeviceScopeID + "&device-function=CAMPUS_AP"
	try := func(method, path, query string) error {
		req, _ := http.NewRequestWithContext(ctx, method, f.URL()+path, strings.NewReader("{}"))
		req.URL.RawQuery = strings.TrimPrefix(query, "?")
		resp, err := w.c.http.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		return err
	}
	for _, tc := range [][3]string{
		{"DELETE", "/network-config/v1alpha1/wlan-ssids/" + existing, q},                                                                               // an existing network, even at this scope
		{"POST", "/network-config/v1alpha1/wlan-ssids/" + existing, q},                                                                                 // replace it
		{"POST", "/network-config/v1alpha1/wlan-ssids/" + testPrefix + "x", ""},                                                                        // no query: a LIBRARY profile
		{"POST", "/network-config/v1alpha1/wlan-ssids/" + testPrefix + "x", "?object-type=SHARED"},                                                     // a library profile
		{"POST", "/network-config/v1alpha1/wlan-ssids/" + testPrefix + "x", strings.Replace(q, centraltest.DeviceScopeID, centraltest.SiteScopeID, 1)}, // the site: other devices
		{"POST", "/network-config/v1alpha1/radios/sidecar-radio", strings.Replace(q, "CAMPUS_AP", "ACCESS_SWITCH", 1)},
		{"POST", "/network-config/v1alpha1/radios/sidecar-radio", q + "&scope-id=" + centraltest.SiteScopeID}, // a second scope id
		{"POST", "/network-config/v1alpha1/radios/sidecar-radio", q + "&extra=1"},
		{"POST", "/network-config/v1alpha1/radios/default", q}, // the inherited profile's name
		{"DELETE", "/network-config/v1alpha1/radios/default", q},
		{"DELETE", "/network-config/v1alpha1/ap-system/default", q},
		{"POST", "/network-config/v1alpha1/device-groups", q}, // another kind of object
		{"POST", "/network-config/v1alpha1/radios/sidecar-radio/x", q},
		{"PUT", "/network-config/v1alpha1/radios/sidecar-radio", q},
		{"PATCH", "/network-config/v1alpha1/radios/sidecar-radio", q},
		{"POST", "/network-monitoring/v1/aps/" + centraltest.APSerial, q},
		{"POST", "/network-troubleshooting/v1/aps/" + centraltest.APSerial + "/reboot", ""}, // whatever the path of a reboot is, it is not one of the three
		{"POST", "/network-services/v1/firmware/upgrade", ""},
	} {
		if err := try(tc[0], tc[1], tc[2]); !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("%s %s%s was not refused by the transport: %v", tc[0], tc[1], tc[2], err)
		}
	}
	if got := len(f.Requests()); got != before {
		t.Errorf("%d refused requests reached the server", got-before)
	}
	// and the one shape it admits does get through
	if err := try("POST", "/network-config/v1alpha1/radios/sidecar-radio", q); err != nil {
		t.Errorf("the admitted shape was refused: %v", err)
	}
	// nothing that already existed changed
	for _, name := range []string{"default"} {
		if f.FindProfile("radios", name, "") == nil || f.FindProfile("ap-system", name, "") == nil {
			t.Error("an inherited profile is gone")
		}
	}
	if p := f.FindProfile("wlan-ssids", existing, ""); p == nil || p.Body["enable"] != true {
		t.Error("the existing network changed")
	}
}

// A network the access point carries but this project did not create is
// reported as served by another layer, which the guard treats as not editable.
func TestAnExistingNetworkIsFoundAsNotOurs(t *testing.T) {
	f := centraltest.New(t, "new")
	ww := WLANWriter{writers(t, f)}
	ref, ok, err := ww.FindWLAN(context.Background(), centraltest.SSID)
	if err != nil || !ok || ref.ForSite || !ref.SiteKnown {
		t.Errorf("%+v %v %v", ref, ok, err)
	}
	if _, ok, err := ww.FindWLAN(context.Background(), "synthetic-nowhere"); ok || err != nil {
		t.Errorf("%v %v", ok, err)
	}
}

func TestWriteScopeAndTheDeviceScopeID(t *testing.T) {
	f := centraltest.New(t, "new")
	ctx := context.Background()
	id, err := DeviceScopeID(ctx, client(t, f), centraltest.APSerial)
	if err != nil || id != centraltest.DeviceScopeID {
		t.Fatalf("%q %v", id, err)
	}
	// a switch, two devices, or no device: no scope id, so no writer
	f.Inventory[0]["deviceType"] = "SWITCH"
	if _, err := DeviceScopeID(ctx, client(t, f), centraltest.APSerial); err == nil {
		t.Error("a switch's scope id was accepted")
	}
	f.Inventory[0]["deviceType"] = "ACCESS_POINT"
	f.Inventory = append(f.Inventory, f.Inventory[0])
	if _, err := DeviceScopeID(ctx, client(t, f), centraltest.APSerial); err == nil {
		t.Error("two inventory rows were accepted")
	}
	f.Inventory = nil
	if _, err := DeviceScopeID(ctx, client(t, f), centraltest.APSerial); err == nil {
		t.Error("an empty inventory was accepted")
	}
	for _, bad := range []WriteScope{{ScopeID: ""}, {ScopeID: "abc"}, {ScopeID: "1 or 1"}, {ScopeID: "1", ProfilePrefix: "x"}, {ScopeID: "1", WLANPrefix: "a b"}} {
		o := options(t, f)
		o.Write = &bad
		if _, err := NewClient(o); err == nil {
			t.Errorf("scope %+v accepted", bad)
		}
	}
	if _, err := NewWriters(client(t, f), centraltest.APSerial); err == nil {
		t.Error("writers on a read-only client")
	}
	// without a test prefix no network can be written at all
	o := options(t, f)
	o.Write = &WriteScope{ScopeID: centraltest.DeviceScopeID}
	c, _ := NewClient(o)
	w, _ := NewWriters(c, centraltest.APSerial)
	if _, err := (WLANWriter{w}).CreateWLAN(ctx, connector.WLANSpec{SSID: "hpen-test-x", Bands: []string{"5"}}); !errors.Is(err, safety.ErrMutationBlocked) {
		t.Errorf("%v", err)
	}
}

// Central may refuse a profile at device scope (HPE does not say it accepts
// one): the write fails, nothing is left behind, and the error says so.
func TestCentralRefusingDeviceScopeLeavesNothing(t *testing.T) {
	f := centraltest.New(t, "new")
	f.RefuseDeviceScope = true
	w := writers(t, f)
	err := (LEDWriter{w}).WriteLED(context.Background(), false)
	var se *StatusError
	if !errors.As(err, &se) || se.Code != 400 {
		t.Fatalf("%v", err)
	}
	for _, p := range f.Profiles {
		if p.Local {
			t.Errorf("left: %+v", p)
		}
	}
}

// The dry run's lines: endpoint with its query, object, before, after, how it
// is put back. No passphrase.
func TestPlanLines(t *testing.T) {
	f := centraltest.New(t, "new")
	w := writers(t, f)
	ctx := context.Background()
	q := "?device-function=CAMPUS_AP&object-type=LOCAL&scope-id=" + centraltest.DeviceScopeID
	lines, err := LEDWriter{w}.PlanLED(ctx, false)
	if err != nil || len(lines) != 1 {
		t.Fatal(lines, err)
	}
	for _, want := range []string{"POST /network-config/v1alpha1/ap-system/sidecar-led" + q, "before: no device-scope LED profile", `after: {"led": false}`, "put back: DELETE the same path and query"} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("LED plan lacks %q: %s", want, lines[0])
		}
	}
	lines, err = RadioWriter{w}.PlanRadioLines(ctx, "5", "channel", "44")
	if err != nil || len(lines) != 1 || !strings.Contains(lines[0], "POST /network-config/v1alpha1/radios/sidecar-radio"+q) ||
		!strings.Contains(lines[0], `"channel-for-5GHz":"CHAN_44"`) || !strings.Contains(lines[0], "before: none") {
		t.Errorf("%v %v", lines, err)
	}
	lines, err = WLANWriter{w}.PlanCreateWLAN(connector.WLANSpec{SSID: testPrefix + "plan", Bands: []string{"5"}, Security: "wpa2-psk", PSK: "synthetic-passphrase", APID: centraltest.APSerial})
	if err != nil || len(lines) != 1 || strings.Contains(lines[0], "synthetic-passphrase") || !strings.Contains(lines[0], "wlan-ssids/"+testPrefix+"plan"+q) {
		t.Errorf("%v %v", lines, err)
	}
	if n := len(f.Writes()); n != 0 {
		t.Errorf("planning sent %d writes", n)
	}
}

// A passphrase never reaches an error or a formatted state.
func TestPassphraseNeverLeavesTheWriter(t *testing.T) {
	f := centraltest.New(t, "new")
	ww := WLANWriter{writers(t, f)}
	ctx := context.Background()
	const psk = "SYNTH-PASSPHRASE-77aa"
	id, err := ww.CreateWLAN(ctx, connector.WLANSpec{SSID: testPrefix + "psk", Bands: []string{"5"}, Security: "wpa2-psk", PSK: psk, APID: centraltest.APSerial})
	if err != nil {
		t.Fatal(err)
	}
	var outs []string
	st, err := ww.ReadWLANAuth(ctx, id)
	outs = append(outs, fmt.Sprintf("%v %+v", err, st.Value))
	f.Fail["/wlan-ssids/"] = 500
	for _, e := range []error{ww.WriteWLANAuth(ctx, id, "wpa2-psk", psk+"x"), ww.RestoreWLANAuth(ctx, id, st), ww.DeleteWLAN(ctx, id)} {
		if e == nil {
			t.Error("a failing Central must fail the write")
			continue
		}
		outs = append(outs, e.Error(), fmt.Sprintf("%#v", e))
	}
	_, e := ww.CreateWLAN(ctx, connector.WLANSpec{SSID: testPrefix + "short", Bands: []string{"5"}, Security: "wpa2-psk", PSK: "short"})
	outs = append(outs, fmt.Sprint(e))
	for _, o := range outs {
		if strings.Contains(o, psk) || strings.Contains(o, "short\"") {
			t.Errorf("a passphrase is in %q", o)
		}
	}
}
