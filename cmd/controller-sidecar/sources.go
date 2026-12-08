package main

// Construction of the vendor clients from validated config. This is the only
// place credentials are read from disk.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/secret"
)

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

func newMistClient(cfg *config.Config) (*mist.Client, error) {
	s := cfg.Sources.Mist
	if !s.Enabled {
		return nil, errors.New("sources.mist.enabled is false")
	}
	tok, err := secret.Read(s.CredentialRef)
	if err != nil {
		return nil, err
	}
	return mist.NewClient(mist.Options{BaseURL: s.BaseURL, Token: tok, SiteID: s.SiteID})
}

const ackReadOnlyAccess = "ack-read-only-access"
const ackWriteAccess = "ack-write-access"

func needAck(ok bool) error {
	if !ok {
		return fmt.Errorf("refusing to contact a real device/cloud without -%s: confirm the maintainer approved this exact read-only test (AGENTS.md)", ackReadOnlyAccess)
	}
	return nil
}

// useDeviceLayout is set by the commands that load a config whose switch persona
// is automatic: their layout comes from the switch itself, not from the 24SR10
// expectation. A named persona keeps the fixed expectation.
var useDeviceLayout bool

func noteLayoutSource(cfg *config.Config) {
	useDeviceLayout = config.IsAuto(cfg.Personas.Switch.UnifiModel)
}

func layoutOf(ctx context.Context, s *aoscx.Session) []aoscx.PortSpec {
	if useDeviceLayout {
		return s.DeviceLayout(ctx)
	}
	return aoscx.Layout24SR10()
}
