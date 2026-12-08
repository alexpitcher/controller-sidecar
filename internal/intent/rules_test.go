package intent

import (
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

const exampleRules = `
rules:
  - name: desc
    key: '^t\.port\.(\d+)\.name$'
    op: description
  - name: poe
    key: '^t\.port\.(\d+)\.poe$'
    op: poe
    map: {"off": "off", "auto": "on"}
  - name: dis
    key: '^t\.port\.(\d+)\.disabled$'
    op: admin
    map: {"1": "down", "0": "up"}
`

func TestRulesValidation(t *testing.T) {
	if _, err := ParseRules([]byte(exampleRules)); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"unknown op":     "rules:\n  - {name: a, key: '^(\\d+)$', op: reboot}\n",
		"no group":       "rules:\n  - {name: a, key: '^x$', op: description}\n",
		"bad regexp":     "rules:\n  - {name: a, key: '(', op: description}\n",
		"poe no map":     "rules:\n  - {name: a, key: '^(\\d+)$', op: poe}\n",
		"poe bad target": "rules:\n  - {name: a, key: '^(\\d+)$', op: poe, map: {\"x\": \"toggle\"}}\n",
		"desc with map":  "rules:\n  - {name: a, key: '^(\\d+)$', op: description, map: {\"x\": \"y\"}}\n",
		"unknown field":  "rules:\n  - {name: a, key: '^(\\d+)$', op: description, shell: x}\n",
		"no rules":       "rules: []\n",
		"no name":        "rules:\n  - {key: '^(\\d+)$', op: description}\n",
	} {
		if _, err := ParseRules([]byte(bad)); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
	// the shipped example parses (its keys are placeholders, but the shape is valid)
}

func TestExtractKeepsOnlyMatchingLinesAndDropsSecrets(t *testing.T) {
	rs, _ := ParseRules([]byte(exampleRules))
	text := "# switch\nt.port.5.name=Desk\nt.port.2.poe=off\nwireless.1.psk=HUNTER2-WIFI-KEY\nusers.1.password=$6$hash\nt.port.x.name=bad index\nunrelated=1\n"
	st := rs.Extract(text)
	if len(st) != 2 || st[cfgKey{"desc", 5}] != "Desk" || st[cfgKey{"poe", 2}] != "off" {
		t.Fatalf("%v", st)
	}
	for k, v := range st {
		if strings.Contains(k.Rule+v, "HUNTER2") || strings.Contains(v, "$6$") {
			t.Fatalf("a secret line was kept: %v", st)
		}
	}
}

func TestRulesDiffAppliesChangesAndRestoresOnRemoval(t *testing.T) {
	rs, _ := ParseRules([]byte(exampleRules))
	a := rs.Extract("t.port.5.name=Port 5\nt.port.2.poe=auto\n")
	b := rs.Extract("t.port.5.name=Desk\nt.port.2.poe=off\nt.port.7.disabled=1\nt.port.9.poe=pasv24\n")
	ch, sk := rs.Diff(a, b)
	got := map[string]bool{}
	for _, c := range ch {
		got[string(c.Kind)+"="+c.Value+"@"+string(rune('0'+c.Idx))] = c.Restore
	}
	for _, want := range []string{"description=Desk@5", "poe=off@2", "admin=down@7"} {
		if _, ok := got[want]; !ok {
			t.Errorf("missing %s in %v", want, got)
		}
	}
	if len(sk) != 1 || !strings.Contains(sk[0], `"pasv24"`) {
		t.Errorf("an unmapped value is reported, not applied: %v", sk)
	}
	// identical: nothing
	if ch, sk := rs.Diff(a, a); len(ch)+len(sk) != 0 {
		t.Fatalf("%v %v", ch, sk)
	}
	// the key disappears: restore
	c := rs.Extract("t.port.5.name=Desk\n")
	ch, _ = rs.Diff(b, c)
	restores := 0
	for _, x := range ch {
		if x.Restore && (x.Kind == writeguard.KindPoE || x.Kind == writeguard.KindAdmin) {
			restores++
		}
	}
	if restores != 3 { // poe on 2 and 9, admin on 7 (9's poe never applied: the worker skips it for lack of a baseline)
		t.Fatalf("restores = %d: %v", restores, ch)
	}
}

func TestDefaultPortNameMeansUnset(t *testing.T) {
	rs, err := ParseRules([]byte(exampleRules))
	if err != nil {
		t.Fatal(err)
	}
	k := cfgKey{Idx: 20, Rule: "desc"}
	ch, _ := rs.Diff(CfgState{k: "Printer"}, CfgState{k: "Port 20"})
	if len(ch) != 1 || !ch[0].Restore {
		t.Fatalf("a default name must restore the switch description: %+v", ch)
	}
	if ch, _ := rs.Diff(CfgState{k: "Port 20"}, CfgState{k: "Port 20"}); len(ch) != 0 {
		t.Fatalf("%+v", ch)
	}
	if !isDefaultPortName(25, "QSFP28 1") || isDefaultPortName(20, "Port 21") {
		t.Fatal("default-name rule")
	}
}
