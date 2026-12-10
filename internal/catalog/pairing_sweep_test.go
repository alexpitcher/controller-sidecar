package catalog

import (
	"bytes"
	"encoding/csv"
	"errors"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/mapping"
)

// TestEveryPairingRowSelectsItsPairedModel: the maintainer's mapping table is the
// authority. For every SKU it lists, a switch reporting that SKU gets the
// paired controller model, whatever the port counts say.
func TestEveryPairingRowSelectsItsPairedModel(t *testing.T) {
	rows, err := csv.NewReader(bytes.NewReader(mapping.PairingCSV)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[h] = i
	}
	n, lost := 0, 0
	var refused []string
	for _, row := range rows[1:] {
		get := func(k string) string { return strings.TrimSpace(row[col[k]]) }
		sku, code := get("lookup_sku"), get("candidate_controller_code")
		if sku == "" || code == "" {
			continue
		}
		access, _ := strconv.Atoi(get("access_ports"))
		cages, _ := strconv.Atoi(get("source_fixed_cages_including_vc"))
		if access == 0 {
			access = 8
		}
		var layout []model.PortSpec
		for i := 1; i <= access; i++ {
			layout = append(layout, model.PortSpec{NativeID: "1/1/" + strconv.Itoa(i), Kind: model.KindAccess})
		}
		for i := 1; i <= cages; i++ {
			layout = append(layout, model.PortSpec{NativeID: "1/1/" + strconv.Itoa(access+i), Kind: model.KindUplink})
		}
		fp := FingerprintOf(layout)
		fp.SKU = sku
		got, err := ChooseSwitchFP(fp, layout, sku)
		var mm *MediumMismatchError
		if errors.As(err, &mm) {
			// the row is not used and no model fits each port's medium: refused
			// by default (issue #6), the old choice only with the opt-in
			refused = append(refused, sku)
			got, err = ChooseSwitchOpt(fp, layout, sku, Options{AllowMediumMismatch: true})
		}
		if err != nil {
			t.Errorf("%s: %v", sku, err)
			continue
		}
		if len(got.Map.Ports) != len(layout) {
			t.Errorf("%s: %d of %d real ports mapped; ports must never be lost", sku, len(got.Map.Ports), len(layout))
		}
		fits := false
		for _, c := range candidates() {
			if codeIn(code, c.code) && len(c.copper)+len(c.cage) >= len(layout) {
				fits = true
			}
		}
		if strings.Contains(strings.ToLower(get("layout_first_decision")), "do not auto-map copper") {
			// the table's own verdict on this row: its profile has the wrong
			// medium for the copper ports, so it is not used for them
			if codeIn(code, got.Persona.ModelCode) {
				t.Errorf("%s: the table says not to auto-map copper with %s, yet it was used", sku, code)
			}
			n++
			continue
		}
		if fits && (mm != nil || !codeIn(code, got.Persona.ModelCode)) {
			t.Errorf("%s: table says %s and it holds every port, got %s (%s) refused=%v", sku, code, got.Persona.ModelCode, got.Persona.Name, mm != nil)
		}
		if !fits {
			lost++
		}
		n++
	}
	t.Logf("%d rows swept; %d pair to a model too small for every port and fall back", n, lost)
	// Rows whose pairing is not used and which no model fits medium for medium.
	// A new one means a listed switch stops starting by default: look at it.
	sort.Strings(refused)
	known := "EX4100-24MP,EX4100-24P,EX4100-24T,EX4100-48MP,EX4100-48P,EX4100-48T,EX4100-F-24P,EX4100-F-24T,EX4100-F-48P,EX4100-F-48T,EX4100-H-24MP,EX4100-H-24MP-DC"
	if strings.Join(refused, ",") != known {
		t.Errorf("rows refused for a medium mismatch are %v, the known ones are %s", refused, known)
	}
	if n < 100 {
		t.Fatalf("only %d rows swept", n)
	}
}

// The table is the maintainer's data; this only keeps its known quirks from growing
// unnoticed. Duplicate lookup_sku values (the first row wins) and rows with no
// lookup_sku (matched by capability only) are listed; a new one fails the test
// so it is looked at, not silently accepted.
func TestPairingTableQuirksAreTheKnownOnes(t *testing.T) {
	rows, err := csv.NewReader(bytes.NewReader(mapping.PairingCSV)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[h] = i
	}
	seen := map[string]int{}
	empty := 0
	for _, row := range rows[1:] {
		sku := strings.ToUpper(strings.TrimSpace(row[col["lookup_sku"]]))
		if sku == "" {
			empty++
			continue
		}
		seen[sku]++
	}
	var dups []string
	for k, n := range seen {
		if n > 1 {
			dups = append(dups, k)
		}
	}
	sort.Strings(dups)
	known := []string{"JL081A", "S4P41A", "S4P42A"}
	if strings.Join(dups, ",") != strings.Join(known, ",") {
		t.Errorf("duplicate lookup_sku values are %v, the known ones are %v: tell the maintainer, whose table it is", dups, known)
	}
	if empty != 5 {
		t.Errorf("%d rows have no lookup_sku, the known count is 5: tell the maintainer", empty)
	}
}
