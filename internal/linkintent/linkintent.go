// Package linkintent turns the speed / duplex / autonegotiation lines of the
// UniFi controller's switch system_cfg into forced-link CX operations.
//
// Observed on 10.6.109 and 11.1.61 (docs/11): a port forced in UniFi
// (autoneg off, speed 100, full duplex) adds
//
//	switch.port.N.autoneg=disabled
//	switch.port.N.duplex=enabled      (full duplex; anything else is half)
//	switch.port.N.speed=100
//	switch.port.N.ld_mode=disabled
//
// Only a forced mode (autoneg disabled with a speed of 100 or 1000) becomes an
// operation; leaving it restores the pre-change values the CX had.
package linkintent

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var re = regexp.MustCompile(`^switch\.port\.(\d+)\.(autoneg|duplex|speed)$`)

// ForcedSpeeds are the speeds (Mb/s) a forced mode may carry. They are the
// speeds the controller offers once a persona port reports them in speed_caps.
var ForcedSpeeds = map[string]bool{"10": true, "100": true, "1000": true, "2500": true, "5000": true, "10000": true, "25000": true, "50000": true}

// Mode is a forced link mode.
type Mode struct{ Speed, Duplex string }

// State maps a persona port index to its forced mode (absent = auto).
type State map[int]Mode

// Parse keeps only the link lines.
func Parse(text string) State {
	type raw struct{ autoneg, duplex, speed string }
	rs := map[int]*raw{}
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(strings.TrimRight(line, "\r "), "=")
		if !ok {
			continue
		}
		m := re.FindStringSubmatch(strings.TrimSpace(k))
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		r := rs[n]
		if r == nil {
			r = &raw{}
			rs[n] = r
		}
		switch m[2] {
		case "autoneg":
			r.autoneg = v
		case "duplex":
			r.duplex = v
		case "speed":
			r.speed = v
		}
	}
	st := State{}
	for n, r := range rs {
		if r.autoneg != "disabled" || !ForcedSpeeds[r.speed] {
			continue
		}
		d := "half"
		if r.duplex == "enabled" {
			d = "full"
		}
		st[n] = Mode{Speed: r.speed, Duplex: d}
	}
	return st
}

// Op is one operation: Kind "force" or "restore".
type Op struct {
	Kind string
	Port int
	Mode Mode
}

func (o Op) String() string {
	if o.Kind == "restore" {
		return fmt.Sprintf("link-restore port %d", o.Port)
	}
	return fmt.Sprintf("link-force port %d %s/%s", o.Port, o.Mode.Speed, o.Mode.Duplex)
}

// Diff returns the operations that move prev to cur.
func Diff(prev, cur State) []Op {
	seen := map[int]bool{}
	var idx []int
	for n := range prev {
		seen[n] = true
		idx = append(idx, n)
	}
	for n := range cur {
		if !seen[n] {
			idx = append(idx, n)
		}
	}
	sort.Ints(idx)
	var ops []Op
	for _, n := range idx {
		p, had := prev[n]
		c, has := cur[n]
		switch {
		case has && (!had || p != c):
			ops = append(ops, Op{Kind: "force", Port: n, Mode: c})
		case had && !has:
			ops = append(ops, Op{Kind: "restore", Port: n})
		}
	}
	return ops
}
