package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/junos/junostest"
)

// junosConfig writes a lab config whose only source is a junos device: the
// fake (built from documentation, docs/38), read with the read-only login.
func junosConfig(t *testing.T, f *junostest.Fake, extra ...string) string {
	t.Helper()
	dir := t.TempDir()
	cred := filepath.Join(dir, "junos-password")
	if err := os.WriteFile(cred, []byte(junostest.Password+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ex, err := os.ReadFile("../../config.lab.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	src := string(ex)
	a, z := strings.Index(src, "sources:"), strings.Index(src, "polling:")
	dev := "sources:\n  devices:\n    - type: junos\n      enabled: true\n      username: \"" + junostest.User + "\"\n      credential_ref: \"file:" + cred + "\"\n      settings:\n        address: \"" + f.Addr() + "\"\n        host_key_sha256: \"" + f.HostKey() + "\"\n"
	for _, e := range extra {
		dev += "        " + e + "\n"
	}
	src = src[:a] + dev + src[z:]
	src = strings.Replace(src, `unifi_model: "EAV-XG-24-PoE"`, `unifi_model: "auto"`, 1)
	src = strings.Replace(src, `uplink_ports: ["1/1/25"]`, `uplink_ports: ["xe-0/1/0"]`, 1)
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func junosSettings(f *junostest.Fake) connector.Settings {
	return connector.Settings{"address": f.Addr(), "username": junostest.User, "secret": junostest.Password + "\n", "host_key_sha256": f.HostKey()}
}

// A sources.devices entry of type junos is enough to run against a Junos
// switch: the reader is built from config, and the persona comes from the
// pairing table's Juniper EX rows through the model the switch reports.
func TestAJunosSwitchIsSelectedFromConfigAndPairedByModel(t *testing.T) {
	o := goodOpts(t)
	o.FixturePath, o.MapPath = "", ""
	o.ConfigPath, o.LiveSwitch, o.AckReadOnly = junosConfig(t, junostest.New(t)), "junos", true
	plan, err := planLab(o)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.reader.Close(t.Context())
	if plan.reader.Vendor() != "junos" || len(plan.layout) != 28 {
		t.Fatalf("reader=%s ports=%d", plan.reader.Vendor(), len(plan.layout))
	}
	// EX2300-24P: the table's row names USW-Pro-24-PoE, whose two cages cannot
	// show the four of the switch; whichever model is chosen must show all 28
	t.Logf("EX2300-24P -> %s (%s)", plan.persona.Name, plan.persona.ModelCode)
	if plan.persona.ModelCode == "" {
		t.Fatal("no persona")
	}
}

func TestJunosFactoryNamesWhatIsMissing(t *testing.T) {
	ctx := t.Context()
	full := connector.Settings{"address": "192.0.2.30", "username": "u", "secret": "p\n", "host_key_sha256": "SHA256:abc"}
	if r, err := connector.NewSwitch(ctx, "junos", full); err != nil || r.Vendor() != "junos" {
		t.Fatalf("%v", err)
	}
	for _, k := range []string{"address", "username", "host_key_sha256", "secret"} {
		s := connector.Settings{}
		for kk, v := range full {
			if kk != k {
				s[kk] = v
			}
		}
		_, err := connector.NewSwitch(ctx, "junos", s)
		if err == nil {
			t.Errorf("without %s: accepted", k)
			continue
		}
		want := k
		if k == "secret" {
			want = "credential_ref"
		}
		if !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "SHA256:abc") {
			t.Errorf("without %s: %v", k, err)
		}
	}
	bad := connector.Settings{"address": "192.0.2.30", "username": "u", "secret": "p", "host_key_sha256": "aa:bb"}
	if _, err := connector.NewSwitch(ctx, "junos", bad); err == nil {
		t.Error("a host key that is not a SHA256 fingerprint was accepted")
	}
}

// probe-switch prints what the connector read, and no client or device identifier.
func TestProbeSwitchOnJunosPrintsStateWithoutIdentifiers(t *testing.T) {
	f := junostest.New(t)
	r, err := connector.NewSwitch(t.Context(), "junos", junosSettings(f))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(t.Context())
	var out strings.Builder
	if err := probeSwitch(t.Context(), r, "", &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	t.Log("\n" + got)
	for _, want := range []string{
		"junos: part number EX2300-24P, 24 access + 4 cage ports, PoE yes",
		"persona: ",
		"MAC table: read, 2 address(es) on 2 port(s); LLDP: read, 2 neighbour(s)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, leak := range []string{"02:00:00", "synthetic-ap", "synthetic-core", junostest.Hostname, "192.0.2.", "SYNTHETICXCVR1", junostest.Password, f.HostKey()} {
		if strings.Contains(got, leak) {
			t.Errorf("identifier %q in the probe output", leak)
		}
	}
}

// What the catalogue chooses for a virtual switch: an EX9214 description that
// is in no pairing row, ten copper ports, PoE unknown.
func TestProbeSwitchOnAVirtualJunosSwitchMatchesByCapability(t *testing.T) {
	f := junostest.New(t)
	f.Set(func(s *junostest.State) {
		s.Model = "EX9214"
		s.Ports = s.Ports[:10]
		for _, p := range s.Ports {
			p.PoE, p.Media = nil, ""
		}
		for n := range s.Cfg.Ifaces {
			if strings.HasPrefix(n, "xe-") || n == "ae0" || n == "ge-0/0/22" || n == "ge-0/0/23" {
				delete(s.Cfg.Ifaces, n)
			}
		}
		s.MACs, s.Neighbors = nil, nil
	})
	r, err := connector.NewSwitch(t.Context(), "junos", junosSettings(f))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(t.Context())
	var out strings.Builder
	if err := probeSwitch(t.Context(), r, "", &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	t.Log("\n" + got[:min(len(got), 600)])
	if !strings.Contains(got, "junos: part number EX9214, 10 access + 0 cage ports, PoE not reported") || !strings.Contains(got, "not in the pairing table; matched by capability") {
		t.Fatalf("probe output:\n%s", got)
	}
	if strings.Contains(got, "persona: none") {
		t.Fatalf("no persona for a ten-port virtual switch:\n%s", got)
	}
}

// A virtual chassis is refused with the setting that selects a member.
func TestJunosVirtualChassisIsRefusedWithTheSettingNamed(t *testing.T) {
	f := junostest.New(t)
	f.Set(func(s *junostest.State) {
		s.Members = []junostest.Member{{ID: 0, Status: "Prsnt", Model: "ex2300-24p", Role: "Master*"}, {ID: 1, Status: "Prsnt", Model: "ex2300-24p", Role: "Backup"}}
	})
	o := goodOpts(t)
	o.FixturePath, o.MapPath = "", ""
	o.ConfigPath, o.LiveSwitch, o.AckReadOnly = junosConfig(t, f), "junos", true
	if _, err := planLab(o); err == nil || !strings.Contains(err.Error(), "settings.member") {
		t.Fatalf("got %v", err)
	}
	o.ConfigPath = junosConfig(t, f, `member: "0"`)
	plan, err := planLab(o)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.reader.Close(t.Context())
	if len(plan.layout) != 28 {
		t.Fatalf("%d ports", len(plan.layout))
	}
}
