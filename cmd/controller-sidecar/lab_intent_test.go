package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/intent"
	"github.com/alexpitcher/controller-sidecar/internal/render"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

type logSink struct {
	mu sync.Mutex
	l  []string
}

func (s *logSink) f(format string, a ...any) {
	s.mu.Lock()
	s.l = append(s.l, fmt.Sprintf(format, a...))
	s.mu.Unlock()
}
func (s *logSink) text() string { s.mu.Lock(); defer s.mu.Unlock(); return strings.Join(s.l, "\n") }

func newWorker(t *testing.T, sw *writeSwitch, apply bool) (*intentWorker, *logSink) {
	pm, err := render.LoadPortMap("../../mapping/cx6300m-24sr10-to-eav-xg-24-poe.yaml")
	if err != nil {
		t.Fatal(err)
	}
	w := cxGuard(sw.session(t, true), writeguard.DefaultPolicy(), filepath.Join(t.TempDir(), "a.jsonl"))
	iw := newIntentWorker(pm, w, apply, "")
	iw.device = swPersonaMAC
	ls := &logSink{}
	iw.logf = ls.f
	return iw, ls
}

func setstate(overrides ...map[string]any) []byte {
	var a []any
	for _, o := range overrides {
		a = append(a, o)
	}
	b, _ := json.Marshal(map[string]any{"_type": "setstate", "cfgversion": "x", "port_overrides": a})
	return b
}

func TestWorkerBaselineThenChangeThenRestore(t *testing.T) {
	sw := newWriteSwitch(t)
	sw.desc["1/1/5"] = "original"
	iw, ls := newWorker(t, sw, true)
	ctx := context.Background()

	iw.handle(ctx, setstate(map[string]any{"port_idx": 9.0, "name": "already"}))
	if sw.patches() != 0 || !strings.Contains(ls.text(), "baseline taken") {
		t.Fatalf("first setstate is a baseline:\n%s", ls.text())
	}
	iw.handle(ctx, setstate(map[string]any{"port_idx": 9.0, "name": "already"})) // re-sent unchanged
	if sw.patches() != 0 {
		t.Fatal("a re-sent identical setstate must not write")
	}
	// a setstate without port_overrides says nothing about them
	iw.handle(ctx, []byte(`{"_type":"setstate","cfgversion":"y","radio_table":[]}`))
	if sw.patches() != 0 {
		t.Fatal("a setstate without port_overrides must not be read as 'all removed'")
	}
	iw.handle(ctx, setstate(map[string]any{"port_idx": 9.0, "name": "already"}, map[string]any{"port_idx": 5.0, "name": "Desk", "poe_mode": "off", "isolation": true}))
	if sw.desc["1/1/5"] != "Desk" || !sw.poeOff["1/1/5"] || sw.desc["1/1/9"] != "" {
		t.Fatalf("not applied correctly: %q %v %q\n%s", sw.desc["1/1/5"], sw.poeOff["1/1/5"], sw.desc["1/1/9"], ls.text())
	}
	if !strings.Contains(ls.text(), `key "isolation" is not in the allowlist`) {
		t.Errorf("unsupported keys are reported:\n%s", ls.text())
	}
	iw.handle(ctx, setstate(map[string]any{"port_idx": 9.0, "name": "already"}))
	if sw.desc["1/1/5"] != "original" || sw.poeOff["1/1/5"] {
		t.Fatalf("removing the override must restore: %q %v\n%s", sw.desc["1/1/5"], sw.poeOff["1/1/5"], ls.text())
	}
}

func TestWorkerDryRunAndProtectedPorts(t *testing.T) {
	sw := newWriteSwitch(t)
	iw, ls := newWorker(t, sw, false)
	ctx := context.Background()
	iw.handle(ctx, setstate())
	iw.handle(ctx, setstate(
		map[string]any{"port_idx": 5.0, "forward": "disabled"},
		map[string]any{"port_idx": 25.0, "forward": "disabled"},
		map[string]any{"port_idx": 27.0, "poe_mode": "off"},
		map[string]any{"port_idx": 29.0, "name": "x"},
		map[string]any{"port_idx": 1.0, "name": "ap"},
	))
	if sw.patches() != 0 {
		t.Fatalf("dry run and protected ports send no PATCH:\n%s", ls.text())
	}
	for _, want := range []string{"DRY RUN 1/1/5 admin=\"down\"", "unmapped or an uplink", "not in the allowed set"} {
		if !strings.Contains(ls.text(), want) {
			t.Errorf("missing %q:\n%s", want, ls.text())
		}
	}
}

func TestWorkerRestoredProvisioningIsTheBaseline(t *testing.T) {
	sw := newWriteSwitch(t)
	iw, ls := newWorker(t, sw, true)
	iw.SetBaseline(map[string]json.RawMessage{"port_overrides": json.RawMessage(`[{"port_idx":5,"name":"before restart"}]`)})
	iw.handle(context.Background(), setstate(map[string]any{"port_idx": 5.0, "name": "before restart"}))
	if sw.patches() != 0 || strings.Contains(ls.text(), "baseline taken") {
		t.Fatalf("an unchanged state after a restart writes nothing:\n%s", ls.text())
	}
	iw.handle(context.Background(), setstate(map[string]any{"port_idx": 5.0, "name": "changed while down"}))
	if sw.desc["1/1/5"] != "changed while down" {
		t.Fatalf("a change made while the sidecar was down is applied after restart:\n%s", ls.text())
	}
}

func TestWorkerIsNonBlockingAndUnderstandsOnlyWhatItKnows(t *testing.T) {
	sw := newWriteSwitch(t)
	iw, ls := newWorker(t, sw, true)
	for i := 0; i < 40; i++ {
		iw.Setstate(swPersonaMAC, setstate()) // nobody drains: must not block
	}
	if !strings.Contains(ls.text(), "queue full") {
		t.Error("overflow is reported, not blocking")
	}
	iw2, ls2 := newWorker(t, sw, true)
	iw2.handle(context.Background(), []byte(`{"_type":"setstate","port_overrides":"nonsense"}`))
	if sw.patches() != 0 || !strings.Contains(ls2.text(), "not understood") {
		t.Fatalf("an unparseable shape writes nothing:\n%s", ls2.text())
	}
	_ = time.Second
}

func TestLabFlagsForCXWrites(t *testing.T) {
	o := goodOpts(t)
	o.CXWrites = true
	if _, err := planLab(o); err == nil || !strings.Contains(err.Error(), "live-aoscx") {
		t.Fatalf("-cx-writes needs -live-aoscx: %v", err)
	}
	o = goodOpts(t)
	o.CXWritesApply = true
	if _, err := planLab(o); err == nil || !strings.Contains(err.Error(), "-cx-writes-apply needs -cx-writes") {
		t.Fatalf("%v", err)
	}
}

func TestWorkerCountsOutcomes(t *testing.T) {
	sw := newWriteSwitch(t)
	iw, _ := newWorker(t, sw, true)
	ctx := context.Background()
	iw.handle(ctx, setstate())
	iw.handle(ctx, setstate(map[string]any{"port_idx": 5.0, "name": "Desk", "isolation": true}, map[string]any{"port_idx": 25.0, "forward": "disabled"}))
	c := iw.Counts()
	if c["applied"] != 1 || c["ignored"] != 2 || c["failed"] != 0 {
		t.Fatalf("%v", c)
	}
}

func TestClientInsightIsOnByDefaultAndOptOutWorks(t *testing.T) {
	var tl config.Telemetry
	if !tl.Insights() || !tl.Names() {
		t.Fatal("client insight and names are ON by default")
	}
	f := false
	if (config.Telemetry{ClientInsights: &f}).Insights() || (config.Telemetry{ClientInsights: &f}).Names() {
		t.Fatal("client_insights: false turns everything off, names included")
	}
	if (config.Telemetry{IncludeRealClientNames: &f}).Names() || !(config.Telemetry{IncludeRealClientNames: &f}).Insights() {
		t.Fatal("include_real_client_names: false keeps insight but drops hostnames and IPs")
	}
	// the flags that used to gate it are gone
	if _, err := parseLabFlags([]string{"-ack-real-client-data"}, &bytes.Buffer{}); err == nil {
		t.Fatal("-ack-real-client-data no longer exists: real data is the default, not a feature")
	}
	if _, err := parseLabFlags([]string{"-no-cx-clients"}, &bytes.Buffer{}); err != nil {
		t.Fatalf("the opt-out exists: %v", err)
	}
}
func TestClientsFixtureReachesTheInformAsMACAndLLDPTables(t *testing.T) {
	mini := newMini(t)
	o := apOpts(t)
	o.ConfigPath = labConfigFor(t, mini.srv.URL+"/inform")
	o.ClientsFixture = "../../testdata/aoscx/synthetic-clients.json"
	o.Duration = 2500 * time.Millisecond
	var out bytes.Buffer
	if err := runLab(context.Background(), o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	mini.mu.Lock()
	p := mini.byModel["USWF001"]
	mini.mu.Unlock()
	rows, _ := p["port_table"].([]any)
	var p5 map[string]any
	var p25 map[string]any
	for _, r := range rows {
		m, _ := r.(map[string]any)
		switch m["port_idx"] {
		case 5.0:
			p5 = m
		case 25.0:
			p25 = m
		}
	}
	if mt, _ := p5["mac_table"].([]any); len(mt) != 2 {
		t.Fatalf("port 5 mac_table: %v", p5["mac_table"])
	}
	if _, has := p25["mac_table"]; has {
		t.Fatal("the uplink carries no mac_table")
	}
	if l, _ := p["lldp_table"].([]any); len(l) != 2 {
		t.Fatalf("lldp_table: %v", p["lldp_table"])
	}
	o2 := apOpts(t)
	o2.ClientsFixture = "x.json"
	o2.FixturePath = ""
	if _, err := planLab(o2); err == nil {
		t.Fatal("-clients-fixture needs -fixture")
	}
}

// system_cfg path end to end with rules: baseline, a change applied once,
// removal restores, secrets in the text never reach the logs.
func TestWorkerSystemCfgWithRules(t *testing.T) {
	sw := newWriteSwitch(t)
	sw.desc["1/1/5"] = "original"
	iw, ls := newWorker(t, sw, true)
	rules, err := intent.ParseRules([]byte("rules:\n  - {name: d, key: '^t\\.port\\.(\\d+)\\.name$', op: description}\n  - {name: p, key: '^t\\.port\\.(\\d+)\\.poe$', op: poe, map: {off: off, auto: on}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	iw.rules = rules
	ctx := context.Background()
	secret := "wireless.1.psk=SECRET-WIFI-KEY-123\n"
	iw.handleCfg(ctx, "# switch\nt.port.5.name=Port 5\n"+secret)
	if sw.patches() != 0 || !strings.Contains(ls.text(), "baseline") {
		t.Fatalf("baseline writes nothing:\n%s", ls.text())
	}
	iw.handleCfg(ctx, "# switch\nt.port.5.name=Desk\nt.port.2.poe=off\n"+secret)
	if sw.desc["1/1/5"] != "Desk" || !sw.poeOff["1/1/2"] {
		t.Fatalf("not applied: %q %v\n%s", sw.desc["1/1/5"], sw.poeOff["1/1/2"], ls.text())
	}
	n := sw.patches()
	iw.handleCfg(ctx, "# switch\nt.port.5.name=Desk\nt.port.2.poe=off\n"+secret)
	if sw.patches() != n {
		t.Fatal("an unchanged config must not write again")
	}
	iw.handleCfg(ctx, "# switch\n"+secret) // both keys gone
	if sw.desc["1/1/5"] != "original" || sw.poeOff["1/1/2"] {
		t.Fatalf("removal must restore: %q %v\n%s", sw.desc["1/1/5"], sw.poeOff["1/1/2"], ls.text())
	}
	if strings.Contains(ls.text(), "SECRET-WIFI-KEY") {
		t.Fatalf("the secret reached the logs:\n%s", ls.text())
	}
	// without rules a SystemCfg message is dropped on the spot
	iw2, _ := newWorker(t, sw, true)
	iw2.SystemCfg(swPersonaMAC, "t.port.5.name=X")
	if len(iw2.ch) != 0 {
		t.Fatal("no rules, no queueing of config text")
	}
}

func TestExampleRulesFileParses(t *testing.T) {
	if _, err := intent.LoadRules("../../mapping/controller-intents.example.yaml"); err != nil {
		t.Fatal(err)
	}
}

// The shipped rules use only keys observed on 10.6.109 (docs/15): the exact
// diff the controller sent for a port rename must become one description write,
// and the observed speed/duplex lines must produce no write.
func TestObservedRulesFileMapsRealControllerLines(t *testing.T) {
	rs, err := intent.LoadRules("../../mapping/controller-intents.yaml")
	if err != nil {
		t.Fatal(err)
	}
	prev := rs.Extract("switch.port.5.name=Port 5\nswitch.port.5.opmode=switch\n")
	cur := rs.Extract("switch.port.5.name=Synthetic Test\nswitch.port.5.opmode=switch\n" +
		"switch.port.5.autoneg=disabled\nswitch.port.5.duplex=enabled\nswitch.port.5.speed=1000\nswitch.port.5.ld_mode=disabled\n")
	ch, _ := rs.Diff(prev, cur)
	if len(ch) != 1 || ch[0].Idx != 5 || ch[0].Kind != writeguard.KindDescription || ch[0].Value != "Synthetic Test" {
		t.Fatalf("changes = %+v", ch)
	}
}

func TestObservedPoELinesMapAndDisabledStatusDoesNot(t *testing.T) {
	rs, err := intent.LoadRules("../../mapping/controller-intents.yaml")
	if err != nil {
		t.Fatal(err)
	}
	prev := rs.Extract("switch.port.5.poe=auto\nswitch.port.5.port-security=disabled\n")
	cur := rs.Extract("switch.port.5.poe=shutdown\nswitch.port.5.status=disabled\nswitch.port.5.port-security=enabled\n")
	ch, _ := rs.Diff(prev, cur)
	if len(ch) != 1 || ch[0].Kind != writeguard.KindPoE || ch[0].Value != "off" {
		t.Fatalf("changes = %+v (status=disabled must not shut a port)", ch)
	}
}

// A power-cycle of a persona port is PoE off then on of the mapped real port.
func TestWorkerPowerCycleIsPoEOffThenOn(t *testing.T) {
	sw := newWriteSwitch(t)
	iw, ls := newWorker(t, sw, true)
	iw.handlePowerCycle(context.Background(), []byte(`{"_type":"cmd","cmd":"power-cycle","port":5}`))
	txt := ls.text()
	if strings.Count(txt, "APPLIED power-cycle") != 2 || !strings.Contains(txt, "poe off") || !strings.Contains(txt, "poe on") {
		t.Fatalf("%s", txt)
	}
	if sw.poeOff["1/1/5"] {
		t.Fatalf("PoE must be back on: %v", sw.poeOff)
	}
	iw.handlePowerCycle(context.Background(), []byte(`{"_type":"cmd","cmd":"power-cycle","port":28}`))
	if !strings.Contains(ls.text(), "unmapped or an uplink") {
		t.Fatalf("%s", ls.text())
	}
}

func TestCfgStateSurvivesARestart(t *testing.T) {
	p := t.TempDir() + "/cfg.json"
	// a dry run records nothing as acted on (issue #14)
	d := &intentWorker{cfgPath: p, logf: func(string, ...any) {}}
	d.prevCfg = intent.CfgState{intent.CfgKey("name", 20): "only-a-dry-run"}
	d.saveCfgLocked()
	if _, err := os.Stat(p); err == nil {
		t.Fatal("a dry run saved the controller's state as if it had been applied")
	}
	a := &intentWorker{cfgPath: p, apply: true, logf: func(string, ...any) {}}
	a.prevCfg = intent.CfgState{intent.CfgKey("name", 20): "hpen-chaos-20"}
	a.saveCfgLocked()
	b := &intentWorker{cfgPath: p, logf: func(string, ...any) {}}
	b.loadCfgLocked()
	if b.prevCfg[intent.CfgKey("name", 20)] != "hpen-chaos-20" {
		t.Fatalf("state not restored: %v", b.prevCfg)
	}
	c := &intentWorker{cfgPath: p, logf: func(string, ...any) {}, uplinkWritable: func(string) bool { return false }}
	c.loadCfgLocked()
	if c.prevCfg != nil {
		t.Fatal("a lab-owned switch must re-apply everything, not diff against saved state")
	}
}
