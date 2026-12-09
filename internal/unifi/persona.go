// Package unifi holds persona descriptors: what UniFi model a real device is
// presented as. A persona's inform model code is a separate fact from its
// marketing name (docs/03: "never assume marketing SKU equals accepted inform
// model code"), so each carries an explicit verification status.
package unifi

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
)

type CodeStatus string

const (
	// CodeUnknown: no inform model code has been established. The emitter
	// refuses to guess one.
	CodeUnknown CodeStatus = "unknown"
	// CodeControllerDB: the code is listed, with this device's name, in the
	// device database shipped inside the UniFi Network Application itself
	// (uidb.json). Strong evidence the controller recognises it; adoption has
	// NOT been tested by this project.
	CodeControllerDB CodeStatus = "controller-db"
	// CodeVerified: adopted on an isolated controller with evidence logged in
	// docs/11-evidence-log.md. No persona has reached this yet.
	CodeVerified CodeStatus = "verified"
	// CodeNotListed: measured on an isolated controller that it never lists the device
	// as pending (HTTP 404 on every inform). Kept usable, with a warning, because
	// another controller version may list it.
	CodeNotListed CodeStatus = "not-listed"
)

type Persona struct {
	Name       string // marketing name, as in config
	Type       string // inform device type: "usw" | "uap"
	ModelCode  string // inform model code; "" when unknown
	Sysid      string // controller DB system id (hex), informational
	CodeStatus CodeStatus
	Basis      string // where the code (or its absence) comes from
}

var ErrModelCodeUnverified = errors.New("unifi: persona has no usable inform model code")

// EmitModelCode returns the code to put on the wire. Unknown codes are an
// error, never an empty string or a guess. Codes that are known to the
// controller but never adopted by this project are returned only when the
// caller opts in (lab use against an isolated controller).
func (p Persona) EmitModelCode(allowUnadopted bool) (string, error) {
	switch p.CodeStatus {
	case CodeVerified:
		return p.ModelCode, nil
	case CodeControllerDB, CodeNotListed:
		if allowUnadopted {
			return p.ModelCode, nil
		}
	}
	return "", fmt.Errorf("%w: %s (%s)", ErrModelCodeUnverified, p.Name, p.CodeStatus)
}

// Personas are the researched targets (docs/03), loaded from the embedded
// personas.json. Codes come from the device database in UniFi Network
// Application 10.6.109 (testdata/unifi/uidb-extract.json, checked by tests);
// see docs/10b-implementation-notes.md. A new persona is a data row plus its
// capture evidence, not a Go change.
var Personas = mustLoadPersonas(personasJSON)

//go:embed personas.json
var personasJSON []byte

type personaRow struct {
	Name       string     `json:"name"`
	Type       string     `json:"type"`
	ModelCode  string     `json:"model_code"`
	Sysid      string     `json:"sysid"`
	CodeStatus CodeStatus `json:"code_status"`
	Basis      string     `json:"basis"`
}

// LoadPersonas parses and validates a personas table: unique names, a known
// device type, a known code status, and a code for every status but unknown.
func LoadPersonas(b []byte) (map[string]Persona, error) {
	var rows []personaRow
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rows); err != nil {
		return nil, fmt.Errorf("unifi: personas: %w", err)
	}
	out := map[string]Persona{}
	for i, r := range rows {
		switch {
		case r.Name == "":
			return nil, fmt.Errorf("unifi: personas row %d has no name", i+1)
		case r.Type != "usw" && r.Type != "uap":
			return nil, fmt.Errorf("unifi: persona %s: type %q (usw or uap)", r.Name, r.Type)
		case r.CodeStatus != CodeUnknown && r.CodeStatus != CodeControllerDB && r.CodeStatus != CodeVerified:
			return nil, fmt.Errorf("unifi: persona %s: code_status %q", r.Name, r.CodeStatus)
		case r.CodeStatus != CodeUnknown && r.ModelCode == "":
			return nil, fmt.Errorf("unifi: persona %s: status %s needs a model_code", r.Name, r.CodeStatus)
		case r.Basis == "":
			return nil, fmt.Errorf("unifi: persona %s: says nothing about where its code comes from (basis)", r.Name)
		}
		if _, dup := out[r.Name]; dup {
			return nil, fmt.Errorf("unifi: persona %s appears twice", r.Name)
		}
		out[r.Name] = Persona{Name: r.Name, Type: r.Type, ModelCode: r.ModelCode, Sysid: r.Sysid, CodeStatus: r.CodeStatus, Basis: r.Basis}
	}
	return out, nil
}

func mustLoadPersonas(b []byte) map[string]Persona {
	m, err := LoadPersonas(b)
	if err != nil {
		panic(err)
	}
	return m
}

// FromProfile builds a persona for a switch or AP model the emulator carries a
// profile for. The model code comes from the controller's own hardware database
// (the profile source), so the controller recognises it; whether it ADOPTS it
// has been proven only for the personas in Personas (verified=true).
func FromProfile(display, typ, code string, verified bool) Persona {
	switch measuredAdoption(code) {
	case "adopted":
		return Persona{Name: display, Type: typ, ModelCode: code, CodeStatus: CodeVerified,
			Basis: "adopted to CONNECTED on an isolated UniFi Network " + adoptionData.Controller + " controller (adoption.json, lab evidence)"}
	case "not-listed":
		return Persona{Name: display, Type: typ, ModelCode: code, CodeStatus: CodeNotListed,
			Basis: "UniFi Network " + adoptionData.Controller + " never listed this code as pending (HTTP 404 on every inform, adoption.json)"}
	}
	if verified {
		for _, p := range Personas {
			if p.ModelCode == code {
				return p
			}
		}
	}
	return Persona{
		Name: display, Type: typ, ModelCode: code, CodeStatus: CodeControllerDB,
		Basis: "emulator profile derived from the controller's hardware database (not yet adopted by this project)",
	}
}

//go:embed adoption.json
var adoptionJSON []byte

var adoptionData = func() struct {
	Controller string            `json:"controller"`
	Codes      map[string]string `json:"codes"`
} {
	var d struct {
		Controller string            `json:"controller"`
		Codes      map[string]string `json:"codes"`
	}
	if err := json.Unmarshal(adoptionJSON, &d); err != nil {
		panic(err)
	}
	for c, v := range d.Codes {
		if v != "adopted" && v != "not-listed" {
			panic("unifi: adoption.json: " + c + ": " + v)
		}
	}
	return d
}()

func measuredAdoption(code string) string { return adoptionData.Codes[code] }

// MeasuredAdoptionCodes returns every code with a measured adoption result.
func MeasuredAdoptionCodes() map[string]string { return adoptionData.Codes }
