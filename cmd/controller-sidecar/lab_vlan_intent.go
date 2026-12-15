package main

// Managed VLANs: the 11.1.61 controller's switch.vlan.* / switch.port.*.pvid /
// switch.vlan.N.port.P.mode lines (internal/vlanintent) become CX VLAN creates,
// port access/trunk memberships and restores through internal/writeguard, only
// in the reserved test VLAN range. The first text is a baseline.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/alexpitcher/controller-sidecar/internal/render"
	"github.com/alexpitcher/controller-sidecar/internal/vlanintent"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

type vlanWriter interface {
	DoVLAN(ctx context.Context, o writeguard.VLANOp, dryRun bool) writeguard.VLANResult
	DoPortVLAN(ctx context.Context, o writeguard.PortVLANOp, dryRun bool) writeguard.PortVLANResult
	RevertPortVLAN(ctx context.Context, r writeguard.PortVLANResult) writeguard.PortVLANResult
}

type vlanHandler struct {
	w     vlanWriter
	pm    *render.PortMap
	apply bool
	logf  func(string, ...any)

	path   string // persisted baseline and pre-change values (0600); empty = memory only
	mu     sync.Mutex
	prev   *vlanintent.State
	first  map[string]writeguard.PortVLANResult // CX port -> result holding the pre-change values
	counts map[string]int

	inRange    func(int) bool // VLAN ids this switch's scope allows; nil = the test range
	reconcile  bool           // lab-owned switch: the first observation is applied, not just recorded
	known      map[int]bool   // VLANs this process has confirmed exist on the switch
	dryCreated map[int]bool   // VLANs a dry run would have created (they are still absent)
	member     func(int) bool // reserved VLANs a port may still be on (the management VLAN): the switch's own, never created here
	reconciled bool
	// uplinkWritable lets a lab-owned switch write persona "uplink" (cage) ports that
	// its scope allows; nil keeps them refused.
	uplinkWritable func(native string) bool
}

func newVLANHandler(w vlanWriter, pm *render.PortMap, apply bool, logf func(string, ...any)) *vlanHandler {
	return &vlanHandler{w: w, pm: pm, apply: apply, logf: logf, first: map[string]writeguard.PortVLANResult{}, counts: map[string]int{}, known: map[int]bool{}, dryCreated: map[int]bool{}}
}

// persisted is what survives a restart: the last desired state (so changes made
// while the service was down are applied, not swallowed as a new baseline) and,
// per CX port, the exact pre-change values so a later restore still works.
type persisted struct {
	Prev  *vlanintent.State           `json:"prev"`
	First map[string]persistedRestore `json:"first"`
}

type persistedRestore struct {
	Op     writeguard.PortVLANOp      `json:"op"`
	Before map[string]json.RawMessage `json:"before"`
}

func (h *vlanHandler) load() {
	if h.path == "" {
		return
	}
	b, err := os.ReadFile(h.path)
	if err != nil {
		return
	}
	var p persisted
	if json.Unmarshal(b, &p) != nil {
		return
	}
	if p.Prev != nil { // nil: no baseline, only pre-change values (forgetLocked)
		if p.Prev.VLANs == nil {
			p.Prev.VLANs = map[int]bool{}
		}
		if p.Prev.Ports == nil {
			p.Prev.Ports = map[int]vlanintent.Port{}
		}
		h.prev = p.Prev
	}
	for port, r := range p.First {
		h.first[port] = writeguard.RestoreResult(r.Op, r.Before)
	}
}

// saveLocked writes the state; the caller holds h.mu. A dry run writes nothing
// to the switch, so it does not record the controller's state as acted on
// either: the next start then sees the same difference this one reported
// (issue #14).
func (h *vlanHandler) saveLocked() {
	if h.path == "" || h.prev == nil || !h.apply {
		return
	}
	h.writeLocked()
}

// forgetLocked drops the remembered controller state, in memory and on disk, in
// either mode; the pre-change values kept for a later restore stay.
func (h *vlanHandler) forgetLocked() {
	h.prev = nil
	if h.path == "" {
		return
	}
	if _, err := os.Stat(h.path); err == nil {
		h.writeLocked()
	}
}

func (h *vlanHandler) writeLocked() {
	p := persisted{Prev: h.prev, First: map[string]persistedRestore{}}
	for port, r := range h.first {
		p.First[port] = persistedRestore{Op: r.Op, Before: r.Before()}
	}
	b, _ := json.Marshal(p)
	tmp := h.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, h.path)
	}
}

func (h *vlanHandler) Counts() map[string]int {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]int{}
	for k, v := range h.counts {
		out[k] = v
	}
	return out
}

func (h *vlanHandler) bump(k string) { h.mu.Lock(); h.counts[k]++; h.mu.Unlock() }

func (h *vlanHandler) native(idx int) (string, bool) {
	for _, e := range h.pm.Ports {
		if e.Idx == idx && (!e.Uplink || (h.uplinkWritable != nil && h.uplinkWritable(e.Native))) && e.Native != "" {
			return e.Native, true
		}
	}
	return "", false
}

func (h *vlanHandler) handle(ctx context.Context, text string) {
	cur := vlanintent.Parse(text, h.inRange)
	h.mu.Lock()
	prev := h.prev
	if h.reconcile && !h.reconciled && cur.Seen {
		// Once per process on a lab-owned switch: compare against nothing, so what the
		// controller holds is made true on the switch even if an earlier build (or a
		// failed write) left the saved state claiming it was done. The writes are
		// idempotent and verified by read-back (P3).
		prev = nil
		h.reconciled = true
	}
	h.prev = &cur
	h.saveLocked()
	h.mu.Unlock()
	if prev == nil && h.reconcile && cur.Seen {
		// A lab-owned switch is meant to mirror the controller: what the controller
		// already had when we started is created on the switch too (W7).
		prev = &vlanintent.State{VLANs: map[int]bool{}, Ports: map[int]vlanintent.Port{}, Seen: true}
		h.logf("vlan intent: reconciling %d VLAN(s) and %d port(s) the controller already had onto this lab-owned switch", len(cur.VLANs), len(cur.Ports))
	}
	if prev == nil {
		h.logf("vlan intent: baseline taken (%d test VLAN(s), %d port(s)); nothing is written for existing state", len(cur.VLANs), len(cur.Ports))
		return
	}
	// A VLAN the controller wants on a port that is outside what this tool may write
	// is never written; say so once, when it changes (the maintainer's real VLANs are all
	// outside the range, so this is not repeated on every push).
	for p, what := range cur.Outside {
		if prev.Outside[p] != what {
			h.bump("ignored")
			h.logf("vlan intent: ignored: port %d wants VLAN %s, which is outside the range this tool may write; nothing written for it", p, what)
		}
	}
	for _, p := range vlanintent.Removed(*prev, cur) {
		h.logf("vlan intent: port %d lost a test VLAN while keeping others: restoring the port, then applying what it still has", p)
	}
	for _, op := range vlanintent.Diff(*prev, cur) {
		h.exec(ctx, op)
	}
}

// ensureVLAN makes sure a VLAN exists on the switch before a port is put on it:
// a VLAN the controller already had when we started was never created by us (W7).
// An "already exists" answer is success. It returns false when the VLAN could not
// be ensured, after logging why.
func (h *vlanHandler) ensureVLAN(ctx context.Context, id int, dry bool) bool {
	h.mu.Lock()
	known := h.known[id]
	h.mu.Unlock()
	if known || (h.member != nil && h.member(id)) {
		return true
	}
	r := h.w.DoVLAN(ctx, writeguard.VLANOp{Action: "create", ID: id, Name: fmt.Sprintf("hpen-unifi-%d", id)}, dry)
	if r.Err != nil && !isAlreadyThere(r.Err) {
		h.bump("failed")
		h.logf("vlan intent: FAILED ensuring VLAN %d exists before using it: %v", id, r.Err)
		return false
	}
	h.mu.Lock()
	if dry {
		if r.Err == nil {
			h.dryCreated[id] = true // a dry run would have created it: it is still absent
		}
	} else {
		h.known[id] = true
	}
	h.mu.Unlock()
	return true
}

func isAlreadyThere(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "already exist") || strings.Contains(s, "exists")
}

func (h *vlanHandler) exec(ctx context.Context, op vlanintent.Op) {
	dry := !h.apply
	if op.VLAN != 0 && h.inRange != nil && !h.inRange(op.VLAN) {
		// Saved state from a wider scope (an earlier lab-owned run) must never make this
		// scope ask for a VLAN it may not touch (lab H1, 17:27Z).
		h.bump("ignored")
		h.logf("vlan intent: ignored %s: VLAN %d is outside the range this tool may write", op, op.VLAN)
		return
	}
	report := func(what string, err error, applied bool) {
		switch {
		case err != nil:
			h.bump("failed")
			h.logf("vlan intent: FAILED %s: %v", what, err)
		case dry:
			h.bump("dry_run")
			h.logf("vlan intent: DRY RUN %s; run with -cx-writes-apply to write", what)
		default:
			h.bump("applied")
			h.logf("vlan intent: APPLIED %s verified by read-back", what)
		}
	}
	switch op.Kind {
	case "vlan-create":
		r := h.w.DoVLAN(ctx, writeguard.VLANOp{Action: "create", ID: op.VLAN, Name: fmt.Sprintf("hpen-unifi-%d", op.VLAN)}, dry)
		if r.Err != nil && isAlreadyThere(r.Err) {
			// It exists, which is what the controller wants (A4); a restart or a VLAN made
			// by an earlier run must not be a failure.
			h.mu.Lock()
			h.known[op.VLAN] = true
			h.mu.Unlock()
			h.bump("ignored") // counted like every other item found already in place
			h.logf("vlan intent: %s: VLAN already on the switch, nothing to do", op)
			return
		}
		if r.Err == nil && !dry {
			h.mu.Lock()
			h.known[op.VLAN] = true
			h.mu.Unlock()
		}
		if r.Err == nil && dry {
			h.mu.Lock()
			h.dryCreated[op.VLAN] = true
			h.mu.Unlock()
		}
		report(op.String(), r.Err, r.Applied)
	case "vlan-delete":
		h.mu.Lock()
		pending := dry && h.dryCreated[op.VLAN]
		delete(h.dryCreated, op.VLAN)
		h.mu.Unlock()
		if pending {
			// the VLAN exists only as this dry run's unapplied create: the
			// switch has nothing to delete, and saying FAILED would mislead
			h.bump("dry_run")
			h.logf("vlan intent: DRY RUN %s (the VLAN itself was only created in this dry run); run with -cx-writes-apply to write", op)
			return
		}
		r := h.w.DoVLAN(ctx, writeguard.VLANOp{Action: "delete", ID: op.VLAN}, dry)
		report(op.String(), r.Err, r.Applied)
	case "port-access", "port-trunk-add", "port-trunk-remove":
		port, ok := h.native(op.Port)
		if !ok {
			h.bump("ignored")
			h.logf("vlan intent: ignored: persona port %d is unmapped or an uplink; never written", op.Port)
			return
		}
		mode := "access"
		switch op.Kind {
		case "port-trunk-add":
			mode = "trunk-add"
		case "port-trunk-remove":
			mode = "trunk-remove"
		}
		if mode != "trunk-remove" && !h.ensureVLAN(ctx, op.VLAN, dry) {
			return
		}
		h.mu.Lock()
		pending := dry && h.dryCreated[op.VLAN]
		h.mu.Unlock()
		if pending {
			// the VLAN exists only in this dry run, so the switch cannot be asked
			// about the port's membership in it
			h.bump("dry_run")
			h.logf("vlan intent: DRY RUN %s (the VLAN itself would be created first); run with -cx-writes-apply to write", op)
			return
		}
		r := h.w.DoPortVLAN(ctx, writeguard.PortVLANOp{Port: port, Mode: mode, VLAN: op.VLAN}, dry)
		switch {
		case r.Err == nil && !r.Applied && r.Verified:
			h.bump("ignored")
			h.logf("vlan intent: %s already in place, nothing written", op)
		case r.Err != nil && errors.Is(r.Err, writeguard.ErrDenied):
			h.bump("ignored")
			h.logf("vlan intent: ignored %s: %v", op, r.Err)
		default:
			report(op.String(), r.Err, r.Applied)
		}
		if r.Err == nil && !dry {
			h.mu.Lock()
			if _, had := h.first[port]; !had { // keep the earliest: the state before this tool touched the port
				h.first[port] = r
				h.saveLocked()
			}
			h.mu.Unlock()
		}
	case "port-restore":
		port, ok := h.native(op.Port)
		if !ok {
			return
		}
		h.mu.Lock()
		saved, had := h.first[port]
		h.mu.Unlock()
		if !had {
			h.bump("ignored")
			h.logf("vlan intent: ignored: no saved pre-change state for port %s (not changed by this process); not restored", port)
			return
		}
		if dry {
			h.bump("dry_run")
			h.logf("vlan intent: DRY RUN %s; run with -cx-writes-apply to write", op)
			return
		}
		r := h.w.RevertPortVLAN(ctx, saved)
		if r.Err == nil && r.Reverted {
			h.mu.Lock()
			delete(h.first, port)
			h.saveLocked()
			h.mu.Unlock()
		}
		if r.Err == nil && !r.Reverted {
			r.Err = fmt.Errorf("revert not confirmed by read-back")
		}
		report(op.String(), r.Err, true)
	}
}
