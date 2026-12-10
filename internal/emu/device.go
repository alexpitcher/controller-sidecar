// Package emu emulates UniFi devices (UAP/USW/UGW) against a real
// UniFi controller using the inform protocol.
package emu

import (
	"fmt"
	"log"
	"net"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
	"gopkg.in/yaml.v3"
)

// DefaultKey is the inform authkey of unadopted devices.
const DefaultKey = inform.DefaultKey

// DeviceState is the adoption state of an emulated device.
type DeviceState int

const (
	StatePending DeviceState = iota
	StateAdopting
	StateConnected
)

func (s DeviceState) String() string {
	switch s {
	case StatePending:
		return "PENDING"
	case StateAdopting:
		return "ADOPTING"
	case StateConnected:
		return "CONNECTED"
	}
	return "UNKNOWN"
}

// DeviceSpec describes one emulated device. Type, ModelDisplay and Version
// default from the model profile when empty; Name defaults to "UBNT".
// An explicit Type must equal the profile's: the profile drives the
// payload shape, so a mismatched Type would describe an incoherent
// device and is an error, not an override.
//
// The json/yaml tags are the fleet-file contract (unifi-emu -devices,
// SIM_DEVICES); keep the two families identical so either format names
// the same keys.
type DeviceSpec struct {
	// ResyncOnStart (controller-sidecar) makes an already-adopted device report a stale
	// cfgversion on its first inform after start, so the controller re-sends its
	// whole configuration (lab the lab-pair record F4: a differing cfgversion does that). A
	// lab-owned device uses it to reconcile with the controller without waiting for
	// the next edit. Not serialised.
	ResyncOnStart bool   `json:"-" yaml:"-"`
	MAC           string `json:"mac" yaml:"mac"`
	// Serial is the reported serial number. Empty derives it from the MAC
	// the way the emulator always has. It exists because a caller that
	// allocates identities up front (the device-container herder) has
	// already chosen the serial and has to see the same one come back:
	// a MAC-derived serial would silently disagree with its own records.
	Serial       string `json:"serial" yaml:"serial"`
	Type         string `json:"type" yaml:"type"`
	Model        string `json:"model" yaml:"model"`
	ModelDisplay string `json:"modeldisplay" yaml:"modeldisplay"`
	Version      string `json:"version" yaml:"version"`
	Name         string `json:"name" yaml:"name"`
	IP           string `json:"ip" yaml:"ip"`
	Ports        int    `json:"ports" yaml:"ports"` // overrides the profile port layout when > 0
	// SSIDs opts the AP into emitting vaps. Empty by default: this
	// controller build rejects default vaps with log noise until a
	// setstate provisions real WLAN config (the setstate echo path
	// overlays vap_table), so devices inform with an empty vap_table.
	SSIDs []string `json:"ssids" yaml:"ssids"`
	// FWCaps overrides the firmware capability bitmap. Every device
	// reports the same fw_caps today, and the value is a placeholder: the
	// controller tests 22 distinct bits against fw_caps and not one of
	// them is a bit the default sets, so what ships is a claim to nothing
	// rather than a conservative claim. This exists to measure what a
	// faithful value would change before any is adopted as a default.
	// Nil leaves the built-in alone; 0 reports the key as zero.
	FWCaps *int `json:"fwcaps" yaml:"fwcaps"`
	// SwitchFeatureCaps and UDAPIVersion are EXPERIMENTS (controller-sidecar), off by
	// default. the read-only commission found that a 10.6.109 controller marks the EAV's
	// 29th port out-of-band while the persona reports no
	// UNIFI_SWITCH_CAP_OOB_PORT bit (536870912, switch_caps.feature_caps), and
	// then rejects every device edit with api.err.OobPortNotSupported. These let
	// a lab run report that bit (and a UDAPI version, which the controller needs
	// before it stores switch_caps from an inform) to measure what changes,
	// including HOW configuration is delivered afterwards. Not verified against
	// a real EAV; do not enable outside the isolated lab.
	SwitchFeatureCaps *int    `json:"switchfeaturecaps" yaml:"switchfeaturecaps"`
	UDAPIVersion      *string `json:"udapiversion" yaml:"udapiversion"`
}

// deviceSpecKeys is the set of accepted fleet-file keys. A mapping entry
// with any other key is rejected, preserving the strictness the JSON loader
// had via DisallowUnknownFields (a custom UnmarshalYAML bypasses the outer
// decoder's KnownFields, so the check lives here).
var deviceSpecKeys = map[string]bool{
	"mac": true, "serial": true, "type": true, "model": true,
	"modeldisplay": true, "version": true, "name": true, "ip": true,
	"ports": true, "ssids": true, "fwcaps": true,
	"switchfeaturecaps": true, "udapiversion": true,
}

// UnmarshalYAML lets a fleet-list entry be a bare model string ("U7PRO") or
// a full mapping. A scalar becomes {Model: scalar}; a mapping decodes the
// known keys and rejects any other. JSON files parse through the same YAML
// decoder, so both formats get this behaviour.
func (d *DeviceSpec) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		d.Model = node.Value
		return nil
	}
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("device entry: want a model string or mapping, got yaml kind %d", node.Kind)
	}
	for i := 0; i < len(node.Content); i += 2 {
		if key := node.Content[i].Value; !deviceSpecKeys[key] {
			return fmt.Errorf("device entry: unknown key %q", key)
		}
	}
	// Decode into an alias to avoid recursing into this method.
	type raw DeviceSpec
	var r raw
	if err := node.Decode(&r); err != nil {
		return err
	}
	*d = DeviceSpec(r)
	return nil
}

// device is the mutable runtime of one emulated device: a protocol session plus
// the loop/HTTP concerns around it.
type device struct {
	spec    DeviceSpec
	session *inform.Session

	mu       sync.Mutex
	state    DeviceState
	interval time.Duration

	// Inform HTTP-status tracking for transition logging: lastStatus is
	// the previous inform's status (0 = none yet), statusRun the count of
	// consecutive informs answered with it, and lastStatusLog the time the
	// status was last written to the log -- a long run is relogged on the
	// informStatusHeartbeat interval so a stuck device stays visible.
	lastStatus int
	statusRun  int
	// statusNoted: this inform got an HTTP status (controller-sidecar). An
	// inform that fails without one (a timeout, a refused connection) ends the
	// run of equal statuses, so a streak is never counted across an outage.
	statusNoted   bool
	lastStatusLog time.Time
	statusStart   time.Time // when the current run of one status began

	// controller-sidecar: controller reachability (see loop.go noteResult)
	failStreak int
	lastOK     time.Time

	// lastMgmt is the previous mgmt_cfg body, so repeats are not relogged.
	lastMgmt string

	// answered counts the informs answered while connected in this process; notifications
	// wait for the second one (loop.go).
	answered int
	// pendingNotifs are notification informs waiting for a settled session (loop.go).
	pendingNotifs []map[string]any

	// controller-sidecar: when a run of HTTP 400 gives up the key (rejected.go).
	keyReject keyRejectPolicy

	// controller-sidecar: optional live telemetry (see telemetry.go).
	telemetry TelemetryProvider

	// controller-sidecar: controller replies counted by name (see commands.go).
	cmdCounts map[string]int

	// controller-sidecar: evidence capture (see record.go).
	rec  Recorder
	sink SetstateSink // controller-sidecar

	// controller-sidecar: adoption persistence (see persist.go).
	store     StateStore
	saveMu    sync.Mutex
	lastSaved []byte
}

func newDevice(spec DeviceSpec, informURL string) (*device, error) {
	profile, ok := modelRegistry[spec.Model]
	if !ok {
		return nil, fmt.Errorf("unknown model %q", spec.Model)
	}
	hw, err := net.ParseMAC(spec.MAC)
	if err != nil {
		return nil, fmt.Errorf("bad MAC %q: %w", spec.MAC, err)
	}
	if len(hw) != 6 {
		return nil, fmt.Errorf("bad MAC %q: want a 6-byte address, got %d bytes", spec.MAC, len(hw))
	}
	if spec.Type == "" {
		spec.Type = profile.Type
	} else if spec.Type != profile.Type {
		// An explicit type that contradicts the profile builds an
		// incoherent device: model identity says one thing, the payload
		// tables another. Fail loudly instead of informing nonsense.
		return nil, fmt.Errorf("type %q does not match model %q (profile type %q)",
			spec.Type, spec.Model, profile.Type)
	}
	if spec.ModelDisplay == "" {
		spec.ModelDisplay = profile.ModelDisplay
	}
	if spec.Version == "" {
		spec.Version = profile.Version
	}
	if spec.Name == "" {
		spec.Name = "UBNT"
	}
	return &device{
		spec:     spec,
		session:  inform.NewSession(buildDescriptor(spec, profile), informURL, time.Now()),
		state:    StatePending,
		interval: 10 * time.Second,
	}, nil
}

// applyResponse feeds one controller reply to the session and reflects the
// result in the device's observable state and logs. Logging happens after the
// lock is released, so log I/O never stalls a State reader.
func (d *device) applyResponse(body []byte) {
	d.mu.Lock()
	var logs []string
	if l := d.recordCommand(body); l != "" { // controller-sidecar
		logs = append(logs, l)
	}
	d.deliverCommand(body)
	if n := replyName(body); n == "quick-scan" || n == "spectrum-scan" {
		if rs, ok := d.telemetry.(ScanRequester); ok {
			rs.RequestScan()
			logs = append(logs, fmt.Sprintf("%s: controller command %q: answered from the AP's scanning radio data", d.spec.MAC, n))
		}
	}
	for _, e := range d.session.Apply(time.Now(), body) {
		switch e.Kind {
		case inform.EffectAdoptingViaSetAdopt:
			d.state = StateAdopting
			logs = append(logs, fmt.Sprintf("%s: set-adopt received, key rotated, informing %s, now ADOPTING", d.spec.MAC, e.Text))
		case inform.EffectAdoptingViaMgmtCfg:
			d.state = StateAdopting
			logs = append(logs, fmt.Sprintf("%s: authkey adopted from mgmt_cfg, now ADOPTING", d.spec.MAC))
		case inform.EffectFactoryReset:
			d.state = StatePending
			logs = append(logs, fmt.Sprintf("%s: setdefault received, factory reset, back to PENDING", d.spec.MAC))
		case inform.EffectRebooted:
			logs = append(logs, fmt.Sprintf("%s: reboot requested (emulated reboot)", d.spec.MAC))
		case inform.EffectUpgraded:
			if e.Text != "" {
				logs = append(logs, fmt.Sprintf("%s: upgrade to %s applied (emulated reboot)", d.spec.MAC, e.Text))
			} else {
				logs = append(logs, fmt.Sprintf("%s: upgrade requested without a target version (emulated reboot)", d.spec.MAC))
			}
		case inform.EffectInterval:
			d.interval = e.Interval
		case inform.EffectMgmtCfg:
			// controller-sidecar: never log the raw body (it carries the authkey);
			// also deduplicate on the redacted form so the raw text is not kept.
			if red := redactMgmtCfg(e.Text); red != d.lastMgmt {
				d.lastMgmt = red
				logs = append(logs, fmt.Sprintf("%s: mgmt_cfg: %s", d.spec.MAC, red))
			}
		case inform.EffectUnknownCmd:
			if e.Text == "quick-scan" || e.Text == "spectrum-scan" {
				break
			}
			if _, hasCmdSink := d.sink.(CommandSink); hasCmdSink {
				switch e.Text {
				case "power-cycle", "block-sta", "unblock-sta", "kick-sta", "set-locate", "unset-locate":
					break
				default:
					logs = append(logs, fmt.Sprintf("%s: ignoring cmd %q", d.spec.MAC, e.Text))
				}
				break
			}
			logs = append(logs, fmt.Sprintf("%s: ignoring cmd %q", d.spec.MAC, e.Text))
		case inform.EffectUnknownType:
			logs = append(logs, fmt.Sprintf("%s: ignoring unknown response _type %q", d.spec.MAC, e.Text))
		case inform.EffectInformURLRejected:
			logs = append(logs, fmt.Sprintf("%s: REFUSED controller-supplied inform URL %q (host not allowed); still informing %s", d.spec.MAC, e.Text, d.session.InformURL()))
		case inform.EffectDecodeError:
			logs = append(logs, fmt.Sprintf("%s: ignoring undecodable response: %s", d.spec.MAC, e.Text))
		}
	}
	d.mu.Unlock()
	for _, l := range logs {
		log.Print(l)
		d.recordEvent(l) // controller-sidecar
	}
	d.persist()             // controller-sidecar
	d.deliverSetstate(body) // controller-sidecar
}
