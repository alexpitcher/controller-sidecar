package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

func payload(t *testing.T, typ string, ports int, tel inform.Telemetry) map[string]any {
	t.Helper()
	d := inform.Descriptor{MAC: swMAC, Type: typ, Model: "X"}
	for i := 1; i <= ports; i++ {
		d.Ports = append(d.Ports, inform.Port{IfName: "eth", Name: "Port", PortIdx: i, Media: "GE"})
	}
	now := time.Unix(1700000000, 0)
	s := inform.NewSession(d, "http://127.0.0.1:8080/inform", now)
	s.Restore(inform.SessionState{Adopted: true, Key: "0123456789abcdef0123456789abcdef"})
	s.SetTelemetry(&tel)
	var m map[string]any
	if err := json.Unmarshal(s.BuildPayload(now), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// The baseline must reproduce the defect's precondition (the gateway hears a MAC
// that is not the persona's), and every variant must differ from it in the
// switch's inform only, except the positive control.
func TestVariantsChangeOnlyWhatTheySay(t *testing.T) {
	file := filepath.Join(t.TempDir(), "variant")
	p := &probe{file: file, gwPort: 2, swPort: 25, gwPorts: 4, swPorts: 28, swPortName: "QSFP28 1"}
	set := func(v string) {
		t.Helper()
		if err := writeFile(file, v); err != nil {
			t.Fatal(err)
		}
	}
	set("baseline")
	baseGW := payload(t, "uxg", 4, p.gateway(time.Time{}))
	baseSW := payload(t, "usw", 28, p.sw(time.Time{}))

	row := baseGW["lldp_table"].([]any)[0].(map[string]any)
	if row["chassis_id"] != realMAC || row["local_port_idx"] != float64(2) {
		t.Fatalf("the gateway must hear the real chassis MAC on its port: %v", row)
	}
	gp := baseGW["port_table"].([]any)[1].(map[string]any)
	if gp["up"] != true || gp["port_idx"] != float64(2) {
		t.Fatalf("the gateway's port to the switch must be reported up: %v", gp)
	}
	if u := baseSW["lldp_table"].([]any)[0].(map[string]any); u["chassis_id"] != gwMAC || u["local_port_idx"] != float64(25) {
		t.Fatalf("the switch must name the gateway on its uplink: %v", u)
	}
	for _, r := range baseSW["port_table"].([]any) {
		r := r.(map[string]any)
		if r["is_uplink"] != (r["port_idx"] == float64(25)) {
			t.Fatalf("only port 25 may be an uplink: %v", r)
		}
	}
	if _, has := baseSW["uplink"]; has {
		t.Fatal("the baseline switch sends no uplink object")
	}

	for name := range variants {
		if name == "baseline" {
			continue
		}
		set(name)
		gw := payload(t, "uxg", 4, p.gateway(time.Time{}))
		sw := payload(t, "usw", 28, p.sw(time.Time{}))
		gwSame, swSame := reflect.DeepEqual(gw, baseGW), reflect.DeepEqual(sw, baseSW)
		if name == "gw-control" {
			if gwSame || !swSame {
				t.Errorf("%s must change the gateway only", name)
			}
			continue
		}
		if !gwSame || swSame {
			t.Errorf("%s must change the switch's inform and nothing on the gateway (gateway same %v, switch same %v)", name, gwSame, swSame)
		}
	}

	set("no-such-variant")
	if got := payload(t, "usw", 28, p.sw(time.Time{})); !reflect.DeepEqual(got, baseSW) {
		t.Error("an unknown variant must send the baseline")
	}
}

func TestRefusesAnythingButAnIsolatedAddress(t *testing.T) {
	for _, bad := range []string{"", "http://controller.example/inform", "http://203.0.113.5:8080/inform"} {
		if isolatedHost(bad) == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	for _, ok := range []string{"http://127.0.0.1:8080/inform", "http://10.0.0.5:8080/inform"} {
		if err := isolatedHost(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	if err := run([]string{"-inform-url", "http://127.0.0.1:8080/inform", "-variant-file", "x"}); err == nil {
		t.Error("must refuse without the ack")
	}
}

func writeFile(path, s string) error { return os.WriteFile(path, []byte(s+"\n"), 0o600) }
