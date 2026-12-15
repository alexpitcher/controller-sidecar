package main

// Controller intent to CX writes, on the REAL device protocol: the controller
// provisions port settings to the (emulated) switch in its _type "setstate"
// message (port_overrides). The emulator hands that message here; this turns
// CHANGES into allowlisted writes through internal/writeguard. No controller
// API login is involved: the sidecar acts on exactly what a real switch would
// be told.
//
// UNVERIFIED against a real 10.6.109 controller: the setstate/port_overrides
// shape is what the upstream emulator was built against (internal/inform
// tests), and the field names (name, poe_mode, forward) are community-sourced.
// The first real setstate is the verification; until then this runs as a DRY
// RUN unless -cx-writes-apply is given.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/intent"
	"github.com/alexpitcher/controller-sidecar/internal/render"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

type writerAPI interface {
	Do(ctx context.Context, o writeguard.Op, dryRun bool) writeguard.Result
}

type intentWorker struct {
	// device is the switch persona's MAC. The worker acts only on what the
	// controller sent to that device: with no MAC set, or for any other
	// device, a message is ignored here, whatever routed it (issue #5).
	device         string
	gate           func() bool              // when set, nothing is processed until it returns true
	uplinkWritable func(native string) bool // lab-owned: persona uplink (cage) ports the scope allows
	pm             *render.PortMap
	w              writerAPI
	apply          bool
	jpath          string
	logf           func(string, ...any)
	journal        intent.Journal

	mu   sync.Mutex
	prev intent.State // nil until a baseline exists
	ch   chan workItem

	// rules, when set, drive the system_cfg path (Rules.Extract keeps only the
	// matching lines; the rest of the text is dropped immediately).
	rules   *intent.Rules
	vlan    *vlanHandler    // managed VLANs from system_cfg (lab_vlan_intent.go)
	link    *linkHandler    // managed forced speed/duplex (lab_link_intent.go)
	prevCfg intent.CfgState // nil until a baseline exists
	cfgPath string          // when set, prevCfg is saved here so a restart sees changes made while it was down

	// binding, when set, discards the remembered state when the persona's
	// adoption is not the one it belongs to (adoption_binding.go).
	binding *adoptionBinding

	// outcome counters (metrics): result label values are fixed words
	counts map[string]*atomic.Int64

	// stopped is set when the worker panicked: it never runs again in this
	// process and takes nothing more (writeWorkerPanic, crash.go).
	stopped atomic.Bool
}

var intentResults = []string{"applied", "dry_run", "failed", "ignored", "dropped"}

func (iw *intentWorker) count(result string) {
	if c, ok := iw.counts[result]; ok {
		c.Add(1)
	}
}

// Counts returns the outcome counters.
func (iw *intentWorker) Counts() map[string]int64 {
	out := map[string]int64{}
	for k, c := range iw.counts {
		out[k] = c.Load()
	}
	return out
}

func newIntentWorker(pm *render.PortMap, w writerAPI, apply bool, jpath string) *intentWorker {
	iw := &intentWorker{pm: pm, w: w, apply: apply, jpath: jpath, logf: log.Printf, journal: intent.Journal{}, ch: make(chan workItem, 16), counts: map[string]*atomic.Int64{}}
	for _, r := range intentResults {
		iw.counts[r] = new(atomic.Int64)
	}
	if b, err := os.ReadFile(jpath); err == nil {
		json.Unmarshal(b, &iw.journal)
	}
	return iw
}

// SetBaseline records the provisioning the device already holds (restored
// after a restart), so only later changes are written.
func (iw *intentWorker) SetBaseline(provisioned map[string]json.RawMessage) {
	raw, ok := provisioned["port_overrides"]
	if !ok {
		return
	}
	if st, err := intent.ParseRaw(raw); err == nil {
		iw.mu.Lock()
		iw.prev = st
		iw.mu.Unlock()
	}
}

// workItem is one controller message: a setstate body or a system_cfg text.
type workItem struct {
	body  []byte // setstate JSON
	cfg   string // system_cfg text
	power []byte // a power-cycle command
}

// Command implements emu.CommandSink: only power-cycle is acted on.
func (iw *intentWorker) Command(mac, name string, body []byte) {
	if !iw.mine(mac) {
		return
	}
	if name == "power-cycle" {
		iw.enqueue(workItem{power: body})
	}
}

// handlePowerCycle turns the controller's power-cycle of a persona port into a PoE
// off, a pause, and PoE on of the mapped real port, through the audited writer.
// The shape was captured on 11.1.61 (lab the lab-pair record C5): {"cmd":"power-cycle","port":N}.
func (iw *intentWorker) handlePowerCycle(ctx context.Context, body []byte) {
	var c struct {
		Port int `json:"port"`
	}
	if json.Unmarshal(body, &c) != nil || c.Port < 1 {
		iw.count("ignored")
		iw.logf("intent: power-cycle without a port; ignored")
		return
	}
	var e render.PortMapEntry
	found := false
	for _, x := range iw.pm.Ports {
		if x.Idx == c.Port {
			e, found = x, true
		}
	}
	if !found || e.Native == "" || (e.Uplink && (iw.uplinkWritable == nil || !iw.uplinkWritable(e.Native))) {
		iw.count("ignored")
		iw.logf("intent: power-cycle persona port %d is unmapped or an uplink; never written", c.Port)
		return
	}
	dry := !iw.apply
	for _, v := range []string{"off", "on"} {
		r := iw.w.Do(ctx, writeguard.Op{Port: e.Native, Kind: writeguard.KindPoE, Value: v}, dry)
		switch {
		case r.Err != nil:
			iw.count("failed")
			iw.logf("intent: FAILED power-cycle port %d (%s) poe %s: %v", c.Port, e.Native, v, r.Err)
			if v == "off" {
				return
			}
			iw.logf("intent: POE IS NOW OFF on %s and could not be switched back on: fix it with cx-write -set poe=on", e.Native)
		case dry:
			iw.count("dry_run")
			iw.logf("intent: DRY RUN power-cycle port %d (%s): poe %s", c.Port, e.Native, v)
		default:
			iw.count("applied")
			iw.logf("intent: APPLIED power-cycle port %d (%s): poe %s verified by read-back", c.Port, e.Native, v)
		}
		if v == "off" && !dry {
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
		}
	}
}

func (iw *intentWorker) enqueue(w workItem) {
	if iw.stopped.Load() {
		iw.count("dropped") // fail closed: a worker that panicked writes nothing more
		return
	}
	select {
	case iw.ch <- w:
	default:
		iw.count("dropped")
		iw.logf("intent: queue full, a controller message was dropped (it will be seen again if the controller re-sends it)")
	}
}

// Setstate implements emu.SetstateSink: it must not block the inform loop.
func (iw *intentWorker) Setstate(mac string, body []byte) {
	if !iw.mine(mac) {
		return
	}
	iw.enqueue(workItem{body: body})
}

// mine is true only for the switch persona's own MAC. Anything else is counted
// and never queued.
func (iw *intentWorker) mine(mac string) bool {
	if sameDevice(iw.device, mac) {
		return true
	}
	iw.count("ignored")
	return false
}

// SystemCfg implements emu.SystemCfgSink. Without rules the text is dropped on
// the spot (it can hold secrets); with rules only matching lines are kept.
func (iw *intentWorker) SystemCfg(mac, text string) {
	if !iw.mine(mac) {
		return
	}
	if iw.rules == nil && iw.vlan == nil && iw.link == nil {
		return
	}
	iw.enqueue(workItem{cfg: text})
}

func (iw *intentWorker) run(ctx context.Context) {
	defer writeWorkerPanic("switch", &iw.stopped)
	for {
		select {
		case <-ctx.Done():
			return
		case w := <-iw.ch:
			// A lab-owned switch is held until it knows which port faces this host;
			// the controller's change waits here instead of being lost.
			for iw.gate != nil && !iw.gate() {
				select {
				case <-ctx.Done():
					return
				case <-time.After(2 * time.Second):
				}
			}
			if !iw.sameAdoption() {
				iw.count("ignored")
				iw.logf("intent: ignored a controller message: the persona is not adopted")
				continue
			}
			if w.power != nil {
				iw.handlePowerCycle(ctx, w.power)
			} else if w.body != nil {
				iw.handle(ctx, w.body)
			} else {
				iw.handleCfg(ctx, w.cfg)
			}
		}
	}
}

// sameAdoption reports whether the persona is adopted, after discarding what
// is remembered of the controller's configuration if this adoption is another
// one than it belongs to. The pre-change values kept for a later restore stay:
// they describe the real switch, not the controller.
func (iw *intentWorker) sameAdoption() bool {
	ok, reset := iw.binding.check()
	if !ok || !reset {
		return ok
	}
	iw.mu.Lock()
	iw.prev, iw.prevCfg = nil, nil
	if iw.cfgPath != "" {
		os.Remove(iw.cfgPath)
	}
	iw.mu.Unlock()
	if iw.vlan != nil {
		iw.vlan.mu.Lock()
		iw.vlan.forgetLocked()
		iw.vlan.mu.Unlock()
	}
	if iw.link != nil {
		iw.link.mu.Lock()
		iw.link.forgetLocked()
		iw.link.mu.Unlock()
	}
	if iw.uplinkWritable != nil {
		iw.logf(newAdoptionNoticeLabOwned, "switch")
	} else {
		iw.logf(newAdoptionNotice, "switch")
	}
	return true
}

// handle processes one setstate body.
func (iw *intentWorker) handle(ctx context.Context, body []byte) {
	var m map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil {
		return
	}
	raw, ok := m["port_overrides"]
	if !ok {
		return // a setstate without port_overrides says nothing about them: NOT "all removed"
	}
	cur, err := intent.ParseRaw(raw)
	if err != nil {
		iw.logf("intent: port_overrides not understood, nothing written: %v", err)
		return
	}
	iw.mu.Lock()
	prev := iw.prev
	iw.prev = cur
	iw.mu.Unlock()
	if prev == nil {
		iw.logf("intent: baseline taken (%d port override(s) already configured); nothing is written for existing state", len(cur))
		return
	}
	changes, skipped := intent.Diff(prev, cur)
	iw.apply2(ctx, changes, skipped)
}

// handleCfg processes one system_cfg text through the rules.
func (iw *intentWorker) handleCfg(ctx context.Context, text string) {
	if iw.vlan != nil {
		iw.vlan.handle(ctx, text)
	}
	if iw.link != nil {
		iw.link.handle(ctx, text)
	}
	if iw.rules == nil {
		return
	}
	cur := iw.rules.Extract(text) // everything else in the text is discarded here
	iw.mu.Lock()
	if iw.prevCfg == nil {
		iw.loadCfgLocked()
	}
	prev := iw.prevCfg
	firstPass := false
	iw.prevCfg = cur
	iw.saveCfgLocked()
	iw.mu.Unlock()
	if prev == nil && iw.uplinkWritable != nil {
		// Lab-owned switch: it mirrors the controller, so what the controller already
		// holds (port names, PoE) is applied, not just recorded (lab E6).
		prev = intent.CfgState{}
		firstPass = true
		iw.logf("intent: reconciling %d setting(s) the controller already had onto this lab-owned switch", len(cur))
	}
	if prev == nil {
		iw.logf("intent: system_cfg baseline taken (%d matching line(s)); nothing is written for existing state", len(cur))
		return
	}
	changes, skipped := iw.rules.Diff(prev, cur)
	if firstPass { // nothing of ours to restore yet: those lines would only be noise
		kept := changes[:0]
		for _, c := range changes {
			if !c.Restore {
				kept = append(kept, c)
			}
		}
		changes, skipped = kept, nil
	}
	iw.apply2(ctx, changes, skipped)
}

// apply2 turns changes into audited, allowlisted writes (or dry-run logs).
func (iw *intentWorker) apply2(ctx context.Context, changes []intent.Change, skipped []string) {
	for _, s := range skipped {
		iw.count("ignored")
		iw.logf("intent: ignored: %s", s)
	}
	nativeOf := map[int]render.PortMapEntry{}
	for _, e := range iw.pm.Ports {
		nativeOf[e.Idx] = e
	}
	for _, c := range changes {
		e, ok := nativeOf[c.Idx]
		if !ok || (e.Uplink && (iw.uplinkWritable == nil || !iw.uplinkWritable(e.Native))) {
			iw.count("ignored")
			iw.logf("intent: ignored: persona port %d is unmapped or an uplink; never written", c.Idx)
			continue
		}
		op, why, ok := intent.Resolve(c, e.Native, iw.journal)
		if !ok {
			iw.count("ignored")
			iw.logf("intent: ignored: %s", why)
			continue
		}
		res := iw.w.Do(ctx, op, !iw.apply)
		switch {
		case res.Err == nil && res.Verified && !res.Applied:
			iw.count("ignored")
			iw.logf("intent: %s already set, nothing written", op)
		case res.Err != nil && errors.Is(res.Err, writeguard.ErrDenied):
			// A port the policy protects (the way out, a LAG member, 1/1/1...): refusing
			// is the intended outcome, not a failure.
			iw.count("ignored")
			iw.logf("intent: ignored %s: %v", op, res.Err)
		case res.Err != nil:
			iw.count("failed")
			iw.logf("intent: FAILED %s: %v (applied=%v reverted=%v)", op, res.Err, res.Applied, res.Reverted)
		case res.DryRun:
			iw.count("dry_run")
			iw.logf("intent: DRY RUN %s (currently %q); run with -cx-writes-apply to write", op, res.Before)
		default:
			iw.count("applied")
			iw.logf("intent: APPLIED %s verified by read-back (was %q)", op, res.Before)
			if c.Restore {
				iw.journal.Forget(e.Native, c.Kind)
			} else {
				iw.journal.Remember(e.Native, c.Kind, res.Before)
			}
			iw.saveJournal()
		}
	}
}

func (iw *intentWorker) saveJournal() {
	if iw.jpath == "" {
		return
	}
	b, _ := json.MarshalIndent(iw.journal, "", "  ")
	if err := os.WriteFile(iw.jpath, b, 0o600); err != nil {
		iw.logf("intent: could not save the journal: %v", err)
	}
}

var _ = fmt.Sprint

type cfgRow struct {
	Rule  string `json:"rule"`
	Idx   int    `json:"idx"`
	Value string `json:"value"`
}

// loadCfgLocked restores the last system_cfg state this tool acted on. The values
// are only the matching port name / PoE lines (never the rest of the text).
func (iw *intentWorker) loadCfgLocked() {
	if iw.cfgPath == "" || iw.uplinkWritable != nil { // a lab-owned switch re-applies everything at start instead
		return
	}
	b, err := os.ReadFile(iw.cfgPath)
	if err != nil {
		return
	}
	var rows []cfgRow
	if json.Unmarshal(b, &rows) != nil {
		return
	}
	st := intent.CfgState{}
	for _, r := range rows {
		st[intent.CfgKey(r.Rule, r.Idx)] = r.Value
	}
	iw.prevCfg = st
	iw.logf("intent: restored the last known controller state (%d setting(s)) from %s; changes made while the service was down are applied", len(rows), iw.cfgPath)
}

// A dry run does not record the controller's state as acted on (issue #14).
func (iw *intentWorker) saveCfgLocked() {
	if iw.cfgPath == "" || !iw.apply {
		return
	}
	var rows []cfgRow
	for k, v := range iw.prevCfg {
		rows = append(rows, cfgRow{Rule: k.Rule, Idx: k.Idx, Value: v})
	}
	b, _ := json.Marshal(rows)
	tmp := iw.cfgPath + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, iw.cfgPath)
	}
}

// peeker is the read-only side of the writer (writeguard.Writer.Peek).
type peeker interface {
	Peek(ctx context.Context, o writeguard.Op) (string, error)
}

// driftEvery is how often the switch is compared with what UniFi holds.
var driftEvery = 5 * time.Minute

// driftLoop LOGS, and never fixes, a setting that no longer matches what the
// controller holds (the maintainer's rule, 2026-12-07: corrected at start only, but
// always logged). One line when a port starts to differ, one when it matches again.
func (iw *intentWorker) driftLoop(ctx context.Context) {
	p, ok := iw.w.(peeker)
	if !ok || iw.rules == nil {
		return
	}
	seen := map[string]string{} // "<port>|<kind>" -> last reported switch value
	pre := map[string]bool{}    // differences that were already there when the service started
	baselined := false
	pass := func() {
		if iw.gate != nil && !iw.gate() {
			return
		}
		iw.mu.Lock()
		cur := iw.prevCfg
		iw.mu.Unlock()
		if cur == nil {
			return
		}
		first := !baselined
		baselined = true
		want, _ := iw.rules.Diff(intent.CfgState{}, cur) // what UniFi holds, as operations
		nativeOf := map[int]render.PortMapEntry{}
		for _, e := range iw.pm.Ports {
			nativeOf[e.Idx] = e
		}
		npre := 0
		for _, c := range want {
			e, ok := nativeOf[c.Idx]
			if !ok || c.Restore || e.Native == "" || (e.Uplink && (iw.uplinkWritable == nil || !iw.uplinkWritable(e.Native))) {
				continue
			}
			op, _, ok := intent.Resolve(c, e.Native, iw.journal)
			if !ok {
				continue
			}
			got, err := p.Peek(ctx, op)
			if err != nil {
				continue // protected or unreadable: nothing to say
			}
			k := e.Native + "|" + string(op.Kind)
			switch {
			case got != op.Value && first && iw.uplinkWritable == nil:
				// UniFi and the switch already disagreed before this service ran
				// (a production switch is never overwritten at start): count it once.
				pre[k] = true
				npre++
			case got != op.Value && pre[k]:
				// still the same old difference
			case got != op.Value && seen[k] != got:
				seen[k] = got
				tail := "changed outside UniFi; not corrected while running"
				if iw.uplinkWritable != nil {
					tail += ", corrected at the next start"
				}
				iw.logf("DRIFT: port %s %s is %q on the switch but UniFi holds %q (%s)", e.Native, op.Kind, got, op.Value, tail)
			case got == op.Value && pre[k]:
				delete(pre, k)
				iw.logf("drift cleared: port %s %s now matches UniFi", e.Native, op.Kind)
			case got == op.Value && seen[k] != "":
				delete(seen, k)
				iw.logf("drift cleared: port %s %s matches UniFi again (%q)", e.Native, op.Kind, got)
			}
		}
		if npre > 0 {
			iw.logf("drift: %d port setting(s) already differed between UniFi and the switch before this service started; they are left as they are and not reported again unless they change", npre)
		}
	}
	first := time.NewTimer(30 * time.Second)
	defer first.Stop()
	t := time.NewTicker(driftEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-first.C:
		case <-t.C:
		}
		pass()
	}
}
