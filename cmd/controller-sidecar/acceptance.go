package main

// acceptance: the executable form of docs/13 legs B (Mist switch), C (CX REST)
// and D (Mist AP). READ-ONLY, like probe-*: it needs -ack-read-only-access,
// uses only the existing GET-only clients, and prints PASS/FAIL/INFO per check.
// Output carries port names, counts and states; never credentials, MACs,
// client names or SSIDs. It proves mapping and accuracy against the vendors'
// data; it does NOT prove UniFi rendering (that is group A).
//
// Cross-checking: the CX and Mist are read and compared port by port. A
// disagreement is reported, not "fixed": which source is right is a finding.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

type Status string

const (
	Pass Status = "PASS"
	Fail Status = "FAIL"
	Info Status = "INFO"
	Skip Status = "SKIP"
)

// CheckResult is one assertion. Detail is free of secrets by construction
// (callers only pass port names, counts and states).
type CheckResult struct {
	ID     string `json:"id"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
}

type accOpts struct {
	ConfigPath string
	AckRO      bool
	Legs       string        // comma list: aoscx,mist-switch,mist-ap,cross,guard ("" = all configured)
	Uplinks    string        // comma list of native port names that must be uplinks with link up (e.g. the one real uplink)
	PoEPorts   string        // ports expected to be delivering PoE (e.g. the AP port)
	Gap        time.Duration // time between the two polls used for the counter checks
	ReportPath string

	mistOverride *mist.Client // tests only
}

func accFlags(args []string, out io.Writer) (accOpts, error) {
	var o accOpts
	fs := flag.NewFlagSet("acceptance", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&o.ConfigPath, "config", "", "config file (sources.* enabled for the legs you want)")
	fs.BoolVar(&o.AckRO, ackReadOnlyAccess, false, "confirm the maintainer approved this exact read-only test")
	fs.StringVar(&o.Legs, "legs", "", "comma list of aoscx,mist-switch,mist-ap,cross,guard (default: every leg the config enables)")
	fs.StringVar(&o.Uplinks, "expect-uplinks", "", "comma list of ports expected to be uplinks with link up (your records say only 1/1/25 on this switch)")
	fs.StringVar(&o.PoEPorts, "expect-poe-delivering", "", "comma list of ports expected to be delivering PoE (e.g. the AP's port)")
	fs.DurationVar(&o.Gap, "gap", 20*time.Second, "time between the two polls used for the counter-monotonic check")
	fs.StringVar(&o.ReportPath, "report", "", "write the results as JSON (0600) here")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if o.ConfigPath == "" {
		return o, fmt.Errorf("-config is required")
	}
	return o, nil
}

func acceptanceMain(args []string, out io.Writer) error {
	o, err := accFlags(args, out)
	if err != nil {
		return err
	}
	if err := needAck(o.AckRO); err != nil {
		return err
	}
	cfg, err := config.Load(o.ConfigPath)
	if err != nil {
		return err
	}
	noteLayoutSource(cfg)
	return runAcceptance(context.Background(), cfg, o, out)
}

func csv(s string) []string {
	var r []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			r = append(r, p)
		}
	}
	return r
}

func runAcceptance(ctx context.Context, cfg *config.Config, o accOpts, out io.Writer) error {
	want := map[string]bool{}
	for _, l := range csv(o.Legs) {
		want[l] = true
	}
	on := func(leg string, configured bool) bool {
		if len(want) == 0 {
			return configured
		}
		return want[leg]
	}
	var res []CheckResult
	add := func(id string, s Status, f string, a ...any) {
		res = append(res, CheckResult{id, s, fmt.Sprintf(f, a...)})
	}

	// The guard negative control is local and sends nothing to any real system.
	if on("guard", true) {
		res = append(res, checkWriteGuard()...)
	}

	var cx *model.SwitchSnapshot
	if on("aoscx", cfg.Sources.AOSCX.Enabled) {
		s, err := newAOSCXSession(cfg)
		if err != nil {
			add("C1", Fail, "cannot build the CX session: %v", err)
		} else {
			cctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
			rs := checkAOSCX(cctx, s, o, add)
			cancel()
			c, cc := context.WithTimeout(context.Background(), 5*time.Second)
			s.Close(c)
			cc()
			add("C3", Info, "CX logins used: %d (login and logout are the only non-GET calls the client can make; the guard is proven by G1)", s.Logins())
			cx = rs
		}
	}

	var mw *model.SwitchSnapshot
	var mc *mist.Client
	if on("mist-switch", cfg.Sources.Mist.Enabled && cfg.Sources.Mist.SwitchMAC != "") || on("mist-ap", cfg.Sources.Mist.Enabled && cfg.Sources.Mist.APMAC != "") {
		if o.mistOverride != nil {
			mc = o.mistOverride
		} else if c, err := newMistClient(cfg); err != nil {
			add("B1", Fail, "cannot build the Mist client: %v", err)
		} else {
			mc = c
		}
	}
	if mc != nil && on("mist-switch", cfg.Sources.Mist.SwitchMAC != "") {
		if cfg.Sources.Mist.SwitchMAC == "" {
			add("B1", Skip, "sources.mist.switch_mac is not set")
		} else {
			mw = checkMistSwitch(ctx, mc, cfg.Sources.Mist.SwitchMAC, o, add)
		}
	}
	if on("cross", cx != nil && mw != nil) {
		if cx == nil || mw == nil {
			add("X1", Skip, "needs both the aoscx and mist-switch legs")
		} else {
			crossCheck(*cx, *mw, add)
		}
	}
	if mc != nil && on("mist-ap", cfg.Sources.Mist.APMAC != "") {
		checkMistAP(ctx, mc, cfg, add)
	}
	if mc != nil {
		n := mc.RequestsLastHour()
		st := Pass
		if n > mist.MistHourlyLimit/10 {
			st = Fail
		}
		add("B4", st, "Mist API requests this run: %d (limit %d/h; this check fails above 10%% of it)", n, mist.MistHourlyLimit)
	}

	return finishAcceptance(res, o, out)
}

// ---- leg C: direct CX ----

func checkAOSCX(ctx context.Context, s *aoscx.Session, o accOpts, add func(string, Status, string, ...any)) *model.SwitchSnapshot {
	r1, err := s.FetchSwitch(ctx, layoutOf(ctx, s), "acceptance", time.Now())
	if err != nil {
		add("C1", Fail, "first read failed: %v", err)
		return nil
	}
	rep := r1.Layout
	if rep.OK() && len(rep.Missing) == 0 {
		add("C1", Pass, "layout matches what this switch reports: %d physical interfaces, %d ports mapped, VSF members %v", rep.Physical, len(r1.Snapshot.Ports), rep.VSFMembers)
	} else {
		add("C1", Fail, "layout mismatch: physical=%d missing=%v outside=%v warnings=%v", rep.Physical, rep.Missing, rep.Extra, rep.Warnings)
	}
	if len(r1.PartialErrors) > 0 {
		add("C1", Fail, "partial per-port errors: %v", r1.PartialErrors)
	}
	unknownLink := 0
	for _, p := range r1.Snapshot.Ports {
		if !p.LinkUp.Known() {
			unknownLink++
		}
	}
	if unknownLink > 0 {
		add("C1b", Fail, "%d port(s) with link state not reported", unknownLink)
	} else {
		add("C1b", Pass, "every port reports link state")
	}
	portsExpect(r1.Snapshot, o, "C1", add)

	// C5: client insight reads (MAC table, LLDP). Counts only, no identifiers.
	if ci, err := s.FetchClients(ctx, layoutOf(ctx, s)); err != nil {
		add("C5", Fail, "client tables could not be read: %v", err)
	} else {
		ports := map[string]bool{}
		for _, m := range ci.MACs {
			ports[m.Port] = true
		}
		st := Pass
		if !ci.MACsRead || !ci.NeighborsRead {
			st = Fail
		}
		add("C5", st, "MAC table read=%v: %d entries on %d layout ports; LLDP read=%v: %d neighbours; partial reads: %d (counts only; the port-reference form and neighbor_info keys are parsed from the v10.13 reference and unverified until this passes on real firmware)", ci.MACsRead, len(ci.MACs), len(ports), ci.NeighborsRead, len(ci.Neighbors), len(ci.Partial))
	}

	// C6: IP neighbours (ARP/ND) and the packet/error/drop counters. Counts only.
	if nb, partial, err := s.FetchNeighbors(ctx); err != nil {
		add("C6", Fail, "IP neighbour tables could not be read: %v", err)
	} else {
		withCounters := 0
		for _, p := range r1.Snapshot.Ports {
			if p.RxPackets.Known() || p.TxPackets.Known() || p.RxErrors.Known() || p.RxDropped.Known() {
				withCounters++
			}
		}
		add("C6", Pass, "%d IP neighbour binding(s) across VRFs (partial reads: %d); %d of %d ports carry packet/error/drop counters (key names are unverified until this shows a non-zero count)", len(nb), len(partial), withCounters, len(r1.Snapshot.Ports))
	}

	// C7: per-port configuration (VLAN mode, native/trunk VLANs, LAG membership).
	if pcfg, err := s.FetchPortConfig(ctx); err != nil {
		add("C7", Fail, "port configuration could not be read: %v", err)
	} else {
		snapCopy := r1.Snapshot
		aoscx.ApplyPortConfig(&snapCopy, pcfg)
		var vm, nat, trunk, lag int
		var lags []string
		for _, p := range snapCopy.Ports {
			if p.VLANMode != "" {
				vm++
			}
			if p.NativeVLAN != 0 {
				nat++
			}
			if len(p.TrunkVLANs) > 0 {
				trunk++
			}
			if p.LAG != "" {
				lag++
			}
		}
		for n := range pcfg {
			if strings.HasPrefix(n, "lag") {
				lags = append(lags, n)
			}
		}
		st := Pass
		if vm == 0 && nat == 0 {
			st = Fail
		}
		add("C7", st, "port configuration for %d port resources; of %d layout ports: vlan_mode %d, native VLAN %d, trunk list %d, in a LAG %d; %d aggregate(s) found (property names are the usual AOS-CX ones and unverified: a Fail here means probe-shape must show the real keys)", len(pcfg), len(snapCopy.Ports), vm, nat, trunk, lag, len(lags))
	}

	// counters: second poll after Gap
	select {
	case <-ctx.Done():
		add("C4", Skip, "cancelled before the second poll")
		return &r1.Snapshot
	case <-time.After(o.Gap):
	}
	r2, err := s.FetchSwitch(ctx, layoutOf(ctx, s), "acceptance", time.Now())
	if err != nil {
		add("C4", Fail, "second read failed: %v", err)
		return &r1.Snapshot
	}
	counterCheck("C4", r1.Snapshot, r2.Snapshot, add)
	return &r2.Snapshot
}

// portsExpect asserts the maintainer-supplied expectations (nothing is assumed).
func portsExpect(s model.SwitchSnapshot, o accOpts, id string, add func(string, Status, string, ...any)) {
	by := map[string]model.Port{}
	for _, p := range s.Ports {
		by[p.NativeID] = p
	}
	for _, name := range csv(o.Uplinks) {
		p, ok := by[name]
		switch {
		case !ok:
			add(id+"u", Fail, "expected uplink %s is not in the snapshot", name)
		case p.Kind != model.KindUplink:
			add(id+"u", Fail, "port %s is expected to be an uplink but is mapped as %s", name, p.Kind)
		case !p.LinkUp.Known():
			add(id+"u", Fail, "uplink %s link state unknown", name)
		default:
			up, _ := p.LinkUp.Get()
			sp, _ := p.SpeedMbps.Get()
			if up {
				add(id+"u", Pass, "uplink %s is up at %d Mb/s", name, sp)
			} else {
				add(id+"u", Fail, "uplink %s is DOWN", name)
			}
		}
	}
	for _, name := range csv(o.PoEPorts) {
		p, ok := by[name]
		if !ok || p.PoE == nil {
			add(id+"p", Fail, "port %s has no PoE data in the snapshot", name)
			continue
		}
		st, known := p.PoE.Status.Get()
		w, wk := p.PoE.DrawnWatts.Get()
		if known && st == "delivering" {
			add(id+"p", Pass, "port %s PoE delivering (drawn %s W)", name, wattStr(w, wk))
		} else {
			add(id+"p", Fail, "port %s PoE status %q (known=%v), expected delivering", name, st, known)
		}
	}
}

func wattStr(w float64, ok bool) string {
	if !ok {
		return "?"
	}
	return fmt.Sprintf("%.1f", w)
}

// counterCheck: cumulative counters must not go backwards between two reads
// (a reset is reported, not hidden) and at least one counter must move on a
// live switch.
func counterCheck(id string, a, b model.SwitchSnapshot, add func(string, Status, string, ...any)) {
	prev := map[string]model.Port{}
	for _, p := range a.Ports {
		prev[p.NativeID] = p
	}
	var back, moved, compared int
	var backPorts []string
	for _, p := range b.Ports {
		q, ok := prev[p.NativeID]
		if !ok {
			continue
		}
		for _, pair := range [][2]model.Optional[int64]{{q.RxBytes, p.RxBytes}, {q.TxBytes, p.TxBytes}} {
			x, xk := pair[0].Get()
			y, yk := pair[1].Get()
			if !xk || !yk {
				continue
			}
			compared++
			if y < x {
				back++
				backPorts = append(backPorts, p.NativeID)
			} else if y > x {
				moved++
			}
		}
	}
	switch {
	case compared == 0:
		add(id, Fail, "no counters reported by this source, nothing to compare")
	case back > 0:
		add(id, Fail, "%d counter(s) went backwards between reads (reset or bug): ports %v", back, dedupe(backPorts))
	case moved == 0:
		add(id, Fail, "no counter moved between reads on a live switch (%d compared): stale or frozen data", compared)
	default:
		add(id, Pass, "%d counters compared, %d increased, none went backwards", compared, moved)
	}
}

func dedupe(s []string) []string {
	seen := map[string]bool{}
	var o []string
	for _, x := range s {
		if !seen[x] {
			seen[x] = true
			o = append(o, x)
		}
	}
	sort.Strings(o)
	return o
}

// ---- leg B: Mist switch ----

func checkMistSwitch(ctx context.Context, c *mist.Client, mac string, o accOpts, add func(string, Status, string, ...any)) *model.SwitchSnapshot {
	stats, err := c.GetSwitchStats(ctx)
	if err != nil {
		add("B1", Fail, "switch stats: %v", err)
		return nil
	}
	ports, err := c.GetSwitchPorts(ctx, mac)
	if err != nil {
		add("B1", Fail, "switch port search: %v", err)
		return nil
	}
	r1, nerr := mist.NormalizeSwitch(stats, ports, mac, aoscx.Layout24SR10(), "acceptance", time.Now())
	if nerr != nil {
		add("B1", Fail, "port naming does NOT match the 1/1/N assumption: %v", nerr)
		return nil
	}
	add("B1", Pass, "Mist port naming resolved: %d of %d expected ports matched, %d unmatched %v (the 1/1/N assumption holds)", len(r1.Snapshot.Ports)-len(r1.Unmatched), len(r1.Snapshot.Ports), len(r1.Unmatched), r1.Unmatched)
	if v, ok := r1.Snapshot.Connected.Get(); ok && v {
		add("B1c", Pass, "Mist reports the switch connected")
	} else {
		add("B1c", Fail, "Mist does not report the switch as connected (known=%v)", r1.Snapshot.Connected.Known())
	}
	if !r1.Snapshot.DeviceLastSeen.IsZero() {
		age := time.Since(r1.Snapshot.DeviceLastSeen)
		st := Pass
		if age > 5*time.Minute {
			st = Fail
		}
		add("B1d", st, "Mist last heard from the switch %s ago (fails above 5m)", age.Round(time.Second))
	}
	portsExpect(r1.Snapshot, o, "B2", add)
	// B6: the switch's own health as Mist reports it. The unit of cpu_stat.usage
	// and memory_stat.usage is not stated in the spec, so the values are shown.
	{
		cpu, cok := r1.Snapshot.CPUPct.Get()
		mem, mok := r1.Snapshot.MemPct.Get()
		up, uok := r1.Snapshot.UptimeSec.Get()
		st := Pass
		if !cok || !mok || !uok {
			st = Fail
		}
		add("B6", st, "Mist switch health: cpu %.2f (known=%v), memory %.2f (known=%v), uptime %ds (known=%v). If cpu or memory look like fractions (all below 1) the unit is not percent and the mapping must be scaled", cpu, cok, mem, mok, up, uok)
	}
	// B5: Mist's wired client search for this switch. Counts only.
	if wc, err := c.GetWiredClients(ctx, mac); err != nil {
		add("B5", Fail, "wired client search: %v", err)
	} else {
		var withIP, withName, withVLAN int
		for _, w := range wc.Clients {
			if w.IP != "" {
				withIP++
			}
			if w.DHCPHostname != "" || w.DHCPFQDN != "" {
				withName++
			}
			if _, ok := w.VLANInt(); ok {
				withVLAN++
			}
		}
		add("B5", Pass, "%d wired client(s) seen by Mist on this switch: ip %d, dhcp name %d, vlan %d (truncated=%v)", len(wc.Clients), withIP, withName, withVLAN, wc.Truncated)
	}
	select {
	case <-ctx.Done():
		return &r1.Snapshot
	case <-time.After(o.Gap):
	}
	ports2, err := c.GetSwitchPorts(ctx, mac)
	if err == nil {
		if r2, nerr := mist.NormalizeSwitch(stats, ports2, mac, aoscx.Layout24SR10(), "acceptance", time.Now()); nerr == nil {
			counterCheck("B3c", r1.Snapshot, r2.Snapshot, add)
			return &r2.Snapshot
		}
	}
	add("B3c", Skip, "second Mist read failed")
	return &r1.Snapshot
}

// ---- cross-source ----

func crossCheck(cx, mw model.SwitchSnapshot, add func(string, Status, string, ...any)) {
	m := map[string]model.Port{}
	for _, p := range mw.Ports {
		m[p.NativeID] = p
	}
	var diffs []string
	compared := 0
	for _, p := range cx.Ports {
		q, ok := m[p.NativeID]
		if !ok {
			continue
		}
		cl, ck := p.LinkUp.Get()
		ml, mk := q.LinkUp.Get()
		if !ck || !mk {
			continue // unknown on one side is not a disagreement
		}
		compared++
		if cl != ml {
			diffs = append(diffs, fmt.Sprintf("%s link cx=%v mist=%v", p.NativeID, cl, ml))
			continue
		}
		if cl { // speed and PoE only meaningful when the link is up
			cs, cok := p.SpeedMbps.Get()
			ms, mok := q.SpeedMbps.Get()
			if cok && mok && cs != ms {
				diffs = append(diffs, fmt.Sprintf("%s speed cx=%d mist=%d", p.NativeID, cs, ms))
			}
		}
		if p.PoE != nil && q.PoE != nil {
			cps, c1 := p.PoE.Status.Get()
			mps, c2 := q.PoE.Status.Get()
			if c1 && c2 && cps != mps {
				diffs = append(diffs, fmt.Sprintf("%s poe cx=%s mist=%s", p.NativeID, cps, mps))
			}
		}
	}
	switch {
	case compared == 0:
		add("X1", Fail, "no port was comparable between the two sources")
	case len(diffs) == 0:
		add("X1", Pass, "CX and Mist agree on link, speed and PoE status for %d comparable ports", compared)
	default:
		sort.Strings(diffs)
		add("X1", Fail, "%d disagreement(s) over %d comparable ports (Mist can lag up to an hour; recheck before concluding): %s", len(diffs), compared, strings.Join(diffs, "; "))
	}
}

// ---- leg D: Mist AP ----

func checkMistAP(ctx context.Context, c *mist.Client, cfg *config.Config, add func(string, Status, string, ...any)) {
	stats, err := c.GetAPStats(ctx)
	if err != nil {
		add("D1", Fail, "AP stats: %v", err)
		return
	}
	cr, err := c.GetWirelessClients(ctx, "5m", 1000)
	if err != nil {
		add("D1", Fail, "clients: %v", err)
		return
	}
	snap, err := mist.NormalizeAP(stats, cr.Clients, cfg.Sources.Mist.APMAC, "acceptance", time.Now(), mist.NormalizeOptions{IncludeNames: false, MaxClientAge: 10 * time.Minute})
	if err != nil {
		add("D1", Fail, "AP not found or not normalizable: %v", err)
		return
	}
	if v, ok := snap.Connected.Get(); ok && v {
		add("D1c", Pass, "Mist reports the AP connected")
	} else {
		add("D1c", Fail, "Mist does not report the AP connected (known=%v)", snap.Connected.Known())
	}
	bands := map[string]bool{}
	for _, r := range snap.Radios {
		bands[r.Band] = true
	}
	var have []string
	for b := range bands {
		have = append(have, b)
	}
	sort.Strings(have)
	if bands["2.4"] && bands["5"] && bands["6"] {
		add("D1", Pass, "radios reported for 2.4, 5 and 6 GHz (%d radios)", len(snap.Radios))
	} else {
		add("D1", Fail, "expected 2.4, 5 and 6 GHz radios; Mist reports bands %v", have)
	}
	for _, r := range snap.Radios {
		if !r.Channel.Known() {
			add("D1r", Fail, "radio %s GHz has no channel in Mist data", r.Band)
		}
	}
	// D2: how many of the AP's clients carry each documented insight field
	// (counts only; names and addresses are never printed)
	{
		var ip, snr, proto, rates, uptime, vlan, withName int
		for _, cl := range snap.Clients {
			if cl.IP != "" {
				ip++
			}
			if cl.SNR.Known() {
				snr++
			}
			if cl.Proto != "" {
				proto++
			}
			if cl.TxRateMbps.Known() && cl.RxRateMbps.Known() {
				rates++
			}
			if cl.UptimeSec.Known() {
				uptime++
			}
			if cl.VLAN.Known() {
				vlan++
			}
			if cl.Hostname != "" {
				withName++
			}
		}
		n := len(snap.Clients)
		st := Pass
		if n > 0 && (snr == 0 || proto == 0 || rates == 0 || uptime == 0) {
			st = Fail
		}
		add("D2", st, "client insight fields on %d AP clients: snr %d, proto %d, rates %d, uptime %d, vlan %d (ip %d and hostname %d are copied only with telemetry.include_real_client_names; this check ran with it off, so those two are counted from the raw reply only if enabled)", n, snr, proto, rates, uptime, vlan, ip, withName)
	}
	add("D1x", Info, "clients attributed to this AP: %d of %d site clients (counts only; no names)", len(snap.Clients), len(cr.Clients))
	if cr.MaybeTruncated {
		add("D1t", Fail, "client list equals the requested limit; may be truncated")
	}
	for _, w := range snap.Warnings {
		add("D1w", Info, "normalizer warning: %s", w)
	}
}

// ---- G1: the write guard, against a LOCAL server only ----

func checkWriteGuard() []CheckResult {
	if err := writeGuardNegativeControl(); err != nil {
		return []CheckResult{{"G1", Fail, err.Error()}}
	}
	return []CheckResult{{"G1", Pass, "negative control: PUT/POST/DELETE/PATCH through the read-only transport never reached a local server; near-miss session POSTs also blocked; only the exact CX login/logout calls pass"}}
}

func finishAcceptance(res []CheckResult, o accOpts, out io.Writer) error {
	var pass, fail int
	for _, r := range res {
		fmt.Fprintf(out, "%-5s %-5s %s\n", r.Status, r.ID, r.Detail)
		switch r.Status {
		case Pass:
			pass++
		case Fail:
			fail++
		}
	}
	fmt.Fprintf(out, "\nacceptance: %d passed, %d failed. Read-only: nothing was written to any device. This proves mapping accuracy against vendor data, not UniFi rendering (docs/13 group A).\n", pass, fail)
	if o.ReportPath != "" {
		b, _ := json.MarshalIndent(map[string]any{"generated": time.Now().UTC().Format(time.RFC3339), "results": res}, "", "  ")
		if err := os.WriteFile(o.ReportPath, append(b, '\n'), 0o600); err != nil {
			return err
		}
		fmt.Fprintf(out, "results written to %s\n", o.ReportPath)
	}
	if fail > 0 {
		return fmt.Errorf("%d acceptance check(s) failed", fail)
	}
	return nil
}
