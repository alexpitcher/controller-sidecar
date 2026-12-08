package bridge

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAssocEventsAreSentOnce(t *testing.T) {
	a := &AP{}
	now := time.Now()
	ev := []map[string]any{{"event_id": "x1"}, {"event_id": "x2"}}
	if got := a.newAssocEvents(ev, now); len(got) != 2 {
		t.Fatalf("first = %d", len(got))
	}
	if got := a.newAssocEvents(append(ev, map[string]any{"event_id": "x3"}), now.Add(time.Minute)); len(got) != 1 {
		t.Fatalf("repeat = %d, want only the new one", len(got))
	}
	// the reader's cache can hand an attempt over a minute after an hour: still a duplicate
	if got := a.newAssocEvents(ev, now.Add(61*time.Minute)); len(got) != 0 {
		t.Fatalf("re-sent an event at 61 minutes: %d", len(got))
	}
	if got := a.newAssocEvents(ev, now.Add(2*time.Hour+time.Minute)); len(got) != 2 {
		t.Fatalf("after two hours ids are forgotten, got %d", len(got))
	}
}

func TestAssocEventsSurviveARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sent.json")
	now := time.Now()
	a := &AP{AssocStatePath: path}
	if got := a.newAssocEvents([]map[string]any{{"event_id": "x1"}}, now); len(got) != 1 {
		t.Fatalf("first = %d", len(got))
	}
	b := &AP{AssocStatePath: path} // the service restarted
	if got := b.newAssocEvents([]map[string]any{{"event_id": "x1"}, {"event_id": "x2"}}, now.Add(time.Minute)); len(got) != 1 {
		t.Fatalf("after restart = %d, want only the new id", len(got))
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file: %v %v", fi, err)
	}
}
