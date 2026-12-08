package compat

import "testing"

const table = "version,status,evidence\n11.1.61,verified,ev\n11.0.9,known-bad,broke adoption\n"

func TestClassify(t *testing.T) {
	for _, c := range []struct {
		v    string
		want Level
	}{
		{"11.1.61", Verified}, {"11.1.62", Unverified}, {"12.0.1", Unverified},
		{"11.0.9", KnownBad}, {"", Unverified}, {"garbage", Unverified},
	} {
		if got := classify(c.v, []byte(table)).Level; got != c.want {
			t.Errorf("%q: %s, want %s", c.v, got, c.want)
		}
	}
}

func TestShippedTableHasTheVerifiedVersion(t *testing.T) {
	if r := Classify("11.1.61"); r.Level != Verified {
		t.Fatal(r)
	}
	if r := Classify("99.0.0"); r.Level != Unverified || r.Message == "" {
		t.Fatal(r)
	}
}
