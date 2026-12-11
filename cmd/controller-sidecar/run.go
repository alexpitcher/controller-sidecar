package main

// run: the unattended service. It is the lab harness with product defaults, so
// an installed sidecar needs a config file, two device addresses and the three
// acknowledgements, and nothing else:
//
//   - which sources are live comes from the config (sources.aoscx.enabled,
//     sources.mist.enabled with ap_mac / switch_mac), not from flags;
//   - the virtual identities come from a seed file created in the state
//     directory on first start, so MACs are stable across restarts and
//     upgrades;
//   - adoption state, the identity seed and metrics all live under the state
//     directory; metrics listen on loopback;
//   - client insight is on (telemetry.client_insights).
//
// It still refuses without -ack-isolated-controller: the production controller
// stays out of reach until the maintainer approves that exact step.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/mapping"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
)

var mapFileForPersona = map[string]string{
	"EAV-XG-24-PoE":       "cx6300m-24sr10-to-eav-xg-24-poe.yaml",
	"USW-EnterpriseXG-24": "cx6300m-24sr10-to-usw-enterprisexg-24.yaml",
}

type runFlags struct {
	AckHypervisorPersona                                  bool
	Config, StateDir, MappingDir, DeviceIP, APIP, Metrics string
	AckIsolated, AckUnadopted, AckReadOnly                bool
	AckDeviceIdentity                                     bool
	APManaged, APManagedApply, AckWrite                   bool
	CXManaged, CXManagedApply                             bool
	// CaptureDir: a sanitized capture of the exchange with the controller (lab mode only).
	CaptureDir string
}

func runMain(args []string) error {
	var rf runFlags
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.StringVar(&rf.Config, "config", "", "config file written by setup (default: built from SIDECAR_* environment variables when SIDECAR_CONTROLLER is set, else "+fileConfigPath+")")
	fs.StringVar(&rf.StateDir, "state-dir", defaultStateDir(), "directory for adoption state and the identity seed (0700)")
	fs.StringVar(&rf.MappingDir, "mapping-dir", "", "directory holding the port-translation manifests (default: the copy built into the binary)")
	fs.StringVar(&rf.DeviceIP, "device-ip", "", "IP address the emulated switch reports (required)")
	fs.StringVar(&rf.APIP, "ap-ip", "", "IP address the emulated AP reports; with telemetry.ap_address_from_source only until Mist reports the AP's own, and when it reports none (required when the AP is configured)")
	fs.StringVar(&rf.Metrics, "metrics-addr", defaultMetricsAddr(), "serve /metrics and /healthz here (loopback); \"off\" disables. Default: "+envMetricsAddr+", else 127.0.0.1:9109. A second instance on one host needs its own")
	fs.BoolVar(&rf.AckHypervisorPersona, ackHypervisorPersona, false, "mode production only: allow personas.hypervisors, an experiment (docs/36); for a test the maintainer approved")
	fs.BoolVar(&rf.AckDeviceIdentity, ackDeviceIdentity, false, "no longer needed and does nothing: personas.<role>.identity: device is allowed in every mode (docs/34); accepted so a unit that carries it still starts")
	fs.StringVar(&rf.CaptureDir, "capture-dir", "", "mode lab only: record a SANITIZED capture of every exchange with the controller here (0700 dir); run `capture-check` on it before sharing")
	fs.BoolVar(&rf.AckIsolated, "ack-isolated-controller", false, "confirm the controller is an ISOLATED test controller, never the production UDM SE")
	fs.BoolVar(&rf.AckUnadopted, "ack-unadopted-model-code", false, "no longer needed (kept so existing scripts still run): a database-listed model code is allowed with a warning")
	fs.BoolVar(&rf.AckReadOnly, ackReadOnlyAccess, false, "confirm the maintainer approved reading the real CX and Mist")
	fs.BoolVar(&rf.APManaged, "ap-managed", false, "UniFi-managed lab-owned AP (needs lab_owned.ap_mac in the config and -"+ackWriteAccess+"); dry run unless -ap-managed-apply")
	fs.BoolVar(&rf.APManagedApply, "ap-managed-apply", false, "with -ap-managed: actually write to the lab-owned AP")
	fs.BoolVar(&rf.CXManaged, "cx-managed", false, "UniFi-managed switch: port names, PoE and test VLANs set in the controller are written to the real CX (needs -live-aoscx sources and -"+ackWriteAccess+"); dry run unless -cx-managed-apply")
	fs.BoolVar(&rf.CXManagedApply, "cx-managed-apply", false, "with -cx-managed: actually write to the CX")
	fs.BoolVar(&rf.AckWrite, ackWriteAccess, false, "confirm the maintainer approved writing (only needed with -ap-managed)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// From here on the run is recorded: its log is kept, and however it ends
	// (an error, a panic in any goroutine, a kill) a report is left in the
	// state directory (crash.go).
	cr, err := startCrashReporting(rf.StateDir, rf.Config)
	if errors.Is(err, errStateDirInUse) {
		return err
	}
	if err != nil {
		log.Printf("crash reports and the service's own log file are off or incomplete (the state directory %s): %v", rf.StateDir, err)
	}
	var out io.Writer = os.Stdout
	if cr != nil && cr.tee != nil {
		prev := log.Writer()
		log.SetOutput(io.MultiWriter(prev, cr.tee))
		defer log.SetOutput(prev)
		out = io.MultiWriter(os.Stdout, cr.tee)
	}
	log.Printf("controller-sidecar %s (%s %s) starting", version, goVersion(), platform())
	cr.announce()
	err = cr.backoff(ctx)
	if err == nil {
		err = runService(ctx, rf, cr, out)
	}
	cr.finish(err, ctx.Err() != nil)
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return nil // asked to stop while waiting or starting
	}
	return err
}

func runService(ctx context.Context, rf runFlags, cr *crashReporter, out io.Writer) error {
	var err error
	if rf.Config, err = resolveRunConfig(ctx, rf.Config, rf.StateDir, discovery(), os.Getenv); err != nil {
		return err
	}
	cfg, err := config.Load(rf.Config)
	if err != nil {
		return err
	}
	cr.configure(rf.Config, cfg)
	applyServiceConfig(cfg, &rf)
	if rf.MappingDir == "" || !dirExists(rf.MappingDir) {
		// No mapping directory on disk: use the copy built into the binary.
		dir := filepath.Join(rf.StateDir, "mapping")
		if err := os.MkdirAll(rf.StateDir, 0o700); err != nil {
			return err
		}
		if err := mapping.Extract(dir); err != nil {
			return err
		}
		rf.MappingDir = dir
	}
	o, err := runOptsFromConfig(cfg, rf)
	if err != nil {
		return err
	}
	return runLab(ctx, o, out)
}

// applyServiceConfig fills run flags from the config's service section; a flag
// the operator gave explicitly wins.
func applyServiceConfig(cfg *config.Config, rf *runFlags) {
	sv := cfg.Service
	if rf.DeviceIP == "" {
		rf.DeviceIP = sv.DeviceIP
	}
	if rf.APIP == "" {
		rf.APIP = sv.APIP
	}
	rf.AckIsolated = rf.AckIsolated || sv.AckIsolatedController || cfg.Production()
	rf.AckUnadopted = rf.AckUnadopted || sv.AckUnadoptedModelCode
	rf.AckReadOnly = rf.AckReadOnly || sv.AckReadOnlyAccess
	rf.AckWrite = rf.AckWrite || sv.AckWriteAccess
	rf.CXManaged = rf.CXManaged || sv.ManagedCX
	rf.APManaged = rf.APManaged || sv.ManagedAP
	rf.CXManagedApply = rf.CXManagedApply || (sv.ManagedCX && sv.ManagedApply)
	rf.APManagedApply = rf.APManagedApply || (sv.ManagedAP && sv.ManagedApply)
}

// envMetricsAddr sets the health and metrics address without a flag, for a
// container (whose command is fixed) and so that `healthcheck`, `doctor` and
// `bundle` run in the same environment find the service they belong to.
const envMetricsAddr = "SIDECAR_METRICS_ADDR"

func defaultMetricsAddr() string {
	if a := strings.TrimSpace(os.Getenv(envMetricsAddr)); a != "" {
		return a
	}
	return "127.0.0.1:9109"
}

func dirExists(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }

func defaultStateDir() string {
	if d := os.Getenv("STATE_DIRECTORY"); d != "" { // set by systemd StateDirectory=
		return filepath.Clean(d)
	}
	return "/var/lib/controller-sidecar"
}

// runOptsFromConfig turns the config and the run flags into the harness options.
func runOptsFromConfig(cfg *config.Config, rf runFlags) (labOpts, error) {
	var o labOpts
	o.ConfigPath = rf.Config
	o.Production = cfg.Production()
	s := cfg.Sources
	// a registered access point connector other than Mist (docs/25)
	liveAP := ""
	for _, d := range s.Other {
		if d.Enabled && slices.Contains(connector.APTypes(), d.Type) {
			if liveAP != "" || (s.Mist.Enabled && s.Mist.APMAC != "") {
				return o, errors.New("more than one access point is configured. " + config.OneOfEach)
			}
			liveAP = d.Type
		}
	}
	// every enabled switch, of any type: a second one is refused, never left out silently
	var switches []string
	if s.AOSCX.Enabled {
		switches = append(switches, "aoscx")
	}
	if s.Mist.Enabled && s.Mist.SwitchMAC != "" {
		switches = append(switches, "mist-switch")
	}
	for _, d := range s.Other {
		if d.Enabled && slices.Contains(connector.SwitchTypes(), d.Type) {
			switches = append(switches, d.Type)
		}
	}
	if len(switches) > 1 {
		return o, fmt.Errorf("more than one switch is configured (%s). %s", strings.Join(switches, ", "), config.OneOfEach)
	}
	switch {
	case s.AOSCX.Enabled:
		o.LiveAOSCX = true
	case s.Mist.Enabled && s.Mist.SwitchMAC != "":
		o.LiveMistSwitch = true
	default:
		// a registered switch connector other than the built-in two (docs/25)
		for _, d := range s.Other {
			if d.Enabled && slices.Contains(connector.SwitchTypes(), d.Type) && o.LiveSwitch == "" {
				o.LiveSwitch = d.Type
			}
		}
		if o.LiveSwitch == "" {
			if (!s.Mist.Enabled || s.Mist.APMAC == "") && liveAP == "" {
				return o, errors.New("run needs a live source: a switch (sources.aoscx, sources.mist with switch_mac, or a sources.devices entry of a registered switch connector) or an access point (sources.mist with ap_mac, or a sources.devices entry of a registered access point connector), or both (use `lab` for fixture replay)")
			}
			o.NoSwitch = true // an access point on its own
			if rf.CXManaged {
				return o, errors.New("managed_cx is set but no switch is configured")
			}
		}
	}
	if s.Mist.Enabled && s.Mist.APMAC != "" {
		o.WithAP, o.LiveMist = true, true
		if rf.APIP == "" {
			return o, errors.New("-ap-ip is required: the AP is configured (sources.mist.ap_mac)")
		}
		o.APIP = rf.APIP
	}
	if liveAP != "" {
		o.WithAP, o.LiveAP = true, liveAP
		if rf.APIP == "" {
			return o, fmt.Errorf("-ap-ip is required: an access point is configured (sources.devices, type %s)", liveAP)
		}
		o.APIP = rf.APIP
		if rf.APManaged {
			return o, fmt.Errorf("managed_ap is set, but writes to a %s access point are not available: only the Mist AP can be managed", liveAP)
		}
	}
	if rf.DeviceIP == "" && !o.NoSwitch {
		return o, errors.New("-device-ip is required")
	}
	o.IP = rf.DeviceIP
	if !config.IsAuto(cfg.Personas.Switch.UnifiModel) && !o.NoSwitch {
		file, ok := mapFileForPersona[cfg.Personas.Switch.UnifiModel]
		if !ok {
			return o, fmt.Errorf("no port manifest for persona %q", cfg.Personas.Switch.UnifiModel)
		}
		o.MapPath = filepath.Join(rf.MappingDir, file)
		if _, err := os.Stat(o.MapPath); err != nil {
			return o, fmt.Errorf("port manifest: %w", err)
		}
	}
	if err := os.MkdirAll(rf.StateDir, 0o700); err != nil {
		return o, err
	}
	st, serr := os.Stat(rf.StateDir)
	if serr != nil {
		return o, serr
	}
	if st.Mode().Perm()&0o077 != 0 {
		// A directory we own that is too open (an image build that ignored COPY --chmod,
		// lab tester F, 2026-12-08) is tightened, never trusted as it is. One we do not own is refused.
		if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) == os.Geteuid() {
			if err := os.Chmod(rf.StateDir, 0o700); err != nil {
				return o, fmt.Errorf("state directory %s is accessible to others and could not be tightened: %v", rf.StateDir, err)
			}
			log.Printf("state directory %s was mode %o; set to 0700", rf.StateDir, st.Mode().Perm())
		} else {
			return o, fmt.Errorf("state directory %s must be accessible only to its owner (chmod 700)", rf.StateDir)
		}
	}
	seed, err := ensureSeed(filepath.Join(rf.StateDir, "identity.seed"))
	if err != nil {
		return o, err
	}
	o.SeedFile = seed
	o.StateDir = filepath.Join(rf.StateDir, "adoption")
	if rf.CaptureDir != "" {
		if cfg.Production() {
			return o, errors.New("-capture-dir is for a test controller (mode lab): it is refused in production mode")
		}
		o.CaptureDir = rf.CaptureDir
	}
	if rf.Metrics != "off" {
		o.MetricsAddr = rf.Metrics
	}
	o.AckIsolated, o.AckUnadopted, o.AckReadOnly = rf.AckIsolated, rf.AckUnadopted, rf.AckReadOnly
	o.AckDeviceIdentity = rf.AckDeviceIdentity
	o.AckHypervisorPersona = rf.AckHypervisorPersona
	o.APManaged, o.APManagedApply, o.AckWrite = rf.APManaged, rf.APManagedApply, rf.AckWrite
	if rf.CXManaged {
		o.CXWrites, o.CXVLANs, o.CXLinks, o.CXWritesApply = true, true, true, rf.CXManagedApply
		o.IntentRules = filepath.Join(rf.MappingDir, "controller-intents.yaml")
		o.IntentJournal = filepath.Join(rf.StateDir, "intent-journal.json")
		o.IntentAudit = filepath.Join(rf.StateDir, "cx-managed-audit.jsonl")
	}
	o.APAudit, o.APBackup = filepath.Join(rf.StateDir, "ap-managed-audit.jsonl"), filepath.Join(rf.StateDir, "ap-managed-backup")
	// The controller keeps switch_caps (and so offers port edits) only when the
	// inform carries BOTH the OOB-port capability bit and a udapi_version
	// (lab tester, 2026-12-06, controller 10.6.109). Service mode sends both.
	o.ExpSwitchFeatureCaps, o.ExpUDAPIVersion = 536870912, "2.0.0"
	o.Interval = 10 * time.Second // the lab default inform interval
	o.MaxAge = time.Minute
	return o, nil
}

// ensureSeed creates the identity seed once (0600) and returns its path.
func ensureSeed(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil && len(b) >= 16 {
		return path, nil
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("identity seed %s exists but is unusable: delete it only if you accept new virtual MACs (the controller will see new devices)", path)
		}
		return "", err
	}
	defer f.Close()
	_, err = io.WriteString(f, hex.EncodeToString(buf)+"\n")
	return path, err
}
