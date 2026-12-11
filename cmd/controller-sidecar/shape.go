package main

// probe-shape: READ-ONLY schema discovery on the real CX, Mist and Aruba access point sources. It GETs a
// few allowlisted resources and prints their KEY PATHS and VALUE TYPES only,
// never a value, so the output carries no MAC, name, address or serial and is
// safe to paste. This is how the real key names behind the parsers (ports,
// LAG, VLAN, subsystem health, client insight, fingerprinting, Mist switch
// stats) are checked on real firmware without anyone reading raw data.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aruba"
	"github.com/alexpitcher/controller-sidecar/internal/config"
)

// cxShapeAllowed lists the CX REST paths probe-shape may GET (path without the
// /rest/<version>/ prefix and without a query).
func cxShapeAllowed(p string) bool {
	p, _, _ = strings.Cut(p, "?")
	if strings.Contains(p, "..") || strings.HasPrefix(p, "/") {
		return false
	}
	if p == "system" { // the System resource itself only, never everything under it
		return true
	}
	for _, ok := range []string{
		"system/interfaces", "system/vlans", "system/subsystems",
		"system/client_insights", "system/device_fingerprinting_clients", "system/device_fingerprinting_profiles",
		"system/vrfs", "system/stp_instances", "system/port_access_cached_clients", "system/vsf_members",
	} {
		if p == ok || strings.HasPrefix(p, ok+"/") {
			return true
		}
	}
	return false
}

// mistShapeAllowed lists the Mist site-relative paths probe-shape may GET.
func mistShapeAllowed(p string) bool {
	p, _, _ = strings.Cut(p, "?")
	for _, ok := range []string{"/stats/devices", "/stats/clients", "/stats/ports/search", "/wired_clients/search", "/wlans/derived"} {
		if p == ok || strings.HasPrefix(p, ok+"/") {
			return true
		}
	}
	return false
}

// shapeLines returns the sorted, de-duplicated "path type" lines of v. Large
// maps whose values are objects (collections keyed by ids such as port names or
// MACs) are collapsed to one "*" entry so identifiers in keys never print.
func shapeLines(v any) []string {
	set := map[string]bool{}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch t := v.(type) {
		case map[string]any:
			set[path+" object"] = true
			collection := len(t) > 8
			if collection {
				for _, x := range t {
					if _, ok := x.(map[string]any); !ok {
						collection = false
						break
					}
				}
			}
			if collection {
				set[path+" collection"] = true
				for _, x := range t {
					walk(path+".*", x)
				}
				return
			}
			for k, x := range t {
				if idKey.MatchString(k) {
					k = "*" // a key that is itself an address (seen: a neighbour's MAC under an interface)
				}
				walk(path+"."+k, x)
			}
		case []any:
			set[path+" array"] = true
			for i, x := range t {
				if i >= 50 {
					break
				}
				walk(path+"[]", x)
			}
		case string:
			set[path+" string"] = true
		case float64:
			set[path+" number"] = true
		case bool:
			set[path+" bool"] = true
		case nil:
			set[path+" null"] = true
		}
	}
	walk("$", v)
	out := make([]string, 0, len(set))
	for l := range set {
		out = append(out, l)
	}
	sort.Strings(out)
	return out
}

// idKey matches a map key that holds a MAC or an IPv4 address: a small map
// keyed by one is not collapsed as a collection, and its key must not print.
var idKey = regexp.MustCompile(`(?i)([0-9a-f]{2}[:-]){5}[0-9a-f]{2}|\b\d{1,3}(\.\d{1,3}){3}\b`)

// shapePaths splits the -cx list on commas. A piece that is only an instance
// number ("1", "1/1") belongs to the name before it: AOS-CX names subsystems
// "chassis,1" and "line_card,1/1".
func shapePaths(list string) []string {
	var out []string
	for _, p := range strings.Split(list, ",") {
		p = strings.TrimSpace(p)
		if n := len(out); n > 0 && instanceTail.MatchString(p) {
			out[n-1] += "," + p
			continue
		}
		out = append(out, p)
	}
	return out
}

var instanceTail = regexp.MustCompile(`^\d+(/\d+)*(\?.*)?$`)

func probeShapeMain(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("probe-shape", flag.ContinueOnError)
	fs.SetOutput(out)
	cfgPath := fs.String("config", "", "config file with the sources enabled")
	ack := fs.Bool(ackReadOnlyAccess, false, "confirm the maintainer approved this exact read-only test")
	cx := fs.String("cx", "", "comma list of CX paths, e.g. system,system/interfaces/1%2F1%2F1,system/interfaces/lag2,system/subsystems?depth=2")
	mist := fs.String("mist", "", "comma list of Mist site paths, e.g. /stats/devices/<id>,/wired_clients/search?limit=5")
	arubaCmds := fs.String("aruba", "", "comma list of show commands for the configured Aruba access point source (aruba-instant or aruba-aos8), e.g. \"show aps,show running-config\"")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := needAck(*ack); err != nil {
		return err
	}
	if *cfgPath == "" || (*cx == "" && *mist == "" && *arubaCmds == "") {
		return fmt.Errorf("-config and at least one of -cx / -mist / -aruba are required")
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if *cx != "" {
		s, err := newAOSCXSession(cfg)
		if err != nil {
			return err
		}
		defer func() {
			c, cc := context.WithTimeout(context.Background(), 5*time.Second)
			defer cc()
			s.Close(c)
		}()
		for _, p := range shapePaths(*cx) {
			if !cxShapeAllowed(p) {
				fmt.Fprintf(out, "== CX %s: REFUSED (not an allowlisted read-only path)\n", p)
				continue
			}
			b, err := s.Get(ctx, p)
			if err != nil {
				fmt.Fprintf(out, "== CX %s: %v\n", p, err)
				continue
			}
			printShape(out, "CX "+p, b)
		}
	}
	if *mist != "" {
		c, err := newMistClient(cfg)
		if err != nil {
			return err
		}
		for _, p := range strings.Split(*mist, ",") {
			p = strings.TrimSpace(p)
			path, query, _ := strings.Cut(p, "?")
			if !mistShapeAllowed(path) {
				fmt.Fprintf(out, "== Mist %s: REFUSED (not an allowlisted read-only path)\n", p)
				continue
			}
			q, _ := url.ParseQuery(query)
			b, err := c.GetAny(ctx, path, q)
			if err != nil {
				fmt.Fprintf(out, "== Mist %s: %v\n", p, err)
				continue
			}
			printShape(out, "Mist "+p, b)
		}
	}
	if *arubaCmds != "" {
		if err := probeArubaShape(ctx, cfg, strings.Split(*arubaCmds, ","), out); err != nil {
			return err
		}
	}
	fmt.Fprintln(out, "(key paths and value types only; no values were printed)")
	return nil
}

// probeArubaShape runs allowlisted show commands against the configured Aruba
// access point source and prints what the reply is made of, never a value: for
// Instant the tables (title, column names, row count), the keys of key:value
// lines and the keywords of other lines; for a controller the JSON key paths.
func probeArubaShape(ctx context.Context, cfg *config.Config, cmds []string, out io.Writer) error {
	typ := ""
	for _, d := range cfg.Sources.Other {
		if d.Enabled && (d.Type == "aruba-instant" || d.Type == "aruba-aos8") {
			typ = d.Type
		}
	}
	if typ == "" {
		return fmt.Errorf("-aruba needs an enabled sources.devices entry of type aruba-instant or aruba-aos8")
	}
	settings, err := registeredAPSettings(cfg, typ)
	if err != nil {
		return err
	}
	o, err := arubaOptions(settings)
	if err != nil {
		return err
	}
	closeCtx := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 5*time.Second)
	}
	failed := 0
	if typ == "aruba-aos8" {
		c, err := aruba.NewAOS8Client(o)
		if err != nil {
			return err
		}
		defer func() { cc, cancel := closeCtx(); defer cancel(); c.Close(cc) }()
		for _, cmd := range cmds {
			cmd = strings.TrimSpace(cmd)
			if !aruba.ProbeAllowed(typ, cmd) {
				fmt.Fprintf(out, "== Aruba %s: REFUSED (not an allowlisted show command)\n", cmd)
				continue
			}
			// the AP's name is not printed: a heading says only that one was given
			title, _, named := strings.Cut(cmd, " ap-name ")
			if named {
				title += " ap-name <name>"
			}
			b, err := c.ShowRaw(ctx, cmd)
			if err != nil {
				fmt.Fprintf(out, "== Aruba %s: %v\n", title, err)
				failed++
				continue
			}
			// a row's column names are keys; an AP name or address never is
			printShape(out, "Aruba "+title, b)
		}
		return probeFailures(failed)
	}
	c, err := aruba.NewInstantClient(o)
	if err != nil {
		return err
	}
	defer func() { cc, cancel := closeCtx(); defer cancel(); c.Close(cc) }()
	apIP := strings.TrimSpace(settings["ap_ip"])
	for _, cmd := range cmds {
		cmd = strings.TrimSpace(cmd)
		if !aruba.ProbeAllowed(typ, cmd) {
			fmt.Fprintf(out, "== Aruba %s: REFUSED (not an allowlisted show command)\n", cmd)
			continue
		}
		send := cmd
		if cmd == "show stats ap" {
			send = cmd + " " + apIP // the AP's own address, from the config
		}
		text, err := c.Show(ctx, apIP, send)
		if err != nil {
			fmt.Fprintf(out, "== Aruba %s: %v\n", cmd, err)
			// one of the two spellings of the client debug command is expected to be refused
			if !(errors.Is(err, aruba.ErrInstantParse) && strings.HasSuffix(cmd, " debug")) {
				failed++
			}
			continue
		}
		fmt.Fprintf(out, "== Aruba %s\n", cmd)
		for _, l := range aruba.TextShape(text, cmd == "show running-config") {
			fmt.Fprintf(out, "  %s\n", l)
		}
	}
	return probeFailures(failed)
}

// probeFailures makes probe-shape exit non-zero when a command it was allowed
// to send did not come back (a failed sign-in, an HTTP error): the lines above
// say which. Found on a real controller, 2026-12-11: a refused sign-in printed
// its error and the command still exited 0.
func probeFailures(n int) error {
	if n == 0 {
		return nil
	}
	return fmt.Errorf("%d Aruba command(s) failed; see the lines above", n)
}

func printShape(out io.Writer, title string, body []byte) {
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		fmt.Fprintf(out, "== %s: not JSON\n", title)
		return
	}
	fmt.Fprintf(out, "== %s\n", title)
	for _, l := range shapeLines(v) {
		fmt.Fprintf(out, "  %s\n", l)
	}
}
