package main

// The built-in AOS-CX path (sources.aoscx), in one place: the sessions, the
// write guard's transports, and (below) what `lab` and `run` need from the
// switch. The files that run the service name no vendor (issue #7). It is not
// looked up in the connector registry: see docs/23 for why.

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/catalog"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/netpath"
	"github.com/alexpitcher/controller-sidecar/internal/render"
	"github.com/alexpitcher/controller-sidecar/internal/secret"
	"github.com/alexpitcher/controller-sidecar/internal/unifi"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

// cxUplinks is the learned set of ports that are never written (see
// learnUplinks). runLab holds it only to ask whether it has been learned.
type cxUplinks = aoscx.UplinkSet

// cxSession is one REST session on the built-in AOS-CX switch, as the other
// command files hold it.
type cxSession = aoscx.Session

func newAOSCXSession(cfg *config.Config) (*aoscx.Session, error) {
	return newAOSCXSessionW(cfg, false)
}

// newAOSCXSessionW builds the session; allowWrites admits only the allowlisted
// PATCH shapes (aoscx.WritePATCHAllowed), used solely by cx-write.
func newAOSCXSessionW(cfg *config.Config, allowWrites bool) (*aoscx.Session, error) {
	hs := aoscx.HomeScopeWith(cfg.Personas.Switch.UplinkPorts)
	return newAOSCXSessionScoped(cfg, allowWrites, &hs)
}

// newAOSCXSessionScoped is newAOSCXSessionW with an explicit write scope.
func newAOSCXSessionScoped(cfg *config.Config, allowWrites bool, sc *aoscx.Scope) (*aoscx.Session, error) {
	s := cfg.Sources.AOSCX
	if !s.Enabled {
		return nil, errors.New("sources.aoscx.enabled is false")
	}
	pw, err := secret.Read(s.CredentialRef)
	if err != nil {
		return nil, err
	}
	sess, err := aoscx.NewSession(aoscx.Options{
		BaseURL: s.BaseURL, Version: s.APIVersion, Username: s.Username, Password: pw, CAFile: s.CAFile, PinnedCertSHA256: s.PinnedCertSHA256, AllowWrites: allowWrites, Scope: sc,
	})
	if err == nil {
		trackCXSession(cfg, sess)
		sess.SetLedger(sessionLedgerDir)
		reapOnce.Do(func() { // before this process's first login
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if n := sess.ReapStale(ctx); n > 0 {
				log.Printf("switch: logged out %d REST session(s) left by an earlier run that was killed", n)
			}
		})
	}
	return sess, err
}

// openCX holds every built-in switch session a start has opened, by the config
// it was opened for, so that a start which is refused after logging in can log
// out of all of them (closeCXSessions). A session that never logged in, or was
// already closed, costs nothing to close again.
var (
	openCXMu sync.Mutex
	openCX   = map[*config.Config][]*aoscx.Session{}
)

func trackCXSession(cfg *config.Config, s *aoscx.Session) {
	openCXMu.Lock()
	openCX[cfg] = append(openCX[cfg], s)
	openCXMu.Unlock()
}

// closeCXSessions logs out of every switch session opened for cfg that is
// still open, and removes it from the saved sessions. Safe to call twice.
func closeCXSessions(cfg *config.Config) {
	openCXMu.Lock()
	list := openCX[cfg]
	delete(openCX, cfg)
	openCXMu.Unlock()
	for _, s := range list {
		c, cc := context.WithTimeout(context.Background(), 5*time.Second)
		if err := s.Close(c); err != nil {
			log.Printf("aoscx logout: %v", err)
		}
		cc()
	}
}

// sessionLedgerDir is the service's state directory (set by `lab`/`run`): every
// switch session opened is recorded there so a killed process's leftovers are
// logged out by the next start (internal/aoscx/ledger.go).
var sessionLedgerDir string

var reapOnce sync.Once

func layoutOf(ctx context.Context, s *aoscx.Session) []aoscx.PortSpec {
	if useDeviceLayout {
		return s.DeviceLayout(ctx)
	}
	return aoscx.Layout24SR10()
}

// cxGuard is the write guard over the built-in AOS-CX transports of one write
// session. The guard itself knows no vendor (issue #7), so the AOS-CX writers
// are built here.
func cxGuard(s *aoscx.Session, pol writeguard.Policy, audit string) *writeguard.Writer {
	return &writeguard.Writer{V: aoscx.NewPortWriter(s), LV: aoscx.NewLinkWriter(s), VV: aoscx.NewVLANWriter(s), Policy: pol, Audit: audit}
}

// resolveCXScope decides what the writer may touch. Without a pin it is the
// narrow home allowlist. With lab_owned.cx_serial the switch's own serial is read
// and must match before the widened lab scope is granted. In both cases the set
// of ports that must never be written is LEARNED over time (learnUplinks) and
// re-checked every few minutes; a lab-owned switch is simply held, not refused,
// until the port facing this host is known.
func resolveCXScope(ctx context.Context, plan *labPlan) (aoscx.Scope, bool, *aoscx.UplinkSet, error) {
	cfg := plan.cfg
	rs := plan.session
	if rs == nil {
		var err error
		if rs, err = newAOSCXSession(cfg); err != nil {
			return aoscx.Scope{}, false, nil, err
		}
	}
	cfgUps := cfg.Personas.Switch.UplinkPorts
	set := cxUplinkSet(cfg)
	lab := cfg.LabOwned.CXSerial != ""
	if lab {
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		got, err := rs.FetchSerial(cctx)
		cancel()
		if err != nil {
			return aoscx.Scope{}, false, nil, fmt.Errorf("cannot confirm this switch is the lab-owned one (serial unreadable): %w", err)
		}
		if subtle.ConstantTimeCompare([]byte(strings.ToUpper(strings.TrimSpace(got))), []byte(strings.ToUpper(strings.TrimSpace(cfg.LabOwned.CXSerial)))) != 1 {
			return aoscx.Scope{}, false, nil, errors.New("this switch's serial does not match lab_owned.cx_serial: refusing to write (wrong switch)")
		}
	}
	go learnUplinks(ctx, rs, plan.layout, cfgUps, set, lab)
	return cxScopeFor(cfg, set, lab), lab, set, nil
}

// cxUplinkSet starts the never-write set from the configured uplinks; it counts
// as learned only when some are configured.
func cxUplinkSet(cfg *config.Config) *aoscx.UplinkSet {
	cfgUps := cfg.Personas.Switch.UplinkPorts
	return aoscx.NewUplinkSet(cfgUps, len(cfgUps) > 0)
}

// cxScopeFor is the write scope of the built-in AOS-CX path, one of three: the
// lab-owned switch (lab: its serial matched the pin), the production switch, or
// the narrow home default. TestCXScopeValues pins every value of each.
func cxScopeFor(cfg *config.Config, set *aoscx.UplinkSet, lab bool) aoscx.Scope {
	if lab {
		return aoscx.LabScopeSet(set, cfg.LabOwned.CXMgmtVLANs)
	}
	if cfg.Production() {
		// On the real home switch nothing is written until the port facing this host is
		// known, so the way out can never be a port the tool is allowed to touch.
		return aoscx.ProductionScopeSet(set, cfg.Personas.Switch.ManagementVLANs)
	}
	return aoscx.HomeScopeSet(set)
}

// learnUplinks keeps the never-write set up to date from the network itself:
// the port where this host's MAC and its gateway's MAC are learned (the way out),
// plus cage ports, LAG members and existing trunks. It retries every 30 s until
// the way out is known, then re-checks every 5 minutes (like a controller
// re-learning topology), so a quiet MAC table at start is not a failure.
func learnUplinks(ctx context.Context, rs *aoscx.Session, layout []aoscx.PortSpec, cfgUps []string, set *aoscx.UplinkSet, lab bool) {
	wait := 30 * time.Second
	for first := true; ; first = false {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		ups := append([]string(nil), cfgUps...)
		var pathPorts []string
		if lp, err := netpath.Local(); err == nil {
			if ci, err := rs.FetchClients(cctx, layout); err == nil && ci.MACsRead {
				pathPorts = aoscx.PortsOfMACs(ci.MACs, []string{lp.OwnMAC, lp.GatewayMAC})
				ups = append(ups, pathPorts...)
			}
		}
		if pcfg, err := rs.FetchPortConfig(cctx); err == nil {
			switch {
			case lab:
				// A lab-owned switch is the maintainer's to configure: only the port facing this
				// host and aggregated links are protected. Cages and trunks are not, or the
				// ports this tool configures itself would freeze (lab report A2).
				ups = append(ups, aoscx.LAGMembers(pcfg)...)
			case first:
				// a trunk this service made itself (a port the maintainer put on tagged VLANs in
				// UniFi) is not an uplink: it must stay editable and restorable
				mine := managedPortsFromState()
				for _, u := range aoscx.DetectUplinks(layout, pcfg) {
					if !mine[u] {
						ups = append(ups, u)
					}
				}
			default: // later passes: only what is not of our own making
				ups = append(ups, aoscx.LAGMembers(pcfg)...)
				for _, sp := range layout {
					if sp.Kind == model.KindUplink {
						ups = append(ups, sp.NativeID)
					}
				}
			}
		} else if !lab {
			for _, sp := range layout {
				if sp.Kind == model.KindUplink {
					ups = append(ups, sp.NativeID)
				}
			}
		}
		cancel()
		was := set.Learned()
		set.Replace(ups, len(pathPorts) > 0 || len(cfgUps) > 0)
		switch {
		case set.Learned() && !was:
			log.Printf("the ports facing this host are known and are never written: %s", strings.Join(ups, " "))
			wait = 5 * time.Minute
		case !set.Learned():
			log.Printf("still learning which port faces this host (its MAC table has not shown this host or its gateway yet); lab writes are held, checking again in %s", wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// cxFixture is a recorded AOS-CX observation (the -fixture file).
type cxFixture = aoscx.RawObservation

// cxFixtureSnapshot normalises a recorded observation against layout.
func cxFixtureSnapshot(raw cxFixture, layout []model.PortSpec, source, provenance string, at time.Time) model.SwitchSnapshot {
	return aoscx.Normalize(raw, layout, source, provenance, at).Snapshot
}

// cxDefaultLayout is the port layout expected when none was derived from the
// device: the CX 6300M 24SR10's.
func cxDefaultLayout() []model.PortSpec { return aoscx.Layout24SR10() }

// cxLiveReader is the live reader of the built-in switch over its shared
// session. clients turns on the MAC table and LLDP neighbours.
func cxLiveReader(s *cxSession, layout []model.PortSpec, clients bool) *aoscx.Reader {
	return &aoscx.Reader{S: s, Layout: layout, Clients: clients, Source: "aoscx-live"}
}

// autoSwitch picks the switch persona and its port map from the device itself:
// live AOS-CX is asked for its interfaces, a fixture replay reads them from the
// fixture. A switch seen only through Mist cannot be derived (it carries no
// per-port capability here), so it needs a named persona.
func autoSwitch(o labOpts, cfg *config.Config) (unifi.Persona, *render.PortMap, []model.PortSpec, *aoscx.Session, error) {
	var ifaces map[string]aoscx.Interface
	var sess *aoscx.Session
	switch {
	case o.LiveAOSCX:
		s, err := newAOSCXSession(cfg)
		if err != nil {
			return unifi.Persona{}, nil, nil, nil, err
		}
		// A switch that is briefly unreachable, or whose REST sessions are used up
		// (a killed service leaves them open), must not crash-loop the service:
		// keep trying, with a growing wait, for up to ten minutes.
		var rerr error
		for wait, deadline := 15*time.Second, time.Now().Add(10*time.Minute); ; wait = min(wait*2, 2*time.Minute) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			ifaces, rerr = s.FetchInterfaces(ctx)
			cancel()
			if rerr == nil {
				break
			}
			if time.Now().Add(wait).After(deadline) {
				return unifi.Persona{}, nil, nil, nil, fmt.Errorf("reading the switch's ports to choose a persona (gave up after 10 minutes): %w", rerr)
			}
			log.Printf("switch not readable yet (%v); trying again in %s", rerr, wait)
			stop := context.Background()
			if o.ctx != nil {
				stop = o.ctx
			}
			select {
			case <-stop.Done(): // asked to stop while waiting: do not sit out the wait
				return unifi.Persona{}, nil, nil, nil, fmt.Errorf("stopped while waiting for the switch: %w", rerr)
			case <-time.After(wait):
			}
		}
		sess = s
	case o.FixturePath != "":
		b, err := os.ReadFile(o.FixturePath)
		if err != nil {
			return unifi.Persona{}, nil, nil, nil, err
		}
		var raw aoscx.RawObservation
		if err := json.Unmarshal(b, &raw); err != nil {
			return unifi.Persona{}, nil, nil, nil, fmt.Errorf("fixture: %w", err)
		}
		ifaces = raw.Interfaces
	default:
		return unifi.Persona{}, nil, nil, nil, errors.New("personas.switch.unifi_model: automatic selection needs the switch read through AOS-CX (or a fixture); name a persona when the switch is read through Mist")
	}
	layout := aoscx.DeriveLayout(ifaces)
	fp := catalog.FingerprintOf(layout)
	if sess != nil {
		pctx, pcancel := context.WithTimeout(context.Background(), 15*time.Second)
		fp = catalog.ProbeFingerprint(pctx, sess, layout)
		pcancel()
	}
	ch, err := catalog.ChooseSwitchOpt(fp, layout, cfg.Personas.Switch.RealModel, switchChoiceOptions(cfg.Personas.Switch))
	if err != nil {
		return unifi.Persona{}, nil, nil, nil, err
	}
	log.Printf("persona chosen from the hardware: %s (%s)", ch.Persona.Name, strings.Join(ch.Notes, "; "))
	// as for a registered connector: a switch that cannot power devices never
	// advertises PoE, whatever the persona's own hardware can do
	if fp.PoE != nil && !*fp.PoE && emu.StripPoE(ch.Persona.ModelCode) {
		log.Printf("the switch has no PoE: the %s persona's ports are reported without PoE capability (poe_caps 0)", ch.Persona.Name)
	}
	return ch.Persona, ch.Map, layout, sess, nil
}
