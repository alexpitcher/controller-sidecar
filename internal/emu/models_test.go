package emu

import (
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/unifi"
)

func TestGeneratedModelRegistryMatchesControllerMetadata(t *testing.T) {
	wantPorts := map[string]int{
		"UGW3": 3, "USWED74": 4, "USM8P": 8, "US48P750": 52,
		"USWED06": 16, "USWF07D": 32, "U7MP": 2, "U7PRO": 1, "UAPA6B0": 1,
	}
	// Never listed by the 10.4.57 simulation controller (see excludedModels in
	// cmd/modelgen): U7E, U7O, UAPA6BE, UAPA6BF, UGWHD4. The 11.1.61 controller's
	// own database (testdata/unifi/uidb-uap.json) DOES list U7O, UAPA6BE and
	// UAPA6BF, so those three have a profile built from it; whether 11.1.61
	// adopts them is untested, which is why they are named here. UGWHD4 is not
	// an AP and U7E is not in that database, so neither comes back.
	for _, model := range []string{"UGWHD4", "U7E"} {
		if _, ok := modelRegistry[model]; ok {
			t.Errorf("%s is back in the registry; no controller lists it", model)
		}
	}
	for _, model := range []string{"UAPA6BE", "UAPA6BF", "U7O"} {
		if _, ok := APUIDBFor(model); !ok {
			t.Errorf("%s is in the registry but not in the 11.1.61 database", model)
		}
	}

	// An exact count, not a floor: a regeneration that silently drops models
	// is the failure this guards. 182 from the 10.4.57 catalog, plus exactly the
	// database APs that catalog never listed, built from the 11.1.61 database.
	derived := []string{"U2Lv2", "U2Sv2", "U7Ev2", "U7O", "UALR6v2", "UALR6v3", "UAPA6BE", "UAPA6BF", "UP1", "UP6", "p2N"}
	for _, model := range derived {
		if _, ok := modelRegistry[model]; !ok {
			t.Errorf("%s: a database AP with no profile", model)
		}
	}
	const wantModels = 182 + 11
	if len(modelRegistry) != wantModels {
		t.Fatalf("model registry has %d models, want %d (the 10.4.57 catalog plus the %d database APs it never listed)", len(modelRegistry), wantModels, len(derived))
	}
	for model, portCount := range wantPorts {
		profile, ok := modelRegistry[model]
		if !ok {
			t.Errorf("model registry is missing %s", model)
			continue
		}
		if profile.Model != model || profile.ModelDisplay == "" ||
			profile.Type == "" || profile.Version == "" {
			t.Errorf("%s has incomplete identity: %+v", model, profile)
		}
		if len(profile.Ports) != portCount {
			t.Errorf("%s has %d ports, want %d", model, len(profile.Ports), portCount)
		}
		for i, port := range profile.Ports {
			if port.PortIdx != i+1 || port.IfName == "" || port.Name == "" || port.Media == "" {
				t.Errorf("%s port %d is incomplete or out of order: %+v", model, i, port)
			}
		}
	}

	if got := len(modelRegistry["U7PRO"].Radios); got != 3 {
		t.Errorf("U7PRO has %d radios, want ng, na, and 6e", got)
	}
	for _, model := range []string{"U7MP", "UAPA6B0"} {
		if got := len(modelRegistry[model].Radios); got != 2 {
			t.Errorf("%s has %d radios, want ng and na", model, got)
		}
	}
	if got := modelRegistry["US48P750"].Ports[48].Media; got != "SFP+" {
		t.Errorf("US48P750 port 49 media = %q, want SFP+", got)
	}
	if got := modelRegistry["US48P750"].Ports[50].Media; got != "SFP" {
		t.Errorf("US48P750 port 51 media = %q, want SFP", got)
	}
	if got := modelRegistry["USM8P"].Ports[7].Media; got != "GE" {
		t.Errorf("USM8P port 8 media = %q, want GE", got)
	}
	if got := modelRegistry["U7PRO"].Ports[0].Media; got != "2.5GbE" {
		t.Errorf("U7PRO uplink media = %q, want 2.5GbE", got)
	}
	if got := modelRegistry["U7MP"].Radios[0].NSS; got != 3 {
		t.Errorf("U7MP radio NSS = %d, want 3", got)
	}
	if got := modelRegistry["USWF07D"].Ports[31].Media; got != "QSFP28" {
		t.Errorf("USWF07D port 32 media = %q, want QSFP28", got)
	}
}

func TestEveryMeasuredAdoptionCodeIsAKnownAPModel(t *testing.T) {
	for code := range unifi.MeasuredAdoptionCodes() {
		if _, ok := modelRegistry[code]; !ok {
			t.Errorf("adoption.json names %s, which has no profile", code)
		}
	}
}
