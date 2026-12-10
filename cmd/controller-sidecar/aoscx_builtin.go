package main

// The built-in AOS-CX path (sources.aoscx), in one place: the sessions, the
// write guard's transports, and (below) what `lab` and `run` need from the
// switch. The files that run the service name no vendor (issue #7). It is not
// looked up in the connector registry: see docs/23 for why.

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/secret"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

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
