package main

// probe-ap: one read-only look at an access point through a registered
// connector (a sources.devices entry), with no controller involved. It prints
// what the connector reports in summary form: counts and radio settings, no
// AP name, SSID, BSSID, client MAC or address. With -shapes it also prints,
// for a connector that can repeat its reads raw, the key names and value
// types of each reply and never a value. This is the first step against a
// real device or cloud for a new access point connector.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/catalog"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

func probeAPMain(args []string) error {
	fs := flag.NewFlagSet("probe-ap", flag.ContinueOnError)
	var cfgPath, typ string
	var ack, shapes bool
	fs.StringVar(&cfgPath, "config", "", "config file")
	fs.StringVar(&typ, "type", "", "the sources.devices type to read (a registered access point connector)")
	fs.BoolVar(&shapes, "shapes", false, "also print the key names and value types of the connector's raw replies (never a value)")
	var stream time.Duration
	fs.DurationVar(&stream, "stream", 0, "listen to the connector's event stream for this long and print what arrived (counts, intervals, field names; never a value) instead of reading the device")
	fs.BoolVar(&ack, ackReadOnlyAccess, false, "confirm the maintainer approved this exact read-only test")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if cfgPath == "" || typ == "" {
		return fmt.Errorf("-config and -type are required (registered access point connectors: %v)", connector.APTypes())
	}
	if err := needAck(ack); err != nil {
		return err
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	settings, err := registeredAPSettings(cfg, typ)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute+stream)
	defer cancel()
	r, err := connector.NewAP(ctx, typ, settings)
	if err != nil {
		return err
	}
	defer func() {
		c, cc := context.WithTimeout(context.Background(), 5*time.Second)
		defer cc()
		if err := r.Close(c); err != nil {
			fmt.Fprintf(os.Stderr, "close: %v\n", err)
		}
	}()
	if stream > 0 {
		// an interrupt ends the listening early and the summary is still printed
		sctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		return probeStream(sctx, r, stream, os.Stdout)
	}
	return probeAP(ctx, r, shapes, os.Stdout)
}

// probeStream listens to the connector's event stream and prints what came.
// It makes no read of the device.
func probeStream(ctx context.Context, r any, d time.Duration, w io.Writer) error {
	p, ok := r.(connector.StreamProber)
	if !ok {
		return errors.New("this connector has no event stream")
	}
	fmt.Fprintf(w, "listening to the event stream for %s; nothing is read otherwise\n", d)
	for _, l := range p.ProbeStream(ctx, d) {
		fmt.Fprintln(w, l)
	}
	return nil
}

func probeAP(ctx context.Context, r connector.APReader, shapes bool, w io.Writer) error {
	// the shapes are printed whatever the reader makes of the replies: a reply
	// the reader cannot parse is the one whose shape is wanted
	if shapes {
		defer printShapes(ctx, r, w)
	}
	id, err := r.Identify(ctx)
	if err != nil {
		fmt.Fprintf(w, "identify failed: %v\n", err)
		return fmt.Errorf("identify: %w", err)
	}
	fmt.Fprintf(w, "%s: model %s, bands %s\n", r.Vendor(), id.Model, strings.Join(id.Bands, " + "))
	if ch, err := catalog.ChooseAPPersona(id.Model); err != nil {
		fmt.Fprintf(w, "persona: none (%v)\n", err)
	} else {
		fmt.Fprintf(w, "persona: %s (%s)\n", ch.Persona.Name, ch.Persona.ModelCode)
	}
	snap, err := r.Fetch(ctx)
	if err != nil {
		fmt.Fprintf(w, "fetch failed: %v\n", err)
		return fmt.Errorf("fetch: %w", err)
	}
	known := func(b bool) string { return map[bool]string{true: "read", false: "not read"}[b] }
	connected := "?"
	if v, ok := snap.Connected.Get(); ok {
		connected = map[bool]string{true: "yes", false: "no"}[v]
	}
	cpu, cpuOK := snap.CPUPct.Get()
	mem, memOK := snap.MemPct.Get()
	fmt.Fprintf(w, "name: %s; address: %s; connected: %s; uptime: %s; CPU: %s; memory: %s\n", known(snap.Name != ""), known(snap.IP != ""), connected,
		optStr(snap.UptimeSec.Get()), optStr(strconv.FormatFloat(cpu, 'f', 0, 64), cpuOK), optStr(strconv.FormatFloat(mem, 'f', 0, 64), memOK))
	fmt.Fprintf(w, "%-5s %-8s %-6s %-6s %-6s %-5s %-5s %-5s %-8s %s\n", "band", "channel", "width", "power", "noise", "util", "tx", "rx", "clients", "radio MAC")
	for _, rd := range snap.Radios {
		fmt.Fprintf(w, "%-5s %-8s %-6s %-6s %-6s %-5s %-5s %-5s %-8s %s\n", rd.Band, optStr(rd.Channel.Get()), optStr(rd.WidthMHz.Get()), optStr(rd.TxPowerDBm.Get()),
			optStr(rd.NoiseFloorDBm.Get()), optStr(rd.UtilAllPct.Get()), optStr(rd.UtilTxPct.Get()), optStr(rd.UtilRxPct.Get()), optStr(rd.NumClients.Get()), known(rd.MAC != ""))
	}
	for i, p := range snap.Ports {
		up, upOK := p.Up.Get()
		link := "?"
		if upOK {
			link = map[bool]string{true: "up", false: "down"}[up]
		}
		fmt.Fprintf(w, "wired port %d: link %s, speed %s Mb/s\n", i+1, link, optStr(p.SpeedMbps.Get()))
	}
	perBand := map[string]int{}
	bssids := 0
	for _, wl := range snap.WLANs {
		for _, b := range wl.Bands {
			perBand[b]++
		}
		bssids += len(wl.BSSIDs)
	}
	fmt.Fprintf(w, "Wi-Fi networks: %d (on 2.4 GHz: %d, 5 GHz: %d, 6 GHz: %d), with %d BSSID(s) known\n", len(snap.WLANs), perBand["2.4"], perBand["5"], perBand["6"], bssids)
	var sig, snr, rate, ctr, bss, vlan int
	cl := map[string]int{}
	for _, c := range snap.Clients {
		cl[c.Band]++
		if c.RSSI.Known() {
			sig++
		}
		if c.SNR.Known() {
			snr++
		}
		if c.TxRateMbps.Known() || c.RxRateMbps.Known() {
			rate++
		}
		if c.RxBytes.Known() || c.TxBytes.Known() {
			ctr++
		}
		if c.BSSID != "" {
			bss++
		}
		if c.VLAN.Known() {
			vlan++
		}
	}
	fmt.Fprintf(w, "clients: %d (2.4 GHz: %d, 5 GHz: %d, 6 GHz: %d); with signal: %d, SNR: %d, a data rate: %d, counters: %d, BSSID: %d, VLAN: %d\n",
		len(snap.Clients), cl["2.4"], cl["5"], cl["6"], sig, snr, rate, ctr, bss, vlan)
	for _, warn := range snap.Warnings {
		fmt.Fprintf(w, "warning: %s\n", warn)
	}
	fmt.Fprintf(w, "('?' = not reported; unavailable is not zero. Nothing was written.)\n")
	return nil
}

// printShapes prints, for a reader that can repeat its reads raw, each
// reply's key paths and value types. No value is printed: a string is
// described only as empty, a whole number, a number, a number with a unit, or
// text.
func printShapes(ctx context.Context, r any, w io.Writer) {
	p, ok := r.(connector.ShapeProber)
	if !ok {
		fmt.Fprintf(w, "shapes: this connector cannot repeat its reads raw\n")
		return
	}
	for _, rep := range p.ProbeShapes(ctx) {
		fmt.Fprintf(w, "--- %s\n", rep.Name)
		if rep.Err != nil {
			fmt.Fprintf(w, "    failed: %v\n", rep.Err)
			continue
		}
		var v any
		if err := json.Unmarshal(rep.JSON, &v); err != nil {
			fmt.Fprintf(w, "    the reply (%d bytes) is not JSON; it begins with %s\n", len(rep.JSON), firstBytesClass(rep.JSON))
			continue
		}
		for _, l := range typedShapeLines(v) {
			fmt.Fprintf(w, "    %s\n", l)
		}
	}
}

// typedShapeLines is shapeLines with the form of each string: connectors for
// APIs that send numbers as text need to know which strings are numbers.
func typedShapeLines(v any) []string {
	set := map[string]bool{}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch t := v.(type) {
		case map[string]any:
			set[path+" object"] = true
			for k, x := range t {
				walk(path+"."+shapeKey(k), x)
			}
		case []any:
			set[path+" array("+map[bool]string{true: "empty", false: "non-empty"}[len(t) == 0]+")"] = true
			for i, x := range t {
				if i >= 50 {
					break
				}
				walk(path+"[]", x)
			}
		case string:
			set[path+" string:"+stringForm(t)] = true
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

// firstBytesClass says what kind of characters a body that is not JSON begins
// with, and never the characters: enough to tell an HTML page, a JSON-looking
// body that is cut off, text, or binary apart.
func firstBytesClass(b []byte) string {
	b = bytes.TrimLeft(b, " \t\r\n")
	switch {
	case len(b) == 0:
		return "nothing (an empty body)"
	case b[0] == '<':
		return "'<' (markup: an HTML or XML page)"
	case b[0] == '{' || b[0] == '[':
		return "a JSON bracket (JSON that is cut off or malformed)"
	case b[0] >= '0' && b[0] <= '9', b[0] >= 'a' && b[0] <= 'z', b[0] >= 'A' && b[0] <= 'Z', b[0] == '"':
		return "a letter, digit or quote (plain text)"
	case b[0] < 0x20 || b[0] > 0x7e:
		return "a non-printing byte (binary or compressed)"
	}
	return "punctuation"
}

// shapeKey is a key that is a field name; a key that could be an identifier
// (a MAC, a serial number, a name with spaces, anything with a run of digits)
// is printed as "*".
func shapeKey(k string) string {
	if !fieldNameRE.MatchString(k) || digitRunRE.MatchString(k) || (len(k) >= 6 && k == strings.ToUpper(k) && strings.ContainsAny(k, "0123456789")) {
		return "*"
	}
	return k
}

var (
	fieldNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,47}$`)
	digitRunRE  = regexp.MustCompile(`[0-9]{3,}`)
)

// stringForm says what kind of text a string is, without the text.
func stringForm(s string) string {
	t := strings.TrimSpace(s)
	if t == "" {
		return "empty"
	}
	if _, err := strconv.Atoi(t); err == nil {
		return "whole number"
	}
	if _, err := strconv.ParseFloat(t, 64); err == nil {
		return "number"
	}
	if c := t[0]; c >= '0' && c <= '9' || c == '-' && len(t) > 1 && t[1] >= '0' && t[1] <= '9' {
		if !strings.ContainsAny(t, ":") && strings.Contains(t, " ") {
			return "number then a unit"
		}
	}
	return "text"
}
