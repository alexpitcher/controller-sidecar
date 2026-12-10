package snmptest

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c"
)

var (
	walkLine  = regexp.MustCompile(`^\.?((?:\d+\.)+\d+) = (.*)$`)
	walkTyped = regexp.MustCompile(`^([A-Za-z0-9-]+): ?(.*)$`)
	walkEnum  = regexp.MustCompile(`\((-?\d+)\)`)
)

// LoadWalk stores every object of a net-snmp walk printed with numeric
// identifiers (snmpwalk -On), so that a reader can be run against what a real
// agent answered. It understands INTEGER, STRING (also over several lines),
// Hex-STRING, OID, Timeticks, Gauge32, Counter32 and Counter64, and the empty
// string net-snmp prints as "". Lines saying an object does not exist are
// skipped: the object is then absent, as it was. Any other line is an error,
// so nothing is loaded half-understood. It returns the number of objects.
func (a *Agent) LoadWalk(text string) (int, error) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	n := 0
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if strings.TrimSpace(line) == "" {
			continue
		}
		m := walkLine.FindStringSubmatch(line)
		if m == nil {
			return n, fmt.Errorf("snmptest: walk line %d is not \"<oid> = <value>\": %q", i+1, line)
		}
		oid, rest := m[1], m[2]
		if strings.HasPrefix(rest, "No Such") || strings.HasPrefix(rest, "No more variables") {
			continue
		}
		if rest == `""` {
			a.Str(oid, "")
			n++
			continue
		}
		t := walkTyped.FindStringSubmatch(rest)
		if t == nil {
			return n, fmt.Errorf("snmptest: walk line %d has no value type: %q", i+1, line)
		}
		typ, val := t[1], t[2]
		num := func() (uint64, error) {
			s := val
			if e := walkEnum.FindStringSubmatch(val); e != nil {
				s = e[1] // "up(1)" or "(123456) 0:20:34.56"
			}
			return strconv.ParseUint(strings.TrimSpace(s), 10, 64)
		}
		var err error
		switch typ {
		case "STRING":
			// a quoted string runs to its closing quote, over several lines if need be
			for !closedQuote(val) {
				i++
				if i >= len(lines) {
					return n, fmt.Errorf("snmptest: the string of %s is not closed", oid)
				}
				val += "\n" + lines[i]
			}
			val = strings.TrimSuffix(strings.TrimPrefix(val, `"`), `"`)
			a.Str(oid, strings.ReplaceAll(strings.ReplaceAll(val, `\"`, `"`), `\\`, `\`))
		case "Hex-STRING":
			var b []byte
			for _, h := range strings.Fields(val) {
				var x uint64
				if x, err = strconv.ParseUint(h, 16, 8); err != nil {
					break
				}
				b = append(b, byte(x))
			}
			a.Bytes(oid, b)
		case "INTEGER":
			s := val
			if e := walkEnum.FindStringSubmatch(val); e != nil {
				s = e[1]
			}
			var x int64
			if x, err = strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
				a.Int(oid, x)
			}
		case "OID":
			var o snmpv2c.OID
			if o, err = snmpv2c.ParseOID(strings.TrimPrefix(val, ".")); err == nil {
				a.Set(oid, snmpv2c.Value{Type: snmpv2c.TagOID, OID: o})
			}
		case "Timeticks", "Gauge32", "Counter32", "Counter64":
			var x uint64
			if x, err = num(); err == nil {
				map[string]func(string, uint64){"Timeticks": a.Ticks, "Gauge32": a.Gauge, "Counter32": a.Counter32, "Counter64": a.Counter64}[typ](oid, x)
			}
		default:
			err = fmt.Errorf("type %s is not understood", typ)
		}
		if err != nil {
			return n, fmt.Errorf("snmptest: walk line %d (%s): %v", i+1, oid, err)
		}
		n++
	}
	return n, nil
}

// closedQuote reports whether a value that began with a quote has its closing
// quote: an unescaped quote at the end, and more than the opening one.
func closedQuote(s string) bool {
	if !strings.HasPrefix(s, `"`) {
		return true // unquoted text ends with its line
	}
	return len(s) >= 2 && strings.HasSuffix(s, `"`) && !strings.HasSuffix(s, `\"`)
}
