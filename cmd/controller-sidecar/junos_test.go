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

// What the catalogue chooses for a virtual switch, from the replies a
// vJunos-switch 24.4R2 gave in the lab (testdata/junos): an EX9214
// description that is in no pairing row, ten ge- ports that the switch itself
// calls fibre, no PoE.
func TestProbeSwitchOnARecordedVJunosSwitch(t *testing.T) {
	f := junostest.New(t)
	f.Set(func(s *junostest.State) {
		s.Replies = junostest.LoadReplies(t, "../../testdata/junos/vjunos-switch-24.4R2")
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
	t.Log("\n" + got)
	for _, want := range []string{
		"junos: part number EX9214, 0 access + 10 cage ports, PoE no",
		"not in the pairing table; matched by capability",
		"MAC table: read, 3 address(es) on 3 port(s); LLDP: read, 1 neighbour(s)",
		"uptime: 385 s; CPU: 22 %; memory: 33 %",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(got, "persona: none") {
		t.Fatalf("no persona for the virtual switch")
	}
	for _, leak := range []string{"02:00:00", "sidecar-junos", "192.0.2."} {
		if strings.Contains(got, leak) {
			t.Errorf("identifier %q in the probe output", leak)
		}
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

// The junos writers' scope: only the listed ports, never an uplink or an
// aggregate member, test VLANs only.
func TestJunosWritersScope(t *testing.T) {
	f := junostest.New(t)
	base := connector.Settings{"address": f.Addr(), "username": junostest.WriteUser, "secret": junostest.WritePassword, "host_key_sha256": f.HostKey()}
	if _, err := connector.NewSwitchWriters(t.Context(), "junos", base); err == nil || !strings.Contains(err.Error(), "write_ports") {
		t.Fatalf("writers without an explicit port list: %v", err)
	}
	for _, bad := range []string{"ae0", "me0", "ge-0/0/7, fxp0", "irb", "ge-0/0/7.0"} {
		base["write_ports"] = bad
		if _, err := connector.NewSwitchWriters(t.Context(), "junos", base); err == nil {
			t.Errorf("write_ports %q accepted", bad)
		}
	}
	base["write_ports"], base["uplink_ports"] = "ge-0/0/7, ge-0/0/22, xe-0/1/0", "xe-0/1/0"
	sw, err := connector.NewSwitchWriters(t.Context(), "junos", base)
	if err != nil {
		t.Fatal(err)
	}
	defer sw.Close(t.Context())
	if sw.Port == nil || sw.VLAN == nil || sw.Link != nil {
		t.Fatalf("capabilities: port=%v vlan=%v link=%v", sw.Port, sw.VLAN, sw.Link)
	}
	if f.Sessions() != 0 {
		t.Fatal("building the writers contacted the switch")
	}
	for port, want := range map[string]bool{"ge-0/0/7": true, "ge-0/0/8": false, "ge-0/0/22": false, "xe-0/1/0": false, "ae0": false} {
		if got := sw.Scope.PortOK(port); got != want {
			t.Errorf("port %s writable=%v, want %v", port, got, want)
		}
	}
	for id, want := range map[int]bool{3900: true, 3999: true, 1: false, 20: false, 4000: false} {
		if got := sw.Scope.VLANOK(id); got != want {
			t.Errorf("VLAN %d writable=%v, want %v", id, got, want)
		}
	}
	for _, bad := range []string{"10", "3900-4001", "x"} {
		base["write_vlans"] = bad
		if _, err := connector.NewSwitchWriters(t.Context(), "junos", base); err == nil {
			t.Errorf("write_vlans %q accepted", bad)
		}
	}
	delete(base, "write_vlans")
	for _, bad := range []string{"0", "11", "x"} {
		base["confirm_minutes"] = bad
		if _, err := connector.NewSwitchWriters(t.Context(), "junos", base); err == nil {
			t.Errorf("confirm_minutes %q accepted", bad)
		}
	}
}

// cx-write -type junos: the operator path drives the connector's writers
// through the guard, inside the connector's scope, dry run unless -apply.
func TestCXWriteThroughTheJunosConnector(t *testing.T) {
	f := junostest.New(t)
	dir := t.TempDir()
	cred := filepath.Join(dir, "cred")
	if err := os.WriteFile(cred, []byte(junostest.WritePassword+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ex, err := os.ReadFile("../../config.lab.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	src := string(ex)
	a, z := strings.Index(src, "sources:"), strings.Index(src, "polling:")
	src = src[:a] + "sources:\n  devices:\n    - type: junos\n      enabled: true\n      username: \"" + junostest.WriteUser + "\"\n      credential_ref: \"file:" + cred + "\"\n" +
		"      settings:\n        address: \"" + f.Addr() + "\"\n        host_key_sha256: \"" + f.HostKey() + "\"\n        write_ports: \"ge-0/0/7,xe-0/1/0,ge-0/0/22\"\n" + src[z:]
	src = strings.Replace(src, `uplink_ports: ["1/1/25"]`, `uplink_ports: ["xe-0/1/0"]`, 1)
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	audit := filepath.Join(dir, "audit.jsonl")
	run := func(args ...string) (string, error) {
		var out strings.Builder
		err := cxWriteMain(append([]string{"-config", cfgPath, "-type", "junos", "-ack-write-access", "-audit-log", audit}, args...), &out)
		return out.String(), err
	}
	if out, err := run("-port", "ge-0/0/7", "-set", "description=desk"); err != nil || !strings.Contains(out, "DRY RUN") || len(f.Loaded()) != 0 {
		t.Fatalf("dry run: %v %q loaded=%v", err, out, f.Loaded())
	}
	if out, err := run("-port", "ge-0/0/7", "-set", "description=desk", "-apply", "-revert-after", "10ms"); err != nil ||
		!strings.Contains(out, "APPLIED and verified") || !strings.Contains(out, "restored description") {
		t.Fatalf("apply and revert: %v %q", err, out)
	}
	want := []string{`set interfaces ge-0/0/7 description "desk"`, "delete interfaces ge-0/0/7 description"}
	if got := f.Loaded(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("loaded %q", got)
	}
	if got := strings.Join(f.Commits(), ","); got != "confirmed,commit,confirmed,commit" {
		t.Fatalf("commits %s", got)
	}
	n := len(f.Loaded())
	// the uplink although listed, an aggregate member although listed, a port not listed
	for _, port := range []string{"xe-0/1/0", "ge-0/0/22", "ge-0/0/8", "ae0", "me0"} {
		if _, err := run("-port", port, "-set", "description=x", "-apply"); err == nil {
			t.Errorf("port %s was accepted", port)
		}
	}
	if _, err := run("-port", "ge-0/0/7", "-set", "vlan-access=20", "-apply"); err == nil {
		t.Error("a VLAN outside the test range was accepted")
	}
	if len(f.Loaded()) != n {
		t.Fatalf("writes after the refusals: %q", f.Loaded()[n:])
	}
	if out, err := run("-set", "vlan-create=3900:hpen-test", "-apply"); err != nil || !strings.Contains(out, "vlan 3900: before=absent") {
		t.Fatalf("create: %v %q", err, out)
	}
	if out, err := run("-port", "ge-0/0/7", "-set", "vlan-access=3900", "-apply"); err != nil || f.Config().Ifaces["ge-0/0/7"].Members[0] != "3900" {
		t.Fatalf("access: %v %q %+v", err, out, f.Config().Ifaces["ge-0/0/7"])
	}
	if _, err := run("-set", "vlan-delete=3900", "-apply"); err == nil {
		t.Error("a VLAN still used by a port was deleted")
	}
	if f.Pending() {
		t.Fatal("a confirmed commit was left pending")
	}
}

// A device that is not a switch (a firewall, a router) is refused when the
// service plans its run, with the setting that allows it named; with the
// setting it is read.
func TestJunosRefusesADeviceThatIsNotASwitch(t *testing.T) {
	f := junostest.New(t)
	f.Set(func(s *junostest.State) {
		s.Model, s.ProductModel, s.OSName = "VSRX", "vSRX", "junos-es"
		s.Ports = s.Ports[:3]
		for _, p := range s.Ports {
			p.PoE = nil
		}
	})
	o := goodOpts(t)
	o.FixturePath, o.MapPath = "", ""
	o.ConfigPath, o.LiveSwitch, o.AckReadOnly = junosConfig(t, f), "junos", true
	if _, err := planLab(o); err == nil || !strings.Contains(err.Error(), "not a switch") || !strings.Contains(err.Error(), "allow_non_switch") || !strings.Contains(err.Error(), "junos-es") {
		t.Fatalf("got %v", err)
	}
	s := junosSettings(f)
	s["allow_non_switch"] = "true"
	r, err := connector.NewSwitch(t.Context(), "junos", s)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(t.Context())
	var out strings.Builder
	if err := probeSwitch(t.Context(), r, "", &out); err != nil || !strings.Contains(out.String(), "junos: part number VSRX, 3 access + 0 cage ports") {
		t.Fatalf("allowed: %v\n%s", err, out.String())
	}
}
