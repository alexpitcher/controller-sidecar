package mist

import (
	"context"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// Enricher adds to an access point snapshot what the core read does not cover:
// the WLAN list with its BSSIDs, the networks the AP hears, its per-channel
// spectrum and its clients' association attempts. Each part keeps its own
// pace and its last good answer (see the readers in enrich_*.go). It is the
// APReader.Enrich of a live Mist access point.
type Enricher struct {
	c     *Client
	apMAC string
	wlans wlanLister
	nb    neighborLister
	sp    spectrumReader
	at    attemptReader
}

// NewEnricher reads through c for the AP with apMAC. bssidState, when not
// empty, is the file the BSSIDs seen on each WLAN are kept in across restarts.
func NewEnricher(c *Client, apMAC, bssidState string) *Enricher {
	e := &Enricher{c: c, apMAC: apMAC}
	e.wlans.path = bssidState
	return e
}

// Enrich fills the snapshot's WLANs, Neighbors, Spectrum and Attempts.
func (e *Enricher) Enrich(ctx context.Context, snap *model.APSnapshot) {
	e.wlans.learn(snap.Clients, snap.Radios)
	snap.WLANs = e.wlans.get(ctx, e.c, snap.Radios)
	snap.Neighbors = e.nb.get(ctx, e.c, e.apMAC)
	snap.Spectrum, snap.SpectrumAt = e.sp.get(ctx, e.c, snap.DeviceID)
	snap.Attempts = e.at.get(ctx, e.c, e.apMAC)
}
