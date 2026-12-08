package catalog

import (
	"fmt"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func layout(acc, up int) []model.PortSpec {
	var l []model.PortSpec
	for i := 1; i <= acc; i++ {
		l = append(l, model.PortSpec{NativeID: fmt.Sprintf("1/1/%d", i), Kind: model.KindAccess})
	}
	for i := 0; i < up; i++ {
		l = append(l, model.PortSpec{NativeID: fmt.Sprintf("1/1/%d", acc+1+i), Kind: model.KindUplink})
	}
	return l
}

func TestTheOwnersSwitchStillGetsTheVerifiedPersona(t *testing.T) {
	ch, err := ChooseSwitch(layout(24, 4), "x")
	if err != nil {
		t.Fatal(err)
	}
	if ch.Persona.ModelCode != "USWF001" || !ch.Verified {
		t.Fatalf("%+v", ch.Persona)
	}
	last := ch.Map.Ports[27]
	if !last.Uplink || last.Idx < 25 {
		t.Fatalf("%+v", last)
	}
}

func TestOtherSwitchesMatchByCapability(t *testing.T) {
	for _, c := range []struct{ acc, up int }{{48, 4}, {48, 6}, {24, 2}, {8, 2}, {16, 2}, {12, 4}} {
		ch, err := ChooseSwitch(layout(c.acc, c.up), "x")
		if err != nil {
			t.Fatalf("%v: %v", c, err)
		}
		if len(ch.Map.Ports) != c.acc+c.up {
			t.Fatalf("%v: %d ports mapped", c, len(ch.Map.Ports))
		}
		seen := map[int]bool{}
		for _, p := range ch.Map.Ports {
			if seen[p.Idx] {
				t.Fatalf("%v: persona port %d used twice", c, p.Idx)
			}
			seen[p.Idx] = true
		}
		if ch.Persona.ModelCode == "" || ch.Persona.Type != "usw" {
			t.Fatalf("%v: %+v", c, ch.Persona)
		}
	}
	ch, _ := ChooseSwitch(layout(48, 4), "x")
	if ch.Verified {
		t.Fatal("a model never adopted by the project must not be called verified")
	}
}

func TestNothingFitsAbsurdSwitches(t *testing.T) {
	if _, err := ChooseSwitch(layout(200, 4), "x"); err == nil {
		t.Fatal("must refuse")
	}
	if _, err := ChooseSwitch(nil, "x"); err == nil {
		t.Fatal("empty layout must be refused")
	}
}

func TestChooseAP(t *testing.T) {
	if p, err := ChooseAP(" ap47 "); err != nil || p != "E7" {
		t.Fatal(p, err)
	}
	if _, err := ChooseAP("AP99"); err == nil {
		t.Fatal("unknown AP must be refused")
	}
}

// Every AP row must resolve to a persona the emulator can run, or the table
// promises something the sidecar cannot do.
func TestEveryAPRowResolvesToAPersona(t *testing.T) {
	rows := APRows()
	if len(rows) < 30 {
		t.Fatalf("only %d AP rows", len(rows))
	}
	for _, r := range rows {
		c, err := ChooseAPPersona(r.SKU)
		if err != nil {
			t.Errorf("%s: %v", r.SKU, err)
			continue
		}
		if c.Persona.Type != "uap" || c.Persona.ModelCode == "" {
			t.Errorf("%s: persona %+v", r.SKU, c.Persona)
		}
		for _, a := range append(strings.Split(r.Aliases, ";"), r.Family, r.MistModel) {
			if a == "" {
				continue
			}
			if got, err := ChooseAPPersona(a); err != nil || got.Row.SKU != c.Row.SKU && !sameModelFamily(got.Row, r) {
				t.Errorf("alias %q of %s resolves to %v (%v)", a, r.SKU, got.Row.SKU, err)
			}
		}
	}
}

// aliases shared by regional SKUs of one model may resolve to a sibling row.
func sameModelFamily(a, b APRow) bool { return a.Family == b.Family && a.UnifiModel == b.UnifiModel }

// What the project has adopted wins over the table's candidate.
func TestAPAdoptedPersonaWinsOverCandidate(t *testing.T) {
	c, err := ChooseAPPersona("AP45")
	if err != nil || c.Persona.Name != "U6-Enterprise" || !c.Verified {
		t.Fatalf("%+v %v", c, err)
	}
	c, err = ChooseAPPersona("ap-47")
	if err != nil || c.Persona.Name != "E7" {
		t.Fatalf("%+v %v", c, err)
	}
	c, err = ChooseAPPersona("AP723H")
	if err != nil || c.Verified || c.Persona.ModelCode != "U7PIW" || !strings.Contains(c.Note, "not yet adopted") {
		t.Fatalf("%+v %v", c, err)
	}
}

// The three wall-mounted Wi-Fi 7 candidates for the AP17 and AP-723H: each builds a
// persona that is Wi-Fi 7 on every radio it has (offline; adoption is not tested here).
func TestWallWiFi7CandidatesAgainstTheTwoHospitalityMistModels(t *testing.T) {
	for _, mistAP := range []string{"AP17", "AP723H"} {
		for _, code := range []string{"U7PIW", "UAPA6BA", "UAPA6A5"} {
			p, ok := emu.Profile(code)
			if !ok {
				t.Fatalf("%s: no profile", code)
			}
			for _, r := range p.Radios {
				if r.Extra["is_11be"] != true {
					t.Errorf("%s vs %s: %s radio is not Wi-Fi 7", code, mistAP, r.Radio)
				}
			}
			if len(p.Ports) < 1 {
				t.Errorf("%s vs %s: no ports", code, mistAP)
			}
		}
	}
}
