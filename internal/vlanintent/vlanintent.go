// Package vlanintent turns the VLAN and port-membership lines the UniFi
// Network 11.1.61 controller puts in a switch's system_cfg into CX operations.
//
// Observed shapes (docs/11 evidence c914cae, setparam on 11.1.61):
//
//	switch.vlan.<n>.id=<vlan id>
//	switch.vlan.<n>.mode=tagged|untagged
//	switch.vlan.<n>.status=enabled
//	switch.port.<p>.pvid=<native vlan id>
//	switch.vlan.<n>.port.<p>.mode=exclude|untagged|tagged
//
// Only VLAN ids in the reserved range (connector.VLANInRange) ever become
// operations; everything else is counted and ignored. The first text is a
// baseline: only CHANGES between two texts produce operations. Nothing else
// from the text is kept.
package vlanintent

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

var (
	reVLANField = regexp.MustCompile(`^switch\.vlan\.(\d+)\.(id|status)$`)
	rePVID      = regexp.MustCompile(`^switch\.port\.(\d+)\.pvid$`)
	reMember    = regexp.MustCompile(`^switch\.vlan\.(\d+)\.port\.(\d+)\.mode$`)
)

// Port is the desired VLAN membership of one persona port, test VLANs only.
type Port struct {
	Native int   // 0 = none/other
	Tagged []int // sorted
}

// State is one parsed system_cfg.
type State struct {
	VLANs map[int]bool // test-range VLAN ids that are enabled
	Ports map[int]Port // persona port index -> membership
	Seen  bool         // any VLAN line present at all
	// Outside, per persona port, describes the VLANs the controller asks for on that
	// port that are outside the range this tool may write ("native 3000", "tagged 26").
	// Nothing is written for them; the handler says so when one changes.
	Outside map[int]string
}

// Parse keeps only the VLAN lines; everything else is discarded.
// Parse reads the VLAN lines of a system_cfg. inRange says which VLAN ids the
// writer may carry (default: the reserved test range 3900-3999).
func Parse(text string, inRange ...func(int) bool) State {
	vlanOK := connector.VLANInRange
	if len(inRange) > 0 && inRange[0] != nil {
		vlanOK = inRange[0]
	}
	idOf := map[int]int{}
	enabled := map[int]bool{}
	pvid := map[int]int{}
	member := map[[2]int]string{} // (vlan idx, port) -> mode
	st := State{VLANs: map[int]bool{}, Ports: map[int]Port{}}
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(strings.TrimRight(line, "\r "), "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if m := reVLANField.FindStringSubmatch(k); m != nil {
			n, _ := strconv.Atoi(m[1])
			if m[2] == "id" {
				if id, err := strconv.Atoi(v); err == nil {
					idOf[n] = id
				}
			} else {
				enabled[n] = v == "enabled"
			}
			st.Seen = true
		} else if m := rePVID.FindStringSubmatch(k); m != nil {
			p, _ := strconv.Atoi(m[1])
			if id, err := strconv.Atoi(v); err == nil {
				pvid[p] = id
			}
			st.Seen = true
		} else if m := reMember.FindStringSubmatch(k); m != nil {
			n, _ := strconv.Atoi(m[1])
			p, _ := strconv.Atoi(m[2])
			member[[2]int{n, p}] = v
			st.Seen = true
		}
	}
	for n, id := range idOf {
		if enabled[n] && vlanOK(id) {
			st.VLANs[id] = true
		}
	}
	ports := map[int]bool{}
	for p := range pvid {
		ports[p] = true
	}
	for k := range member {
		ports[k[1]] = true
	}
	st.Outside = map[int]string{}
	for p := range ports {
		var pt Port
		var out []string
		if id := pvid[p]; vlanOK(id) {
			pt.Native = id
		} else if id > 1 {
			out = append(out, fmt.Sprintf("native %d", id))
		}
		var outTag []int
		for k, mode := range member {
			if k[1] == p && mode == "tagged" {
				if vlanOK(idOf[k[0]]) {
					pt.Tagged = append(pt.Tagged, idOf[k[0]])
				} else if idOf[k[0]] > 1 {
					outTag = append(outTag, idOf[k[0]])
				}
			}
		}
		sort.Ints(outTag)
		for _, id := range outTag {
			out = append(out, fmt.Sprintf("tagged %d", id))
		}
		if len(out) > 0 {
			st.Outside[p] = strings.Join(out, ", ")
		}
		sort.Ints(pt.Tagged)
		if pt.Native != 0 || len(pt.Tagged) > 0 {
			st.Ports[p] = pt
		}
	}
	return st
}

// Op is one operation, in the order Diff returns them.
type Op struct {
	Kind string // vlan-create | vlan-delete | port-access | port-trunk-add | port-trunk-remove | port-restore
	VLAN int
	Port int
}

func (o Op) String() string {
	if o.Port > 0 && o.VLAN > 0 {
		return fmt.Sprintf("%s port %d vlan %d", o.Kind, o.Port, o.VLAN)
	}
	if o.Port > 0 {
		return fmt.Sprintf("%s port %d", o.Kind, o.Port)
	}
	return fmt.Sprintf("%s vlan %d", o.Kind, o.VLAN)
}

// Diff returns the operations that move the device from prev to cur: VLAN
// creates, then port memberships, then restores of ports that left the test
// VLANs, then VLAN deletes.
func Diff(prev, cur State) []Op {
	var creates, ports, restores, deletes []Op
	for _, id := range sortedKeys(cur.VLANs) {
		if !prev.VLANs[id] {
			creates = append(creates, Op{Kind: "vlan-create", VLAN: id})
		}
	}
	for _, id := range sortedKeys(prev.VLANs) {
		if !cur.VLANs[id] {
			deletes = append(deletes, Op{Kind: "vlan-delete", VLAN: id})
		}
	}
	all := map[int]bool{}
	for p := range prev.Ports {
		all[p] = true
	}
	for p := range cur.Ports {
		all[p] = true
	}
	var idx []int
	for p := range all {
		idx = append(idx, p)
	}
	sort.Ints(idx)
	for _, p := range idx {
		a, b := prev.Ports[p], cur.Ports[p]
		if b.Native == 0 && len(b.Tagged) == 0 {
			restores = append(restores, Op{Kind: "port-restore", Port: p})
			continue
		}
		// Live finding (D-069 run): going from access to a tagged trunk member (or
		// the reverse) on one port left the old vlan_tag behind. Put the port
		// back to its pre-test state first, then apply the new shape from there.
		// A test VLAN taken away while others stay cannot be undone one at a time
		// (the CX trunk list merges; only a clear drops one). The same restore
		// puts the port back, then the VLANs it still has are applied again, so
		// the port ends with exactly what the controller wants and the dropped
		// VLAN is no longer in use (lab tester V4, 2026-12-08: otherwise a network
		// deleted in UniFi could never be removed from the switch).
		if onlyTaggedLost(a, b) {
			// Only tagged VLANs went away and the native one is unchanged: take just
			// those out. The VLANs that stay never leave the port (lab pair V4).
			for _, id := range a.Tagged {
				if !contains(b.Tagged, id) && b.Native != id {
					ports = append(ports, Op{Kind: "port-trunk-remove", Port: p, VLAN: id})
				}
			}
		} else if lostVLAN(a, b) || (a.Native != 0 && b.Native == 0 && len(b.Tagged) > 0) || (len(a.Tagged) > 0 && b.Native != 0 && b.Native != a.Native) {
			ports = append(ports, Op{Kind: "port-restore", Port: p})
			a = Port{}
		}
		if b.Native != 0 && b.Native != a.Native {
			ports = append(ports, Op{Kind: "port-access", Port: p, VLAN: b.Native})
		}
		for _, id := range b.Tagged {
			if !contains(a.Tagged, id) {
				ports = append(ports, Op{Kind: "port-trunk-add", Port: p, VLAN: id})
			}
		}
	}
	return append(append(append(creates, ports...), restores...), deletes...)
}

// onlyTaggedLost: the port lost tagged VLANs but its native VLAN is unchanged.
func onlyTaggedLost(a, b Port) bool {
	if !lostVLAN(a, b) || a.Native != b.Native {
		return false
	}
	return true
}

// lostVLAN reports whether the port had a native or tagged VLAN that it no
// longer holds.
func lostVLAN(a, b Port) bool {
	held := func(id int) bool { return b.Native == id || contains(b.Tagged, id) }
	if a.Native != 0 && !held(a.Native) {
		return true
	}
	for _, id := range a.Tagged {
		if !held(id) {
			return true
		}
	}
	return false
}

// Removed lists ports where a test VLAN was taken away while the port still
// has others: Diff restores such a port and applies what is left again.
func Removed(prev, cur State) []int {
	var out []int
	for p, a := range prev.Ports {
		b, ok := cur.Ports[p]
		if !ok || (b.Native == 0 && len(b.Tagged) == 0) {
			continue
		}
		if lostVLAN(a, b) && !onlyTaggedLost(a, b) {
			out = append(out, p)
		}
	}
	sort.Ints(out)
	return out
}

func contains(l []int, v int) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

func sortedKeys(m map[int]bool) []int {
	var out []int
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}
