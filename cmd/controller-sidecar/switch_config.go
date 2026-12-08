package main

// switch-config: READ-ONLY per-port configuration and state of the real CX in
// one table: label, admin/link, speed, duplex, VLAN mode, native VLAN, trunk
// VLANs, link aggregation membership, PoE. This is the answer to "what does the
// switch have that UniFi is not being shown". `-summary` prints counts only.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func switchConfigMain(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("switch-config", flag.ContinueOnError)
	fs.SetOutput(out)
	cfgPath := fs.String("config", "", "config file with sources.aoscx enabled")
	ack := fs.Bool(ackReadOnlyAccess, false, "confirm the maintainer approved this exact read-only test")
	summary := fs.Bool("summary", false, "counts only: no port labels, VLAN ids or names")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := needAck(*ack); err != nil {
		return err
	}
	if *cfgPath == "" {
		return fmt.Errorf("-config is required")
	}
	cfg, err := config.Load(*cfgPath)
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
		s.Close(c)
	}()
	return runSwitchConfig(ctx, s, *summary, out)
}

func runSwitchConfig(ctx context.Context, s *aoscx.Session, summary bool, out io.Writer) error {
	res, err := s.FetchSwitch(ctx, layoutOf(ctx, s), "switch-config", time.Now())
	if err != nil {
		return err
	}
	snap := res.Snapshot
	pcfg, perr := s.FetchPortConfig(ctx)
	if perr != nil {
		fmt.Fprintf(out, "port configuration NOT read (%v): VLAN and LAG columns are unknown, not empty\n", perr)
	} else {
		aoscx.ApplyPortConfig(&snap, pcfg)
	}
	var lags []string
	for name, pc := range pcfg {
		if strings.HasPrefix(name, "lag") {
			lags = append(lags, fmt.Sprintf("%s(%d members, lacp %s)", name, len(pc.Members), orQ(pc.LACP)))
		}
	}
	sort.Strings(lags)
	var withLabel, withDuplex, withVLAN, inLAG int
	for _, p := range snap.Ports {
		if p.Description != "" {
			withLabel++
		}
		if p.FullDuplex.Known() {
			withDuplex++
		}
		if p.VLANMode != "" || p.NativeVLAN != 0 {
			withVLAN++
		}
		if p.LAG != "" {
			inLAG++
		}
	}
	fmt.Fprintf(out, "%d ports: %d labelled, %d with duplex, %d with VLAN configuration, %d in a LAG; aggregates found: %d\n",
		len(snap.Ports), withLabel, withDuplex, withVLAN, inLAG, len(lags))
	if summary {
		return nil
	}
	fmt.Fprintf(out, "aggregates: %s\n", strings.Join(lags, ", "))
	fmt.Fprintf(out, "%-8s %-20s %-6s %-6s %-7s %-6s %-18s %-7s %-14s %-7s %s\n", "port", "label", "admin", "link", "speed", "duplx", "vlan mode/native", "trunks", "lag", "lacp", "poe")
	for _, p := range snap.Ports {
		tr := make([]string, len(p.TrunkVLANs))
		for i, v := range p.TrunkVLANs {
			tr[i] = fmt.Sprint(v)
		}
		poe := "-"
		if p.PoE != nil {
			if st, ok := p.PoE.Status.Get(); ok {
				poe = string(st)
			}
			if w, ok := p.PoE.DrawnWatts.Get(); ok {
				poe += fmt.Sprintf(" %.1fW", w)
			}
		}
		fmt.Fprintf(out, "%-8s %-20s %-6s %-6s %-7s %-6s %-18s %-7s %-14s %-7s %s\n", p.NativeID, trunc(p.Description, 20),
			udq(p.AdminUp), udq(p.LinkUp), optStr(p.SpeedMbps.Get()), dupq(p.FullDuplex),
			fmt.Sprintf("%s/%d", orQ(p.VLANMode), p.NativeVLAN), trunc(strings.Join(tr, ","), 7), orQ(p.LAG), orQ(p.LACP), poe)
	}
	fmt.Fprintln(out, "('?' = not reported by the switch or key not recognised: unknown is never shown as down or zero)")
	return nil
}

func orQ(s string) string {
	if s == "" {
		return "?"
	}
	return s
}
func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
func udq(o model.Optional[bool]) string {
	if v, ok := o.Get(); ok {
		return map[bool]string{true: "up", false: "down"}[v]
	}
	return "?"
}
func dupq(o model.Optional[bool]) string {
	if v, ok := o.Get(); ok {
		return map[bool]string{true: "full", false: "half"}[v]
	}
	return "?"
}
