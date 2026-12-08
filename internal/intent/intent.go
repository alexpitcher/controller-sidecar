// Package intent turns what the UniFi controller WANTS for the emulated
// switch (the device's port_overrides, read from the isolated test
// controller's API) into allowlisted CX writes.
//
// Rules that keep it safe:
//   - EDGE-TRIGGERED: the first observation is only a baseline; nothing is
//     written for state that already existed. Only CHANGES between two
//     observations produce operations.
//   - ALLOWLIST: name -> CX description, poe_mode off/auto -> CX PoE, and
//     forward "disabled" -> CX admin down. Every other key is ignored and
//     reported, never guessed at.
//   - Every operation still passes internal/writeguard (port policy, dry run,
//     read-back, revert, audit). Uplink/LAG ports can never be written.
//   - Removing a setting restores the value the switch had BEFORE this tool
//     first changed it (the journal), never an assumed default.
//
// UNVERIFIED: the field names and values below (name, poe_mode, forward) come
// from community clients of the controller API, and the setstate/port_overrides
// shape from the upstream emulator's tests (docs/15). Nothing here is claimed
// to match a real controller until a real setstate has been captured.
package intent

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

// Entry is one port_overrides row, reduced to the allowlisted fields.
type Entry struct {
	Name    *string
	PoEMode *string
	Forward *string
	Other   []string // key names seen and ignored (never values)
}

// State is the desired per-port state (persona port_idx -> entry).
type State map[int]Entry

// Parse reads port_overrides from one controller device object.
func Parse(dev map[string]any) (State, error) {
	raw, ok := dev["port_overrides"]
	if !ok || raw == nil {
		return State{}, nil // no overrides: all defaults
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("port_overrides is %T, expected a list", raw)
	}
	st := State{}
	for i, x := range arr {
		m, ok := x.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("port_overrides[%d] is not an object", i)
		}
		f, ok := m["port_idx"].(float64)
		if !ok || f != float64(int(f)) || f < 1 {
			return nil, fmt.Errorf("port_overrides[%d] has no integer port_idx", i)
		}
		var e Entry
		for k, v := range m {
			switch k {
			case "port_idx":
			case "name":
				if s, ok := v.(string); ok {
					e.Name = &s
				}
			case "poe_mode":
				if s, ok := v.(string); ok {
					e.PoEMode = &s
				}
			case "forward":
				if s, ok := v.(string); ok {
					e.Forward = &s
				}
			default:
				e.Other = append(e.Other, k)
			}
		}
		sort.Strings(e.Other)
		st[int(f)] = e
	}
	return st, nil
}

// ParseRaw reads a controller-provisioned port_overrides value (the JSON array
// of a setstate message).
func ParseRaw(raw json.RawMessage) (State, error) {
	var arr any
	if len(raw) == 0 {
		return State{}, nil
	}
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil, fmt.Errorf("port_overrides is not JSON: %w", err)
	}
	return Parse(map[string]any{"port_overrides": arr})
}

// Change is one effective change on one persona port.
type Change struct {
	Idx     int
	Kind    writeguard.Kind
	Value   string // desired value; for Restore the baseline is looked up
	Restore bool   // setting removed: restore the journal baseline
	Note    string // a skip reason when Op is not produced
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// Diff lists what changed between two observations.
func Diff(prev, cur State) (changes []Change, skipped []string) {
	idxs := map[int]bool{}
	for i := range prev {
		idxs[i] = true
	}
	for i := range cur {
		idxs[i] = true
	}
	var order []int
	for i := range idxs {
		order = append(order, i)
	}
	sort.Ints(order)
	for _, i := range order {
		p, c := prev[i], cur[i]
		// name -> description
		if str(p.Name) != str(c.Name) {
			if c.Name == nil || *c.Name == "" {
				changes = append(changes, Change{Idx: i, Kind: writeguard.KindDescription, Restore: true})
			} else {
				changes = append(changes, Change{Idx: i, Kind: writeguard.KindDescription, Value: *c.Name})
			}
		}
		// poe_mode (absent means the default, auto: UNVERIFIED)
		eff := func(e Entry) string {
			if e.PoEMode == nil {
				return "auto"
			}
			return *e.PoEMode
		}
		if eff(p) != eff(c) {
			switch eff(c) {
			case "off":
				changes = append(changes, Change{Idx: i, Kind: writeguard.KindPoE, Value: "off"})
			case "auto":
				changes = append(changes, Change{Idx: i, Kind: writeguard.KindPoE, Value: "on"})
			default:
				skipped = append(skipped, fmt.Sprintf("port %d: poe_mode %q has no CX equivalent in the allowlist (only off and auto)", i, eff(c)))
			}
		}
		// forward (absent means forwarding, i.e. not disabled: UNVERIFIED)
		dis := func(e Entry) bool { return e.Forward != nil && *e.Forward == "disabled" }
		if dis(p) != dis(c) {
			if dis(c) {
				changes = append(changes, Change{Idx: i, Kind: writeguard.KindAdmin, Value: "down"})
			} else {
				changes = append(changes, Change{Idx: i, Kind: writeguard.KindAdmin, Value: "up"})
			}
		}
		for _, k := range c.Other {
			if !contains(p.Other, k) {
				skipped = append(skipped, fmt.Sprintf("port %d: key %q is not in the allowlist and is ignored", i, k))
			}
		}
	}
	return
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// Journal remembers the value a CX port had before this tool first changed it,
// so that removing a controller setting restores that value.
type Journal map[string]string // "<port>/<kind>" -> baseline

func jkey(port string, k writeguard.Kind) string { return port + "|" + string(k) }

func (j Journal) Baseline(port string, k writeguard.Kind) (string, bool) {
	v, ok := j[jkey(port, k)]
	return v, ok
}
func (j Journal) Remember(port string, k writeguard.Kind, v string) {
	if _, ok := j[jkey(port, k)]; !ok {
		j[jkey(port, k)] = v
	}
}
func (j Journal) Forget(port string, k writeguard.Kind) { delete(j, jkey(port, k)) }

func (j Journal) MarshalJSON() ([]byte, error) { return json.Marshal(map[string]string(j)) }

// Resolve turns a change into a writeguard operation for the native CX port.
// ok=false with a reason when it must not be written.
func Resolve(c Change, native string, j Journal) (op writeguard.Op, reason string, ok bool) {
	op = writeguard.Op{Port: native, Kind: c.Kind, Value: c.Value}
	if c.Restore {
		b, have := j.Baseline(native, c.Kind)
		if !have {
			return op, fmt.Sprintf("port %s: setting removed but this tool never changed it, nothing to restore", native), false
		}
		op.Value = b
	}
	return op, "", true
}
