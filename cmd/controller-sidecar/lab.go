package main

// lab: run ONE synthetic switch persona against an isolated test controller,
// reporting port state replayed from a synthetic fixture. This is the M0/M1
// harness (docs/07). It contacts no CX and no Mist, and it informs only the
// controller named in the config.

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/alexpitcher/controller-sidecar/internal/catalog"
	"github.com/alexpitcher/controller-sidecar/internal/netpath"
	"io"
	"log"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/apintent"
	"github.com/alexpitcher/controller-sidecar/internal/bridge"
	"github.com/alexpitcher/controller-sidecar/internal/capture"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/intent"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/obs"
	"github.com/alexpitcher/controller-sidecar/internal/poller"
	"github.com/alexpitcher/controller-sidecar/internal/render"
	"github.com/alexpitcher/controller-sidecar/internal/secret"
	"github.com/alexpitcher/controller-sidecar/internal/statestore"
	"github.com/alexpitcher/controller-sidecar/internal/unifi"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

type labOpts struct {
	ConfigPath, FixturePath, MapPath string
	ClientsFixture                   string // synthetic MAC table and LLDP neighbours (fixture replay only)
	IP, MAC, SeedFile                string
	AckUnadopted, AckIsolated        bool
	AckDeviceIdentity                bool
	AckHypervisorPersona             bool
	Production                       bool // controller.home_production_ack: the maintainer's home controller, write scope only
	LiveAOSCX, AckReadOnly           bool
	// LiveSwitch names a registered switch connector other than the built-in
	// aoscx / mist-switch (docs/25): the switch is read through the registry from
	// the sources.devices entry of that type. Read-only: no writes.
	LiveSwitch          string
	LiveMistSwitch      bool
	AckPublicController bool
	mistOverride        *mistSource   // tests only: a loopback client in place of the real one
	pollInterval        time.Duration // tests only; production uses polling.*_seconds

	// AP half (optional): one synthetic E7 reporting a Mist AP.
	WithAP, LiveMist, NoVAP bool
	// LiveAP names a registered access point connector other than Mist
	// ("aruba-instant", "aruba-aos8"); its sources.devices entry is the AP read.
	LiveAP                      string
	ctx                         context.Context // set by runLab: lets start-up waits end on a stop signal
	NoSwitch                    bool            // access point only: no switch persona is shown (set by `run` when no switch source is configured)
	APIP, APMAC, MistFixtureDir string
	StateDir                    string
	CaptureDir, ReportPath      string
	CaptureFullReplies          bool
	NoCXClients                 bool // opt out of reporting the CX's MAC table and LLDP neighbours (on by default with -live-aoscx)
	ExpSwitchFeatureCaps        int
	ExpUDAPIVersion             string
	CXVLANs, CXLinks            bool // with -cx-writes: managed test VLANs from system_cfg (lab_vlan_intent.go)
	CXWrites, CXWritesApply     bool // controller port settings to CX writes (lab_intent.go)
	AckWrite                    bool
	IntentJournal, IntentAudit  string
	APManaged, APManagedApply   bool // UniFi-managed lab-owned AP (lab_ap_intent.go)
	APAudit, APBackup           string
	IntentRules                 string
	MetricsAddr                 string
	MetricsNonLoopback          bool
	Interval, Duration, MaxAge  time.Duration
}

func parseLabFlags(args []string, out io.Writer) (labOpts, error) {
	var o labOpts
	fs := flag.NewFlagSet("lab", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&o.ConfigPath, "config", "", "config file (mode must be \"lab\")")
	fs.StringVar(&o.ClientsFixture, "clients-fixture", "", "SYNTHETIC client tables to replay with -fixture: a JSON file {\"macs\":[{port,mac,vlan,static}],\"neighbors\":[{port,chassis_id,port_id,name,...}]}; lets a lab controller be tested for mac_table/lldp_table acceptance with no real client identifiers")
	fs.StringVar(&o.FixturePath, "fixture", "", "synthetic AOS-CX fixture to replay (not used with -live-aoscx)")
	fs.StringVar(&o.MapPath, "map", "", "port-translation manifest for the configured switch persona")
	fs.StringVar(&o.IP, "device-ip", "", "IPv4 address the synthetic device reports as its own")
	fs.StringVar(&o.MAC, "mac", "", "virtual MAC (locally administered unicast)")
	fs.StringVar(&o.SeedFile, "seed-file", "", "file holding an identity seed; derives a stable virtual MAC (alternative to -mac)")
	fs.BoolVar(&o.AckUnadopted, "ack-unadopted-model-code", false, "no longer needed (kept so existing scripts and configs still run): a model code the controller database lists is allowed, with a warning, until the project has adopted it")
	fs.BoolVar(&o.AckHypervisorPersona, ackHypervisorPersona, false, "mode production only: allow personas.hypervisors, an experiment (docs/36); for a test the maintainer approved")
	fs.BoolVar(&o.AckDeviceIdentity, ackDeviceIdentity, false, "mode production only: allow personas.<role>.identity: device, an experiment (docs/34); for a test the maintainer approved")
	fs.BoolVar(&o.AckIsolated, "ack-isolated-controller", false, "confirm the controller is an ISOLATED test controller, not the production UDM SE")
	fs.BoolVar(&o.AckPublicController, "ack-public-controller", false, "allow a controller address outside private/loopback ranges (an isolated lab controller normally is not on a public address)")
	fs.BoolVar(&o.LiveAOSCX, "live-aoscx", false, "report REAL state read from the configured AOS-CX instead of replaying the fixture")
	fs.StringVar(&o.LiveSwitch, "live-switch", "", "report REAL state read through another registered switch connector (the sources.devices entry of that type); read-only")
	fs.BoolVar(&o.AckReadOnly, ackReadOnlyAccess, false, "with -live-aoscx: confirm the maintainer approved this exact read-only test")
	fs.BoolVar(&o.WithAP, "with-ap", false, "also run one synthetic E7 reporting a Mist AP")
	fs.StringVar(&o.LiveAP, "live-ap", "", "with -with-ap: report REAL state read through a registered access point connector (the sources.devices entry of that type); read-only")
	fs.StringVar(&o.APIP, "ap-ip", "", "with -with-ap: IPv4 address the synthetic AP reports as its own; with telemetry.ap_address_from_source only until Mist reports the AP's address, and when it reports none")
	fs.StringVar(&o.APMAC, "ap-mac", "", "with -with-ap: virtual MAC for the AP (or derive it from -seed-file)")
	fs.StringVar(&o.MistFixtureDir, "mist-fixture", "", "with -with-ap: directory of Mist example payloads to replay (testdata/mist)")
	fs.BoolVar(&o.LiveMistSwitch, "live-mist-switch", false, "report the switch's REAL port state as Mist sees it (read-only; needs sources.mist.switch_mac and -ack-read-only-access); alternative to -live-aoscx that needs no switch credentials")
	fs.BoolVar(&o.LiveMist, "live-mist", false, "with -with-ap: report REAL state read from the configured Mist site (needs -ack-read-only-access)")
	fs.BoolVar(&o.NoVAP, "no-vap", false, "with -with-ap: do not report VAPs/stations (use if the controller objects to them)")
	fs.StringVar(&o.StateDir, "state-dir", "", "persist adoption state here (0700 dir, 0600 files holding the adoption key; git-ignored) so a restart keeps the same adopted devices; default: none")
	fs.StringVar(&o.MetricsAddr, "metrics-addr", "", "serve /metrics and /healthz here (default: off); loopback only unless -metrics-allow-nonloopback")
	fs.BoolVar(&o.MetricsNonLoopback, "metrics-allow-nonloopback", false, "allow -metrics-addr on a non-loopback address (the endpoints are unauthenticated)")
	fs.StringVar(&o.CaptureDir, "capture-dir", "", "record a SANITIZED capture of every exchange with the controller here (0700 dir); run `capture-check` on it before sharing")
	fs.BoolVar(&o.CaptureFullReplies, "capture-full-replies", false, "keep controller replies WHOLE in the capture (credentials redacted, names pseudonymized) to document the controller command schema; isolated test controller only")
	fs.BoolVar(&o.NoCXClients, "no-cx-clients", false, "opt out of reporting the CX's MAC table and LLDP neighbours as the switch's mac_table and lldp_table (they are reported by default with -live-aoscx so the controller can attribute clients to ports; telemetry.client_insights: false does the same)")
	fs.IntVar(&o.ExpSwitchFeatureCaps, "exp-switch-feature-caps", 0, "EXPERIMENT (isolated lab only): report this switch_caps.feature_caps bitmap for the switch persona, e.g. 536870912 for UNIFI_SWITCH_CAP_OOB_PORT (docs/15); 0 = off")
	fs.StringVar(&o.ExpUDAPIVersion, "exp-udapi-version", "", "EXPERIMENT (isolated lab only): report this udapi_version for the switch persona (the controller stores switch_caps from an inform only with one); empty = off")
	fs.BoolVar(&o.CXWrites, "cx-writes", false, "act on the controller's port settings (setstate port_overrides) by writing allowlisted changes to the REAL CX; requires -live-aoscx and -ack-write-access; a dry run unless -cx-writes-apply")
	fs.BoolVar(&o.CXVLANs, "cx-vlans", false, "with -cx-writes: also act on the controller's VLAN and port membership lines (11.1.61 switch.vlan.*, switch.port.N.pvid), test VLAN range only; a dry run unless -cx-writes-apply")
	fs.BoolVar(&o.CXLinks, "cx-links", false, "with -cx-writes: also act on forced speed/duplex set in the controller (switch.port.N.autoneg/duplex/speed); a dry run unless -cx-writes-apply")
	fs.BoolVar(&o.CXWritesApply, "cx-writes-apply", false, "with -cx-writes: actually write (default is a dry run that logs what would change)")
	fs.BoolVar(&o.AckWrite, ackWriteAccess, false, "confirm the maintainer approved writing to the CX (AGENTS.md Write access)")
	fs.StringVar(&o.IntentRules, "intent-rules", "", "with -cx-writes: rules file (see mapping/controller-intents.example.yaml) mapping controller system_cfg lines to allowlisted CX writes; the keys come from docs/15, never guessed")
	fs.BoolVar(&o.APManaged, "ap-managed", false, "UniFi-managed mode for the lab-owned AP: apply the controller's AP config (radio channel, WLANs) to the real Mist AP; needs -with-ap -live-mist -ack-write-access and lab_owned.ap_mac in the config; a dry run unless -ap-managed-apply")
	fs.BoolVar(&o.APManagedApply, "ap-managed-apply", false, "with -ap-managed: actually write (default is a dry run that logs what would change)")
	fs.StringVar(&o.APAudit, "ap-audit", "ap-managed-audit.jsonl", "audit log for -ap-managed (0600)")
	fs.StringVar(&o.APBackup, "ap-backup-dir", "ap-managed-backup", "device backup directory for -ap-managed (0700)")
	fs.StringVar(&o.IntentJournal, "intent-journal", "intent-journal.json", "baseline journal for -cx-writes (0600)")
	fs.StringVar(&o.IntentAudit, "intent-audit", "cx-write-audit.jsonl", "audit log for -cx-writes (0600)")
	fs.StringVar(&o.ReportPath, "report", "", "write the machine-readable run report (roles, states, durations, reply counts; no identifiers) to this file")
	fs.DurationVar(&o.Interval, "inform-interval", 10*time.Second, "inform interval")
	fs.DurationVar(&o.Duration, "duration", 0, "stop after this long (0 = until interrupted)")
	fs.DurationVar(&o.MaxAge, "max-age", time.Minute, "snapshot age after which port state degrades to unknown")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	return o, nil
}

// labPlan is everything validated before anything touches the network.
type labPlan struct {
	cfg      *config.Config
	noSwitch bool // access point only: the switch fields below are unset
	persona  unifi.Persona
	modelID  string
	mac      string
	pm       *render.PortMap
	layout   []model.PortSpec            // the switch's ports: derived from the device, or the 24SR10 default for a named persona
	snapshot func() model.SwitchSnapshot // fixture replay; nil when live
	session  *aoscx.Session              // live AOS-CX; nil when replaying
	reader   connector.SwitchReader      // a registered connector other than AOS-CX / Mist; read-only
	ap       *apPlan                     // nil unless -with-ap
	hv       []*hvPlan                   // personas.hypervisors: read-only personas below switch ports
	// mist is the shared read-only Mist client (switch source and/or live AP):
	// one client, so one request budget.
	mist       *mistSource
	mistSwitch bool   // the switch is read through Mist
	switchMAC  string // the real switch Mist knows (sources.mist.switch_mac)
}

func planLab(o labOpts) (*labPlan, error) {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	sources := 0
	for _, on := range []bool{o.FixturePath != "", o.LiveAOSCX, o.LiveMistSwitch, o.LiveSwitch != ""} {
		if on {
			sources++
		}
	}
	if o.NoSwitch {
		if sources > 0 || o.CXWrites || !o.WithAP || o.ConfigPath == "" {
			bad("an access point on its own needs -config and the AP, and no switch source or switch writes")
		}
	} else if o.ConfigPath == "" || o.IP == "" || sources == 0 {
		bad("-config, -map, -device-ip and one switch source (-fixture, -live-aoscx, -live-mist-switch or -live-switch) are required")
	}
	if sources > 1 {
		bad("-fixture, -live-aoscx, -live-mist-switch and -live-switch are mutually exclusive")
	}
	if o.LiveAOSCX || o.LiveMistSwitch || o.LiveSwitch != "" {
		if err := needAck(o.AckReadOnly); err != nil {
			errs = append(errs, err)
		}
	}
	if o.CXWrites {
		if !o.LiveAOSCX && !(o.LiveSwitch != "" && connector.HasSwitchWriters(o.LiveSwitch)) {
			bad("-cx-writes needs -live-aoscx, or -live-switch of a type that has writers (%v): writes only make sense against the switch whose state is being shown", connector.WriterTypesHint())
		}
		if !o.AckWrite {
			bad("refusing -cx-writes without -%s", ackWriteAccess)
		}
	}
	if o.ClientsFixture != "" && o.FixturePath == "" {
		bad("-clients-fixture is for fixture replay: use it with -fixture")
	}
	if o.APManaged {
		if !o.WithAP || !o.LiveMist {
			bad("-ap-managed needs -with-ap and -live-mist: managed mode writes to the AP whose state is being shown, and only the Mist AP has writers wired into the service")
		}
		if !o.AckWrite {
			bad("refusing -ap-managed without -%s", ackWriteAccess)
		}
	}
	if o.APManagedApply && !o.APManaged {
		bad("-ap-managed-apply needs -ap-managed")
	}
	if o.CXLinks && !o.CXWrites {
		bad("-cx-links needs -cx-writes")
	}
	if o.CXVLANs && !o.CXWrites {
		bad("-cx-vlans needs -cx-writes")
	}
	if o.CXWritesApply && !o.CXWrites {
		bad("-cx-writes-apply needs -cx-writes")
	}
	if !o.AckIsolated && !o.Production {
		bad("refusing to run without -ack-isolated-controller: confirm the controller is an isolated test controller, never the production UDM SE (AGENTS.md)")
	}
	if (o.MAC == "") == (o.SeedFile == "") {
		bad("give exactly one of -mac or -seed-file")
	}
	if o.MetricsAddr != "" {
		if err := obs.ValidateAddr(o.MetricsAddr, o.MetricsNonLoopback); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	cfg, err := config.Load(o.ConfigPath)
	if err != nil {
		return nil, err
	}
	if cfg.Mode != "lab" && cfg.Mode != "production" {
		return nil, fmt.Errorf("config mode is %q: runs require mode: lab or production", cfg.Mode)
	}
	sessionLedgerDir = o.StateDir
	if o.NoSwitch {
		return (&labPlan{cfg: cfg, noSwitch: true}).withAP(o, cfg, "")
	}
	var (
		autoPM      *render.PortMap
		autoPersona unifi.Persona
		autoLayout  []model.PortSpec
		earlySess   *aoscx.Session
	)
	var connReader connector.SwitchReader
	switch {
	case o.LiveSwitch != "":
		if !config.IsAuto(cfg.Personas.Switch.UnifiModel) {
			return nil, errors.New("-live-switch chooses the persona from the hardware: leave personas.switch.unifi_model unset (or \"auto\")")
		}
		if autoPersona, autoPM, autoLayout, connReader, err = switchFromConnector(o, cfg); err != nil {
			return nil, err
		}
	case config.IsAuto(cfg.Personas.Switch.UnifiModel):
		if autoPersona, autoPM, autoLayout, earlySess, err = autoSwitch(o, cfg); err != nil {
			return nil, err
		}
	}
	persona, ok := unifi.Personas[cfg.Personas.Switch.UnifiModel]
	if config.IsAuto(cfg.Personas.Switch.UnifiModel) {
		persona, ok = autoPersona, true
	}
	if !ok {
		return nil, fmt.Errorf("no persona %q", cfg.Personas.Switch.UnifiModel)
	}
	modelID, err := persona.EmitModelCode(true) // a controller-database code is allowed; an unknown one still errors
	if err != nil {
		return nil, err
	}
	warnUnverifiedCode(persona)
	if _, known := emu.Profile(modelID); !known {
		return nil, fmt.Errorf("emulator has no profile for model %q", modelID)
	}
	if config.IsAuto(cfg.Personas.Switch.UnifiModel) {
		// What the real ports can do is what the controller must offer.
		sc := map[int]int{}
		bySpec := map[string]model.PortSpec{}
		for _, s := range autoLayout {
			bySpec[s.NativeID] = s
		}
		for _, e := range autoPM.Ports {
			if s, ok := bySpec[e.Native]; ok {
				if c := emu.SpeedCapsOf(s.SpeedsMbps); c != 0 {
					sc[e.Idx] = c
				}
			}
		}
		emu.OverrideSpeedCaps(modelID, sc)
		emu.StripPassive24(modelID)
		if earlySess != nil {
			pctx, pcancel := context.WithTimeout(context.Background(), 15*time.Second)
			if earlySess.PoEFourPair(pctx, autoLayout) {
				if cfg.Personas.Switch.PoECaps == 0 {
					cfg.Personas.Switch.PoECaps = 35 // 802.3af + at + bt type 3: PoE++, as the PSE is 4-pair
				}
				log.Printf("PoE: the switch's PSE is 4-pair (802.3bt): ports report PoE++ (poe_caps 35)")
			}
			pcancel()
		}
	}
	emu.OverridePoECaps(modelID, cfg.Personas.Switch.PoECaps)
	for _, po := range cfg.Personas.Switch.PortOverrides {
		emu.OverridePorts(modelID, po.From, po.To, po.Media, po.SpeedCaps)
	}

	devMAC, device := cfg.SwitchDeviceMAC()
	mac, err := personaMAC("switch", "-mac", o.MAC, o.SeedFile, devMAC, device, cfg.Production(), o.AckDeviceIdentity)
	if err != nil {
		return nil, err
	}

	pm := autoPM
	if pm == nil {
		if o.MapPath == "" {
			return nil, errors.New("-map is required when a persona is named; leave unifi_model unset to choose it from the hardware")
		}
		if pm, err = render.LoadPortMap(o.MapPath); err != nil {
			return nil, err
		}
	}
	if pm.Persona != persona.Name {
		return nil, fmt.Errorf("port map is for persona %q but config selects %q", pm.Persona, persona.Name)
	}
	if up := cfg.Personas.Switch.UplinkPorts; len(up) > 0 {
		if err := pm.SetUplinks(up); err != nil {
			return nil, err
		}
	}

	plan := &labPlan{cfg: cfg, persona: persona, modelID: modelID, mac: mac, pm: pm, layout: autoLayout, session: earlySess, reader: connReader}
	if plan.layout == nil {
		plan.layout = aoscx.Layout24SR10()
	}
	if o.LiveMistSwitch { // the AP half builds its own client unless this one exists (then they share one budget)
		if plan.mist = o.mistOverride; plan.mist == nil {
			if plan.mist, err = newMistClient(cfg); err != nil {
				return nil, err
			}
		}
	}
	if o.LiveMistSwitch {
		sm, ok := model.NormalizeMAC(cfg.Sources.Mist.SwitchMAC)
		if !ok {
			return nil, errors.New("sources.mist.switch_mac must be set for -live-mist-switch")
		}
		plan.mistSwitch, plan.switchMAC = true, sm
		return plan.withAP(o, cfg, mac)
	}
	return plan.withAP(o, cfg, mac)
}

// withAP adds the optional AP half and the CX session, then returns the plan.
func (plan *labPlan) withAP(o labOpts, cfg *config.Config, mac string) (*labPlan, error) {
	var err error
	if o.WithAP {
		nm, _ := model.NormalizeMAC(mac)
		if plan.ap, err = planAP(o, cfg, nm, plan.mist); err != nil {
			return nil, err
		}
		if real, ok := model.NormalizeMAC(cfg.Sources.Mist.APMAC); ok && cfg.Telemetry.JoinAP() && plan.pm != nil {
			// With identity: device the AP persona's MAC is the real one: nothing to rewrite.
			if virt, ok := model.NormalizeMAC(plan.ap.mac); ok && virt != real {
				plan.pm.MACAlias = map[string]string{real: virt}
			}
		}
	} else if o.APIP != "" || o.APMAC != "" || o.MistFixtureDir != "" || o.LiveMist || o.LiveAP != "" || o.NoVAP {
		return nil, errors.New("AP flags given without -with-ap")
	}
	taken := map[string]string{}
	if n, ok := model.NormalizeMAC(mac); ok {
		taken[n] = "switch"
	}
	if plan.ap != nil {
		if n, ok := model.NormalizeMAC(plan.ap.mac); ok {
			taken[n] = "access point"
		}
	}
	if err := allowHypervisors(cfg, o.AckHypervisorPersona); err != nil {
		return nil, err
	}
	if plan.hv, err = planHypervisors(cfg, o.SeedFile, plan.pm, taken); err != nil {
		return nil, err
	}
	if o.LiveAOSCX {
		if plan.session == nil {
			sess, err := newAOSCXSession(cfg)
			if err != nil {
				return nil, err
			}
			plan.session = sess
		}
		return plan, nil
	}
	if plan.mistSwitch || plan.reader != nil || plan.noSwitch {
		return plan, nil
	}
	b, err := os.ReadFile(o.FixturePath)
	if err != nil {
		return nil, err
	}
	var raw aoscx.RawObservation
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("fixture: %w", err)
	}
	// Fixture replay: the observation is stamped "now" on every call, because a
	// static file has no real age. This is synthetic by construction and the
	// startup banner says so.
	var clients struct {
		MACs       []model.MACEntry  `json:"macs"`
		Neighbors  []model.Neighbor  `json:"neighbors"`
		Aggregates []model.Aggregate `json:"aggregates"` // optional: link aggregation groups, their members and learned MACs
	}
	if o.ClientsFixture != "" {
		cb, err := os.ReadFile(o.ClientsFixture)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(cb, &clients); err != nil {
			return nil, fmt.Errorf("clients fixture: %w", err)
		}
	}
	plan.snapshot = func() model.SwitchSnapshot {
		snap := aoscx.Normalize(raw, plan.layout, "fixture-replay:"+o.FixturePath, "synthetic fixture replayed as live", time.Now()).Snapshot
		if o.ClientsFixture != "" {
			snap.MACs, snap.MACsKnown, snap.Neighbors, snap.NeighborsKnown = clients.MACs, true, clients.Neighbors, true
			snap.Aggregates, snap.AggregateMACsKnown = clients.Aggregates, true
		}
		return snap
	}
	return plan, nil
}

// effectiveMaxAge is how old a snapshot may be before state degrades to
// unknown. It can never be shorter than three poll intervals: a limit under
// one interval would flap to "unknown" between healthy polls.
func effectiveMaxAge(configured, interval time.Duration) time.Duration {
	if m := 3 * interval; m > configured {
		return m
	}
	return configured
}

func runLab(ctx context.Context, o labOpts, out io.Writer) error {
	o.ctx = ctx
	plan, err := planLab(o)
	if err != nil {
		return err
	}
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	informURL, err := emu.ResolveInformURL(rctx, plan.cfg.Controller.InformURL)
	cancel()
	if err != nil {
		return err
	}

	if plan.cfg.Production() {
		if err := checkProduction(informURL, plan.cfg.Controller.ProductionHosts); err != nil {
			return err
		}
		fmt.Fprintf(out, "  *** PRODUCTION MODE: informing the maintainer's real controller (approved in config). Writes stay inside the write scope: switch ports 2-24 (never uplinks, cages or the port facing this host), any VLAN except VLAN 1 and the management VLANs, Wi-Fi networks created here and hpen-test-*, the AP's radios; settings that existed before start are never overwritten. Stop the service (systemctl stop controller-sidecar, or docker compose stop controller-sidecar) ***\n")
		log.Printf("PRODUCTION MODE active; scope=home; controller=%s", informURL)
	} else if err := checkControllerBoundary(informURL, plan.cfg.Controller.ProductionHosts, o.AckPublicController); err != nil {
		return err
	}

	opts := []emu.Option{emu.WithInformInterval(o.Interval)}
	if o.StateDir != "" {
		store, err := statestore.NewFileStore(o.StateDir)
		if err != nil {
			return err
		}
		opts = append(opts, emu.WithStateStore(store))
	}
	var iw *intentWorker
	if o.CXWrites {
		var (
			sc      connector.Scope
			isLab   bool
			uplinks *aoscx.UplinkSet
			wr      *writeguard.Writer
		)
		if o.LiveSwitch != "" {
			// a registered vendor: its connector supplies transport and scope, the guard
			// supplies the policy
			_, settings, err := registeredSwitchSettings(plan.cfg, o.LiveSwitch)
			if err != nil {
				return err
			}
			// the configured uplinks go to the connector so its own scope can deny them
			if _, set := settings["uplink_ports"]; !set && len(plan.cfg.Personas.Switch.UplinkPorts) > 0 {
				settings["uplink_ports"] = strings.Join(plan.cfg.Personas.Switch.UplinkPorts, ",")
			}
			sw, err := connector.NewSwitchWriters(ctx, o.LiveSwitch, settings)
			if err != nil {
				return err
			}
			defer func() {
				if sw.Close != nil {
					c, cc := context.WithTimeout(context.Background(), 5*time.Second)
					defer cc()
					sw.Close(c)
				}
			}()
			// a capability the connector lacks is unavailable, never handed to
			// another vendor's transport
			if err := missingWriter(o, sw); err != nil {
				return err
			}
			sc = sw.Scope
			wr = &writeguard.Writer{V: sw.Port, LV: sw.Link, VV: sw.VLAN, Policy: writeguard.LabPolicy(sc), Audit: o.IntentAudit}
			log.Printf("write scope: from the %s connector (the policy is the guard's)", o.LiveSwitch)
		} else {
			var err error
			sc, isLab, uplinks, err = resolveCXScope(ctx, plan)
			if err != nil {
				return err
			}
			ws, err := newAOSCXSessionScoped(plan.cfg, true, &sc)
			if err != nil {
				return err
			}
			defer func() {
				c, cc := context.WithTimeout(context.Background(), 5*time.Second)
				defer cc()
				ws.Close(c)
			}()
			policy := cxPolicyFor(sc, isLab)
			if isLab {
				log.Printf("write scope: LAB-OWNED switch (serial matched the pin): any front-panel port except the configured uplinks, any VLAN except VLAN 1 and the management VLAN(s)")
			}
			wr = cxGuard(ws, policy, o.IntentAudit)
		}
		iw = newIntentWorker(plan.pm, wr, o.CXWritesApply, o.IntentJournal)
		iw.device = plan.mac
		if uplinks != nil && (isLab || plan.cfg.Production()) {
			iw.gate = uplinks.Learned
		}
		if isLab {
			iw.uplinkWritable = sc.PortOK
		}
		if o.CXVLANs {
			iw.vlan = newVLANHandler(wr, plan.pm, o.CXWritesApply, func(f string, a ...any) { log.Printf(f, a...) })
			if plan.cfg.Production() {
				iw.vlan.member = func(v int) bool { return sc.Member[v] }
				iw.vlan.inRange = sc.PortVLANOK // real VLANs on ports, except VLAN 1; the management VLAN is allowed on ports but never created or deleted
			}
			if isLab {
				iw.vlan.inRange, iw.vlan.reconcile, iw.vlan.uplinkWritable = sc.VLANOK, true, sc.PortOK
			}
			if o.LiveSwitch != "" {
				// a registered connector's scope may be narrower than the test range:
				// a VLAN outside it is ignored when read, never asked for
				iw.vlan.inRange = sc.VLANOK
			}
			if o.StateDir != "" {
				iw.vlan.path = filepath.Join(o.StateDir, "vlan-managed-state.json")
				iw.vlan.load()
			}
		}
		if o.CXLinks {
			iw.link = newLinkHandler(wr, plan.pm, o.CXWritesApply, func(f string, a ...any) { log.Printf(f, a...) })
			if isLab {
				iw.link.uplinkWritable = sc.PortOK
			}
			if o.StateDir != "" {
				iw.link.path = filepath.Join(o.StateDir, "link-managed-state.json")
				iw.link.load()
			}
		}
		if o.IntentRules != "" {
			rules, err := intent.LoadRules(o.IntentRules)
			if err != nil {
				return err
			}
			iw.rules = rules
			if o.StateDir != "" {
				iw.cfgPath = filepath.Join(o.StateDir, "cfg-managed-state.json")
			}
		}
	}
	var aw *apWorker
	if o.APManaged {
		if err := labOwnedAPCheck(plan.cfg); err != nil {
			return err
		}
		for name, v := range map[string]int{"low": plan.cfg.LabOwned.PowerDBm.Low, "medium": plan.cfg.LabOwned.PowerDBm.Medium, "high": plan.cfg.LabOwned.PowerDBm.High} {
			if v < 0 || v > 25 {
				return fmt.Errorf("lab_owned.power_dbm.%s must be 0..25 dBm", name)
			}
			if v > 0 {
				apintent.PowerLevels[name] = v
			}
		}
		mp, err := newMistAP(ctx, plan.cfg, o.APAudit, o.APBackup)
		if err != nil {
			return err
		}
		statePath := ""
		if o.StateDir != "" {
			// Keyed by the persona model: a different persona has different radios and
			// defaults, so state saved under another one must not be diffed against (E11).
			statePath = filepath.Join(o.StateDir, "ap-managed-state.json")
			if plan.ap != nil && plan.ap.modelID != "" && plan.ap.modelID != "UAPA697" {
				statePath = filepath.Join(o.StateDir, "ap-managed-state-"+plan.ap.modelID+".json")
			}
		}
		aw = newAPWorker(mp, o.APManagedApply, statePath, func(f string, a ...any) { log.Printf(f, a...) })
		aw.device = plan.ap.mac
		if plan.cfg.Production() {
			handed := map[string]bool{}
			for _, n := range plan.cfg.Personas.AP.TakeoverSSIDs {
				handed[n] = true
			}
			aw.ensureOK = func(ssid string) bool { return strings.HasPrefix(ssid, writeguard.TestSSIDPrefix) || handed[ssid] }
			aw.deleteRemoved = true
			aw.keepAtStart = func(ssid string) bool { return handed[ssid] }
			if plan.cfg.Controller.APIURL != "" {
				if ctl, err := newControllerClient(plan.cfg); err == nil {
					aw.blockedSource = ctl.BlockedClientMACs
				} else {
					log.Printf("ap managed mode: blocked-client startup sync disabled (controller API: %v)", err)
				}
			}
		}
		aw.reconcile = plan.cfg.LabOwned.APReconcileBaseline
	}
	if iw != nil || aw != nil {
		apMAC := ""
		if plan.ap != nil {
			apMAC, _ = model.NormalizeMAC(plan.ap.mac)
		}
		opts = append(opts, emu.WithSetstateSink(&muxSink{sw: iw, ap: aw, apMAC: apMAC, passive: passiveMACs(plan.hv)}))
	}
	var capRec *capture.Recorder
	roles := map[string]string{}
	if o.CaptureDir != "" {
		san, err := capture.NewSanitizer()
		if err != nil {
			return err
		}
		if m, ok := model.NormalizeMAC(plan.mac); ok {
			roles[m] = "switch"
		}
		if plan.ap != nil {
			if m, ok := model.NormalizeMAC(plan.ap.mac); ok {
				roles[m] = "ap"
			}
		}
		for _, hp := range plan.hv {
			if m, ok := model.NormalizeMAC(hp.mac); ok {
				roles[m] = hp.role
			}
		}
		if capRec, err = capture.NewRecorder(o.CaptureDir, san, roles); err != nil {
			return err
		}
		capRec.FullReplies = o.CaptureFullReplies
		defer capRec.Close()
		opts = append(opts, emu.WithRecorder(capRec))
	}
	e := emu.New(informURL, opts...)
	var swGate *bridge.AddressGate
	if !plan.noSwitch {
		if config.IsDocumentationIP(o.IP) && (o.LiveAOSCX || o.LiveMistSwitch || o.LiveSwitch != "") {
			log.Printf("warning: the switch persona reports an address reserved for documentation (service.device_ip / -device-ip), so UniFi shows an address the switch does not have")
		}
		_, swDevice := plan.cfg.SwitchDeviceMAC()
		swGate = newAddressGate(plan.cfg, e, "switch", plan.mac, o.IP, o.StateDir, swDevice || plan.cfg.Telemetry.UplinkChassisMAC)
		swSpec := emu.DeviceSpec{MAC: plan.mac, Model: plan.modelID, IP: startAddress(swGate, o.IP), Name: "controller-sidecar-switch", ResyncOnStart: plan.cfg.LabOwned.CXSerial != "" || plan.cfg.Production()}
		if o.ExpSwitchFeatureCaps != 0 {
			v := o.ExpSwitchFeatureCaps
			swSpec.SwitchFeatureCaps = &v
			fmt.Fprintf(out, "  EXPERIMENT: reporting switch_caps.feature_caps=%d for the switch persona (not verified against a real EAV)\n", v)
		}
		if o.ExpUDAPIVersion != "" {
			v := o.ExpUDAPIVersion
			swSpec.UDAPIVersion = &v
			fmt.Fprintf(out, "  EXPERIMENT: reporting udapi_version=%q for the switch persona (not verified against a real EAV)\n", v)
		}
		if err := e.Add(swSpec); err != nil {
			return err
		}
	}
	reg := &obs.Registry{}
	if !plan.noSwitch {
		registerDevice(reg, "switch", e, plan.mac)
		registerAddress(reg, "switch", func() (string, bool) { return o.IP, false }, swGate.Status)
	}
	if iw != nil {
		registerIntent(reg, iw)
		if iw.vlan != nil {
			registerVLANManaged(reg, iw.vlan)
		}
		if iw.link != nil {
			registerLinkManaged(reg, iw.link)
		}
	}
	if aw != nil {
		registerAPManaged(reg, aw)
	}
	snapshot := plan.snapshot
	swMaxAge := o.MaxAge
	if plan.session != nil {
		// Client insight is ON by default with a live switch (opt out with
		// -no-cx-clients or telemetry.client_insights: false).
		clientsOn := !o.NoCXClients && plan.cfg.Telemetry.Insights()
		if clientsOn {
			fmt.Fprintln(out, "  client insight ON: reporting the CX's MAC table and LLDP neighbours (real client MACs and neighbour names) to the controller; opt out with -no-cx-clients or telemetry.client_insights: false")
		}
		interval := time.Duration(plan.cfg.Polling.AOSCXSeconds) * time.Second
		if o.pollInterval > 0 {
			interval = o.pollInterval
		}
		swMaxAge = effectiveMaxAge(o.MaxAge, interval)
		reader := &aoscx.Reader{S: plan.session, Layout: plan.layout, Clients: clientsOn, Source: "aoscx-live"}
		var poll *poller.Poller[model.SwitchSnapshot]
		var stopPoll func()
		snapshot, poll, stopPoll = startSwitchPoll(ctx, reg, "aoscx", "aoscx-live", reader, interval, swMaxAge)
		registerSwitchView(reg, poll.Latest, plan.session, reader.LayoutWarnings)
		registerClientCounts(reg, poll.Latest)
		defer func() {
			stopPoll()
			c, cc := context.WithTimeout(context.Background(), 5*time.Second)
			defer cc()
			if err := plan.session.Close(c); err != nil {
				log.Printf("aoscx logout: %v", err)
			}
		}()
	}
	if plan.reader != nil {
		// the switch poll interval, unless the device's entry sets its own
		interval := time.Duration(plan.cfg.Sources.PollSeconds(o.LiveSwitch, plan.cfg.Polling.AOSCXSeconds)) * time.Second
		if o.pollInterval > 0 {
			interval = o.pollInterval
		}
		swMaxAge = effectiveMaxAge(o.MaxAge, interval)
		name := plan.reader.Vendor()
		var poll *poller.Poller[model.SwitchSnapshot]
		var stopPoll func()
		snapshot, poll, stopPoll = startSwitchPoll(ctx, reg, name, name+"-live", plan.reader, interval, swMaxAge)
		registerSwitchView(reg, poll.Latest, nil, nil)
		defer func() {
			stopPoll()
			c, cc := context.WithTimeout(context.Background(), 5*time.Second)
			defer cc()
			if err := plan.reader.Close(c); err != nil {
				log.Printf("%s logout: %v", name, err)
			}
		}()
	}
	if plan.mistSwitch {
		interval := time.Duration(plan.cfg.Polling.MistSeconds) * time.Second
		if o.pollInterval > 0 {
			interval = o.pollInterval
		}
		swMaxAge = effectiveMaxAge(o.MaxAge, interval)
		reader := mistSwitchReader(plan.mist, plan.switchMAC, plan.layout)
		var poll *poller.Poller[model.SwitchSnapshot]
		var stopPoll func()
		snapshot, poll, stopPoll = startSwitchPoll(ctx, reg, "mist-switch", "mist-switch-live", reader, interval, swMaxAge)
		registerSwitchView(reg, poll.Latest, nil, nil)
		defer stopPoll()
	}
	var peer *bridge.Peer
	if plan.ap != nil && !plan.noSwitch {
		sm, _ := model.NormalizeMAC(plan.mac)
		am, _ := model.NormalizeMAC(plan.ap.mac)
		peer = &bridge.Peer{SwitchMAC: sm, APMAC: am}
		plan.ap.peer = peer
	}
	if !plan.noSwitch {
		downlinks, err := attachHypervisors(e, reg, plan.hv, plan.mac, out)
		if err != nil {
			return err
		}
		tel := &bridge.Switch{
			Peer: peer, Downlinks: downlinks, MAC: plan.mac, IP: o.IP,
			Gate: swGate, IdentityDevice: swGate != nil && swIdentityDevice(plan.cfg),
			ChassisIface: plan.cfg.Telemetry.UplinkChassisMAC,
			Snapshot:     snapshot, Map: plan.pm, MaxAge: swMaxAge,
			OnStale: func(stale bool, age time.Duration) {
				log.Printf("telemetry stale=%v (snapshot age %s)", stale, age.Round(time.Second))
			},
		}
		if err := e.SetTelemetry(plan.mac, tel); err != nil {
			return err
		}
	}

	if plan.session != nil {
		if plan.cfg.Production() || o.CXWritesApply || o.CXWrites {
			fmt.Fprintf(out, "controller-sidecar: LIVE AOS-CX data reported through a virtual UniFi device; changes made in UniFi are written back to the switch inside the allowed scope (see the lines below).\n")
		} else {
			mistNote := " Mist is not contacted."
			if plan.ap != nil && plan.ap.client != nil {
				mistNote = ""
			}
			fmt.Fprintf(out, "controller-sidecar LAB: LIVE read-only AOS-CX data (only GET plus session login/logout) reported through a SYNTHETIC UniFi device.%s\n", mistNote)
		}
	} else if plan.noSwitch {
		fmt.Fprintf(out, "controller-sidecar: access point only; no switch is configured, so no switch device is shown and the AP reports no wired uplink.\n")
	} else if plan.reader != nil {
		fmt.Fprintf(out, "controller-sidecar LAB: LIVE read-only %s data reported through a SYNTHETIC UniFi device. Nothing is written to the switch.\n", plan.reader.Vendor())
	} else {
		fmt.Fprintf(out, "controller-sidecar LAB: SYNTHETIC device, fixture replay. No CX or Mist is contacted.\n")
	}
	var apLatest func() (model.APSnapshot, bool)
	if plan.ap != nil {
		ah, err := plan.ap.attach(ctx, e, plan.cfg, o)
		if err != nil {
			return err
		}
		defer ah.stop()
		apLatest = ah.latest
		registerDevice(reg, "ap", e, plan.ap.mac)
		registerAddress(reg, "ap", ah.address, ah.addressStatus)
		registerAPView(reg, ah.latest, ah.client)
		if ah.status != nil {
			srcName := "mist"
			if plan.ap.reader != nil {
				srcName = plan.ap.reader.Vendor()
			}
			registerSource(reg, srcName, ah.status, func() (time.Time, bool) {
				v, ok := ah.latest()
				return v.ObservedAt, ok
			}, o.MaxAge)
		}
		src := "official Mist example payloads replayed (SYNTHETIC)"
		if plan.ap.client != nil {
			src = "LIVE read-only Mist API (GET only)"
		}
		if plan.ap.reader != nil {
			src = "LIVE read-only " + plan.ap.reader.Vendor() + " (GET plus session login/logout); nothing is written to the access point"
		}
		fmt.Fprintf(out, "  AP persona %s -> inform model %s (status %s), source: %s\n", plan.ap.persona.Name, plan.ap.modelID, plan.ap.persona.CodeStatus, src)
	}
	if !plan.noSwitch {
		fmt.Fprintf(out, "  persona %s -> inform model %s (status %s)\n", plan.persona.Name, plan.modelID, plan.persona.CodeStatus)
	}
	fmt.Fprintf(out, "  informing ONLY %s ; set-adopt redirects to other hosts are refused\n", informURL)
	if o.StateDir != "" {
		fmt.Fprintf(out, "  adoption state persisted in %s (holds the adoption key; keep it private)\n", o.StateDir)
	}
	if capRec != nil {
		what := "controller replies reduced to their shape"
		if capRec.FullReplies {
			what = "controller replies kept WHOLE, credentials redacted"
		}
		fmt.Fprintf(out, "  sanitized capture: %s (identifiers pseudonymized, credentials dropped, %s)\n", capRec.Path(), what)
	}

	if aw != nil {
		mode := "DRY RUN (logs what would change)"
		if o.APManagedApply {
			mode = "APPLY (writes to the lab-owned Mist AP)"
		}
		if plan.cfg.Production() {
			mode = strings.Replace(mode, "the lab-owned Mist AP", "your Mist AP", 1)
			fmt.Fprintf(out, "  UniFi-managed AP (production): %s; only hpen-test-* SSIDs and the AP's radios are written\n", mode)
		} else {
			fmt.Fprintf(out, "  UniFi-managed lab-owned AP: %s; the first system_cfg after startup is a baseline\n", mode)
		}
		aw.binding = newAdoptionBinding(e, plan.ap.mac, o.StateDir, "ap")
		go aw.run(ctx)
	}
	if o.StateDir != "" {
		if err := startRename(ctx, plan, filepath.Dir(o.StateDir), out, snapshot, apLatest); err != nil {
			return err
		}
	}
	if o.Duration > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, o.Duration)
		defer stop()
	}
	if iw != nil {
		iw.SetBaseline(e.ProvisionedConfig(plan.mac)) // restored provisioning is the baseline
		iw.binding = newAdoptionBinding(e, plan.mac, o.StateDir, "switch")
		mode := "DRY RUN (logs what would change)"
		if o.CXWritesApply {
			mode = "APPLY (writes to the REAL CX, allowlisted ports and settings only)"
		}
		fmt.Fprintf(out, "  controller port settings to CX writes: %s; the first setstate after startup is a baseline unless provisioning was restored\n", mode)
		go iw.run(ctx)
		go iw.driftLoop(ctx)
	}
	if err := e.Start(ctx); err != nil {
		return err
	}
	defer e.Stop()
	if o.MetricsAddr != "" {
		addr, err := obs.Serve(ctx, o.MetricsAddr, reg, o.MetricsNonLoopback)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "  metrics: http://%s/metrics  health: http://%s/healthz (read-only; no MACs, SSIDs or client data)\n", addr, addr)
	}

	rep := newRunReport(time.Now())
	macOf := map[string]string{}
	main := plan.mac // the device the periodic state line reports
	if !plan.noSwitch {
		rep.add("switch", plan.modelID)
		macOf["switch"] = plan.mac
	} else if plan.ap != nil {
		main = plan.ap.mac
	}
	if plan.ap != nil {
		rep.add("ap", plan.ap.modelID)
		macOf["ap"] = plan.ap.mac
	}
	for _, hp := range plan.hv {
		rep.add(hp.role, hp.modelID)
		macOf[hp.role] = hp.mac
	}
	sampleAll := func() {
		now := time.Now()
		for role, mac := range macOf {
			if st, ok := e.State(mac); ok {
				rep.sample(role, effectiveState(e, mac, st), now)
			}
		}
	}
	sampleAll()

	go heartbeat(ctx, e, main, plan.noSwitch, iw, aw)
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	sample := time.NewTicker(time.Second)
	defer sample.Stop()
	for {
		select {
		case <-ctx.Done():
			st, _ := e.State(main)
			counts, _ := e.CommandCounts(main)
			fmt.Fprintf(out, "stopping: state=%s controller replies=%v\n", st, counts)
			sampleAll()
			end := time.Now()
			rep.finish(end, func(role string) map[string]int {
				c, _ := e.CommandCounts(macOf[role])
				return c
			})
			rep.Text(out, end)
			if o.ReportPath != "" {
				if err := rep.WriteJSON(o.ReportPath, end); err != nil {
					fmt.Fprintf(out, "could not write the report: %v\n", err)
				} else {
					fmt.Fprintf(out, "run report written to %s\n", o.ReportPath)
				}
			}
			if capRec != nil {
				capRec.Close()
				findings, n, err := capture.CheckWith(o.CaptureDir, capture.Options{AllowFull: capRec.FullReplies})
				switch {
				case err != nil:
					fmt.Fprintf(out, "capture check could not run: %v\n", err)
				case len(findings) > 0:
					fmt.Fprintf(out, "CAPTURE NOT SAFE TO SHARE: %d finding(s); do not attach it:\n", len(findings))
					for _, f := range findings {
						fmt.Fprintf(out, "  %s\n", f)
					}
				case capRec.FullReplies:
					fmt.Fprintf(out, "capture %s holds controller replies WHOLE: LOCAL ONLY. The automatic check found no real-looking identifier, but it cannot see site-specific labels; read the file before sharing any of it, then run capture-check -reviewed-full\n", capRec.Path())
				default:
					fmt.Fprintf(out, "capture %s passed the share-check (%d file(s) in the directory)\n", capRec.Path(), n)
				}
			}
			return nil
		case <-sample.C:
			sampleAll()
		case <-tick.C:
			log.Print(stateLine(e, main))
		}
	}
}

func labMain(args []string) error {
	o, err := parseLabFlags(args, os.Stderr)
	if err != nil {
		return err
	}
	// SIGTERM too: a service manager stops with it, and the deferred switch logout must run.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runLab(ctx, o, os.Stdout)
}

// checkControllerBoundary is the technical backstop to -ack-isolated-controller
// (which is only an operator's promise):
//  1. an address listed in controller.production_hosts is refused, always;
//  2. an address outside private, loopback and link-local ranges is refused
//     unless -ack-public-controller says the operator means it.
//
// Production hosts given by name are resolved; if one cannot be resolved the
// check fails CLOSED (list its IP address instead).
func checkControllerBoundary(informURL string, production []string, ackPublic bool) error {
	u, err := url.Parse(informURL)
	if err != nil || u.Hostname() == "" {
		return fmt.Errorf("controller URL is not usable")
	}
	host := strings.ToLower(u.Hostname())
	hostIPs := []net.IP{}
	if ip := net.ParseIP(host); ip != nil {
		hostIPs = append(hostIPs, ip)
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return fmt.Errorf("cannot resolve the controller host to check it against controller.production_hosts: %w", err)
		}
		for _, a := range addrs {
			hostIPs = append(hostIPs, a.IP)
		}
	}
	for _, p := range production {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == host {
			return fmt.Errorf("the controller %q is the production controller (listed in controller.production_hosts): refusing (this check cannot be overridden)", host)
		}
		var prodIPs []net.IP
		if ip := net.ParseIP(p); ip != nil {
			prodIPs = []net.IP{ip}
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			addrs, err := net.DefaultResolver.LookupIPAddr(ctx, p)
			cancel()
			if err != nil {
				return fmt.Errorf("cannot resolve controller.production_hosts entry %q to verify it is not the target (list its IP address instead): %w", p, err)
			}
			for _, a := range addrs {
				prodIPs = append(prodIPs, a.IP)
			}
		}
		for _, hip := range hostIPs {
			for _, pip := range prodIPs {
				if hip.Equal(pip) {
					return fmt.Errorf("the controller address is the production controller %q (listed in controller.production_hosts): refusing (this check cannot be overridden)", p)
				}
			}
		}
	}
	if !ackPublic {
		for _, ip := range hostIPs {
			if !(ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
				return fmt.Errorf("controller address %s is not on a private or loopback network; an isolated lab controller normally is not. Pass -ack-public-controller only if that is deliberate", ip)
			}
		}
	}
	return nil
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
	return ch.Persona, ch.Map, layout, sess, nil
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

// cxPolicyFor is the guard's policy over that scope: the scope alone decides on
// the lab-owned switch; otherwise ports 1/1/2-24 and the scope both must admit.
func cxPolicyFor(sc connector.Scope, lab bool) writeguard.Policy {
	if lab {
		return writeguard.LabPolicy(sc)
	}
	policy := writeguard.HomePolicy(nil)
	policy.Scope = &sc
	return policy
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

// managedPortsFromState returns the ports this service has configured for VLANs
// (the keys of "first" in vlan-managed-state.json), so that DetectUplinks' "a port
// with trunks is an uplink" rule does not freeze a port the service made a trunk.
func managedPortsFromState() map[string]bool {
	out := map[string]bool{}
	if sessionLedgerDir == "" {
		return out
	}
	b, err := os.ReadFile(filepath.Join(sessionLedgerDir, "vlan-managed-state.json"))
	if err != nil {
		return out
	}
	var p struct {
		First map[string]json.RawMessage `json:"first"`
	}
	if json.Unmarshal(b, &p) == nil {
		for port := range p.First {
			out[port] = true
		}
	}
	return out
}

// startSwitchPoll runs a poller over ANY connector.SwitchReader and wires it
// into the telemetry bridge and the health registry. It is the one place a
// switch source is polled: a new vendor's reader plugs in here unchanged.
// stop cancels the poller and waits for it to finish.
func startSwitchPoll(ctx context.Context, reg *obs.Registry, name, source string, reader connector.SwitchReader,
	interval, maxAge time.Duration) (snapshot func() model.SwitchSnapshot, poll *poller.Poller[model.SwitchSnapshot], stop func()) {
	poll = &poller.Poller[model.SwitchSnapshot]{
		Name: name, Interval: interval, Jitter: 0.1,
		Fetch: reader.Fetch,
		OnError: func(name string, err error, n int, next time.Duration) {
			log.Printf("%s poll failed (%d in a row, retry in %s): %v", name, n, next.Round(time.Second), err)
		},
	}
	snapshot = func() model.SwitchSnapshot {
		if v, ok := poll.Latest(); ok {
			return v
		}
		return model.SwitchSnapshot{Source: source, Health: model.SourceUnreachable} // nothing observed yet: all ports unknown
	}
	registerSource(reg, name, poll.Status, func() (time.Time, bool) {
		v, ok := poll.Latest()
		return v.ObservedAt, ok
	}, maxAge)
	pctx, pcancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); poll.Run(pctx) }()
	return snapshot, poll, func() { pcancel(); <-done }
}

// switchFromConnector builds a switch reader from the sources.devices entry of
// the -live-switch type, reads its identity, and chooses the persona and port
// map from it exactly as autoSwitch does for AOS-CX. Read-only.
// registeredSwitchSettings finds the enabled sources.devices entry of a
// registered type and turns it into connector settings.
func registeredSwitchSettings(cfg *config.Config, typ string) (*config.Device, connector.Settings, error) {
	var dev *config.Device
	for i := range cfg.Sources.Other {
		if cfg.Sources.Other[i].Type == typ {
			dev = &cfg.Sources.Other[i]
		}
	}
	if dev == nil {
		return nil, nil, fmt.Errorf("-live-switch %s: no sources.devices entry of that type (built-in types use -live-aoscx or -live-mist-switch); registered switch connectors: %v", typ, connector.SwitchTypes())
	}
	if !dev.Enabled {
		return nil, nil, fmt.Errorf("sources.devices entry %q is not enabled", dev.Type)
	}
	settings, err := deviceSettings(*dev)
	if err != nil {
		return nil, nil, err
	}
	return dev, settings, nil
}

func switchFromConnector(o labOpts, cfg *config.Config) (unifi.Persona, *render.PortMap, []model.PortSpec, connector.SwitchReader, error) {
	fail := func(err error) (unifi.Persona, *render.PortMap, []model.PortSpec, connector.SwitchReader, error) {
		return unifi.Persona{}, nil, nil, nil, err
	}
	dev, settings, err := registeredSwitchSettings(cfg, o.LiveSwitch)
	if err != nil {
		return fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	r, err := connector.NewSwitch(ctx, dev.Type, settings)
	if err != nil {
		return fail(err)
	}
	id, err := r.Identify(ctx)
	if err != nil {
		r.Close(context.Background())
		return fail(fmt.Errorf("%s: reading the switch's identity: %w", dev.Type, err))
	}
	if len(id.Layout) == 0 {
		r.Close(context.Background())
		return fail(fmt.Errorf("%s reported no ports, so a persona cannot be chosen", dev.Type))
	}
	// what the connector read about PoE and the part number takes part in the
	// choice, as it does for the built-in AOS-CX reader
	fp := catalog.FingerprintOf(id.Layout)
	fp.PoE, fp.SKU = id.PoE, id.SKU
	ch, err := catalog.ChooseSwitchOpt(fp, id.Layout, cfg.Personas.Switch.RealModel, switchChoiceOptions(cfg.Personas.Switch))
	if err != nil {
		r.Close(context.Background())
		return fail(withSubsetHint(err, dev.Type))
	}
	log.Printf("persona chosen from the hardware (%s): %s (%s)", dev.Type, ch.Persona.Name, strings.Join(ch.Notes, "; "))
	// a switch that says it cannot power devices never advertises PoE, whatever
	// the persona's own hardware can do
	if id.PoE != nil && !*id.PoE && emu.StripPoE(ch.Persona.ModelCode) {
		log.Printf("the switch has no PoE: the %s persona's ports are reported without PoE capability (poe_caps 0)", ch.Persona.Name)
	}
	return ch.Persona, ch.Map, id.Layout, r, nil
}

// deviceSettings is what a registered connector receives: the entry's own
// settings, plus the common fields when set (base_url, api_version, site_id,
// username, ca_file, pinned_cert_sha256) and "secret", the first line of the
// file credential_ref names. A key in settings wins over a common field.
func deviceSettings(d config.Device) (connector.Settings, error) {
	s := connector.Settings{}
	for k, v := range map[string]string{"base_url": d.BaseURL, "api_version": d.APIVersion, "site_id": d.SiteID,
		"username": d.Username, "ca_file": d.CAFile, "pinned_cert_sha256": d.PinnedCertSHA256} {
		if v != "" {
			s[k] = v
		}
	}
	if d.CredentialRef != "" {
		sec, err := secret.Read(d.CredentialRef)
		if err != nil {
			return nil, err
		}
		s["secret"] = sec
	}
	for k, v := range d.Settings {
		s[k] = v
	}
	return s, nil
}

// warnUnverifiedCode says, once at start, that a persona's model code comes
// from the controller's own hardware database and has not yet been adopted by
// this project. It is expected to work; it is not a refusal.
func warnUnverifiedCode(p unifi.Persona) {
	if p.CodeStatus == unifi.CodeVerified {
		return
	}
	if p.CodeStatus == unifi.CodeNotListed {
		log.Printf("warning: model code %s (%s): %s. The persona is still sent; a different controller version may list it", p.ModelCode, p.Name, p.Basis)
		return
	}
	log.Printf("note: model code %s (%s) comes from the controller's hardware database and has not yet been adopted by this project. It is expected to work; if the controller does not list or adopt the device, report it with the output of `doctor`", p.ModelCode, p.Name)
}

// missingWriter refuses a write mode whose capability the registered
// connector does not have.
func missingWriter(o labOpts, sw connector.SwitchWriters) error {
	switch {
	case sw.Port == nil:
		return fmt.Errorf("-cx-writes: the %s connector cannot write port settings", o.LiveSwitch)
	case o.CXLinks && sw.Link == nil:
		return fmt.Errorf("-cx-links: the %s connector cannot write speed or duplex", o.LiveSwitch)
	case o.CXVLANs && sw.VLAN == nil:
		return fmt.Errorf("-cx-vlans: the %s connector cannot write VLANs", o.LiveSwitch)
	}
	return nil
}
