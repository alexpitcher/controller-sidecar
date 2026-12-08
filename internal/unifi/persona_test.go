package unifi

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
)

type dbDevice struct {
	Product        string   `json:"product"`
	Shortnames     []string `json:"shortnames"`
	Sysid          string   `json:"sysid"`
	MinAdoptVesion map[string]string
	Network        struct {
		Model         string `json:"model"`
		Type          string `json:"type"`
		NumberOfPorts int    `json:"numberOfPorts"`
		Ports         map[string]any
		Radios        map[string]struct {
			Gain     int `json:"gain"`
			MaxPower int `json:"maxPower"`
		} `json:"radios"`
	} `json:"network"`
	MinAdopt map[string]string `json:"minAdoptVersion"`
}

func loadDB(t *testing.T) map[string]dbDevice {
	t.Helper()
	b, err := os.ReadFile("../../testdata/unifi/uidb-extract.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Devices map[string]dbDevice `json:"devices"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f.Devices
}

// Persona codes are checked against the controller's own device database, so
// a typo or a stale code fails the build.
func TestPersonaCodesMatchControllerDB(t *testing.T) {
	db := loadDB(t)
	for name, p := range Personas {
		d, ok := db[name]
		if !ok {
			t.Fatalf("%s missing from DB extract", name)
		}
		if p.ModelCode != d.Network.Model || p.Sysid != d.Sysid || p.Type != d.Network.Type {
			t.Errorf("%s: persona {%s %s %s} != DB {%s %s %s}", name, p.ModelCode, p.Sysid, p.Type, d.Network.Model, d.Sysid, d.Network.Type)
		}
		if p.CodeStatus != CodeControllerDB {
			t.Errorf("%s: status %s", name, p.CodeStatus)
		}
	}
}

func TestControllerDBCodeRequiresOptIn(t *testing.T) {
	for n, p := range Personas {
		if _, err := p.EmitModelCode(false); !errors.Is(err, ErrModelCodeUnverified) {
			t.Errorf("%s: unadopted code must not be emitted by default", n)
		}
		if c, err := p.EmitModelCode(true); err != nil || c != p.ModelCode {
			t.Errorf("%s: opt-in emit failed: %q %v", n, c, err)
		}
	}
}

func TestUnknownCodesAreNeverGuessed(t *testing.T) {
	p := Persona{Name: "future", CodeStatus: CodeUnknown}
	if c, err := p.EmitModelCode(true); !errors.Is(err, ErrModelCodeUnverified) || c != "" {
		t.Fatalf("got %q, %v", c, err)
	}
}

func TestNoPersonaClaimsAdoptionVerifiedYet(t *testing.T) {
	for n, p := range Personas {
		if p.CodeStatus == CodeVerified {
			t.Errorf("%s marked verified but docs/11-evidence-log.md has no adoption evidence", n)
		}
	}
}

func TestMeasuredAdoptionDecidesTheCodeStatus(t *testing.T) {
	if p := FromProfile("UAP-LRv2", "uap", "U2Lv2", false); p.CodeStatus != CodeVerified {
		t.Fatalf("U2Lv2 is measured as adopted, got %s", p.CodeStatus)
	}
	p := FromProfile("UAP-AC-Outdoor", "uap", "U7O", false)
	if p.CodeStatus != CodeNotListed {
		t.Fatalf("U7O is measured as never listed, got %s", p.CodeStatus)
	}
	if c, err := p.EmitModelCode(true); err != nil || c != "U7O" {
		t.Fatalf("a not-listed code must stay usable: %q %v", c, err)
	}
	if p := FromProfile("x", "uap", "U7LR", false); p.CodeStatus != CodeControllerDB {
		t.Fatalf("an untried code stays controller-db, got %s", p.CodeStatus)
	}
}
