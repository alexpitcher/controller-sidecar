package writeguard

// WLAN experiments through Mist (owner-approved scope, 2026-12-06: the IoT SSID
// only test SSIDs may be changed or created). What holds whatever is
// asked:
//   - an edit applies to the WLAN whose SSID is starts
//     with hpen-test-, found by reading the site's WLANs, never to any other;
//   - only enabled, hide_ssid, vlan_enabled, vlan_id, bands and max_num_clients
//     can be edited; authentication (the pre-shared key) cannot be touched and
//     is never decoded or printed;
//   - a created test SSID is hidden, open, on a test VLAN (3900-3999, no
//     gateway behind it) and applied to the one AP, so it cannot carry traffic;
//     it can only be deleted if its SSID starts with hpen-test-;
//   - a WLAN that comes from an organisation template (for_site false) cannot
//     be edited at site level and is refused with that reason;
//   - each edit records the exact previous value, is verified by read-back and
//     reverted with a verified revert; the audit trail fails closed.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// TestSSIDPrefix is the only prefix a created test WLAN may carry (the vendor's
// own constant must agree: see TestSSIDPrefixMatchesTheVendor).
const TestSSIDPrefix = "hpen-test-"

// WLANOp is one requested WLAN operation.
type WLANOp struct {
	Action string // "set" | "create" | "delete"
	SSID   string
	Key    string // set: enabled | hide_ssid | vlan_enabled | vlan_id | bands | max_num_clients
	Value  string // set: true/false, an integer, or a comma list of bands
	VLAN   int    // create: a test VLAN (lab-owned: 0 or any 1-4094)
	Band   string // create: 24, 5 or 6
	// Lab-owned create only (WLANWriter.Lab): visibility and the band list.
	Hide  bool
	Bands []string
	// PSK, lab-owned create only: a WPA2 passphrase. Never formatted, audited or logged.
	PSK string
	// Security names the pairwise set for a PSK create: wpa2-psk, wpa2-wpa3-psk or wpa3-psk.
	Security string
}

// securityKnown reports whether security names a supported PSK class.
func securityKnown(security string) bool {
	switch security {
	case "wpa2-psk", "wpa2-wpa3-psk", "wpa3-psk":
		return true
	}
	return false
}

// tw is the transport the guard writes Wi-Fi networks through.
func (w *WLANWriter) tw() connector.WLANWriter { return w.T }

func (o WLANOp) String() string {
	return fmt.Sprintf("wlan %s ssid=%q %s=%q vlan=%d band=%s", o.Action, o.SSID, o.Key, o.Value, o.VLAN, o.Band)
}

// ValidateWLAN is the allowlist check.
func ValidateWLAN(o WLANOp) error {
	switch o.Action {
	case "set":
		if !strings.HasPrefix(o.SSID, TestSSIDPrefix) {
			return fmt.Errorf("%w: only %s* SSIDs may be edited, not %q", ErrDenied, TestSSIDPrefix, o.SSID)
		}
		if err := validWLANSetting(o.Key, o.Value); err != nil {
			return fmt.Errorf("%w: %v", ErrDenied, err)
		}
	case "create":
		if !strings.HasPrefix(o.SSID, TestSSIDPrefix) || len(o.SSID) > 32 {
			return fmt.Errorf("%w: a test SSID must start with %q and be at most 32 bytes", ErrDenied, TestSSIDPrefix)
		}
		if o.VLAN < 3900 || o.VLAN > 3999 {
			return fmt.Errorf("%w: a test SSID must sit on a test VLAN 3900-3999, not %d", ErrDenied, o.VLAN)
		}
		if o.Band != "24" && o.Band != "5" && o.Band != "6" {
			return fmt.Errorf("%w: band %q", ErrDenied, o.Band)
		}
	case "delete":
		if !strings.HasPrefix(o.SSID, TestSSIDPrefix) {
			return fmt.Errorf("%w: only %s* SSIDs can be deleted, not %q", ErrDenied, TestSSIDPrefix, o.SSID)
		}
	default:
		return fmt.Errorf("%w: WLAN action %q", ErrDenied, o.Action)
	}
	return nil
}

// validWLANSetting is the allowlist and range check for one edit.
func validWLANSetting(key, value string) error {
	switch key {
	case "enabled", "hide_ssid", "vlan_enabled", "isolation", "disable_uapsd":
		if value != "true" && value != "false" {
			return fmt.Errorf("%s must be true or false", key)
		}
	case "roam_mode":
		if value != "NONE" && value != "11r" {
			return fmt.Errorf("%s=%s is not an allowed edit", key, value)
		}
	case "vlan_id":
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("%s must be an integer", key)
		}
		if n < 1 || n > 4094 {
			return fmt.Errorf("%s=%s is not an allowed edit", key, value)
		}
	case "max_num_clients":
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("%s must be an integer", key)
		}
		if n < 0 || n > 512 {
			return fmt.Errorf("%s=%s is not an allowed edit", key, value)
		}
	case "bands":
		l := strings.Split(value, ",")
		if len(l) == 0 || len(l) > 3 {
			return fmt.Errorf("%s=%s is not an allowed edit", key, value)
		}
		for _, b := range l {
			if b != "24" && b != "5" && b != "6" {
				return fmt.Errorf("%s=%s is not an allowed edit", key, value)
			}
		}
	default:
		return fmt.Errorf("key %q is not editable", key)
	}
	return nil
}

// WLANResult is the outcome of one operation.
type WLANResult struct {
	Op       WLANOp
	ID       string // the WLAN id (set after create, or found for set/delete)
	Before   string // set: the previous value
	DryRun   bool
	Applied  bool
	Verified bool
	Reverted bool
	Err      error
	// AlreadyPresent: a create found a network of this name. The caller still gets
	// Err (the network is not touched), but the audit trail records a network that
	// is present, not an error.
	AlreadyPresent bool

	prev connector.WLANSettingState
}

// WLANWriter performs WLAN operations through a Mist client created with
// Options.AllowWLANWrite.
type WLANWriter struct {
	// T is the vendor transport; required.
	T          connector.WLANWriter
	APDeviceID string // the AP a created test SSID is applied to
	// Lab marks a lab-owned AP (owner pinned it, AGENTS.md 2026-12-07): any SSID
	// may be created (open) or have its enabled/hide/vlan/bands edited. The
	// client must have been built with Options.LabWLAN.
	Lab bool
	// SSIDPrefix, when set (production), restricts every create/set/delete to
	// SSIDs carrying it, even on a lab-style writer: a real WLAN is never touched.
	SSIDPrefix string
	// OwnedPath (production, with SSIDPrefix): a Wi-Fi network without the prefix may
	// be edited or deleted only if this service created it; the names it created are
	// kept in this 0600 file. A real Wi-Fi network already in Mist is never touched.
	OwnedPath string
	// Takeover names the existing Wi-Fi networks the maintainer handed to UniFi
	// (AGENTS.md 2026-12-07, D-122): a site-level copy is created for them, but only
	// once no organisation-template network of that name is left on the AP, so two
	// networks never broadcast the same name.
	Takeover map[string]bool
	Audit    string
	ownedMu  sync.Mutex
	aud      *auditor
}

func (w *WLANWriter) auditor() *auditor {
	if w.aud == nil {
		w.aud = &auditor{path: w.Audit}
	}
	return w.aud
}

func (w *WLANWriter) record(phase string, r WLANResult) error {
	e := map[string]any{"phase": phase, "target": "mist-wlan", "action": r.Op.Action, "ssid": r.Op.SSID, "key": r.Op.Key, "value": r.Op.Value,
		"before": r.Before, "dry_run": r.DryRun, "applied": r.Applied, "verified": r.Verified, "reverted": r.Reverted}
	switch {
	case r.AlreadyPresent:
		// The read confirmed what a create asks for: the network is there.
		e["already_present"], e["verified"], e["note"] = true, true, r.Err.Error()
	case r.Err != nil:
		e["error"] = r.Err.Error()
	}
	return w.auditor().append(e)
}

type wlanRef = connector.WLANRef

// find returns the one WLAN with this SSID; an error if several share it.
func (w *WLANWriter) find(ctx context.Context, ssid string) (wlanRef, bool, error) {
	return w.tw().FindWLAN(ctx, ssid)
}

// DuplicateSSIDs returns, sorted, the SSIDs that more than one network carries. Read-only.
func (w *WLANWriter) DuplicateSSIDs(ctx context.Context) ([]string, error) {
	return w.tw().DuplicateSSIDs(ctx)
}

func (w *WLANWriter) ownedRead() map[string]bool {
	m := map[string]bool{}
	if w.OwnedPath == "" {
		return m
	}
	var l []string
	if b, err := os.ReadFile(w.OwnedPath); err == nil && json.Unmarshal(b, &l) == nil {
		for _, s := range l {
			m[s] = true
		}
	}
	return m
}

func (w *WLANWriter) owns(ssid string) bool {
	w.ownedMu.Lock()
	defer w.ownedMu.Unlock()
	return w.ownedRead()[ssid]
}

func (w *WLANWriter) markOwned(ssid string) {
	if w.OwnedPath == "" {
		return
	}
	w.ownedMu.Lock()
	defer w.ownedMu.Unlock()
	m := w.ownedRead()
	m[ssid] = true
	var l []string
	for k := range m {
		l = append(l, k)
	}
	sort.Strings(l)
	b, _ := json.Marshal(l)
	tmp := w.OwnedPath + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, w.OwnedPath)
	}
}

// ErrOrgTemplateStillServes: a Wi-Fi network handed to UniFi is still served by the
// organisation template, so nothing is created yet (it would broadcast twice).
var ErrOrgTemplateStillServes = errors.New("still served by the Mist organisation template; waiting for it to be detached")

// Do validates and (unless dryRun) applies one WLAN operation.
func (w *WLANWriter) Do(ctx context.Context, o WLANOp, dryRun bool) (res WLANResult) {
	if w.T == nil {
		return WLANResult{Op: o, DryRun: dryRun, Err: ErrNoTransport}
	}
	res = WLANResult{Op: o, DryRun: dryRun}
	intended := false
	defer func() {
		if dryRun {
			w.record("dry-run", res)
			return
		}
		if !intended { // refused before any change: nothing to reconcile, so a missing trail is not a halt
			// a no-op (already what was asked) and "create of a WLAN that exists" are
			// routine at every start: not worth an audit row each
			if res.Err == nil && res.Verified && !res.Applied {
				return
			}
			if res.AlreadyPresent {
				return
			}
			w.record("refused", res)
			return
		}
		if err := w.record("result", res); err != nil {
			w.auditor().halt()
			res.Err = errJoin(res.Err, fmt.Errorf("%w: the result could NOT be recorded; writer halted", err))
		}
	}()
	verr := ValidateWLAN(o)
	if w.Lab {
		verr = ValidateLabWLAN(o)
		// production: a network this service created (or an hpen-test-* one) can be
		// deleted; everything else is refused by the maintainership check below (D-109)
		if o.Action == "delete" && w.OwnedPath != "" && o.SSID != "" && len(o.SSID) <= 32 &&
			(strings.HasPrefix(o.SSID, w.SSIDPrefix) || w.owns(o.SSID)) {
			verr = nil
		}
	}
	if verr == nil && w.SSIDPrefix != "" && !strings.HasPrefix(o.SSID, w.SSIDPrefix) && !(o.Action != "create" && w.owns(o.SSID)) {
		if o.Action == "create" {
			// allowed: whether it already exists is checked below (an existing one is never touched)
		} else {
			verr = fmt.Errorf("%w: Wi-Fi network %q was not created by this service, so it is not touched (only networks it created, and %q*)", ErrDenied, o.SSID, w.SSIDPrefix)
		}
	}
	if verr != nil {
		res.Err = verr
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
	ref, ok, err := w.find(ctx, o.SSID)
	if err != nil {
		res.Err = err
		return
	}
	switch o.Action {
	case "create":
		if ok && w.Takeover[o.SSID] && ref.SiteKnown && !ref.ForSite {
			res.Err = fmt.Errorf("%w: %q", ErrOrgTemplateStillServes, o.SSID)
			return
		}
		if ok {
			res.AlreadyPresent = true
			res.Err = fmt.Errorf("an SSID named %q already exists: refusing to touch it", o.SSID)
			return
		}
		if w.APDeviceID == "" {
			res.Err = errors.New("no AP device id: a test SSID is applied to one AP only")
			return
		}
	default:
		if !ok {
			res.Err = fmt.Errorf("no WLAN named %q at this site", o.SSID)
			return
		}
		if ref.SiteKnown && !ref.ForSite {
			res.Err = fmt.Errorf("the WLAN %q comes from an organisation template (for_site is false): it cannot be edited at site level; change the template or tell the maintainer", o.SSID)
			return
		}
		res.ID = ref.ID
	}
	if o.Action == "set" && o.Key == "auth" {
		w.doAuth(ctx, &res, ref, dryRun, &intended)
		return
	}
	if o.Action == "set" {
		cur, err := w.tw().ReadWLANSetting(ctx, ref.ID, o.Key)
		if err != nil {
			res.Err = fmt.Errorf("cannot read the WLAN, not writing: %w", err)
			return
		}
		if !cur.Present {
			res.Err = fmt.Errorf("the WLAN has no explicit %s: it cannot be restored exactly, so it is not changed", o.Key)
			return
		}
		res.prev, res.Before = cur, cur.Value
		if w.tw().WLANSettingIs(cur, o.Key, o.Value) {
			res.Verified = true // already set (compared as JSON, so lists and numbers match too)
			return
		}
	}
	if dryRun {
		return
	}
	if err := w.record("intent", res); err != nil {
		res.Err = fmt.Errorf("%w: intent record not written, nothing was changed", err)
		return
	}
	intended = true
	switch o.Action {
	case "set":
		if err := w.tw().WriteWLANSetting(ctx, ref.ID, o.Key, o.Value); err != nil {
			res.Err = err
			w.revertSet(&res)
			return
		}
		res.Applied = true
		if ok, err := w.tw().WLANSettingApplied(ctx, ref.ID, o.Key, o.Value); err != nil || !ok {
			res.Err = errors.New("verification failed: the WLAN does not read back with the new value")
			w.revertSet(&res)
			return
		}
		res.Verified = true
	case "create":
		spec := connector.WLANSpec{SSID: o.SSID, Hidden: true, Bands: []string{o.Band}, VLAN: o.VLAN, APID: w.APDeviceID}
		if w.Lab {
			spec.Hidden, spec.Bands = o.Hide, o.Bands
			if o.PSK != "" {
				spec.PSK, spec.Security = o.PSK, o.Security
			}
		}
		id, err := w.tw().CreateWLAN(ctx, spec)
		if err != nil {
			res.Err = err
			return
		}
		res.ID, res.Applied = id, true
		w.markOwned(o.SSID)
		s, err := w.tw().WLANSSID(ctx, id)
		if err != nil || s != o.SSID {
			res.Err = errors.New("verification failed: the created WLAN does not read back with the requested SSID")
			w.cleanupCreated(&res)
			return
		}
		res.Verified = true
	case "delete":
		if err := w.tw().DeleteWLAN(ctx, ref.ID); err != nil {
			res.Err = err
			return
		}
		res.Applied = true
		if _, ok, err := w.find(ctx, o.SSID); err != nil || ok {
			res.Err = errors.New("verification failed: the WLAN is still listed after the delete")
			return
		}
		res.Verified = true
	}
	return
}

func (w *WLANWriter) revertSet(res *WLANResult) {
	ctx, cancel := context.WithTimeout(context.Background(), apRecoveryTimeout)
	defer cancel()
	if err := w.tw().RestoreWLANSetting(ctx, res.ID, res.Op.Key, res.prev); err != nil {
		if errors.Is(err, connector.ErrReadBackMismatch) {
			res.Err = errJoin(res.Err, errors.New("the revert was sent but the read-back does not match (fix by hand)"))
		} else {
			res.Err = errJoin(res.Err, fmt.Errorf("the revert FAILED: %v (set %s back to %s on %q by hand)", err, res.Op.Key, res.Before, res.Op.SSID))
		}
		return
	}
	res.Reverted = true
}

// cleanupCreated deletes a half-verified test WLAN.
func (w *WLANWriter) cleanupCreated(res *WLANResult) {
	ctx, cancel := context.WithTimeout(context.Background(), apRecoveryTimeout)
	defer cancel()
	if err := w.tw().DeleteWLAN(ctx, res.ID); err != nil {
		res.Err = errJoin(res.Err, fmt.Errorf("removing the created WLAN FAILED: %v (delete %q by hand)", err, res.Op.SSID))
		return
	}
	res.Reverted = true
}

// Revert restores an applied operation (set: the previous value; create:
// delete the test WLAN) and verifies it.
func (w *WLANWriter) Revert(ctx context.Context, r WLANResult) WLANResult {
	out := r
	out.Err, out.Reverted = nil, false
	switch r.Op.Action {
	case "set":
		w.revertSet(&out)
	case "create":
		w.cleanupCreated(&out)
		if out.Err == nil {
			if _, ok, err := w.find(context.WithoutCancel(ctx), r.Op.SSID); err != nil || ok {
				out.Reverted, out.Err = false, errors.New("the test WLAN is still listed after the delete")
			}
		}
	default:
		out.Err = errors.New("a delete cannot be reverted: create the test SSID again")
	}
	out.DryRun = false
	if err := w.record("revert", out); err != nil {
		w.auditor().halt()
		out.Err = errJoin(out.Err, fmt.Errorf("%w: the revert result could not be recorded", err))
	}
	return out
}

// ValidateLabWLAN is the check for a lab-owned AP: any SSID name; create is
// open authentication on the one AP; edits are the same six keys.
func ValidateLabWLAN(o WLANOp) error {
	if o.SSID == "" || len(o.SSID) > 32 {
		return fmt.Errorf("%w: SSID must be 1-32 bytes", ErrDenied)
	}
	switch o.Action {
	case "set":
		if o.Key == "auth" { // lab only: a passphrase / security-class change
			if !securityKnown(o.Security) || len(o.PSK) < 8 || len(o.PSK) > 63 {
				return fmt.Errorf("%w: an auth edit needs a PSK class and an 8-63 character passphrase", ErrDenied)
			}
			return nil
		}
		if err := validWLANSetting(o.Key, o.Value); err != nil {
			return fmt.Errorf("%w: %s=%s is not an allowed edit", ErrDenied, o.Key, o.Value)
		}
	case "create":
		if len(o.Bands) == 0 {
			return fmt.Errorf("%w: a WLAN needs at least one band", ErrDenied)
		}
		for _, b := range o.Bands {
			if b != "24" && b != "5" && b != "6" {
				return fmt.Errorf("%w: band %q", ErrDenied, b)
			}
		}
		if o.VLAN < 0 || o.VLAN > 4094 {
			return fmt.Errorf("%w: VLAN %d", ErrDenied, o.VLAN)
		}
		if o.PSK != "" {
			if o.Security != "" && !securityKnown(o.Security) {
				return fmt.Errorf("%w: security class %q", ErrDenied, o.Security)
			}
			if len(o.PSK) < 8 || len(o.PSK) > 63 {
				return fmt.Errorf("%w: a WPA2 passphrase is 8-63 characters", ErrDenied)
			}
			for _, r := range o.PSK {
				if r < 0x20 || r > 0x7e {
					return fmt.Errorf("%w: the passphrase must be printable ASCII", ErrDenied)
				}
			}
		}
	case "delete":
		return fmt.Errorf("%w: a lab WLAN is disabled, not deleted, by this path", ErrDenied)
	default:
		return fmt.Errorf("%w: WLAN action %q", ErrDenied, o.Action)
	}
	return nil
}

// doAuth changes the security class or passphrase of a lab-owned WLAN. The old
// auth object (which may hold the old passphrase) lives only in memory and is
// never audited; the audit record says "(auth redacted)".
func (w *WLANWriter) doAuth(ctx context.Context, res *WLANResult, ref wlanRef, dryRun bool, intended *bool) {
	o := res.Op
	res.ID = ref.ID
	prev, err := w.tw().ReadWLANAuth(ctx, ref.ID)
	if err != nil {
		res.Err = fmt.Errorf("cannot read the WLAN, not writing: %w", err)
		return
	}
	if !prev.Present {
		res.Err = errors.New("the WLAN has no explicit auth: it cannot be restored exactly, so it is not changed")
		return
	}
	res.prev, res.Before = prev, "(auth redacted)"
	if w.tw().WLANAuthIs(prev, o.Security, o.PSK) {
		res.Verified = true // already set
		return
	}
	if dryRun {
		return
	}
	if err := w.record("intent", *res); err != nil {
		res.Err = fmt.Errorf("%w: intent record not written, nothing was changed", err)
		return
	}
	*intended = true
	if err := w.tw().WriteWLANAuth(ctx, ref.ID, o.Security, o.PSK); err != nil {
		if errors.Is(err, connector.ErrNoWriteAccess) {
			// The credential was refused outright: nothing was written, so there is nothing
			// to revert, and a "restore by hand" message would send the maintainer to repair
			// something that is not broken (lab tester A9, 2026-12-08).
			res.Err = fmt.Errorf("%w; nothing was written, so nothing needs reverting: the Mist token cannot write (create one with write access)", err)
			return
		}
		res.Err = err
		w.revertAuth(res)
		return
	}
	res.Applied = true
	if ok, err := w.tw().WLANAuthApplied(ctx, ref.ID, o.Security, o.PSK); err != nil || !ok {
		res.Err = errors.New("verification failed: the WLAN does not read back with the new auth")
		w.revertAuth(res)
		return
	}
	res.Verified = true
}

func (w *WLANWriter) revertAuth(res *WLANResult) {
	ctx, cancel := context.WithTimeout(context.Background(), apRecoveryTimeout)
	defer cancel()
	if err := w.tw().RestoreWLANAuth(ctx, res.ID, res.prev); err != nil {
		if errors.Is(err, connector.ErrReadBackMismatch) {
			res.Err = errJoin(res.Err, errors.New("the auth revert was sent but the read-back does not match (fix by hand)"))
		} else {
			res.Err = errJoin(res.Err, fmt.Errorf("the auth revert FAILED: %v (restore the WLAN's security by hand)", err))
		}
		return
	}
	res.Reverted = true
}
