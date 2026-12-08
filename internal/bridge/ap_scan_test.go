package bridge

import (
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/render"
)

func TestScanNotifsSentOnceThenOnRequestOrAfterFiveMinutes(t *testing.T) {
	a := &AP{}
	res := render.APResult{ScanEvents: []map[string]any{{"channel": 36}}}
	t0 := time.Unix(1000, 0)
	snap := model.APSnapshot{SpectrumAt: t0}
	if len(a.scanNotifs(snap, res, t0)) != 1 {
		t.Fatal("first sight must send")
	}
	if a.scanNotifs(snap, res, t0.Add(10*time.Second)) != nil {
		t.Fatal("same read must not resend")
	}
	snap.SpectrumAt = t0.Add(2 * time.Minute)
	if a.scanNotifs(snap, res, t0.Add(2*time.Minute)) != nil {
		t.Fatal("new read inside five minutes must wait")
	}
	a.RequestScan()
	if len(a.scanNotifs(snap, res, t0.Add(2*time.Minute))) != 1 {
		t.Fatal("a scan request must send at once")
	}
	snap.SpectrumAt = t0.Add(8 * time.Minute)
	if len(a.scanNotifs(snap, res, t0.Add(8*time.Minute))) != 1 {
		t.Fatal("new read after five minutes must send")
	}
	if a.scanNotifs(snap, render.APResult{Stale: true, ScanEvents: res.ScanEvents}, t0.Add(20*time.Minute)) != nil {
		t.Fatal("stale must send nothing")
	}
}
