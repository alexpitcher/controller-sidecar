package setup

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/catalog"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func layout24() []model.PortSpec {
	var l []model.PortSpec
	for i := 1; i <= 24; i++ {
		l = append(l, model.PortSpec{NativeID: "1/1/" + itoa(i), Kind: model.KindAccess})
	}
	for i := 25; i <= 28; i++ {
		l = append(l, model.PortSpec{NativeID: "1/1/" + itoa(i), Kind: model.KindUplink})
	}
	return l
}
func itoa(i int) string { return strconv.Itoa(i) }

func env(t *testing.T, script string) (Env, *bytes.Buffer) {
	var out bytes.Buffer
	in := bufio.NewReader(strings.NewReader(script))
	return Env{
		In: in, Out: &out, ConfigDir: t.TempDir(),
		ReadSecret: func(string) (string, error) {
			s, err := in.ReadString('\n')
			return strings.TrimSpace(s), err
		},
		FetchFingerprint: func(context.Context, string) (string, string, error) {
			return strings.Repeat("ab", 32), "CN=switch", nil
		},
		CXVersion: func(context.Context, string, string) (string, error) { return "v10.17", nil },
		CXPorts: func(context.Context, string, string, string, string, string) ([]model.PortSpec, catalog.Fingerprint, error) {
			return layout24(), catalog.FingerprintOf(layout24()), nil
		},
		MistSites: func(context.Context, string, string) ([]mist.Site, error) {
			return []mist.Site{{ID: "11111111-2222-3333-4444-555555555555", Name: "Home", Org: "Org"}}, nil
		},
		MistAPs: func(context.Context, string, string, string) ([]mist.AP, error) {
			return []mist.AP{{MAC: "02aabbccdd01", Name: "ap", Model: "AP47", IP: "192.0.2.12"}, {MAC: "02aabbccdd02", Name: "x", Model: "AP99", IP: "192.0.2.13"}}, nil
		},
	}, &out
}

// controller, prod, ISOLATED, switch, user, password, trust, mist yes, region 1, token, site 1, AP 1, mode
const happy = "192.0.2.50\nn\n192.0.2.60\nISOLATED\n192.0.2.11\nmonitor\nswpass\ny\ny\n1\nmisttoken\n1\n1\n%s\n"

func TestWizardWritesAValidReadOnlyConfig(t *testing.T) {
	e, _ := env(t, strings.Replace(happy, "%s", "1", 1))
	r, err := Run(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(r, e.ConfigDir); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(e.ConfigDir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	sv := cfg.Service
	if sv.DeviceIP != "192.0.2.11" || sv.APIP != "192.0.2.12" || !sv.AckIsolatedController || sv.ManagedCX || sv.ManagedAP || sv.AckWriteAccess {
		t.Fatalf("%+v", sv)
	}
	if cfg.Controller.ProductionHosts[0] != "192.0.2.60" || cfg.Sources.AOSCX.PinnedCertSHA256 != strings.Repeat("ab", 32) {
		t.Fatalf("%+v", cfg.Controller)
	}
	for _, f := range []string{"aoscx-password", "mist-token", "config.yaml"} {
		st, err := os.Stat(filepath.Join(e.ConfigDir, f))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", f, st, err)
		}
	}
	b, _ := os.ReadFile(filepath.Join(e.ConfigDir, "config.yaml"))
	if cfg.Sources.AOSCX.APIVersion != "v10.17" {
		t.Fatalf("the discovered REST version was not written: %q", cfg.Sources.AOSCX.APIVersion)
	}
	if strings.Contains(string(b), "swpass") || strings.Contains(string(b), "misttoken") {
		t.Fatal("a secret leaked into the config")
	}
}

func TestWizardManagedLiveNeedsTheTypedWord(t *testing.T) {
	// mode 3 (live), AP not yours, then a wrong confirmation: falls back to a dry run
	e, _ := env(t, strings.Replace(happy, "%s", "3\nn\nnope", 1))
	r, err := Run(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	if !r.ManagedCX || r.ManagedApply || r.ManagedAP {
		t.Fatalf("%+v", r)
	}
	e, _ = env(t, strings.Replace(happy, "%s", "3\ny\nWRITE", 1))
	r, err = Run(context.Background(), e)
	if err != nil || !r.ManagedApply || !r.ManagedAP {
		t.Fatalf("%v %+v", err, r)
	}
	if err := Write(r, e.ConfigDir); err != nil {
		t.Fatal(err)
	}
	cfg, _ := config.Load(filepath.Join(e.ConfigDir, "config.yaml"))
	if cfg.PinnedAPMAC() == "" || !cfg.Service.ManagedApply || !cfg.Service.AckWriteAccess {
		t.Fatalf("%+v %+v", cfg.LabOwned, cfg.Service)
	}
}

func TestWizardRefusesWhatItMust(t *testing.T) {
	for name, script := range map[string]string{
		"same controller":  "192.0.2.50\nn\n192.0.2.50\n",
		"not confirmed":    "192.0.2.50\nn\n\nyes\n",
		"cert not trusted": "192.0.2.50\nn\n\nISOLATED\n192.0.2.11\nmonitor\npw\nn\n",
		"input ends early": "192.0.2.50\n",
	} {
		e, _ := env(t, script)
		if _, err := Run(context.Background(), e); err == nil {
			t.Errorf("%s: must stop", name)
		}
	}
	e, _ := env(t, strings.Replace(happy, "%s", "1", 1))
	e.CXPorts = func(context.Context, string, string, string, string, string) ([]model.PortSpec, catalog.Fingerprint, error) {
		return nil, catalog.Fingerprint{}, errors.New("401")
	}
	if _, err := Run(context.Background(), e); err == nil {
		t.Fatal("a failed switch login must stop setup")
	}
}

func TestWizardSkipsUnsupportedAPsAndFallsBackWhenMistListingFails(t *testing.T) {
	e, out := env(t, strings.Replace(happy, "%s", "1", 1))
	r, err := Run(context.Background(), e)
	if err != nil || r.APMAC != "02aabbccdd01" || !strings.Contains(out.String(), "AP99") {
		t.Fatalf("%v %+v", err, r)
	}
	e, _ = env(t, "192.0.2.50\nn\n\nISOLATED\n192.0.2.11\nmonitor\npw\ny\ny\n1\ntok\nsite-id\n02aabbccdd09\n192.0.2.20\n1\n")
	e.MistSites = func(context.Context, string, string) ([]mist.Site, error) { return nil, errors.New("boom") }
	r, err = Run(context.Background(), e)
	if err != nil || r.MistSite != "site-id" || r.APIP != "192.0.2.20" {
		t.Fatalf("%v %+v", err, r)
	}
}

func TestWizardProductionIsAYesNoChoiceAndWritesModeProduction(t *testing.T) {
	// the same address for the controller; "y" production, "y" confirm
	script := strings.Replace(happy, "192.0.2.50\nn\n192.0.2.60\nISOLATED\n", "192.0.2.60\ny\ny\nn\n", 1)
	e, _ := env(t, strings.Replace(script, "%s", "1", 1))
	r, err := Run(context.Background(), e)
	if err != nil || !r.Production {
		t.Fatalf("%v %+v", err, r)
	}
	if err := Write(r, e.ConfigDir); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(e.ConfigDir, "config.yaml"))
	if err != nil || !cfg.Production() || cfg.Mode != "production" || cfg.Service.AckIsolatedController {
		t.Fatalf("%v %+v", err, cfg.Controller)
	}
	// declining the confirmation stops setup
	e, _ = env(t, strings.Replace(strings.Replace(happy, "192.0.2.50\nn\n192.0.2.60\nISOLATED\n", "192.0.2.60\ny\nn\n", 1), "%s", "1", 1))
	if _, err := Run(context.Background(), e); err == nil {
		t.Fatal("declining must stop setup")
	}
}

func TestWizardProductionCanAddTheControllerAPIKey(t *testing.T) {
	script := strings.Replace(happy, "192.0.2.50\nn\n192.0.2.60\nISOLATED\n", "192.0.2.60\ny\ny\ny\napikey\ny\n", 1)
	e, _ := env(t, strings.Replace(script, "%s", "1", 1))
	dir := e.ConfigDir
	r, err := Run(context.Background(), e)
	if err != nil || r.APIKey != "apikey" {
		t.Fatalf("run: %v %+v", err, r)
	}
	if err := Write(r, dir); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	if cfg.Controller.APIURL != "https://192.0.2.60" || cfg.Controller.APIPinnedCertSHA == "" || !strings.HasSuffix(cfg.Controller.APIKeyRef, "unifi-api-key") {
		t.Fatalf("controller settings: %+v", cfg.Controller)
	}
	st, err := os.Stat(filepath.Join(dir, "unifi-api-key"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", err, st)
	}
}

func TestWizardProductionAsksForManagementVLANs(t *testing.T) {
	script := strings.Replace(happy, "192.0.2.50\nn\n192.0.2.60\nISOLATED\n", "192.0.2.60\ny\ny\nn\n", 1)
	e, _ := env(t, strings.Replace(script, "%s", "2\n10, 20\nn", 1))
	r, err := Run(context.Background(), e)
	if err != nil || len(r.ManagementVLANs) != 2 || r.ManagementVLANs[0] != 10 {
		t.Fatalf("%v %+v", err, r.ManagementVLANs)
	}
	if err := Write(r, e.ConfigDir); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(e.ConfigDir, "config.yaml"))
	if err != nil || len(cfg.Personas.Switch.ManagementVLANs) != 2 {
		t.Fatalf("%v %+v", err, cfg.Personas.Switch)
	}
	if _, err := parseVLANs("1"); err == nil {
		t.Fatal("VLAN 1 accepted")
	}
}
