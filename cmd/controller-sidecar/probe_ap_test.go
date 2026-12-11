package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
