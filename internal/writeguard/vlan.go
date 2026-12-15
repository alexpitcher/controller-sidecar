package writeguard

// VLAN lifecycle and port VLAN membership on the real CX (owner-approved
// experimental scope, 2026-12-06: "can create vlans tag them ... go nuts" on
// the two named client ports and on down ports). Guard rails that hold whatever is
// asked:
//   - only VLAN ids 3900-3999 named hpen-* can be created or deleted, and a
//     VLAN is deleted only if it exists, is named hpen-*, and no port uses it;
//   - a port may only be given one of those test VLANs (never a production
//     VLAN), and only if the port is in the policy's allowed set (never
//     1/1/25-28 or the AP's port unless the operator names it);
//   - every change records the exact previous values, is verified by read-back
//     and reverted on failure with its own context; the audit trail fails
//     closed exactly as for the other writers.
//
// UNVERIFIED on real firmware: the JSON form of a VLAN reference in a Port
// PATCH (a map {"<id>": "<uri>"} versus a plain URI string). The writer copies
// the form it READ from the port, and verification by read-back catches a form
// the switch does not accept.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// VLANOp creates or deletes one test VLAN.
type VLANOp struct {
	Action string // "create" | "delete"
	ID     int
	Name   string // create only; must start with hpen-
}

func (o VLANOp) String() string { return fmt.Sprintf("vlan %s %d %q", o.Action, o.ID, o.Name) }

// ValidateVLAN is the allowlist check for VLAN lifecycle operations.
func ValidateVLAN(o VLANOp) error { return DefaultPolicy().ValidateVLAN(o) }

// ValidateVLAN is the allowlist check under this policy's scope.
func (p Policy) ValidateVLAN(o VLANOp) error {
	if sc := p.scope(); !sc.VLANOK(o.ID) {
		return fmt.Errorf("%w: VLAN %d is outside what this switch may use (%d-%d)", ErrDenied, o.ID, sc.VLANMin, sc.VLANMax)
	}
	switch o.Action {
	case "create":
		if !strings.HasPrefix(o.Name, connector.VLANPrefix) || len(o.Name) > 32 {
			return fmt.Errorf("%w: a test VLAN name must start with %q and be at most 32 bytes", ErrDenied, connector.VLANPrefix)
		}
	case "delete":
	default:
		return fmt.Errorf("%w: VLAN action %q", ErrDenied, o.Action)
	}
	return nil
}

// VLANResult is the outcome of one VLAN operation.
type VLANResult struct {
	Op VLANOp
	// Existed and BeforeName are what was read before deciding (for the
	// operator's output; they change no decision).
	Existed    bool
	BeforeName string
	// AlreadyPresent: a create found the VLAN on the switch. The caller still gets
	// Err (the VLAN is not touched), but the audit trail records a VLAN that is
	// present, not an error.
	AlreadyPresent bool
	DryRun         bool
	Applied        bool
	Verified       bool
	Reverted       bool
	Err            error
}

func (w *Writer) recordVLAN(phase string, r VLANResult) error {
	e := map[string]any{"phase": phase, "target": "cx-vlan", "action": r.Op.Action, "vlan": r.Op.ID, "name": r.Op.Name,
		"dry_run": r.DryRun, "applied": r.Applied, "verified": r.Verified, "reverted": r.Reverted}
	switch {
	case r.AlreadyPresent:
		// The read confirmed what a create asks for: the VLAN is there. Nothing was
		// refused that anyone has to act on, so it must not read as an error.
		e["already_present"], e["verified"], e["note"] = true, true, r.Err.Error()
	case r.Err != nil:
		e["error"] = r.Err.Error()
	}
	return w.auditor().append(e)
}

// DoVLAN creates or deletes a test VLAN. Create is reverted by delete when its
// verification fails.
func (w *Writer) DoVLAN(ctx context.Context, o VLANOp, dryRun bool) (res VLANResult) {
	res = VLANResult{Op: o, DryRun: dryRun}
	defer func() {
		if dryRun {
			w.recordVLAN("dry-run", res)
			return
		}
		if res.AlreadyPresent {
			return // routine: the VLAN is already there; nothing happened, nothing to audit
		}
		if err := w.recordVLAN("result", res); err != nil {
			w.auditor().halt()
			res.Err = errJoin(res.Err, fmt.Errorf("%w: the result could NOT be recorded; writer halted", err))
		}
	}()
	if err := w.Policy.ValidateVLAN(o); err != nil {
		res.Err = err
		return
	}
	if !dryRun {
		a := w.auditor()
		if a.isHalted() {
			res.Err = fmt.Errorf("%w: a previous result could not be recorded; writer halted", ErrAudit)
			return
		}
		if err := a.preflight(); err != nil {
			res.Err = err
			return
		}
	}
	curName, exists, err := w.vw().ReadVLAN(ctx, o.ID)
	if err != nil {
		res.Err = fmt.Errorf("cannot read VLAN %d, not writing: %w", o.ID, err)
		return
	}
	res.Existed, res.BeforeName = exists, curName
	switch o.Action {
	case "create":
		if exists {
			res.AlreadyPresent = true
			res.Err = fmt.Errorf("VLAN %d already exists (name %q): refusing to touch it", o.ID, curName)
			return
		}
	case "delete":
		if !exists {
			res.Err = fmt.Errorf("VLAN %d does not exist: nothing to delete", o.ID)
			return
		}
		if !strings.HasPrefix(curName, connector.VLANPrefix) {
			res.Err = fmt.Errorf("%w: VLAN %d is named %q, not %s*: this project did not create it", ErrDenied, o.ID, curName, connector.VLANPrefix)
			return
		}
		users, err := w.vw().VLANUsers(ctx, o.ID)
		if err != nil {
			res.Err = fmt.Errorf("cannot read port configuration to prove no port uses VLAN %d, not deleting: %w", o.ID, err)
			return
		}
		if len(users) > 0 {
			sort.Strings(users)
			res.Err = fmt.Errorf("port %s still uses VLAN %d: remove it from the port first", users[0], o.ID)
			return
		}
	}
	if dryRun {
		return
	}
	if err := w.recordVLAN("intent", res); err != nil {
		res.Err = fmt.Errorf("%w: intent record not written, nothing was changed", err)
		return
	}
	switch o.Action {
	case "create":
		if err := w.vw().CreateVLAN(ctx, o.ID, o.Name); err != nil {
			res.Err = err
			w.vlanCleanup(&res)
			return
		}
		res.Applied = true
		n, ok, err := w.vw().ReadVLAN(ctx, o.ID)
		if err != nil || !ok || n != o.Name {
			res.Err = errors.New("verification failed: the VLAN does not read back with the requested name")
			w.vlanCleanup(&res)
			return
		}
		res.Verified = true
	case "delete":
		if err := w.vw().DeleteVLAN(ctx, o.ID); err != nil {
			res.Err = err
			return
		}
		res.Applied = true
		if _, ok, err := w.vw().ReadVLAN(ctx, o.ID); err != nil || ok {
			res.Err = errors.New("verification failed: the VLAN still exists after the delete")
			return
		}
		res.Verified = true
	}
	return
}

// vlanCleanup removes a half-created test VLAN with its own bounded context.
func (w *Writer) vlanCleanup(res *VLANResult) {
	ctx, cancel := context.WithTimeout(context.Background(), recoveryTimeout)
	defer cancel()
	if _, ok, err := w.vw().ReadVLAN(ctx, res.Op.ID); err != nil || !ok {
		return // nothing was created (or cannot tell)
	}
	if err := w.vw().DeleteVLAN(ctx, res.Op.ID); err != nil {
		res.Err = errJoin(res.Err, fmt.Errorf("removing the half-created VLAN %d FAILED: %v (remove it by hand)", res.Op.ID, err))
		return
	}
	if _, ok, err := w.vw().ReadVLAN(ctx, res.Op.ID); err == nil && !ok {
		res.Reverted = true
	}
}

// ---- port membership ----

// PortVLANOp puts one TEST VLAN on one allowed port, untagged (access) or as a
// tagged trunk member next to the port's existing native VLAN.
type PortVLANOp struct {
	Port string
	Mode string // "access" | "trunk-add" | "trunk-remove"
	VLAN int
}

func (o PortVLANOp) String() string { return fmt.Sprintf("port %s vlan %s %d", o.Port, o.Mode, o.VLAN) }

// ValidatePortVLAN is the allowlist check: a test VLAN, an allowed port.
func (p Policy) ValidatePortVLAN(o PortVLANOp) error {
	if err := p.checkPort(o.Port); err != nil {
		return err
	}
	if sc := p.scope(); !sc.PortVLANOK(o.VLAN) {
		return fmt.Errorf("%w: VLAN %d is outside what this switch may use (%d-%d)", ErrDenied, o.VLAN, sc.VLANMin, sc.VLANMax)
	}
	if o.Mode != "access" && o.Mode != "trunk-add" && o.Mode != "trunk-remove" {
		return fmt.Errorf("%w: mode %q (access, trunk-add or trunk-remove)", ErrDenied, o.Mode)
	}
	return nil
}

// PortVLANResult is the outcome of one port VLAN operation.
type PortVLANResult struct {
	Op              PortVLANOp
	DryRun          bool
	Applied         bool
	Verified        bool
	RevertAttempted bool
	Reverted        bool
	Err             error
	// BeforeRead, BeforeNative and BeforeTagged are the port's membership as
	// read before deciding (for the operator's output; they change no decision).
	BeforeRead   bool
	BeforeNative int
	BeforeTagged []int

	before map[string]json.RawMessage // the three VLAN properties exactly as read
}

func (w *Writer) recordPortVLAN(phase string, r PortVLANResult) error {
	e := map[string]any{"phase": phase, "target": "cx-port-vlan", "port": r.Op.Port, "mode": r.Op.Mode, "vlan": r.Op.VLAN,
		"dry_run": r.DryRun, "applied": r.Applied, "verified": r.Verified, "revert_attempted": r.RevertAttempted, "reverted": r.Reverted}
	if r.Err != nil {
		e["error"] = r.Err.Error()
	}
	return w.auditor().append(e)
}

// vw is the transport the guard reads and writes VLANs through.
func (w *Writer) vw() connector.VLANWriter {
	if w.VV != nil {
		return w.VV
	}
	return noTransport{}
}

// DoPortVLAN applies one membership change with exact before-values, read-back
// verification and verified revert on failure.
func (w *Writer) DoPortVLAN(ctx context.Context, o PortVLANOp, dryRun bool) (res PortVLANResult) {
	res = PortVLANResult{Op: o, DryRun: dryRun}
	defer func() {
		if dryRun {
			w.recordPortVLAN("dry-run", res)
			return
		}
		if err := w.recordPortVLAN("result", res); err != nil {
			w.auditor().halt()
			res.Err = errJoin(res.Err, fmt.Errorf("%w: the result could NOT be recorded; writer halted", err))
		}
	}()
	if err := w.Policy.ValidatePortVLAN(o); err != nil {
		res.Err = err
		return
	}
	if !dryRun {
		a := w.auditor()
		if a.isHalted() {
			res.Err = fmt.Errorf("%w: a previous result could not be recorded; writer halted", ErrAudit)
			return
		}
		if err := a.preflight(); err != nil {
			res.Err = err
			return
		}
	}
	if _, ok, err := w.vw().ReadVLAN(ctx, o.VLAN); err != nil || !ok {
		if err != nil {
			res.Err = fmt.Errorf("VLAN %d cannot be read, not writing: %w", o.VLAN, err)
		} else {
			res.Err = fmt.Errorf("VLAN %d does not exist (create it first)", o.VLAN)
		}
		return
	}
	cur, err := w.vw().ReadPortVLAN(ctx, o.Port)
	if err != nil {
		res.Err = fmt.Errorf("cannot read port %s, not writing: %w", o.Port, err)
		return
	}
	res.before = cur.Saved
	res.BeforeRead, res.BeforeNative, res.BeforeTagged = true, cur.Native, append([]int(nil), cur.Tagged...)
	if w.vw().PlanPortVLAN(cur, o.Mode, o.VLAN) {
		res.Verified = true // already true: nothing to write, nothing to undo
		return
	}
	if dryRun {
		return
	}
	if err := w.recordPortVLAN("intent", res); err != nil {
		res.Err = fmt.Errorf("%w: intent record not written, nothing was changed", err)
		return
	}
	if err := w.vw().ApplyPortVLAN(ctx, o.Port, cur, o.Mode, o.VLAN); err != nil {
		res.Err = err
		w.revertPortVLAN(&res)
		return
	}
	res.Applied = true
	got, err := w.vw().ReadPortVLAN(ctx, o.Port)
	if err != nil {
		res.Err = fmt.Errorf("verification failed: %w", err)
		w.revertPortVLAN(&res)
		return
	}
	if !w.vw().PortVLANApplied(got, o.Mode, o.VLAN) {
		switch o.Mode {
		case "access":
			res.Err = errors.New("verification failed: the port does not read back as access (or native on a trunk port) in the requested VLAN (the switch may want the other reference form)")
		case "trunk-remove":
			res.Err = errors.New("verification failed: the VLAN is still a trunk member on read-back")
		default:
			res.Err = errors.New("verification failed: the VLAN is not a trunk member on read-back")
		}
		w.revertPortVLAN(&res)
		return
	}
	res.Verified = true
	return
}

// revertPortVLAN restores the saved properties exactly as they were read and
// marks the result reverted only after a read-back agrees.
func (w *Writer) revertPortVLAN(res *PortVLANResult) {
	ctx, cancel := context.WithTimeout(context.Background(), recoveryTimeout)
	defer cancel()
	res.RevertAttempted = true
	if err := w.vw().RestorePortVLAN(ctx, res.Op.Port, res.before); err != nil {
		res.Err = errJoin(res.Err, fmt.Errorf("the revert FAILED: %v (fix port %s by hand)", err, res.Op.Port))
		return
	}
	got, err := w.vw().ReadPortVLAN(ctx, res.Op.Port)
	if err != nil {
		res.Err = errJoin(res.Err, fmt.Errorf("the revert was sent but cannot be read back (fix port %s by hand)", res.Op.Port))
		return
	}
	if !w.vw().PortVLANRestored(got, res.before) {
		res.Err = errJoin(res.Err, fmt.Errorf("the revert was sent but the read-back does not match (fix port %s by hand)", res.Op.Port))
		return
	}
	res.Reverted = true
}

// RevertPortVLAN restores a previously applied operation (verified).
func (w *Writer) RevertPortVLAN(ctx context.Context, r PortVLANResult) PortVLANResult {
	out := r
	out.Err, out.Reverted = nil, false
	w.revertPortVLAN(&out)
	out.DryRun = false
	if err := w.recordPortVLAN("revert", out); err != nil {
		w.auditor().halt()
		out.Err = errJoin(out.Err, fmt.Errorf("%w: the revert result could not be recorded", err))
	}
	return out
}

// Before returns the three VLAN properties exactly as they were read before the
// change, for a persisted pending-revert record.
func (r PortVLANResult) Before() map[string]json.RawMessage { return r.before }

// RestoreResult rebuilds a result from a persisted record so RevertPortVLAN can
// restore a port after the process that changed it died.
func RestoreResult(op PortVLANOp, before map[string]json.RawMessage) PortVLANResult {
	return PortVLANResult{Op: op, Applied: true, before: before}
}
