package inform

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Session is the device-side inform protocol state machine. It holds the
// mutable adoption state and reports the inform payload; it does no I/O, holds
// no lock, and runs no goroutine. A consumer (the emulator, or a C port) drives
// it: build a payload, POST it, feed the reply to Apply, repeat. Not safe for
// concurrent use — the caller serializes access.
type Session struct {
	desc      Descriptor
	macHeader [6]byte

	key        string
	cfgversion string
	adopted    bool
	useAESGCM  bool
	informURL  string
	setstate   map[string]json.RawMessage
	bootTime   time.Time

	// controller-sidecar: optional live telemetry overlay (see telemetry.go).
	telemetry *Telemetry

	// controller-sidecar: the payload of the most recent EncodeInform.
	lastPayload []byte

	// controller-sidecar: optional policy deciding whether a controller-supplied
	// inform URI may be adopted (nil = upstream behaviour, accept any).
	uriAllowed func(string) bool
}

// NewSession starts a device on the default adoption key, pending, informing at
// informURL. now seeds the uptime clock (uptime = later now - bootTime).
func NewSession(desc Descriptor, informURL string, now time.Time) *Session {
	s := &Session{
		desc:       desc,
		key:        DefaultKey,
		cfgversion: "0",
		informURL:  informURL,
		bootTime:   now,
	}
	s.macHeader = macHeader(desc.MAC)
	return s
}

func (s *Session) AuthKey() string { return s.key }

// LastPayload returns the plaintext JSON payload of the most recent
// EncodeInform (controller-sidecar addition, for capture). It contains the adoption
// key (x_authkey): callers must sanitize before storing or sharing it.
func (s *Session) LastPayload() []byte { return s.lastPayload }
func (s *Session) InformURL() string   { return s.informURL }
func (s *Session) Adopted() bool       { return s.adopted }

// MarkConfigStale makes the next informs report cfgversion "0" until the controller
// answers with a setparam carrying its own, which makes it re-send the configuration.
func (s *Session) MarkConfigStale() { s.cfgversion = "0" }
func (s *Session) UseAESGCM() bool  { return s.useAESGCM }

// EncodeInform builds the current payload and encrypts it in the negotiated
// mode (AES-GCM once the controller enabled it, AES-CBC before).
func (s *Session) EncodeInform(now time.Time) ([]byte, error) {
	payload := s.BuildPayload(now)
	s.lastPayload = payload // controller-sidecar: for evidence capture (LastPayload)
	pkt := &Packet{MAC: s.macHeader, Payload: payload}
	if s.useAESGCM {
		return pkt.EncodeGCM(s.key)
	}
	return pkt.Encode(s.key)
}

// EncodeNotif builds a notification inform (inform_as_notif) carrying one event
// payload, encrypted like a regular inform.
func (s *Session) EncodeNotif(now time.Time, event map[string]any) ([]byte, error) {
	// Built on the full regular payload, the shape proven to be accepted by 11.1.61
	// (the test-bed record, 2026-12-07: a trimmed identity-only body was dropped with
	// "invalid inform_ip null"), with the notification keys added.
	var m map[string]any
	if err := json.Unmarshal(s.BuildPayload(now), &m); err != nil {
		return nil, err
	}
	m["inform_as_notif"], m["notif_reason"], m["notif_payload"] = true, "event", event
	payload, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	pkt := &Packet{MAC: s.macHeader, Payload: payload}
	if s.useAESGCM {
		return pkt.EncodeGCM(s.key)
	}
	return pkt.Encode(s.key)
}

// BuildPayload renders the inform payload for the session's current state: a
// sparse pending shape before adoption, the full per-type shape after, with any
// provisioned config received via setstate merged over the top. now supplies
// uptime and the wall-clock timestamp so the output is deterministic for a
// fixed clock.
func (s *Session) BuildPayload(now time.Time) []byte {
	uptime := int64(now.Sub(s.bootTime).Seconds())
	m := map[string]any{
		"mac":            s.desc.MAC,
		"serial":         s.desc.Serial,
		"model":          s.desc.Model,
		"model_display":  s.desc.ModelDisplay,
		"version":        s.desc.Version,
		"ip":             s.desc.IP,
		"hostname":       s.desc.Hostname,
		"inform_url":     s.informURL,
		"uptime":         uptime,
		"time":           now.Unix(),
		"cfgversion":     s.cfgversion,
		"x_authkey":      s.key,
		"default":        !s.adopted,
		"_default_key":   !s.adopted,
		"state":          1,
		"fw_caps":        s.desc.FWCaps,
		"isolated":       false,
		"locating":       false,
		"selfrun_beacon": true,
	}
	// A device that runs the UDAPI config plane reports its schema version
	// and capability bitmap on every inform, adopted or not. Both keys go
	// out together, from the one condition: for a device on firmware
	// >= 4.1.0 that reports no udapi_version the controller skips its
	// entire capability-update pass ("Skip updating capability for device
	// [..] due to empty udapi_version" in server.log) and stores none of
	// fw_caps, hw_caps, switch_caps or udapi_caps — so a bitmap sent alone
	// is silently dropped and the device looks less capable than before.
	//
	// Which models have it is a per-model fact from Ubiquiti's published
	// matrix, carried by the caller in Descriptor.UDAPIVersion/UDAPICaps,
	// not a property of the type: of the gateways that adopt by inform only
	// UXG-Enterprise has UDAPI routing, and the USG line has no UDAPI at
	// all. The controller offers every claimed capability against the
	// device, so claiming one it cannot service is the worse lie.
	if s.desc.UDAPIVersion != "" {
		m["udapi_version"] = map[string]any{"version": s.desc.UDAPIVersion}
		m["udapi_caps"] = s.desc.UDAPICaps
	}
	if s.desc.SwitchCaps != nil && s.desc.Type == "usw" {
		m["switch_caps"] = s.desc.SwitchCaps // EXPERIMENTAL, off unless the caller sets it
	}
	if s.adopted {
		// Device-side state 4 means managed/adopted; it is not the same
		// state enum as stat/device. OpenUniFi sends 4 for every adopted
		// inform, and newer UOS requires it to finish post-upgrade
		// provisioning. The controller's REST document settles at state 1.
		m["state"] = 4
		m["bootrom_version"] = "unknown"
		m["sys_stats"] = map[string]any{
			"cpu": 1.5, "mem_total": 134217728, "mem_used": 67108864, "mem_buffer": 16777216,
		}
		switch s.desc.Type {
		case "ugw", "uxg":
			m["system-stats"] = map[string]any{
				"cpu": "1.5", "mem": "50.0", "uptime": strconv.FormatInt(uptime, 10),
			}
			m["config_network_wan"] = map[string]any{"type": "dhcp"}
			m["netmask"] = "255.255.255.0"
			m["uplink"] = map[string]any{
				"name": "eth0", "num_port": 1,
				"ip": s.desc.IP, "mac": s.desc.MAC,
				"type": "wire", "up": true,
				"speed": 1000, "max_speed": 1000, "full_duplex": true,
				"rx_bytes": 0, "tx_bytes": 0,
			}
		case "usw":
			m["port_table"] = portTable(s.desc)
			m["ethernet_table"] = ethernetTable(s.desc)
		case "uap":
			m["radio_table"] = radioTable(s.desc)
			// 11.1.61 hides the 6 GHz row of the device card, Air Stats and the radio
			// settings unless the AP reports this top-level flag (the test-bed record decompile).
			if hasRadio(s.desc, "6e") {
				m["support_wifi6e"] = true
			}
			m["radio_table_stats"] = radioTableStats(s.desc)
			m["vap_table"] = vapTable(s.desc)
			m["ethernet_table"] = ethernetTable(s.desc)
			m["port_table"] = portTable(s.desc)
		}
	}
	// Echo back provisioned config the controller pushed via setstate.
	for k, v := range s.setstate {
		m[k] = v
	}
	// controller-sidecar: overlay observed state last, so it wins over both the
	// static defaults and any controller-echoed table.
	s.applyTelemetry(m)
	b, err := json.Marshal(m)
	if err != nil {
		return nil // unreachable: only JSON-safe values above
	}
	return b
}

// informResponse is the controller's reply to an inform. mgmt_cfg is a single
// string of newline-separated k=v pairs, not a JSON object.
type informResponse struct {
	Type       string `json:"_type"`
	Cmd        string `json:"cmd"`
	Key        string `json:"key"`
	URI        string `json:"uri"`
	Interval   int    `json:"interval"`
	MgmtCfg    string `json:"mgmt_cfg"`
	Cfgversion string `json:"cfgversion"`
	Version    string `json:"version"` // upgrade target firmware version
	URL        string `json:"url"`     // upgrade image URL: NEVER fetched, only read for a version
}

// versionInURL pulls a firmware version out of an upgrade image URL when the
// command carries none, e.g. .../BZ.mt7621_6.6.65+15592.bin. The URL itself is
// never requested.
var versionInURL = regexp.MustCompile(`\d+\.\d+\.\d+(?:[.+-]\d+)?`)

// EffectKind names what Apply did, so a runtime can drive its own state and
// logging without re-parsing the reply.
type EffectKind int

const (
	EffectAdoptingViaSetAdopt EffectKind = iota // Text = new inform URL (may be "")
	EffectAdoptingViaMgmtCfg
	EffectFactoryReset
	EffectRebooted
	EffectUpgraded    // Text = target version, "" if none
	EffectInterval    // Interval carries the new inform interval
	EffectMgmtCfg     // Text = raw mgmt_cfg body
	EffectUnknownCmd  // Text = the ignored cmd
	EffectUnknownType // Text = the ignored _type
	EffectDecodeError // Text = the decode error

	// controller-sidecar addition (appended so upstream values keep their numbers).
	EffectInformURLRejected // Text = the controller-supplied URI the policy refused
)

// Effect is one thing Apply did. Text and Interval carry the kind's payload.
type Effect struct {
	Kind     EffectKind
	Text     string
	Interval time.Duration
}

// Apply advances the session by one controller reply and returns what changed.
// The key-rotation rule: a mgmt_cfg.authkey is adopted only while the device
// still holds the default key; once it holds a real key, later mgmt_cfg
// authkeys are ignored (the classic stuck-adopt-loop bug). A set-adopt command
// is authoritative and rotates unconditionally.
func (s *Session) Apply(now time.Time, body []byte) []Effect {
	var r informResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return []Effect{{Kind: EffectDecodeError, Text: err.Error()}}
	}
	switch r.Type {
	case "cmd":
		return s.applyCmd(now, r)
	case "setparam":
		return s.applySetparam(r)
	case "setstate":
		return s.applySetstate(body, r.Cfgversion)
	case "reboot":
		// controller-sidecar (the read-only commission, observed on a real 10.6.109 controller): a
		// restart from the controller arrives as a top-level _type "reboot"
		// (reboot_type "soft"), not as a cmd. Emulate the reboot like the cmd form.
		s.bootTime = now
		return []Effect{{Kind: EffectRebooted}}
	case "setdefault", "set-default":
		// Observed on a real 10.6.109 controller (lab tester, 2026-12-07): forgetting
		// a device answers its next inform with a TOP-LEVEL _type "setdefault".
		// Treat it exactly like the cmd form: drop the key and re-enter ADOPTING.
		return s.applyCmd(now, informResponse{Type: "cmd", Cmd: "setdefault"})
	case "noop":
		if r.Interval > 0 {
			return []Effect{{Kind: EffectInterval, Interval: time.Duration(r.Interval) * time.Second}}
		}
		return nil
	case "upgrade":
		// Emulate a flash-and-reboot: adopt the target version and restart
		// uptime, so the next inform completes the controller-held upgrade.
		return s.emulateUpgrade(now, r)
	default:
		return []Effect{{Kind: EffectUnknownType, Text: r.Type}}
	}
}

// emulateUpgrade is the whole of a firmware "upgrade" here: nothing is
// downloaded or flashed anywhere, the persona just adopts the target version
// and restarts its uptime so UniFi shows the device upgraded. The real CX / AP
// is never touched (owner, 2026-12-07: updates do nothing but update the
// version tag shown to UniFi).
func (s *Session) emulateUpgrade(now time.Time, r informResponse) []Effect {
	version := r.Version
	// 11.1.61 sends the literal "unknown" when it has no version of its own.
	if (version == "" || strings.EqualFold(version, "unknown")) && r.URL != "" {
		path := r.URL
		if u, err := url.Parse(r.URL); err == nil && u.Path != "" {
			path = u.Path // never let an IPv4 host look like a version
		}
		version = versionInURL.FindString(path)
	}
	if strings.EqualFold(version, "unknown") {
		version = ""
	}
	if version != "" {
		s.desc.Version = version
	}
	s.bootTime = now
	return []Effect{{Kind: EffectUpgraded, Text: version}}
}

func (s *Session) applyCmd(now time.Time, r informResponse) []Effect {
	switch r.Cmd {
	case "set-adopt", "adopt":
		if r.Key != "" {
			s.key = r.Key
		}
		var rejected []Effect
		if r.URI != "" {
			if s.uriAllowed != nil && !s.uriAllowed(r.URI) {
				// controller-sidecar: keep informing the URL we were given.
				rejected = []Effect{{Kind: EffectInformURLRejected, Text: r.URI}}
			} else {
				s.informURL = r.URI
			}
		}
		s.adopted = true
		return append([]Effect{{Kind: EffectAdoptingViaSetAdopt, Text: r.URI}}, rejected...)
	case "setdefault", "set-default":
		s.adopted = false
		s.key = DefaultKey
		s.cfgversion = "0"
		s.useAESGCM = false
		s.setstate = nil
		return []Effect{{Kind: EffectFactoryReset}}
	case "reboot":
		s.bootTime = now
		return []Effect{{Kind: EffectRebooted}}
	case "upgrade":
		return s.emulateUpgrade(now, r) // the cmd spelling of the same command
	default:
		return []Effect{{Kind: EffectUnknownCmd, Text: r.Cmd}}
	}
}

func (s *Session) applySetparam(r informResponse) []Effect {
	effects := []Effect{{Kind: EffectMgmtCfg, Text: r.MgmtCfg}}

	var cfgvers, authkey, useAESGCM string
	for _, line := range strings.Split(r.MgmtCfg, "\n") {
		line = strings.TrimSpace(line)
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "cfgversion":
			cfgvers = v
		case "authkey":
			authkey = v
		case "use_aes_gcm":
			useAESGCM = v
		}
	}
	if cfgvers != "" {
		s.cfgversion = cfgvers
	}
	// Rotate to the mgmt_cfg authkey only while still on the default key.
	if authkey != "" && authkey != DefaultKey && s.key == DefaultKey {
		s.key = authkey
		s.adopted = true
		effects = append(effects, Effect{Kind: EffectAdoptingViaMgmtCfg})
	}
	if useAESGCM != "" {
		if enabled, err := strconv.ParseBool(useAESGCM); err == nil {
			s.useAESGCM = enabled
		}
	}
	return effects
}

func (s *Session) applySetstate(body []byte, cfgversion string) []Effect {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return []Effect{{Kind: EffectDecodeError, Text: err.Error()}}
	}
	if cfgversion != "" {
		s.cfgversion = cfgversion
	}
	if s.setstate == nil {
		s.setstate = map[string]json.RawMessage{}
	}
	for _, k := range []string{"radio_table", "vap_table", "port_table", "port_overrides"} {
		if v, ok := raw[k]; ok {
			s.setstate[k] = v
		}
	}
	return nil
}
