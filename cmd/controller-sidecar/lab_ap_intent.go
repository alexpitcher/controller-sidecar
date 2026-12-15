package main

// AP managed mode (docs/20-product-plan.md): what the UniFi controller wants for
// the emulated AP (system_cfg of its setparam) is applied to the REAL, lab-owned
// Mist AP. Refused unless the maintainer pinned the AP in the local config
// (lab_owned.ap_mac, AGENTS.md 2026-12-07). Edge-triggered like the switch
// worker: the first system_cfg is a baseline. The text carries secrets and is
// reduced to the understood lines at once (internal/apintent) and never logged.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/apintent"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/secret"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

// apOps is what the worker needs from the real AP (a fake in tests).
type apOps interface {
	Radio(ctx context.Context, band, setting, value string, dry bool) (string, error)
	WLAN(ctx context.Context, o writeguard.WLANOp, dry bool) (string, error)
}

// apActionOps is implemented by AP backends that also support LED, locate,
// client disconnect, and AP-scoped blocked-client synchronization.
type apActionOps interface {
	LED(ctx context.Context, on bool, dry bool) (string, error)
	Locate(ctx context.Context, locate bool, dry bool) error
	KickClient(ctx context.Context, hexMAC string, dry bool) error
	SyncBlocked(ctx context.Context, hexMACs []string, dry bool) (changed bool, count int, err error)
}

type apAction struct {
	kind       string // "cmd" | "setparam"
	cmd        string
	body       []byte
	led        *bool
	blockedSta *string
}

type apWorker struct {
	// device is the access point persona's MAC. The worker acts only on what
	// the controller sent to that device: with no MAC set, or for any other
	// device, a message is ignored here, whatever routed it (issue #5).
	device string
	ops    apOps
	apply  bool
	logf   func(string, ...any)
	path   string // persisted last desired state (0600), "" = none

	mu         sync.Mutex
	prev       *apintent.State
	ledEnabled *bool
	blocked    map[string]bool
	// blockedSource optionally reads the controller's authoritative blocked client
	// MACs (GET /stat/alluser -> blocked=true) at startup and every 5m.
	blockedSource func(ctx context.Context) ([]string, error)
	// reconcile applies the first observation (see lab_owned.ap_reconcile_baseline).
	reconcile bool
	stopped   atomic.Bool // set when the worker panicked; it takes nothing more
	ch        chan string
	actCh     chan apAction
	count     map[string]int
	// ensureOK, when set, limits which SSIDs the once-per-start check may create in Mist
	// (production: only hpen-test-*, so the real household SSIDs are not copied over).
	ensureOK func(ssid string) bool
	// binding: see adoption_binding.go
	binding *adoptionBinding
	// deleteRemoved: a WLAN removed in UniFi is deleted in Mist (production) instead of switched off.
	deleteRemoved bool
	ensured       bool // the once-per-start check that every WLAN UniFi holds exists in Mist
	// waiting holds handed-over networks (takeover_ssids) that the Mist organisation
	// template still serves; each is retried until the template lets go (D-122).
	waiting map[string]bool
	retry   time.Duration
	// keepAtStart names networks (takeover_ssids) that the first push after a start may
	// never delete or switch off: if the controller does not list one at that moment
	// (older backup restored, persona re-adopted, partial push), deleting it would take
	// the household Wi-Fi off the air for good (lab tester A6, 2026-12-08).
	keepAtStart func(ssid string) bool
	handled     bool           // the first push of this process has been seen
	tries       map[string]int // failed create attempts per SSID
	dupSeen     string         // last duplicate-SSID list logged
	blockDrift  string         // last blocked-client drift summary logged
}

// createRetries bounds the automatic retries of a failed Wi-Fi network create.
const createRetries = 5

func newAPWorker(ops apOps, apply bool, statePath string, logf func(string, ...any)) *apWorker {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	w := &apWorker{
		ops: ops, apply: apply, logf: logf, path: statePath,
		ch: make(chan string, 8), actCh: make(chan apAction, 32),
		blocked: map[string]bool{}, count: map[string]int{},
	}
	if statePath != "" {
		if b, err := os.ReadFile(statePath); err == nil {
			var st apintent.State
			if json.Unmarshal(b, &st) == nil && st.Channels != nil {
				w.prev = &st
				w.ledEnabled = st.LEDEnabled
				for _, m := range st.Blocked {
					if h, ok := model.NormalizeHexMAC(m); ok {
						w.blocked[h] = true
					}
				}
			}
		}
	}
	return w
}

func (w *apWorker) blockedSliceLocked() []string {
	out := make([]string, 0, len(w.blocked))
	for m := range w.blocked {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

func (w *apWorker) persistState() {
	w.mu.Lock()
	if w.prev == nil {
		w.mu.Unlock()
		return
	}
	w.prev.LEDEnabled = w.ledEnabled
	w.prev.Blocked = w.blockedSliceLocked()
	cp := *w.prev
	w.mu.Unlock()
	w.save(cp)
}

// sameDevice reports whether mac names the device own; an unset own matches nothing.
func sameDevice(own, mac string) bool {
	o, ok1 := model.NormalizeMAC(own)
	m, ok2 := model.NormalizeMAC(mac)
	return ok1 && ok2 && o == m
}

// SystemCfg, Setparam and Command are how controller messages reach the
// worker; each refuses a message that was not sent to the access point persona.
func (w *apWorker) SystemCfg(mac, text string) {
	if w.mine(mac) {
		w.enqueue(text)
	}
}

func (w *apWorker) Setparam(mac string, ledEnabled *bool, blockedSta *string) {
	if w.mine(mac) {
		w.enqueueAction(apAction{kind: "setparam", led: ledEnabled, blockedSta: blockedSta})
	}
}

func (w *apWorker) Command(mac, name string, body []byte) {
	if !w.mine(mac) {
		return
	}
	switch name {
	case "set-locate", "unset-locate", "kick-sta", "block-sta", "unblock-sta":
		w.enqueueAction(apAction{kind: "cmd", cmd: name, body: body})
	}
}

func (w *apWorker) mine(mac string) bool {
	if sameDevice(w.device, mac) {
		return true
	}
	w.bump("ignored")
	return false
}

func (w *apWorker) enqueueAction(a apAction) {
	if w.stopped.Load() {
		w.bump("ignored") // fail closed: a worker that panicked writes nothing more
		return
	}
	select {
	case w.actCh <- a:
	default:
		w.bump("ignored")
	}
}

func (w *apWorker) Counts() map[string]int {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := map[string]int{}
	for k, v := range w.count {
		out[k] = v
	}
	return out
}

// enqueue never blocks the inform loop: when full, the OLDEST pending text is dropped.
func (w *apWorker) enqueue(text string) {
	if w.stopped.Load() {
		w.bump("ignored")
		return
	}
	for {
		select {
		case w.ch <- text:
			return
		default:
			select {
			case <-w.ch:
			default:
			}
		}
	}
}

// sameAdoption: as for the switch worker. The remembered Wi-Fi networks, radio
// settings and LED state are dropped, so the next configuration is a baseline
// and no network is removed or switched off because a re-adopted persona does
// not list it yet. The list of blocked clients stays: it mirrors Mist.
func (w *apWorker) sameAdoption() bool {
	ok, reset := w.binding.check()
	if !ok {
		w.bump("ignored")
		w.logf("ap managed mode: ignored a controller message: the persona is not adopted")
		return false
	}
	if reset {
		w.mu.Lock()
		w.prev, w.ledEnabled = nil, nil
		w.mu.Unlock()
		if w.path != "" {
			os.Remove(w.path)
		}
		if w.reconcile {
			w.logf(newAdoptionNoticeLabOwned, "access point")
		} else {
			w.logf(newAdoptionNotice, "access point")
		}
	}
	return true
}

func (w *apWorker) run(ctx context.Context) {
	defer writeWorkerPanic("ap", &w.stopped)
	every := w.retry
	if every <= 0 {
		every = 30 * time.Second
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	dupTick := time.NewTicker(5 * time.Minute)
	defer dupTick.Stop()
	w.reconcileBlocked(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case text := <-w.ch:
			if w.sameAdoption() {
				w.handle(ctx, text)
			}
		case act := <-w.actCh:
			if w.sameAdoption() {
				w.handleAction(ctx, act)
			}
		case <-tick.C:
			w.retryWaiting(ctx)
		case <-dupTick.C:
			w.checkDuplicates(ctx)
			w.checkBlockedDrift(ctx)
		}
	}
}

// duplicateChecker is implemented by an AP backend that can list the networks Mist
// serves more than once under one name.
type duplicateChecker interface {
	DuplicateSSIDs(ctx context.Context) ([]string, error)
}

// checkDuplicates LOGS (never fixes: drift is log-only, D-106) when Mist serves one
// SSID twice, for instance an organisation template re-attached while the site copy
// still exists, which puts the network on air twice (lab tester A8, 2026-12-08).
func (w *apWorker) checkDuplicates(ctx context.Context) {
	dc, ok := w.ops.(duplicateChecker)
	if !ok {
		return
	}
	dups, err := dc.DuplicateSSIDs(ctx)
	if err != nil {
		return
	}
	w.mu.Lock()
	changed := strings.Join(dups, "\x00") != w.dupSeen
	w.dupSeen = strings.Join(dups, "\x00")
	w.mu.Unlock()
	if !changed {
		return
	}
	if len(dups) == 0 {
		w.logf("drift cleared: no Wi-Fi network name is served twice in Mist any more")
		return
	}
	w.logf("DRIFT: Mist serves these Wi-Fi network names more than once: %s (typically the organisation template was re-attached while the site copy still exists, so the network is on air twice); delete the site copy to fix it; nothing was changed", strings.Join(dups, ", "))
}

// retryWaiting creates the handed-over networks the template used to serve, once it
// no longer does, from what UniFi wants right now (not from what it wanted earlier).
func (w *apWorker) retryWaiting(ctx context.Context) {
	w.mu.Lock()
	if len(w.waiting) == 0 || w.prev == nil {
		w.mu.Unlock()
		return
	}
	cur := *w.prev
	want := map[string]bool{}
	for k := range w.waiting {
		want[k] = true
	}
	w.mu.Unlock()
	empty := apintent.State{Width: cur.Width, Power: map[string]string{}, Disabled: map[string]bool{}, Channels: map[string]string{}, WLANs: map[string]apintent.WLAN{}}
	all, _ := apintent.Diff(empty, cur)
	for _, o := range all {
		if o.Kind == "wlan-create" && want[o.WLAN.SSID] {
			w.exec(ctx, o)
			delete(want, o.WLAN.SSID)
		}
	}
	// a network UniFi no longer wants enabled has nothing to create
	w.mu.Lock()
	for k := range want {
		delete(w.waiting, k)
	}
	w.mu.Unlock()
}

func (w *apWorker) bump(k string) {
	w.mu.Lock()
	w.count[k]++
	w.mu.Unlock()
}

func (w *apWorker) handle(ctx context.Context, text string) {
	cur := apintent.Parse(text) // secrets are gone from here on
	w.mu.Lock()
	prev := w.prev
	cur.LEDEnabled = w.ledEnabled
	cur.Blocked = w.blockedSliceLocked()
	w.prev = &cur
	w.mu.Unlock()
	w.save(cur)
	if prev == nil {
		w.ensured = true // a fresh baseline or a full reconcile this start: nothing more to ensure
	}
	if prev == nil && w.reconcile {
		prev = &apintent.State{Width: cur.Width, Power: map[string]string{}, Disabled: map[string]bool{}, Channels: map[string]string{}, WLANs: map[string]apintent.WLAN{}}
		w.logf("ap managed mode: reconciling what the controller already had (%d WLAN(s), %d radio channel(s)) onto the lab-owned AP", len(cur.WLANs), len(cur.Channels))
	}
	if prev == nil {
		w.logf("ap managed mode: baseline taken (%d WLAN(s), %d radio channel(s)); only later changes are applied", len(cur.WLANs), len(cur.Channels))
		// A fresh install has no remembered state, so everything UniFi already holds is
		// the baseline. The networks this service may create (takeover_ssids, hpen-test-*)
		// are the exception: a handed-over network sitting in UniFi would otherwise never
		// be taken over until someone paused and unpaused it (lab tester, 2026-12-08, A1).
		if w.ensureOK != nil {
			empty := apintent.State{Width: cur.Width, Power: map[string]string{}, Disabled: map[string]bool{}, Channels: map[string]string{}, WLANs: map[string]apintent.WLAN{}}
			all, _ := apintent.Diff(empty, cur)
			for _, o := range all {
				if o.Kind == "wlan-create" && w.ensureOK(o.WLAN.SSID) {
					w.logf("ap managed mode: %s is already in UniFi at first start: bringing it to Mist", o.WLAN.SSID)
					w.exec(ctx, o)
				}
			}
		}
		return
	}
	ops, skipped := apintent.Diff(*prev, cur)
	if first := !w.handled; true {
		w.handled = true
		if first && w.keepAtStart != nil {
			kept := ops[:0:0]
			for _, o := range ops {
				if (o.Kind == "wlan-remove" || o.Kind == "wlan-disable") && w.keepAtStart(o.WLAN.SSID) {
					w.bump("ignored")
					w.logf("ap managed mode: NOT applying %s at start: %q is handed over and the controller did not list it in its first push; it is only removed when you delete or pause it in UniFi while the service is running", o, o.WLAN.SSID)
					continue
				}
				kept = append(kept, o)
			}
			ops = kept
		}
	}
	if !w.ensured {
		w.ensured = true
		// Once per start: a WLAN UniFi holds that is missing from Mist (deleted there
		// while the service was down or running) is created again (lab 17:21Z). A create
		// of one that exists falls into the "already exists" path, which only sets the
		// values UniFi wants, so this is safe to repeat.
		have := map[string]bool{}
		for _, o := range ops {
			if o.Kind == "wlan-create" {
				have[o.WLAN.SSID] = true
			}
		}
		empty := apintent.State{Width: cur.Width, Power: map[string]string{}, Disabled: map[string]bool{}, Channels: map[string]string{}, WLANs: map[string]apintent.WLAN{}}
		all, _ := apintent.Diff(empty, cur)
		n := 0
		for _, o := range all {
			if o.Kind == "wlan-create" && !have[o.WLAN.SSID] && (w.ensureOK == nil || w.ensureOK(o.WLAN.SSID)) {
				ops = append(ops, o)
				n++
			}
		}
		if n > 0 {
			w.logf("ap managed mode: checking that %d WLAN(s) UniFi holds exist in Mist", n)
		}
	}
	for _, s := range skipped {
		w.bump("ignored")
		w.logf("ap managed mode: left alone: %s", s)
	}
	for _, op := range ops {
		w.exec(ctx, op)
	}
}

func firstDur(d time.Duration) time.Duration {
	if d <= 0 {
		return 30 * time.Second
	}
	return d
}

// save keeps the last desired state. A dry run writes nothing to the access
// point, so it does not record the controller's state as acted on either: the
// next start then sees the same difference this one reported (issue #14).
func (w *apWorker) save(st apintent.State) {
	if w.path == "" || !w.apply {
		return
	}
	if b, err := json.Marshal(st); err == nil {
		os.WriteFile(w.path, b, 0o600)
	}
}

func (w *apWorker) exec(ctx context.Context, op apintent.Op) {
	dry := !w.apply
	var msg string
	var err error
	switch op.Kind {
	case "radio-channel":
		msg, err = w.ops.Radio(ctx, op.Band, "channel", op.Value, dry)
	case "radio-bandwidth":
		msg, err = w.ops.Radio(ctx, op.Band, "bandwidth", op.Value, dry)
	case "radio-power":
		msg, err = w.ops.Radio(ctx, op.Band, "power", op.Value, dry)
	case "radio-disabled":
		msg, err = w.ops.Radio(ctx, op.Band, "disabled", op.Value, dry)
	case "wlan-create":
		msg, err = w.ops.WLAN(ctx, writeguard.WLANOp{Action: "create", SSID: op.WLAN.SSID, Bands: op.WLAN.Bands, Hide: op.WLAN.Hide, VLAN: op.WLAN.VLAN, PSK: op.WLAN.PSK, Security: op.WLAN.Security}, dry)
		if err == nil {
			var extras []writeguard.WLANOp
			if op.WLAN.IsolationKnown && op.WLAN.Isolation {
				extras = append(extras, writeguard.WLANOp{Action: "set", SSID: op.WLAN.SSID, Key: "isolation", Value: "true"})
			}
			if op.WLAN.UAPSDKnown && !op.WLAN.UAPSD {
				extras = append(extras, writeguard.WLANOp{Action: "set", SSID: op.WLAN.SSID, Key: "disable_uapsd", Value: "true"})
			}
			if op.WLAN.FastRoamKnown && op.WLAN.FastRoam {
				extras = append(extras, writeguard.WLANOp{Action: "set", SSID: op.WLAN.SSID, Key: "roam_mode", Value: "11r"})
			}
			for _, st := range extras {
				if one, e2 := w.ops.WLAN(ctx, st, dry); e2 != nil {
					err = e2
					break
				} else {
					msg += "; " + one
				}
			}
		} else if strings.Contains(err.Error(), "already exists") {
			// the WLAN is already in Mist (an earlier run, or disabled): turn it on
			// A WLAN the controller shows as new may be one it hid by disabling it:
			// bring Mist to the whole desired state, not just "enabled".
			c := op.WLAN
			steps := []writeguard.WLANOp{
				{Action: "set", SSID: c.SSID, Key: "enabled", Value: "true"},
				{Action: "set", SSID: c.SSID, Key: "hide_ssid", Value: fmt.Sprint(c.Hide)},
			}
			if c.VLAN == 0 {
				steps = append(steps, writeguard.WLANOp{Action: "set", SSID: c.SSID, Key: "vlan_enabled", Value: "false"})
			} else {
				steps = append(steps, writeguard.WLANOp{Action: "set", SSID: c.SSID, Key: "vlan_enabled", Value: "true"},
					writeguard.WLANOp{Action: "set", SSID: c.SSID, Key: "vlan_id", Value: fmt.Sprint(c.VLAN)})
			}
			if len(c.Bands) > 0 {
				steps = append(steps, writeguard.WLANOp{Action: "set", SSID: c.SSID, Key: "bands", Value: strings.Join(c.Bands, ",")})
			}
			if strings.HasSuffix(c.Security, "-psk") {
				steps = append(steps, writeguard.WLANOp{Action: "set", SSID: c.SSID, Key: "auth", Security: c.Security, PSK: c.PSK})
			}
			if c.IsolationKnown {
				steps = append(steps, writeguard.WLANOp{Action: "set", SSID: c.SSID, Key: "isolation", Value: fmt.Sprint(c.Isolation)})
			}
			if c.UAPSDKnown {
				steps = append(steps, writeguard.WLANOp{Action: "set", SSID: c.SSID, Key: "disable_uapsd", Value: fmt.Sprint(!c.UAPSD)})
			}
			if c.FastRoamKnown {
				rm := "NONE"
				if c.FastRoam {
					rm = "11r"
				}
				steps = append(steps, writeguard.WLANOp{Action: "set", SSID: c.SSID, Key: "roam_mode", Value: rm})
			}
			var m []string
			for _, st := range steps {
				var one string
				if one, err = w.ops.WLAN(ctx, st, dry); err != nil {
					break
				}
				m = append(m, one)
			}
			msg = strings.Join(m, "; ")
		}
	case "wlan-remove":
		if w.deleteRemoved {
			// production: a Wi-Fi network deleted in UniFi is deleted in Mist (only ever one
			// this service created, or hpen-test-*: the writer refuses any other)
			msg, err = w.ops.WLAN(ctx, writeguard.WLANOp{Action: "delete", SSID: op.WLAN.SSID}, dry)
		} else {
			// a lab-owned AP keeps it, switched off, so it can be brought back
			msg, err = w.ops.WLAN(ctx, writeguard.WLANOp{Action: "set", SSID: op.WLAN.SSID, Key: "enabled", Value: "false"}, dry)
		}
	case "wlan-enable", "wlan-disable":
		v := "true"
		if op.Kind == "wlan-disable" {
			v = "false"
		}
		msg, err = w.ops.WLAN(ctx, writeguard.WLANOp{Action: "set", SSID: op.WLAN.SSID, Key: "enabled", Value: v}, dry)
	case "wlan-vlan":
		if op.WLAN.VLAN == 0 {
			msg, err = w.ops.WLAN(ctx, writeguard.WLANOp{Action: "set", SSID: op.WLAN.SSID, Key: "vlan_enabled", Value: "false"}, dry)
		} else {
			msg, err = w.ops.WLAN(ctx, writeguard.WLANOp{Action: "set", SSID: op.WLAN.SSID, Key: "vlan_enabled", Value: "true"}, dry)
			if err == nil {
				msg, err = w.ops.WLAN(ctx, writeguard.WLANOp{Action: "set", SSID: op.WLAN.SSID, Key: "vlan_id", Value: fmt.Sprint(op.WLAN.VLAN)}, dry)
			}
		}
	case "wlan-bands":
		msg, err = w.ops.WLAN(ctx, writeguard.WLANOp{Action: "set", SSID: op.WLAN.SSID, Key: "bands", Value: strings.Join(op.WLAN.Bands, ",")}, dry)
	case "wlan-auth":
		msg, err = w.ops.WLAN(ctx, writeguard.WLANOp{Action: "set", SSID: op.WLAN.SSID, Key: "auth", Security: op.WLAN.Security, PSK: op.WLAN.PSK}, dry)
	case "wlan-hide":
		msg, err = w.ops.WLAN(ctx, writeguard.WLANOp{Action: "set", SSID: op.WLAN.SSID, Key: "hide_ssid", Value: fmt.Sprint(op.WLAN.Hide)}, dry)
	case "wlan-isolation":
		msg, err = w.ops.WLAN(ctx, writeguard.WLANOp{Action: "set", SSID: op.WLAN.SSID, Key: "isolation", Value: fmt.Sprint(op.WLAN.Isolation)}, dry)
	case "wlan-uapsd":
		msg, err = w.ops.WLAN(ctx, writeguard.WLANOp{Action: "set", SSID: op.WLAN.SSID, Key: "disable_uapsd", Value: fmt.Sprint(!op.WLAN.UAPSD)}, dry)
	case "wlan-roam":
		rm := "NONE"
		if op.WLAN.FastRoam {
			rm = "11r"
		}
		msg, err = w.ops.WLAN(ctx, writeguard.WLANOp{Action: "set", SSID: op.WLAN.SSID, Key: "roam_mode", Value: rm}, dry)
	}
	if err != nil && errors.Is(err, writeguard.ErrOrgTemplateStillServes) {
		w.mu.Lock()
		if w.waiting == nil {
			w.waiting = map[string]bool{}
		}
		first := !w.waiting[op.WLAN.SSID]
		w.waiting[op.WLAN.SSID] = true
		w.mu.Unlock()
		if first {
			w.bump("waiting")
			w.logf("ap managed mode: %s: %v (checking again every %s)", op, err, firstDur(w.retry))
		}
		return
	}
	if err == nil && op.Kind == "wlan-create" {
		w.mu.Lock()
		delete(w.waiting, op.WLAN.SSID)
		w.mu.Unlock()
	}
	switch {
	case err != nil && (op.Kind == "wlan-disable" || op.Kind == "wlan-remove") && strings.Contains(err.Error(), "no WLAN named"):
		// it was never in Mist (it existed in the controller before we started)
		w.bump("ignored")
		w.logf("ap managed mode: left alone: %s: not present in Mist, nothing to switch off", op)
	case err != nil && errors.Is(err, writeguard.ErrDenied):
		w.bump("ignored")
		w.logf("ap managed mode: ignored: %s: %v", op, err)
	case err != nil:
		w.bump("failed")
		w.logf("ap managed mode: FAILED %s: %v", op, err)
		if op.Kind == "wlan-create" && !errors.Is(err, connector.ErrAuth) {
			// A failed create is retried every retry interval, up to createRetries times
			// (a token that is refused outright is not retried: it cannot succeed).
			w.mu.Lock()
			if w.tries == nil {
				w.tries = map[string]int{}
			}
			w.tries[op.WLAN.SSID]++
			n := w.tries[op.WLAN.SSID]
			if w.waiting == nil {
				w.waiting = map[string]bool{}
			}
			if n < createRetries {
				w.waiting[op.WLAN.SSID] = true
			} else {
				delete(w.waiting, op.WLAN.SSID)
				w.logf("ap managed mode: giving up on %q after %d tries; it is not in Mist until UniFi changes it again", op.WLAN.SSID, n)
			}
			w.mu.Unlock()
		}
	case allUnchanged(msg): // compared with the device in both modes (issue #14)
		w.bump("ignored") // counted, as the switch handlers count theirs
		w.logf("ap managed mode: already in place, nothing written: %s", op)
	case dry:
		w.bump("dry_run")
		w.logf("ap managed mode: DRY RUN %s (%s)", op, msg)
	default:
		w.bump("applied")
		w.logf("ap managed mode: APPLIED %s (%s)", op, msg)
	}
}

// ---- AP commands, LED baseline/edges, and blocked-client sync ----

func extractCmdClientMAC(body []byte) (string, bool) {
	var v struct {
		MAC    string `json:"mac"`
		StaMAC string `json:"sta_mac"`
	}
	if json.Unmarshal(body, &v) != nil {
		return "", false
	}
	if h, ok := model.NormalizeHexMAC(v.MAC); ok {
		return h, true
	}
	return model.NormalizeHexMAC(v.StaMAC)
}

func parseBlockedStaField(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\r' || r == '\t' || r == ';' }) {
		if h, ok := model.NormalizeHexMAC(f); ok && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	sort.Strings(out)
	return out
}

// blockedReader is implemented by AP backends that can read the AP-scoped blocklist
// back from Mist without modifying it (drift check, D-106).
type blockedReader interface {
	ReadBlocked(ctx context.Context) ([]string, error)
}

func (w *apWorker) checkBlockedDrift(ctx context.Context) {
	br, ok := w.ops.(blockedReader)
	if !ok {
		return
	}
	if w.blockedSource != nil {
		rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		raw, err := w.blockedSource(rctx)
		cancel()
		if err == nil {
			next := map[string]bool{}
			for _, m := range raw {
				if h, ok := model.NormalizeHexMAC(m); ok {
					next[h] = true
				}
			}
			w.mu.Lock()
			w.blocked = next
			w.mu.Unlock()
		}
	}
	rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	have, err := br.ReadBlocked(rctx)
	cancel()
	if err != nil {
		return
	}
	w.mu.Lock()
	want := w.blockedSliceLocked()
	summary := ""
	if strings.Join(have, ",") != strings.Join(want, ",") {
		summary = fmt.Sprintf("mist=%d unifi=%d", len(have), len(want))
	}
	changed := summary != w.blockDrift
	w.blockDrift = summary
	w.mu.Unlock()
	if !changed {
		return
	}
	if summary == "" {
		w.logf("drift cleared: Mist AP blocklist matches UniFi (%d MAC(s))", len(want))
		return
	}
	w.logf("DRIFT: Mist AP blocklist holds %d MAC(s) while UniFi holds %d; nothing was changed", len(have), len(want))
}

func (w *apWorker) reconcileBlocked(ctx context.Context) {
	ao, ok := w.ops.(apActionOps)
	if !ok || w.blockedSource == nil {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	raw, err := w.blockedSource(rctx)
	cancel()
	if err != nil {
		w.logf("ap managed mode: reading blocked clients from controller: %v", err)
		return
	}
	next := map[string]bool{}
	for _, m := range raw {
		if h, ok := model.NormalizeHexMAC(m); ok {
			next[h] = true
		}
	}
	var added []string
	w.mu.Lock()
	for h := range next {
		if !w.blocked[h] {
			added = append(added, h)
		}
	}
	w.blocked = next
	list := w.blockedSliceLocked()
	w.mu.Unlock()
	w.persistState()
	dry := !w.apply
	changed, count, err := ao.SyncBlocked(ctx, list, dry)
	switch {
	case err != nil:
		w.bump("failed")
		w.logf("ap managed mode: FAILED syncing blocked clients to Mist: %v", err)
	case dry && len(list) > 0:
		w.bump("dry_run")
		w.logf("ap managed mode: DRY RUN sync blocked clients (%d MAC(s))", len(list))
	case changed:
		w.bump("applied")
		w.logf("ap managed mode: APPLIED blocked-client sync on Mist (%d blocked MAC(s))", count)
		for _, h := range added {
			_ = ao.KickClient(ctx, h, dry)
		}
	}
}

func (w *apWorker) handleAction(ctx context.Context, act apAction) {
	ao, ok := w.ops.(apActionOps)
	if !ok {
		return
	}
	dry := !w.apply
	switch act.kind {
	case "setparam":
		if act.led != nil {
			want := *act.led
			w.mu.Lock()
			prev := w.ledEnabled
			cp := want
			w.ledEnabled = &cp
			w.mu.Unlock()
			w.persistState()
			if prev == nil {
				w.logf("ap managed mode: status LED baseline taken (enabled=%v)", want)
			} else if *prev != want {
				msg, err := ao.LED(ctx, want, dry)
				switch {
				case err != nil:
					w.bump("failed")
					w.logf("ap managed mode: FAILED status LED enabled=%v: %v", want, err)
				case dry:
					w.bump("dry_run")
					w.logf("ap managed mode: DRY RUN status LED enabled=%v (%s)", want, msg)
				default:
					w.bump("applied")
					w.logf("ap managed mode: APPLIED status LED enabled=%v (%s)", want, msg)
				}
			}
		}
		if act.blockedSta != nil && w.blockedSource == nil {
			parsed := parseBlockedStaField(*act.blockedSta)
			if len(parsed) > 0 {
				w.mu.Lock()
				diff := false
				for _, h := range parsed {
					if !w.blocked[h] {
						w.blocked[h] = true
						diff = true
					}
				}
				list := w.blockedSliceLocked()
				w.mu.Unlock()
				if diff {
					w.persistState()
					changed, count, err := ao.SyncBlocked(ctx, list, dry)
					switch {
					case err != nil:
						w.bump("failed")
						w.logf("ap managed mode: FAILED syncing setparam blocked_sta: %v", err)
					case dry:
						w.bump("dry_run")
						w.logf("ap managed mode: DRY RUN sync setparam blocked_sta (%d MAC(s))", len(list))
					case changed:
						w.bump("applied")
						w.logf("ap managed mode: APPLIED setparam blocked_sta (%d blocked MAC(s))", count)
					}
				}
			}
		}
	case "cmd":
		switch act.cmd {
		case "set-locate", "unset-locate":
			loc := act.cmd == "set-locate"
			err := ao.Locate(ctx, loc, dry)
			switch {
			case err != nil:
				w.bump("failed")
				w.logf("ap managed mode: FAILED %s: %v", act.cmd, err)
			case dry:
				w.bump("dry_run")
				w.logf("ap managed mode: DRY RUN %s", act.cmd)
			default:
				w.bump("applied")
				w.logf("ap managed mode: APPLIED %s on Mist AP", act.cmd)
			}
		case "kick-sta":
			h, ok := extractCmdClientMAC(act.body)
			if !ok {
				w.bump("ignored")
				w.logf("ap managed mode: kick-sta without a valid client MAC; ignored")
				return
			}
			err := ao.KickClient(ctx, h, dry)
			switch {
			case err != nil:
				w.bump("failed")
				w.logf("ap managed mode: FAILED kick-sta: %v", err)
			case dry:
				w.bump("dry_run")
				w.logf("ap managed mode: DRY RUN kick-sta (1 client)")
			default:
				w.bump("applied")
				w.logf("ap managed mode: APPLIED kick-sta on Mist (1 client disconnected)")
			}
		case "block-sta", "unblock-sta":
			h, ok := extractCmdClientMAC(act.body)
			if !ok {
				w.bump("ignored")
				w.logf("ap managed mode: %s without a valid client MAC; ignored", act.cmd)
				return
			}
			isBlock := act.cmd == "block-sta"
			w.mu.Lock()
			if isBlock {
				w.blocked[h] = true
			} else {
				delete(w.blocked, h)
			}
			list := w.blockedSliceLocked()
			w.mu.Unlock()
			w.persistState()
			_, count, err := ao.SyncBlocked(ctx, list, dry)
			if err == nil && isBlock {
				_ = ao.KickClient(ctx, h, dry)
			}
			switch {
			case err != nil:
				w.bump("failed")
				w.logf("ap managed mode: FAILED %s: %v", act.cmd, err)
			case dry:
				w.bump("dry_run")
				w.logf("ap managed mode: DRY RUN %s (%d blocked MAC(s))", act.cmd, len(list))
			default:
				w.bump("applied")
				w.logf("ap managed mode: APPLIED %s on Mist (%d blocked MAC(s))", act.cmd, count)
			}
		}
	}
}

// ---- the real implementation on a lab-owned Mist AP ----

type mistAP struct {
	actions  connector.APActions
	deviceID string
	audit    string
	led      *writeguard.APWriter
	radio    *writeguard.RadioWriter
	wlan     *writeguard.WLANWriter
}

func (m *mistAP) auditEvent(entry map[string]any) {
	if m.audit == "" {
		return
	}
	entry["ts"] = time.Now().UTC().Format(time.RFC3339Nano)
	b, err := json.Marshal(entry)
	if err != nil {
		return
	}
	if f, err := os.OpenFile(m.audit, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.Write(append(b, '\n'))
		_ = f.Close()
	}
}

func (m *mistAP) LED(ctx context.Context, on bool, dry bool) (string, error) {
	val := "off"
	if on {
		val = "on"
	}
	r := m.led.Do(ctx, writeguard.APOp{Kind: writeguard.KindLED, Value: val}, dry)
	if r.Err != nil {
		return "", r.Err
	}
	return fmt.Sprintf("was %s, verified=%v", r.Before, r.Verified), nil
}

func (m *mistAP) Locate(ctx context.Context, locate bool, dry bool) error {
	act := "unlocate"
	if locate {
		act = "locate"
	}
	if dry {
		m.auditEvent(map[string]any{"phase": "dry-run", "target": "mist-ap", "action": act, "dry_run": true})
		return nil
	}
	err := m.actions.Locate(ctx, locate)
	ev := map[string]any{"phase": "result", "target": "mist-ap", "action": act, "applied": err == nil}
	if err != nil {
		ev["error"] = err.Error()
	}
	m.auditEvent(ev)
	return err
}

func (m *mistAP) KickClient(ctx context.Context, hexMAC string, dry bool) error {
	if dry {
		m.auditEvent(map[string]any{"phase": "dry-run", "target": "mist-client", "action": "disconnect", "count": 1, "dry_run": true})
		return nil
	}
	err := m.actions.DisconnectClients(ctx, []string{hexMAC})
	ev := map[string]any{"phase": "result", "target": "mist-client", "action": "disconnect", "count": 1, "applied": err == nil}
	if err != nil {
		ev["error"] = err.Error()
	}
	m.auditEvent(ev)
	return err
}

func (m *mistAP) ReadBlocked(ctx context.Context) ([]string, error) {
	type apBlockedReader interface {
		BlockedClients(ctx context.Context) ([]string, error)
	}
	if r, ok := m.actions.(apBlockedReader); ok {
		return r.BlockedClients(ctx)
	}
	return nil, nil
}

func (m *mistAP) SyncBlocked(ctx context.Context, hexMACs []string, dry bool) (bool, int, error) {
	if dry {
		m.auditEvent(map[string]any{"phase": "dry-run", "target": "mist-wxrule", "action": "sync-blocked", "count": len(hexMACs), "dry_run": true})
		return false, len(hexMACs), nil
	}
	changed, count, err := m.actions.SyncBlockedClients(ctx, hexMACs)
	if changed || err != nil {
		ev := map[string]any{"phase": "result", "target": "mist-wxrule", "action": "sync-blocked", "count": count, "applied": changed && err == nil, "verified": err == nil}
		if err != nil {
			ev["error"] = err.Error()
		}
		m.auditEvent(ev)
	}
	return changed, count, err
}

// DuplicateSSIDs lists the names Mist's derived WLAN list holds more than once
// (read-only GET).
func (m *mistAP) DuplicateSSIDs(ctx context.Context) ([]string, error) {
	return m.wlan.DuplicateSSIDs(ctx)
}

func (m *mistAP) Radio(ctx context.Context, band, setting, value string, dry bool) (string, error) {
	r := m.radio.Do(ctx, writeguard.RadioOp{Band: band, Setting: setting, Value: value}, dry)
	switch {
	case r.Err != nil:
		return "", r.Err
	case r.AlreadySet:
		return noChange, nil
	}
	return fmt.Sprintf("was %s, verified=%v", r.Before, r.Verified), nil
}

// noChange marks a WLAN step that found Mist already holding the wanted value.
const noChange = "unchanged"

func allUnchanged(msg string) bool {
	if msg == "" {
		return false
	}
	for _, p := range strings.Split(msg, "; ") {
		if p != noChange {
			return false
		}
	}
	return true
}

func (m *mistAP) WLAN(ctx context.Context, o writeguard.WLANOp, dry bool) (string, error) {
	r := m.wlan.Do(ctx, o, dry)
	if r.Err != nil {
		return "", r.Err
	}
	if !r.Applied && r.Verified {
		return noChange, nil // read back: already what UniFi wants, nothing was sent (either mode)
	}
	return fmt.Sprintf("was %s, verified=%v", r.Before, r.Verified), nil
}

// labOwnedAPCheck refuses managed mode unless the maintainer pinned this exact AP.
func labOwnedAPCheck(cfg *config.Config) error {
	if cfg.Production() {
		// Production: the maintainer approved writing his own AP (sources.mist.ap_mac),
		// inside the hpen-test-* / radio scope; there is no separate lab pin.
		if _, ok := model.NormalizeMAC(cfg.Sources.Mist.APMAC); !ok {
			return fmt.Errorf("-ap-managed needs sources.mist.ap_mac in the config")
		}
		return nil
	}
	pin, ok := model.NormalizeMAC(cfg.PinnedAPMAC())
	if !ok {
		return fmt.Errorf("-ap-managed needs lab_owned.ap_mac in the local config: the maintainer must pin the lab-owned AP (AGENTS.md, 2026-12-07)")
	}
	have, ok := model.NormalizeMAC(cfg.Sources.Mist.APMAC)
	if !ok || have != pin {
		return fmt.Errorf("-ap-managed refused: the configured AP source is not the AP pinned as lab-owned")
	}
	return nil
}

func newMistAP(ctx context.Context, cfg *config.Config, audit, backup string) (*mistAP, error) {
	w, err := apWritersFor(ctx, cfg, "led,radio,actions,wlan-lab")
	if err != nil {
		return nil, err
	}
	prefix, owned := "", ""
	takeover := map[string]bool{}
	for _, n := range cfg.Personas.AP.TakeoverSSIDs {
		takeover[n] = true
	}
	if cfg.Production() {
		// production: a Wi-Fi network UniFi creates is created in the AP's cloud; one that
		// already exists there is never touched; only networks this service created (and
		// hpen-test-*) are edited or deleted later.
		prefix = writeguard.TestSSIDPrefix
		owned = filepath.Join(filepath.Dir(audit), "ap-owned-ssids.json")
	}
	id := w.DeviceID
	return &mistAP{
		actions:  w.Actions,
		deviceID: id,
		audit:    audit,
		led:      &writeguard.APWriter{L: w.LED, Audit: audit, Backup: backup},
		radio:    &writeguard.RadioWriter{R: w.Radio, Audit: audit, Backup: backup, AcceptOverrideLeft: true},
		wlan:     &writeguard.WLANWriter{T: w.WLAN, APDeviceID: id, Audit: audit, Lab: true, SSIDPrefix: prefix, OwnedPath: owned, Takeover: takeover},
	}, nil
}

// apWritersFor builds the configured AP's writers through the registry, with
// only the capabilities named in allow.
func apWritersFor(ctx context.Context, cfg *config.Config, allow string) (connector.APWriters, error) {
	s := cfg.Sources.Mist
	tok, err := secret.Read(s.CredentialRef)
	if err != nil {
		return connector.APWriters{}, err
	}
	return connector.NewAPWriters(ctx, "mist-ap", connector.Settings{
		"base_url": s.BaseURL, "token": tok, "site_id": s.SiteID, "mac": s.APMAC, "allow": allow})
}

// muxSink routes controller config by device: port settings to the switch
// worker, AP config to the AP worker.
type muxSink struct {
	sw    *intentWorker
	ap    *apWorker
	apMAC string // normalised virtual MAC of the AP persona
	// passive holds the personas that stand for no device (hypervisor personas,
	// issue #5). Whatever the controller sends to one is dropped here, before
	// any worker: the switch worker does not look at which device a setting
	// was sent to, so without this a port setting made on a hypervisor persona
	// would be written to the real switch.
	passive map[string]bool
}

func (m *muxSink) isPassive(mac string) bool {
	n, ok := model.NormalizeMAC(mac)
	return ok && m.passive[n]
}

func (m *muxSink) Setstate(mac string, body []byte) {
	if m.isPassive(mac) {
		return
	}
	if n, ok := model.NormalizeMAC(mac); ok && n == m.apMAC {
		return // a setstate for the access point is not the switch's
	}
	if m.sw != nil {
		m.sw.Setstate(mac, body)
	}
}

func (m *muxSink) SystemCfg(mac, text string) {
	if m.isPassive(mac) {
		return
	}
	if n, ok := model.NormalizeMAC(mac); ok && n == m.apMAC {
		if m.ap != nil {
			m.ap.SystemCfg(mac, text)
		}
		return
	}
	if m.sw != nil {
		m.sw.SystemCfg(mac, text)
	}
}

func (m *muxSink) Setparam(mac string, ledEnabled *bool, blockedSta *string) {
	if n, ok := model.NormalizeMAC(mac); ok && n == m.apMAC {
		if m.ap != nil {
			m.ap.Setparam(mac, ledEnabled, blockedSta)
		}
	}
}

func (m *muxSink) Command(mac, name string, body []byte) {
	if m.isPassive(mac) {
		return
	}
	if n, ok := model.NormalizeMAC(mac); ok && n == m.apMAC {
		if m.ap != nil {
			m.ap.Command(mac, name, body)
		}
		return
	}
	if m.sw != nil {
		m.sw.Command(mac, name, body)
	}
}

var _ emu.SystemCfgSink = (*muxSink)(nil)
var _ emu.SetparamSink = (*muxSink)(nil)
var _ emu.CommandSink = (*muxSink)(nil)
