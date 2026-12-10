package catalog

import (
	"bytes"
	"encoding/csv"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/mapping"
)

// docs/24-support-matrix.md is generated; regenerate with
//
//	go run ./cmd/controller-sidecar support-matrix > docs/24-support-matrix.md
func TestSupportMatrixDocIsCurrent(t *testing.T) {
	b, err := os.ReadFile("../../docs/24-support-matrix.md")
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != SupportMatrix() {
		t.Fatal("docs/24-support-matrix.md is stale: run `go run ./cmd/controller-sidecar support-matrix > docs/24-support-matrix.md`")
	}
}

// "Pairing usable: yes" must mean what happens: a switch with the row's port
// counts gets the row's model. The cell used to say yes for rows whose own
// verdict ("do not auto-map copper") sends them to a capability match.
func TestMatrixUsableCellSaysWhatTheChoiceDoes(t *testing.T) {
	rows, err := csv.NewReader(bytes.NewReader(mapping.PairingCSV)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[h] = i
	}
	matrix := SupportMatrix()
	seen := map[string]bool{}
	n := 0
	for _, row := range rows[1:] {
		get := func(k string) string { return strings.TrimSpace(row[col[k]]) }
		sku, code := get("lookup_sku"), get("candidate_controller_code")
		access, _ := strconv.Atoi(get("access_ports"))
		cages, _ := strconv.Atoi(get("source_fixed_cages_including_vc"))
		if sku == "" || code == "" || access+cages == 0 || seen[strings.ToUpper(sku)] {
			continue
		}
		seen[strings.ToUpper(sku)] = true
		i := strings.Index(matrix, "| "+sku+" |")
		if i < 0 {
			t.Errorf("%s: no line in the matrix", sku)
			continue
		}
		line := matrix[i:]
		line = line[:strings.Index(line, "\n")]
		l := lay(access, cages)
		got, err := ChooseSwitchFP(Fingerprint{Access: access, Cages: cages, SKU: sku}, l, "")
		used := err == nil && codeIn(code, got.Persona.ModelCode) && strings.HasPrefix(got.Notes[0], "from the pairing table")
		if says := strings.Contains(line, "| yes | "+strings.SplitN(get("port_map_evidence"), ";", 2)[0]); says != used {
			t.Errorf("%s: the matrix says usable=%v, the choice uses the row=%v (%v)", sku, says, used, err)
		}
		n++
	}
	if n < 100 {
		t.Fatalf("only %d rows checked", n)
	}
	for _, sku := range []string{"EX4100-H-12MP", "EX4100-H-12MP-DC"} {
		if !strings.Contains(matrix, "| "+sku+" | ECS-24S-PoE | USWF004 | no | no: the table says not to auto-map copper") {
			t.Errorf("%s: the cell does not give the table's verdict", sku)
		}
	}
}
