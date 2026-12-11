package main

// Owner-approved rename of the two persona devices in the controller
// (AGENTS.md 2026-12-07, docs/10 D-118): the first and only use of the
// controller's REST API. Production mode, opt-in by configuring
// controller.api_url.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/secret"
	"github.com/alexpitcher/controller-sidecar/internal/tlspin"
	"github.com/alexpitcher/controller-sidecar/internal/unifictl"
)

// renameTargets lists exactly the persona devices (matched by persona MAC).
// sidecarPlaceholders are the names the emulator itself uses before the first real
// read; the controller keeps the first one it hears, so a device may show one.
// The hpen-* pair is what releases up to 0.2.0 sent: installs adopted then still
// show it, so it stays recognised.
var sidecarPlaceholders = []string{"controller-sidecar-switch", "controller-sidecar-ap", "hpen-lab", "hpen-lab-ap"}

// controllerProductNames are the names a controller gives an adopted device of
// a model nobody named, where they differ from the profile's display string.
// Observed on UniFi Network 11.1.61 (docs/11, 2026-12-11). A model not listed
// here is renamed only if the controller shows its code or display string.
var controllerProductNames = map[string][]string{
	"USL48B": {"USW-48-G2"},
	"USMINI": {"USW Flex Mini"},
}

func renameTargets(plan *labPlan, sw func() model.SwitchSnapshot, ap func() (model.APSnapshot, bool)) []unifictl.Target {
	var ts []unifictl.Target
	add := func(role, mac, modelID, personaName string, want func() string) {
		if mac == "" {
			return
		}
		names := append([]string{modelID, personaName, strings.ReplaceAll(personaName, "-", " ")}, sidecarPlaceholders...)
		if p, ok := emu.Profile(modelID); ok {
			names = append(names, p.ModelDisplay)
		}
		ts = append(ts, unifictl.Target{Role: role, MAC: mac, DefaultNames: names, WantName: want})
	}
	add("switch", plan.mac, plan.modelID, plan.persona.Name, func() string {
		if sw == nil {
			return ""
		}
		return sw().Hostname
	})
	if plan.ap != nil {
		add("ap", plan.ap.mac, plan.ap.modelID, plan.ap.persona.Name, func() string {
			if ap == nil {
				return ""
			}
			v, ok := ap()
			if !ok {
				return ""
			}
			return v.Name
		})
	}
	// A hypervisor persona has no device to take a name from: its configured
	// name is the one wanted.
	for _, hp := range plan.hv {
		name := hp.name
		add(hp.role, hp.mac, hp.modelID, name, func() string { return name })
		t := &ts[len(ts)-1]
		// The configured name is what is wanted, never a default; the product
		// names are the controller's own for these models.
		t.DefaultNames = append([]string{hp.modelID}, sidecarPlaceholders...)
		if p, ok := emu.Profile(hp.modelID); ok {
			t.DefaultNames = append(t.DefaultNames, p.ModelDisplay)
		}
		t.DefaultNames = append(t.DefaultNames, controllerProductNames[hp.modelID]...)
		t.Recheck = true
	}
	return ts
}

func newControllerClient(cfg *config.Config) (*unifictl.Client, error) {
	k := cfg.Controller
	key, err := secret.Read(k.APIKeyRef)
	if err != nil {
		return nil, err
	}
	return unifictl.NewClient(k.APIURL, k.Site, key, k.APIPinnedCertSHA, k.APICAFile, tlspin.Named)
}

// startWLANIDs reads the controller's Wi-Fi network ids every five minutes (read-only)
// for the Connectivity events; nil when the controller API is not configured.
func startWLANIDs(ctx context.Context, cfg *config.Config) func() map[string]string {
	if cfg.Controller.APIURL == "" || !cfg.Production() {
		return nil
	}
	c, err := newControllerClient(cfg)
	if err != nil {
		log.Printf("wifi connectivity: no network ids (controller API: %v); events are not sent", err)
		return nil
	}
	var mu sync.Mutex
	var ids map[string]string
	read := func() {
		got, err := c.WLANIDs(ctx)
		if err != nil {
			log.Printf("wifi connectivity: reading network ids: %v", err)
			return
		}
		mu.Lock()
		ids = got
		mu.Unlock()
	}
	go func() {
		read()
		t := time.NewTicker(5 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				read()
			}
		}
	}()
	return func() map[string]string { mu.Lock(); defer mu.Unlock(); return ids }
}

func newRenamer(cfg *config.Config, stateDir string) (*unifictl.Renamer, error) {
	c, err := newControllerClient(cfg)
	if err != nil {
		return nil, err
	}
	return renamerFor(c, stateDir), nil
}

// renamerFor builds the renamer over the state directory's decision file and
// audit log.
func renamerFor(c *unifictl.Client, stateDir string) *unifictl.Renamer {
	statePath := filepath.Join(stateDir, "controller-rename.json")
	done := map[string]string{}
	if b, err := os.ReadFile(statePath); err == nil {
		_ = json.Unmarshal(b, &done)
	}
	auditPath := filepath.Join(stateDir, "controller-audit.jsonl")
	audit := func(m map[string]any) {
		b, _ := json.Marshal(m)
		log.Printf("controller rename: %s", b)
		if f, err := os.OpenFile(auditPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_, _ = f.Write(append(b, '\n'))
			_ = f.Close()
		}
	}
	save := func(m map[string]string) {
		b, _ := json.Marshal(m)
		_ = os.WriteFile(statePath, b, 0o600)
	}
	return unifictl.NewRenamer(c, audit, done, save)
}

// renamePass checks every target once and returns how many are still to be
// decided. Whether a target is already decided is Check's to say, not this
// loop's: Check looks once more at a device an earlier version took for
// owner-named (Target.Recheck), which a test here before it would skip. That
// is what happened on 0.3.0-alpha.2+5e2d538 (home, 2026-12-11).
func renamePass(ctx context.Context, r *unifictl.Renamer, ts []unifictl.Target) (pending int) {
	for _, tg := range ts {
		cctx, cancel := context.WithTimeout(ctx, 90*time.Second) // a write's read-back may take 30 s
		res, err := r.Check(cctx, tg, true)
		cancel()
		if err != nil {
			log.Printf("controller rename (%s): %v", tg.Role, err)
		}
		// Still to do: anything not decided for good, except a device given up
		// on for this run.
		if !r.Decided(tg.MAC) && res != unifictl.AlreadyNow && res != unifictl.GaveUp {
			pending++
		}
	}
	return pending
}

// runRenamer checks the targets every interval until each is decided for good.
func runRenamer(ctx context.Context, r *unifictl.Renamer, ts []unifictl.Target, every time.Duration) {
	t := time.NewTimer(30 * time.Second) // let adoption and the first inform settle
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if renamePass(ctx, r, ts) == 0 {
			return
		}
		t.Reset(every)
	}
}

func startRename(ctx context.Context, plan *labPlan, stateDir string, out io.Writer, sw func() model.SwitchSnapshot, ap func() (model.APSnapshot, bool)) error {
	if plan.cfg.Controller.APIURL == "" || !plan.cfg.Production() || stateDir == "" {
		return nil
	}
	r, err := newRenamer(plan.cfg, stateDir)
	if err != nil {
		// The rename is optional: a missing or unreadable API key file must not take
		// the personas offline (lab tester C2, 2026-12-08).
		log.Printf("controller rename: not started (%v); the devices keep their default names", err)
		return nil
	}
	ts := renameTargets(plan, sw, ap)
	fmt.Fprintf(out, "  controller rename ON: the %d persona device(s) get their real hostname as display name when the controller still shows the default model name; nothing else is written to the controller\n", len(ts))
	go runRenamer(ctx, r, ts, 5*time.Minute)
	return nil
}
