package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/alexpitcher/controller-sidecar/internal/apintent"
	"strings"
	"sync"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

type fakeAP struct {
	mu    sync.Mutex
	calls []string
	fail  map[string]error
}

func (f *fakeAP) Radio(_ context.Context, band, setting, ch string, dry bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	tag := ""
	if setting != "channel" {
		tag = setting + "="
	}
	f.calls = append(f.calls, "radio "+band+" "+tag+ch+dryS(dry))
	return "ok", nil
}

func (f *fakeAP) WLAN(_ context.Context, o writeguard.WLANOp, dry bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := o.Action + " " + o.SSID + " " + o.Key + "=" + o.Value + dryS(dry)
	f.calls = append(f.calls, k)
	if e, ok := f.fail[o.Action]; ok {
		delete(f.fail, o.Action)
		return "", e
	}
	return "ok", nil
}

func dryS(d bool) string {
	if d {
		return " (dry)"
	}
	return ""
}

const apBase = "radio.1.channel=auto\nradio.2.channel=auto\nradio.3.channel=auto\n"
const apWLAN = apBase + "aaa.1.status=disabled\nwireless.1.ssid=LabNet\nwireless.1.status=enabled\nwireless.1.security=none\nwireless.1.hide_ssid=false\nwireless.1.parent=wifi-na\n"

func TestAPWorkerBaselineThenChangesAreApplied(t *testing.T) {
	f := &fakeAP{}
	w := newAPWorker(f, true, "", nil)
	ctx := context.Background()
	w.handle(ctx, apWLAN) // baseline: nothing written for what already existed
	if len(f.calls) != 0 {
		t.Fatalf("the first observation is a baseline: %v", f.calls)
	}
	w.handle(ctx, strings.Replace(apWLAN, "radio.2.channel=auto", "radio.2.channel=44", 1))
	w.handle(ctx, strings.Replace(apWLAN, "radio.2.channel=auto", "radio.2.channel=44", 1)+"aaa.2.status=disabled\nwireless.2.ssid=Second\nwireless.2.status=enabled\nwireless.2.security=none\nwireless.2.parent=wifi-ng\n")
	w.handle(ctx, apBase) // every WLAN vanishes
	want := []string{"radio 5 44", "radio 5 auto", "create Second =", "set LabNet enabled=false", "set Second enabled=false"}
	got := strings.Join(f.calls, "|")
	for _, x := range want {
		if !strings.Contains(got, x) {
			t.Fatalf("missing %q in %v", x, f.calls)
		}
	}
	if c := w.Counts(); c["applied"] != 5 || c["failed"] != 0 {
		t.Fatalf("%v", c)
	}
}

func TestAPWorkerDryRunWritesNothingAndCreateOfAnExistingWLANTurnsItOn(t *testing.T) {
	f := &fakeAP{}
	w := newAPWorker(f, false, "", nil)
	w.handle(context.Background(), apBase)
	w.handle(context.Background(), apWLAN)
	if len(f.calls) != 1 || !strings.HasSuffix(f.calls[0], "(dry)") {
		t.Fatalf("%v", f.calls)
	}
	f = &fakeAP{fail: map[string]error{"create": errors.New("an SSID named \"LabNet\" already exists: refusing to touch it")}}
	w = newAPWorker(f, true, "", nil)
	w.handle(context.Background(), apBase)
	w.handle(context.Background(), apWLAN)
	// the whole desired state is applied (W5: enable + unhide must not leave it hidden)
	if len(f.calls) < 3 || !strings.HasPrefix(f.calls[1], "set LabNet enabled=true") || !strings.HasPrefix(f.calls[2], "set LabNet hide_ssid=false") {
		t.Fatalf("an existing WLAN is switched on with its full state: %v", f.calls)
	}
}

func TestAPWorkerPersistsItsBaselineAcrossRestarts(t *testing.T) {
	path := t.TempDir() + "/st.json"
	f := &fakeAP{}
	w := newAPWorker(f, true, path, nil)
	w.handle(context.Background(), apBase)
	// a new process: the change made while it was down is applied, not baselined away
	w2 := newAPWorker(f, true, path, nil)
	w2.handle(context.Background(), strings.Replace(apBase, "radio.3.channel=auto", "radio.3.channel=6", 1))
	if len(f.calls) != 1 || f.calls[0] != "radio 24 6" {
		t.Fatalf("%v", f.calls)
	}
}

func TestAPWorkerFailureIsCountedAndDoesNotStopTheNextOp(t *testing.T) {
	f := &fakeAP{fail: map[string]error{"set": errors.New("boom")}}
	w := newAPWorker(f, true, "", nil)
	w.handle(context.Background(), apWLAN)
	w.handle(context.Background(), strings.Replace(strings.Replace(apWLAN, "radio.2.channel=auto", "radio.2.channel=36", 1), "wireless.1.status=enabled", "wireless.1.status=disabled", 1))
	if c := w.Counts(); c["failed"] != 1 || c["applied"] != 1 {
		t.Fatalf("%v %v", c, f.calls)
	}
}

func TestLabOwnedPinIsRequiredAndMustMatch(t *testing.T) {
	cfg := &config.Config{}
	cfg.Sources.Mist.APMAC = "5c5b358e6fea"
	if err := labOwnedAPCheck(cfg); err == nil {
		t.Fatal("no pin: refused")
	}
	cfg.LabOwned.APMAC = "02:aa:00:00:00:01"
	if err := labOwnedAPCheck(cfg); err == nil {
		t.Fatal("a pin for another AP: refused")
	}
	cfg.LabOwned.APMAC = "5C5B358E6FEA"
	if err := labOwnedAPCheck(cfg); err != nil {
		t.Fatalf("matching pin: %v", err)
	}
}

func TestMuxSinkRoutesByDevice(t *testing.T) {
	f := &fakeAP{}
	aw := newAPWorker(f, true, "", nil)
	aw.device = "02:00:00:aa:00:02"
	m := &muxSink{ap: aw, apMAC: "02:00:00:aa:00:02"}
	m.SystemCfg("02:00:00:aa:00:02", apBase)
	m.SystemCfg("02:00:00:aa:00:01", "switch.port.5.name=x") // the switch: no switch worker, dropped
	select {
	case txt := <-aw.ch:
		if txt != apBase {
			t.Fatal("wrong text")
		}
	default:
		t.Fatal("the AP's config must reach the AP worker")
	}
	select {
	case <-aw.ch:
		t.Fatal("the switch's config must not reach the AP worker")
	default:
	}
}

func TestReconcileAppliesWhatTheControllerAlreadyHad(t *testing.T) {
	f := &fakeAP{}
	w := newAPWorker(f, true, "", nil)
	w.reconcile = true
	w.handle(context.Background(), apBase+"radio.2.channel=44\nradio.2.ieee_mode=11naht80\n")
	got := strings.Join(f.calls, "|")
	if !strings.Contains(got, "radio 5 44") || strings.Contains(got, "80") {
		t.Fatalf("a baseline channel is applied, a baseline width is not: %v", f.calls)
	}
}

func TestARestoredPassphraseIsNotAChange(t *testing.T) {
	prev := apintent.State{Width: map[string]string{}, Power: map[string]string{}, Disabled: map[string]bool{}, Channels: map[string]string{},
		WLANs: map[string]apintent.WLAN{"X": {SSID: "X", Enabled: true, Security: "wpa2-psk", Bands: []string{"5"}}}} // PSK not persisted
	cur := prev
	cur.WLANs = map[string]apintent.WLAN{"X": {SSID: "X", Enabled: true, Security: "wpa2-psk", Bands: []string{"5"}, PSK: "hunter2hunter2"}}
	ops, _ := apintent.Diff(prev, cur)
	for _, o := range ops {
		if o.Kind == "wlan-auth" {
			t.Fatalf("rewrote an unchanged passphrase: %v", o)
		}
	}
}

// A Wi-Fi network removed in UniFi is deleted in Mist in production, switched off on a lab AP.
func TestRemovedWLANIsDeletedInProductionAndSwitchedOffInTheLab(t *testing.T) {
	for _, prod := range []bool{true, false} {
		f := &fakeAP{}
		w := newAPWorker(f, true, "", nil)
		w.deleteRemoved = prod
		ctx := context.Background()
		w.handle(ctx, apWLAN)
		w.handle(ctx, apBase) // UniFi removed LabNet
		want := "set LabNet enabled=false"
		if prod {
			want = "delete LabNet ="
		}
		if len(f.calls) != 1 || f.calls[0] != want {
			t.Fatalf("production=%v: want %q, got %v", prod, want, f.calls)
		}
	}
}

// D-122: a handed-over network the Mist template still serves is retried, not forced.
func TestHandedOverWLANWaitsForTheTemplateThenIsCreated(t *testing.T) {
	f := &fakeAP{fail: map[string]error{"create": writeguard.ErrOrgTemplateStillServes}}
	w := newAPWorker(f, true, "", nil)
	ctx := context.Background()
	w.handle(ctx, apWLAN) // baseline
	w.ensured = false     // a restart: check that what UniFi holds exists in Mist
	w.handle(ctx, apWLAN)
	if len(f.calls) != 1 || !strings.HasPrefix(f.calls[0], "create LabNet") || !w.waiting["LabNet"] {
		t.Fatalf("calls=%v waiting=%v", f.calls, w.waiting)
	}
	if c := w.Counts(); c["failed"] != 0 || c["waiting"] != 1 {
		t.Fatalf("waiting is not a failure: %v", c)
	}
	w.retryWaiting(ctx) // the template let go (the fake no longer fails)
	if len(f.calls) != 2 || w.waiting["LabNet"] {
		t.Fatalf("calls=%v waiting=%v", f.calls, w.waiting)
	}
	w.retryWaiting(ctx) // nothing left to do
	if len(f.calls) != 2 {
		t.Fatalf("retried a finished network: %v", f.calls)
	}
}

func TestHandedOverWLANAlreadyInUniFiAtFirstStartIsTakenOver(t *testing.T) {
	f := &fakeAP{fail: map[string]error{"create": writeguard.ErrOrgTemplateStillServes}}
	w := newAPWorker(f, true, "", nil)
	w.ensureOK = func(ssid string) bool { return ssid == "LabNet" }
	ctx := context.Background()
	w.handle(ctx, apWLAN) // fresh install: this is the baseline, but LabNet is handed over
	if len(f.calls) != 1 || !strings.HasPrefix(f.calls[0], "create LabNet") || !w.waiting["LabNet"] {
		t.Fatalf("calls=%v waiting=%v", f.calls, w.waiting)
	}
	// a network that is not handed over stays untouched at first start
	g := &fakeAP{}
	w2 := newAPWorker(g, true, "", nil)
	w2.ensureOK = func(ssid string) bool { return false }
	w2.handle(ctx, apWLAN)
	if len(g.calls) != 0 {
		t.Fatalf("touched a network that is not handed over: %v", g.calls)
	}
}

func TestHandedOverWLANMissingAtStartIsNotDeleted(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/state.json"
	f := &fakeAP{}
	w := newAPWorker(f, true, path, nil)
	w.handle(context.Background(), apWLAN) // baseline with LabNet saved
	// restart: the controller's first push no longer lists LabNet
	g := &fakeAP{}
	w2 := newAPWorker(g, true, path, nil)
	w2.keepAtStart = func(s string) bool { return s == "LabNet" }
	w2.handle(context.Background(), apBase)
	for _, c := range g.calls {
		if strings.HasPrefix(c, "remove LabNet") || strings.HasPrefix(c, "set LabNet enabled") {
			t.Fatalf("deleted or switched off a handed-over network at start: %v", g.calls)
		}
	}
	// while running, an explicit delete still goes through
	w2.handle(context.Background(), apWLAN)
	g.calls = nil
	w2.handle(context.Background(), apBase)
	found := false
	for _, c := range g.calls {
		if strings.HasPrefix(c, "remove LabNet") || strings.HasPrefix(c, "set LabNet enabled") {
			found = true
		}
	}
	if !found {
		t.Fatalf("a delete while running must still be applied: %v", g.calls)
	}
}

func TestFailedCreateIsRetriedAndThenGivenUp(t *testing.T) {
	ctx := context.Background()
	op := apintent.Op{Kind: "wlan-create", WLAN: apintent.WLAN{SSID: "X"}}
	// one failure, then success: retried and created
	f := &fakeAP{fail: map[string]error{"create": errors.New("mist: HTTP 500")}}
	w := newAPWorker(f, true, "", nil)
	w.exec(ctx, op)
	if !w.waiting["X"] {
		t.Fatalf("a failed create must be retried: %v", w.waiting)
	}
	w.exec(ctx, op)
	if w.waiting["X"] {
		t.Fatalf("created, still waiting: %v", w.waiting)
	}
	// a permanent failure stops after createRetries
	g := &fakeAP{}
	w2 := newAPWorker(g, true, "", nil)
	for i := 0; i < createRetries; i++ {
		g.fail = map[string]error{"create": errors.New("mist: HTTP 500")}
		w2.exec(ctx, op)
	}
	if w2.waiting["X"] {
		t.Fatalf("still retrying after %d tries", createRetries)
	}
	// a refused token is not retried at all
	h := &fakeAP{fail: map[string]error{"create": mist.ErrAuth}}
	w3 := newAPWorker(h, true, "", nil)
	w3.exec(ctx, op)
	if w3.waiting["X"] {
		t.Fatal("a refused token must not be retried")
	}
}

type dupAP struct {
	*fakeAP
	dups []string
}

func (d *dupAP) DuplicateSSIDs(context.Context) ([]string, error) { return d.dups, nil }

func TestDuplicateSSIDIsLoggedOnceAndNeverFixed(t *testing.T) {
	var lines []string
	f := &dupAP{fakeAP: &fakeAP{}, dups: []string{"HomeNet"}}
	w := newAPWorker(f, true, "", func(s string, a ...any) { lines = append(lines, fmt.Sprintf(s, a...)) })
	ctx := context.Background()
	w.checkDuplicates(ctx)
	w.checkDuplicates(ctx) // unchanged: silent
	if len(lines) != 1 || !strings.Contains(lines[0], "DRIFT") || !strings.Contains(lines[0], "HomeNet") {
		t.Fatalf("lines=%v", lines)
	}
	f.dups = nil
	w.checkDuplicates(ctx)
	if len(lines) != 2 || !strings.Contains(lines[1], "cleared") {
		t.Fatalf("lines=%v", lines)
	}
	if len(f.calls) != 0 {
		t.Fatalf("a drift check must never write: %v", f.calls)
	}
}

type actionFakeAP struct {
	*fakeAP
	actions []string
}

func (a *actionFakeAP) LED(_ context.Context, on bool, dry bool) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.actions = append(a.actions, fmt.Sprintf("led=%v%s", on, dryS(dry)))
	return "ok", nil
}

func (a *actionFakeAP) Locate(_ context.Context, loc bool, dry bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.actions = append(a.actions, fmt.Sprintf("locate=%v%s", loc, dryS(dry)))
	return nil
}

func (a *actionFakeAP) KickClient(_ context.Context, mac string, dry bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.actions = append(a.actions, fmt.Sprintf("kick=%s%s", mac, dryS(dry)))
	return nil
}

func (a *actionFakeAP) SyncBlocked(_ context.Context, macs []string, dry bool) (bool, int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.actions = append(a.actions, fmt.Sprintf("blocked=[%s]%s", strings.Join(macs, ","), dryS(dry)))
	return true, len(macs), nil
}

func (a *actionFakeAP) ReadBlocked(context.Context) ([]string, error) {
	return nil, nil // simulate Mist drift (empty on Mist while UniFi holds 1)
}

func TestAPWorkerQuickWinsCommandsLEDAndWLANFlags(t *testing.T) {
	f := &actionFakeAP{fakeAP: &fakeAP{}}
	dir := t.TempDir()
	w := newAPWorker(f, true, dir+"/ap-state.json", nil)
	w.blockedSource = func(context.Context) ([]string, error) {
		return []string{"02:00:00:aa:bb:cc"}, nil
	}
	ctx := context.Background()

	// 1. Startup blockedSource syncs existing blocked clients and kicks newly discovered ones.
	w.reconcileBlocked(ctx)

	// 2. First LED in setparam establishes baseline (no write); flipping it writes LED.
	tTrue, tFalse := true, false
	w.handleAction(ctx, apAction{kind: "setparam", led: &tTrue})
	w.handleAction(ctx, apAction{kind: "setparam", led: &tFalse})

	// 3. Locate / Unlocate, Kick, Block, Unblock commands.
	w.handleAction(ctx, apAction{kind: "cmd", cmd: "set-locate", body: []byte(`{"_type":"cmd","cmd":"set-locate"}`)})
	w.handleAction(ctx, apAction{kind: "cmd", cmd: "unset-locate", body: []byte(`{"_type":"cmd","cmd":"unset-locate"}`)})
	w.handleAction(ctx, apAction{kind: "cmd", cmd: "kick-sta", body: []byte(`{"_type":"cmd","cmd":"kick-sta","mac":"02:00:00:11:22:33"}`)})
	w.handleAction(ctx, apAction{kind: "cmd", cmd: "block-sta", body: []byte(`{"_type":"cmd","cmd":"block-sta","mac":"02:00:00:44:55:66"}`)})
	w.handleAction(ctx, apAction{kind: "cmd", cmd: "unblock-sta", body: []byte(`{"_type":"cmd","cmd":"unblock-sta","mac":"02:00:00:44:55:66"}`)})

	wantAct := []string{
		"blocked=[020000aabbcc]",
		"kick=020000aabbcc",
		"led=false",
		"locate=true",
		"locate=false",
		"kick=020000112233",
		"blocked=[020000445566,020000aabbcc]",
		"kick=020000445566",
		"blocked=[020000aabbcc]",
	}
	if strings.Join(f.actions, "|") != strings.Join(wantAct, "|") {
		t.Fatalf("actions = %v, want %v", f.actions, wantAct)
	}

	// 4. Per-SSID isolation, U-APSD (inverted to disable_uapsd), and 802.11r roam_mode.
	cfg0 := apWLAN + "wireless.1.l2_isolation=disabled\nwireless.1.uapsd=enabled\naaa.1.ft.status=disabled\n"
	cfg1 := apWLAN + "wireless.1.l2_isolation=enabled\nwireless.1.uapsd=disabled\naaa.1.ft.status=enabled\n"
	w.handle(ctx, cfg0)
	w.handle(ctx, cfg1)
	wantWLAN := []string{
		"set LabNet isolation=true",
		"set LabNet disable_uapsd=true",
		"set LabNet roam_mode=11r",
	}
	if strings.Join(f.calls, "|") != strings.Join(wantWLAN, "|") {
		t.Fatalf("wlan calls = %v, want %v", f.calls, wantWLAN)
	}

	// 5. Periodic 5m blocked-client check logs drift once and never writes (D-106).
	var driftLogs []string
	w.logf = func(s string, a ...any) { driftLogs = append(driftLogs, fmt.Sprintf(s, a...)) }
	beforeAct := len(f.actions)
	w.checkBlockedDrift(ctx)
	w.checkBlockedDrift(ctx)
	if len(driftLogs) != 1 || !strings.Contains(driftLogs[0], "DRIFT") || len(f.actions) != beforeAct {
		t.Fatalf("drift must log once and never write: logs=%v actions=%v", driftLogs, f.actions[beforeAct:])
	}
}
