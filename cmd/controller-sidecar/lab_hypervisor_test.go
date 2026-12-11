package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/identity"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/render"
	"github.com/alexpitcher/controller-sidecar/internal/tlspin"
	"github.com/alexpitcher/controller-sidecar/internal/unifictl"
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
	// With the opt-in the switch persona does name it, on port 5.
	sw2, hv2, _ := hvRun(t, `{name: "pve1", switch_port: "1/1/5", synthetic_lldp_row: true}`, clientsFixture)
	found := false
	for _, r := range sw2["lldp_table"].([]any) {
		if r := r.(map[string]any); r["chassis_id"] == hv2["mac"] {
			found = r["local_port_idx"] == float64(5) && r["port_id"] == "Port 48" && r["local_port_name"] == "Port 5"
		}
	}
	if !found {
		t.Fatalf("synthetic_lldp_row: the switch persona must name the hypervisor persona on port 5: %v", sw2["lldp_table"])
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

// A hypervisor on a real UniFi device's port (docs/36 section 8): of the listed
// MACs, the one the switch has behind its uplink is below the persona, which
// names that device's port; the switch persona reports what it did before.
func TestHypervisorBelowAnUpstreamDeviceEndToEnd(t *testing.T) {
	plain, _, _ := hvRun(t, "", clientsFixture)
	sw, hv, text := hvRun(t, `{name: "pve1", upstream_mac: "02:00:5e:00:0f:01", upstream_port: 4, guest_macs: ["02:00:5e:00:00:05", "02:00:5e:00:00:03", "02:00:5e:00:0e:01"]}`, clientsFixture)
	if hv == nil {
		t.Fatalf("the hypervisor persona did not inform:\n%s", text)
	}
	if p1, _ := tableOf(t, hv, 1); !reflect.DeepEqual(p1, []string{"02:00:5e:00:00:05"}) {
		t.Fatalf("hypervisor port 1: %v", p1)
	}
	if p2, _ := tableOf(t, hv, 2); len(p2) != 0 {
		t.Fatalf("a listed MAC on an access port of the switch, or one the switch does not have, is not shown: %v", p2)
	}
	lldp := hv["lldp_table"].([]any)
	if l := lldp[0].(map[string]any); len(lldp) != 1 || l["chassis_id"] != "02:00:5e:00:0f:01" || l["port_id"] != "Port 4" || l["local_port_idx"] != float64(48) {
		t.Fatalf("lldp_table: %v", lldp)
	}
	for _, idx := range []int{5, 6, 7} {
		was, _ := tableOf(t, plain, idx)
		if got, _ := tableOf(t, sw, idx); !reflect.DeepEqual(got, was) {
			t.Fatalf("switch port %d changed: %v, was %v", idx, got, was)
		}
	}
	if !reflect.DeepEqual(sw["lldp_table"], plain["lldp_table"]) {
		t.Fatal("the switch persona's neighbours changed")
	}
	// The lab request's own scene (agent-inbox, docs/36 section 8): the probe's
	// gateway, host and guests, as its fixture and config give them.
	_, lab, text2 := hvRun(t, `{name: "pve1", upstream_mac: "02:ab:78:00:00:01", upstream_port: 3, host_mac: "02:ab:78:00:00:97", guest_macs: ["02:ab:78:00:01:01", "02:ab:78:00:01:02", "02:ab:78:00:01:03", "02:ab:78:00:01:04"]}`, "../../testdata/aoscx/synthetic-clients-behind-uplink.json")
	if lab == nil {
		t.Fatalf("the lab scene did not inform:\n%s", text2)
	}
	for i, want := range []string{"02:ab:78:00:01:01", "02:ab:78:00:01:02", "02:ab:78:00:01:03"} {
		if got, _ := tableOf(t, lab, i+1); !reflect.DeepEqual(got, []string{want}) {
			t.Fatalf("lab scene, hypervisor port %d: %v", i+1, got)
		}
	}
	if got, _ := tableOf(t, lab, 4); len(got) != 0 {
		t.Fatalf("lab scene: a listed guest the switch does not have, or the host, on port 4: %v", got)
	}
	ift := lab["if_table"].([]any)
	if l := lab["lldp_table"].([]any)[0].(map[string]any); l["chassis_id"] != "02:ab:78:00:00:01" || l["port_id"] != "Port 3" || len(ift) != 2 || ift[1].(map[string]any)["mac"] != "02:ab:78:00:00:97" {
		t.Fatalf("lab scene: lldp %v if_table %v", l, ift)
	}
	if !strings.Contains(text, "below port 4 of the UniFi device named in upstream_mac") {
		t.Errorf("output:\n%s", text)
	}
}

func TestHypervisorHostMACEndToEnd(t *testing.T) {
	sw, hv, text := hvRun(t, `{name: "pve1", switch_port: "1/1/5", host_mac: "02:00:5E:00:00:01"}`, clientsFixture)
	if hv == nil {
		t.Fatalf("the hypervisor persona did not inform:\n%s", text)
	}
	ift := hv["if_table"].([]any)
	if len(ift) != 2 || ift[0].(map[string]any)["mac"] != hv["mac"] || ift[1].(map[string]any)["mac"] != "02:00:5e:00:00:01" || ift[1].(map[string]any)["name"] != "eth1" {
		t.Fatalf("if_table: %v", ift)
	}
	if _, has := ift[1].(map[string]any)["ip"]; has {
		t.Fatal("the host's interface carries no address")
	}
	if p1, _ := tableOf(t, hv, 1); !reflect.DeepEqual(p1, []string{"02:00:5e:00:00:02"}) {
		t.Fatalf("only the guest is below: %v", p1)
	}
	if p2, _ := tableOf(t, hv, 2); len(p2) != 0 {
		t.Fatalf("the host must not be a client: %v", p2)
	}
	if got, _ := tableOf(t, sw, 5); !reflect.DeepEqual(got, []string{hv["mac"].(string)}) {
		t.Fatalf("switch port 5: %v", got)
	}
	if hv["mac"] == "02:00:5e:00:00:01" || !config.IsDocumentationIP(hv["ip"].(string)) {
		t.Fatal("the identity stays virtual and the address a placeholder")
	}
	if !strings.Contains(text, "host_mac is set") {
		t.Errorf("the banner must say so:\n%s", text)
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

	// The speed of an aggregate, through the service's own path from the
	// switch's replies to the inform (issue #5; a first version summed nothing
	// on a real switch, because it took the rendered speed for another type).
	// Both members have link at 25G in the fixture.
	for name, tc := range map[string]struct {
		active     string
		speed, max float64
	}{
		"both forward":  {`, "active_members": ["1/1/27", "1/1/28"]`, 50000, 50000},
		"active-backup": {`, "active_members": ["1/1/28"]`, 25000, 50000},
		"not reported":  {``, 25000, 50000},
	} {
		body := `{"macs": [], "aggregates": [{"name": "lag2", "members": ["1/1/27", "1/1/28"]` + tc.active + `, "macs": [
   {"port": "lag2", "mac": "02:00:5e:00:00:11", "vlan": 10}]}]}`
		if err := os.WriteFile(fx, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		sw, hv, text := hvRun(t, `{name: "pve1", switch_port: "lag2"}`, fx)
		if hv == nil {
			t.Fatalf("%s: the hypervisor persona did not inform:\n%s", name, text)
		}
		eth0 := hv["if_table"].([]any)[0].(map[string]any)
		_, up := tableOf(t, hv, 48)
		_, guest := tableOf(t, hv, 1)
		if eth0["speed"] != tc.speed || eth0["max_speed"] != tc.max || up["speed"] != tc.speed || guest["speed"] != tc.speed {
			t.Errorf("%s: eth0 %v of %v, uplink port %v, guest port %v; want %v of %v", name, eth0["speed"], eth0["max_speed"], up["speed"], guest["speed"], tc.speed, tc.max)
		}
		for _, idx := range []int{27, 28} {
			if _, r := tableOf(t, sw, idx); r["speed"] != float64(25000) {
				t.Errorf("%s: switch port %d must keep its own 25G: %v", name, idx, r["speed"])
			}
		}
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
		"host is a persona": {func() *config.Config {
			c := mk("1/1/5", "")
			c.Personas.Hypervisors[0].HostMAC = "02:00:00:00:00:bb"
			return c
		}(), seed, pm, map[string]string{"02:00:00:00:00:bb": "switch"}, "host_mac"},
	}
	below := func(up string, guests ...string) *config.Config {
		return &config.Config{Personas: config.Personas{Hypervisors: []config.HypervisorPersona{{Name: "pve1", UpstreamMAC: up, UpstreamPort: 4, GuestMACs: guests}}}}
	}
	cases["upstream is a persona"] = struct {
		cfg   *config.Config
		seed  string
		pm    *render.PortMap
		taken map[string]string
		want  string
	}{below("02:00:00:00:00:bb", "02:00:00:00:00:01"), seed, pm, map[string]string{"02:00:00:00:00:bb": "switch"}, "use switch_port"}
	cases["guest is a persona"] = struct {
		cfg   *config.Config
		seed  string
		pm    *render.PortMap
		taken map[string]string
		want  string
	}{below("02:00:00:00:00:0f", "02:00:00:00:00:bb"), seed, pm, map[string]string{"02:00:00:00:00:bb": "ap"}, "guest_macs"}
	if plans, err := planHypervisors(below("02-00-00-00-00-0F", "02:00:00:00:00:01"), seed, pm, map[string]string{}); err != nil || plans[0].upMAC != "02:00:00:00:00:0f" || plans[0].upPort != 4 || plans[0].lag || !plans[0].guests["02:00:00:00:00:01"] {
		t.Fatalf("below an upstream device: %+v %v", plans, err)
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

const (
	swPersonaMAC = "02:00:00:aa:00:01"
	apPersonaMAC = "02:00:00:aa:00:02"
	hvPersonaMAC = "02:00:00:aa:00:03"
)

// notTheSwitch are the devices a controller setting can be addressed to that
// are not the switch persona; notTheAP likewise for the access point persona.
var (
	notTheSwitch = map[string]string{"hypervisor persona": hvPersonaMAC, "unknown device": "02:00:00:aa:00:99", "access point persona": apPersonaMAC, "no MAC": "", "not a MAC": "m"}
	notTheAP     = map[string]string{"hypervisor persona": hvPersonaMAC, "unknown device": "02:00:00:aa:00:99", "switch persona": swPersonaMAC, "no MAC": "", "not a MAC": "m"}
)

// The switch worker itself refuses what was not sent to the switch persona
// (issue #5): no router in front of it is relied on. The same setting sent to
// the switch persona is written, so the refusals are not an accident.
func TestSwitchWorkerActsOnlyOnTheSwitchPersona(t *testing.T) {
	sw := newWriteSwitch(t)
	sw.desc["1/1/5"] = "original"
	iw, ls := newWorker(t, sw, true)
	ctx := context.Background()
	iw.handle(ctx, setstate()) // the baseline
	change := setstate(map[string]any{"port_idx": 5.0, "name": "Desk", "poe_mode": "off"})
	power := []byte(`{"_type":"cmd","cmd":"power-cycle","port":5}`)
	send := func(mac string) {
		iw.Setstate(mac, change)
		iw.SystemCfg(mac, "t.port.5.name=Desk")
		iw.Command(mac, "power-cycle", power)
	}
	for who, mac := range notTheSwitch {
		send(mac)
		// and through the router, with and without its own knowledge of the device
		for _, m := range []*muxSink{{sw: iw}, {sw: iw, apMAC: apPersonaMAC, passive: map[string]bool{hvPersonaMAC: true}}} {
			m.Setstate(mac, change)
			m.SystemCfg(mac, "t.port.5.name=Desk")
			m.Command(mac, "power-cycle", power)
		}
		if len(iw.ch) != 0 || sw.patches() != 0 || sw.desc["1/1/5"] != "original" {
			t.Fatalf("a setting addressed to the %s reached the switch worker (%d queued, %d writes)\n%s", who, len(iw.ch), sw.patches(), ls.text())
		}
	}
	unset, _ := newWorker(t, sw, true)
	unset.device = ""
	unset.Setstate(swPersonaMAC, change)
	if len(unset.ch) != 0 {
		t.Fatal("a worker that was not told its device accepts nothing")
	}
	// positive control: the same setting, addressed to the switch persona (any spelling of its MAC)
	(&muxSink{sw: iw, apMAC: apPersonaMAC}).Setstate(strings.ToUpper(swPersonaMAC), change)
	if len(iw.ch) != 1 {
		t.Fatalf("the switch persona's own setting must be queued: %d", len(iw.ch))
	}
	iw.handle(ctx, (<-iw.ch).body)
	if sw.desc["1/1/5"] != "Desk" || !sw.poeOff["1/1/5"] {
		t.Fatalf("the switch persona's own setting must be written: %q\n%s", sw.desc["1/1/5"], ls.text())
	}
}

// The access point worker likewise.
func TestAPWorkerActsOnlyOnTheAPPersona(t *testing.T) {
	f := &fakeAP{}
	w := newAPWorker(f, true, "", nil)
	w.device = apPersonaMAC
	ctx := context.Background()
	w.handle(ctx, apWLAN) // the baseline
	change := strings.Replace(apWLAN, "radio.2.channel=auto", "radio.2.channel=44", 1)
	off, sta := false, "02:00:00:aa:01:01"
	send := func(mac string) {
		w.SystemCfg(mac, change)
		w.Setparam(mac, &off, &sta)
		w.Command(mac, "block-sta", []byte(`{"cmd":"block-sta","mac":"02:00:00:aa:01:01"}`))
	}
	for who, mac := range notTheAP {
		send(mac)
		for _, m := range []*muxSink{{ap: w}, {ap: w, apMAC: apPersonaMAC, passive: map[string]bool{hvPersonaMAC: true}}} {
			m.SystemCfg(mac, change)
			m.Setparam(mac, &off, &sta)
			m.Command(mac, "block-sta", nil)
		}
		if len(w.ch) != 0 || len(w.actCh) != 0 || len(f.calls) != 0 {
			t.Fatalf("a setting addressed to the %s reached the access point worker: %d %d %v", who, len(w.ch), len(w.actCh), f.calls)
		}
	}
	unset := newAPWorker(f, true, "", nil)
	unset.SystemCfg(apPersonaMAC, change)
	if len(unset.ch) != 0 {
		t.Fatal("a worker that was not told its device accepts nothing")
	}
	// positive control
	m := &muxSink{ap: w, apMAC: apPersonaMAC}
	m.SystemCfg(strings.ToUpper(apPersonaMAC), change)
	m.Setparam(apPersonaMAC, &off, nil)
	if len(w.ch) != 1 || len(w.actCh) != 1 {
		t.Fatalf("the access point persona's own settings must be queued: %d %d", len(w.ch), len(w.actCh))
	}
	w.handle(ctx, <-w.ch)
	if got := strings.Join(f.calls, "|"); !strings.Contains(got, "radio 5 44") {
		t.Fatalf("the access point persona's own setting must be written: %v", f.calls)
	}
}

// Mode production refuses the block until the lab run, with one override that
// does nothing else; without the block the mode is not affected.
func TestHypervisorPersonasRefusedInProduction(t *testing.T) {
	with := func(mode string, n int) *config.Config {
		c := &config.Config{Mode: mode}
		for i := 0; i < n; i++ {
			c.Personas.Hypervisors = append(c.Personas.Hypervisors, config.HypervisorPersona{Name: "pve", SwitchPort: "1/1/5"})
		}
		return c
	}
	if err := allowHypervisors(with("production", 1), false); err == nil || !strings.Contains(err.Error(), "-"+ackHypervisorPersona) || !strings.Contains(err.Error(), "docs/36") {
		t.Fatalf("production without the flag must be refused and name the flag: %v", err)
	}
	row := with("production", 1)
	row.Personas.Hypervisors[0].SyntheticLLDPRow = true
	if err := allowHypervisors(row, true); err == nil || !strings.Contains(err.Error(), "synthetic_lldp_row") {
		t.Fatalf("synthetic_lldp_row must be refused in production even with the flag: %v", err)
	}
	row.Mode = "lab"
	if err := allowHypervisors(row, false); err != nil {
		t.Fatalf("synthetic_lldp_row in mode lab: %v", err)
	}
	for name, c := range map[string]struct {
		cfg *config.Config
		ack bool
	}{
		"production with the flag": {with("production", 1), true},
		"production, no block":     {with("production", 0), false},
		"lab":                      {with("lab", 1), false},
	} {
		if err := allowHypervisors(c.cfg, c.ack); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// and the plan itself makes the check: the same options plan in mode lab,
	// are refused in mode production, and plan again with the flag.
	tmp := t.TempDir()
	b, _ := os.ReadFile("../../config.lab.example.yaml")
	lab := strings.Replace(string(b), "\npersonas:\n", "\npersonas:\n  hypervisors:\n    - {name: \"pve1\", switch_port: \"1/1/5\"}\n", 1)
	seed := filepath.Join(tmp, "seed")
	os.WriteFile(seed, []byte(hvSeed), 0o600)
	plan := func(mode string, ack bool) error {
		p := filepath.Join(tmp, mode+".yaml")
		os.WriteFile(p, []byte(strings.Replace(lab, "mode: lab", "mode: "+mode, 1)), 0o600)
		o := goodOpts(t)
		o.ConfigPath, o.MAC, o.SeedFile, o.AckHypervisorPersona, o.Production = p, "", seed, ack, mode == "production"
		_, err := planLab(o)
		return err
	}
	if err := plan("lab", false); err != nil {
		t.Fatalf("mode lab: %v", err)
	}
	if err := plan("production", false); err == nil || !strings.Contains(err.Error(), ackHypervisorPersona) {
		t.Fatalf("mode production must be refused by the plan: %v", err)
	}
	if err := plan("production", true); err != nil {
		t.Fatalf("mode production with the flag: %v", err)
	}
}

func TestHypervisorRenameTargets(t *testing.T) {
	plan := &labPlan{mac: "02:00:00:aa:00:01", modelID: "USWF001", hv: []*hvPlan{{name: "pve1", role: "hypervisor-1", mac: "02:00:00:aa:00:03", modelID: "USL48B"}}}
	ts := renameTargets(plan, nil, nil)
	hv := ts[len(ts)-1]
	if hv.Role != "hypervisor-1" || !hv.Recheck || hv.WantName() != "pve1" {
		t.Fatalf("%+v", hv)
	}
	def := map[string]bool{}
	for _, n := range hv.DefaultNames {
		def[n] = true
	}
	if !def["USW-48-G2"] || !def["USL48B"] || def["pve1"] {
		t.Fatalf("default names: %v", hv.DefaultNames)
	}
	if ts[0].Recheck {
		t.Fatal("the switch persona's owner decision is not looked at again")
	}
}

// The home install's state, exactly: 0.3.0-alpha.2 had written the hypervisor
// device into controller-rename.json as named by its owner, because it did not
// know the controller's default name for the model. A later version must
// rename it at its next start, from that file, and must leave alone a switch
// persona recorded the same way.
func TestHypervisorRenameFromThePersistedOwnerDecision(t *testing.T) {
	const swMAC, hvMAC = "02:00:00:aa:00:01", "02:00:00:aa:00:03"
	names := map[string]string{swMAC: "My switch", hvMAC: "USW-48-G2"}
	var mu sync.Mutex
	var puts []string
	// as UniFi Network 11.1.61 does: for staleFor reads after a write the
	// device list still shows the name from before it
	staleFor, staleLeft, staleName := 0, 0, ""
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		const dev, rest = "/proxy/network/api/s/default/stat/device/", "/proxy/network/api/s/default/rest/device/"
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, dev):
			mac := strings.TrimPrefix(r.URL.Path, dev)
			data := []map[string]any{}
			if n, ok := names[mac]; ok {
				if mac == hvMAC && staleLeft > 0 {
					staleLeft--
					n = staleName
				}
				data = append(data, map[string]any{"_id": "id-" + mac, "mac": mac, "name": n})
			}
			json.NewEncoder(w).Encode(map[string]any{"meta": map[string]string{"rc": "ok"}, "data": data})
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, rest):
			var body map[string]string
			json.NewDecoder(r.Body).Decode(&body)
			mac := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, rest), "id-")
			staleLeft, staleName = staleFor, names[mac]
			names[mac] = body["name"]
			puts = append(puts, mac+"="+body["name"])
			json.NewEncoder(w).Encode(map[string]any{"meta": map[string]string{"rc": "ok"}, "data": []any{}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	c, err := unifictl.NewClient(srv.URL, "", "k", hex.EncodeToString(sum[:]), "", tlspin.Named)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	state := filepath.Join(dir, "controller-rename.json")
	// the file as 0.3.0-alpha.2 left it
	if err := os.WriteFile(state, []byte(`{"`+swMAC+`":"owner","`+hvMAC+`":"owner"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := &labPlan{mac: swMAC, modelID: "USWF001", hv: []*hvPlan{{name: "pve1", role: "hypervisor-1", mac: hvMAC, modelID: "USL48B"}}}
	ts := renameTargets(plan, func() model.SwitchSnapshot { return model.SwitchSnapshot{Hostname: "sw-real"} }, nil)

	// First start: the controller lags longer than the read-back waits. The
	// write is made, not undone, recorded as unconfirmed, and the pass says
	// there is still something to look at (this is where 4e6c353 wrote the old
	// name back and stopped).
	mu.Lock()
	staleFor = 100
	mu.Unlock()
	first := renamerFor(c, dir)
	first.ReadBackTries, first.ReadBackWait = 3, time.Millisecond
	if pending := renamePass(context.Background(), first, ts); pending != 1 {
		t.Fatalf("an unconfirmed rename must be looked at again: pending %d", pending)
	}
	mu.Lock()
	got, sw, hv := append([]string(nil), puts...), names[swMAC], names[hvMAC]
	staleLeft = 0 // by the next pass the controller has caught up
	mu.Unlock()
	if hv != "pve1" || sw != "My switch" || !reflect.DeepEqual(got, []string{hvMAC + "=pve1"}) {
		t.Fatalf("one write of the wanted name, nothing undone, nothing else touched: hv %q, switch %q, writes %v", hv, sw, got)
	}
	if b, _ := os.ReadFile(state); strings.Contains(string(b), hvMAC) {
		t.Fatalf("the wrong owner decision must be gone from the file: %s", b)
	}
	if a, _ := os.ReadFile(filepath.Join(dir, "controller-audit.jsonl")); !strings.Contains(string(a), `"action":"unconfirmed"`) || strings.Contains(string(a), "reverted") {
		t.Fatalf("audit after the first pass: %s", a)
	}
	// The next pass of the same run finds the name in place and settles it.
	if pending := renamePass(context.Background(), first, ts); pending != 0 {
		t.Fatalf("pending %d", pending)
	}
	b, _ := os.ReadFile(state)
	var done map[string]string
	json.Unmarshal(b, &done)
	if done[hvMAC] != "already" || done[swMAC] != "owner" {
		t.Fatalf("state file: %s", b)
	}
	if strings.Count(func() string { b, _ := os.ReadFile(filepath.Join(dir, "controller-audit.jsonl")); return string(b) }(), "\n") != 1 {
		t.Fatal("exactly one audit row: the unconfirmed write")
	}

	// A controller that answers at once (or within the read-back): one row, renamed.
	dir2 := t.TempDir()
	os.WriteFile(filepath.Join(dir2, "controller-rename.json"), []byte(`{"`+hvMAC+`":"owner"}`), 0o600)
	mu.Lock()
	names[hvMAC], puts, staleFor, staleLeft = "USW-48-G2", nil, 2, 0
	mu.Unlock()
	quick := renamerFor(c, dir2)
	quick.ReadBackTries, quick.ReadBackWait = 5, time.Millisecond
	if pending := renamePass(context.Background(), quick, ts[len(ts)-1:]); pending != 0 {
		t.Fatalf("pending %d", pending)
	}
	if a, _ := os.ReadFile(filepath.Join(dir2, "controller-audit.jsonl")); !strings.Contains(string(a), `"action":"renamed"`) || !strings.Contains(string(a), `"role":"hypervisor-1"`) || strings.Count(string(a), "\n") != 1 {
		t.Fatalf("audit: %s", a)
	}
	mu.Lock()
	staleFor = 0
	mu.Unlock()
	// the next start, and a second pass in the same run: nothing more is written
	r := renamerFor(c, dir)
	renamePass(context.Background(), r, ts)
	renamePass(context.Background(), r, ts)
	mu.Lock()
	defer mu.Unlock()
	if len(puts) != 1 {
		t.Fatalf("written again: %v", puts)
	}
}
