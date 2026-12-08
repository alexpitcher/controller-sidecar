package intent

// Rule-driven controller intent from the controller's system_cfg text.
//
// A 10.6.109 controller delivers configuration as `_type: setparam` with a
// multiline `system_cfg` (key=value lines; the read-only commission, docs/15). Which keys carry
// a port's name, PoE mode or disabled state is NOT known yet (the lab's edits
// were rejected before any such line could be captured), so nothing is
// hard-coded: a rules file maps key patterns to the three allowlisted
// operations. The rules are DATA the maintainer or the test agent fills from
// `capture-commands -cfg-diff`, not guesses in code.
//
// What the engine guarantees whatever the rules say:
//   - the operation set is closed: description, poe, admin (writeguard decides
//     which ports; the uplink and LAG ports can never be written);
//   - edge-triggered: the first system_cfg is a baseline, only CHANGES act;
//   - a key that disappears restores the pre-change value from the journal;
//   - values not listed in a rule's map are reported and ignored;
//   - only lines matching a rule are ever kept: the rest of the text, which can
//     hold Wi-Fi keys and password hashes, is dropped on the spot.

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

// Rule maps matching config lines to one operation.
type Rule struct {
	Name string `yaml:"name"`
	// Key is an RE2 pattern for the line's key. Group 1 must capture the
	// persona port index (digits).
	Key string `yaml:"key"`
	// Op is one of description, poe, admin.
	Op string `yaml:"op"`
	// Map translates the line's value to the operation's value (poe: on/off,
	// admin: up/down). Omitted for description, whose value is used as is.
	Map map[string]string `yaml:"map"`

	re *regexpCompiled
}

type regexpCompiled struct{ r *regexp.Regexp }

// Rules is a loaded, validated rule set.
type Rules struct {
	Rules []Rule `yaml:"rules"`
}

// LoadRules reads and strictly validates a rules file.
func LoadRules(path string) (*Rules, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseRules(b)
}

// ParseRules validates rules from YAML bytes.
func ParseRules(b []byte) (*Rules, error) {
	var rs Rules
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	if err := dec.Decode(&rs); err != nil {
		return nil, fmt.Errorf("rules: %w", err)
	}
	if len(rs.Rules) == 0 {
		return nil, fmt.Errorf("rules: no rules")
	}
	for i := range rs.Rules {
		r := &rs.Rules[i]
		if r.Name == "" {
			return nil, fmt.Errorf("rules[%d]: name required", i)
		}
		re, err := regexp.Compile(r.Key)
		if err != nil {
			return nil, fmt.Errorf("rule %q: bad key pattern: %w", r.Name, err)
		}
		if re.NumSubexp() < 1 {
			return nil, fmt.Errorf("rule %q: the key pattern must capture the port index in group 1", r.Name)
		}
		r.re = &regexpCompiled{re}
		switch r.Op {
		case "description":
			if len(r.Map) != 0 {
				return nil, fmt.Errorf("rule %q: description takes no map", r.Name)
			}
		case "poe":
			if err := checkMap(r, "on", "off"); err != nil {
				return nil, err
			}
		case "admin":
			if err := checkMap(r, "up", "down"); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("rule %q: op %q is not allowlisted (description, poe, admin)", r.Name, r.Op)
		}
	}
	return &rs, nil
}

func checkMap(r *Rule, allowed ...string) error {
	if len(r.Map) == 0 {
		return fmt.Errorf("rule %q: op %s needs a map from the config value to %v", r.Name, r.Op, allowed)
	}
	for from, to := range r.Map {
		ok := false
		for _, a := range allowed {
			ok = ok || to == a
		}
		if !ok {
			return fmt.Errorf("rule %q: map %q -> %q must be one of %v", r.Name, from, to, allowed)
		}
	}
	return nil
}

// CfgState is the relevant part of one system_cfg: per (rule, port) the raw
// value. Everything else in the text is discarded by Extract.
type CfgState map[cfgKey]string

// CfgKey builds a CfgState key (for loading a saved state).
func CfgKey(rule string, idx int) cfgKey { return cfgKey{Rule: rule, Idx: idx} }

type cfgKey struct {
	Rule string
	Idx  int
}

// Extract keeps ONLY the lines matching a rule.
func (rs *Rules) Extract(text string) CfgState {
	st := CfgState{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r ")
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		k = strings.TrimSpace(k)
		for _, r := range rs.Rules {
			if m := r.re.r.FindStringSubmatch(k); m != nil {
				if idx, err := strconv.Atoi(m[1]); err == nil && idx >= 1 {
					st[cfgKey{r.Name, idx}] = v
				}
				break
			}
		}
	}
	return st
}

func (rs *Rules) rule(name string) *Rule {
	for i := range rs.Rules {
		if rs.Rules[i].Name == name {
			return &rs.Rules[i]
		}
	}
	return nil
}

// Diff turns the change between two extracted states into operations. A key
// that appeared or changed applies its value; one that disappeared restores.
func (rs *Rules) Diff(prev, cur CfgState) (changes []Change, skipped []string) {
	var keys []cfgKey
	seen := map[cfgKey]bool{}
	for k := range prev {
		seen[k] = true
		keys = append(keys, k)
	}
	for k := range cur {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Idx != keys[j].Idx {
			return keys[i].Idx < keys[j].Idx
		}
		return keys[i].Rule < keys[j].Rule
	})
	for _, k := range keys {
		pv, had := prev[k]
		cv, has := cur[k]
		if had && has && pv == cv {
			continue
		}
		r := rs.rule(k.Rule)
		kind := writeguard.Kind(r.Op)
		// Observed 2026-12-06: clearing a port name in UniFi rewrites the key to the
		// controller's default ("Port 20", "QSFP28 1") instead of removing it, so a
		// default name means "unset" and restores the switch's own description.
		if has && r.Op == "description" && isDefaultPortName(k.Idx, cv) {
			has = false
		}
		if !has {
			changes = append(changes, Change{Idx: k.Idx, Kind: kind, Restore: true})
			continue
		}
		val := cv
		if r.Op != "description" {
			m, ok := r.Map[cv]
			if !ok {
				skipped = append(skipped, fmt.Sprintf("port %d: rule %q has no mapping for the value %q (ignored)", k.Idx, r.Name, cv))
				continue
			}
			val = m
		}
		changes = append(changes, Change{Idx: k.Idx, Kind: kind, Value: val})
	}
	return
}

// isDefaultPortName reports whether name is the controller's default label for
// the port at 1-based index idx: "Port <idx>" for 1-24, "QSFP28 <idx-24>" for 25-28.
func isDefaultPortName(idx int, name string) bool {
	if idx >= 1 && idx <= 24 {
		return name == fmt.Sprintf("Port %d", idx)
	}
	if idx >= 25 && idx <= 28 {
		return name == fmt.Sprintf("QSFP28 %d", idx-24)
	}
	return false
}
