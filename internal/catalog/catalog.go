// Package catalog chooses the UniFi persona for the hardware actually found.
// Nobody picks a persona: the switch's own reported ports (and the Mist AP's
// reported model) decide, so one build serves whatever a site owns.
//
// A switch is fingerprinted by its capabilities (copper access ports, cage
// ports) and matched against every UniFi switch model the emulator carries a
// profile for, which come from the controller's own hardware database. The
// cheapest model that has at least as many ports of each class wins; models
// the project has adopted on real hardware win ties. A model that has not been
// adopted yet is reported as such, never as verified.
//
// A capability match never shows a port as the other medium (a cage as a
// copper port or the reverse) unless the operator asked for it
// (Options.AllowMediumMismatch); without that, a switch no model fits is
// refused with a MediumMismatchError (issue #6). A row of the pairing table
// is the maintainer's decision and is not subject to this.
package catalog

import (
	"fmt"
	"sort"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/render"
	"github.com/alexpitcher/controller-sidecar/internal/unifi"
)

// Fingerprint is what a switch can do, as read from the switch itself.
type Fingerprint struct {
	Access int // copper front-panel ports
	Cages  int // SFP-class / high-speed ports
	// PoE says whether the switch can power devices; nil = not known (no penalty either way).
	PoE *bool
	// SKU is the chassis part number the switch reports ("" = not read). When the
	// researched pairing table lists it and the paired model physically fits, that
	// pairing wins over the capability score.
	SKU string
}

// FingerprintOf summarises a derived layout.
func FingerprintOf(layout []model.PortSpec) Fingerprint {
	var f Fingerprint
	for _, s := range layout {
		if s.Kind == model.KindUplink {
			f.Cages++
		} else {
			f.Access++
		}
	}
	return f
}

// SwitchChoice is the result of matching a real switch to a persona.
type SwitchChoice struct {
	Persona  unifi.Persona
	Map      *render.PortMap
	Verified bool // adopted on real hardware by this project
	Notes    []string
}

type cand struct {
	code, display string
	copper, cage  []int // persona port_idx values, ascending
	poe           bool  // any port carries PoE
	verified      bool
	score         int
}

func candidates() []cand {
	var out []cand
	for _, code := range emu.Models() {
		p, _ := emu.Profile(code)
		if p.Type != "usw" || len(p.Ports) < 2 {
			continue
		}
		c := cand{code: code, display: p.ModelDisplay}
		for _, pt := range p.Ports {
			if pt.PoECaps != 0 {
				c.poe = true
			}
			if pt.Media == "GE" {
				c.copper = append(c.copper, pt.PortIdx)
			} else {
				c.cage = append(c.cage, pt.PortIdx)
			}
		}
		sort.Ints(c.copper)
		sort.Ints(c.cage)
		for _, v := range unifi.Personas {
			if v.Type == "usw" && v.ModelCode == code {
				c.verified = true
			}
		}
		out = append(out, c)
	}
	return out
}

// ChooseSwitch fits the derived layout (member 1's physical ports, ordered)
// onto the best-matching UniFi switch model: real copper ports take the
// persona's copper ports in order, real cage ports its cage ports in order.
func ChooseSwitch(layout []model.PortSpec, realModel string) (SwitchChoice, error) {
	return ChooseSwitchFP(FingerprintOf(layout), layout, realModel)
}

// Options are the operator's choices about the match.
type Options struct {
	// AllowMediumMismatch lets a capability match place ports whose own medium
	// is full on the other medium's slots (the rule before issue #6). The
	// controller then draws those ports with the wrong type, speeds and PoE.
	AllowMediumMismatch bool
}

// MediumMismatchError is returned when no UniFi model can show every port of
// the switch on a slot of its own medium and the operator has not accepted a
// mismatch. It names the ports the nearest model would have shown wrongly.
type MediumMismatchError struct {
	Access, Cages int
	Model, Code   string   // the nearest model, which was not used
	CagesAsCopper []string // real cage ports it would show as copper ports
	CopperAsCages []string // real copper ports it would show as cages
}

func (e *MediumMismatchError) Error() string {
	var what []string
	if n := len(e.CagesAsCopper); n > 0 {
		what = append(what, fmt.Sprintf("%d cage port(s) as copper ports (%s)", n, portList(e.CagesAsCopper)))
	}
	if n := len(e.CopperAsCages); n > 0 {
		what = append(what, fmt.Sprintf("%d copper port(s) as cages (%s)", n, portList(e.CopperAsCages)))
	}
	return fmt.Sprintf("catalog: no UniFi switch model has room for %d copper and %d cage ports each on its own kind of slot; the nearest, %s (%s), would show %s. "+
		"Show a subset of the switch's ports that a model fits, or accept the mismatch with personas.switch.allow_medium_mismatch: true",
		e.Access, e.Cages, e.Model, e.Code, strings.Join(what, " and "))
}

func portList(p []string) string {
	const max = 16
	if len(p) <= max {
		return strings.Join(p, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(p[:max], ", "), len(p)-max)
}

// ChooseSwitchFP is ChooseSwitch with a fingerprint that also knows about PoE.
func ChooseSwitchFP(fp Fingerprint, layout []model.PortSpec, realModel string) (SwitchChoice, error) {
	return ChooseSwitchOpt(fp, layout, realModel, Options{})
}

// ChooseSwitchOpt is ChooseSwitchFP with the operator's options.
func ChooseSwitchOpt(fp Fingerprint, layout []model.PortSpec, realModel string, opt Options) (SwitchChoice, error) {
	if fp.Access+fp.Cages == 0 {
		return SwitchChoice{}, fmt.Errorf("catalog: the switch reported no physical front-panel ports on stack member 1")
	}
	var best *cand
	var pairNote string
	if fp.SKU != "" {
		if pr, ok := PairingFor(fp.SKU); !ok {
			pairNote = "SKU " + fp.SKU + " is not in the pairing table; matched by capability"
		} else {
			for _, c := range candidates() {
				if !codeIn(pr.Code, c.code) {
					continue
				}
				// The table itself says some rows must not be used for copper: the
				// model's slots are the wrong medium, so every copper port would
				// spill and its PoE would vanish. That is the table's own verdict.
				if fp.Access > 0 && strings.Contains(strings.ToLower(pr.LayoutDecision), "do not auto-map copper") {
					pairNote = fmt.Sprintf("the pairing table pairs %s %s with %s but says not to auto-map copper with that profile (%s); matched by capability", pr.Family, fp.SKU, pr.Model, pr.LayoutDecision)
					break
				}
				// The table decides the model, but never at the cost of ports: a
				// pairing that cannot show every real port is not used. A port
				// whose own medium is full spills onto a free slot of the other
				// medium (wrong speeds, to be advertised by hand, beats a lost port).
				if len(c.copper)+len(c.cage) < fp.Access+fp.Cages {
					pairNote = fmt.Sprintf("the pairing table pairs %s %s with %s, but that model has %d ports and this switch %d; a pairing that loses ports is not used, so it was matched by capability", pr.Family, fp.SKU, pr.Model, len(c.copper)+len(c.cage), fp.Access+fp.Cages)
					break
				}
				c := c
				best = &c
				pairNote = fmt.Sprintf("from the pairing table: %s %s -> %s (access: %s; uplinks: %s)", pr.Family, fp.SKU, pr.Model, pr.AccessFit, pr.UplinkFit)
				if pr.AccessPorts != 0 && pr.AccessPorts != fp.Access {
					pairNote += fmt.Sprintf("; the table lists %d access ports but this switch reports %d", pr.AccessPorts, fp.Access)
				}
				break
			}
			if best == nil && pairNote == "" {
				pairNote = "the pairing table names " + pr.Code + " for " + fp.SKU + " but the controller database has no such model; matched by capability"
			}
		}
	}
	pinned := best != nil
	var nearest *cand // best by the same score among models that would mix media
	for _, c := range candidates() {
		if pinned {
			break
		}
		c := c
		if len(c.copper)+len(c.cage) < fp.Access+fp.Cages {
			continue // would lose ports
		}
		// fewer spare ports is a closer match; cages weigh more than copper
		c.score = (len(c.copper) + len(c.cage) - fp.Access - fp.Cages) * 2
		if d := fp.Access - len(c.copper); d > 0 {
			c.score += d * 10 // spilled onto the other medium: right model for the ports, wrong media
		}
		if d := fp.Cages - len(c.cage); d > 0 {
			c.score += d * 10
		}
		if d := len(c.cage) - fp.Cages; d > 0 {
			c.score += d // spare cages weigh more than spare copper
		}
		if c.verified {
			c.score -= 4 // adopted on real hardware: preferred unless another model fits much better
		}
		if fp.PoE != nil {
			switch {
			case *fp.PoE && !c.poe:
				c.score += 20 // the switch powers devices; a persona that cannot show it would hide that
			case !*fp.PoE && c.poe:
				c.score += 6
			}
		}
		c.score += familyRank(c.code)
		if c.display == c.code {
			c.score += 5 // the database gives no product name: a person could not tell what it is
		}
		slot := &best
		if !opt.AllowMediumMismatch && (len(c.copper) < fp.Access || len(c.cage) < fp.Cages) {
			slot = &nearest
		}
		if *slot == nil || c.score < (*slot).score || (c.score == (*slot).score && c.code < (*slot).code) {
			*slot = &c
		}
	}
	if best == nil && nearest != nil {
		e := &MediumMismatchError{Access: fp.Access, Cages: fp.Cages, Model: nearest.display, Code: nearest.code}
		if n := ProductNameFor(nearest.code); e.Model == e.Code && n != "" {
			e.Model = n
		}
		isCopper := map[int]bool{}
		for _, i := range nearest.copper {
			isCopper[i] = true
		}
		for _, p := range assignPorts(layout, nearest.copper, nearest.cage) {
			switch {
			case p.Uplink && isCopper[p.Idx]:
				e.CagesAsCopper = append(e.CagesAsCopper, p.Native)
			case !p.Uplink && !isCopper[p.Idx]:
				e.CopperAsCages = append(e.CopperAsCages, p.Native)
			}
		}
		return SwitchChoice{}, e
	}
	if best == nil {
		return SwitchChoice{}, fmt.Errorf("catalog: no UniFi switch model has %d copper and %d cage ports; this switch is larger than anything the controller's hardware database lists", fp.Access, fp.Cages)
	}
	shown := best.display
	if shown == best.code {
		if n := ProductNameFor(best.code); n != "" {
			shown = n // the controller database has only the code: use the maintainer's table name
		}
	}
	p := unifi.FromProfile(shown, "usw", best.code, best.verified)
	pm := &render.PortMap{Persona: p.Name, RealModel: realModel}
	pm.Ports = assignPorts(layout, best.copper, best.cage)
	c := SwitchChoice{Persona: p, Map: pm, Verified: best.verified}
	if pairNote != "" {
		c.Notes = append(c.Notes, pairNote)
	}
	c.Notes = append(c.Notes, fmt.Sprintf("%d copper + %d cage ports matched to %s (%s)", fp.Access, fp.Cages, best.display, best.code))
	if !best.verified {
		c.Notes = append(c.Notes, "this model has not yet been adopted on real hardware by the project; it uses the controller database's layout")
	}
	if len(best.copper) < fp.Access || len(best.cage) < fp.Cages {
		c.Notes = append(c.Notes, "some ports sit on the other medium's slots, so their speeds, types and PoE capability on the controller are not the real ones")
	}
	if len(best.copper) > fp.Access || len(best.cage) > fp.Cages {
		c.Notes = append(c.Notes, "persona ports with no real counterpart are shown without state")
	}
	return c, nil
}

// familyRank prefers the product families that are current over legacy ones when
// several models fit equally well (an explicit, documented tie-break, not a
// guess about the switch): Pro Max, Enterprise, Lite/Standard, then the oldest.
func familyRank(code string) int {
	switch {
	case strings.HasPrefix(code, "USPM"), strings.HasPrefix(code, "US6"), strings.HasPrefix(code, "USWF"):
		return 0
	case strings.HasPrefix(code, "USL"), strings.HasPrefix(code, "USW"):
		return 1
	case strings.HasPrefix(code, "US"):
		return 2
	}
	return 3
}

// codeIn reports whether code is one of the controller codes in a pairing
// cell (some rows list alternatives as "A;B").
func codeIn(cell, code string) bool {
	for _, c := range strings.Split(cell, ";") {
		if strings.TrimSpace(c) == code {
			return true
		}
	}
	return false
}

// assignPorts places real ports on persona slots in order: access ports on
// copper slots, uplinks on cage slots, and a port whose medium is full on a
// free slot of the other medium. Only if both are exhausted is a port left
// unmapped.
func assignPorts(layout []model.PortSpec, copper, cage []int) []render.PortMapEntry {
	var out []render.PortMapEntry
	var acc, cag int
	for _, s := range layout {
		up := s.Kind == model.KindUplink
		switch {
		case up && cag < len(cage):
			out = append(out, render.PortMapEntry{Native: s.NativeID, Idx: cage[cag], Uplink: true})
			cag++
		case !up && acc < len(copper):
			out = append(out, render.PortMapEntry{Native: s.NativeID, Idx: copper[acc]})
			acc++
		}
	}
	// Spill pass: ports still unplaced take the other medium's free slots.
	placed := map[string]bool{}
	for _, e := range out {
		placed[e.Native] = true
	}
	for _, s := range layout {
		if placed[s.NativeID] {
			continue
		}
		if s.Kind == model.KindUplink && acc < len(copper) {
			out = append(out, render.PortMapEntry{Native: s.NativeID, Idx: copper[acc], Uplink: true})
			acc++
		} else if s.Kind != model.KindUplink && cag < len(cage) {
			out = append(out, render.PortMapEntry{Native: s.NativeID, Idx: cage[cag]})
			cag++
		}
	}
	return orderByRealPort(out, layout, copper)
}

// orderByRealPort lines the real ports up with the persona's used indexes in
// ascending order where that puts no more ports on the other medium's slots
// than the placement above did; otherwise the placement stands. Every port keeps
// a slot either way.
func orderByRealPort(out []render.PortMapEntry, layout []model.PortSpec, copper []int) []render.PortMapEntry {
	isCopper := map[int]bool{}
	for _, i := range copper {
		isCopper[i] = true
	}
	uplink := map[string]bool{}
	for _, s := range layout {
		uplink[s.NativeID] = s.Kind == model.KindUplink
	}
	wrong := func(es []render.PortMapEntry) int {
		n := 0
		for _, e := range es {
			if uplink[e.Native] == isCopper[e.Idx] {
				n++
			}
		}
		return n
	}
	idxs := make([]int, 0, len(out))
	byNative := map[string]render.PortMapEntry{}
	for _, e := range out {
		idxs = append(idxs, e.Idx)
		byNative[e.Native] = e
	}
	sort.Ints(idxs)
	var re []render.PortMapEntry
	for _, s := range layout {
		if e, ok := byNative[s.NativeID]; ok {
			e.Idx = idxs[len(re)]
			e.Uplink = uplink[e.Native]
			re = append(re, e)
		}
	}
	if len(re) != len(out) || wrong(re) > wrong(out) {
		return out
	}
	return re
}
