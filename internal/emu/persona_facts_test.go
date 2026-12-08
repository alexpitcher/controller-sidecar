package emu

import (
	"os"
	"strings"
	"testing"
)

// Every fact a persona sets says where it comes from. A fact with no source, or
// with a status outside the vocabulary, fails: nothing reaches the wire silently.
func TestEveryPersonaFactHasProvenance(t *testing.T) {
	ok := map[string]bool{"verified": true, "spec": true, "inferred": true, "guess": true}
	if len(PersonaFactModels()) == 0 {
		t.Fatal("no persona facts")
	}
	for _, code := range PersonaFactModels() {
		f, _ := PersonaFactsFor(code)
		if _, known := Profile(code); !known {
			t.Errorf("%s: persona facts for a model the database profile does not have", code)
		}
		set := map[string]bool{}
		for _, p := range f.Paths() {
			set[p] = true
			pr, has := f.Provenance[p]
			switch {
			case !has:
				t.Errorf("%s: fact %s has no provenance", code, p)
			case !ok[pr.Status]:
				t.Errorf("%s: fact %s has status %q", code, p, pr.Status)
			case strings.TrimSpace(pr.Source) == "":
				t.Errorf("%s: fact %s has no source", code, p)
			}
		}
		for p := range f.Provenance {
			if !set[p] {
				t.Errorf("%s: provenance for %s, which sets nothing", code, p)
			}
		}
	}
}

// One engine for every model: a radio fact and an extra key in data change the
// descriptor of a model the code has never heard of.
func TestPersonaFactsApplyToAnyModel(t *testing.T) {
	ht, nss, caps := "160", 4, 7
	f := PersonaFacts{
		Version:   "9.9.9",
		AllRadios: RadioFacts{RadioCaps: &caps},
		Radios:    map[string]RadioFacts{"6e": {HT: &ht, NSS: &nss, Extra: map[string]any{"has_ht160": true}}},
	}
	p := ModelProfile{Model: "ANY", Ports: nil}
	p.Radios = append(p.Radios, RadioSpec{Radio: "na"}, RadioSpec{Radio: "6e"})
	got := f.apply(p)
	if got.Version != "9.9.9" || got.Radios[0].RadioCaps != 7 || got.Radios[0].NSS != 0 {
		t.Fatalf("all-radios or untouched radio wrong: %+v", got.Radios[0])
	}
	r := got.Radios[1]
	if r.HT != "160" || r.NSS != 4 || r.RadioCaps != 7 || r.Extra["has_ht160"] != true {
		t.Fatalf("6e radio: %+v", r)
	}
	if len(p.Radios[1].Extra) != 0 || p.Radios[1].HT != "" {
		t.Fatal("applying facts must not change the profile it was given")
	}
}

// docs/27 is generated; a data change without regenerating it fails here.
func TestPersonaFactsDocIsCurrent(t *testing.T) {
	b, err := os.ReadFile("../../docs/27-persona-facts.md")
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != PersonaFactsTable() {
		t.Fatal("docs/27-persona-facts.md is stale: run `go run ./cmd/controller-sidecar persona-facts > docs/27-persona-facts.md`")
	}
}

// The keys the 11.1.61 controller reads to offer wide channels reach the wire row.
func TestWideChannelKeysReachTheE7Rows(t *testing.T) {
	p, _ := Profile("UAPA697")
	for _, r := range p.Radios {
		switch r.Radio {
		case "6e":
			if r.Extra["has_ht160"] != true || r.Extra["has_eht320"] != true {
				t.Errorf("6e row: %v", r.Extra)
			}
		case "na":
			if r.Extra["has_ht160"] != true || r.Extra["has_eht240"] != true {
				t.Errorf("na row: %v", r.Extra)
			}
		case "ng":
			if len(r.Extra) != 1 && len(r.Extra) != 2 { // is_11ax, is_11be only
				t.Errorf("ng row must carry only the generation flags: %v", r.Extra)
			}
		}
	}
}

func TestTwoPointFourOnlyAPsHaveNoFiveGHzRadio(t *testing.T) {
	for _, code := range []string{"U2S48", "U2L48", "U2Lv2", "U2Sv2", "U2O", "U2IW", "U2HSR"} {
		p, ok := Profile(code)
		if !ok {
			t.Fatalf("%s: no profile", code)
		}
		if len(p.Radios) != 1 || p.Radios[0].Radio != "ng" {
			t.Errorf("%s: radios %v, want only ng", code, p.Radios)
		}
	}
	if p, _ := Profile("U7P"); len(p.Radios) != 2 {
		t.Errorf("UAP-Pro is dual band, got %d radios", len(p.Radios))
	}
}

func TestWiFi7ModelsTheDatabaseListsWithoutBeShowAsWiFi7(t *testing.T) {
	for code, bands := range map[string]int{"UAPA6BA": 3, "UAPA6A5": 2, "UAPA6B3": 2, "UAPA69E": 2, "U7PIW": 3} {
		p, ok := Profile(code)
		if !ok || len(p.Radios) != bands {
			t.Fatalf("%s: %d radios, want %d", code, len(p.Radios), bands)
		}
		for _, r := range p.Radios {
			if r.Extra["is_11be"] != true || r.Extra["is_11ax"] != true {
				t.Errorf("%s %s: is_11ax/is_11be %v", code, r.Radio, r.Extra)
			}
		}
	}
}

func TestWallAndU7ModelsOfferTheWideWidths(t *testing.T) {
	for code, tri := range map[string]bool{"U7PIW": true, "UAPA6BA": true, "UAPA6A5": false, "UAPA6B3": false, "UAPA69E": false} {
		p, _ := Profile(code)
		for _, r := range p.Radios {
			switch r.Radio {
			case "na":
				if r.Extra["has_ht160"] != true || r.Extra["has_eht240"] != true {
					t.Errorf("%s na: %v", code, r.Extra)
				}
			case "6e":
				if !tri || r.Extra["has_ht160"] != true || r.Extra["has_eht320"] != true {
					t.Errorf("%s 6e: %v", code, r.Extra)
				}
			}
		}
	}
}
