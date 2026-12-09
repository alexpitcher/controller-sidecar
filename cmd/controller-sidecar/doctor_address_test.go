package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/obs"
)

// Issue #2: doctor names the address each persona reports and flags one that cannot be right.
func TestPersonaAddress(t *testing.T) {
	src, cfgd := &serviceAddress{FromSource: true}, func(doc bool) *serviceAddress { return &serviceAddress{Documentation: doc} }
	for name, c := range map[string]struct {
		persona, configured, live string
		hasLive, fromEnv          bool
		running                   *serviceAddress
		answered                  bool
		ok, warn, fix, note       string // substrings; "" means the field must be empty
	}{
		// the service did not answer: the config is judged
		"switch, real address":         {persona: "switch", configured: "10.0.0.2", ok: "reports 10.0.0.2"},
		"switch, documentation":        {persona: "switch", configured: "198.51.100.4", warn: "198.51.100.4", fix: "service.device_ip"},
		"switch, documentation, env":   {persona: "switch", configured: "203.0.113.4", fromEnv: true, warn: "203.0.113.4", fix: "SIDECAR_SWITCH_IP"},
		"switch, unknown":              {persona: "switch", warn: "could NOT be checked", fix: "-metrics-addr"},
		"switch, unknown, old service": {persona: "switch", answered: true, warn: "older version", fix: "-device-ip"},
		"ap, Mist wins":                {persona: "access point", configured: "10.0.0.3", live: "10.0.0.9", hasLive: true, ok: "reports 10.0.0.9"},
		"ap, placeholder unused":       {persona: "access point", configured: "192.0.2.12", live: "10.0.0.9", hasLive: true, ok: "reports 10.0.0.9", note: "192.0.2.12"},
		"ap, Mist silent, placeholder": {persona: "access point", configured: "192.0.2.12", hasLive: true, warn: "Mist reports no address", fix: "service.ap_ip"},
		"ap, Mist silent, real":        {persona: "access point", configured: "10.0.0.3", live: "0.0.0.0", hasLive: true, ok: "reports 10.0.0.3"},
		"ap, Mist reports placeholder": {persona: "access point", configured: "10.0.0.3", live: "192.0.2.50", hasLive: true, fromEnv: true, warn: "192.0.2.50", fix: "SIDECAR_MIST_AP_IP"},
		// the service answered: what it sends is judged, whatever the config says
		"running, command line placeholder": {persona: "switch", running: cfgd(true), answered: true, warn: "-device-ip on its command line", fix: "ExecStart"},
		"running, command line real":        {persona: "switch", running: cfgd(false), answered: true, ok: "not reserved for documentation"},
		"running, flag overrides config":    {persona: "switch", configured: "10.0.0.2", running: cfgd(true), answered: true, warn: "an address reserved for documentation", fix: "ExecStart"},
		"running, config placeholder":       {persona: "switch", configured: "192.0.2.11", running: cfgd(true), answered: true, warn: "reports 192.0.2.11", fix: "service.device_ip in the config"},
		"running ap, from the source":       {persona: "access point", configured: "192.0.2.12", live: "10.0.0.9", hasLive: true, running: src, answered: true, ok: "reports 10.0.0.9", note: "192.0.2.12"},
		"running ap, source, Mist unread":   {persona: "access point", hasLive: true, running: src, answered: true, ok: "the address its source reports"},
		"running ap, still on the fallback": {persona: "access point", live: "10.0.0.9", hasLive: true, running: cfgd(true), answered: true, warn: "no address for it yet", fix: "-ap-ip"},
	} {
		r := personaAddress(c.persona, c.configured, c.live, c.hasLive, c.fromEnv, c.running, c.answered, "127.0.0.1:9109")
		for field, pair := range map[string][2]string{"OK": {r.OK, c.ok}, "Warn": {r.Warn, c.warn}, "Fix": {r.Fix, c.fix}, "Note": {r.Note, c.note}} {
			if got, want := pair[0], pair[1]; (want == "") != (got == "") || !strings.Contains(got, want) {
				t.Errorf("%s: %s = %q, want it to contain %q", name, field, got, want)
			}
		}
	}
}

// doctor reads back exactly what the service publishes.
func TestServiceAddressesReadsTheServicesMetrics(t *testing.T) {
	reg := &obs.Registry{}
	registerAddress(reg, "switch", func() (string, bool) { return "192.0.2.11", false })
	registerAddress(reg, "ap", func() (string, bool) { return "10.0.0.9", true })
	registerAddress(reg, "none", func() (string, bool) { return "", false })
	srv := httptest.NewServer(reg.Handler())
	defer srv.Close()
	got, answered := serviceAddresses(srv.URL + "/metrics")
	if !answered || len(got) != 2 || *got["switch"] != (serviceAddress{Documentation: true}) || *got["ap"] != (serviceAddress{FromSource: true}) {
		t.Fatalf("answered=%v got=%v", answered, got)
	}
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	if got, answered := serviceAddresses(down.URL + "/metrics"); answered || len(got) != 0 {
		t.Fatalf("a service that does not answer: answered=%v got=%v", answered, got)
	}
}
