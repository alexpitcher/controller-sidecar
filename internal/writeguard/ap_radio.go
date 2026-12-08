package writeguard

// AP radio write (owner-approved 2026-12-06): ONE setting of ONE band per
// operation: channel, power, bandwidth or disabled. Rules from the maintainer and
// from the Mist API findings (docs/13):
//
//   - "auto" means LEAVE ALONE: a request for auto/null is refused here, never
//     written. (The mapping from UniFi reads its auto as "no instruction"; going
//     back to auto restores the value this tool replaced, from the journal.)
//   - the whole radio_config object is read, ONE leaf is changed, and the whole
//     object is written (the spec does not say whether nested objects merge);
//   - if the AP is managed by RRM (rrm_managed or full_automatic_rrm) manual
//     values are ignored by the AP, so the write is refused;
//   - a device-level radio_config overrides the site and cannot be deleted
//     through the API, so with none present the write is refused unless the
//     operator explicitly accepts the leftover override;
//   - audit and recovery follow the same fail-closed rules as the LED writer.

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// RadioOp is one requested radio change.
type RadioOp struct {
	Band    string // "24", "5" or "6"
	Setting string // "channel", "power", "bandwidth", "disabled"
	Value   string // integer, or "true"/"false" for disabled
}

func (o RadioOp) String() string {
	return fmt.Sprintf("ap radio band %s %s=%q", o.Band, o.Setting, o.Value)
}

var radioBandKey = map[string]string{"24": "band_24", "5": "band_5", "6": "band_6"}

// ValidateRadio is the allowlist check. "auto" is refused on purpose.
func ValidateRadio(o RadioOp) error {
	if _, ok := radioBandKey[o.Band]; !ok {
		return fmt.Errorf("%w: band %q (24, 5 or 6)", ErrDenied, o.Band)
	}
	n, err := strconv.Atoi(o.Value)
	if o.Value == "auto" && (o.Setting == "channel" || o.Setting == "power") {
		return nil // clears the device-level leaf (null): the AP goes back to the RF template / device profile
	}
	switch o.Setting {
	case "channel":
		lo, hi := 1, 233
		switch o.Band {
		case "24":
			lo, hi = 1, 13
		case "5":
			lo, hi = 36, 165
		}
		if err != nil || n < lo || n > hi {
			return fmt.Errorf("%w: channel %q is not an integer %d..%d for band %s (\"auto\" is refused: auto means leave the AP alone)", ErrDenied, o.Value, lo, hi, o.Band)
		}
	case "power":
		if err != nil || n < 0 || n > 25 {
			return fmt.Errorf("%w: power %q is not an integer 0..25 dBm (\"auto\" is refused: auto means leave the AP alone)", ErrDenied, o.Value)
		}
	case "bandwidth":
		ok := n == 20 || n == 40 || (o.Band != "24" && (n == 80 || n == 160)) || (o.Band == "5" && n == 240) || (o.Band == "6" && n == 320)
		if err != nil || !ok {
			return fmt.Errorf("%w: bandwidth %q is not valid for band %s (20/40; 80 and 160 on 5 and 6; 240 on 5; 320 on 6)", ErrDenied, o.Value, o.Band)
		}
	case "disabled":
		if o.Value != "true" && o.Value != "false" {
			return fmt.Errorf("%w: disabled must be true or false", ErrDenied)
		}
	default:
		return fmt.Errorf("%w: radio setting %q is not allowlisted (channel, power, bandwidth, disabled)", ErrDenied, o.Setting)
	}
	return nil
}

// RadioResult is the outcome of one radio operation.
type RadioResult struct {
	Op              RadioOp
	Before          string // the leaf's previous value, or "(none)"
	HadRadioConfig  bool
	DryRun          bool
	Applied         bool
	Verified        bool
	Reverted        bool
	OthersUnchanged bool
	OverrideLeft    bool
	AlreadySet      bool
	BackupFile      string
	Err             error

	before connector.RadioState // the radio setting as read before the write
}

// RadioWriter writes through a Mist client created with Options.AllowRadioWrite.
type RadioWriter struct {
	// R is the vendor transport; required.
	R                  connector.RadioWriter
	Audit              string
	Backup             string
	AcceptOverrideLeft bool // the maintainer accepts a device-level radio_config the API cannot remove
	aud                *auditor
	mu                 sync.Mutex
}

var errRadioRRM = errors.New("refusing: this AP is managed by RRM (rrm_managed or full_automatic_rrm is true), so the AP ignores manual radio values; nothing was written")

func (w *RadioWriter) auditor() *auditor {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.aud == nil {
		w.aud = &auditor{path: w.Audit}
	}
	return w.aud
}

func (w *RadioWriter) record(phase string, r RadioResult) error {
	e := map[string]any{"phase": phase, "target": "ap-radio", "band": r.Op.Band, "setting": r.Op.Setting, "value": r.Op.Value,
		"before": r.Before, "had_radio_config": r.HadRadioConfig, "dry_run": r.DryRun, "applied": r.Applied, "verified": r.Verified,
		"reverted": r.Reverted, "others_unchanged": r.OthersUnchanged, "override_left": r.OverrideLeft, "already_set": r.AlreadySet}
	if r.Err != nil {
		e["error"] = r.Err.Error()
	}
	return w.auditor().append(e)
}

func (w *RadioWriter) saveBackup(d any) (string, error) {
	a := &APWriter{Backup: w.Backup}
	return a.saveBackup(d)
}

// rw is the transport the guard writes the radio through.
func (w *RadioWriter) rw() connector.RadioWriter { return w.R }

// Do validates and (unless dryRun) applies one radio operation.
func (w *RadioWriter) Do(ctx context.Context, o RadioOp, dryRun bool) (res RadioResult) {
	if w.R == nil {
		return RadioResult{Op: o, DryRun: dryRun, Err: ErrNoTransport}
	}
	res = RadioResult{Op: o, DryRun: dryRun}
	defer func() {
		if dryRun {
			w.record("dry-run", res)
			return
		}
		if err := w.record("result", res); err != nil {
			w.auditor().halt()
			res.Err = errJoin(res.Err, fmt.Errorf("%w: the result of this operation could NOT be recorded; this writer is halted", err))
		}
	}()
	if err := ValidateRadio(o); err != nil {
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
	before, err := w.rw().ReadRadio(ctx, o.Band, o.Setting)
	if err != nil {
		res.Err = fmt.Errorf("cannot read the AP's configuration, not writing: %w", err)
		return
	}
	res.before, res.HadRadioConfig = before, before.Explicit
	if before.Managed {
		res.Err = errRadioRRM
		return
	}
	res.Before = "(none)"
	if before.HasValue {
		res.Before = before.Value
	}
	already, needsOverride, planErr := w.rw().PlanRadio(before, o.Band, o.Setting, o.Value)
	if already {
		res.AlreadySet, res.OthersUnchanged = true, true
		return // nothing to do
	}
	if needsOverride && !w.AcceptOverrideLeft {
		res.Err = errors.New("refusing: the AP has no device-level value for this setting; writing one creates an override that the vendor API cannot delete (it can only be set back to a neutral value). " +
			"If the maintainer accepts that, pass -accept-radio-override; nothing was written")
		return
	}
	if planErr != nil {
		res.Err = planErr
		return
	}
	if dryRun {
		return
	}
	if p, err := w.saveBackup(before.Snapshot); err != nil {
		res.Err = fmt.Errorf("cannot save the pre-write backup, not writing: %w", err)
		return
	} else {
		res.BackupFile = p
	}
	if err := w.record("intent", res); err != nil {
		res.Err = fmt.Errorf("%w: intent record not written, nothing was changed", err)
		return
	}
	if err := w.rw().ApplyRadio(ctx, before, o.Band, o.Setting, o.Value); err != nil {
		res.Err = err
		w.restore(&res)
		return
	}
	res.Applied = true
	after, err := w.rw().ReadRadio(ctx, o.Band, o.Setting)
	if err != nil {
		res.Err = fmt.Errorf("verification failed: %w", err)
		w.restore(&res)
		return
	}
	if bad := w.rw().OthersChanged(before, after); len(bad) > 0 {
		res.Err = fmt.Errorf("verification failed: the write changed other device settings %v; use the backup file to repair them", bad)
		w.restore(&res)
		return
	}
	res.OthersUnchanged = true
	if !w.rw().RadioApplied(after, before, o.Band, o.Setting, o.Value) {
		res.Err = errors.New("verification failed: the read-back radio_config is not what was written")
		w.restore(&res)
		return
	}
	res.Verified, res.OverrideLeft = true, needsOverride
	return
}

// restore puts the radio setting back to what it was.
func (w *RadioWriter) restore(res *RadioResult) {
	left, err := w.rw().RestoreRadio(context.Background(), res.before, res.Op.Band, res.Op.Setting)
	if err != nil {
		res.Err = errJoin(res.Err, err)
		return
	}
	res.Reverted, res.OverrideLeft = true, left
}

// Revert restores a previously applied operation, verified by read-back.
func (w *RadioWriter) Revert(ctx context.Context, r RadioResult) RadioResult {
	out := r
	out.Err, out.Reverted = nil, false
	w.restore(&out)
	out.DryRun = false
	if err := w.record("revert", out); err != nil {
		w.auditor().halt()
		out.Err = errJoin(out.Err, fmt.Errorf("%w: the revert result could not be recorded", err))
	}
	return out
}
