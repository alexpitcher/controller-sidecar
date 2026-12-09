package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/hp1910/hp1910test"
	"github.com/alexpitcher/controller-sidecar/internal/obs"
	"github.com/alexpitcher/controller-sidecar/internal/render"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

var (
	fakeOnce     sync.Once
	fakeSettings connector.Settings
)

// registerFakeVendor adds a switch connector the product has never heard of:
// proof that a registered type can be selected from config alone.
func registerFakeVendor(t *testing.T) {
	t.Helper()
	fakeOnce.Do(func() {
		connector.RegisterSwitch("fakevendor", func(_ context.Context, s connector.Settings) (connector.SwitchReader, error) {
			fakeSettings = s
			return conformance.NewFakeSwitch(28), nil
		})
	})
}

// registeredVendorConfig is the lab example with its sources replaced by one
// sources.devices entry of the unknown type, plus the persona set to auto.
func registeredVendorConfig(t *testing.T, enabled bool) (cfgPath string) {
	t.Helper()
	b, err := os.ReadFile("../../config.lab.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	a, z := strings.Index(src, "sources:"), strings.Index(src, "polling:")
	dir := t.TempDir()
	cred := filepath.Join(dir, "cred")
	if err := os.WriteFile(cred, []byte("s3cret-value\nignored\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	en := "false"
	if enabled {
		en = "true"
	}
	devices := "sources:\n  devices:\n    - type: fakevendor\n      enabled: " + en + "\n      base_url: \"https://sw.example.net\"\n" +
		"      username: \"monitor\"\n      credential_ref: \"file:" + cred + "\"\n      settings:\n        custom_key: \"custom-value\"\n"
	src = src[:a] + devices + src[z:]
	src = strings.Replace(src, `unifi_model: "EAV-XG-24-PoE"`, `unifi_model: "auto"`, 1)
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestARegisteredSwitchConnectorIsSelectedFromConfig(t *testing.T) {
	registerFakeVendor(t)
	o := goodOpts(t)
	o.FixturePath, o.MapPath = "", ""
	o.ConfigPath = registeredVendorConfig(t, true)
	o.LiveSwitch, o.AckReadOnly = "fakevendor", true
	plan, err := planLab(o)
	if err != nil {
		t.Fatal(err)
	}
	if plan.reader == nil || plan.reader.Vendor() != "fake" || plan.session != nil || plan.persona.Name == "" || len(plan.layout) != 28 {
		t.Fatalf("plan: reader=%v session=%v persona=%q ports=%d", plan.reader, plan.session, plan.persona.Name, len(plan.layout))
	}
	// the connector got its own keys, the common fields, and the secret
	if fakeSettings["custom_key"] != "custom-value" || fakeSettings["base_url"] != "https://sw.example.net" ||
		fakeSettings["username"] != "monitor" || fakeSettings["secret"] != "s3cret-value" {
		t.Fatalf("settings handed to the connector: %v", fakeSettings)
	}
}

func TestRegisteredConnectorSelectionRefusals(t *testing.T) {
	registerFakeVendor(t)
	if !slices.Contains(connector.SwitchTypes(), "fakevendor") {
		t.Fatal("not registered")
	}
	base := func() labOpts {
		o := goodOpts(t)
		o.FixturePath, o.MapPath = "", ""
		o.ConfigPath = registeredVendorConfig(t, true)
		o.LiveSwitch, o.AckReadOnly = "fakevendor", true
		return o
	}
	for name, tc := range map[string]struct {
		edit func(*labOpts)
		want string
	}{
		"no entry of that type": {func(o *labOpts) { o.LiveSwitch = "nosuch" }, "no sources.devices entry"},
		"not enabled":           {func(o *labOpts) { o.ConfigPath = registeredVendorConfig(t, false) }, "not enabled"},
		"two sources":           {func(o *labOpts) { o.LiveAOSCX = true }, "mutually exclusive"},
		"no read-only ack":      {func(o *labOpts) { o.AckReadOnly = false }, "read-only"},
	} {
		t.Run(name, func(t *testing.T) {
			o := base()
			tc.edit(&o)
			if _, err := planLab(o); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

// The poll path any registered reader takes delivers its snapshots to the bridge.
func TestStartSwitchPollDeliversAnyReadersSnapshot(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reg := &obs.Registry{}
	snap, poll, stop := startSwitchPoll(ctx, reg, "fake", "fake-live", conformance.NewFakeSwitch(4), 20*time.Millisecond, time.Minute)
	defer stop()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, ok := poll.Latest(); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no snapshot arrived")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s := snap(); len(s.Ports) != 4 || s.Source == "" {
		t.Fatalf("snapshot: %d ports, source %q", len(s.Ports), s.Source)
	}
}

var fakeWritersOnce, readonlyOnce sync.Once

// registerFakeWriters gives the fake vendor writers, as a real second connector would.
func registerFakeWriters(t *testing.T) {
	t.Helper()
	registerFakeVendor(t)
	fakeWritersOnce.Do(func() {
		connector.RegisterSwitchWriters("fakevendor", func(_ context.Context, _ connector.Settings) (connector.SwitchWriters, error) {
			return connector.SwitchWriters{
				Port: conformance.NewFakePortWriter(), Link: conformance.NewFakeLinkWriter(), VLAN: conformance.NewFakeVLANWriter(),
				Scope: connector.Scope{
					VLANMin: 3900, VLANMax: 3999,
					Writable: func(p string) bool { return p != "1/1/1" },
					Denied:   func(p string) bool { return p == "1/1/24" },
				},
			}, nil
		})
	})
}

func TestWritesAreOnlyAllowedForTypesThatHaveWriters(t *testing.T) {
	registerFakeWriters(t)
	readonlyOnce.Do(func() {
		connector.RegisterSwitch("readonlyvendor", func(context.Context, connector.Settings) (connector.SwitchReader, error) {
			return conformance.NewFakeSwitch(4), nil
		})
	})
	for typ, want := range map[string]string{"fakevendor": "", "readonlyvendor": "has writers"} {
		o := goodOpts(t)
		o.FixturePath, o.MapPath = "", ""
		o.ConfigPath = registeredVendorConfig(t, true)
		o.LiveSwitch, o.AckReadOnly, o.CXWrites, o.AckWrite = typ, true, true, true
		_, err := planLab(o)
		switch {
		case want == "" && err != nil && strings.Contains(err.Error(), "-cx-writes needs"):
			t.Fatalf("%s has writers but was refused: %v", typ, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Fatalf("%s is read-only; want a refusal mentioning %q, got %v", typ, want, err)
		}
	}
}

// What the lab does with a registered vendor's writers: the guard drives them,
// inside the connector's scope, with read-back and an audit line.
func TestGuardDrivesARegisteredVendorsWritersInItsScope(t *testing.T) {
	registerFakeWriters(t)
	sw, err := connector.NewSwitchWriters(context.Background(), "fakevendor", nil)
	if err != nil {
		t.Fatal(err)
	}
	audit := filepath.Join(t.TempDir(), "audit.jsonl")
	w := &writeguard.Writer{V: sw.Port, LV: sw.Link, VV: sw.VLAN, Policy: writeguard.LabPolicy(sw.Scope), Audit: audit}
	ctx := context.Background()
	if r := w.Do(ctx, writeguard.Op{Port: "1/1/5", Kind: writeguard.KindDescription, Value: "x"}, false); r.Err != nil || !r.Verified {
		t.Fatalf("an allowed port: %+v", r)
	}
	if r := w.Do(ctx, writeguard.Op{Port: "1/1/24", Kind: writeguard.KindDescription, Value: "x"}, false); !errors.Is(r.Err, writeguard.ErrDenied) {
		t.Fatalf("a port the connector's scope denies must be refused: %+v", r)
	}
	if r := w.DoVLAN(ctx, writeguard.VLANOp{Action: "create", ID: 3000, Name: "hpen-3000"}, false); !errors.Is(r.Err, writeguard.ErrDenied) {
		t.Fatalf("a VLAN outside the connector's range must be refused: %+v", r)
	}
	if b, err := os.ReadFile(audit); err != nil || len(b) == 0 {
		t.Fatalf("no audit line: %v", err)
	}
}

func TestMistAPWritersComeFromTheRegistryAndOnlyWhatWasAsked(t *testing.T) {
	ctx := context.Background()
	if !connector.HasAPWriters("mist-ap") {
		t.Fatal("mist-ap has no registered writers")
	}
	if _, err := connector.NewAPWriters(ctx, "mist-ap", connector.Settings{"base_url": "https://x.example", "site_id": "s", "mac": "aa:bb:cc:dd:ee:ff"}); err == nil {
		t.Fatal("a missing allow list must be refused: a caller must say which writes it needs")
	}
	if _, err := connector.NewAPWriters(ctx, "no-such-ap", nil); err == nil {
		t.Fatal("an AP type without writers is read-only")
	}
	if s := (connector.Settings{"allow": "led, radio"}); !s.Allowed("led") || !s.Allowed("radio") || s.Allowed("wlan") {
		t.Fatal("Allowed must match exactly the listed capabilities")
	}
}

// The HP 1910 connector is chosen from config alone, and the product number it
// reads selects the persona the pairing table names (not a capability guess).
func TestHP1910IsSelectedFromConfigAndPairedByProductNumber(t *testing.T) {
	for number, wantCode := range map[string]string{"JG538A": "US24PRO2", "JG539A": "USLP24P", "JE006A": "USWED73", "JE007A": "USWED72", "JE008A": "USWED72"} {
		t.Run(number, func(t *testing.T) {
			f := hp1910test.New(t, number)
			b, err := os.ReadFile("../../config.lab.example.yaml")
			if err != nil {
				t.Fatal(err)
			}
			src := string(b)
			a, z := strings.Index(src, "sources:"), strings.Index(src, "polling:")
			dir := t.TempDir()
			cred := filepath.Join(dir, "community")
			if err := os.WriteFile(cred, []byte(hp1910test.Community+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			src = src[:a] + "sources:\n  devices:\n    - type: hp1910\n      enabled: true\n      credential_ref: \"file:" + cred + "\"\n      settings:\n        address: \"" + f.Addr() + "\"\n" + src[z:]
			src = strings.Replace(src, `unifi_model: "EAV-XG-24-PoE"`, `unifi_model: "auto"`, 1)
			src = strings.Replace(src, `"1/1/25"`, `"GigabitEthernet1/0/25"`, 1) // the uplink, in the 1910's own naming
			o := goodOpts(t)
			o.FixturePath, o.MapPath = "", ""
			o.ConfigPath = filepath.Join(dir, "config.yaml")
			if err := os.WriteFile(o.ConfigPath, []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
			o.LiveSwitch, o.AckReadOnly = "hp1910", true
			plan, err := planLab(o)
			if err != nil {
				t.Fatal(err)
			}
			defer plan.reader.Close(context.Background())
			if plan.reader.Vendor() != "hp1910" || plan.persona.ModelCode != wantCode || len(plan.pm.Ports) != len(plan.layout) {
				t.Fatalf("vendor %s persona %s (%s), %d of %d ports mapped", plan.reader.Vendor(), plan.persona.Name, plan.persona.ModelCode, len(plan.pm.Ports), len(plan.layout))
			}
			// what it reads renders onto the persona: every real port has a row,
			// and nothing is left over or dropped
			snap, err := plan.reader.Fetch(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			res := render.Switch(snap, plan.pm, time.Now(), time.Minute)
			var up int
			for _, row := range res.Rows {
				if row["up"] == true {
					up++
				}
			}
			if len(res.Unmapped) != 0 || len(res.Dropped) != 0 || up != 23 {
				t.Fatalf("rendered %d rows, %d up (want 23), unmapped %v, dropped %v", len(res.Rows), up, res.Unmapped, res.Dropped)
			}
			if f.NonReadPDUs() != 0 {
				t.Fatal("something other than a read reached the switch")
			}
		})
	}
	if _, err := connector.NewSwitch(context.Background(), "hp1910", connector.Settings{"address": "192.0.2.10"}); err == nil || !strings.Contains(err.Error(), "community") {
		t.Fatalf("a missing community must be named: %v", err)
	}
}
