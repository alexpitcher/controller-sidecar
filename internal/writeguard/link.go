package writeguard

// Link speed / duplex / autonegotiation from UniFi (lab evidence 2a4fcc6, probe
// 5): the AOS-CX interface takes user_config {autoneg: on|off|default, speeds:
// "100"|"1000"|"100,1000", duplex: full|half}; top-level autonegotiation/duplex
// are non-configurable. The one clean way back is PATCH user_config null
// (switch defaults) followed by PATCH of the saved user_config.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/linkintent"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

// LinkOp forces one port to a fixed speed and duplex (autonegotiation off).
type LinkOp struct {
	Port   string
	Speed  string // "100" | "1000"
	Duplex string // "full" | "half"
}

func (o LinkOp) String() string {
	return fmt.Sprintf("port %s link %s/%s autoneg off", o.Port, o.Speed, o.Duplex)
}

// ValidateLink is the allowlist check.
func (p Policy) ValidateLink(o LinkOp) error {
	if err := p.checkPort(o.Port); err != nil {
		return err
	}
	if !linkintent.ForcedSpeeds[o.Speed] {
		return fmt.Errorf("%w: speed %q (10, 100, 1000, 2500, 5000, 10000, 25000 or 50000)", ErrDenied, o.Speed)
	}
	if o.Duplex != "full" && o.Duplex != "half" {
		return fmt.Errorf("%w: duplex %q", ErrDenied, o.Duplex)
	}
	if o.Speed != "10" && o.Speed != "100" && o.Duplex != "full" {
		return fmt.Errorf("%w: %s Mb/s is full duplex only", ErrDenied, o.Speed)
	}
	return nil
}

// LinkResult is the outcome of one link operation.
type LinkResult struct {
	Op              LinkOp
	DryRun          bool
	Applied         bool
	Verified        bool
	RevertAttempted bool
	Reverted        bool
	Err             error
	Plan            string // what was written: forced, or autoneg on advertising one speed
	// AdvertiseOnly: the port has no forced mode for this speed, so the request is
	// met by leaving autonegotiation on and advertising only that speed.
	AdvertiseOnly bool
	// BeforeMbps is the speed the link had when this tool first changed the port
	// (0: it had no link, or the speed was not reported). Used to notice a restore
	// that comes back slower than it was.
	BeforeMbps int64

	before json.RawMessage // user_config exactly as read ("null" when absent)
}

// Before returns the saved user_config for a persisted restore.
func (r LinkResult) Before() json.RawMessage { return r.before }

// RestoreLinkResult rebuilds a result from a persisted record.
func RestoreLinkResult(op LinkOp, before json.RawMessage) LinkResult {
	return LinkResult{Op: op, Applied: true, before: before}
}

func (w *Writer) recordLink(phase string, r LinkResult) error {
	e := map[string]any{"phase": phase, "target": "cx-port-link", "port": r.Op.Port, "speed": r.Op.Speed, "duplex": r.Op.Duplex,
		"dry_run": r.DryRun, "applied": r.Applied, "verified": r.Verified, "revert_attempted": r.RevertAttempted, "reverted": r.Reverted}
	if r.Plan != "" { // what the port is given, which is not always the forced mode asked for
		e["plan"], e["advertise_only"] = r.Plan, r.AdvertiseOnly
	}
	if r.Err != nil {
		e["error"] = r.Err.Error()
	}
	return w.auditor().append(e)
}

// linkSettle is how long a port that had link before a change gets to come back.
var linkSettle = 30 * time.Second

// lw is the transport the guard reads and writes link settings through.
func (w *Writer) lw() connector.LinkWriter {
	if w.LV != nil {
		return w.LV
	}
	return noTransport{}
}

// linkPlan is the user_config this operation writes, decided from the port's
// own capabilities (lab probes on FL.10.17/10.18, the lab-pair record 15:22Z): the REST API
// stores any speed, but hardware only honours a forced mode for the speeds in
// forced_speeds; a forced 1000 or 2500 on a copper port takes a live link down.
// So: speed in forced_speeds -> autoneg off; any other supported speed ->
// autoneg on advertising only that speed; unsupported -> refused.
type linkPlan struct {
	Autoneg, Speeds, Duplex string // Duplex "" = not written
}

func planLink(o LinkOp, f connector.LinkState) (linkPlan, error) {
	if len(f.Speeds) == 0 {
		return linkPlan{}, fmt.Errorf("%w: port %s does not report its supported speeds, so %s Mb/s cannot be checked; not written", ErrDenied, o.Port, o.Speed)
	}
	if !f.Speeds[o.Speed] {
		return linkPlan{}, fmt.Errorf("%w: port %s does not support %s Mb/s (it supports %s)", ErrDenied, o.Port, o.Speed, sortedKeys(f.Speeds))
	}
	if f.Forced[o.Speed+"-"+o.Duplex] {
		return linkPlan{"off", o.Speed, o.Duplex}, nil
	}
	if o.Duplex != "full" {
		return linkPlan{}, fmt.Errorf("%w: port %s cannot be forced to %s Mb/s %s duplex (forced modes it has: %s)", ErrDenied, o.Port, o.Speed, o.Duplex, sortedKeys(f.Forced))
	}
	return linkPlan{"on", o.Speed, ""}, nil
}

func sortedKeys(m map[string]bool) string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return strings.Join(ks, ", ")
}

// DoLink applies one link setting with a saved copy of user_config, read-back
// verification (user_config and, for a port that had link, the link itself) and a
// verified revert on failure.
func (w *Writer) DoLink(ctx context.Context, o LinkOp, dryRun bool) (res LinkResult) {
	res = LinkResult{Op: o, DryRun: dryRun}
	defer func() {
		if dryRun {
			w.recordLink("dry-run", res)
			return
		}
		if err := w.recordLink("result", res); err != nil {
			w.auditor().halt()
			res.Err = errJoin(res.Err, fmt.Errorf("%w: the result could NOT be recorded; writer halted", err))
		}
	}()
	if err := w.Policy.ValidateLink(o); err != nil {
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
	facts, err := w.lw().ReadLink(ctx, o.Port)
	if err != nil {
		res.Err = err
		return
	}
	res.before = facts.Saved
	if facts.Up {
		res.BeforeMbps = facts.Mbps
	}
	plan, err := planLink(o, facts)
	if err != nil {
		res.Err = err
		return
	}
	res.Plan, res.AdvertiseOnly = plan.String(), plan.Autoneg == "on"
	if w.lw().LinkMatches(facts, plan.setting()) {
		res.Verified = true // already set
		return
	}
	if dryRun {
		return
	}
	if err := w.recordLink("intent", res); err != nil {
		res.Err = fmt.Errorf("%w: intent record not written, nothing was changed", err)
		return
	}
	if err := w.lw().WriteLink(ctx, o.Port, plan.setting()); err != nil {
		res.Err = err
		if !errors.Is(err, safety.ErrMutationBlocked) {
			w.revertLink(&res)
		}
		return
	}
	res.Applied = true
	got, err := w.lw().ReadLink(ctx, o.Port)
	if err != nil || !w.lw().LinkMatches(got, plan.setting()) {
		res.Err = errors.New("verification failed: the interface does not read back with the new link settings")
		w.revertLink(&res)
		return
	}
	if facts.Up { // the link itself, not just the stored text
		if !w.linkComes(ctx, o, got) {
			res.Err = fmt.Errorf("verification failed: port %s had link before and did not come back up at %s Mb/s within %s with %s; reverted", o.Port, o.Speed, linkSettle, plan)
			w.revertLink(&res)
			return
		}
	}
	res.Verified = true
	return
}

// linkComes polls until the port is up at the requested speed or linkSettle ends.
func (w *Writer) linkComes(ctx context.Context, o LinkOp, f connector.LinkState) bool {
	want, _ := strconv.ParseInt(o.Speed, 10, 64)
	deadline := time.Now().Add(linkSettle)
	for {
		if f.Up && (f.Mbps == 0 || f.Mbps == want) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(2 * time.Second):
		}
		nf, err := w.lw().ReadLink(ctx, o.Port)
		if err == nil {
			f = nf
		}
	}
}

func (p linkPlan) setting() connector.LinkSetting {
	return connector.LinkSetting{Autoneg: p.Autoneg, Speeds: p.Speeds, Duplex: p.Duplex}
}

func (p linkPlan) String() string {
	if p.Duplex == "" {
		return fmt.Sprintf("autoneg %s advertising %s", p.Autoneg, p.Speeds)
	}
	return fmt.Sprintf("autoneg %s %s %s", p.Autoneg, p.Speeds, p.Duplex)
}

func (w *Writer) revertLink(res *LinkResult) {
	ctx, cancel := context.WithTimeout(context.Background(), recoveryTimeout)
	defer cancel()
	res.RevertAttempted = true
	if err := w.lw().RestoreLink(ctx, res.Op.Port, res.before); err != nil {
		res.Err = errJoin(res.Err, fmt.Errorf("the link revert FAILED: %v (restore the link configuration on port %s by hand)", err, res.Op.Port))
		return
	}
	gf, err := w.lw().ReadLink(ctx, res.Op.Port)
	if err != nil || !w.lw().LinkEquivalent(gf.Saved, res.before) {
		res.Err = errJoin(res.Err, errors.New("the link revert was sent but the read-back does not match (fix by hand)"))
		return
	}
	res.Reverted = true
}

// RevertLink restores a previously applied link change (verified).
func (w *Writer) RevertLink(ctx context.Context, r LinkResult) LinkResult {
	out := r
	out.Err, out.Reverted = nil, false
	w.revertLink(&out)
	out.DryRun = false
	if err := w.recordLink("revert", out); err != nil {
		w.auditor().halt()
		out.Err = errJoin(out.Err, fmt.Errorf("%w: the revert result could not be recorded", err))
	}
	return out
}

// LinkSpeed reads the port's current link state and speed (Mb/s, 0 when not reported).
func (w *Writer) LinkSpeed(ctx context.Context, port string) (mbps int64, up bool, err error) {
	f, err := w.lw().ReadLink(ctx, port)
	return f.Mbps, f.Up, err
}
