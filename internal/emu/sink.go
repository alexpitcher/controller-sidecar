package emu

// controller-sidecar addition: a hook that hands the controller's provisioning
// message (_type "setstate", which carries port_overrides, port_table,
// radio_table and vap_table) to the caller. The emulator stays free of vendor
// code: the caller decides what, if anything, to do with it (structural test:
// emu cannot import vendor adapters).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

// SetstateSink receives every setstate reply for a device. Implementations
// must return quickly (hand the work to a goroutine): it is called from the
// device's inform loop. body is a private copy of the controller's JSON.
type SetstateSink interface {
	Setstate(mac string, body []byte)
}

// WithSetstateSink attaches a sink to every added device.
func WithSetstateSink(s SetstateSink) Option { return func(e *Emu) { e.sink = s } }

// SystemCfgSink is an optional extension of SetstateSink: a sink that also
// implements it receives the multiline system_cfg text of every setparam. Real
// 10.6.109 controllers deliver ALL configuration this way (the read-only commission, docs/15).
// The text can contain secrets (Wi-Fi keys, password hashes): implementations
// must never log or persist it whole.
type SystemCfgSink interface {
	SystemCfg(mac, text string)
}

// SetparamSink is an optional extension of SetstateSink: a sink that also
// implements it receives non-secret management settings from setparam replies
// (mgmt_cfg's led_enabled boolean when present, and top-level blocked_sta when
// present). Credentials in mgmt_cfg (authkey) are stripped here and never leave emu.
type SetparamSink interface {
	Setparam(mac string, ledEnabled *bool, blockedSta *string)
}

func parseMgmtLED(mgmt string) *bool {
	for _, line := range strings.Split(mgmt, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || k != "led_enabled" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true":
			b := true
			return &b
		case "false":
			b := false
			return &b
		}
	}
	return nil
}

func (d *device) deliverSetstate(body []byte) {
	if d.sink == nil {
		return
	}
	var h struct {
		Type       string  `json:"_type"`
		SystemCfg  string  `json:"system_cfg"`
		MgmtCfg    string  `json:"mgmt_cfg"`
		BlockedSta *string `json:"blocked_sta"`
	}
	if json.Unmarshal(body, &h) != nil {
		return
	}
	switch h.Type {
	case "setstate":
		d.sink.Setstate(d.spec.MAC, append([]byte(nil), body...))
	case "setparam":
		if h.SystemCfg != "" {
			if s, ok := d.sink.(SystemCfgSink); ok {
				s.SystemCfg(d.spec.MAC, h.SystemCfg)
			}
		}
		if s, ok := d.sink.(SetparamSink); ok {
			led := parseMgmtLED(h.MgmtCfg)
			if led != nil || h.BlockedSta != nil {
				s.Setparam(d.spec.MAC, led, h.BlockedSta)
			}
		}
	}
}

// ProvisionedConfig returns the provisioning the device currently holds (the
// last setstate keys, restored from the state store after a restart), so a
// caller can take a baseline before any new setstate arrives. Empty when none.
func (e *Emu) ProvisionedConfig(mac string) map[string]json.RawMessage {
	norm, err := normalizeMAC(mac)
	if err != nil {
		return nil
	}
	e.mu.Lock()
	d, ok := e.devices[norm]
	e.mu.Unlock()
	if !ok {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.session.State().Setstate
}

// AdoptionID identifies the device's current adoption: a digest of its MAC and
// the adoption key the controller issued, never the key itself. "" while the
// device is not adopted. The controller issues a new key at every adoption, so
// a device that was forgotten and adopted again has another id
// (controller-sidecar, issue #8: managed mode must not carry what it remembers
// of the controller's configuration across adoptions).
func (e *Emu) AdoptionID(mac string) string {
	norm, err := normalizeMAC(mac)
	if err != nil {
		return ""
	}
	e.mu.Lock()
	d, ok := e.devices[norm]
	e.mu.Unlock()
	if !ok {
		return ""
	}
	d.mu.Lock()
	st := d.session.State()
	d.mu.Unlock()
	if !st.Adopted || st.Key == "" || st.Key == inform.DefaultKey {
		return ""
	}
	sum := sha256.Sum256([]byte("controller-sidecar/adoption/v1\x00" + norm + "\x00" + st.Key))
	return hex.EncodeToString(sum[:8])
}

// CommandSink is an optional extension of SetstateSink: a sink that implements it
// is handed the controller's device commands (_type "cmd"), e.g. "power-cycle",
// with a private copy of the JSON. It must return quickly (called under the
// device lock); queue the work.
type CommandSink interface {
	Command(mac, name string, body []byte)
}

func (d *device) deliverCommand(body []byte) {
	if d.sink == nil {
		return
	}
	var h struct {
		Type string `json:"_type"`
		Cmd  string `json:"cmd"`
	}
	if json.Unmarshal(body, &h) != nil || h.Type != "cmd" || h.Cmd == "" {
		return
	}
	if s, ok := d.sink.(CommandSink); ok {
		s.Command(d.spec.MAC, h.Cmd, append([]byte(nil), body...))
	}
}
