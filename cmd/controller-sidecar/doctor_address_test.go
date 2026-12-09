package main

import (
	"strings"
	"testing"
)

// Issue #2: doctor names the address each persona reports and flags one that cannot be right.
func TestPersonaAddress(t *testing.T) {
	for name, c := range map[string]struct {
		persona, configured, live string
		hasLive, fromEnv          bool
		ok, warn, fix, note       string // substrings; "" means the field must be empty
	}{
		"switch, real address":         {persona: "switch", configured: "10.0.0.2", ok: "reports 10.0.0.2"},
		"switch, documentation":        {persona: "switch", configured: "198.51.100.4", warn: "198.51.100.4", fix: "service.device_ip"},
		"switch, documentation, env":   {persona: "switch", configured: "203.0.113.4", fromEnv: true, warn: "203.0.113.4", fix: "SIDECAR_SWITCH_IP"},
		"switch, not in the config":    {persona: "switch", note: "command line"},
		"ap, Mist wins":                {persona: "access point", configured: "10.0.0.3", live: "10.0.0.9", hasLive: true, ok: "reports 10.0.0.9"},
		"ap, placeholder unused":       {persona: "access point", configured: "192.0.2.12", live: "10.0.0.9", hasLive: true, ok: "reports 10.0.0.9", note: "192.0.2.12"},
		"ap, Mist silent, placeholder": {persona: "access point", configured: "192.0.2.12", hasLive: true, warn: "Mist reports no address", fix: "service.ap_ip"},
		"ap, Mist silent, real":        {persona: "access point", configured: "10.0.0.3", live: "0.0.0.0", hasLive: true, ok: "reports 10.0.0.3"},
		"ap, Mist reports placeholder": {persona: "access point", configured: "10.0.0.3", live: "192.0.2.50", hasLive: true, fromEnv: true, warn: "192.0.2.50", fix: "SIDECAR_MIST_AP_IP"},
	} {
		r := personaAddress(c.persona, c.configured, c.live, c.hasLive, c.fromEnv)
		for field, pair := range map[string][2]string{"OK": {r.OK, c.ok}, "Warn": {r.Warn, c.warn}, "Fix": {r.Fix, c.fix}, "Note": {r.Note, c.note}} {
			if got, want := pair[0], pair[1]; (want == "") != (got == "") || !strings.Contains(got, want) {
				t.Errorf("%s: %s = %q, want it to contain %q", name, field, got, want)
			}
		}
	}
}
