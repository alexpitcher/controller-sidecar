package inform

import "testing"

func TestRadioTableCardFields(t *testing.T) {
	be := map[string]any{"is_11ax": true, "is_11be": true}
	d := Descriptor{Radios: []Radio{
		{Name: "wifi-ng", Radio: "ng", NSS: 2, RadioCaps: 50479108, Extra: be},
		{Name: "wifi-na", Radio: "na", NSS: 4, RadioCaps: 50479108, Extra: be},
		{Name: "wifi-6e", Radio: "6e", NSS: 4, RadioCaps: 50479108, Extra: be},
	}}
	rows := radioTable(d)
	want := []int{16, 0x4000000, 0x4000000}
	for i, r := range rows {
		c := r["radio_caps"].(int)
		if c&(0x8|0x10|0x20|0x4000000) != want[i] {
			t.Errorf("row %d mimo bits %x want %x", i, c&(0x8|0x10|0x20|0x4000000), want[i])
		}
		if c&^(0x8|0x10|0x20|0x4000000) != 50479108&^(0x8|0x10|0x20|0x4000000) {
			t.Errorf("row %d other caps changed: %d", i, c)
		}
		if r["is_11ax"] != true || r["is_11be"] != true {
			t.Errorf("row %d missing wifi7 flags", i)
		}
	}
	if !hasRadio(d, "6e") || hasRadio(Descriptor{}, "6e") {
		t.Error("hasRadio wrong")
	}
	if mimoCaps(0x8|0x10, 2) != 0x10 {
		t.Error("stale stream bit kept")
	}
}

func TestAxOnlyDataGivesAxButNotBe(t *testing.T) {
	rows := radioTable(Descriptor{Radios: []Radio{{Name: "wifi-na", Radio: "na", NSS: 4, Extra: map[string]any{"is_11ax": true}}}})
	if rows[0]["is_11ax"] != true {
		t.Error("a radio whose data sets is_11ax must carry it")
	}
	if _, ok := rows[0]["is_11be"]; ok {
		t.Error("is_11be appears only when the data sets it")
	}
}

// A key a persona's data adds to a radio reaches the wire row.
func TestRadioExtraKeysReachTheRadioTable(t *testing.T) {
	rows := radioTable(Descriptor{Radios: []Radio{{Name: "wifi-6e", Radio: "6e", NSS: 4, Extra: map[string]any{"has_ht160": true}}}})
	if rows[0]["has_ht160"] != true {
		t.Fatalf("%v", rows[0])
	}
}
