package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/catalog"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// chassisReader is a switch of the shape of issue #6: 8 cages on card A, 8
// copper ports on card B, 20 copper ports and 4 cages on card C, and a part
// number with no pairing row.
type chassisReader struct{}

func (chassisReader) Vendor() string { return "aos-s" }
func (chassisReader) Identify(context.Context) (connector.Identity, error) {
	poe := true
	id := connector.Identity{SKU: "J9850A", PoE: &poe}
	add := func(slot string, from, to int, k model.PortKind) {
		for i := from; i <= to; i++ {
			id.Layout = append(id.Layout, model.PortSpec{NativeID: slot + strconv.Itoa(i), Kind: k})
		}
	}
	add("A", 1, 8, model.KindUplink)
	add("B", 1, 8, model.KindAccess)
	add("C", 1, 20, model.KindAccess)
	add("C", 21, 24, model.KindUplink)
	return id, nil
}
func (chassisReader) Fetch(context.Context) (model.SwitchSnapshot, error) {
	return model.SwitchSnapshot{}, nil
}
func (chassisReader) Close(context.Context) error { return nil }

// Issue #6: probe-switch refuses the whole chassis, names the cages that do
// not fit and the connector's subset setting; the config opt-in accepts it.
func TestProbeSwitchRefusesAMediumMismatchUnlessAllowed(t *testing.T) {
	var out strings.Builder
	if err := probeSwitchAs(t.Context(), chassisReader{}, "aos-s", config.SwitchPersona{}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"28 access + 12 cage ports", "persona: none", "cage port(s) as copper ports (", "personas.switch.allow_medium_mismatch: true", "settings.slots"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := probeSwitchAs(t.Context(), chassisReader{}, "aos-s", config.SwitchPersona{AllowMediumMismatch: true}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"persona: UniFi Switch Enterprise 48 PoE (US648P)", "other medium's slots"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
}

// The subset hint is added only to a refused mismatch, and says so when the
// connector has no such setting.
func TestSubsetHintIsPerConnector(t *testing.T) {
	plain := errors.New("x")
	if withSubsetHint(plain, "aos-s") != plain {
		t.Fatal("an unrelated error was changed")
	}
	mm := &catalog.MediumMismatchError{Model: "m", Code: "c", CagesAsCopper: []string{"A1"}}
	got := withSubsetHint(mm, "hp1910")
	var as *catalog.MediumMismatchError
	if !errors.As(got, &as) || strings.Contains(got.Error(), "settings.slots") || !strings.Contains(got.Error(), "no setting") {
		t.Fatalf("%v", got)
	}
}
