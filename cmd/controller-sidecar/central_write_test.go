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
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// centralConfig is a config whose one device is the fake Central's access
// point (new Central); extra is further settings lines.
func centralConfig(t *testing.T, f *centraltest.Fake, extra string) *config.Config {
	t.Helper()
	cred := filepath.Join(f.Dir, "client-secret")
	os.WriteFile(cred, []byte(centraltest.ClientCred+"\n"), 0o600)
	ex, _ := os.ReadFile("../../config.lab.example.yaml")
	src := string(ex)
	a, z := strings.Index(src, "sources:"), strings.Index(src, "polling:")
	src = src[:a] + "sources:\n  devices:\n    - type: central-ap\n      enabled: true\n      base_url: \"" + f.URL() + "\"\n      credential_ref: \"file:" + cred + "\"\n" +
		"      settings:\n        api: \"new\"\n        client_id: \"" + centraltest.ClientID + "\"\n        serial: \"" + centraltest.APSerial + "\"\n        token_url: \"" + f.TokenURL() + "\"\n" + extra + src[z:]
	p := filepath.Join(f.Dir, "config.yaml")
	if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

const centralWritable = "        write_serial: \"" + centraltest.APSerial + "\"\n"

func apWriteOptsFor(f *centraltest.Fake, set string, apply bool) apWriteOpts {
	return apWriteOpts{Type: central.VendorAP, Set: set, Apply: apply, AuditLog: filepath.Join(f.Dir, "audit.jsonl"), BackupDir: filepath.Join(f.Dir, "backup"), RevertAfter: 1}
}

// An access point entry that names no write_serial can only be read: the
// writers are refused before Central is asked anything about writing.
func TestCentralEntryWithoutWriteSerialIsNeverWritten(t *testing.T) {
	f := centraltest.New(t, "new")
	var out bytes.Buffer
	for _, extra := range []string{"", "        write_serial: \"" + centraltest.OtherSerial + "\"\n"} {
		err := runAPWrite(context.Background(), centralConfig(t, f, extra), apWriteOptsFor(f, "led=off", true), &out)
		if err == nil || !strings.Contains(err.Error(), "write_serial") {
			t.Errorf("%q: %v", extra, err)
		}
	}
	if w := f.Writes(); len(w) != 0 {
		t.Errorf("%+v", w)
	}
	// Classic Central has no writers at all
	fc := centraltest.New(t, "classic")
	s := centralSettings(t, fc, centraltest.APSerial)
	s["write_serial"], s["allow"] = centraltest.APSerial, "led"
	if _, err := connector.NewAPWriters(context.Background(), central.VendorAP, s); err == nil || !strings.Contains(err.Error(), "new Central only") {
		t.Errorf("classic: %v", err)
	}
}

// The dry run sends no write and prints the plan: endpoint, object, before,
// after, how it is put back. The applying run writes, verifies, holds, puts
// back and prints the read-back.
func TestCentralAPWriteDryRunPlanThenApplyAndPutBack(t *testing.T) {
	f := centraltest.New(t, "new")
	cfg := centralConfig(t, f, centralWritable)
	ctx := context.Background()
	q := "?device-function=CAMPUS_AP&object-type=LOCAL&scope-id=" + centraltest.DeviceScopeID

	for _, tc := range []struct{ set, plan, back string }{
		{"led=off", "PLAN: POST /network-config/v1alpha1/ap-system/sidecar-led" + q, "PUT BACK, read back: before the write: no device-scope LED profile of this project"},
		{"radio=5:channel=44", "PLAN: POST /network-config/v1alpha1/radios/sidecar-radio" + q, "PUT BACK, read back: band 5 channel before the write: (none); now: (none)"},
	} {
		var out bytes.Buffer
		if err := runAPWrite(ctx, cfg, apWriteOptsFor(f, tc.set, false), &out); err != nil {
			t.Fatalf("%s dry run: %v\n%s", tc.set, err, out.String())
		}
		if !strings.Contains(out.String(), "DRY RUN") || !strings.Contains(out.String(), tc.plan) || !strings.Contains(out.String(), "put back: DELETE the same path and query") {
			t.Errorf("%s dry run output:\n%s", tc.set, out.String())
		}
		if w := f.Writes(); len(w) != 0 {
			t.Fatalf("%s: the dry run sent %+v", tc.set, w)
		}
		out.Reset()
		if err := runAPWrite(ctx, cfg, apWriteOptsFor(f, tc.set, true), &out); err != nil {
			t.Fatalf("%s apply: %v\n%s", tc.set, err, out.String())
		}
		if !strings.Contains(out.String(), "APPLIED and verified by read-back") || !strings.Contains(out.String(), tc.back) {
			t.Errorf("%s apply output:\n%s", tc.set, out.String())
		}
		w := f.Writes()
		if len(w) != 2 || w[0].Method != "POST" || w[1].Method != "DELETE" || w[0].Path != w[1].Path {
			t.Errorf("%s: writes %+v", tc.set, w)
		}
		for _, p := range f.Profiles {
			if p.Local {
				t.Errorf("%s: left behind %+v", tc.set, p)
			}
		}
		f = centraltest.New(t, "new")
		cfg = centralConfig(t, f, centralWritable)
	}
	// settings with no per-access-point form in Central are refused, nothing sent
	var out bytes.Buffer
	for _, set := range []string{"radio=5:bandwidth=40", "radio=5:disabled=true"} {
		if err := runAPWrite(ctx, cfg, apWriteOptsFor(f, set, true), &out); err == nil {
			t.Errorf("%s was accepted", set)
		}
	}
	if w := f.Writes(); len(w) != 0 {
		t.Errorf("%+v", w)
	}
}

// wlan-write through Central: a test-prefixed network is created at the
// access point's own scope and removed again; the network it already carries
// is refused by the guard before the connector is asked.
func TestCentralTestNetworkIsCreatedAndRemovedAndAnExistingOneIsRefused(t *testing.T) {
	f := centraltest.New(t, "new")
	centralConfig(t, f, centralWritable)
	base := []string{"-config", filepath.Join(f.Dir, "config.yaml"), "-" + ackWriteAccess, "-type", central.VendorAP, "-audit-log", filepath.Join(f.Dir, "wlan-audit.jsonl")}
	var out bytes.Buffer
	create := append(append([]string{}, base...), "-ssid", "hpen-test-central", "-action", "create", "-vlan", "3900", "-band", "5")
	if err := wlanWriteMain(create, &out); err != nil {
		t.Fatalf("dry run: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "PLAN: POST /network-config/v1alpha1/wlan-ssids/hpen-test-central?device-function=CAMPUS_AP&object-type=LOCAL&scope-id="+centraltest.DeviceScopeID) || len(f.Writes()) != 0 {
		t.Fatalf("dry run output (writes %d):\n%s", len(f.Writes()), out.String())
	}
	out.Reset()
	if err := wlanWriteMain(append(create, "-apply", "-revert-after", "1ns"), &out); err != nil {
		t.Fatalf("apply: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "PUT BACK, read back: the test network exists now: false") {
		t.Errorf("apply output:\n%s", out.String())
	}
	w := f.Writes()
	if len(w) != 2 || w[0].Method != "POST" || w[1].Method != "DELETE" || !strings.HasSuffix(w[0].Path, "/wlan-ssids/hpen-test-central") {
		t.Errorf("writes %+v", w)
	}
	for _, action := range [][]string{
		{"-ssid", centraltest.SSID, "-action", "delete"},
		{"-ssid", centraltest.SSID, "-action", "set", "-set", "enabled=false"},
		{"-ssid", centraltest.SSID, "-action", "create", "-vlan", "3900", "-band", "5"},
	} {
		if err := wlanWriteMain(append(append(append([]string{}, base...), action...), "-apply"), &out); err == nil {
			t.Errorf("%v on an existing network was accepted", action)
		}
	}
	if got := f.Writes(); len(got) != 2 {
		t.Errorf("refused operations sent %d requests", len(got)-2)
	}
	if p := f.FindProfile("wlan-ssids", centraltest.SSID, ""); p == nil {
		t.Error("the existing network is gone")
	}
}

// The service path: a Central-managed access point with no clients and no
// switch is shown through its persona, and the inform carries its radios, its
// network (one VAP per band with the BSSID Central listed) and its wired port.
func TestCentralAccessPointIsReportedThroughItsPersona(t *testing.T) {
	mini, f := newMini(t), centraltest.New(t, "new")
	f.Clients = nil // as on the lab's AP at every read so far
	centralConfig(t, f, "")
	p := filepath.Join(f.Dir, "config.yaml")
	b, _ := os.ReadFile(p)
	src := strings.Replace(string(b), "http://192.0.2.10:8080/inform", mini.srv.URL+"/inform", 1)
	src = strings.Replace(src, `unifi_model: "E7"`, `unifi_model: "auto"`, 1)
	src = strings.Replace(src, "        api: \"new\"\n", "        api: \"new\"\n        hourly_budget: \"500\"\n", 1) // the test polls every 300 ms
	os.WriteFile(p, []byte(src), 0o600)
	o := goodOpts(t)
	o.ConfigPath = p
	o.NoSwitch, o.FixturePath, o.MapPath, o.IP = true, "", "", ""
	o.WithAP, o.LiveAP, o.AckReadOnly = true, central.VendorAP, true
	o.APIP, o.APMAC = "10.0.0.10", "02:00:00:aa:00:09"
	o.Duration, o.pollInterval = 4*time.Second, 300*time.Millisecond
	var out bytes.Buffer
	if err := runLab(context.Background(), o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	inf := mini.latestModel("U6ENT")
	if inf == nil || inf["default"] == true {
		t.Fatalf("the persona must adopt; saw models %v\n%s", mini.byModel, out.String())
	}
	js, _ := json.Marshal(inf)
	if os.Getenv("DUMP_INFORM") != "" {
		t.Logf("%s", js)
	}
	vaps, _ := inf["vap_table"].([]any)
	if len(vaps) != 4 { // synthetic-net on three bands, synthetic-guest on 5 GHz
		t.Errorf("%d VAPs in the inform, want 4: %v", len(vaps), inf["vap_table"])
	}
	for _, must := range []string{`"essid":"` + centraltest.SSID + `"`, centraltest.BSSID5, centraltest.BSSID6} {
		if !bytes.Contains(js, []byte(must)) {
			t.Errorf("the inform lacks %s", must)
		}
	}
	ports, _ := inf["port_table"].([]any)
	if len(ports) != 1 {
		t.Fatalf("port_table %v", inf["port_table"])
	}
	if row := ports[0].(map[string]any); row["up"] != true || row["speed"] != float64(2500) {
		t.Errorf("wired port row %v", row)
	}
	if w := f.Writes(); len(w) != 0 {
		t.Errorf("the service sent %+v", w)
	}
}

// Central's poll interval: 30 minutes when the entry sets none, never under
// five; other connectors are untouched.
func TestCentralPollFloor(t *testing.T) {
	for _, tc := range []struct {
		typ        string
		configured int
		want       time.Duration
	}{
		{central.VendorAP, 0, 30 * time.Minute}, {central.VendorAP, 60, 5 * time.Minute}, {central.VendorAP, 600, 10 * time.Minute},
		{central.VendorSwitch, 0, 30 * time.Minute}, {"aruba-instant", 0, 20 * time.Second}, {"aruba-instant", 45, 45 * time.Second},
	} {
		if got := pollIntervalFor(tc.typ, tc.configured, 20*time.Second); got != tc.want {
			t.Errorf("%s poll_seconds %d: %s, want %s", tc.typ, tc.configured, got, tc.want)
		}
	}
}

// run -capture-dir reaches the service in lab mode.
func TestRunPassesTheCaptureDirInLabMode(t *testing.T) {
	f := centraltest.New(t, "new")
	cfg := centralConfig(t, f, "")
	rf := runFlags{Config: filepath.Join(f.Dir, "config.yaml"), StateDir: filepath.Join(f.Dir, "state"), MappingDir: "../../mapping", APIP: "192.0.2.12",
		Metrics: "off", AckIsolated: true, AckReadOnly: true, CaptureDir: filepath.Join(f.Dir, "cap")}
	o, err := runOptsFromConfig(cfg, rf)
	if err != nil || o.CaptureDir != rf.CaptureDir || o.LiveAP != central.VendorAP {
		t.Fatalf("%v %+v", err, o.CaptureDir)
	}
}
