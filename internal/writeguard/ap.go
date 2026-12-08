package writeguard

// AP write path: ONE allowlisted operation, the AP's indicator LED on or off,
// through the Mist API (owner-approved 2026-11-14, AGENTS.md "Write access").
//
// Mist has no per-device "previous value" for an inherited setting: this AP
// takes its LED from the site setting, and writing the device creates a
// device-level override. So the writer records whether an override existed,
// takes a full backup of the device configuration (mode 0600, never in Git),
// writes only the `led` key, reads the device back and requires that
//   - led.enabled is what was asked for, and
//   - every OTHER device key is exactly as before (the Mist specification does
//     not say whether PUT merges or replaces; this proves it on each write).
// A revert of an AP that had no device-level setting CANNOT remove the one the
// write created: observed on the real AP on 2026-11-14, Mist stores
// {"led": null} as a literal null key (which leaves the AP's effective LED
// undefined in its live stats) instead of deleting the key, and no allowlisted
// request can delete it. So the revert writes an explicit value equal to the
// inherited one and reports OverrideLeft; the maintainer can remove the override in
// the Mist UI. A null the AP already had is restored as null.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// APKind is a kind of AP operation.
type APKind string

// KindLED is the only AP operation: value "on" or "off".
const KindLED APKind = "led"

// APOp is one requested AP change.
type APOp struct {
	Kind  APKind
	Value string // "on" | "off"
}

func (o APOp) String() string { return fmt.Sprintf("ap %s=%q", o.Kind, o.Value) }

// ValidateAP is the allowlist check for AP operations.
func ValidateAP(o APOp) error {
	if o.Kind != KindLED {
		return fmt.Errorf("%w: AP kind %q is not allowlisted (led)", ErrDenied, o.Kind)
	}
	if o.Value != "on" && o.Value != "off" {
		return fmt.Errorf("%w: led must be on or off", ErrDenied)
	}
	return nil
}

// APResult is the outcome of one AP operation.
type APResult struct {
	Op              APOp
	Before          string // "inherited" (no device-level override) or the override's settings
	HadOverride     bool
	DryRun          bool
	Applied         bool
	Verified        bool
	Reverted        bool
	OthersUnchanged bool
	OverrideLeft    bool   // a revert could not remove the override and left an explicit equal value
	Effective       string // informational: when the AP's live stats showed the new state
	BackupFile      string
	Err             error

	before connector.LEDState // the LED setting as read before the write
}

// APWriter performs AP operations through a Mist client created with
// Options.AllowLEDWrite set to DeviceID.
type APWriter struct {
	// L is the vendor transport; required (a vendor supplies transport only).
	L      connector.LEDWriter
	Audit  string // JSONL audit file path: REQUIRED for any real write (fail closed)
	Backup string // directory for the pre-write device backup (created 0700): REQUIRED for any real write
	aud    *auditor
	Wait   time.Duration // how long to watch live stats for the new state (informational); 0 skips
	Poll   time.Duration // stats poll interval while waiting (default 10s)
	mu     sync.Mutex
}

var errNoInherited = errors.New("refusing: the AP has no device-level LED setting and its inherited (effective) LED value could not be read from live stats, so the change could not be undone; " +
	"nothing was written (fix the stats read, or set the LED explicitly in the Mist UI first)")

// lw is the transport the guard writes the LED through.
func (w *APWriter) lw() connector.LEDWriter { return w.L }

// ErrNoTransport: a guard was built without the vendor transport it writes through.
var ErrNoTransport = errors.New("writeguard: no vendor transport configured; nothing was written")

// recoveryTimeout bounds each recovery attempt, which uses its own context.
const apRecoveryTimeout = 60 * time.Second

func isNull(r json.RawMessage) bool { return strings.TrimSpace(string(r)) == "null" }

func jsonEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	return reflect.DeepEqual(x, y)
}

func describe(r json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, r) != nil {
		return "unreadable"
	}
	return b.String()
}

func (w *APWriter) auditor() *auditor {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.aud == nil {
		w.aud = &auditor{path: w.Audit}
	}
	return w.aud
}

func (w *APWriter) record(phase string, r APResult) error {
	e := map[string]any{"phase": phase, "target": "ap", "kind": r.Op.Kind, "value": r.Op.Value,
		"before": r.Before, "had_override": r.HadOverride, "dry_run": r.DryRun, "applied": r.Applied, "verified": r.Verified,
		"reverted": r.Reverted, "others_unchanged": r.OthersUnchanged, "override_left": r.OverrideLeft}
	if r.Effective != "" {
		e["effective"] = r.Effective
	}
	if r.BackupFile != "" {
		e["backup"] = filepath.Base(r.BackupFile)
	}
	if r.Err != nil {
		e["error"] = r.Err.Error()
	}
	return w.auditor().append(e)
}

// saveBackup writes the pre-write device configuration to a NEW file (never
// truncating an earlier backup): O_EXCL, random suffix, 0600, in a 0700 real
// directory.
func (w *APWriter) saveBackup(d any) (string, error) {
	if w.Backup == "" {
		return "", errors.New("no backup directory configured")
	}
	if err := os.MkdirAll(w.Backup, 0o700); err != nil {
		return "", err
	}
	st, err := os.Lstat(w.Backup)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("backup directory is missing, not a directory, or a symlink")
	}
	if st.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("backup directory is accessible to group/other (mode %v); chmod 700", st.Mode().Perm())
	}
	b, err := json.MarshalIndent(d, "", " ")
	if err != nil {
		return "", err
	}
	for i := 0; i < 5; i++ {
		var rnd [4]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return "", err
		}
		p := filepath.Join(w.Backup, "ap-device-backup-"+time.Now().UTC().Format("20060102T150405Z")+"-"+hex.EncodeToString(rnd[:])+".json")
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := f.Write(b); err != nil {
			f.Close()
			return "", err
		}
		if err := f.Sync(); err != nil {
			f.Close()
			return "", err
		}
		return p, f.Close()
	}
	return "", errors.New("could not create a unique backup file")
}

// Do validates and (unless dryRun) applies one AP operation with a full
// backup, read-back verification and revert on failure.
func (w *APWriter) Do(ctx context.Context, o APOp, dryRun bool) (res APResult) {
	if w.L == nil {
		return APResult{Op: o, DryRun: dryRun, Err: ErrNoTransport}
	}
	res = APResult{Op: o, DryRun: dryRun}
	defer func() {
		if dryRun {
			w.record("dry-run", res) // best effort: nothing was changed
			return
		}
		if err := w.record("result", res); err != nil {
			w.auditor().halt()
			res.Err = errJoin(res.Err, fmt.Errorf("%w: the result of this operation could NOT be recorded; this writer is halted and will make no further change", err))
		}
	}()
	if err := ValidateAP(o); err != nil {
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
	before, err := w.lw().ReadLED(ctx)
	if err != nil {
		res.Err = fmt.Errorf("cannot read the AP's current configuration, not writing: %w", err)
		return
	}
	res.before, res.HadOverride, res.Before = before, before.Explicit, before.Describe
	if dryRun {
		if !before.Undoable {
			res.Err = errNoInherited
		}
		return
	}
	// FAIL CLOSED (review, an external review): a write that cannot be undone is refused
	// before any request is sent.
	if !before.Undoable {
		res.Err = errNoInherited
		return
	}
	if p, err := w.saveBackup(before.Snapshot); err != nil {
		res.Err = fmt.Errorf("cannot save the pre-write backup, not writing: %w", err)
		return
	} else {
		res.BackupFile = p
	}
	if err := w.record("intent", res); err != nil { // durable BEFORE the change
		res.Err = fmt.Errorf("%w: intent record not written, nothing was changed", err)
		return
	}
	want := o.Value == "on"
	if err := w.lw().WriteLED(ctx, want); err != nil {
		res.Err = err
		w.restoreIfChanged(ctx, &res)
		return
	}
	res.Applied = true
	after, err := w.lw().ReadLED(ctx)
	if err != nil {
		res.Err = fmt.Errorf("verification failed: %w", err)
		w.restore(ctx, &res)
		return
	}
	if bad := w.lw().OthersChanged(before, after); len(bad) > 0 {
		res.Err = fmt.Errorf("verification failed: the write changed other device settings %v (the vendor did not merge); "+
			"only the led setting can be restored by this tool, use the backup file to repair the rest", bad)
		w.restore(ctx, &res)
		return
	}
	res.OthersUnchanged = true
	if after.On == nil || *after.On != want {
		res.Err = fmt.Errorf("verification failed: read-back led is %q, expected enabled=%v", after.Describe, want)
		w.restore(ctx, &res)
		return
	}
	res.Verified = true
	w.watch(ctx, &res, want)
	return
}

// watch polls live stats for the new state. Informational only: the AP applies
// configuration asynchronously, and a slow AP is not a failed write.
func (w *APWriter) watch(ctx context.Context, res *APResult, want bool) {
	if w.Wait <= 0 {
		return
	}
	poll := w.Poll
	if poll <= 0 {
		poll = 10 * time.Second
	}
	start := time.Now()
	for time.Since(start) < w.Wait {
		if en, ok := w.lw().LiveLED(ctx); ok && en == want {
			res.Effective = fmt.Sprintf("AP live stats showed the new state after %ds", int(time.Since(start).Seconds()))
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(poll):
		}
	}
	res.Effective = fmt.Sprintf("AP live stats did not show the new state within %ds (not a write failure)", int(w.Wait.Seconds()))
}

// restore puts the led setting back to what it was before the write.
func (w *APWriter) restore(ctx context.Context, res *APResult) {
	left, err := w.lw().RestoreLED(ctx, res.before)
	if err != nil {
		res.Err = errJoin(res.Err, err)
		return
	}
	res.Reverted, res.OverrideLeft = true, left
}

func errJoin(first, second error) error {
	if first == nil {
		return second
	}
	return fmt.Errorf("%w; AND %v", first, second)
}

// restoreIfChanged restores only when a failed write may nevertheless have changed the led setting.
func (w *APWriter) restoreIfChanged(ctx context.Context, res *APResult) {
	rctx, cancel := context.WithTimeout(context.Background(), apRecoveryTimeout)
	defer cancel()
	got, err := w.lw().ReadLED(rctx)
	if err != nil {
		// cannot tell whether the failed write took effect: restoring is
		// idempotent (it writes the original value), so do it anyway
		res.Err = errJoin(res.Err, errors.New("could not read the AP back after the failed write; restoring the original LED setting to be safe"))
		w.restore(ctx, res)
		return
	}
	if w.lw().SameLED(res.before, got) {
		return
	}
	w.restore(ctx, res)
}

// Revert restores a previously applied operation and verifies it.
func (w *APWriter) Revert(ctx context.Context, r APResult) APResult {
	out := r
	out.Err = nil
	w.restore(ctx, &out)
	if out.Err == nil {
		out.Reverted = true
	}
	out.DryRun = false
	if err := w.record("revert", out); err != nil {
		w.auditor().halt()
		out.Err = errJoin(out.Err, fmt.Errorf("%w: the revert result could not be recorded", err))
	}
	return out
}
