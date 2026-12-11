package hp1910

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The parsers below read the text of display commands. Each was written from
// the example output in the H3C S5120-SI Switch Series command references,
// Release 1515 (docs/SOURCES.md), which is for a related switch series; the
// examples are assumed to apply to the 1910 (Comware 5) and no output of a
// real 1910 has been seen. Where real output of Comware 7 has been seen (two
// HPE Networking CW switches, Version 7.1.070, docs/11) and differs, both
// forms are read and the comment says which is which. An output that has
// neither shape is an error naming the command: never a guess.

// PortConfig is one port's stored configuration, from "display this" in its
// interface view (Fundamentals Command Reference, "display this": the example
// shows "#", "interface <name>", the configuration lines indented by one
// space, "#", "return"). Settings equal to the default are not displayed.
type PortConfig struct {
	// Lines are the configuration lines as displayed, without the indent.
	Lines []string
	// LinkType is "access" (also when no line says so), "trunk" or "hybrid".
	LinkType string
	// AccessVLAN is the access port's VLAN (1 when not displayed).
	AccessVLAN int
	// TrunkPVID is the trunk's default VLAN (1 when not displayed).
	TrunkPVID int
	// TrunkPermit is the trunk's permitted VLANs, ascending. VLAN 1 is
	// permitted by default. PermitAll means "port trunk permit vlan all".
	TrunkPermit []int
	PermitAll   bool
	// Speed is the argument of the speed line ("100", "auto 100"; "" when not
	// displayed) and Duplex that of the duplex line.
	Speed, Duplex string
	// InAggregation reports a "port link-aggregation group" line.
	InAggregation bool
}

var (
	reLinkType   = regexp.MustCompile(`^port link-type (access|trunk|hybrid)$`)
	reAccessVLAN = regexp.MustCompile(`^port access vlan (\d{1,4})$`)
	reTrunkPVID  = regexp.MustCompile(`^port trunk pvid vlan (\d{1,4})$`)
	reSpeed      = regexp.MustCompile(`^speed ((?:10|100|1000)|auto(?: (?:10|100|1000))+)$`)
	reDuplex     = regexp.MustCompile(`^duplex (full|half)$`)
)

func parsePortConfig(port, out string) (PortConfig, error) {
	bad := func(format string, a ...any) (PortConfig, error) {
		return PortConfig{}, fmt.Errorf("hp1910 cli: the output of \"display this\" for %s is not in the documented form: %s", port, fmt.Sprintf(format, a...))
	}
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, strings.TrimRight(l, " \t"))
		}
	}
	if len(lines) < 4 || lines[0] != "#" || lines[len(lines)-2] != "#" || lines[len(lines)-1] != "return" {
		return bad("it does not begin with \"#\" and end with \"#\" and \"return\"")
	}
	if lines[1] != "interface "+port {
		return bad("its second line is not \"interface %s\"", port)
	}
	cfg := PortConfig{LinkType: "access", AccessVLAN: 1, TrunkPVID: 1}
	permit := map[int]bool{}
	removed := map[int]bool{}
	for _, raw := range lines[2 : len(lines)-2] {
		if !strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "  ") {
			return bad("a configuration line is not indented by one space")
		}
		l := raw[1:]
		cfg.Lines = append(cfg.Lines, l)
		switch {
		case strings.HasPrefix(l, "port link-type"):
			m := reLinkType.FindStringSubmatch(l)
			if m == nil {
				return bad("the link type line is not understood")
			}
			cfg.LinkType = m[1]
		case strings.HasPrefix(l, "port access vlan"):
			m := reAccessVLAN.FindStringSubmatch(l)
			if m == nil {
				return bad("the access VLAN line is not understood")
			}
			cfg.AccessVLAN, _ = strconv.Atoi(m[1])
		case strings.HasPrefix(l, "port trunk pvid"):
			m := reTrunkPVID.FindStringSubmatch(l)
			if m == nil {
				return bad("the trunk default VLAN line is not understood")
			}
			cfg.TrunkPVID, _ = strconv.Atoi(m[1])
		case l == "port trunk permit vlan all":
			cfg.PermitAll = true
		case strings.HasPrefix(l, "port trunk permit vlan "), strings.HasPrefix(l, "undo port trunk permit vlan "):
			undo := strings.HasPrefix(l, "undo ")
			ids, err := parseVLANList(l[strings.Index(l, "permit vlan ")+len("permit vlan "):])
			if err != nil {
				return bad("the trunk permit line is not understood")
			}
			for _, id := range ids {
				if undo {
					removed[id] = true
				} else {
					permit[id] = true
				}
			}
		case strings.HasPrefix(l, "port trunk"), strings.HasPrefix(l, "undo port trunk"):
			return bad("a trunk line is not understood")
		case strings.HasPrefix(l, "speed"):
			m := reSpeed.FindStringSubmatch(l)
			if m == nil {
				return bad("the speed line is not understood")
			}
			cfg.Speed = m[1]
		case strings.HasPrefix(l, "duplex"):
			m := reDuplex.FindStringSubmatch(l)
			if m == nil {
				return bad("the duplex line is not understood")
			}
			cfg.Duplex = m[1]
		case strings.HasPrefix(l, "port link-aggregation group"):
			cfg.InAggregation = true
		}
	}
	if cfg.LinkType == "trunk" {
		permit[1] = true // a trunk permits VLAN 1 unless a line removes it
		for id := range permit {
			if !removed[id] {
				cfg.TrunkPermit = append(cfg.TrunkPermit, id)
			}
		}
		sort.Ints(cfg.TrunkPermit)
	}
	return cfg, nil
}

// parseVLANList reads the documented list form: numbers and "N to M" ranges,
// separated by spaces.
func parseVLANList(s string) ([]int, error) {
	f := strings.Fields(s)
	var out []int
	for i := 0; i < len(f); i++ {
		a, err := strconv.Atoi(f[i])
		if err != nil || a < 1 || a > 4094 {
			return nil, fmt.Errorf("bad VLAN %q", f[i])
		}
		b := a
		if i+2 < len(f) && f[i+1] == "to" {
			if b, err = strconv.Atoi(f[i+2]); err != nil || b < a || b > 4094 {
				return nil, fmt.Errorf("bad VLAN range")
			}
			i += 2
		} else if i+1 < len(f) && f[i+1] == "to" {
			return nil, fmt.Errorf("bad VLAN range")
		}
		for v := a; v <= b; v++ {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty VLAN list")
	}
	return out, nil
}

// Health is what the command line adds to an SNMP read.
type Health struct {
	CPUPct, MemPct float64
	PoE            map[string]PoEReading // by port name
}

// PoEReading is one port's "display poe interface".
type PoEReading struct {
	Enabled   bool
	Detection string // as displayed, e.g. "delivering-power"
	Watts     float64
	Volts     float64
	Amps      float64
}

var (
	reCPU = regexp.MustCompile(`(?m)^\s*(\d{1,3})% in last 5 seconds\s*$`)
	reMem = regexp.MustCompile(`(?m)^\s*Used Rate:\s*(\d{1,3})%\s*$`)
	// Comware 7: "Mem:  <total> <used> <free> <shared> <buffers> <cached>  <free ratio>%"
	reMem7 = regexp.MustCompile(`(?m)^Mem:\s+(\d+)\s+(\d+)\s+(\d+)\s+\d+\s+\d+\s+\d+\s+(\d{1,3}(?:\.\d+)?)%\s*$`)
)

// parseCPUUsage: "display cpu-usage" (Fundamentals Command Reference): per
// slot, "N% in last 5 seconds". One slot is expected; with several, the
// figure is not one device's and is refused.
func parseCPUUsage(out string) (float64, error) {
	m := reCPU.FindAllStringSubmatch(strings.ReplaceAll(out, "\r", ""), -1)
	if len(m) != 1 {
		return 0, fmt.Errorf("hp1910 cli: the output of \"display cpu-usage\" is not in the documented form (%d \"in last 5 seconds\" lines, want 1)", len(m))
	}
	n, _ := strconv.Atoi(m[0][1])
	if n > 100 {
		return 0, fmt.Errorf("hp1910 cli: \"display cpu-usage\" reports %d%%", n)
	}
	return float64(n), nil
}

// parseMemory: "display memory". Two forms are read.
//
// Comware 5, from the Fundamentals Command Reference: one "Used Rate: N%" line.
//
// Comware 7, as two real switches print it (docs/11): a table per slot whose
// "Mem:" row ends with the ratio of free memory; the used share is what is
// left of 100. With more than one slot the figure is not one device's and is
// refused.
func parseMemory(out string) (float64, error) {
	out = strings.ReplaceAll(out, "\r", "")
	if m7 := reMem7.FindAllStringSubmatch(out, -1); len(m7) > 0 {
		if len(m7) != 1 {
			return 0, fmt.Errorf("hp1910 cli: \"display memory\" reports %d slots; the memory of one device is not given", len(m7))
		}
		free, err := strconv.ParseFloat(m7[0][4], 64)
		if err != nil || free > 100 {
			return 0, fmt.Errorf("hp1910 cli: \"display memory\" reports a free ratio of %s%%", m7[0][4])
		}
		return math.Round((100-free)*10) / 10, nil
	}
	m := reMem.FindAllStringSubmatch(out, -1)
	if len(m) != 1 {
		return 0, fmt.Errorf("hp1910 cli: the output of \"display memory\" is not in a known form (%d \"Used Rate\" lines, want 1, and no \"Mem:\" row)", len(m))
	}
	n, _ := strconv.Atoi(m[0][1])
	if n > 100 {
		return 0, fmt.Errorf("hp1910 cli: \"display memory\" reports %d%%", n)
	}
	return float64(n), nil
}

// parsePoEInterface: "display poe interface <name>": "Field : value" lines;
// power in mW, current in mA, voltage in V. All five fields used here must be
// present. Two sets of field names are read:
//
// Comware 5, from the Network Management and Monitoring Command Reference:
// "Port Power Enabled" (enabled, disabled), "Port Detection Status"
// (delivering-power), "Port Current Power", "Port Current", "Port Voltage".
//
// Comware 7, as a real switch prints it (docs/11): "PoE Status" (Enabled,
// Disabled), "Detection Status" (Delivering Power, Searching), "Current
// Power", "Electric Current", "Voltage". The detection status is reported in
// the Comware 5 spelling (lower case, hyphenated) either way.
func parsePoEInterface(out string) (PoEReading, error) {
	bad := func(what string) (PoEReading, error) {
		return PoEReading{}, fmt.Errorf("hp1910 cli: the output of \"display poe interface\" is not in the documented form: %s", what)
	}
	fields := map[string]string{}
	for _, l := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if _, dup := fields[k]; dup {
			return bad("field " + k + " appears twice")
		}
		fields[k] = strings.TrimSpace(v)
	}
	num := func(key, unit string) (float64, bool) {
		f := strings.Fields(fields[key])
		if len(f) != 2 || f[1] != unit {
			return 0, false
		}
		n, err := strconv.ParseFloat(f[0], 64)
		return n, err == nil && n >= 0
	}
	var r PoEReading
	names := [5]string{"Port Power Enabled", "Port Detection Status", "Port Current Power", "Port Current", "Port Voltage"}
	if _, seven := fields["PoE Status"]; seven {
		names = [5]string{"PoE Status", "Detection Status", "Current Power", "Electric Current", "Voltage"}
	}
	switch strings.ToLower(fields[names[0]]) {
	case "enabled":
		r.Enabled = true
	case "disabled":
	default:
		return bad("no \"" + names[0] + "\" of enabled or disabled")
	}
	r.Detection = strings.ToLower(strings.Join(strings.Fields(fields[names[1]]), "-"))
	if r.Detection == "" {
		return bad("no \"" + names[1] + "\"")
	}
	mw, ok1 := num(names[2], "mW")
	ma, ok2 := num(names[3], "mA")
	v, ok3 := num(names[4], "V")
	if !ok1 || !ok2 || !ok3 {
		return bad("power, current or voltage is missing or not in mW, mA and V")
	}
	r.Watts, r.Amps, r.Volts = mw/1000, ma/1000, v
	return r, nil
}
