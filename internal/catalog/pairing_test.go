package catalog

import (
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func lay(a, c int) []model.PortSpec {
	var l []model.PortSpec
	for i := 1; i <= a; i++ {
		l = append(l, model.PortSpec{NativeID: "1/1/" + itoa(i), Kind: model.KindAccess})
	}
	for i := a + 1; i <= a+c; i++ {
		l = append(l, model.PortSpec{NativeID: "1/1/" + itoa(i), Kind: model.KindUplink})
	}
	return l
}
func itoa(i int) string { return string(rune('0'+i/10)) + string(rune('0'+i%10)) }

func TestPairingTableDrivesTheChoiceWhenItFits(t *testing.T) {
	for sku, want := range map[string]string{"JL660A": "USWF001", "R8S89A": "USWF001", "S0G05A": "USWF001", "JL661A": "USLP48P"} {
		a, c := 24, 4
		if sku == "JL661A" {
			a = 48
		}
		fp := FingerprintOf(lay(a, c))
		fp.SKU = sku
		ch, err := ChooseSwitchFP(fp, lay(a, c), "")
		if err != nil {
			t.Fatalf("%s: %v", sku, err)
		}
		if ch.Persona.ModelCode != want || !strings.Contains(strings.Join(ch.Notes, ";"), "pairing table") {
			t.Errorf("%s -> %s %v, want %s", sku, ch.Persona.ModelCode, ch.Notes, want)
		}
	}
}

// A pairing that cannot show every port is not used (JL664A: 28 ports onto a
// 26-port model); the fallback keeps every port.
func TestPairingThatWouldLosePortsFallsBack(t *testing.T) {
	fp := FingerprintOf(lay(24, 4))
	fp.SKU = "JL664A"
	ch, err := ChooseSwitchFP(fp, lay(24, 4), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Map.Ports) != 28 || !strings.Contains(strings.Join(ch.Notes, ";"), "loses ports") {
		t.Fatalf("%d ports %v", len(ch.Map.Ports), ch.Notes)
	}
}

// When the total fits, the paired model is used and a port whose medium is
// full spills onto the other medium rather than being dropped.
func TestSpillKeepsEveryPort(t *testing.T) {
	m := assignPorts(lay(4, 2), []int{1, 2, 3, 4, 5}, []int{6})
	if len(m) != 6 {
		t.Fatalf("%v", m)
	}
}

// Rows 25 and 26 of the lab sweep: when a medium overflows, the real ports
// still land on ascending indexes.
func TestSpillKeepsRealPortsInAscendingOrder(t *testing.T) {
	// 12 copper + 4 cages on a model with 12 copper slots 1-12 and cages 17,18
	// plus copper 13,14 free: cages 13,14 spill onto 13,14, cages 15,16 take 17,18.
	copper := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14}
	cage := []int{17, 18}
	m := assignPorts(lay(12, 4), copper, cage)
	if len(m) != 16 {
		t.Fatalf("lost ports: %v", m)
	}
	last := 0
	for i, e := range m {
		if e.Idx <= last {
			t.Fatalf("port %d (%s) is on index %d after index %d: %v", i, e.Native, e.Idx, last, m)
		}
		last = e.Idx
	}
}

// The remap must never put more ports on the wrong medium than the placement.
func TestOrderingNeverWorsensTheMedia(t *testing.T) {
	// cages on indexes 1-4 and copper on 5-28 (USWF004-shaped, but with copper):
	// real copper must stay on copper slots even though that is not ascending.
	cage := []int{1, 2, 3, 4}
	var copper []int
	for i := 5; i <= 28; i++ {
		copper = append(copper, i)
	}
	m := assignPorts(lay(24, 4), copper, cage)
	for _, e := range m {
		isCage := e.Idx <= 4
		if e.Uplink != isCage {
			t.Fatalf("%s sits on the wrong medium: %+v", e.Native, e)
		}
	}
}

func TestTableVerdictAgainstCopperIsHonoured(t *testing.T) {
	fp := Fingerprint{Access: 24, Cages: 4, SKU: "S6X58A"}
	l := lay(24, 4)
	got, err := ChooseSwitchFP(fp, l, "S6X58A")
	if err != nil {
		t.Fatal(err)
	}
	if got.Persona.ModelCode == "USWF004" {
		t.Fatalf("USWF004 has no copper slots and the table says not to auto-map copper to it: %+v", got.Persona)
	}
	if len(got.Notes) == 0 || !strings.Contains(got.Notes[0], "not to auto-map copper") {
		t.Fatalf("no note: %v", got.Notes)
	}
}

// Run 27 of the lab sweep: a spill is announced whichever way the model was chosen.
func TestSpillNoteComesWithEveryChoicePath(t *testing.T) {
	// 12 copper + 4 cages, PoE, no SKU: matched by capability onto a model with 14 copper + 2 cages.
	l := lay(12, 4)
	got, err := ChooseSwitchFP(Fingerprint{Access: 12, Cages: 4}, l, "")
	if err != nil {
		t.Fatal(err)
	}
	p := got.Persona.ModelCode
	var spilled bool
	for _, c := range candidates() {
		if c.code == p {
			spilled = len(c.copper) < 12 || len(c.cage) < 4
		}
	}
	has := false
	for _, n := range got.Notes {
		if strings.Contains(n, "other medium's slots") {
			has = true
		}
	}
	if spilled != has {
		t.Fatalf("model %s spilled=%v but the note present=%v: %v", p, spilled, has, got.Notes)
	}
}

// Lab sweep: the persona name was the bare code for models whose database
// profile has no product name. It now comes from the maintainer's table.
func TestPersonaNameIsAProductNameNotABareCode(t *testing.T) {
	for _, code := range []string{"USWED72", "USWF004", "USWF006", "USWF066", "USWF069"} {
		n := ProductNameFor(code)
		if n == "" || n == code {
			t.Errorf("%s: no product name from the table (%q)", code, n)
		}
	}
	// a choice that lands on such a model shows the product name
	l := lay(12, 4)
	got, err := ChooseSwitchFP(Fingerprint{Access: 12, Cages: 4, SKU: "EX4000-12MP"}, l, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Persona.Name == got.Persona.ModelCode {
		t.Fatalf("persona name is the bare code %q", got.Persona.Name)
	}
}
