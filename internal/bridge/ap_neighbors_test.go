package bridge

import (
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func TestNeighbourIsSentOnceThenOnlyWhenMistSeesItAgain(t *testing.T) {
	a := &AP{}
	t0 := time.Unix(10000, 0)
	nb := []model.APNeighbor{{BSSID: "aa:bb:cc:00:00:01", LastSeen: t0.Add(-200 * time.Second)}}
	out := a.newNeighbors(nb, t0)
	if len(out) != 1 || t0.Sub(out[0].LastSeen) != neighborReportAge {
		t.Fatalf("%+v", out)
	}
	if got := a.newNeighbors(nb, t0.Add(10*time.Second)); len(got) != 0 {
		t.Fatalf("an unchanged sighting must not be resent: %+v", got)
	}
	nb[0].LastSeen = t0.Add(-30 * time.Second)
	if got := a.newNeighbors(nb, t0.Add(20*time.Second)); len(got) != 1 {
		t.Fatalf("a newer sighting must be sent: %+v", got)
	}
}
