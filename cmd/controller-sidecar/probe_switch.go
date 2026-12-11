package main

// probe-switch: one read-only look at a switch through a registered connector
// (a sources.devices entry), with no controller involved. It prints what the
// connector reports in summary form: no client MACs, neighbour names or host
// name. This is the first step against real hardware for a new connector.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/catalog"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

func probeSwitchMain(args []string) error {
	fs := flag.NewFlagSet("probe-switch", flag.ContinueOnError)
	var cfgPath, typ string
	var ack, shapes bool
	fs.BoolVar(&shapes, "shapes", false, "also print the key names and value types of the connector's raw replies (never a value)")
	fs.StringVar(&cfgPath, "config", "", "config file")
	fs.StringVar(&typ, "type", "", "the sources.devices type to read (a registered switch connector)")
	var stream time.Duration
	fs.DurationVar(&stream, "stream", 0, "listen to the connector's event stream for this long and print what arrived (counts, intervals, field names; never a value) instead of reading the device")
	fs.BoolVar(&ack, ackReadOnlyAccess, false, "confirm the maintainer approved this exact read-only test")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if cfgPath == "" || typ == "" {
		return fmt.Errorf("-config and -type are required (registered switch connectors: %v)", connector.SwitchTypes())
	}
	if err := needAck(ack); err != nil {
		return err
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	dev, settings, err := registeredSwitchSettings(cfg, typ)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute+stream)
	defer cancel()
	r, err := connector.NewSwitch(ctx, dev.Type, settings)
	if err != nil {
		return err
	}
	defer func() {
		c, cc := context.WithTimeout(context.Background(), 5*time.Second)
		defer cc()
		if err := r.Close(c); err != nil {
			fmt.Fprintf(os.Stderr, "logout: %v\n", err)
		}
	}()
	if stream > 0 {
		// an interrupt ends the listening early and the summary is still printed
		sctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		return probeStream(sctx, r, stream, os.Stdout)
	}
	if err := probeSwitchAs(ctx, r, dev.Type, cfg.Personas.Switch, os.Stdout); err != nil {
		return err
	}
	if shapes {
		printShapes(ctx, r, os.Stdout)
	}
	return nil
}

func probeSwitch(ctx context.Context, r connector.SwitchReader, realModel string, w io.Writer) error {
	return probeSwitchAs(ctx, r, r.Vendor(), config.SwitchPersona{RealModel: realModel}, w)
}

// probeSwitchAs is probeSwitch with the device type and the operator's
// personas.switch settings, which decide whether a medium mismatch is accepted.
func probeSwitchAs(ctx context.Context, r connector.SwitchReader, devType string, sw config.SwitchPersona, w io.Writer) error {
	id, err := r.Identify(ctx)
	if err != nil {
		return fmt.Errorf("identify: %w", err)
	}
	fp := catalog.FingerprintOf(id.Layout)
	fp.PoE, fp.SKU = id.PoE, id.SKU
	poe := "not reported"
	if id.PoE != nil {
		poe = map[bool]string{true: "yes", false: "no"}[*id.PoE]
	}
	sku := id.SKU
	if sku == "" {
		sku = "not reported"
	}
	fmt.Fprintf(w, "%s: part number %s, %d access + %d cage ports, PoE %s\n", r.Vendor(), sku, fp.Access, fp.Cages, poe)
	if ch, err := catalog.ChooseSwitchOpt(fp, id.Layout, sw.RealModel, switchChoiceOptions(sw)); err != nil {
		fmt.Fprintf(w, "persona: none (%v)\n", withSubsetHint(err, devType))
	} else {
		fmt.Fprintf(w, "persona: %s (%s): %s\n", ch.Persona.Name, ch.Persona.ModelCode, strings.Join(ch.Notes, "; "))
	}
	snap, err := r.Fetch(ctx)
	if err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	yn := func(v, ok bool, t, f string) string {
		if !ok {
			return "?"
		}
		return map[bool]string{true: t, false: f}[v]
	}
	fmt.Fprintf(w, "%-6s %-7s %-6s %-5s %-9s %-7s %-11s %-7s %-6s %-14s %-14s %-9s %-9s %-5s %-8s %-18s %s\n",
		"port", "kind", "admin", "link", "speedMbps", "duplex", "poe", "drawnW", "volts", "rxBytes", "txBytes", "rxErrors", "txErrors", "lag", "lacp", "sfp", "vlan")
	for _, p := range snap.Ports {
		a, aok := p.AdminUp.Get()
		l, lok := p.LinkUp.Get()
		d, dok := p.FullDuplex.Get()
		speed, st, drawn, volts := "?", "-", "-", "-"
		if v, ok := p.SpeedMbps.Get(); ok {
			speed = fmt.Sprint(v)
		}
		if p.PoE != nil {
			st, drawn, volts = "?", "?", "?"
			if v, ok := p.PoE.Status.Get(); ok {
				st = string(v)
			}
			if v, ok := p.PoE.DrawnWatts.Get(); ok {
				drawn = fmt.Sprintf("%.1f", v)
			}
			if v, ok := p.PoE.Volts.Get(); ok {
				volts = fmt.Sprintf("%.1f", v)
			}
		}
		lag := p.LAG
		if lag == "" {
			lag = "-"
		}
		fmt.Fprintf(w, "%-6s %-7s %-6s %-5s %-9s %-7s %-11s %-7s %-6s %-14s %-14s %-9s %-9s %-5s %-8s %-18s %s\n", p.NativeID, p.Kind,
			yn(a, aok, "up", "down"), yn(l, lok, "up", "down"), speed, yn(d, dok, "full", "half"), st, drawn, volts,
			optStr(p.RxBytes.Get()), optStr(p.TxBytes.Get()), optStr(p.RxErrors.Get()), optStr(p.TxErrors.Get()), lag, dash(p.LACP), portSFP(p), portVLANs(p))
	}
	known := func(b bool) string { return map[bool]string{true: "read", false: "not read"}[b] }
	val := func(v any, ok bool, unit string) string {
		if !ok {
			return "not read"
		}
		return fmt.Sprintf("%v%s", v, unit)
	}
	up, upOK := snap.UptimeSec.Get()
	cpu, cpuOK := snap.CPUPct.Get()
	mem, memOK := snap.MemPct.Get()
	bud, budOK := snap.PoEBudgetW.Get()
	fmt.Fprintf(w, "host name: %s; chassis MAC: %s; uptime: %s; CPU: %s; memory: %s; PoE budget: %s\n", known(snap.Hostname != ""), known(snap.ChassisMAC != ""),
		val(up, upOK, " s"), val(fmt.Sprintf("%.0f", cpu), cpuOK, " %"), val(fmt.Sprintf("%.0f", mem), memOK, " %"), val(fmt.Sprintf("%.0f", bud), budOK, " W"))
	perPort := map[string]int{}
	for _, m := range snap.MACs {
		perPort[m.Port]++
	}
	fmt.Fprintf(w, "MAC table: %s, %d address(es) on %d port(s); LLDP: %s, %d neighbour(s)\n",
		known(snap.MACsKnown), len(snap.MACs), len(perPort), known(snap.NeighborsKnown), len(snap.Neighbors))
	for _, p := range snap.Ports {
		n := 0
		for _, nb := range snap.Neighbors {
			if nb.Port == p.NativeID {
				n++
			}
		}
		if perPort[p.NativeID] > 0 || n > 0 {
			fmt.Fprintf(w, "  port %s: %d address(es), %d neighbour(s)\n", p.NativeID, perPort[p.NativeID], n)
		}
	}
	fmt.Fprintf(w, "('?' = the switch did not report it; unavailable is not down. Nothing was written to the switch. Problems the connector met are in the log lines above.)\n")
	return nil
}

// switchChoiceOptions are the operator's settings that take part in choosing
// the switch persona.
func switchChoiceOptions(sw config.SwitchPersona) catalog.Options {
	return catalog.Options{AllowMediumMismatch: sw.AllowMediumMismatch}
}

// subsetSettings names, per device type, the connector setting that shows a
// subset of a switch's ports. connectors.go fills it in.
var subsetSettings = map[string]string{}

// withSubsetHint adds to a refused medium mismatch (issue #6) how this
// connector shows fewer ports, where it can.
func withSubsetHint(err error, devType string) error {
	var mm *catalog.MediumMismatchError
	if !errors.As(err, &mm) {
		return err
	}
	if s := subsetSettings[devType]; s != "" {
		return fmt.Errorf("%w (for the %s connector a subset is chosen with %s)", err, devType, s)
	}
	return fmt.Errorf("%w (the %s connector has no setting that shows a subset)", err, devType)
}

func dash(v string) string {
	if v == "" {
		return "-"
	}
	return v
}

// portVLANs is the port's VLAN membership as read: "?" when it was not read,
// else the mode, the untagged VLAN and the tagged ones ("access 1",
// "native-untagged 1 +3900,3901").
func portVLANs(p model.Port) string {
	if p.VLANMode == "" && p.NativeVLAN == 0 && len(p.TrunkVLANs) == 0 {
		return "?"
	}
	out := dash(p.VLANMode)
	if p.NativeVLAN != 0 {
		out += fmt.Sprintf(" %d", p.NativeVLAN)
	}
	if len(p.TrunkVLANs) > 0 {
		ids := make([]string, len(p.TrunkVLANs))
		for i, v := range p.TrunkVLANs {
			ids[i] = fmt.Sprint(v)
		}
		out += " +" + strings.Join(ids, ",")
	}
	return out
}

// portSFP says what was read of a transceiver without printing its serial:
// "-" for none, else the part (or "present"), "serial" when one was read and
// "DOM" when any diagnostic value was.
func portSFP(p model.Port) string {
	dom := p.SFPTempC.Known() || p.SFPVolt.Known() || p.SFPCurrentMA.Known() || p.SFPTxDBm.Known() || p.SFPRxDBm.Known()
	if p.SFPVendor == "" && p.SFPPart == "" && p.SFPSerial == "" && !dom {
		return "-"
	}
	out := p.SFPPart
	if out == "" {
		out = "present"
	}
	if p.SFPSerial != "" {
		out += " serial"
	}
	if dom {
		out += " DOM"
	}
	return out
}
