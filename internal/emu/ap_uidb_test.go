package emu

import (
	"os"
	"reflect"
	"slices"
	"testing"
)

// The embedded reduction is exactly what the captured extract reduces to.
func TestAPUIDBReductionIsCurrent(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/unifi/uidb-uap.json")
	if err != nil {
		t.Fatal(err)
	}
	want, err := ReduceAPUIDB(raw)
	if err != nil {
		t.Fatal(err)
	}
	if string(want)+"\n" != string(apUIDBJSON) {
		t.Fatal("internal/emu/ap_uidb.json is stale: go run ./cmd/controller-sidecar ap-uidb testdata/unifi/uidb-uap.json > internal/emu/ap_uidb.json")
	}
}

// Every AP profile the database knows carries exactly the generation flags the
// database states, and has at least the ports it lists.
func TestEveryAPProfileMatchesTheControllerDatabase(t *testing.T) {
	n := 0
	for _, code := range APUIDBModels() {
		e, _ := APUIDBFor(code)
		p, ok := Profile(code)
		if !ok || p.Type != "uap" {
			continue
		}
		n++
		if len(p.Ports) < e.Ports {
			t.Errorf("%s (%s): %d ports, the database lists %d", code, e.SKU, len(p.Ports), e.Ports)
		}
		for _, r := range p.Radios {
			ax, _ := r.Extra["is_11ax"].(bool)
			be, _ := r.Extra["is_11be"].(bool)
			// A sourced persona fact may set be where the database omits it (docs/27).
			_, factBE := personaFacts()[code].AllRadios.Extra["is_11be"]
			if ax != e.AX || (be != e.BE && !(factBE && be)) {
				t.Errorf("%s (%s) %s: is_11ax=%v is_11be=%v, database says ax=%v be=%v", code, e.SKU, r.Name, ax, be, e.AX, e.BE)
			}
		}
	}
	if n < 55 {
		t.Fatalf("only %d AP profiles matched the database: the join broke", n)
	}
}

// Every AP the controller database lists is usable: it has a profile, with the
// radios the database lists (no more, no fewer), a stream count for each, and a
// width. No model is left out for want of data.
func TestEveryDatabaseAPHasAUsableProfile(t *testing.T) {
	for _, code := range APUIDBModels() {
		e, _ := APUIDBFor(code)
		p, ok := Profile(code)
		if !ok || p.Type != "uap" {
			t.Errorf("%s (%s): no AP profile", code, e.SKU)
			continue
		}
		var have []string
		for _, r := range p.Radios {
			have = append(have, r.Radio)
			if r.NSS < 1 {
				t.Errorf("%s (%s) %s: no stream count (database speed %d does not imply one and no persona fact gives it)", code, e.SKU, r.Name, e.Radios[r.Radio].MaxSpeed)
			}
			if r.HT == "" || r.MaxTxPower < 1 {
				t.Errorf("%s (%s) %s: width %q, max power %d", code, e.SKU, r.Name, r.HT, r.MaxTxPower)
			}
		}
		want := []string{}
		for _, b := range e.RadioNames() {
			if !slices.Contains(personaFacts()[code].NoRadios, b) { // removed only by a sourced persona fact
				want = append(want, b)
			}
		}
		if !reflect.DeepEqual(have, want) {
			t.Errorf("%s (%s): radios %v, the database lists %v minus the persona facts' no_radios", code, e.SKU, have, want)
		}
		if p.Version == "" {
			t.Errorf("%s: no firmware version", code)
		}
	}
}

// The stream arithmetic is only for 11n/11ac, and only whole numbers.
func TestDerivedStreamsAreOnlyForWholeNumbersOf11nAnd11ac(t *testing.T) {
	r := func(speed int) map[string]UIDBRadio {
		return map[string]UIDBRadio{"na": {MaxSpeed: speed}, "ng": {MaxSpeed: speed}}
	}
	for _, c := range []struct {
		e    APUIDB
		band string
		want int
		ok   bool
	}{
		{APUIDB{AC: true, Radios: r(1300)}, "na", 3, true},
		{APUIDB{AC: true, Radios: r(867)}, "na", 2, true},
		{APUIDB{Radios: r(300)}, "ng", 2, true},
		{APUIDB{Radios: r(150)}, "na", 1, true},
		{APUIDB{Radios: r(72)}, "ng", 1, true},
		{APUIDB{Radios: r(800)}, "ng", 0, false},            // vendor turbo rate: not derived
		{APUIDB{AX: true, Radios: r(2400)}, "na", 0, false}, // 11ax: from a spec, not arithmetic
		{APUIDB{BE: true, Radios: r(4324)}, "na", 0, false}, // 11be: same
	} {
		if n, ok := c.e.DerivedStreams(c.band); n != c.want || ok != c.ok {
			t.Errorf("%+v %s: %d %v, want %d %v", c.e, c.band, n, ok, c.want, c.ok)
		}
	}
}

// The step is generic: a model the code has never heard of gets its flags and
// ports from the data alone, and the profile it was given is not changed.
func TestAPUIDBApplyIsGeneric(t *testing.T) {
	p := ModelProfile{Model: "ANY", Type: "uap", Radios: []RadioSpec{{Radio: "na"}}}
	got := APUIDB{AX: true, BE: true, Ports: 3}.apply(p)
	if len(got.Ports) != 3 || got.Ports[2].PortIdx != 3 || got.Ports[2].Media != "GE" {
		t.Fatalf("ports %+v", got.Ports)
	}
	if got.Radios[0].Extra["is_11ax"] != true || got.Radios[0].Extra["is_11be"] != true {
		t.Fatalf("flags %+v", got.Radios[0].Extra)
	}
	if len(p.Ports) != 0 || len(p.Radios[0].Extra) != 0 {
		t.Fatal("the given profile was changed")
	}
	if more := (APUIDB{Ports: 1}).apply(got); len(more.Ports) != 3 {
		t.Fatal("never fewer ports than the profile already has")
	}
}
