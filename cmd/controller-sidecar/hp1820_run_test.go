package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/hp1910/hp1910test"
)

// The deployment docs/31 describes for the 1820-8G: `run`, mode production, one
// hp1910 device read over SNMP, no access point, a placeholder reported
// address. The persona is adopted by a fake controller, and nothing the
// service sends names the switch's real address.
func TestRunAdoptsAn1820ReadOverSNMPWithoutItsRealAddress(t *testing.T) {
	f := hp1910test.New1820(t)
	mini := newMini(t)
	dir := t.TempDir()
	cred := filepath.Join(dir, "community")
	if err := os.WriteFile(cred, []byte(hp1910test.Community+"\n"), 0o600); err != nil {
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
    uplink_ports: ["8"]
    real_vendor: "hpe"
    real_model: "OfficeConnect 1820-8G J9979A"
sources:
  devices:
    - type: hp1910
      enabled: true
      credential_ref: "file:` + cred + `"
      settings:
        address: "` + f.Addr() + `"
polling:
  aoscx_seconds: 30
  mist_seconds: 60
  backoff_on_429: true
telemetry:
  client_insights: false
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
	if o.LiveSwitch != "hp1910" || o.WithAP || o.CXWrites {
		t.Fatalf("opts: %+v", o)
	}
	o.pollInterval, o.Duration, o.Interval = 100*time.Millisecond, 2500*time.Millisecond, 50*time.Millisecond
	var out bytes.Buffer
	if err := runLab(context.Background(), o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	p := mini.latestModel("USM8P")
	rows, _ := p["port_table"].([]any)
	if len(rows) != 8 {
		t.Fatalf("%d port rows, want the persona's 8\n%s", len(rows), out.String())
	}
	row := func(i int) map[string]any { return rows[i-1].(map[string]any) }
	if row(1)["up"] != true || row(1)["speed"] != float64(1000) || row(5)["up"] != false || row(8)["is_uplink"] != true {
		t.Errorf("port 1 %v\nport 5 %v\nport 8 %v", row(1), row(5), row(8))
	}
	if _, has := row(1)["full_duplex"]; has {
		t.Errorf("duplex was not read and must not be claimed: %v", row(1))
	}
	// the USW-Ultra has PoE and this switch does not: every port is reported with
	// no PoE capability and no PoE state
	for i := 1; i <= 8; i++ {
		for k, v := range row(i) {
			if strings.HasPrefix(k, "poe") && !(k == "poe_caps" && v == float64(0)) {
				t.Errorf("port %d: PoE key %q=%v for a switch without PoE", i, k, v)
			}
		}
		if row(i)["poe_caps"] != float64(0) {
			t.Errorf("port %d advertises PoE: %v", i, row(i)["poe_caps"])
		}
	}
	if _, has := p["if_table"]; has {
		t.Error("an if_table (which carries the reported address again) without client tables")
	}
	if _, has := p["lldp_table"]; has {
		t.Error("an lldp_table without client tables")
	}
	if p["ip"] != "192.0.2.50" {
		t.Errorf("reported address %v", p["ip"])
	}
	// nothing sent to the controller names where the switch really is
	_, port, _ := strings.Cut(f.Addr(), ":")
	all, _ := json.Marshal(p)
	for _, leak := range []string{f.Addr(), port, hp1910test.Community} {
		if strings.Contains(string(all), leak) {
			t.Errorf("the informs contain %q", leak)
		}
	}
	if !strings.Contains(out.String(), "state=CONNECTED") {
		t.Errorf("not adopted:\n%s", out.String())
	}
	if f.NonReadPDUs() != 0 {
		t.Fatal("something other than a read reached the switch")
	}
}

// The same deployment with the client tables on: the MAC table and the LLDP
// neighbours reach the controller, and the only address the persona states
// for itself is still the placeholder.
func TestRun1820WithClientTablesStatesOnlyThePlaceholderAddress(t *testing.T) {
	f := hp1910test.New1820(t)
	f.AddClients()
	mini := newMini(t)
	dir := t.TempDir()
	cred := filepath.Join(dir, "community")
	if err := os.WriteFile(cred, []byte(hp1910test.Community+"\n"), 0o600); err != nil {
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
    uplink_ports: ["1"]
sources:
  devices:
    - type: hp1910
      enabled: true
      credential_ref: "file:` + cred + `"
      settings:
        address: "` + f.Addr() + `"
        client_tables: "true"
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
	o.pollInterval, o.Duration, o.Interval = 100*time.Millisecond, 2500*time.Millisecond, 50*time.Millisecond
	var out bytes.Buffer
	if err := runLab(context.Background(), o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	p := mini.latestModel("USM8P")
	rows, _ := p["port_table"].([]any)
	if len(rows) != 8 {
		t.Fatalf("%d rows\n%s", len(rows), out.String())
	}
	row := func(i int) map[string]any { return rows[i-1].(map[string]any) }
	// the uplink carries no MAC table (everything is learned behind it); port 4 does
	if _, has := row(1)["mac_table"]; has {
		t.Errorf("the uplink has a mac_table: %v", row(1)["mac_table"])
	}
	mt, _ := row(4)["mac_table"].([]any)
	if len(mt) != 1 || mt[0].(map[string]any)["mac"] != "02:00:00:00:00:02" || mt[0].(map[string]any)["vlan"] != float64(20) {
		t.Errorf("port 4 mac_table %v", row(4)["mac_table"])
	}
	lldp, _ := p["lldp_table"].([]any)
	if len(lldp) != 1 {
		t.Fatalf("lldp_table %v", p["lldp_table"])
	}
	nb := lldp[0].(map[string]any)
	addrs, _ := nb["management_addresses"].([]any)
	if nb["chassis_id_subtype"] != "mac" {
		t.Errorf("chassis_id_subtype %v", nb["chassis_id_subtype"])
	}
	for k := range nb {
		if strings.Contains(k, "cap") || k == "port_id_subtype" {
			t.Errorf("an unevidenced key %q was sent", k)
		}
	}
	if nb["local_port_idx"] != float64(4) || nb["chassis_name"] != "neighbour" || nb["port_id"] != "eth0" || len(addrs) != 2 {
		t.Errorf("neighbour row %v", nb)
	}
	// every address the persona states about ITSELF is the placeholder
	if p["ip"] != "192.0.2.50" {
		t.Errorf("ip %v", p["ip"])
	}
	ift, _ := p["if_table"].([]any)
	for _, r := range ift {
		if ip := r.(map[string]any)["ip"]; ip != "192.0.2.50" {
			t.Errorf("if_table states %v", ip)
		}
	}
	_, port, _ := strings.Cut(f.Addr(), ":")
	all, _ := json.Marshal(p)
	for _, leak := range []string{f.Addr(), port, hp1910test.Community} {
		if strings.Contains(string(all), leak) {
			t.Errorf("the inform contains %q", leak)
		}
	}
	if f.NonReadPDUs() != 0 {
		t.Fatal("something other than a read reached the switch")
	}
}
