package main

// probe-shape: READ-ONLY schema discovery on the real CX and Mist. It GETs a
// few allowlisted resources and prints their KEY PATHS and VALUE TYPES only,
// never a value, so the output carries no MAC, name, address or serial and is
// safe to paste. This is how the real key names behind the parsers (ports,
// LAG, VLAN, subsystem health, client insight, fingerprinting, Mist switch
// stats) are checked on real firmware without anyone reading raw data.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
	"time"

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

func probeShapeMain(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("probe-shape", flag.ContinueOnError)
	fs.SetOutput(out)
	cfgPath := fs.String("config", "", "config file with the sources enabled")
	ack := fs.Bool(ackReadOnlyAccess, false, "confirm the maintainer approved this exact read-only test")
	cx := fs.String("cx", "", "comma list of CX paths, e.g. system,system/interfaces/1%2F1%2F1,system/interfaces/lag2,system/subsystems?depth=2")
	mist := fs.String("mist", "", "comma list of Mist site paths, e.g. /stats/devices/<id>,/wired_clients/search?limit=5")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := needAck(*ack); err != nil {
		return err
	}
	if *cfgPath == "" || (*cx == "" && *mist == "") {
		return fmt.Errorf("-config and at least one of -cx / -mist are required")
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
		for _, p := range strings.Split(*cx, ",") {
			p = strings.TrimSpace(p)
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
	fmt.Fprintln(out, "(key paths and value types only; no values were printed)")
	return nil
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
