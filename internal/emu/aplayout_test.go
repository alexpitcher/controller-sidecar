package emu

import (
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/unifi"
)

func TestAPLayoutFromTheControllerDatabase(t *testing.T) {
	// a researched persona keeps its own layout
	if l := APLayout(unifi.Personas["E7"]); len(l.Radios) != 3 || l.Radios[0].NSS == 0 {
		t.Fatalf("%+v", l)
	}
	// an unresearched AP gets one derived from the database
	p := unifi.FromProfile("U6-Enterprise-IW", "uap", "U6ENTIW", false)
	l := APLayout(p)
	bands := map[string]bool{}
	for _, r := range l.Radios {
		bands[r.BandGHz] = true
		if r.Name == "" || r.Radio == "" {
			t.Fatalf("radio without names: %+v", r)
		}
	}
	if len(l.Radios) != 3 || !bands["2.4"] || !bands["5"] || !bands["6"] || len(l.Ports) == 0 || len(l.Unverified) == 0 {
		t.Fatalf("%+v", l)
	}
	if got := APLayout(unifi.Persona{ModelCode: "NOPE"}); len(got.Radios) != 0 {
		t.Fatal("an unknown model must give an empty layout")
	}
}

// persona_facts.json must agree with the researched layout it replaces in code, and
// still produce what the verified personas had when they were hard-coded.
func TestAPCapsDataMatchesTheResearchedPersonas(t *testing.T) {
	for _, r := range unifi.Personas["E7"].Layout().Radios {
		if got := *personaFacts()["UAPA697"].Radios[r.Radio].NSS; got != r.NSS {
			t.Errorf("E7 %s: data nss %d, layout %d", r.Radio, got, r.NSS)
		}
	}
	e7, _ := Profile("UAPA697")
	for _, r := range e7.Radios {
		if r.RadioCaps != 50479108 || r.RadioCaps2 != 65 || r.Extra["is_11ax"] != true || r.Extra["is_11be"] != true {
			t.Errorf("E7 radio %s: %+v", r.Radio, r)
		}
	}
	u6, _ := Profile("U6ENT")
	for _, r := range u6.Radios {
		if r.RadioCaps != 50479108 || r.RadioCaps2 != 65 || r.Extra["is_11ax"] != true || r.Extra["is_11be"] != nil {
			t.Errorf("U6ENT radio %s: %+v", r.Radio, r)
		}
	}
	if e7.Version != "8.8.14.20179" {
		t.Errorf("E7 firmware %q", e7.Version)
	}
}
