package main

// The built-in AOS-CX path (sources.aoscx), in one place: the sessions, the
// write guard's transports, and (below) what `lab` and `run` need from the
// switch. The files that run the service name no vendor (issue #7). It is not
// looked up in the connector registry: see docs/23 for why.

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/netpath"
	"github.com/alexpitcher/controller-sidecar/internal/secret"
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
