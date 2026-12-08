package intent

import (
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

func dev(entries ...map[string]any) map[string]any {
	var a []any
	for _, e := range entries {
		a = append(a, e)
	}
	return map[string]any{"port_overrides": a}
}

func TestParseAndUnknownKeys(t *testing.T) {
	st, err := Parse(dev(map[string]any{"port_idx": 5.0, "name": "Desk", "poe_mode": "off", "forward": "disabled", "portconf_id": "x", "isolation": true}))
	if err != nil {
		t.Fatal(err)
	}
	e := st[5]
	if *e.Name != "Desk" || *e.PoEMode != "off" || *e.Forward != "disabled" || strings.Join(e.Other, ",") != "isolation,portconf_id" {
		t.Fatalf("%+v", e)
	}
	if st, err := Parse(map[string]any{}); err != nil || len(st) != 0 {
		t.Fatalf("no overrides is empty, not an error: %v %v", st, err)
	}
	for _, bad := range []map[string]any{
		{"port_overrides": "x"}, {"port_overrides": []any{"x"}}, {"port_overrides": []any{map[string]any{"name": "a"}}},
		{"port_overrides": []any{map[string]any{"port_idx": 2.5}}},
	} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("%v must be rejected, not guessed at", bad)
		}
	}
}

func TestDiffIsEdgeTriggeredAndAllowlisted(t *testing.T) {
	a, _ := Parse(dev(map[string]any{"port_idx": 5.0, "name": "Old"}))
	// identical state: nothing
	if ch, sk := Diff(a, a); len(ch)+len(sk) != 0 {
		t.Fatalf("no change, no ops: %v %v", ch, sk)
	}
	b, _ := Parse(dev(
		map[string]any{"port_idx": 5.0, "name": "New", "poe_mode": "off"},
		map[string]any{"port_idx": 6.0, "forward": "disabled", "poe_mode": "pasv24", "speed": 1000.0},
	))
	ch, sk := Diff(a, b)
	got := map[string]string{}
	for _, c := range ch {
		got[strings.Join([]string{string(c.Kind), c.Value}, "=")+"@"+string(rune('0'+c.Idx))] = "x"
	}
	for _, want := range []string{"description=New@5", "poe=off@5", "admin=down@6"} {
		if _, ok := got[want]; !ok {
			t.Errorf("missing change %s in %v", want, got)
		}
	}
	joined := strings.Join(sk, "|")
	if !strings.Contains(joined, `poe_mode "pasv24"`) || !strings.Contains(joined, `key "speed"`) {
		t.Errorf("unsupported values and keys are reported, not applied: %v", sk)
	}
	// reverting: poe back to default, name removed, forwarding restored
	c, _ := Parse(dev(map[string]any{"port_idx": 6.0}))
	ch, _ = Diff(b, c)
	kinds := map[string]bool{}
	for _, x := range ch {
		kinds[string(x.Kind)+"/"+x.Value+"/"+map[bool]string{true: "restore", false: ""}[x.Restore]] = true
	}
	for _, want := range []string{"description//restore", "poe/on/", "admin/up/"} {
		if !kinds[want] {
			t.Errorf("missing %s in %v", want, kinds)
		}
	}
}

func TestResolveRestoresOnlyWhatWeChanged(t *testing.T) {
	j := Journal{}
	if _, why, ok := Resolve(Change{Kind: writeguard.KindDescription, Restore: true}, "1/1/5", j); ok || !strings.Contains(why, "never changed") {
		t.Fatalf("no baseline, no restore: %v %q", ok, why)
	}
	j.Remember("1/1/5", writeguard.KindDescription, "original")
	j.Remember("1/1/5", writeguard.KindDescription, "ignored second remember")
	op, _, ok := Resolve(Change{Kind: writeguard.KindDescription, Restore: true}, "1/1/5", j)
	if !ok || op.Value != "original" {
		t.Fatalf("%+v", op)
	}
	op, _, ok = Resolve(Change{Kind: writeguard.KindPoE, Value: "off"}, "1/1/5", j)
	if !ok || op.Value != "off" || op.Port != "1/1/5" {
		t.Fatalf("%+v", op)
	}
}
