package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/central"
	"github.com/alexpitcher/controller-sidecar/internal/central/centraltest"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

func centralSettings(t *testing.T, f *centraltest.Fake, serial string) connector.Settings {
	t.Helper()
	s := connector.Settings{"base_url": f.URL(), "api": f.API, "client_id": centraltest.ClientID, "secret": centraltest.ClientCred + "\n", "serial": serial,
		"include_names": "true"}
	if f.API == "new" {
		s["token_url"] = f.TokenURL()
		return s
	}
	seed := filepath.Join(f.Dir, "refresh-token")
	if err := os.WriteFile(seed, []byte(centraltest.SeedRefresh+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s["refresh_token_ref"], s["token_state_file"] = "file:"+seed, filepath.Join(f.Dir, "central-token.json")
	return s
}

// probe-ap prints counts, radio settings and, with -shapes, key names and
// value types: nothing that names the access point, a network or a client.
func TestProbeAPPrintsNoIdentifier(t *testing.T) {
	ctx := context.Background()
	for _, api := range []string{"new", "classic"} {
		f := centraltest.New(t, api)
		r, err := connector.NewAP(ctx, central.VendorAP, centralSettings(t, f, centraltest.APSerial))
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := probeAP(ctx, r, true, &out); err != nil {
			t.Fatal(err)
		}
		got := out.String()
		for _, want := range []string{"central-ap: model AP-635, bands", "persona: U6-Enterprise (U6ENT)", "Wi-Fi networks: 2", "clients: 3 (2.4 GHz: 1, 5 GHz: 1, 6 GHz: 1)", "--- AP details"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: output lacks %q:\n%s", api, want, got)
			}
		}
		shape := map[string]string{
			"new":     "$.items[].radioMacAddress string:text",
			"classic": "$.radios[].radio_name string:text",
		}[api]
		if !strings.Contains(got, shape) {
			t.Errorf("%s: shapes lack %q:\n%s", api, shape, got)
		}
		for _, never := range []string{centraltest.APSerial, centraltest.APName, centraltest.APIP, centraltest.SSID, centraltest.GuestSSID, centraltest.HostName,
			centraltest.ClientIP, centraltest.Client5, centraltest.BSSID5, centraltest.Radio5, centraltest.ClientCred, centraltest.SeedRefresh, "SYNTH-ACCESS", "synthetic-user", "synthetic-group"} {
			if strings.Contains(strings.ToLower(got), strings.ToLower(never)) {
				t.Errorf("%s: %q is in the output", api, never)
			}
		}
		if w := f.Writes(); len(w) != 0 {
			t.Errorf("%s: probe-ap sent %+v", api, w)
		}
	}
}

func TestShapeKeysThatCouldBeIdentifiersAreMasked(t *testing.T) {
	lines := strings.Join(typedShapeLines(map[string]any{
		"02:00:00:c1:00:05": map[string]any{"snr": 1.0}, "CNSYNTHAP01": "x", "Guest Network": "y", "channel": "36", "bandwidth": "20 MHz", "power": "13.5", "name": ""}), "\n")
	for _, want := range []string{"$.*.snr number", "$.* string:text", "$.channel string:whole number", "$.bandwidth string:number then a unit", "$.power string:number", "$.name string:empty"} {
		if !strings.Contains(lines, want) {
			t.Errorf("lacks %q:\n%s", want, lines)
		}
	}
	for _, never := range []string{"02:00", "CNSYNTH", "Guest"} {
		if strings.Contains(lines, never) {
			t.Errorf("%q is in the shapes", never)
		}
	}
}

// A reply the reader cannot parse is the one whose shape is wanted: the
// shapes are printed although identify failed.
func TestProbeAPPrintsShapesWhenTheReaderCannotParse(t *testing.T) {
	ctx := context.Background()
	f := centraltest.New(t, "new")
	raw, _ := json.Marshal(f.AP)
	var ap map[string]any
	json.Unmarshal(raw, &ap)
	f.AP = map[string]any{"items": []any{ap}, "count": 1} // not the documented top level: no model at the top
	r, err := connector.NewAP(ctx, central.VendorAP, centralSettings(t, f, centraltest.APSerial))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := probeAP(ctx, r, true, &out); err == nil {
		t.Fatal("a reply without a model must fail identify")
	}
	got := out.String()
	for _, want := range []string{"identify failed:", "--- AP details", "$ object", "$.items array(non-empty)", "$.items[].radios[].band string:number then a unit", "$.items[].uptimeInMillis number"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	for _, never := range []string{centraltest.APSerial, centraltest.APName, centraltest.APIP, centraltest.SSID, centraltest.Radio5} {
		if strings.Contains(got, never) {
			t.Errorf("%q is in the output", never)
		}
	}
	if n := len(f.Requests()); n != 7 { // token, identify, five shape reads
		t.Errorf("%d requests", n)
	}
	if firstBytesClass([]byte("  <html>")) != "'<' (markup: an HTML or XML page)" || firstBytesClass(nil) != "nothing (an empty body)" {
		t.Error("firstBytesClass")
	}
}

// settings.stream turns the Central reader's streaming on (new Central only);
// the service then reads the reader often and the reader reads Central at the
// poll interval. Built from documentation: the fake stream is not Central.
func TestCentralStreamSetting(t *testing.T) {
	ctx := context.Background()
	f := centraltest.New(t, "new")
	s := centralSettings(t, f, centraltest.APSerial)
	r, err := connector.NewAP(ctx, central.VendorAP, s)
	if err != nil {
		t.Fatal(err)
	}
	if got := streamInterval(central.VendorAP, r, 30*time.Minute); got != 30*time.Minute {
		t.Errorf("without settings.stream the service reads every %s", got)
	}
	s["stream"] = "true"
	r, err = connector.NewAP(ctx, central.VendorAP, s)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(ctx)
	if got := streamInterval(central.VendorAP, r, 30*time.Minute); got != streamRead {
		t.Errorf("a streaming reader is read every %s, want %s", got, streamRead)
	}
	if cr := r.(*central.APReader); cr.RESTEvery != 30*time.Minute {
		t.Errorf("the reader reads REST every %s, want the poll interval", cr.RESTEvery)
	}
	out, err := probeStreamWhenConnected(t, r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "stream ap-events: connected now: true") || !strings.Contains(out.String(), "stream clients-events: connected now: true") {
		t.Errorf("probe-ap -stream printed:\n%s", out.String())
	}
	for _, q := range f.Requests() {
		if strings.Contains(q.Path, "/aps") || strings.Contains(q.Path, "/clients") && !strings.HasSuffix(q.Path, "-events") {
			t.Errorf("probe-ap -stream read %s", q.Path)
		}
	}
	s["stream"] = "yes"
	if _, err := connector.NewAP(ctx, central.VendorAP, s); err == nil {
		t.Error(`settings.stream: "yes" was accepted`)
	}
	c := centraltest.New(t, "classic")
	cs := centralSettings(t, c, centraltest.APSerial)
	cs["stream"] = "true"
	if _, err := connector.NewAP(ctx, central.VendorAP, cs); err == nil {
		t.Error("streaming was accepted for Classic Central")
	}
}

// The streaming subscriber id is made once and kept in the state directory.
func TestCentralSubscriberIDIsKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "central-subscriber-id")
	a, err := centralSubscriberID(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := centralSubscriberID(path)
	if err != nil || a != b || len(a) != 36 {
		t.Errorf("subscriber id %q then %q (%v)", a, b, err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the id file: %v", err)
	}
}

func TestCentralSwitchStreamSetting(t *testing.T) {
	ctx := context.Background()
	f := centraltest.New(t, "new")
	s := centralSettings(t, f, centraltest.SwitchSerial)
	s["stream"] = "true"
	r, err := connector.NewSwitch(ctx, central.VendorSwitch, s)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(ctx)
	if got := streamInterval(central.VendorSwitch, r, 30*time.Minute); got != streamRead {
		t.Errorf("a streaming switch reader is read every %s, want %s", got, streamRead)
	}
	out, err := probeStreamWhenConnected(t, r)
	if err != nil || !strings.Contains(out.String(), "stream switch-events: connected now: true") {
		t.Errorf("probe-switch -stream: %v\n%s", err, out.String())
	}
	if n := f.Count("/switches"); n != 0 {
		t.Errorf("probe-switch -stream made %d REST read(s)", n)
	}
}

// probeStreamWhenConnected runs the stream probe and ends it, as an operator's
// interrupt would, once the reader says its streams are connected: the test
// waits on that, not on a length of time.
func probeStreamWhenConnected(t *testing.T, r any) (*bytes.Buffer, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- probeStream(ctx, r, time.Minute, &out) }()
	connected := r.(interface{ StreamConnected() bool }).StreamConnected
	for end := time.Now().Add(20 * time.Second); !connected(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the streams never connected")
		}
	}
	cancel()
	err := <-done
	return &out, err
}
