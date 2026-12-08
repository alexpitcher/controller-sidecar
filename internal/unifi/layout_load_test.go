package unifi

import "testing"

// layouts.json is data for a generic loader: every entry must belong to a known
// persona and be well formed, so a typo in the data cannot ship silently.
func TestLayoutsDataIsWellFormed(t *testing.T) {
	codes := map[string]bool{}
	for _, p := range Personas {
		codes[p.ModelCode] = true
	}
	if len(LayoutModels()) < 3 {
		t.Fatalf("expected the three researched layouts, got %v", LayoutModels())
	}
	for _, code := range LayoutModels() {
		if !codes[code] {
			t.Errorf("layouts.json has %q, which is no persona's model code", code)
		}
		l := layouts()[code]
		if l.SpecSource == "" {
			t.Errorf("%s: no spec_source", code)
		}
		seen := map[int]bool{}
		for _, p := range l.Ports {
			if seen[p.Idx] {
				t.Errorf("%s: port %d twice", code, p.Idx)
			}
			seen[p.Idx] = true
			if p.Role == "" || p.Connector == "" {
				t.Errorf("%s: port %d has no role or connector", code, p.Idx)
			}
		}
		for _, r := range l.Radios {
			if r.Name == "" || r.Radio == "" || r.BandGHz == "" {
				t.Errorf("%s: radio %+v is incomplete", code, r)
			}
		}
	}
}
