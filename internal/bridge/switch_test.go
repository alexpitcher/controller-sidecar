package bridge

import (
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/render"
	"github.com/alexpitcher/controller-sidecar/internal/unifi"
)

var t0 = time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)

func fixtureMap(t *testing.T) *render.PortMap {
	t.Helper()
	pm, err := render.LoadPortMap("../../mapping/cx6300m-24sr10-to-eav-xg-24-poe.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return pm
}

func snap(health model.SourceHealth) model.SwitchSnapshot {
	return model.SwitchSnapshot{
		Source: "test", ObservedAt: t0, Health: health,
		Ports: []model.Port{{
			NativeID: "1/1/1", Kind: model.KindAccess,
			LinkUp: model.Some(true), SpeedMbps: model.Some(int64(10000)),
			PoE: &model.PoE{DrawnWatts: model.Some(23.1)},
		}},
	}
}

func row(tel []map[string]any, idx int) map[string]any {
	for _, r := range tel {
		if r["port_idx"] == idx {
			return r
		}
	}
	return nil
}

func TestFreshSnapshotRendersObservedState(t *testing.T) {
	b := &Switch{Snapshot: func() model.SwitchSnapshot { return snap(model.SourceOK) }, Map: fixtureMap(t), MaxAge: time.Minute}
	r := row(b.Telemetry(t0.Add(5*time.Second)).Ports, 1)
	if r["up"] != true || r["speed"] != int64(10000) || r["poe_power"] != "23.10" {
		t.Fatalf("port 1: %v", r)
	}
	if r2 := row(b.Telemetry(t0).Ports, 2); r2 == nil || len(r2) > 3 {
		t.Fatalf("unobserved port 2 must not carry state: %v", r2)
	} else if _, has := r2["up"]; has {
		t.Fatal("unobserved port 2 reports up")
	}
}

func TestStaleDegradesToUnknownByDefault(t *testing.T) {
	var events []bool
	b := &Switch{
		Snapshot: func() model.SwitchSnapshot { return snap(model.SourceOK) },
		Map:      fixtureMap(t), MaxAge: time.Minute,
		OnStale: func(stale bool, _ time.Duration) { events = append(events, stale) },
	}
	b.Telemetry(t0)
	b.Telemetry(t0.Add(time.Hour))
	b.Telemetry(t0.Add(time.Hour + time.Second))
	b.Telemetry(t0.Add(time.Second))
	if len(events) != 3 || events[0] != false || events[1] != true || events[2] != false {
		t.Fatalf("OnStale transitions = %v (want fresh, stale, fresh; once each)", events)
	}
	tel := b.Telemetry(t0.Add(time.Hour))
	for _, r := range tel.Ports {
		for k := range r {
			if k != "port_idx" && k != "name" && k != "is_uplink" {
				t.Fatalf("a stale row may carry identity/site config only, found %q: %v", k, r)
			}
		}
	}
	// the site's uplink designation survives staleness
	for _, r := range tel.Ports {
		if r["port_idx"] == 25 && r["is_uplink"] != true {
			t.Fatalf("is_uplink is site configuration and must survive staleness: %v", r)
		}
	}
	if len(tel.Ports) != 28 {
		t.Fatalf("rows = %d: stale data must not remove ports", len(tel.Ports))
	}
}

func TestStaleKeepReportsLastKnown(t *testing.T) {
	b := &Switch{Snapshot: func() model.SwitchSnapshot { return snap(model.SourceOK) }, Map: fixtureMap(t), MaxAge: time.Minute, Stale: StaleKeep}
	if r := row(b.Telemetry(t0.Add(time.Hour)).Ports, 1); r["up"] != true {
		t.Fatalf("%v", r)
	}
}

func TestUnreachableSourceNeverReportsDown(t *testing.T) {
	b := &Switch{Snapshot: func() model.SwitchSnapshot {
		s := snap(model.SourceUnreachable)
		s.Ports = nil
		return s
	}, Map: fixtureMap(t), MaxAge: time.Minute}
	for _, r := range b.Telemetry(t0).Ports {
		if _, has := r["up"]; has {
			t.Fatalf("unreachable source must not produce up/down claims: %v", r)
		}
	}
}

func TestAPBridgeStaleAndWarningsFireOnTransitions(t *testing.T) {
	now := time.Now()
	snap := model.APSnapshot{Health: model.SourceOK, ObservedAt: now, Connected: model.Some(true),
		Radios: []model.APRadio{{Band: "5", Channel: model.Some(36)}}}
	var stale []bool
	var warns int
	b := &AP{
		Snapshot: func() model.APSnapshot { return snap },
		Layout:   unifi.Personas["E7"].Layout(), MaxAge: time.Minute,
		OnStale:    func(s bool, _ time.Duration) { stale = append(stale, s) },
		OnWarnings: func([]string) { warns++ },
	}
	tel := b.Telemetry(now)
	if len(tel.Radios) != 1 || tel.Radios[0]["name"] != "wifi-na" || tel.Radios[0]["channel"] != 36 {
		t.Fatalf("radios: %v", tel.Radios)
	}
	if tel.VAPs == nil {
		t.Fatal("VAPs must be non-nil so invented ones are cleared")
	}
	b.Telemetry(now)
	tel = b.Telemetry(now.Add(time.Hour))
	if len(tel.Radios) != 0 || tel.VAPs == nil || len(tel.VAPs) != 0 {
		t.Fatalf("stale AP must report unknown: %+v", tel)
	}
	b.Telemetry(now.Add(time.Hour))
	if len(stale) != 2 || stale[0] || !stale[1] {
		t.Fatalf("OnStale transitions = %v", stale)
	}
	if warns > 2 {
		t.Fatalf("warnings must only fire when the set changes, fired %d times", warns)
	}
}
