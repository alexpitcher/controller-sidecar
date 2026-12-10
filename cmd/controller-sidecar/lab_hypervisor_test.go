package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/identity"
	"github.com/alexpitcher/controller-sidecar/internal/render"
)

const hvSeed = "a-seed-for-the-hypervisor-tests"

// hvRun runs the lab against the loopback controller with one hypervisor
// persona and returns what the switch persona and the hypervisor persona sent.
func hvRun(t *testing.T, entry, clientsFixture string) (sw, hv map[string]any, text string) {
	t.Helper()
	mini := newMini(t)
	tmp := t.TempDir()
	b, _ := os.ReadFile("../../config.lab.example.yaml")
	cfg := strings.Replace(string(b), "http://192.0.2.10:8080/inform", mini.srv.URL+"/inform", 1)
	if entry != "" {
		if !strings.Contains(cfg, "\npersonas:\n") {
			t.Fatal("the example config has no personas block")
		}
		cfg = strings.Replace(cfg, "\npersonas:\n", "\npersonas:\n  hypervisors:\n    - "+entry+"\n", 1)
	}
	cfgPath, seed := filepath.Join(tmp, "lab.yaml"), filepath.Join(tmp, "seed")
	for p, c := range map[string]string{cfgPath: cfg, seed: hvSeed + "\n"} {
		if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	o := goodOpts(t)
	o.ConfigPath, o.MAC, o.SeedFile, o.ClientsFixture = cfgPath, "", seed, clientsFixture
	o.Duration = 2 * time.Second
	var out bytes.Buffer
	if err := runLab(context.Background(), o, &out); err != nil {
		t.Fatalf("runLab: %v\n%s", err, out.String())
	}
	return mini.latestModel("USWF001"), mini.latestModel("USL48B"), out.String()
}

func tableOf(t *testing.T, p map[string]any, idx int) ([]string, map[string]any) {
	t.Helper()
	rows, _ := p["port_table"].([]any)
	for _, r := range rows {
		r := r.(map[string]any)
		if r["port_idx"] != float64(idx) {
			continue
		}
		var macs []string
		list, _ := r["mac_table"].([]any)
		for _, m := range list {
			macs = append(macs, m.(map[string]any)["mac"].(string))
		}
		sort.Strings(macs)
		return macs, r
	}
	t.Fatalf("no port %d in %v", idx, p["model"])
	return nil, nil
}

const clientsFixture = "../../testdata/aoscx/synthetic-clients.json"

// Off by default: without the block the switch persona reports the port's
// clients itself and there is no third device.
func TestNoHypervisorPersonaByDefault(t *testing.T) {
	sw, hv, _ := hvRun(t, "", clientsFixture)
	if hv != nil {
		t.Fatal("no hypervisor persona may inform without personas.hypervisors")
	}
	if got, _ := tableOf(t, sw, 5); !reflect.DeepEqual(got, []string{"02:00:5e:00:00:01", "02:00:5e:00:00:02"}) {
		t.Fatalf("switch port 5: %v", got)
	}
}

func TestHypervisorPersonaOnAPortEndToEnd(t *testing.T) {
	sw, hv, text := hvRun(t, `{name: "pve1", switch_port: "1/1/5"}`, clientsFixture)
	if hv == nil {
		t.Fatalf("the hypervisor persona did not inform:\n%s", text)
	}
	mac, _ := identity.DeriveMAC(hvSeed, "hypervisor/pve1")
	if hv["mac"] != mac || hv["hostname"] != "pve1" || !config.IsDocumentationIP(hv["ip"].(string)) {
		t.Fatalf("identity: mac %v hostname %v ip %v", hv["mac"], hv["hostname"], hv["ip"])
	}
	// The switch persona's port holds the persona; its other ports are as before.
	if got, _ := tableOf(t, sw, 5); !reflect.DeepEqual(got, []string{mac}) {
		t.Fatalf("switch port 5: %v", got)
	}
	if got, _ := tableOf(t, sw, 6); !reflect.DeepEqual(got, []string{"02:00:5e:00:00:03"}) {
		t.Fatalf("switch port 6: %v", got)
	}
	// The two MACs learned on that port are below the persona, one per port.
	p1, _ := tableOf(t, hv, 1)
	p2, _ := tableOf(t, hv, 2)
	if !reflect.DeepEqual(p1, []string{"02:00:5e:00:00:01"}) || !reflect.DeepEqual(p2, []string{"02:00:5e:00:00:02"}) {
		t.Fatalf("hypervisor ports 1 and 2: %v %v", p1, p2)
	}
	if _, up := tableOf(t, hv, 48); up["is_uplink"] != true || up["up"] != true {
		t.Fatalf("uplink port: %v", up)
	}
	if _, first := tableOf(t, hv, 1); first["is_uplink"] != false {
		t.Fatal("the model's default uplink (port 1) must be overridden")
	}
	lldp := hv["lldp_table"].([]any)
	if l := lldp[0].(map[string]any); len(lldp) != 1 || l["chassis_id"] != sw["mac"] || l["port_id"] != "Port 5" || l["local_port_idx"] != float64(48) || l["local_port_name"] != "Port 48" {
		t.Fatalf("lldp_table: %v", lldp)
	}
	if ift := hv["if_table"].([]any); len(ift) != 1 || ift[0].(map[string]any)["mac"] != mac {
		t.Fatalf("if_table: %v", ift)
	}
	// The switch persona reports no neighbour it did not hear.
	for _, r := range sw["lldp_table"].([]any) {
		if r.(map[string]any)["chassis_id"] == mac {
			t.Fatal("the switch persona must not report the hypervisor persona as an LLDP neighbour")
		}
	}
	for _, want := range []string{`hypervisor persona "pve1"`, "USL48B", "SYNTHETIC"} {
		if !strings.Contains(text, want) {
			t.Errorf("output missing %q:\n%s", want, text)
		}
	}
}

func TestHypervisorPersonaOnAnAggregateEndToEnd(t *testing.T) {
	fx := filepath.Join(t.TempDir(), "clients.json")
	body := `{"macs": [{"port": "1/1/6", "mac": "02:00:5e:00:00:03", "vlan": 20}],
 "aggregates": [{"name": "lag1", "members": ["1/1/26", "1/1/27"], "macs": [
   {"port": "lag1", "mac": "02:00:5e:00:00:11", "vlan": 10},
   {"port": "lag1", "mac": "02:00:5e:00:00:12", "vlan": 20}]}]}`
	if err := os.WriteFile(fx, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	sw, hv, text := hvRun(t, `{name: "pve1", switch_port: "lag1"}`, fx)
	if hv == nil {
		t.Fatalf("the hypervisor persona did not inform:\n%s", text)
	}
	p1, _ := tableOf(t, hv, 1)
	p2, _ := tableOf(t, hv, 2)
	if !reflect.DeepEqual(p1, []string{"02:00:5e:00:00:11"}) || !reflect.DeepEqual(p2, []string{"02:00:5e:00:00:12"}) {
		t.Fatalf("the aggregate's MACs must be below the persona: %v %v", p1, p2)
	}
	// 1/1/26 is down in the fixture: the edge names the member that is up.
	if l := hv["lldp_table"].([]any)[0].(map[string]any); l["port_id"] != "Port 27" {
		t.Fatalf("edge: %v", l)
	}
	if got, _ := tableOf(t, sw, 27); !reflect.DeepEqual(got, []string{hv["mac"].(string)}) {
		t.Fatalf("switch port 27: %v", got)
	}
	if !strings.Contains(text, "taken as a link aggregation group") {
		t.Errorf("the banner must say the name was taken as an aggregate:\n%s", text)
	}
}

func TestPlanHypervisorsRefusals(t *testing.T) {
	seed := filepath.Join(t.TempDir(), "seed")
	if err := os.WriteFile(seed, []byte(hvSeed), 0o600); err != nil {
		t.Fatal(err)
	}
	pm := &render.PortMap{Ports: []render.PortMapEntry{{Native: "1/1/5", Idx: 5}, {Native: "1/1/25", Idx: 25, Uplink: true}}}
	mk := func(port, mdl string) *config.Config {
		return &config.Config{Personas: config.Personas{Hypervisors: []config.HypervisorPersona{{Name: "pve1", SwitchPort: port, UnifiModel: mdl}}}}
	}
	off := false
	noClients := mk("1/1/5", "")
	noClients.Telemetry.ClientInsights = &off
	own, _ := identity.DeriveMAC(hvSeed, "hypervisor/pve1")
	cases := map[string]struct {
		cfg   *config.Config
		seed  string
		pm    *render.PortMap
		taken map[string]string
		want  string
	}{
		"no switch":       {mk("1/1/5", ""), seed, nil, nil, "needs a switch"},
		"no MAC table":    {noClients, seed, pm, nil, "client_insights"},
		"no seed":         {mk("1/1/5", ""), "", pm, nil, "-seed-file"},
		"uplink port":     {mk("1/1/25", ""), seed, pm, nil, "uplink"},
		"unknown model":   {mk("1/1/5", "NOPE1"), seed, pm, nil, "not a UniFi switch model"},
		"an access point": {mk("1/1/5", "UAPA697"), seed, pm, nil, "not a UniFi switch model"},
		"a PoE model":     {mk("1/1/5", "US8"), seed, pm, nil, "PoE"},
		"MAC in use":      {mk("1/1/5", ""), seed, pm, map[string]string{own: "switch"}, "change the name"},
	}
	for name, tc := range cases {
		taken := tc.taken
		if taken == nil {
			taken = map[string]string{}
		}
		if _, err := planHypervisors(tc.cfg, tc.seed, tc.pm, taken); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want an error containing %q, got %v", name, tc.want, err)
		}
	}
	two := mk("1/1/5", "USMINI")
	two.Personas.Hypervisors = append(two.Personas.Hypervisors, config.HypervisorPersona{Name: "pve2", SwitchPort: "lag1"})
	plans, err := planHypervisors(two, seed, pm, map[string]string{})
	if err != nil || len(plans) != 2 {
		t.Fatalf("%v %v", plans, err)
	}
	a, b := plans[0], plans[1]
	if a.mac == b.mac || a.ip == b.ip || !config.IsDocumentationIP(a.ip) || identity.ValidateVirtualMAC(a.mac) != nil {
		t.Fatalf("each persona needs its own virtual MAC and placeholder address: %+v %+v", a, b)
	}
	if a.uplink != 5 || a.lag || b.uplink != 48 || !b.lag || b.modelID != "USL48B" || a.role != "hypervisor-1" {
		t.Fatalf("plans: %+v %+v", a, b)
	}
	if none, err := planHypervisors(&config.Config{}, "", nil, nil); none != nil || err != nil {
		t.Fatal("no entries: nothing is planned and nothing is required")
	}
}

// Nothing the controller sends to a hypervisor persona may reach a worker:
// the switch worker does not look at which device a setting was meant for.
func TestControllerSettingsForAHypervisorPersonaAreDropped(t *testing.T) {
	iw := &intentWorker{ch: make(chan workItem, 8), logf: func(string, ...any) {}}
	iw.rules = nil
	const hv, sw = "02:00:00:00:00:aa", "02:00:00:00:00:bb"
	m := &muxSink{sw: iw, passive: passiveMACs([]*hvPlan{{mac: "02:00:00:00:00:AA"}})}
	m.Setstate(hv, []byte(`{"_type":"setstate","port_overrides":[{"port_idx":1,"name":"x"}]}`))
	m.SystemCfg(hv, "switch.port.1.name=x")
	m.Setparam(hv, nil, nil)
	m.Command(hv, "power-cycle", []byte(`{"cmd":"power-cycle","port":1}`))
	if n := len(iw.ch); n != 0 {
		t.Fatalf("%d message(s) for the hypervisor persona reached the switch worker", n)
	}
	m.Setstate(sw, []byte(`{"_type":"setstate"}`))
	m.Command(sw, "power-cycle", []byte(`{"cmd":"power-cycle","port":1}`))
	if n := len(iw.ch); n != 2 {
		t.Fatalf("the switch persona's own messages must still arrive: %d", n)
	}
}
