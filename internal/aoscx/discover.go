package aoscx

// Layout discovery (docs/06: "Discover 24 physical ports plus uplinks from the
// device, not only the model name"; AGENTS.md: no silent assumptions about the
// 24SR10's uplinks). The expected layout is the *expectation*; what the device
// reports is checked against it before any port state is trusted.
//
// Physical front-panel ports are interfaces with type "system" (documented as
// "Regular, physical interface of the system") whose name is member/slot/port
// ("1/1/4", the documented form). LAGs ("lag1"), VLAN and loopback interfaces
// are not physical ports and are never counted as such.

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// ErrLayoutMismatch means the device does not look like the expected switch
// (less than half of the expected ports are present as physical interfaces).
// The poll fails rather than reporting states for the wrong hardware.
var ErrLayoutMismatch = errors.New("aoscx: device does not match the expected switch layout")

var portName = regexp.MustCompile(`^(\d+)/(\d+)/(\d+)$`)
var digits = regexp.MustCompile(`\d+`)

// LayoutReport is the discovery outcome. Warnings are for humans; the lists
// are for tests and metrics.
type LayoutReport struct {
	Physical      int      // physical ports found (any member)
	Missing       []string // expected ports not found as physical interfaces
	Extra         []string // physical ports found that the layout does not know
	VSFMembers    []int    // member numbers other than 1 (VSF stack members)
	SpeedMismatch []string // ports whose hw_intf_info.max_speed differs from the expectation
	Warnings      []string
}

func (r LayoutReport) OK() bool { return len(r.Warnings) == 0 }

// maxMbps returns the largest integer in a "speeds"/"max_speed" string. ok is
// false when none is found (the format of `speeds` is unverified, so this is
// deliberately lenient).
func maxMbps(max, speeds flexString) (int64, bool) {
	best, ok := int64(0), false
	for _, src := range []flexString{max, speeds} {
		for _, d := range digits.FindAllString(string(src), -1) {
			if n, err := strconv.ParseInt(d, 10, 64); err == nil && n > best {
				best, ok = n, true
			}
		}
		if ok && src == max && max != "" {
			return best, true // max_speed wins when it parses
		}
	}
	return best, ok
}

// Discover compares the reported interfaces with the expected layout.
func Discover(ifaces map[string]Interface, layout []PortSpec) (LayoutReport, error) {
	var r LayoutReport
	expected := map[string]PortSpec{}
	for _, s := range layout {
		expected[s.NativeID] = s
	}
	found := map[string]Interface{}
	members := map[int]bool{}
	for name, in := range ifaces {
		if in.Type != "system" {
			continue
		}
		m := portName.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		found[name] = in
		r.Physical++
		if mem, _ := strconv.Atoi(m[1]); mem != 1 {
			members[mem] = true
		}
		if _, known := expected[name]; !known {
			r.Extra = append(r.Extra, name)
		}
	}
	for _, s := range layout {
		in, ok := found[s.NativeID]
		if !ok {
			r.Missing = append(r.Missing, s.NativeID)
			continue
		}
		if in.HWIntfInfo != nil {
			if got, ok := maxMbps(in.HWIntfInfo.MaxSpeed, in.HWIntfInfo.Speeds); ok && got != s.CapableMbps {
				r.SpeedMismatch = append(r.SpeedMismatch, fmt.Sprintf("%s: device says max %d Mbps, layout expects %d", s.NativeID, got, s.CapableMbps))
			}
		}
	}
	sort.Strings(r.Missing)
	sort.Strings(r.Extra)
	sort.Strings(r.SpeedMismatch)
	for m := range members {
		r.VSFMembers = append(r.VSFMembers, m)
	}
	sort.Ints(r.VSFMembers)

	if len(layout) > 0 && len(r.Missing)*2 >= len(layout) {
		return r, fmt.Errorf("%w: %d of %d expected ports missing as physical interfaces", ErrLayoutMismatch, len(r.Missing), len(layout))
	}
	if len(r.Missing) > 0 {
		r.Warnings = append(r.Warnings, fmt.Sprintf("%d expected port(s) not reported as physical interfaces (state unknown, not down): %v", len(r.Missing), r.Missing))
	}
	if len(r.Extra) > 0 {
		r.Warnings = append(r.Warnings, fmt.Sprintf("%d physical port(s) outside the expected layout are not reported: %v", len(r.Extra), r.Extra))
	}
	if len(r.VSFMembers) > 0 {
		r.Warnings = append(r.Warnings, fmt.Sprintf("VSF members %v present; only member 1 is reported (a stack must not become two synthetic devices)", r.VSFMembers))
	}
	if len(r.SpeedMismatch) > 0 {
		r.Warnings = append(r.Warnings, fmt.Sprintf("%d port(s) report a different maximum speed than expected: %v", len(r.SpeedMismatch), r.SpeedMismatch))
	}
	return r, nil
}

// NoPoENote is what a caller says when Result.NoPoE is set.
const NoPoENote = "the switch answers PoE reads but reports no PoE power to give and powers nothing: it is treated as having no PoE, and no port's PoE state is reported"

// LayoutSummary says, for a discovery without warnings, what was compared with
// what: every port of the layout in use is a physical port of the switch and
// the switch has no other. It does not say which layout that is; the caller
// knows whether it came from the switch itself or from a fixed expectation.
func LayoutSummary(layout []PortSpec, r LayoutReport) string {
	access := 0
	for _, s := range layout {
		if s.Kind == model.KindAccess {
			access++
		}
	}
	return fmt.Sprintf("the switch reports all %d ports of the layout in use (%d access, %d uplink-class) and no physical port outside it", len(layout), access, len(layout)-access)
}
