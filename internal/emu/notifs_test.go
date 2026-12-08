package emu

import (
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

func TestNotificationsWaitForTheSecondAnsweredInform(t *testing.T) {
	ev := []map[string]any{{"channel": 1}, {"channel": 5}}
	d := &device{state: StateConnected}
	if got := d.takeNotifs(false, &inform.Telemetry{Notifs: ev}); len(got) != 0 {
		t.Fatalf("first inform of a restored connected device sent %d notifications", len(got))
	}
	got := d.takeNotifs(false, &inform.Telemetry{})
	if len(got) != 2 || got[0]["channel"] != 1 {
		t.Fatalf("second inform must send all held events in order, got %v", got)
	}
	if again := d.takeNotifs(false, nil); len(again) != 0 {
		t.Fatalf("events were sent twice: %v", again)
	}
}

func TestNotificationsStayHeldWhileAdopting(t *testing.T) {
	d := &device{state: StateAdopting}
	d.takeNotifs(true, &inform.Telemetry{Notifs: []map[string]any{{"x": 1}}})
	if got := d.takeNotifs(true, nil); len(got) != 0 {
		t.Fatalf("sent while adopting: %v", got)
	}
}

func TestAdoptingInformsDoNotCountTowardsTheSettledSession(t *testing.T) {
	d := &device{state: StateConnected}
	d.takeNotifs(true, &inform.Telemetry{Notifs: []map[string]any{{"channel": 1}}}) // restored device, still ADOPTING
	if got := d.takeNotifs(false, nil); len(got) != 0 {
		t.Fatalf("the first connected inform sent %v", got)
	}
	if got := d.takeNotifs(false, nil); len(got) != 1 {
		t.Fatalf("the second connected inform must send the held event, got %v", got)
	}
}
