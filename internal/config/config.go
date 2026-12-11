// Package config loads and validates the sidecar configuration.
// Validation fails closed: anything that looks like a write path, a
// production target, or an inline secret is rejected (AGENTS.md DoD #4).
package config

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/alexpitcher/controller-sidecar/internal/identity"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// LabOwned pins the devices the maintainer declared lab-owned (AGENTS.md,
// 2026-12-07). Local config only, never committed. Empty means none.
type LabOwned struct {
	// CXSerial pins the one switch the maintainer declared lab-owned. Only a switch
	// whose chassis serial equals it (read from the device before any write) gets
	// the widened write scope; every other switch keeps the narrow allowlist.
	CXSerial string `yaml:"cx_serial"`
	// APReconcileBaseline applies what the controller already held when the service
	// first starts (channels, custom power, WLANs) to the lab-owned AP, instead of
	// only recording it. Widths are never reconciled (they are defaults, not choices).
	APReconcileBaseline bool `yaml:"ap_reconcile_baseline"`
	// CXMgmtVLANs are never created, deleted or moved on the lab-owned switch.
	CXMgmtVLANs []int `yaml:"cx_mgmt_vlans"`
	// APMAC pins the AP the maintainer declared lab-owned (any vendor); it must equal the
	// configured AP source's MAC. MistAPMAC is the older key and means the same.
	APMAC     string `yaml:"ap_mac"`
	MistAPMAC string `yaml:"mist_ap_mac"`
	// PowerDBm overrides what UniFi's low/medium/high tx power mean in dBm on the
	// managed AP (defaults 8/12/17, the AP's RF template range). Zero keeps the default.
	PowerDBm struct {
		Low    int `yaml:"low"`
		Medium int `yaml:"medium"`
		High   int `yaml:"high"`
	} `yaml:"power_dbm"`
}

type Config struct {
	LabOwned   LabOwned   `yaml:"lab_owned"`
	Mode       string     `yaml:"mode"`
	ReadOnly   bool       `yaml:"read_only"`
	Controller Controller `yaml:"controller"`
	Personas   Personas   `yaml:"personas"`
	Sources    Sources    `yaml:"sources"`
	Polling    Polling    `yaml:"polling"`
	Telemetry  Telemetry  `yaml:"telemetry"`
	Service    Service    `yaml:"service"`
}

// Service holds what `controller-sidecar run` needs beyond the sources, so a service
// is started with `run -config <file>` and nothing else (the setup wizard
// writes this section). Command-line flags still override it.
type Service struct {
	DeviceIP string `yaml:"device_ip"` // IP the emulated switch reports
	APIP     string `yaml:"ap_ip"`     // IP the emulated AP reports; with telemetry.ap_address_from_source only a fallback while Mist reports none
	// The maintainer's statements, made once in the wizard and recorded here.
	AckIsolatedController bool `yaml:"ack_isolated_controller"`
	AckUnadoptedModelCode bool `yaml:"ack_unadopted_model_code"`
	AckReadOnlyAccess     bool `yaml:"ack_read_only_access"`
	AckWriteAccess        bool `yaml:"ack_write_access"`
	// Managed mode: UniFi becomes the management plane for the real device.
	ManagedCX    bool `yaml:"managed_cx"`
	ManagedAP    bool `yaml:"managed_ap"`
	ManagedApply bool `yaml:"managed_apply"` // false = dry run (logs what it would write)
}

type Controller struct {
	InformURL                 string `yaml:"inform_url"`
	Discovery                 bool   `yaml:"discovery"`
	ProductionControllerAllow bool   `yaml:"production_controller_allowed"`
	// ProductionHosts lists the address(es) of the PRODUCTION controller (the
	// UDM SE). `lab` refuses to inform any of them, with no override: a technical
	// backstop to -ack-isolated-controller, which is only a promise. Keep real
	// addresses in your local, git-ignored config; the example leaves it empty.
	ProductionHosts []string `yaml:"production_hosts"`

	// The controller's own REST API, used for exactly one thing: giving the two
	// persona devices their real hostname as display name while the controller
	// still shows the default model name (docs/10 D-118). Leave APIURL empty and
	// the service never calls the controller's REST API.
	APIURL           string `yaml:"api_url"`                // https://<controller-ip> (production mode only)
	Site             string `yaml:"site"`                   // default: "default"
	APIKeyRef        string `yaml:"api_key_ref"`            // file:<path> holding a Network API key
	APIPinnedCertSHA string `yaml:"api_pinned_cert_sha256"` // trust exactly this leaf certificate
	APICAFile        string `yaml:"api_ca_file"`            // or trust this CA (PEM)
}

// Production reports whether this service informs the maintainer's real controller
// (mode: production). Validate guarantees the rest of the config agrees.
// PinnedAPMAC is the lab-owned AP's pinned MAC (ap_mac, or the older mist_ap_mac).
func (c *Config) PinnedAPMAC() string {
	if c.LabOwned.APMAC != "" {
		return c.LabOwned.APMAC
	}
	return c.LabOwned.MistAPMAC
}

func (c *Config) Production() bool { return c.Mode == "production" }

type Personas struct {
	Switch SwitchPersona `yaml:"switch"`
	AP     APPersona     `yaml:"ap"`
	// Hypervisors (issue #5, docs/36) are hosts whose virtual machines the
	// switch learns on one port. Each entry adds a further UniFi switch persona
	// that stands for the hypervisor: the MACs learned on its port are shown
	// below it instead of side by side on the switch port. Empty (the default)
	// changes nothing. Nothing is read from the hypervisor and nothing is ever
	// written for such a persona.
	Hypervisors []HypervisorPersona `yaml:"hypervisors"`
}

// MaxHypervisors bounds personas.hypervisors.
const MaxHypervisors = 8

// DefaultHypervisorModel is the UniFi model a hypervisor persona uses unless
// its entry names one: 52 ports, no PoE.
const DefaultHypervisorModel = "USL48B"

type HypervisorPersona struct {
	// Name is shown as the device's name in UniFi. The persona's virtual MAC
	// is derived from it, so a changed name is a new device to the controller.
	Name string `yaml:"name"`
	// SwitchPort is the real switch's own name for the port the hypervisor is
	// on (e.g. "1/1/7"): an access port the switch persona shows, not an
	// uplink and not a LAG.
	SwitchPort string `yaml:"switch_port"`
	// UnifiModel is the UniFi switch model code; DefaultHypervisorModel when empty.
	UnifiModel string `yaml:"unifi_model"`
	// HostMAC, optional, is the hypervisor host's own MAC as the switch learns
	// it on that port. With it the host is not shown as one more client below
	// the persona: the persona presents that MAC to the controller as its
	// second interface, inside the inform protocol only (docs/10 D-126,
	// docs/34 way B), so the controller holds one record for the hypervisor.
	// The controller keeps it until the persona is forgotten.
	HostMAC string `yaml:"host_mac"`
	// SyntheticLLDPRow, off by default, makes the switch persona report this
	// persona as an LLDP neighbour on the port it is attached to, so that the
	// controller numbers the switch end of the edge. The real switch heard no
	// such neighbour: the row exists only inside the inform protocol to the
	// controller, and no LLDP frame is ever sent (docs/36).
	SyntheticLLDPRow bool `yaml:"synthetic_lldp_row"`
	// UpstreamMAC and UpstreamPort, in place of SwitchPort, are for a
	// hypervisor that is on no port of the switch this service reads but on a
	// port of a real UniFi device (the gateway): that device's MAC and the
	// number of that port. The persona then says it hangs below that port.
	// The MAC is used inside the inform protocol only, as the switch persona
	// already names its gateway there (docs/36 section 8).
	UpstreamMAC  string `yaml:"upstream_mac"`
	UpstreamPort int    `yaml:"upstream_port"`
	// GuestMACs, required with UpstreamMAC, are the MACs that belong to this
	// hypervisor. Nothing is read from it, so which MACs are its guests is
	// the operator's statement; whether one is shown is still an observation:
	// only while the switch lists it behind its own uplink.
	GuestMACs []string `yaml:"guest_macs"`
}

// MaxHypervisorGuests bounds personas.hypervisors[].guest_macs.
const MaxHypervisorGuests = 512

// BelowUpstream reports whether the entry hangs below a real UniFi device's
// port instead of a port of the switch persona.
func (h HypervisorPersona) BelowUpstream() bool {
	return h.UpstreamMAC != "" || h.UpstreamPort != 0 || len(h.GuestMACs) > 0
}

// Model is the entry's UniFi model code.
func (h HypervisorPersona) Model() string {
	if h.UnifiModel == "" {
		return DefaultHypervisorModel
	}
	return h.UnifiModel
}

var hypervisorName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,31}$`)
var hypervisorModel = regexp.MustCompile(`^[A-Za-z0-9]{2,16}$`)

type SwitchPersona struct {
	UnifiModel    string `yaml:"unifi_model"`
	FallbackModel string `yaml:"fallback_model"`
	RealVendor    string `yaml:"real_vendor"`
	RealModel     string `yaml:"real_model"`
	// UplinkPorts lists the REAL switch ports (native names, e.g. "1/1/25")
	// that face the gateway. Site-specific, so it is configuration rather than
	// a property of the hardware mapping: only these ports are reported with
	// is_uplink. Empty keeps the mapping file's role annotation.
	UplinkPorts []string `yaml:"uplink_ports"`
	// ManagementVLANs (production) are VLANs the service never creates, deletes or
	// puts a port on, besides VLAN 1.
	ManagementVLANs []int `yaml:"management_vlans"`
	// AllowMediumMismatch accepts a persona chosen by capability (the switch has
	// no usable row in the pairing table) that shows some ports as the other
	// medium: cages on copper positions or the reverse, with speeds, types and
	// PoE that are not the real ones. Without it such a switch is refused and
	// the message names the ports (issue #6). Rows of the pairing table are
	// not affected either way.
	AllowMediumMismatch bool `yaml:"allow_medium_mismatch"`
	// PoECaps overrides poe_caps on the persona's PoE ports (lab experiment: which
	// value makes the controller offer PoE++ / PoE+++; 0 keeps the profile's value).
	PoECaps int `yaml:"poe_caps"`
	// PortOverrides sets media and/or speed_caps on a range of persona ports (lab
	// experiment: which values make the controller show 2.5G/5G copper and 50G
	// cages). Nothing is guessed: empty keeps the profile's values.
	PortOverrides []PortOverride `yaml:"port_overrides"`
	// Identity is "virtual" (default: a derived, locally administered MAC) or
	// "device": the persona presents the real switch's MAC in the inform
	// protocol, so the controller holds one record for it (docs/10 D-126).
	// Changing it makes the controller see a new device (docs/34). In mode
	// production the service also needs -ack-device-identity-in-production.
	Identity string `yaml:"identity"`
	// DeviceMAC is the real switch's MAC for identity "device": the one the
	// upstream device hears as its LLDP chassis id. Defaults to
	// sources.mist.switch_mac for a switch read through Mist.
	DeviceMAC string `yaml:"device_mac"`
}

// PortOverride applies to persona ports From..To (1-based port_idx).
type PortOverride struct {
	From      int    `yaml:"from"`
	To        int    `yaml:"to"`
	Media     string `yaml:"media"`
	SpeedCaps int    `yaml:"speed_caps"`
}

type APPersona struct {
	// RadioCaps / RadioCaps2 override the persona's radio capability words (they
	// decide whether the controller offers WPA3); 0 keeps the profile's values.
	RadioCaps  int `yaml:"radio_caps"`
	RadioCaps2 int `yaml:"radio_caps2"`
	// RadioBands maps the controller's radio index to a Mist band ("24", "5", "6")
	// for a persona whose index order has not been observed yet.
	RadioBands map[int]string `yaml:"radio_bands"`
	UnifiModel string         `yaml:"unifi_model"`
	RealVendor string         `yaml:"real_vendor"`
	RealModel  string         `yaml:"real_model"`
	// TakeoverSSIDs (production only) are existing Wi-Fi networks the maintainer handed
	// to UniFi: the service creates site-level copies once the Mist organisation
	// template no longer serves them (AGENTS.md 2026-12-07, D-122).
	TakeoverSSIDs []string `yaml:"takeover_ssids"`
	// Identity and DeviceMAC: as for the switch. DeviceMAC defaults to
	// sources.mist.ap_mac and must equal it when both are set.
	Identity  string `yaml:"identity"`
	DeviceMAC string `yaml:"device_mac"`
}

// SwitchDeviceMAC is the real switch's MAC when the switch persona is to use
// it as its identity (personas.switch.identity: device); ok is false otherwise.
func (c *Config) SwitchDeviceMAC() (string, bool) {
	if c.Personas.Switch.Identity != "device" {
		return "", false
	}
	if m, ok := model.NormalizeMAC(c.Personas.Switch.DeviceMAC); ok {
		return m, true
	}
	return model.NormalizeMAC(c.Sources.Mist.SwitchMAC)
}

// APDeviceMAC is the same for the access point persona.
func (c *Config) APDeviceMAC() (string, bool) {
	if c.Personas.AP.Identity != "device" {
		return "", false
	}
	if m, ok := model.NormalizeMAC(c.Personas.AP.DeviceMAC); ok {
		return m, true
	}
	return model.NormalizeMAC(c.Sources.Mist.APMAC)
}

type Sources struct {
	AOSCX Source `yaml:"aoscx"`
	Mist  Source `yaml:"mist"`
	// Devices is the list form: one typed entry per real device. It is
	// converted onto the two slots above when the file is read (see
	// normalizeDevices), so the rest of the service sees one shape. The slots
	// remain valid on their own; a file may use one form, not both.
	Devices []Device `yaml:"devices"`
	// Other holds the devices of a type this package does not know: a connector
	// registered by cmd/controller-sidecar (docs/25). It is filled from Devices at load;
	// whether the type is registered is checked where the connector is built.
	Other []Device `yaml:"-"`
}

// Device is one entry of sources.devices.
type Device struct {
	// Type is "aoscx" (a switch read directly), "mist-ap" (an AP read through
	// the Mist cloud), "mist-switch" (a switch read through Mist), or the name of
	// any other registered connector.
	Type   string `yaml:"type"`
	Source `yaml:",inline"`
	// Settings are the connector's own keys, passed to it by name. Only a
	// connector outside the built-in three reads them.
	Settings map[string]string `yaml:"settings"`
	// PollSeconds is how often this device is read, for a registered connector
	// only (the built-in three use polling.*). 0 means the default: the
	// polling.* value for its kind of device.
	PollSeconds int `yaml:"poll_seconds"`
}

// PollSeconds is the poll interval of the registered connector of this type:
// its own poll_seconds when set, otherwise fallback.
func (s Sources) PollSeconds(typ string, fallback int) int {
	for _, d := range s.Other {
		if d.Type == typ && d.PollSeconds > 0 {
			return d.PollSeconds
		}
	}
	return fallback
}

var deviceTypeName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// DeviceTypes are the types sources.devices accepts today.
var DeviceTypes = []string{"aoscx", "mist-ap", "mist-switch"}

type Source struct {
	Enabled           bool   `yaml:"enabled"`
	BaseURL           string `yaml:"base_url"`
	APIVersion        string `yaml:"api_version"`
	SiteID            string `yaml:"site_id"`
	CredentialRef     string `yaml:"credential_ref"`
	AllowHTTPMutation bool   `yaml:"allow_http_mutations"`

	// AOS-CX only.
	Username string `yaml:"username"` // non-secret; the password is the first line of credential_ref's file
	CAFile   string `yaml:"ca_file"`  // PEM trust anchor for the switch's certificate; verification is never disabled
	// PinnedCertSHA256 trusts exactly one switch certificate by SHA-256
	// fingerprint, for AOS-CX's default self-signed certificate, which has no
	// SANs and so cannot pass name verification (docs/10 D-045). Only that exact
	// leaf, inside its validity period, is accepted. Mutually exclusive with ca_file.
	PinnedCertSHA256 string `yaml:"pinned_cert_sha256"`
	// SessionLogin must be true to use AOS-CX. It acknowledges that the only
	// non-GET requests ever sent are POST .../login and POST .../logout
	// (docs/10 D-024). There is no token alternative in the HPE docs.
	SessionLogin bool `yaml:"session_login"`

	// Mist only.
	APMAC string `yaml:"ap_mac"` // the AP47 to report; clients are filtered to it
	// SwitchMAC is the switch Mist already monitors, when its port state is
	// read through Mist instead of directly from the switch. Optional.
	SwitchMAC string `yaml:"switch_mac"`
}

type Polling struct {
	AOSCXSeconds int  `yaml:"aoscx_seconds"`
	MistSeconds  int  `yaml:"mist_seconds"`
	BackoffOn429 bool `yaml:"backoff_on_429"`
}

type Telemetry struct {
	// ClientInsights reports the real devices' client view to the controller:
	// the CX's MAC table and LLDP neighbours as the emulated switch's
	// mac_table and lldp_table, and the AP's clients with their radio details.
	// DEFAULT ON when a live source is configured: it is the point of the
	// project (UniFi lines clients up with the gateway only if the devices
	// report them). Set false to opt out.
	ClientInsights *bool `yaml:"client_insights"`
	// IncludeRealClientNames also copies client hostnames and IP addresses.
	// DEFAULT ON for the same reason; set false to opt out.
	IncludeRealClientNames *bool `yaml:"include_real_client_names"`
	RedactSensitiveFields  bool  `yaml:"redact_sensitive_log_fields"`
	// JoinAPToSwitch shows the real access point on the switch's port under the
	// AP persona's virtual MAC (MAC table and LLDP), so the controller sees the
	// adopted AP plugged into that port instead of an unknown client. DEFAULT ON
	// when both devices are shown; set false to opt out.
	JoinAPToSwitch *bool `yaml:"join_ap_to_switch"`
	// UplinkChassisMAC lists the real switch's base MAC as a second interface of
	// the switch persona, so a real UniFi device upstream of it (a gateway) is
	// shown with its port number in the topology instead of "undefined". The
	// controller keeps that MAC on the persona's record until the persona is
	// forgotten and adopted again. DEFAULT OFF: seen to work with synthetic devices on an isolated
	// controller only (docs/11, 2026-12-09); what a controller does when it also
	// holds that MAC as a client is not observed.
	UplinkChassisMAC bool `yaml:"uplink_chassis_mac"`
	// APDeviceMAC does the same for the access point persona: the real access
	// point's MAC (the AP source's) is listed as a second interface, the
	// persona's identity stays virtual. DEFAULT OFF and not observed on any
	// controller: whether a controller attaches that MAC to an access point as
	// it does to a switch is the question (docs/34, way B).
	APDeviceMAC bool `yaml:"ap_device_mac"`
	// APAddressFromSource makes the access point persona report the address its
	// source (Mist) has for the access point, and follow it, instead of the
	// configured service.ap_ip (issue #2). DEFAULT OFF since issue #3: on a
	// controller that also sees the real access point as a client, a persona
	// reporting that address raised a CLIENT_IP_CONFLICT alarm.
	APAddressFromSource bool `yaml:"ap_address_from_source"`
	// RealAddress says when a persona reports its device's real address
	// (service.device_ip, service.ap_ip or the source's) instead of a
	// placeholder (issue #3):
	//   "safe" (default): only once the persona has been connected, with the
	//     real MAC attached to it (personas.<role>.identity: device, or
	//     uplink_chassis_mac / ap_device_mac), for RealAddressHoldMinutes. A
	//     persona without one of those keeps the placeholder.
	//   "always": from the start, as before 0.3.0. Only for a controller that
	//     cannot see the real devices (an isolated one).
	//   "never": the placeholder for good.
	RealAddress string `yaml:"real_address"`
	// RealAddressHoldMinutes is the wait in "safe" (default 15). The client
	// record for the real device left a production controller about five
	// minutes after the MAC was attached (docs/11, 2026-12-09).
	RealAddressHoldMinutes int `yaml:"real_address_hold_minutes"`
}

// RealAddressMode is RealAddress with its default.
func (t Telemetry) RealAddressMode() string {
	if t.RealAddress == "" {
		return "safe"
	}
	return t.RealAddress
}

// RealAddressHold is the wait before a persona reports its real address in mode "safe".
func (t Telemetry) RealAddressHold() time.Duration {
	if t.RealAddressHoldMinutes <= 0 {
		return 15 * time.Minute
	}
	return time.Duration(t.RealAddressHoldMinutes) * time.Minute
}

// JoinAP reports whether the AP is joined to the switch topology (the default).
func (t Telemetry) JoinAP() bool { return t.JoinAPToSwitch == nil || *t.JoinAPToSwitch }

// Insights reports whether client insight is on (the default).
func (t Telemetry) Insights() bool { return t.ClientInsights == nil || *t.ClientInsights }

// Names reports whether client hostnames and IPs are included (the default).
func (t Telemetry) Names() bool {
	return t.Insights() && (t.IncludeRealClientNames == nil || *t.IncludeRealClientNames)
}

// nativePort is the shape of a real port name in the switch's own naming:
// member/slot/port (AOS-CX), the plain name an ArubaOS-Switch uses ("25", "A1"),
// or an interface name with a slashed port number ("GigabitEthernet1/0/25", as
// the hp1910 connector reports it). Whether the switch has such a port is
// checked against its port map when the service starts.
var nativePort = regexp.MustCompile(`^(\d+/\d+/\d+|[A-Za-z]?\d+|[A-Za-z][A-Za-z-]*\d+(/\d+){1,3})$`)

// Poll-interval floors. These are conservative project choices, NOT vendor
// quotas (vendor quotas are unverified; docs/04 says validate them).
const (
	MinAOSCXSeconds = 20
	MinMistSeconds  = 30
	// MinDevicePollSeconds is the floor of a registered connector's own
	// poll_seconds. It is the default inform interval: a device read more often
	// than its persona reports gains nothing, and a small switch's agent is
	// spared the walks.
	MinDevicePollSeconds = 10
)

// Switch models the project allows as personas (docs/03, D-004..D-006).
// ECS-24S-PoE is deliberately absent (D-006).
var allowedSwitchModels = map[string]bool{
	"EAV-XG-24-PoE":       true,
	"USW-EnterpriseXG-24": true,
}

// IsAuto reports whether a persona setting asks for automatic selection: the
// persona is then chosen from the hardware the tool actually finds (see
// internal/catalog), which is the default. A named persona is an override.
func IsAuto(model string) bool { return model == "" || model == "auto" }

// Load parses strictly (unknown keys are errors) and validates.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

func Parse(b []byte) (*Config, error) {
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("config: parse: %w", err)
	}
	if err := c.Sources.normalizeDevices(); err != nil {
		return nil, err
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// OneOfEach is what to do about a second switch or access point: said wherever
// one is refused.
const OneOfEach = "One instance of the service serves one switch and one access point. For a further device run a further instance: its own config with that device, its own state directory (-state-dir; in a container its own volume) and its own health port (-metrics-addr, or SIDECAR_METRICS_ADDR). See \"More than one switch or access point\" in docs/22-container.md"

// normalizeDevices converts the list form onto the fixed slots. This release
// serves one switch and one AP, so a second device of any type is refused with
// a plain message rather than silently ignored.
func (s *Sources) normalizeDevices() error {
	if len(s.Devices) == 0 {
		return nil
	}
	if s.AOSCX.Enabled || s.Mist.Enabled || s.AOSCX.BaseURL != "" || s.Mist.BaseURL != "" {
		return errors.New("config: sources.devices cannot be combined with sources.aoscx / sources.mist: use one form")
	}
	seen := map[string]bool{}
	var mistSet bool
	for i, d := range s.Devices {
		where := fmt.Sprintf("sources.devices[%d]", i)
		known := false
		for _, t := range DeviceTypes {
			known = known || t == d.Type
		}
		if !known && !deviceTypeName.MatchString(d.Type) {
			return fmt.Errorf("config: %s: type %q must be one of %s, or the lowercase name of a registered connector", where, d.Type, strings.Join(DeviceTypes, ", "))
		}
		if seen[d.Type] {
			return fmt.Errorf("config: %s: a second %q device. %s", where, d.Type, OneOfEach)
		}
		seen[d.Type] = true
		if d.PollSeconds != 0 && known {
			return fmt.Errorf("config: %s: poll_seconds is for a connector of another type; %q is polled at polling.*", where, d.Type)
		}
		if d.PollSeconds != 0 && d.PollSeconds < MinDevicePollSeconds {
			return fmt.Errorf("config: %s: poll_seconds %d below floor %d", where, d.PollSeconds, MinDevicePollSeconds)
		}
		if !known {
			s.Other = append(s.Other, d)
			continue
		}
		if len(d.Settings) > 0 {
			return fmt.Errorf("config: %s: settings are for a connector of another type; %q takes the named fields", where, d.Type)
		}
		switch d.Type {
		case "aoscx":
			s.AOSCX = d.Source
		case "mist-ap", "mist-switch":
			if mistSet && (s.Mist.BaseURL != d.BaseURL || s.Mist.SiteID != d.SiteID || s.Mist.CredentialRef != d.CredentialRef) {
				return fmt.Errorf("config: %s: mist-ap and mist-switch must share base_url, site_id and credential_ref (one Mist connection)", where)
			}
			if !mistSet {
				s.Mist = d.Source
				mistSet = true
			}
			if d.Type == "mist-ap" {
				s.Mist.APMAC = d.APMAC
			} else {
				s.Mist.SwitchMAC = d.SwitchMAC
			}
			s.Mist.Enabled = s.Mist.Enabled || d.Enabled
		}
	}
	return nil
}

// Validate returns every problem found, not just the first.
var pinFingerprint = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

func (c *Config) Validate() error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf("config: "+f, a...)) }

	if c.Mode != "research" && c.Mode != "lab" && c.Mode != "production" {
		bad("mode %q not allowed: use \"production\" (your real controller), \"lab\" (a test controller) or \"research\"", c.Mode)
	}
	if !c.ReadOnly {
		bad("read_only must be true in v1")
	}
	if c.Controller.ProductionControllerAllow {
		bad("controller.production_controller_allowed must be false (M4 needs explicit approval and a separate change)")
	}
	if c.Production() && (c.LabOwned.CXSerial != "" || c.LabOwned.APReconcileBaseline || len(c.LabOwned.CXMgmtVLANs) > 0) {
		bad("mode production never uses lab_owned settings: the wide lab scope is for a spare switch only")
	}
	if k := c.Controller; k.APIURL != "" {
		if !c.Production() {
			bad("controller.api_url is only used in mode production (the persona rename); remove it in other modes")
		}
		if u, err := url.Parse(k.APIURL); err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
			bad("controller.api_url must be https://<controller-address> with no credentials")
		}
		if !strings.HasPrefix(k.APIKeyRef, "file:") {
			bad("controller.api_key_ref must be file:<path> (a 0600 file holding a Network API key) when controller.api_url is set")
		}
		if k.APIPinnedCertSHA != "" && k.APICAFile != "" {
			bad("controller.api_pinned_cert_sha256 and api_ca_file are mutually exclusive")
		}
		if k.APIPinnedCertSHA != "" && !pinFingerprint.MatchString(strings.NewReplacer(":", "", " ", "", "-", "").Replace(strings.TrimSpace(k.APIPinnedCertSHA))) {
			bad("controller.api_pinned_cert_sha256 must be a SHA-256 fingerprint: 64 hex characters")
		}
	} else if k.APIKeyRef != "" || k.APIPinnedCertSHA != "" || k.APICAFile != "" || k.Site != "" {
		bad("controller.api_key_ref, site and the certificate settings do nothing without controller.api_url")
	}
	c.validateIdentity(bad)
	switch c.Telemetry.RealAddress {
	case "", "safe", "always", "never":
	default:
		bad("telemetry.real_address %q must be \"safe\", \"always\" or \"never\"", c.Telemetry.RealAddress)
	}
	if m := c.Telemetry.RealAddressHoldMinutes; m < 0 || m > 1440 {
		bad("telemetry.real_address_hold_minutes must be between 1 and 1440")
	}
	if len(c.Personas.AP.TakeoverSSIDs) > 0 {
		if !c.Production() {
			bad("personas.ap.takeover_ssids is only used in mode production")
		}
		if len(c.Personas.AP.TakeoverSSIDs) > 8 {
			bad("personas.ap.takeover_ssids lists more than 8 networks: name only the ones you mean to hand to UniFi")
		}
		for _, n := range c.Personas.AP.TakeoverSSIDs {
			if n == "" || len(n) > 32 || strings.TrimSpace(n) != n {
				bad("personas.ap.takeover_ssids: %q is not a usable Wi-Fi network name (1 to 32 characters, no leading or trailing space)", n)
			}
		}
	}
	if c.Controller.Discovery {
		bad("controller.discovery must be false: use a directed inform URL, no broadcasts (docs/07 M4)")
	}
	if u, err := url.Parse(c.Controller.InformURL); err != nil || u.Host == "" ||
		(u.Scheme != "http" && u.Scheme != "https") || u.User != nil || !strings.HasSuffix(u.Path, "/inform") {
		bad("controller.inform_url must be http(s)://host[:port]/inform with no credentials")
	}
	if !IsAuto(c.Personas.Switch.UnifiModel) && !allowedSwitchModels[c.Personas.Switch.UnifiModel] {
		bad("personas.switch.unifi_model %q not allowed (EAV-XG-24-PoE or USW-EnterpriseXG-24; ECS-24S-PoE rejected by D-006)", c.Personas.Switch.UnifiModel)
	}
	for _, h := range c.Controller.ProductionHosts {
		if h == "" || strings.ContainsAny(h, "/ \t:@?#") && net.ParseIP(h) == nil {
			bad("controller.production_hosts entry %q must be a bare host name or IP address", h)
		}
	}
	for _, p := range c.Personas.Switch.UplinkPorts {
		if !nativePort.MatchString(p) {
			bad("personas.switch.uplink_ports entry %q must look like 1/1/25 (AOS-CX), 25 (ArubaOS-Switch) or GigabitEthernet1/0/25 (HP 1910)", p)
		}
	}
	for _, o := range c.Personas.Switch.PortOverrides {
		if o.From < 1 || o.To < o.From || (o.Media == "" && o.SpeedCaps == 0) {
			bad("personas.switch.port_overrides entry %+v needs 1 <= from <= to and a media or speed_caps", o)
		}
	}
	if fb := c.Personas.Switch.FallbackModel; fb != "" && !allowedSwitchModels[fb] {
		bad("personas.switch.fallback_model %q not allowed", fb)
	}
	if !IsAuto(c.Personas.AP.UnifiModel) && c.Personas.AP.UnifiModel != "E7" && c.Personas.AP.UnifiModel != "U6-Enterprise" {
		bad("personas.ap.unifi_model %q not allowed (E7 or U6-Enterprise)", c.Personas.AP.UnifiModel)
	}

	restVersion := regexp.MustCompile(`^v\d+\.\d+$`)
	checkSource := func(name string, s Source, mist bool) {
		if s.AllowHTTPMutation {
			bad("sources.%s.allow_http_mutations must be false in v1", name)
		}
		if !s.Enabled {
			return
		}
		u, err := url.Parse(s.BaseURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			bad("sources.%s.base_url must be https with no credentials (certificate validation is mandatory)", name)
		}
		if !strings.HasPrefix(s.CredentialRef, "file:") || len(s.CredentialRef) == len("file:") {
			bad("sources.%s.credential_ref must be \"file:<path>\"; inline secrets are rejected", name)
		}
		if mist {
			if s.SiteID == "" || strings.HasPrefix(s.SiteID, "REPLACE") {
				bad("sources.mist.site_id must be set explicitly when enabled (never assumed)")
			}
			if _, ok := model.NormalizeMAC(s.APMAC); !ok {
				bad("sources.mist.ap_mac must be the AP's MAC when enabled (clients are filtered to it)")
			}
			if s.SwitchMAC != "" {
				if _, ok := model.NormalizeMAC(s.SwitchMAC); !ok {
					bad("sources.mist.switch_mac must be a MAC address when set")
				}
			}
			if err == nil && !MistHostAllowed(u.Hostname()) {
				bad("sources.mist.base_url host %q is not an official Mist API host; the API token is only sent to those (see config.MistHosts)", u.Hostname())
			}
			return
		}
		if s.Username == "" {
			bad("sources.aoscx.username must be set when enabled")
		}
		if !s.SessionLogin {
			bad("sources.aoscx.session_login must be true: AOS-CX REST has no token auth, so POST login/logout are the only non-GET requests ever sent (docs/10 D-024)")
		}
		if s.PinnedCertSHA256 != "" {
			if s.CAFile != "" {
				bad("sources.aoscx.pinned_cert_sha256 and ca_file are mutually exclusive: choose one way to trust the switch certificate")
			}
			if !pinFingerprint.MatchString(strings.NewReplacer(":", "", " ", "", "-", "").Replace(strings.TrimSpace(s.PinnedCertSHA256))) {
				bad("sources.aoscx.pinned_cert_sha256 must be a SHA-256 fingerprint: 64 hex characters, optionally colon-separated")
			}
		}
		if !restVersion.MatchString(s.APIVersion) {
			bad("sources.aoscx.api_version must be an explicit REST version like \"v10.18\"; \"discover\" is not implemented")
		}
	}
	checkSource("aoscx", c.Sources.AOSCX, false)
	checkSource("mist", c.Sources.Mist, true)

	if c.Polling.AOSCXSeconds < MinAOSCXSeconds {
		bad("polling.aoscx_seconds %d below floor %d", c.Polling.AOSCXSeconds, MinAOSCXSeconds)
	}
	if c.Polling.MistSeconds < MinMistSeconds {
		bad("polling.mist_seconds %d below floor %d", c.Polling.MistSeconds, MinMistSeconds)
	}
	if !c.Polling.BackoffOn429 {
		bad("polling.backoff_on_429 must be true")
	}
	if !c.Telemetry.RedactSensitiveFields {
		bad("telemetry.redact_sensitive_log_fields must be true")
	}
	return errors.Join(errs...)
}

// MistHosts are the official Mist API hosts, from the servers list of the Mist
// OpenAPI spec (mistsys/mist_openapi 2610.1.0, retrieved 2026-11-13). The API
// token is only ever sent to one of these, so a typo or a hostile config
// cannot leak it elsewhere. Extend this list when Mist adds regions.
var MistHosts = []string{
	"api.mist.com", "api.gc1.mist.com", "api.ac2.mist.com", "api.gc2.mist.com",
	"api.gc4.mist.com", "api.eu.mist.com", "api.gc3.mist.com", "api.ac6.mist.com",
	"api.gc6.mist.com", "api.ac5.mist.com", "api.gc5.mist.com", "api.gc7.mist.com",
}

func MistHostAllowed(host string) bool {
	host = strings.ToLower(host)
	for _, h := range MistHosts {
		if h == host {
			return true
		}
	}
	return false
}

// IsDocumentationIP reports whether ip is in a range reserved for documentation
// (RFC 5737), which no real device can have.
func IsDocumentationIP(ip string) bool {
	a := net.ParseIP(strings.TrimSpace(ip)).To4()
	if a == nil {
		return false
	}
	for _, p := range [][3]byte{{192, 0, 2}, {198, 51, 100}, {203, 0, 113}} {
		if a[0] == p[0] && a[1] == p[1] && a[2] == p[2] {
			return true
		}
	}
	return false
}

// validateIdentity checks personas.<role>.identity and device_mac (D-126).
func (c *Config) validateIdentity(bad func(string, ...any)) {
	unicast := func(m string) bool { return identity.ValidateDeviceMAC(m) == nil }
	check := func(role, mode, deviceMAC string, mac func() (string, bool), fallback string) string {
		switch mode {
		case "", "auto", "virtual":
			if deviceMAC != "" {
				bad("personas.%s.device_mac does nothing without personas.%s.identity: device", role, role)
			}
			return ""
		case "device":
		default:
			bad("personas.%s.identity %q must be \"auto\", \"virtual\" or \"device\"", role, mode)
			return ""
		}
		if deviceMAC != "" {
			if _, ok := model.NormalizeMAC(deviceMAC); !ok {
				bad("personas.%s.device_mac must be a MAC address", role)
				return ""
			}
		}
		m, ok := mac()
		if !ok {
			bad("personas.%s.identity: device needs the real device's MAC: set personas.%s.device_mac%s", role, role, fallback)
			return ""
		}
		if !unicast(m) {
			bad("personas.%s.device_mac must be a device's own unicast MAC", role)
			return ""
		}
		return m
	}
	if len(c.Personas.Hypervisors) > MaxHypervisors {
		bad("personas.hypervisors has %d entries; at most %d", len(c.Personas.Hypervisors), MaxHypervisors)
	}
	names, ports, hosts := map[string]bool{}, map[string]bool{}, map[string]bool{}
	guests, upstreams := map[string]bool{}, map[string]bool{}
	for i, h := range c.Personas.Hypervisors {
		port, name := strings.TrimSpace(h.SwitchPort), strings.ToLower(h.Name)
		switch {
		case !hypervisorName.MatchString(h.Name):
			bad("personas.hypervisors[%d].name must be 1 to 32 letters, digits, spaces, dots, dashes or underscores, starting with a letter or digit", i)
		case names[name]:
			bad("personas.hypervisors[%d].name is used twice", i)
		}
		switch {
		case h.BelowUpstream():
			up, ok := model.NormalizeMAC(h.UpstreamMAC)
			at := fmt.Sprintf("%s#%d", up, h.UpstreamPort)
			switch {
			case h.SwitchPort != "":
				bad("personas.hypervisors[%d] has both switch_port and upstream_mac/upstream_port/guest_macs: a hypervisor is on a port of the switch, or below a port of another UniFi device", i)
			case !ok || !unicast(up):
				bad("personas.hypervisors[%d].upstream_mac must be the MAC of the UniFi device the hypervisor is cabled to", i)
			case h.UpstreamPort < 1 || h.UpstreamPort > 255:
				bad("personas.hypervisors[%d].upstream_port must be the number of that device's port, 1 to 255", i)
			case upstreams[at]:
				bad("personas.hypervisors[%d].upstream_port is used twice: one hypervisor per port", i)
			case h.SyntheticLLDPRow:
				bad("personas.hypervisors[%d].synthetic_lldp_row has no meaning with upstream_mac: the switch persona is not that device", i)
			case len(h.GuestMACs) == 0:
				bad("personas.hypervisors[%d].guest_macs must list the MACs that belong to this hypervisor: nothing is read from it, and the switch cannot tell them from the rest of the network behind its uplink", i)
			case len(h.GuestMACs) > MaxHypervisorGuests:
				bad("personas.hypervisors[%d].guest_macs has %d entries; at most %d", i, len(h.GuestMACs), MaxHypervisorGuests)
			}
			upstreams[at] = true
			for _, g := range h.GuestMACs {
				m, ok := model.NormalizeMAC(g)
				switch {
				case !ok || !unicast(m):
					bad("personas.hypervisors[%d].guest_macs: every entry must be a unicast MAC address", i)
				case guests[m]:
					bad("personas.hypervisors[%d].guest_macs: an address is listed twice", i)
				case m == up:
					bad("personas.hypervisors[%d].guest_macs: the upstream device is not a guest", i)
				}
				guests[m] = true
			}
		case port == "" || port != h.SwitchPort:
			bad("personas.hypervisors[%d].switch_port must be the switch's name for the port the hypervisor is on (or give upstream_mac, upstream_port and guest_macs)", i)
		case ports[port]:
			bad("personas.hypervisors[%d].switch_port is used twice: one hypervisor per port", i)
		}
		for _, u := range c.Personas.Switch.UplinkPorts {
			if u == port {
				bad("personas.hypervisors[%d].switch_port %q is listed in personas.switch.uplink_ports: a hypervisor persona is never attached to an uplink of the switch", i, port)
			}
		}
		if h.UnifiModel != "" && !hypervisorModel.MatchString(h.UnifiModel) {
			bad("personas.hypervisors[%d].unifi_model must be a UniFi model code such as %s", i, DefaultHypervisorModel)
		}
		if h.HostMAC != "" {
			m, ok := model.NormalizeMAC(h.HostMAC)
			switch {
			case !ok || !unicast(m):
				bad("personas.hypervisors[%d].host_mac must be the host's own unicast MAC address", i)
			case hosts[m]:
				bad("personas.hypervisors[%d].host_mac is used twice", i)
			}
			hosts[m] = true
		}
		names[name] = true
		if port != "" {
			ports[port] = true
		}
	}
	sw := check("switch", c.Personas.Switch.Identity, c.Personas.Switch.DeviceMAC, c.SwitchDeviceMAC, " (or sources.mist.switch_mac for a switch read through Mist)")
	ap := check("ap", c.Personas.AP.Identity, c.Personas.AP.DeviceMAC, c.APDeviceMAC, " (or sources.mist.ap_mac)")
	if ap != "" {
		if src, ok := model.NormalizeMAC(c.Sources.Mist.APMAC); ok && src != ap {
			bad("personas.ap.device_mac differs from sources.mist.ap_mac: they are the same access point")
		}
	}
	if sw != "" && sw == ap {
		bad("personas.switch and personas.ap resolve to the same device MAC")
	}
}
