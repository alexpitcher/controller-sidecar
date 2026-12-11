package main

// probe-aoscx / probe-mist: one read-only look at the real thing, printed in
// summary form (no client MACs or names). This is how the maintainer checks the
// adapters against real firmware/cloud data (docs/07 M2, M3) before any
// emulated device reports it.

import (
	"context"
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
)

func probeFlags(name string, args []string) (cfgPath string, ack bool, err error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.StringVar(&cfgPath, "config", "", "config file")
	fs.BoolVar(&ack, ackReadOnlyAccess, false, "confirm the maintainer approved this exact read-only test")
	if err = fs.Parse(args); err != nil {
		return
	}
	if cfgPath == "" {
		err = fmt.Errorf("-config is required")
	}
	return
}

func probeAOSCXMain(args []string) error {
	// -aggregates is this command's own flag; the rest is shared.
	aggregates := false
	rest := args[:0:0]
	for _, a := range args {
		if a == "-aggregates" || a == "--aggregates" {
			aggregates = true
			continue
		}
		rest = append(rest, a)
	}
	cfgPath, ack, err := probeFlags("probe-aoscx", rest)
	if err != nil {
		return err
	}
	if err := needAck(ack); err != nil {
		return err
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	noteLayoutSource(cfg)
	s, err := newAOSCXSession(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	defer func() {
		c, cc := context.WithTimeout(context.Background(), 5*time.Second)
		defer cc()
		s.Close(c) // free the switch's session slot (max 6 per user)
	}()
	if err := probeAOSCX(ctx, s, cfg.Sources.AOSCX.APIVersion, os.Stdout); err != nil {
		return err
	}
	if aggregates {
		return probeAggregates(ctx, s, os.Stdout)
	}
	return nil
}

// probeAggregates prints what a hypervisor persona on a link aggregation group
// would be given (docs/36): each group's members, which of them the switch
// reports as forwarding, and how many addresses were learned on it. Counts and
// port names only. It reads the MAC tables (GET), as the service does.
func probeAggregates(ctx context.Context, s *aoscx.Session, w io.Writer) error {
	layout := layoutOf(ctx, s)
	res, err := s.FetchSwitch(ctx, layout, "probe", time.Now())
	if err != nil {
		return err
	}
	ci, err := s.FetchClients(ctx, layout)
	if err != nil {
		return err
	}
	for _, p := range ci.Partial {
		fmt.Fprintf(w, "partial: %s\n", p)
	}
	snap := res.Snapshot
	ci.Apply(&snap)
	link := map[string]string{}
	for _, p := range snap.Ports {
		link[p.NativeID] = "?"
		if v, ok := p.LinkUp.Get(); ok {
			link[p.NativeID] = map[bool]string{true: "up", false: "down"}[v]
		}
	}
	fmt.Fprintf(w, "link aggregation groups: %d; MAC table read completely: %v; addresses on layout ports: %d\n", len(snap.Aggregates), snap.AggregateMACsKnown, len(snap.MACs))
	for _, a := range snap.Aggregates {
		var members []string
		for _, m := range a.Members {
			state, known := link[m]
			if !known {
				state = "not a layout port"
			}
			members = append(members, m+" (link "+state+")")
		}
		distinct, vlans := map[string]bool{}, map[int]bool{}
		for _, m := range a.MACs {
			distinct[m.MAC], vlans[m.VLAN] = true, true
		}
		fwd := "the switch did not say"
		if a.ActiveMembers != nil {
			fwd = strings.Join(a.ActiveMembers, ", ")
		}
		fmt.Fprintf(w, "  %s: members %s; forwarding: %s; %d address(es) learned (%d rows in %d VLAN(s))\n",
			a.Name, strings.Join(members, ", "), fwd, len(distinct), len(a.MACs), len(vlans))
	}
	if len(snap.Aggregates) == 0 {
		fmt.Fprintf(w, "  none reported: a hypervisor entry naming an aggregate would not attach\n")
	}
	return nil
}

func probeAOSCX(ctx context.Context, s *aoscx.Session, version string, w io.Writer) error {
	layout := layoutOf(ctx, s)
	res, err := s.FetchSwitch(ctx, layout, "probe", time.Now())
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "AOS-CX REST %s: %d ports in layout, %d out-of-layout interfaces\n", version, len(res.Snapshot.Ports), len(res.Unmapped))
	maxOf := map[string]string{}
	for _, sp := range layout {
		maxOf[sp.NativeID] = "?"
		if sp.CapableMbps > 0 {
			maxOf[sp.NativeID] = fmt.Sprint(sp.CapableMbps)
		}
	}
	fmt.Fprintf(w, "%-8s %-10s %-8s %-6s %-6s %-9s %-11s %-7s %-14s %s\n", "port", "kind", "maxMbps", "admin", "link", "speedMbps", "poe", "drawnW", "rxBytes", "txBytes")
	for _, p := range res.Snapshot.Ports {
		admin, link, speed, poe, drawn := "?", "?", "?", "-", "?"
		if v, ok := p.AdminUp.Get(); ok {
			admin = map[bool]string{true: "up", false: "down"}[v]
		}
		if v, ok := p.LinkUp.Get(); ok {
			link = map[bool]string{true: "up", false: "down"}[v]
		}
		if v, ok := p.SpeedMbps.Get(); ok {
			speed = fmt.Sprint(v)
		}
		if p.PoE != nil {
			poe = "?"
			if v, ok := p.PoE.Status.Get(); ok {
				poe = string(v)
			}
			if v, ok := p.PoE.DrawnWatts.Get(); ok {
				drawn = fmt.Sprintf("%.1f", v)
			}
		}
		fmt.Fprintf(w, "%-8s %-10s %-8s %-6s %-6s %-9s %-11s %-7s %-14s %s\n", p.NativeID, p.Kind, maxOf[p.NativeID], admin, link, speed, poe, drawn, optStr(p.RxBytes.Get()), optStr(p.TxBytes.Get()))
	}
	if res.NoPoE {
		fmt.Fprintf(w, "PoE: %s\n", aoscx.NoPoENote)
	}
	rep := res.Layout
	fmt.Fprintf(w, "layout discovery: %d physical (type=system, member/slot/port) interfaces; missing %v; outside layout %v; VSF members %v\n", rep.Physical, rep.Missing, rep.Extra, rep.VSFMembers)
	for _, x := range rep.Warnings {
		fmt.Fprintf(w, "layout warning: %s\n", x)
	}
	// What the check compares depends on where the layout came from: one read
	// from the switch itself agrees with the switch by construction.
	if useDeviceLayout {
		fmt.Fprintf(w, "layout: read from the switch itself (personas.switch.unifi_model is auto), so there is no expected shape to compare it with. A port is uplink-class when its connector is a cage or its maximum speed is %d Mb/s or more; a port that reports neither is access\n", aoscx.UplinkMinMbps)
	} else {
		fmt.Fprintf(w, "layout: the built-in CX 6300M 24SR10 layout (a persona is named), compared with what the switch reports\n")
	}
	if rep.OK() {
		fmt.Fprintf(w, "layout check: %s\n", aoscx.LayoutSummary(layout, rep))
	}
	sort.Strings(res.Unmapped)
	fmt.Fprintf(w, "out-of-layout interfaces (never reported as ports; of these only one named lagN with members is a link aggregation group): %v\n", res.Unmapped)
	for _, e := range res.PartialErrors {
		fmt.Fprintf(w, "partial: %s\n", e)
	}
	fmt.Fprintf(w, "('?' = the switch did not report it; unavailable is not down. Nothing was written to the switch.)\n")
	return nil
}

func probeMistMain(args []string) error {
	cfgPath, ack, err := probeFlags("probe-mist", args)
	if err != nil {
		return err
	}
	if err := needAck(ack); err != nil {
		return err
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	noteLayoutSource(cfg)
	c, err := newMistClient(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := probeMist(ctx, c, cfg.Sources.Mist.APMAC, cfg.Telemetry.Names(), os.Stdout); err != nil {
		return err
	}
	if cfg.Sources.Mist.SwitchMAC != "" {
		fmt.Fprintln(os.Stdout)
		return probeMistSwitch(ctx, c, cfg.Sources.Mist.SwitchMAC, os.Stdout)
	}
	return nil
}

func probeMist(ctx context.Context, c *mist.Client, apMAC string, names bool, w io.Writer) error {
	stats, err := c.GetAPStats(ctx)
	if err != nil {
		return err
	}
	cr, err := c.GetWirelessClients(ctx, "5m", 1000)
	if err != nil {
		return err
	}
	snap, err := mist.NormalizeAP(stats, cr.Clients, apMAC, "probe", time.Now(), mist.NormalizeOptions{IncludeNames: names, MaxClientAge: 10 * time.Minute})
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Mist: %d APs at the site; configured AP found\n", len(stats))
	if v, ok := snap.Connected.Get(); ok {
		fmt.Fprintf(w, "connected: %v\n", v)
	} else {
		fmt.Fprintf(w, "connected: ? (not reported)\n")
	}
	if v, ok := snap.UptimeSec.Get(); ok {
		fmt.Fprintf(w, "uptime: %ds\n", v)
	}
	for _, r := range snap.Radios {
		fmt.Fprintf(w, "radio %-3s GHz channel=%s width=%s power=%s clients=%s\n", r.Band, optStr(r.Channel.Get()), optStr(r.WidthMHz.Get()), optStr(r.TxPowerDBm.Get()), optStr(r.NumClients.Get()))
	}
	fmt.Fprintf(w, "clients attributed to this AP: %d (of %d site wireless clients)\n", len(snap.Clients), len(cr.Clients))
	if cr.MaybeTruncated {
		fmt.Fprintf(w, "WARNING: client list is exactly the requested limit; it may be truncated\n")
	}
	for _, x := range snap.Warnings {
		fmt.Fprintf(w, "warning: %s\n", x)
	}
	fmt.Fprintf(w, "API requests used in the last hour: %d of Mist's %d\n", c.RequestsLastHour(), mist.MistHourlyLimit)
	return nil
}

func optStr[T any](v T, ok bool) string {
	if !ok {
		return "?"
	}
	return fmt.Sprint(v)
}

// probeMistSwitch shows the switch as Mist sees it. This is where the unverified
// assumption (that Mist names AOS-CX ports "1/1/N") is checked against reality:
// on a mismatch the error lists what Mist actually calls the ports.
func probeMistSwitch(ctx context.Context, c *mist.Client, switchMAC string, w io.Writer) error {
	stats, err := c.GetSwitchStats(ctx)
	if err != nil {
		return err
	}
	ports, err := c.GetSwitchPorts(ctx, switchMAC)
	if err != nil {
		return err
	}
	res, nerr := mist.NormalizeSwitch(stats, ports, switchMAC, aoscx.Layout24SR10(), "probe", time.Now())
	fmt.Fprintf(w, "Mist switch: %d switches at the site; %d port records returned for the configured one\n", len(stats), len(ports))
	if nerr != nil {
		fmt.Fprintf(w, "port mapping FAILED: %v\n", nerr)
		return nerr
	}
	snap := res.Snapshot
	if v, ok := snap.Connected.Get(); ok {
		fmt.Fprintf(w, "connected (Mist's view): %v\n", v)
	}
	if !snap.DeviceLastSeen.IsZero() {
		fmt.Fprintf(w, "device last seen by Mist: %s ago\n", time.Since(snap.DeviceLastSeen).Round(time.Second))
	}
	fmt.Fprintf(w, "matched %d of %d expected ports; no Mist record for %v\n", len(snap.Ports)-len(res.Unmatched), len(snap.Ports), res.Unmatched)
	fmt.Fprintf(w, "%-8s %-10s %-6s %-6s %-9s %-11s %-7s %-14s %s\n", "port", "kind", "admin", "link", "speedMbps", "poe", "drawnW", "rxBytes", "txBytes")
	for _, p := range snap.Ports {
		admin, link, speed, poe, drawn := "?", "?", "?", "-", "?"
		if v, ok := p.AdminUp.Get(); ok {
			admin = map[bool]string{true: "up", false: "down"}[v]
		}
		if v, ok := p.LinkUp.Get(); ok {
			link = map[bool]string{true: "up", false: "down"}[v]
		}
		if v, ok := p.SpeedMbps.Get(); ok {
			speed = fmt.Sprint(v)
		}
		if p.PoE != nil {
			poe = "?"
			if v, ok := p.PoE.Status.Get(); ok {
				poe = string(v)
			}
			if v, ok := p.PoE.DrawnWatts.Get(); ok {
				drawn = fmt.Sprintf("%.1f", v)
			}
		}
		fmt.Fprintf(w, "%-8s %-10s %-6s %-6s %-9s %-11s %-7s %-14s %s\n", p.NativeID, p.Kind, admin, link, speed, poe, drawn, optStr(p.RxBytes.Get()), optStr(p.TxBytes.Get()))
	}
	fmt.Fprintf(w, "NOTE: Mist documents port data as 'current or most recent ... within the hour' and counters as cumulative since reboot; it can be older than a direct read.\n")
	return nil
}
