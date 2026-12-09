package emu

// controller-sidecar addition: corrections to upstream's placeholder descriptors for
// the two personas this project targets. Applied once at init, over the
// registry upstream loads from model_profiles.json. Source of truth for the
// corrected shapes is internal/unifi (layouts checked against the controller's
// own device database by that package's tests).
//
// Only facts established there are changed; everything else (media strings,
// poe_caps, radio_caps, is_uplink flags, firmware version) stays as upstream
// had it and is listed as unverified in docs/10b-implementation-notes.md.

import (
	"embed"
	"encoding/json"
	"sort"
	"sync"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

func init() { applyPersonaCorrections(modelRegistry) }

// applyPersonaCorrections lays persona_facts.json over the database profiles.
// One engine for every model: nothing here names a model.
func applyPersonaCorrections(reg map[string]ModelProfile) {
	// The controller database's own facts first, for every AP model in it; the
	// researched facts below then override where someone has evidence.
	for code, e := range apUIDB().Models {
		if p, ok := reg[code]; ok && p.Type == "uap" {
			reg[code] = e.apply(p)
		} else if !ok {
			// A database AP the profile source never listed: usable from the
			// database alone (never adopted; starts with a warning).
			reg[code] = e.NewProfile(code)
		}
	}
	for code, f := range personaFacts() {
		p, ok := reg[code]
		if !ok {
			continue
		}
		reg[code] = f.apply(p)
	}
}

func (f PersonaFacts) apply(p ModelProfile) ModelProfile {
	if f.Version != "" {
		p.Version = f.Version
	}
	for _, add := range f.PortsAdd {
		have := false
		for _, e := range p.Ports {
			if e.PortIdx == add.PortIdx {
				have = true
			}
		}
		if !have {
			p.Ports = append(append([]inform.Port(nil), p.Ports...), add)
		}
	}
	if len(p.Radios) == 0 {
		return p
	}
	radios := make([]inform.Radio, 0, len(p.Radios))
	for _, r := range p.Radios {
		drop := false
		for _, b := range f.NoRadios {
			drop = drop || b == r.Radio
		}
		if !drop {
			radios = append(radios, r)
		}
	}
	for i := range radios {
		f.AllRadios.apply(&radios[i])
		if r, ok := f.Radios[radios[i].Radio]; ok {
			r.apply(&radios[i])
		}
	}
	p.Radios = radios
	return p
}

func (r RadioFacts) apply(to *inform.Radio) {
	if r.HT != nil {
		to.HT = *r.HT
	}
	if r.NSS != nil {
		to.NSS = *r.NSS
	}
	if r.RadioCaps != nil {
		to.RadioCaps = *r.RadioCaps
	}
	if r.RadioCaps2 != nil {
		to.RadioCaps2 = *r.RadioCaps2
	}
	if r.MinTxPower != nil {
		to.MinTxPower = *r.MinTxPower
	}
	if r.MaxTxPower != nil {
		to.MaxTxPower = *r.MaxTxPower
	}
	if r.AntennaGain != nil {
		to.AntennaGain = *r.AntennaGain
	}
	if len(r.Extra) > 0 {
		m := map[string]any{}
		for k, v := range to.Extra {
			m[k] = v
		}
		for k, v := range r.Extra {
			m[k] = v
		}
		to.Extra = m
	}
}

//go:embed persona_facts.json
var personaFactsFS embed.FS

// Provenance says where a persona fact comes from. Status is "verified"
// (observed on a controller), "spec" (a published spec or the controller's own
// database), "inferred" or "guess".
type Provenance struct {
	Status string `json:"status"`
	Source string `json:"source"`
}

// RadioFacts are the optional radio_table facts for one radio (or all of them).
type RadioFacts struct {
	HT          *string        `json:"ht"`
	NSS         *int           `json:"nss"`
	RadioCaps   *int           `json:"radio_caps"`
	RadioCaps2  *int           `json:"radio_caps2"`
	MinTxPower  *int           `json:"min_txpower"`
	MaxTxPower  *int           `json:"max_txpower"`
	AntennaGain *int           `json:"antenna_gain"`
	Extra       map[string]any `json:"extra"`
}

// PersonaFacts is one model's entry in persona_facts.json.
type PersonaFacts struct {
	Version  string        `json:"version"`
	PortsAdd []inform.Port `json:"ports_add"`
	// NoRadios removes radios the controller database lists but the real hardware lacks.
	NoRadios   []string              `json:"no_radios"`
	AllRadios  RadioFacts            `json:"all_radios"`
	Radios     map[string]RadioFacts `json:"radios"`
	Provenance map[string]Provenance `json:"provenance"`
}

// Paths lists every fact this entry sets, as the keys its provenance must have.
func (f PersonaFacts) Paths() []string {
	var out []string
	add := func(ok bool, p string) {
		if ok {
			out = append(out, p)
		}
	}
	add(f.Version != "", "version")
	add(len(f.PortsAdd) > 0, "ports_add")
	for _, b := range f.NoRadios {
		out = append(out, "no_radios."+b)
	}
	out = append(out, f.AllRadios.paths("all_radios")...)
	keys := make([]string, 0, len(f.Radios))
	for k := range f.Radios {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, f.Radios[k].paths("radios."+k)...)
	}
	return out
}

func (r RadioFacts) paths(prefix string) []string {
	var out []string
	add := func(ok bool, n string) {
		if ok {
			out = append(out, prefix+"."+n)
		}
	}
	add(r.HT != nil, "ht")
	add(r.NSS != nil, "nss")
	add(r.RadioCaps != nil, "radio_caps")
	add(r.RadioCaps2 != nil, "radio_caps2")
	add(r.MinTxPower != nil, "min_txpower")
	add(r.MaxTxPower != nil, "max_txpower")
	add(r.AntennaGain != nil, "antenna_gain")
	keys := make([]string, 0, len(r.Extra))
	for k := range r.Extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, prefix+".extra."+k)
	}
	return out
}

var (
	factsOnce sync.Once
	factsAll  map[string]PersonaFacts
)

func personaFacts() map[string]PersonaFacts {
	factsOnce.Do(func() {
		b, err := personaFactsFS.ReadFile("persona_facts.json")
		if err != nil {
			panic(err)
		}
		var f struct {
			Models map[string]PersonaFacts `json:"models"`
		}
		if err := json.Unmarshal(b, &f); err != nil {
			panic("emu: persona_facts.json: " + err.Error())
		}
		factsAll = f.Models
	})
	return factsAll
}

// PersonaFactsFor returns a model's facts, for the audit command and tests.
func PersonaFactsFor(code string) (PersonaFacts, bool) {
	f, ok := personaFacts()[code]
	return f, ok
}

// PersonaFactModels lists the model codes that have facts, sorted.
func PersonaFactModels() []string {
	var out []string
	for k := range personaFacts() {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
