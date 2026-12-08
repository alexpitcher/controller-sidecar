package main

// clients: the unified, read-only client view of the real network. GET only,
// against the CX (MAC table, IP neighbours, LLDP) and Mist (wired and wireless
// clients), joined by internal/clients, with disagreements between sources
// reported. Shows REAL identifiers (it is the maintainer's own diagnostic); the
// -summary form prints counts only and is safe to paste.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/clients"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func clientsMain(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("clients", flag.ContinueOnError)
	fs.SetOutput(out)
	cfgPath := fs.String("config", "", "config file with sources enabled")
	ack := fs.Bool(ackReadOnlyAccess, false, "confirm the maintainer approved this exact read-only test")
	asJSON := fs.Bool("json", false, "machine-readable output (real identifiers)")
	summary := fs.Bool("summary", false, "counts only: no MACs, addresses or names")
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
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	in, notes := gatherClients(ctx, cfg)
	rep := clients.Join(in)
	return printClients(out, rep, notes, *asJSON, *summary)
}

// gatherClients reads every configured source; a source that fails is named in
// notes and its data is left out (never treated as empty).
func gatherClients(ctx context.Context, cfg *config.Config) (clients.Inputs, []string) {
	var in clients.Inputs
	var notes []string
	in.Uplinks = map[string]bool{}
	for _, p := range aoscx.Layout24SR10() {
		if p.Kind == model.KindUplink {
			in.Uplinks[p.NativeID] = true
		}
	}
	if cfg.Sources.AOSCX.Enabled {
		s, err := newAOSCXSession(cfg)
		if err != nil {
			notes = append(notes, "cx: "+err.Error())
		} else {
			ci, err := s.FetchClients(ctx, layoutOf(ctx, s))
			if err != nil {
				notes = append(notes, "cx client tables: "+err.Error())
			} else {
				ci.Apply(&in.Switch)
				for _, p := range ci.Partial {
					notes = append(notes, "cx partial: "+p)
				}
			}
			nb, partial, err := s.FetchNeighbors(ctx)
			if err != nil {
				notes = append(notes, "cx neighbours: "+err.Error())
			}
			for _, p := range partial {
				notes = append(notes, "cx partial: "+p)
			}
			for _, n := range nb {
				in.ARP = append(in.ARP, clients.IPBinding{IP: n.IP, MAC: n.MAC})
			}
			c, cc := context.WithTimeout(context.Background(), 5*time.Second)
			s.Close(c)
			cc()
		}
	}
	if cfg.Sources.Mist.Enabled {
		mc, err := newMistClient(cfg)
		if err != nil {
			notes = append(notes, "mist: "+err.Error())
		} else {
			if sw := cfg.Sources.Mist.SwitchMAC; sw != "" {
				wr, err := mc.GetWiredClients(ctx, sw)
				if err != nil {
					notes = append(notes, "mist wired clients: "+err.Error())
				}
				if wr.Truncated {
					notes = append(notes, "mist wired clients: more pages than the walk limit")
				}
				for _, w := range wr.Clients {
					h := clients.WiredHint{MAC: w.MAC, IP: w.IP, Port: w.PortID, Hostname: w.DHCPHostname, FQDN: w.DHCPFQDN, VendorClass: w.VendorClass}
					h.VLAN, h.HasVLAN = w.VLANInt()
					in.Wired = append(in.Wired, h)
				}
			}
			if ap := cfg.Sources.Mist.APMAC; ap != "" {
				stats, serr := mc.GetAPStats(ctx)
				cr, cerr := mc.GetWirelessClients(ctx, "5m", 1000)
				switch {
				case serr != nil:
					notes = append(notes, "mist AP: "+serr.Error())
				case cerr != nil:
					notes = append(notes, "mist wireless clients: "+cerr.Error())
				default:
					snap, nerr := mist.NormalizeAP(stats, cr.Clients, ap, "clients", time.Now(), mist.NormalizeOptions{IncludeNames: cfg.Telemetry.Names(), MaxClientAge: 10 * time.Minute})
					if nerr != nil {
						notes = append(notes, "mist AP: "+nerr.Error())
					} else {
						in.AP, in.APReadOK = snap, true
					}
				}
			}
		}
	}
	return in, notes
}

func printClients(out io.Writer, rep clients.Report, notes []string, asJSON, summary bool) error {
	if asJSON && !summary {
		b, _ := json.MarshalIndent(map[string]any{"clients": rep.Clients, "unread_sources": rep.Unread, "notes": notes}, "", "  ")
		fmt.Fprintln(out, string(b))
		return nil
	}
	fmt.Fprintf(out, "%d wired, %d wireless, %d infrastructure (LLDP chassis); %d client(s) with a disagreement between sources\n",
		rep.Wired, rep.Wireless, rep.Infrastructure, rep.Mismatches)
	if len(rep.Unread) > 0 {
		fmt.Fprintf(out, "NOT READ (absence of a client from these means nothing): %s\n", strings.Join(rep.Unread, ", "))
	}
	for _, n := range notes {
		fmt.Fprintf(out, "note: %s\n", n)
	}
	var vl []int
	for v := range rep.PerVLAN {
		vl = append(vl, v)
	}
	sort.Ints(vl)
	fmt.Fprint(out, "per VLAN:")
	for _, v := range vl {
		fmt.Fprintf(out, " %d=%d", v, rep.PerVLAN[v])
	}
	fmt.Fprintln(out)
	var pl []string
	for p := range rep.PerPort {
		pl = append(pl, p)
	}
	sort.Strings(pl)
	fmt.Fprint(out, "per access port:")
	for _, p := range pl {
		fmt.Fprintf(out, " %s=%d", p, rep.PerPort[p])
	}
	fmt.Fprintln(out)
	if summary {
		return nil
	}
	fmt.Fprintf(out, "\n%-17s %-14s %-22s %-5s %-16s %-24s %s\n", "mac", "medium", "attached", "vlan", "ip", "name", "sources / notes")
	for _, c := range rep.Clients {
		at := c.Port
		if c.Medium == "wireless" {
			at = fmt.Sprintf("%s %sGHz %s", c.SSID, c.Band, c.Proto)
		}
		ip := ""
		if len(c.IPs) > 0 {
			ip = c.IPs[0]
		}
		name := firstNonEmptyStr(c.Hostname, c.Neighbor)
		fmt.Fprintf(out, "%-17s %-14s %-22s %-5d %-16s %-24s %s", c.MAC, c.Medium, at, c.VLAN, ip, name, strings.Join(c.Sources, "+"))
		if len(c.Notes) > 0 {
			fmt.Fprintf(out, "  !! %s", strings.Join(c.Notes, "; "))
		}
		fmt.Fprintln(out)
	}
	return nil
}

func firstNonEmptyStr(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}
