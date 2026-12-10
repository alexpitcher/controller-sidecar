package main

import (
	"context"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/catalog"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

func TestNokiaBeaconIsRegisteredAndRefusesAnIncompleteEntry(t *testing.T) {
	ctx := context.Background()
	full := connector.Settings{"base_url": "https://192.0.2.10", "username": "admin", "secret": "x", "pinned_cert_sha256": strings.Repeat("ab", 32)}
	r, err := connector.NewAP(ctx, "nokia-beacon", full)
	if err != nil || r.Vendor() != "nokia-beacon" {
		t.Fatalf("%v", err)
	}
	for _, drop := range []string{"base_url", "username", "secret"} {
		s := connector.Settings{}
		for k, v := range full {
			if k != drop {
				s[k] = v
			}
		}
		if _, err := connector.NewAP(ctx, "nokia-beacon", s); err == nil {
			t.Errorf("an entry without %s must be refused", drop)
		}
	}
	plain := connector.Settings{"base_url": "http://192.0.2.10", "username": "admin", "secret": "x"}
	if _, err := connector.NewAP(ctx, "nokia-beacon", plain); err == nil {
		t.Error("a base URL that is not https must be refused")
	}
}

// The model strings the reader hands to the catalogue resolve to the personas
// the pairing table gives them.
func TestNokiaBeaconModelsResolveToTheirPersonas(t *testing.T) {
	for model, code := range map[string]string{
		"Nokia WiFi Beacon 3.1": "UAPL6", // U6+; the string reported from a real unit (docs/32)
		"Nokia WiFi Beacon 2":   "UAL6",  // U6-Lite; the string is an assumption
	} {
		c, err := catalog.ChooseAPPersona(model)
		if err != nil || c.Persona.ModelCode != code {
			t.Errorf("%s: persona %q, %v; want %s", model, c.Persona.ModelCode, err, code)
		}
		if c.Verified {
			t.Errorf("%s must not be marked verified: nothing has been adopted", model)
		}
	}
}
