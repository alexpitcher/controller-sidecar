package main

// preflight: every check that can be done before the first real run, in one
// place. Its only network contact is a TCP connect to the configured test
// controller's inform port (no inform, no HTTP request). It refuses without the
// isolation acknowledgement, exactly like lab.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/unifi"
)

type preflightOpts struct {
	ConfigPath          string
	AckIsolated, AckPub bool
	DialTimeout         time.Duration
}

func preflightMain(args []string, out io.Writer) error {
	var o preflightOpts
	fs := flag.NewFlagSet("preflight", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&o.ConfigPath, "config", "", "lab config (mode: lab)")
	fs.BoolVar(&o.AckIsolated, "ack-isolated-controller", false, "confirm the controller is an ISOLATED test controller")
	fs.BoolVar(&o.AckPub, "ack-public-controller", false, "allow a non-private controller address")
	fs.DurationVar(&o.DialTimeout, "dial-timeout", 3*time.Second, "TCP connect timeout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return runPreflight(context.Background(), o, out)
}

func runPreflight(ctx context.Context, o preflightOpts, out io.Writer) error {
	fails := 0
	pass := func(f string, a ...any) { fmt.Fprintf(out, "PASS  "+f+"\n", a...) }
	fail := func(f string, a ...any) { fails++; fmt.Fprintf(out, "FAIL  "+f+"\n", a...) }
	info := func(f string, a ...any) { fmt.Fprintf(out, "INFO  "+f+"\n", a...) }

	if o.ConfigPath == "" {
		return errors.New("-config is required")
	}
	if !o.AckIsolated {
		return errors.New("refusing to run without -ack-isolated-controller (AGENTS.md: never the production UDM SE)")
	}
	cfg, err := config.Load(o.ConfigPath)
	if err != nil {
		fail("config: %v", err)
		return fmt.Errorf("%d check(s) failed", fails)
	}
	pass("config validates (read-only, no production flags)")
	if cfg.Mode != "lab" && cfg.Mode != "production" {
		fail("config mode is %q; runs need mode: lab or production", cfg.Mode)
	} else {
		pass("mode: lab")
	}

	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	informURL, err := emu.ResolveInformURL(rctx, cfg.Controller.InformURL)
	cancel()
	if err != nil {
		fail("controller URL: %v", err)
		return fmt.Errorf("%d check(s) failed", fails)
	}
	pass("controller URL resolves to an IP address (the controller rejects host names once adoption starts)")

	if err := checkControllerBoundary(informURL, cfg.Controller.ProductionHosts, o.AckPub); err != nil {
		fail("controller boundary: %v", err)
	} else {
		pass("controller address is private/loopback and not in controller.production_hosts")
	}
	if len(cfg.Controller.ProductionHosts) == 0 {
		info("controller.production_hosts is empty: add your PRODUCTION controller's address(es) to your local config so lab can refuse them with no override")
	}

	u, _ := url.Parse(informURL)
	host, port := u.Hostname(), u.Port()
	if port == "" {
		port = "80"
	}
	d := net.Dialer{Timeout: o.DialTimeout}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		fail("cannot open a TCP connection to the controller's inform port: %v", err)
	} else {
		conn.Close()
		pass("TCP connect to the controller's inform port succeeded (nothing was sent)")
	}

	for i, name := range []string{cfg.Personas.Switch.UnifiModel, cfg.Personas.AP.UnifiModel} {
		if config.IsAuto(name) {
			if i == 0 {
				name = "EAV-XG-24-PoE"
			} else {
				name = "E7"
			}
			info("persona is chosen from the hardware when the lab starts; checking the one the catalog offers: %s", name)
		}
		p, ok := unifi.Personas[name]
		if !ok {
			fail("no persona %q", name)
			continue
		}
		code, cerr := p.EmitModelCode(true)
		if cerr != nil {
			fail("persona %s: %v", name, cerr)
			continue
		}
		pass("persona %s -> inform model %s (status: %s)", name, code, p.CodeStatus)
	}
	info("E7 needs UniFi Network 9.2.87 or newer (Ubiquiti spec and controller DB agree). No minimum version is published for the EAV: record the controller's version in the evidence log.")
	info("the controller will show each device as PENDING until you adopt it in its UI; adopt ONE device first (docs/07 M0)")

	s := cfg.Sources
	info("sources: aoscx enabled=%v, mist enabled=%v (live sources need -ack-read-only-access and your approval; fixtures need neither)", s.AOSCX.Enabled, s.Mist.Enabled)

	if fails > 0 {
		return fmt.Errorf("%d check(s) failed: do not start the lab", fails)
	}
	fmt.Fprintln(out, "preflight OK: nothing was sent to the controller; start `lab` when ready")
	return nil
}

var _ = os.Stdout
