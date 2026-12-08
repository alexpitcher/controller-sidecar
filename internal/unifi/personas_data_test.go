package unifi

import (
	"strings"
	"testing"
)

func TestEmbeddedPersonasLoadAndKeepTheirFacts(t *testing.T) {
	if len(Personas) != 4 {
		t.Fatalf("%d personas", len(Personas))
	}
	for name, want := range map[string]string{"EAV-XG-24-PoE": "USWF001", "USW-EnterpriseXG-24": "USXG24", "U6-Enterprise": "U6ENT", "E7": "UAPA697"} {
		p, ok := Personas[name]
		if !ok || p.ModelCode != want || p.CodeStatus != CodeControllerDB || p.Basis == "" {
			t.Errorf("%s: %+v", name, p)
		}
	}
	if Personas["E7"].Type != "uap" || Personas["EAV-XG-24-PoE"].Type != "usw" {
		t.Fatal("types")
	}
}

func TestPersonaTableIsValidated(t *testing.T) {
	good := `[{"name":"X","type":"usw","model_code":"C","sysid":"1","code_status":"controller-db","basis":"b"}]`
	if _, err := LoadPersonas([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"type":          strings.Replace(good, `"usw"`, `"ugw"`, 1),
		"status":        strings.Replace(good, "controller-db", "probably", 1),
		"no code":       strings.Replace(good, `"model_code":"C"`, `"model_code":""`, 1),
		"no basis":      strings.Replace(good, `"basis":"b"`, `"basis":""`, 1),
		"unknown field": strings.Replace(good, `"sysid"`, `"sysid2"`, 1),
		"duplicate":     `[` + good[1:len(good)-1] + `,` + good[1:len(good)-1] + `]`,
	} {
		if _, err := LoadPersonas([]byte(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
