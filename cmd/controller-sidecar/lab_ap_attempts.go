package main

import (
	"context"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// attemptReader reads the AP's per-client Mist events about once a minute (one
// read-only request) and keeps the last hour (the controller stamps an event with the time it receives it, so older attempts would show as new) of correlated association
// attempts for the controller's WiFi -> Connectivity screen. The first read
// backfills the whole window so the screen fills at once.
type attemptReader struct {
	mu    sync.Mutex
	at    time.Time
	since time.Time
	last  []model.APAttempt
}

const (
	attemptEvery  = time.Minute
	attemptKeep   = time.Hour
	attemptOverlp = 2 * time.Minute // re-read slack so a late event is not missed
)

func (r *attemptReader) get(ctx context.Context, c *mist.Client, apMAC string) []model.APAttempt {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if !r.at.IsZero() && now.Sub(r.at) < attemptEvery {
		return r.last
	}
	r.at = now // also after a failure: do not hammer
	since := r.since
	if since.IsZero() {
		since = now.Add(-attemptKeep)
	}
	raw, err := c.GetClientEvents(ctx, apMAC, since.Add(-attemptOverlp), 1000)
	if err != nil {
		return r.last
	}
	r.since = now
	fresh := mist.CorrelateAttempts(mist.ParseClientEvents(raw))
	seen := map[string]bool{}
	var merged []model.APAttempt
	for _, a := range append(r.last, fresh...) {
		k := a.MAC + "|" + a.At.Format(time.RFC3339Nano)
		if seen[k] || now.Sub(a.At) > attemptKeep {
			continue
		}
		seen[k] = true
		merged = append(merged, a)
	}
	r.last = merged
	return r.last
}
