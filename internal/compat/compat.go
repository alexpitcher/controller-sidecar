// Package compat says how much the project knows about a UniFi Network
// version. The device protocol is reverse-engineered, so a controller release
// can break it: this reports what has been verified and never promises more.
package compat

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"strconv"
	"strings"

	"github.com/alexpitcher/controller-sidecar/mapping"
)

// Level is the support level of a controller version.
type Level string

const (
	Verified   Level = "verified"
	Unverified Level = "unverified"
	KnownBad   Level = "known-bad"
)

// Result is a classification with the sentence to show an operator.
type Result struct {
	Level   Level
	Message string
}

type row struct {
	version  string
	status   Level
	evidence string
}

func parse(v string) (maj, min int, ok bool) {
	f := strings.Split(strings.TrimSpace(v), ".")
	if len(f) < 2 {
		return 0, 0, false
	}
	a, e1 := strconv.Atoi(f[0])
	b, e2 := strconv.Atoi(f[1])
	return a, b, e1 == nil && e2 == nil
}

func load(b []byte) []row {
	cr := csv.NewReader(bytes.NewReader(b))
	cr.FieldsPerRecord = -1
	recs, err := cr.ReadAll()
	if err != nil || len(recs) < 2 {
		return nil
	}
	var out []row
	for _, r := range recs[1:] {
		if len(r) < 2 {
			continue
		}
		st := Level(strings.TrimSpace(r[1]))
		if st != Verified && st != KnownBad {
			continue
		}
		ev := ""
		if len(r) > 2 {
			ev = r[2]
		}
		out = append(out, row{version: strings.TrimSpace(r[0]), status: st, evidence: ev})
	}
	return out
}

// Classify rates a controller version against the shipped table.
func Classify(version string) Result { return classify(version, mapping.ControllerVersionsCSV) }

func classify(version string, table []byte) Result {
	version = strings.TrimSpace(version)
	if version == "" {
		return Result{Unverified, "the controller's version could not be read, so its support level is unknown"}
	}
	rows := load(table)
	for _, r := range rows {
		if r.version == version {
			if r.status == KnownBad {
				return Result{KnownBad, fmt.Sprintf("UniFi Network %s is known to break this sidecar (%s)", version, r.evidence)}
			}
			return Result{Verified, fmt.Sprintf("UniFi Network %s is verified (%s)", version, r.evidence)}
		}
	}
	maj, min, ok := parse(version)
	for _, r := range rows {
		if m, n, ok2 := parse(r.version); ok && ok2 && m == maj && n == min && r.status == Verified {
			return Result{Unverified, fmt.Sprintf("UniFi Network %s has not been tested; the same minor series was verified at %s. Expect it to work, but it is not confirmed", version, r.version)}
		}
	}
	var vs []string
	for _, r := range rows {
		if r.status == Verified {
			vs = append(vs, r.version)
		}
	}
	return Result{Unverified, fmt.Sprintf("UniFi Network %s has not been tested (verified: %s). The device protocol is reverse-engineered and a release can break it; adopt on a test controller first", version, strings.Join(vs, ", "))}
}
