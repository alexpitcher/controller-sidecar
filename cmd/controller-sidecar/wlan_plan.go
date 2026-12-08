package main

// wlan-plan: READ-ONLY. What the controller needs before it will show Wi-Fi
// clients on the emulated AP. The lab found (the read-only commission, docs/15) that a
// controller drops vap_table and station rows that do not match a WLAN it
// provisions itself, so the maintainer must create WLANs with the same SSIDs. This
// lists the SSIDs Mist serves (never keys), which bands and VLAN each uses,
// and how many of the AP's clients are on each. Output has SSID names, which
// are site labels: keep it local.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
)

func wlanPlanMain(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("wlan-plan", flag.ContinueOnError)
	fs.SetOutput(out)
	cfgPath := fs.String("config", "", "config file with sources.mist enabled")
	ack := fs.Bool(ackReadOnlyAccess, false, "confirm the maintainer approved this exact read-only test")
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
	c, err := newMistClient(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return runWLANPlan(ctx, c, cfg.Sources.Mist.APMAC, out)
}

func vlanText(w mist.WLAN) string {
	if w.VLANEnabled != nil && !*w.VLANEnabled {
		return "untagged"
	}
	s := strings.Trim(string(w.VLANID), `"`)
	if s == "" || s == "null" {
		return "?"
	}
	return s
}

func runWLANPlan(ctx context.Context, c *mist.Client, apMAC string, out io.Writer) error {
	wlans, err := c.GetWLANs(ctx)
	if err != nil {
		return err
	}
	perSSID := map[string]int{}
	if apMAC != "" {
		if cr, err := c.GetWirelessClients(ctx, "5m", 1000); err == nil {
			stats, serr := c.GetAPStats(ctx)
			if serr == nil {
				if snap, nerr := mist.NormalizeAP(stats, cr.Clients, apMAC, "wlan-plan", time.Now(), mist.NormalizeOptions{MaxClientAge: 10 * time.Minute}); nerr == nil {
					for _, cl := range snap.Clients {
						perSSID[cl.SSID]++
					}
				}
			}
		}
	}
	sort.Slice(wlans, func(i, j int) bool { return wlans[i].SSID < wlans[j].SSID })
	fmt.Fprintf(out, "%d Mist WLAN(s) at the site (pre-shared keys and secrets are never read)\n", len(wlans))
	fmt.Fprintf(out, "%-32s %-8s %-12s %-10s %-9s %-8s %s\n", "ssid", "enabled", "bands", "vlan", "auth", "hidden", "clients on the AP")
	for _, w := range wlans {
		en := "?"
		if w.Enabled != nil {
			en = fmt.Sprint(*w.Enabled)
		}
		hid := "?"
		if w.HideSSID != nil {
			hid = fmt.Sprint(*w.HideSSID)
		}
		auth := "?"
		if w.Auth != nil && w.Auth.Type != "" {
			auth = w.Auth.Type
		}
		fmt.Fprintf(out, "%-32s %-8s %-12s %-10s %-9s %-8s %d\n", w.SSID, en, strings.Join(w.Bands, ","), vlanText(w), auth, hid, perSSID[w.SSID])
	}
	var orphans []string
	known := map[string]bool{}
	for _, w := range wlans {
		known[w.SSID] = true
	}
	for s := range perSSID {
		if !known[s] {
			orphans = append(orphans, s)
		}
	}
	sort.Strings(orphans)
	if len(orphans) > 0 {
		fmt.Fprintf(out, "SSIDs with clients that are not in the WLAN list (org-level or template WLANs?): %v\n", orphans)
	}
	fmt.Fprintln(out, "\nTo see Wi-Fi clients on the emulated AP, the controller needs a WLAN with the same SSID for each row above that has clients (the lab controller dropped VAP and station rows without one: docs/15). Create them in UniFi by hand, disabled if you do not want to broadcast them: nothing here changes Mist or UniFi.")
	return nil
}
