package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/junos/junostest"
)

// The service itself against the fake Junos switch (built from documentation,
// docs/38) and the test controller: adopted, the ports and client tables
// reach the controller in the persona's numbering, and nothing but get-*
// requests reaches the switch.
func TestRunAdoptsAJunosSwitchReadOverNETCONF(t *testing.T) {
	f := junostest.New(t)
	mini := newMini(t)
	dir := t.TempDir()
	cred := filepath.Join(dir, "password")
	if err := os.WriteFile(cred, []byte(junostest.Password+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgText := `mode: production
read_only: true
controller:
  inform_url: "` + mini.srv.URL + `/inform"
  discovery: false
  production_controller_allowed: false
personas:
  switch:
    unifi_model: "auto"
    uplink_ports: ["xe-0/1/0"]
    real_vendor: "juniper"
    real_model: "EX2300-24P"
sources:
  devices:
    - type: junos
      enabled: true
      username: "` + junostest.User + `"
      credential_ref: "file:` + cred + `"
      settings:
        address: "` + f.Addr() + `"
        host_key_sha256: "` + f.HostKey() + `"
polling:
  aoscx_seconds: 30
  mist_seconds: 60
  backoff_on_429: true
telemetry:
  client_insights: true
  redact_sensitive_log_fields: true
service:
  device_ip: "192.0.2.50"
  ack_read_only_access: true
`
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(cfgText), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	rf := runFlags{Config: cfgPath, StateDir: filepath.Join(dir, "state"), Metrics: "off"}
	applyServiceConfig(cfg, &rf)
	o, err := runOptsFromConfig(cfg, rf)
	if err != nil {
		t.Fatal(err)
	}
	if o.LiveSwitch != "junos" || o.WithAP || o.CXWrites {
		t.Fatalf("opts: %+v", o)
	}
	o.pollInterval, o.Duration, o.Interval = 100*time.Millisecond, 2500*time.Millisecond, 50*time.Millisecond
	var out bytes.Buffer
	if err := runLab(context.Background(), o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "state=CONNECTED") {
		t.Fatalf("not adopted:\n%s", out.String())
	}
	p := mini.latestModel("USWF001")
	rows, _ := p["port_table"].([]any)
	if len(rows) < 28 {
		t.Fatalf("%d port rows\n%s", len(rows), out.String())
	}
	byName := map[string]map[string]any{}
	for _, r := range rows {
		m := r.(map[string]any)
		if n, _ := m["name"].(string); n != "" {
			byName[n] = m
		}
	}
	row := func(i int) map[string]any { return rows[i-1].(map[string]any) }
	// ge-0/0/0 is the persona's port 1: up at 1000 full, delivering PoE
	if r := row(1); r["up"] != true || r["speed"] != float64(1000) || r["full_duplex"] != true || r["rx_bytes"] != float64(1000000) || r["tx_bytes"] != float64(2000000) {
		t.Errorf("port 1: %v", r)
	}
	if r := row(1); r["poe_enable"] != true || r["poe_good"] != true {
		t.Errorf("port 1 PoE: %v", r)
	}
	// ge-0/0/2 is down; ge-0/0/5 is disabled
	if row(3)["up"] != false {
		t.Errorf("port 3: %v", row(3))
	}
	uplinks := 0
	for _, r := range rows {
		if r.(map[string]any)["is_uplink"] == true {
			uplinks++
		}
	}
	if uplinks != 1 {
		t.Errorf("%d uplink ports, want the one named in uplink_ports (xe-0/1/0)", uplinks)
	}
	if _, has := p["lldp_table"]; !has {
		t.Errorf("no lldp_table although client insight is on")
	}
	if p["ip"] != "192.0.2.50" {
		t.Errorf("reported address %v", p["ip"])
	}
	for _, leak := range switchLeaks(p, mini.srv.URL, f.Addr(), junostest.Password) {
		t.Errorf("the informs contain %s", leak)
	}
	// Only reads reached the switch, on one session, and that session is gone
	// after the stop. Whether the last thing sent is close-session depends on
	// where the stop found the reader: a poll cut off in mid-request leaves a
	// session that can only be dropped, not closed with a request. The fake
	// notices the end of a session a moment after the client, hence the wait.
	deadline := time.Now().Add(5 * time.Second)
	for f.Open() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := f.Open(); n != 0 {
		t.Errorf("%d NETCONF session(s) still open after the service stopped", n)
	}
	for _, r := range f.Requests() {
		if !strings.HasPrefix(r, "get-") && r != "close-session" {
			t.Errorf("request %q reached the switch", r)
		}
		if r == "get-configuration" {
			t.Errorf("the read-only service asked for the configuration")
		}
	}
	if f.Sessions() != 1 {
		t.Errorf("%d sessions opened, want one kept across polls", f.Sessions())
	}
	if len(f.Loaded()) != 0 || len(f.Commits()) != 0 {
		t.Error("something was written")
	}
}
