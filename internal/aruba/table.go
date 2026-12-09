package aruba

import "strings"

// table is one table of ArubaOS CLI text:
//
//	Client List
//	-----------
//	Name   IP Address   MAC Address
//	----   ----------   -----------
//	host   192.0.2.10   02:00:00:00:00:01
//
// The dashed ruler under the header marks where each column starts; cells are
// cut at those positions, so an empty cell or a value with a space in it stays
// in its own column.
type table struct {
	Title  string
	Header []string
	Rows   [][]string
}

// col returns the index of the first column whose name is name, or starts with
// it when prefix is true (Instant renamed "radio0 Power (dB)" to "(dBm)").
func (t table) col(name string, prefix bool) int {
	for i, h := range t.Header {
		if h == name || prefix && strings.HasPrefix(h, name) {
			return i
		}
	}
	return -1
}

// get returns row's cell under the named column ("" when there is none).
func (t table) get(row []string, name string) string {
	if i := t.col(name, false); i >= 0 && i < len(row) {
		return row[i]
	}
	return ""
}

func (t table) getPrefix(row []string, name string) string {
	if i := t.col(name, true); i >= 0 && i < len(row) {
		return row[i]
	}
	return ""
}

func isRuler(s string) bool {
	s = strings.TrimRight(s, " \t")
	if s == "" {
		return false
	}
	dash := false
	for _, r := range s {
		switch r {
		case '-':
			dash = true
		case ' ':
		default:
			return false
		}
	}
	return dash
}

// parseTables finds every table in CLI text. A dashed line is a column ruler
// unless the line two below it is also dashed, in which case it underlines a
// title. A table's rows end at the first blank line.
func parseTables(text string) []table {
	text = strings.ReplaceAll(text, "\r", "")
	lines := strings.Split(text, "\n")
	var out []table
	for i := 1; i < len(lines); i++ {
		if !isRuler(lines[i]) || isRuler(lines[i-1]) || strings.TrimSpace(lines[i-1]) == "" {
			continue
		}
		if i+2 < len(lines) && isRuler(lines[i+2]) {
			continue // underline of a title; the header's ruler follows
		}
		starts := columnStarts(lines[i])
		t := table{Header: cut(lines[i-1], starts)}
		if i >= 3 && isRuler(lines[i-2]) {
			t.Title = strings.TrimSpace(lines[i-3])
		}
		j := i + 1
		for ; j < len(lines) && strings.TrimSpace(lines[j]) != ""; j++ {
			t.Rows = append(t.Rows, cut(lines[j], starts))
		}
		out = append(out, t)
		i = j
	}
	return out
}

func columnStarts(ruler string) []int {
	var starts []int
	prev := ' '
	for i, r := range []rune(ruler) {
		if r == '-' && prev != '-' {
			starts = append(starts, i)
		}
		prev = r
	}
	return starts
}

func cut(line string, starts []int) []string {
	rs := []rune(line)
	cells := make([]string, len(starts))
	for i, s := range starts {
		if s >= len(rs) {
			continue
		}
		e := len(rs)
		if i+1 < len(starts) && starts[i+1] < e {
			e = starts[i+1]
		}
		cells[i] = strings.TrimSpace(string(rs[s:e]))
	}
	return cells
}

// keyValues reads the "Key:Value" lines of CLI text (show stats ap prints
// "2.4 GHz Channel:7"); the key is everything before the first colon.
func keyValues(text string) map[string]string {
	out := map[string]string{}
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if _, dup := out[k]; !dup && k != "" {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out
}
