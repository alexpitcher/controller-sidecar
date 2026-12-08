package catalog

import (
	"bytes"
	"encoding/csv"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/alexpitcher/controller-sidecar/mapping"
)

// Pairing is one row of the researched switch table (mapping/campus-switch-mapping.csv):
// a real switch SKU and the UniFi controller model code chosen for it, with the
// recorded fit. The table is research from vendor spec sheets, not an observation of
// adoption: only models in unifi.Personas are verified on real hardware.
type Pairing struct {
	Vendor, Family, SKU  string
	Model                string // UniFi marketing name
	Code                 string // controller model code
	UplinkFit, AccessFit string
	Note                 string
	LayoutDecision       string // the table's own first decision on this row's layout
	AccessPorts          int    // copper access ports the table lists for the SKU; 0 = not stated
}

var (
	pairOnce  sync.Once
	pairBySKU map[string]Pairing
)

// PairingFor finds the table row for a chassis part number (any of its SKUs or aliases).
func PairingFor(sku string) (Pairing, bool) {
	pairOnce.Do(loadPairings)
	p, ok := pairBySKU[strings.ToUpper(strings.TrimSpace(sku))]
	return p, ok
}

func loadPairings() {
	pairBySKU = map[string]Pairing{}
	r := csv.NewReader(bytes.NewReader(mapping.PairingCSV))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil || len(rows) < 2 {
		return
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[h] = i
	}
	get := func(row []string, k string) string {
		if i, ok := col[k]; ok && i < len(row) {
			return strings.TrimSpace(row[i])
		}
		return ""
	}
	for _, row := range rows[1:] {
		p := Pairing{
			Vendor: get(row, "vendor"), Family: get(row, "family"), SKU: get(row, "lookup_sku"),
			Model: get(row, "unifi_model"), Code: get(row, "candidate_controller_code"),
			UplinkFit: get(row, "uplink_fit"), AccessFit: get(row, "access_fit"), Note: get(row, "comparison_note"), LayoutDecision: get(row, "layout_first_decision"),
		}
		p.AccessPorts, _ = strconv.Atoi(get(row, "access_ports"))
		if p.Code == "" || p.SKU == "" {
			continue
		}
		keys := []string{p.SKU}
		keys = append(keys, strings.Split(get(row, "sku_aliases"), ";")...)
		for _, k := range keys {
			if k = strings.ToUpper(strings.TrimSpace(k)); k != "" {
				if _, dup := pairBySKU[k]; !dup {
					pairBySKU[k] = p
				}
			}
		}
	}
}

var (
	nameOnce   sync.Once
	nameByCode map[string]string
)

// ProductNameFor returns the UniFi product name the maintainer's tables give a
// controller model code ("USWED72" -> "USW-Pro-HD-24-PoE"), for the codes whose
// profile in the controller database carries only the bare code. "" if none.
func ProductNameFor(code string) string {
	nameOnce.Do(func() {
		nameByCode = map[string]string{}
		pairOnce.Do(loadPairings)
		skus := make([]string, 0, len(pairBySKU))
		for k := range pairBySKU {
			skus = append(skus, k)
		}
		sort.Strings(skus) // the first name by SKU order, so the choice never varies between runs
		for _, k := range skus {
			p := pairBySKU[k]
			for _, c := range strings.Split(p.Code, ";") {
				c = strings.TrimSpace(c)
				if _, have := nameByCode[c]; !have && c != "" && p.Model != "" {
					nameByCode[c] = p.Model
				}
			}
		}
	})
	return nameByCode[code]
}
