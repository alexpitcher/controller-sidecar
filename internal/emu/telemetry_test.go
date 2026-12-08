package emu

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
	"github.com/alexpitcher/controller-sidecar/internal/unifi"
)

type staticTelemetry struct{ calls atomic.Int64 }

func (s *staticTelemetry) Telemetry(time.Time) inform.Telemetry {
	s.calls.Add(1)
	return inform.Telemetry{Ports: []map[string]any{
		{"port_idx": 1, "up": true, "speed": 10000, "poe_power": 23.1},
		{"port_idx": 2, "up": false},
	}}
}

func eavSpec() DeviceSpec {
	return DeviceSpec{MAC: "02:00:00:aa:00:01", Model: "USWF001", IP: "10.0.0.9"}
}

func TestPersonaCorrectionsApplied(t *testing.T) {
	eav, ok := Profile("USWF001")
	if !ok || len(eav.Ports) != 29 || eav.Ports[28].PortIdx != 29 {
		t.Fatalf("USWF001 must have 29 ports (controller DB), got %d", len(eav.Ports))
	}
	if len(eav.Ports) != len(unifi.Personas["EAV-XG-24-PoE"].Layout().Ports) {
		t.Fatal("registry and unifi layout disagree on port count")
	}
	e7, ok := Profile("UAPA697")
	if !ok {
		t.Fatal("UAPA697 missing")
	}
	nss := map[string]int{}
	for _, r := range e7.Radios {
		nss[r.Radio] = r.NSS
	}
	if nss["ng"] != 2 || nss["na"] != 4 || nss["6e"] != 4 {
		t.Fatalf("E7 nss = %v, want 2/4/4", nss)
	}
	// idempotent
	reg := map[string]ModelProfile{"USWF001": eav}
	applyPersonaCorrections(reg)
	if len(reg["USWF001"].Ports) != 29 {
		t.Fatal("correction must not append twice")
	}
}

// End to end against upstream's fake controller: adopt the EAV persona and
// check the inform payload carries observed state, not upstream's defaults.
func TestAdoptedEAVInformsObservedPortState(t *testing.T) {
	var d *device
	fc := newFakeController(t, func() DeviceState { return d.State() })
	var err error
	d, err = newDevice(eavSpec(), fc.informURL())
	if err != nil {
		t.Fatal(err)
	}
	tel := &staticTelemetry{}
	d.telemetry = tel
	d.interval = 20 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.run(ctx)
	fc.adoptCalled.Store(true)

	deadline := time.Now().Add(3 * time.Second)
	var rows []any
	for time.Now().Before(deadline) {
		if p, ok := fc.lastPayload.Load().(map[string]any); ok && d.State() == StateConnected {
			if pt, ok := p["port_table"].([]any); ok {
				rows = pt
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if rows == nil {
		t.Fatalf("no port_table after adoption; state=%v", d.State())
	}
	if len(rows) != 29 {
		t.Fatalf("port_table rows = %d, want 29", len(rows))
	}
	row := func(i int) map[string]any { return rows[i-1].(map[string]any) }
	if row(1)["up"] != true || row(1)["speed"] != float64(10000) || row(1)["poe_power"] != 23.1 {
		t.Errorf("port 1: %v", row(1))
	}
	if row(2)["up"] != false {
		t.Errorf("port 2: %v", row(2))
	}
	for _, i := range []int{3, 24, 28, 29} {
		if _, has := row(i)["up"]; has {
			t.Errorf("port %d was never observed but reports up=%v", i, row(i)["up"])
		}
	}
	if tel.calls.Load() < 2 {
		t.Errorf("telemetry provider called %d times", tel.calls.Load())
	}
	if p := fc.lastPayload.Load().(map[string]any); p["model"] != "USWF001" {
		t.Errorf("model on the wire = %v", p["model"])
	}
}

func TestSetTelemetryRules(t *testing.T) {
	e := New("http://127.0.0.1:1/inform")
	if err := e.Add(eavSpec()); err != nil {
		t.Fatal(err)
	}
	if err := e.SetTelemetry("zz", nil); err == nil {
		t.Error("bad MAC must error")
	}
	if err := e.SetTelemetry("02:00:00:ff:ff:ff", nil); err == nil {
		t.Error("unknown device must error")
	}
	if err := e.SetTelemetry(eavSpec().MAC, &staticTelemetry{}); err != nil {
		t.Fatal(err)
	}
}
