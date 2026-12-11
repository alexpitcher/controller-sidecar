package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/catalog"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/setup"
)

const fileConfigPath = "/etc/controller-sidecar/config.yaml"

// envConfigDir is where a config built from SIDECAR_* variables is written:
// inside the state directory, which the service owns and may write.
func envConfigDir(stateDir string) string { return filepath.Join(stateDir, "env-config") }

// defaultConfigPath is what doctor and bundle read when no -config is given:
// the wizard's file, or the one the running service built from its environment.
func defaultConfigPath() string {
	if _, err := os.Stat(fileConfigPath); err == nil {
		return fileConfigPath
	}
	if p := filepath.Join(envConfigDir(defaultStateDir()), "config.yaml"); fileExists(p) {
		return p
	}
	return fileConfigPath
}

func fileExists(p string) bool { st, err := os.Stat(p); return err == nil && !st.IsDir() }

// discovery is the real network side of setup, shared by the wizard and
// environment configuration.
func discovery() setup.Env {
	return setup.Env{
		FetchFingerprint: aoscx.FetchLeafFingerprint,
		CXPorts:          cxPortsViaREST,
		CXVersion:        aoscx.DiscoverVersion,
		CXVerified:       aoscx.VerifiedVersions,
		MistSites: func(ctx context.Context, base, tok string) ([]setup.Site, error) {
			d, err := mist.NewDiscoverer(base, tok, nil)
			if err != nil {
				return nil, err
			}
			sites, err := d.Sites(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]setup.Site, len(sites))
			for i, s := range sites {
				out[i] = setup.Site(s)
			}
			return out, nil
		},
		MistAPs: func(ctx context.Context, base, tok, site string) ([]setup.AP, error) {
			d, err := mist.NewDiscoverer(base, tok, nil)
			if err != nil {
				return nil, err
			}
			aps, err := d.APs(ctx, site)
			if err != nil {
				return nil, err
			}
			out := make([]setup.AP, len(aps))
			for i, a := range aps {
				out[i] = setup.AP(a)
			}
			return out, nil
		},
	}
}

// resolveRunConfig decides where `run` gets its config. An explicit -config
// wins; then SIDECAR_* variables, rebuilt into the state directory on every
// start so the environment stays the single source; then the wizard's file.
func resolveRunConfig(ctx context.Context, flagPath, stateDir string, e setup.Env, getenv func(string) string) (string, error) {
	switch {
	case flagPath != "":
		return flagPath, nil
	case setup.EnvConfigured(getenv):
		cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		dir := envConfigDir(stateDir)
		stamp, want := filepath.Join(dir, "settings.sha256"), setup.EnvFingerprint(getenv)
		res, err := setup.FromEnv(cctx, e, getenv)
		if err != nil {
			// The switch or Mist did not answer a lookup. If these exact settings
			// started before, run on what they produced then rather than not at all.
			var de *setup.DiscoveryError
			prev := filepath.Join(dir, "config.yaml")
			if b, rerr := os.ReadFile(stamp); errors.As(err, &de) && rerr == nil && string(b) == want && fileExists(prev) {
				log.Printf("a start-up lookup failed (%v); the settings are unchanged, so the configuration from the last successful start is used", err)
				return prev, nil
			}
			if !errors.As(err, &de) {
				// Settings that are wrong must not leave the secrets of earlier settings behind.
				_ = os.RemoveAll(dir)
			}
			return "", err
		}
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			return "", err
		}
		if err := os.RemoveAll(dir); err != nil {
			return "", err
		}
		if err := os.Mkdir(dir, 0o700); err != nil {
			return "", err
		}
		if err := setup.Write(res, dir); err != nil {
			return "", fmt.Errorf("environment configuration: %w", err)
		}
		if err := os.WriteFile(stamp, []byte(want), 0o600); err != nil {
			return "", err
		}
		what := "no switch"
		if res.CXHost != "" {
			what = "switch over REST " + res.CXVersion
		}
		if res.APMAC != "" {
			what += ", access point " + res.APModel
		}
		log.Printf("configuration built from the environment: %s", what)
		return res.ConfigPath, nil
	case fileExists(fileConfigPath):
		return fileConfigPath, nil
	}
	return "", errors.New("no configuration: set " + setup.EnvController + " and the other SIDECAR_* variables (README), or give -config <file> written by `setup`")
}

// cxPortsViaREST is the production setup.Env.CXPorts: a real, read-only AOS-CX session.
func cxPortsViaREST(ctx context.Context, base, version, user, pass, fp string) ([]model.PortSpec, catalog.Fingerprint, error) {
	s, err := aoscx.NewSession(aoscx.Options{BaseURL: base, Version: version, Username: user, Password: pass, PinnedCertSHA256: fp})
	if err != nil {
		return nil, catalog.Fingerprint{}, err
	}
	defer func() { // its own deadline: ctx may be the reason the read ended
		c, cc := context.WithTimeout(context.Background(), 5*time.Second)
		defer cc()
		if err := s.Close(c); err != nil {
			log.Printf("aoscx logout: %v", err)
		}
	}()
	ifaces, err := s.FetchInterfaces(ctx)
	if err != nil {
		return nil, catalog.Fingerprint{}, err
	}
	layout := aoscx.DeriveLayout(ifaces)
	return layout, catalog.ProbeFingerprint(ctx, s, layout), nil
}
