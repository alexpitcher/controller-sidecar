package catalog

import (
	"bytes"
	"encoding/csv"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/mapping"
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
	for sku, want := range map[string]string{"JL660A": "USWF001", "R8S89A": "USWF001", "S0G05A": "USWF001", "JL661A": "US48PRO"} {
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

// Run 27 of the lab sweep: a spill is announced whichever way the model was
// chosen. Since issue #6 a capability match spills only with the opt-in.
func TestSpillNoteComesWithEveryChoicePath(t *testing.T) {
	// 12 copper + 4 cages, no SKU: with the opt-in, matched by capability onto a model with 16 copper + 2 cages.
	l := lay(12, 4)
	got, err := ChooseSwitchOpt(Fingerprint{Access: 12, Cages: 4}, l, "", Options{AllowMediumMismatch: true})
	if err != nil {
		t.Fatal(err)
	}
	if !spilled(got.Persona.ModelCode, 12, 4) || !hasSpillNote(got.Notes) {
		t.Fatalf("model %s: want a spill and its note: %v", got.Persona.ModelCode, got.Notes)
	}
}

func spilled(code string, access, cages int) bool {
	for _, c := range candidates() {
		if c.code == code {
			return len(c.copper) < access || len(c.cage) < cages
		}
	}
	return false
}

func hasSpillNote(notes []string) bool {
	return strings.Contains(strings.Join(notes, ";"), "other medium's slots")
}

// chassis is the switch of issue #6: an Aruba 5406R zl2 showing three line
// cards, 28 copper ports and 12 cages, more cages than any one model has.
func chassis() []model.PortSpec {
	var l []model.PortSpec
	add := func(slot string, from, to int, k model.PortKind) {
		for i := from; i <= to; i++ {
			l = append(l, model.PortSpec{NativeID: slot + strconv.Itoa(i), Kind: k})
		}
	}
	add("A", 1, 8, model.KindUplink)
	add("B", 1, 8, model.KindAccess)
	add("C", 1, 20, model.KindAccess)
	add("C", 21, 24, model.KindUplink)
	return l
}

// Issue #6: a capability match that would show a port as the other medium is
// refused, naming the ports, unless the operator accepts it.
func TestCapabilityMatchRefusesAMediumMismatch(t *testing.T) {
	l := chassis()
	poe := true
	fp := Fingerprint{Access: 28, Cages: 12, PoE: &poe, SKU: "J9850A"}
	if _, ok := PairingFor(fp.SKU); ok {
		t.Fatalf("%s has a pairing row now; this test needs a switch without one", fp.SKU)
	}
	_, err := ChooseSwitchFP(fp, l, "")
	var mm *MediumMismatchError
	if !errors.As(err, &mm) {
		t.Fatalf("want a MediumMismatchError, got %v", err)
	}
	if len(mm.CagesAsCopper) == 0 || len(mm.CopperAsCages) != 0 {
		t.Fatalf("ports named: cages as copper %v, copper as cages %v", mm.CagesAsCopper, mm.CopperAsCages)
	}
	for _, p := range mm.CagesAsCopper {
		if !strings.Contains(err.Error(), p) || (p[0] != 'A' && p < "C21") {
			t.Errorf("port %s: not a cage of the chassis, or not named in %q", p, err)
		}
	}
	if !strings.Contains(err.Error(), "personas.switch.allow_medium_mismatch") || !strings.Contains(err.Error(), "subset") {
		t.Errorf("the message names neither the opt-in nor the subset: %v", err)
	}

	got, err := ChooseSwitchOpt(fp, l, "", Options{AllowMediumMismatch: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Persona.ModelCode != mm.Code || len(got.Map.Ports) != len(l) || !hasSpillNote(got.Notes) {
		t.Fatalf("with the opt-in: %s (refusal named %s), %d of %d ports, notes %v", got.Persona.ModelCode, mm.Code, len(got.Map.Ports), len(l), got.Notes)
	}
}

// Where a model fits medium for medium, the opt-in changes nothing; where one
// fits only with more spare ports, it is chosen rather than a closer model
// that mixes media.
func TestCapabilityMatchWithoutMismatchIsUnaffected(t *testing.T) {
	for _, s := range [][2]int{{24, 4}, {48, 4}, {8, 2}, {16, 2}} {
		l := lay(s[0], s[1])
		a, err := ChooseSwitchFP(Fingerprint{Access: s[0], Cages: s[1]}, l, "")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := ChooseSwitchOpt(Fingerprint{Access: s[0], Cages: s[1]}, l, "", Options{AllowMediumMismatch: true})
		if a.Persona.ModelCode != b.Persona.ModelCode || spilled(a.Persona.ModelCode, s[0], s[1]) {
			t.Errorf("%v: %s by default, %s with the opt-in", s, a.Persona.ModelCode, b.Persona.ModelCode)
		}
	}
	got, err := ChooseSwitchFP(Fingerprint{Access: 12, Cages: 4}, lay(12, 4), "")
	if err != nil || spilled(got.Persona.ModelCode, 12, 4) || hasSpillNote(got.Notes) {
		t.Fatalf("12+4: %s %v %v", got.Persona.ModelCode, got.Notes, err)
	}
}

// A row of the pairing table that puts ports on the other medium is the
// maintainer's decision: it is used as before, without the opt-in.
func TestPairingRowWithAMediumMismatchIsStillUsed(t *testing.T) {
	fp := Fingerprint{Access: 12, Cages: 4, SKU: "EX4000-12P"}
	got, err := ChooseSwitchFP(fp, lay(12, 4), "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Persona.ModelCode != "USPM16P" || !hasSpillNote(got.Notes) || len(got.Map.Ports) != 16 {
		t.Fatalf("%s %v", got.Persona.ModelCode, got.Notes)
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

// unnamedCodes are the controller codes the carried database gives no display
// name for (its name is the code itself), so a row's unifi_model cannot be
// checked against it. Each entry is the name the table uses for that code.
var unnamedCodes = map[string]string{
	"USWF001": "EAV-XG-24-PoE", "USWF004": "ECS-24S-PoE", "USWF006": "ECS-48S-PoE", "USWF066": "ECS-Aggregation", "USWF069": "ECS-48-PoE",
	"USWED72": "USW-Pro-HD-24-PoE", "USWED73": "USW-Pro-HD-24", "USWED76": "USW-Pro-XG-8-PoE", "USWED77": "USW-Pro-XG-10-PoE",
}

// nameAliases are table names that are the same model as the database name
// in a different spelling.
var nameAliases = map[string]string{"USW-EnterpriseXG-24": "UniFi Switch Enterprise XG 24"}

// modelWords reduces a model name to its distinguishing words, so the table's
// "USW-Pro-24-PoE" and the database's "UniFi Switch Pro 24 PoE" compare equal.
func modelWords(name string) string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return r == '-' || r == ' ' }) {
		if w != "usw" && w != "unifi" && w != "switch" {
			out = append(out, w)
		}
	}
	return strings.Join(out, " ")
}

// A row's unifi_model and its controller code must name the same model: the
// persona is chosen by the code, so a wrong code presents a different model
// from the one the table and the support matrix say (issue #4).
func TestPairingNamesAgreeWithTheControllerDatabase(t *testing.T) {
	r := csv.NewReader(bytes.NewReader(mapping.PairingCSV))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[h] = i
	}
	seen := map[string]bool{}
	for _, row := range rows[1:] {
		name, codes := row[col["unifi_model"]], row[col["candidate_controller_code"]]
		for _, code := range strings.Split(codes, ";") {
			if code = strings.TrimSpace(code); code == "" || seen[name+"|"+code] {
				continue
			}
			seen[name+"|"+code] = true
			p, ok := emu.Profile(code)
			switch {
			case !ok:
				t.Errorf("%s: code %s is not in the controller database", name, code)
			case p.ModelDisplay == code || p.ModelDisplay == "":
				if unnamedCodes[code] != name {
					t.Errorf("%s: the database has no name for %s and the test's list says %q", name, code, unnamedCodes[code])
				}
			case nameAliases[name] == p.ModelDisplay:
			case modelWords(p.ModelDisplay) != modelWords(name):
				t.Errorf("the table calls %s %q but the controller database calls it %q", code, name, p.ModelDisplay)
			}
		}
	}
}
