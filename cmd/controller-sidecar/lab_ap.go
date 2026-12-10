package main

// The AP half of `lab`: one synthetic E7 reporting a Mist AP's observed state.
// Same safety posture as the switch half: explicit acknowledgements, virtual
// MAC, read-only sources, and no stale or invented state.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/alexpitcher/controller-sidecar/internal/apintent"
	"github.com/alexpitcher/controller-sidecar/internal/catalog"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/bridge"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/poller"
	"github.com/alexpitcher/controller-sidecar/internal/render"
	"github.com/alexpitcher/controller-sidecar/internal/secret"
	"github.com/alexpitcher/controller-sidecar/internal/unifi"
)

// replayAPMAC is the MAC the official Mist client example references; fixture
// replay re-keys the AP and its clients onto it so the two payloads describe
// one AP.
const replayAPMAC = "5c5b358e6fea"

type apPlan struct {
	persona  unifi.Persona
	modelID  string
	mac, ip  string
	apMAC    string       // the real AP being reported
	client   *mist.Client // nil when replaying
	replayed func() model.APSnapshot
	names    bool
	peer     *bridge.Peer // set by the switch side (lab.go): where this AP is plugged in
	// reader is a registered access point connector (-live-ap); nil for Mist
	// and for fixture replay.
	reader connector.APReader
}

// registeredAPSettings finds the enabled sources.devices entry of a registered
// access point type and turns it into connector settings.
func registeredAPSettings(cfg *config.Config, typ string) (connector.Settings, error) {
	var dev *config.Device
	for i := range cfg.Sources.Other {
		if cfg.Sources.Other[i].Type == typ {
			dev = &cfg.Sources.Other[i]
		}
	}
	if dev == nil {
		return nil, fmt.Errorf("-live-ap %s: no sources.devices entry of that type (the Mist AP uses -live-mist); registered access point connectors: %v", typ, connector.APTypes())
	}
	if !dev.Enabled {
		return nil, fmt.Errorf("sources.devices entry %q is not enabled", dev.Type)
	}
	settings, err := deviceSettings(*dev)
	if err != nil {
		return nil, err
	}
	if _, set := settings["include_names"]; !set && cfg.Telemetry.Names() {
		settings["include_names"] = "true"
	}
	return settings, nil
}

// apFromConnector builds the -live-ap reader and reads the AP's identity, so
// the persona can be chosen from the hardware. Read-only.
func apFromConnector(cfg *config.Config, typ string) (connector.APReader, connector.APIdentity, error) {
	settings, err := registeredAPSettings(cfg, typ)
	if err != nil {
		return nil, connector.APIdentity{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	r, err := connector.NewAP(ctx, typ, settings)
	if err != nil {
		return nil, connector.APIdentity{}, err
	}
	id, err := r.Identify(ctx)
	if err != nil {
		r.Close(context.Background())
		return nil, connector.APIdentity{}, fmt.Errorf("%s: reading the access point's identity: %w", typ, err)
	}
	return r, id, nil
}

func planAP(o labOpts, cfg *config.Config, switchMAC string, shared *mist.Client) (*apPlan, error) {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	if o.APIP == "" {
		bad("-ap-ip is required with -with-ap")
	}
	n := 0
	for _, on := range []bool{o.MistFixtureDir != "", o.LiveMist, o.LiveAP != ""} {
		if on {
			n++
		}
	}
	if n != 1 {
		bad("give exactly one of -mist-fixture <dir>, -live-mist or -live-ap <type> with -with-ap")
	}
	if o.LiveMist || o.LiveAP != "" {
		if err := needAck(o.AckReadOnly); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	var reader connector.APReader
	if o.LiveAP != "" {
		r, id, err := apFromConnector(cfg, o.LiveAP)
		if err != nil {
			return nil, err
		}
		reader = r
		if config.IsAuto(cfg.Personas.AP.UnifiModel) {
			ch, cerr := catalog.ChooseAPPersona(id.Model)
			if cerr != nil {
				r.Close(context.Background())
				return nil, cerr
			}
			if ch.Note != "" {
				log.Printf("AP persona: %s", ch.Note)
			}
			log.Printf("AP persona chosen from the hardware (%s reports %s, bands %v): %s", o.LiveAP, id.Model, id.Bands, ch.Persona.Name)
			cfg.Personas.AP.UnifiModel = ch.Persona.Name
		}
	}
	planned := false
	defer func() {
		if reader != nil && !planned {
			reader.Close(context.Background())
		}
	}()
	if config.IsAuto(cfg.Personas.AP.UnifiModel) {
		name := ""
		if !o.LiveMist {
			// a replayed fixture's model goes through the same table as a live AP's,
			// so every row of mapping/ap-mapping.csv can be exercised without a cloud
			m, err := replayAPModel(o.MistFixtureDir)
			if err != nil {
				return nil, err
			}
			if m == "" {
				return nil, errors.New("the Mist fixture's AP has no model, so its persona cannot be chosen (add a \"model\" to it, or name a persona in personas.ap.unifi_model)")
			}
			ch, cerr := catalog.ChooseAPPersona(m)
			if cerr != nil {
				return nil, cerr
			}
			name = ch.Persona.Name
			if ch.Note != "" {
				log.Printf("AP persona: %s", ch.Note)
			}
			log.Printf("AP persona chosen from the fixture's model %q: %s", m, name)
		}
		if o.LiveMist {
			if _, ok := model.NormalizeMAC(cfg.Sources.Mist.APMAC); !ok {
				return nil, errors.New("sources.mist.ap_mac must be set for -live-mist")
			}
			if shared == nil {
				c, err := newMistClient(cfg)
				if err != nil {
					return nil, err
				}
				shared = c
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			stats, err := shared.GetAPStats(ctx)
			if err != nil {
				return nil, fmt.Errorf("reading the AP's model to choose a persona: %w", err)
			}
			want, _ := model.NormalizeMAC(cfg.Sources.Mist.APMAC)
			found := false
			for _, st := range stats {
				if m, _ := model.NormalizeMAC(st.MAC); m == want && st.Model != nil {
					ch, cerr := catalog.ChooseAPPersona(*st.Model)
					if cerr != nil {
						return nil, cerr
					}
					name = ch.Persona.Name
					if ch.Note != "" {
						log.Printf("AP persona: %s", ch.Note)
					}
					found = true
				}
			}
			if !found {
				return nil, errors.New("the configured AP was not found (or reports no model), so its persona cannot be chosen")
			}
			log.Printf("AP persona chosen from the hardware: %s", name)
		}
		cfg.Personas.AP.UnifiModel = name
	}
	persona, ok := catalog.APPersonaNamed(cfg.Personas.AP.UnifiModel)
	if !ok {
		return nil, fmt.Errorf("no persona %q", cfg.Personas.AP.UnifiModel)
	}
	modelID, err := persona.EmitModelCode(true)
	if err != nil {
		return nil, err
	}
	warnUnverifiedCode(persona)
	if _, known := emu.Profile(modelID); !known {
		return nil, fmt.Errorf("emulator has no profile for model %q", modelID)
	}
	emu.OverrideRadioCaps(modelID, cfg.Personas.AP.RadioCaps, cfg.Personas.AP.RadioCaps2)
	switch {
	case len(cfg.Personas.AP.RadioBands) > 0:
		apintent.RadioBands = cfg.Personas.AP.RadioBands
	}

	devMAC, device := cfg.APDeviceMAC()
	mac, err := personaMAC("ap", "-ap-mac", o.APMAC, o.SeedFile, devMAC, device, cfg.Production(), o.AckDeviceIdentity)
	if err != nil {
		return nil, err
	}
	if m, _ := model.NormalizeMAC(mac); m == switchMAC {
		return nil, errors.New("the AP and switch personas need different MACs")
	}

	p := &apPlan{persona: persona, modelID: modelID, mac: mac, ip: o.APIP, names: cfg.Telemetry.Names()}
	if reader != nil {
		p.reader, planned = reader, true
		return p, nil
	}
	if o.LiveMist {
		if _, ok := model.NormalizeMAC(cfg.Sources.Mist.APMAC); !ok {
			return nil, errors.New("sources.mist.ap_mac must be set for -live-mist")
		}
		c := shared
		if c == nil {
			var err error
			if c, err = newMistClient(cfg); err != nil {
				return nil, err
			}
		}
		p.client, p.apMAC = c, cfg.Sources.Mist.APMAC
		return p, nil
	}
	snap, err := loadMistReplay(o.MistFixtureDir, p.names)
	if err != nil {
		return nil, err
	}
	p.apMAC, p.replayed = replayAPMAC, snap
	return p, nil
}

func readMistFile[T any](dir, name string) ([]T, error) {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	var f struct {
		Data []T `json:"data"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return f.Data, nil
}

// loadMistReplay replays the vendor's example payloads as a live observation:
// the AP and clients are re-keyed to replayAPMAC and the client timestamps are
// refreshed on every call, because a static file has no real age. Synthetic by
// construction; the startup banner says so.
// replayAPModel returns the first AP's model in a Mist fixture, "" if it has none.
func replayAPModel(dir string) (string, error) {
	aps, err := readMistFile[mist.APStat](dir, "ap-device-stats.example.json")
	if err != nil {
		return "", err
	}
	if len(aps) == 0 || aps[0].Model == nil {
		return "", nil
	}
	return *aps[0].Model, nil
}

func loadMistReplay(dir string, names bool) (func() model.APSnapshot, error) {
	aps, err := readMistFile[mist.APStat](dir, "ap-device-stats.example.json")
	if err != nil {
		return nil, err
	}
	clients, err := readMistFile[mist.WirelessClient](dir, "wireless-clients.example.json")
	if err != nil {
		return nil, err
	}
	if len(aps) == 0 {
		return nil, errors.New("mist fixture has no AP")
	}
	aps[0].MAC = replayAPMAC
	return func() model.APSnapshot {
		now := time.Now()
		ls := float64(now.Unix())
		cs := make([]mist.WirelessClient, len(clients))
		copy(cs, clients)
		for i := range cs {
			cs[i].APMAC, cs[i].LastSeen = replayAPMAC, &ls
		}
		snap, err := mist.NormalizeAP(aps[:1], cs, replayAPMAC, "mist-replay", now, mist.NormalizeOptions{IncludeNames: names, MaxClientAge: 10 * time.Minute})
		if err != nil {
			return model.APSnapshot{Source: "mist-replay", Health: model.SourceUnreachable}
		}
		snap.Provenance = "official Mist example payloads replayed as live"
		snap.IP = "" // the example's address is not this AP's: -ap-ip is reported
		return snap
	}, nil
}

// apHandles lets the caller observe and stop what attach started.
type apHandles struct {
	stop   func()                          // stops the live poller (if any); defer it
	status func() poller.Status            // nil when replaying
	latest func() (model.APSnapshot, bool) // newest observation
	client *mist.Client                    // nil when replaying
	maxAge time.Duration                   // effective freshness limit (>= 3 poll intervals when polling)
	// address is what the AP persona reports as its own now, and whether its source reported it
	address func() (string, bool)
	// addressStatus: "real", or why a placeholder is reported (bridge.AddressGate.Status)
	addressStatus func() string
}

// attach adds the E7 to e and wires its telemetry.
func (p *apPlan) attach(ctx context.Context, e *emu.Emu, cfg *config.Config, o labOpts) (*apHandles, error) {
	_, apDevice := cfg.APDeviceMAC()
	gate := newAddressGate(cfg, e, "ap", p.mac, p.ip, o.StateDir, apDevice || (cfg.Telemetry.APDeviceMAC && p.peer != nil))
	if err := e.Add(emu.DeviceSpec{MAC: p.mac, Model: p.modelID, IP: startAddress(gate, p.ip), Name: "controller-sidecar-ap", ResyncOnStart: cfg.LabOwned.APReconcileBaseline || cfg.Production()}); err != nil {
		return nil, err
	}
	snapshot := p.replayed
	h := &apHandles{stop: func() {}, client: p.client, maxAge: o.MaxAge}
	if p.reader != nil {
		interval := time.Duration(cfg.Polling.MistSeconds) * time.Second // the access point poll interval, whatever the vendor
		if o.pollInterval > 0 {
			interval = o.pollInterval
		}
		h.maxAge = effectiveMaxAge(o.MaxAge, interval)
		name := p.reader.Vendor()
		poll := &poller.Poller[model.APSnapshot]{
			Name: name, Interval: interval, Jitter: 0.1,
			Fetch: p.reader.Fetch,
			OnError: func(name string, err error, n int, next time.Duration) {
				log.Printf("%s poll failed (%d in a row, retry in %s): %v", name, n, next.Round(time.Second), err)
			},
		}
		snapshot = func() model.APSnapshot {
			if v, ok := poll.Latest(); ok {
				return v
			}
			return model.APSnapshot{Source: name, Health: model.SourceUnreachable}
		}
		pctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); poll.Run(pctx) }()
		h.stop = func() {
			cancel()
			<-done
			// log out: the AP or controller holds a session until it times out
			cctx, ccancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer ccancel()
			if err := p.reader.Close(cctx); err != nil {
				log.Printf("%s: closing the session: %v", name, err)
			}
		}
		h.status, h.latest = poll.Status, poll.Latest
	} else {
		h.latest = func() (model.APSnapshot, bool) { return p.replayed(), true }
	}
	if p.client != nil {
		interval := time.Duration(cfg.Polling.MistSeconds) * time.Second
		if o.pollInterval > 0 {
			interval = o.pollInterval
		}
		h.maxAge = effectiveMaxAge(o.MaxAge, interval)
		wlanCache := &wlanLister{}
		nbCache := &neighborLister{}
		spCache := &spectrumReader{}
		atCache := &attemptReader{}
		if o.StateDir != "" {
			wlanCache.path = filepath.Join(o.StateDir, "ap-bssids-"+p.apMAC+".json")
		}
		reader := &mist.APReader{
			Client: p.client, MAC: p.apMAC, Names: p.names, Source: "mist-live",
			Enrich: func(ctx context.Context, snap *model.APSnapshot) {
				wlanCache.learn(snap.Clients, snap.Radios)
				snap.WLANs = wlanCache.get(ctx, p.client, snap.Radios)
				snap.Neighbors = nbCache.get(ctx, p.client, p.apMAC)
				snap.Spectrum, snap.SpectrumAt = spCache.get(ctx, p.client, snap.DeviceID)
				snap.Attempts = atCache.get(ctx, p.client, p.apMAC)
			},
		}
		poll := &poller.Poller[model.APSnapshot]{
			Name: "mist", Interval: interval, Jitter: 0.1,
			Fetch: reader.Fetch,
			OnError: func(name string, err error, n int, next time.Duration) {
				log.Printf("%s poll failed (%d in a row, retry in %s): %v", name, n, next.Round(time.Second), err)
			},
		}
		snapshot = func() model.APSnapshot {
			if v, ok := poll.Latest(); ok {
				return v
			}
			return model.APSnapshot{Source: "mist-live", Health: model.SourceUnreachable}
		}
		pctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); poll.Run(pctx) }()
		h.stop = func() { cancel(); <-done }
		h.status, h.latest = poll.Status, poll.Latest
	}
	if !cfg.Telemetry.APAddressFromSource {
		log.Printf("ap address: UniFi is told the configured address (service.ap_ip / -ap-ip); the address the source reports is not used unless telemetry.ap_address_from_source is set (issue #3)")
	}
	deviceIface := ""
	if cfg.Telemetry.APDeviceMAC {
		deviceIface, _ = model.NormalizeMAC(p.apMAC)
	}
	tel := &bridge.AP{
		Snapshot: snapshot, Layout: emu.APLayout(p.persona), MaxAge: h.maxAge, Peer: p.peer, IP: p.ip,
		Options: render.APOptions{VAPs: !o.NoVAP}, WLANIDs: startWLANIDs(ctx, cfg),
		AssocStatePath: assocStatePath(o.StateDir, p.mac), DeviceMAC: deviceIface, Gate: gate, IdentityDevice: apDevice, FollowAddress: cfg.Telemetry.APAddressFromSource,
		OnStale: func(stale bool, age time.Duration) {
			log.Printf("ap telemetry stale=%v (snapshot age %s)", stale, age.Round(time.Second))
		},
		OnAddress: func(first, differs bool) {
			switch {
			case !first:
				log.Printf("ap address: the source reports a new address for the access point; UniFi is told the new one")
			case differs:
				log.Printf("ap address: UniFi is told the address the source reports, which is not the configured one (service.ap_ip / -ap-ip is a fallback, used only when the source reports none)")
			default:
				log.Printf("ap address: UniFi is told the address the source reports (same as the configured one)")
			}
		},
		OnWarnings: func(ws []string) {
			for _, w := range ws {
				log.Printf("ap render warning: %s", w)
			}
		},
	}
	h.address, h.addressStatus = tel.Address, gate.Status
	if err := e.SetTelemetry(p.mac, tel); err != nil {
		h.stop()
		return nil, err
	}
	return h, nil
}

var _ = secret.Read // keep the credential reader linked for newMistClient

// assocStatePath is where the sent connectivity event ids are kept ("" without a state dir).
func assocStatePath(stateDir, mac string) string {
	if stateDir == "" {
		return ""
	}
	return filepath.Join(stateDir, "ap-assoc-sent-"+strings.ReplaceAll(mac, ":", "")+".json")
}
