package catalog

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/unifi"
	"github.com/alexpitcher/controller-sidecar/mapping"
)

// APRow is one row of the maintainer's AP table (mapping/ap-mapping.csv): a real AP
// (by SKU, aliases and the model string its vendor cloud reports) and the UniFi
// model chosen for it, with the recorded capacity fit and project evidence.
type APRow struct {
	Vendor, Family, SKU, Aliases, MistModel string
	UnifiModel, Code                        string // the table's candidate and its controller code(s), "A;B" if several
	Fit, Shortfalls                         string
	RuntimePersona                          string // persona the project has adopted for this AP, or "Not assigned by reviewed selector"
	Evidence                                string
}

var (
	apOnce sync.Once
	apAll  []APRow
)

func apRows() []APRow {
	apOnce.Do(func() { apAll = parseAPRows(mapping.APCSV) })
	return apAll
}

// APRows is the AP table for the support matrix and doctor.
func APRows() []APRow { return append([]APRow(nil), apRows()...) }

func parseAPRows(b []byte) []APRow {
	r := csv.NewReader(bytes.NewReader(b))
	r.FieldsPerRecord = -1
	recs, err := r.ReadAll()
	if err != nil || len(recs) < 2 {
		return nil
	}
	col := map[string]int{}
	for i, h := range recs[0] {
		col[strings.TrimSpace(h)] = i
	}
	get := func(rec []string, k string) string {
		if i, ok := col[k]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	var out []APRow
	for _, rec := range recs[1:] {
		row := APRow{
			Vendor: get(rec, "vendor"), Family: get(rec, "family"), SKU: get(rec, "lookup_sku"),
			Aliases: get(rec, "sku_aliases"), MistModel: get(rec, "mist_model"),
			UnifiModel: get(rec, "unifi_model"), Code: get(rec, "candidate_controller_code"),
			Fit: get(rec, "capacity_fit"), Shortfalls: get(rec, "capacity_shortfalls"),
			RuntimePersona: get(rec, "runtime_persona"), Evidence: get(rec, "project_evidence"),
		}
		if row.SKU != "" && row.Code != "" {
			out = append(out, row)
		}
	}
	return out
}

func normAP(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	return strings.NewReplacer("-", "", " ", "", "_", "").Replace(s)
}

// matches reports whether a model string a vendor cloud reports names this row.
func (r APRow) matches(model string) bool {
	m := normAP(model)
	if m == "" {
		return false
	}
	keys := []string{r.SKU, r.Family, r.MistModel}
	keys = append(keys, strings.Split(r.Aliases, ";")...)
	for _, k := range keys {
		if normAP(k) == m {
			return true
		}
	}
	return false
}

// APChoice is the persona picked for a real AP and why.
type APChoice struct {
	Persona  unifi.Persona
	Row      APRow
	Verified bool   // the project adopted this exact pairing on real hardware
	Note     string // what an operator should know (fit shortfalls, unadopted)
}

// ChooseAPPersona picks the UniFi persona for a real AP model from the maintainer's
// table: the persona the project has adopted for it if there is one, otherwise
// the table's candidate model if the controller's hardware database carries it.
// A model not in the table is refused: a radio map cannot be guessed.
func ChooseAPPersona(apModel string) (APChoice, error) {
	for _, r := range apRows() {
		if !r.matches(apModel) {
			continue
		}
		c := APChoice{Row: r}
		if p, ok := unifi.Personas[r.RuntimePersona]; ok && p.Type == "uap" {
			c.Persona, c.Verified = p, true
			if r.RuntimePersona != r.UnifiModel {
				c.Note = fmt.Sprintf("this AP is presented as %s, the model the project has verified a real controller adopts; the table's other candidate, %s, is not verified yet", r.RuntimePersona, r.UnifiModel)
			}
			if r.Shortfalls != "" {
				c.Note = strings.TrimPrefix(c.Note+"; capacity shortfalls: "+r.Shortfalls, "; ")
			}
			return c, nil
		}
		for _, code := range strings.Split(r.Code, ";") {
			code = strings.TrimSpace(code)
			if mp, ok := emu.Profile(code); ok && mp.Type == "uap" {
				disp := mp.ModelDisplay
				if disp == "" {
					disp = code
				}
				if p, ok := unifi.Personas[r.UnifiModel]; ok && p.ModelCode == code && p.Type == "uap" {
					c.Persona = p
				} else {
					c.Persona = unifi.FromProfile(disp, "uap", code, false)
				}
				c.Note = fmt.Sprintf("from the pairing table: %s -> %s (%s); not yet adopted by the project, so it runs with a warning until someone adopts it and the project marks it verified", r.SKU, r.UnifiModel, r.Fit)
				if r.Shortfalls != "" {
					c.Note += "; capacity shortfalls: " + r.Shortfalls
				}
				return c, nil
			}
		}
		return APChoice{}, fmt.Errorf("catalog: the table pairs AP %s with %s (%s) but the controller's hardware database has no such access point model", r.SKU, r.UnifiModel, r.Code)
	}
	var known []string
	for _, r := range apRows() {
		known = append(known, r.SKU)
	}
	sort.Strings(known)
	return APChoice{}, fmt.Errorf("catalog: AP model %q is not in the AP pairing table (mapping/ap-mapping.csv: %s)", apModel, strings.Join(known, ", "))
}

// ChooseAP returns the persona name for an AP model (see ChooseAPPersona).
func ChooseAP(apModel string) (string, error) {
	c, err := ChooseAPPersona(apModel)
	if err != nil {
		return "", err
	}
	return c.Persona.Name, nil
}

// APPersonaNamed resolves a persona name to a persona: a project persona by
// name, otherwise an access point in the controller's hardware database by its
// display name or model code.
func APPersonaNamed(name string) (unifi.Persona, bool) {
	if p, ok := unifi.Personas[name]; ok {
		return p, true
	}
	for _, m := range emu.Models() {
		mp, _ := emu.Profile(m)
		if mp.Type == "uap" && (mp.ModelDisplay == name || mp.Model == name) {
			disp := mp.ModelDisplay
			if disp == "" {
				disp = mp.Model
			}
			return unifi.FromProfile(disp, "uap", mp.Model, false), true
		}
	}
	return unifi.Persona{}, false
}
