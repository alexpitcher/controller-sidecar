package central

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// VendorAP and VendorSwitch are the connector type names.
const (
	VendorAP     = "central-ap"
	VendorSwitch = "central-switch"
)

// APReader reads one Central-managed access point; it implements
// connector.APReader. Which requests it makes depends on the client's
// generation of Central (ap_new.go, ap_classic.go).
type APReader struct {
	Client *Client
	Serial string // the AP's serial number, Central's key for a device
	// Names copies client host names and addresses into the snapshot
	// (telemetry.include_real_client_names).
	Names bool
	// Source labels snapshots ("central-live" when empty).
	Source string
	// Now is the clock (time.Now when nil); tests set it.
	Now func() time.Time
	// BSSIDEvery is how long the BSSID list is reused. Zero selects the
	// default, one hour: a network's BSSIDs change only when its
	// configuration does, and Central refuses a path that is read often
	// (docs/37).
	BSSIDEvery time.Duration

	// Stream makes Central's streaming API the source of telemetry (new
	// Central only, docs/39): one REST read gives the whole picture, the
	// stream then changes it as events arrive, and REST is read again only
	// every RESTEvery to reconcile.
	Stream bool
	// RESTEvery is how often REST is read in streaming mode (30 minutes when
	// zero: Central refuses a path that is read often, docs/37).
	RESTEvery time.Duration
	// ClientAgeOut removes a client the stream has said nothing about for
	// this long (30 minutes when zero; the stream has no age-out of its own).
	ClientAgeOut time.Duration

	mu      sync.Mutex
	closed  bool
	bssids  []bssid
	bssidAt time.Time

	// streaming
	st       *streamState
	feeds    []*feed
	fetching sync.Mutex // guards the fields below
	base     model.APSnapshot
	baseAt   time.Time
	hasBase  bool
	baseErr  string // the last reconcile failure that was logged
}

// Streaming reports whether this reader takes its telemetry from the stream.
func (r *APReader) Streaming() bool { return r.Stream && r.Client != nil && r.Client.api == APINew }

// SetRESTEvery sets how often REST is read in streaming mode.
func (r *APReader) SetRESTEvery(d time.Duration) {
	r.fetching.Lock()
	r.RESTEvery = d
	r.fetching.Unlock()
}

// streamSkew is how much older than the REST read an event may be and still
// count as newer: Central's clock and this one differ, and what REST returns
// may itself be behind. The stream holds the latest event of each thing, so
// preferring it costs nothing when REST already agreed.
const streamSkew = 2 * time.Minute

// startStream subscribes to the two streams, once.
func (r *APReader) startStream() *streamState {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.st == nil {
		r.st = newStreamState(r.Serial, r.now)
		r.feeds = []*feed{
			r.Client.subscribe(StreamAP, apEventTypes, evPrefixAP, r.st),
			r.Client.subscribe(StreamClients, clientEventTypes, evPrefixClient, r.st),
		}
	}
	return r.st
}

func (r *APReader) streamConnected() bool {
	r.mu.Lock()
	feeds := r.feeds
	r.mu.Unlock()
	for _, f := range feeds {
		if !f.isConnected() {
			return false
		}
	}
	return len(feeds) > 0
}

// fetchStreaming is Fetch in streaming mode.
func (r *APReader) fetchStreaming(ctx context.Context) (model.APSnapshot, error) {
	st := r.startStream()
	r.fetching.Lock()
	defer r.fetching.Unlock()
	every, age := r.RESTEvery, r.ClientAgeOut
	if every <= 0 {
		every = 30 * time.Minute
	}
	if age <= 0 {
		age = 30 * time.Minute
	}
	now := r.now()
	if !r.hasBase || now.Sub(r.baseAt) >= every {
		snap, err := r.fetchNew(ctx)
		switch {
		case err == nil:
			r.base, r.baseAt, r.hasBase, r.baseErr = snap, now, true, ""
		case !r.hasBase || ctx.Err() != nil:
			return model.APSnapshot{}, err
		default:
			// the stream carries on; the reconcile is tried again at the next
			// poll (a hold or the budget refuses it without sending anything)
			if msg := err.Error(); msg != r.baseErr {
				r.baseErr = msg
				log.Printf("central: the REST reconcile failed (%v); the stream continues", err)
			}
		}
	}
	snap := r.base
	snap.Radios = append([]model.APRadio(nil), r.base.Radios...)
	snap.Ports = append([]model.APPort(nil), r.base.Ports...)
	snap.Clients = append([]model.APClient(nil), r.base.Clients...)
	snap.Warnings = append([]string(nil), r.base.Warnings...)
	st.overlay(&snap, r.baseAt.Add(-streamSkew), r.Names, age) // rebuilds WLANs and their maps
	snap.Provenance = "HPE Aruba Networking Central (new): streaming API over a REST read"
	// The snapshot is as fresh as its freshest source: now while the streams
	// are connected (a quiet stream means nothing changed), else the REST read.
	snap.ObservedAt = r.baseAt
	if r.streamConnected() {
		snap.ObservedAt = now
	} else {
		snap.Warnings = append(snap.Warnings, "Central's stream is not connected: this is the last REST read with what the stream had said before")
	}
	return snap, nil
}

// ProbeStream listens to the streams for d and describes what arrived:
// counts per event type, the intervals between events and which fields were
// present. No value, and no REST request (connector.StreamProber).
func (r *APReader) ProbeStream(ctx context.Context, d time.Duration) []string {
	if err := r.ready(ctx); err != nil {
		return []string{"failed: " + err.Error()}
	}
	if r.Client.api != APINew {
		return []string{"streaming is built for new Central only (docs/39)"}
	}
	st := r.startStream()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
	r.mu.Lock()
	feeds := r.feeds
	r.mu.Unlock()
	var out []string
	for _, f := range feeds {
		s, connected, last := f.snapshotStats()
		line := fmt.Sprintf("stream %s: connected now: %v; connections made: %d; events: %d (about other devices, not kept: %d; duplicates: %d; malformed: %d)",
			f.path[strings.LastIndex(f.path, "/")+1:], connected, s.Connects, s.Events, s.OtherDevices, s.Duplicates, s.Malformed)
		if !last.IsZero() {
			line += fmt.Sprintf("; last event %s ago", r.Client.now().Sub(last).Round(time.Second))
		}
		out = append(out, line)
		var types []string
		for k, n := range s.ByType {
			types = append(types, fmt.Sprintf("%s x%d", k, n))
		}
		sort.Strings(types)
		if len(types) > 0 {
			out = append(out, "  all devices, by event type: "+strings.Join(types, ", "))
		}
	}
	out = append(out, "this access point:")
	for _, l := range st.probeLines() {
		out = append(out, "  "+l)
	}
	return out
}

// bssid is one BSS of the AP: the address, the network it serves and the
// radio it is on (by MAC for new Central, by index for Classic).
type bssid struct {
	mac, ssid  string
	radioMAC   string
	radioIndex int
}

func (r *APReader) Vendor() string { return VendorAP }

func (r *APReader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *APReader) source() string {
	if r.Source != "" {
		return r.Source
	}
	return "central-live"
}

func (r *APReader) ready(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.Client == nil {
		return errors.New("central: no client")
	}
	if err := CheckSerial(r.Serial); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errors.New("central: reader closed")
	}
	return nil
}

// Identify reads the AP's model and the bands of its radios.
func (r *APReader) Identify(ctx context.Context) (connector.APIdentity, error) {
	if err := r.ready(ctx); err != nil {
		return connector.APIdentity{}, err
	}
	var id connector.APIdentity
	var err error
	if r.Client.api == APINew {
		id, err = r.identifyNew(ctx)
	} else {
		id, err = r.identifyClassic(ctx)
	}
	if err != nil {
		return connector.APIdentity{}, err
	}
	if id.Model == "" {
		return connector.APIdentity{}, errors.New("central: Central reports no model for this access point")
	}
	return id, nil
}

// Fetch reads the AP, its radios, its networks and its clients and builds one
// snapshot. Any failed request fails the poll: there is no partial snapshot.
func (r *APReader) Fetch(ctx context.Context) (model.APSnapshot, error) {
	if err := r.ready(ctx); err != nil {
		return model.APSnapshot{}, err
	}
	var snap model.APSnapshot
	var err error
	if r.Streaming() {
		snap, err = r.fetchStreaming(ctx)
	} else if r.Client.api == APINew {
		snap, err = r.fetchNew(ctx)
	} else {
		snap, err = r.fetchClassic(ctx)
	}
	if err != nil {
		return model.APSnapshot{}, err
	}
	if r.Client.Unsaved() {
		snap.Warnings = append(snap.Warnings, "the renewed Central token is held in memory only: the token state file could not be written")
	}
	return snap, nil
}

func (r *APReader) Close(context.Context) error {
	r.mu.Lock()
	r.closed = true
	feeds, st := r.feeds, r.st
	r.feeds, r.st = nil, nil
	r.mu.Unlock()
	for _, f := range feeds {
		f.unsubscribe(st)
	}
	return nil
}

// cachedBSSIDs returns the BSSID list, read again when it is older than
// BSSIDEvery.
func (r *APReader) cachedBSSIDs(ctx context.Context, read func(context.Context) ([]bssid, error)) ([]bssid, error) {
	every := r.BSSIDEvery
	if every == 0 {
		every = time.Hour
	}
	r.mu.Lock()
	have, at := r.bssids, r.bssidAt
	r.mu.Unlock()
	if have != nil && every > 0 && r.now().Sub(at) < every {
		return have, nil
	}
	got, err := read(ctx)
	if err != nil {
		return nil, err
	}
	if got == nil {
		got = []bssid{}
	}
	r.mu.Lock()
	r.bssids, r.bssidAt = got, r.now()
	r.mu.Unlock()
	return got, nil
}

// radioSet collects radios by band: a second radio on a band the first
// already has cannot be shown by a persona and is reported, not duplicated.
type radioSet struct {
	radios []model.APRadio
	seen   map[string]bool
	warns  []string
}

func (s *radioSet) add(r model.APRadio) bool {
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	if s.seen[r.Band] {
		s.warns = append(s.warns, fmt.Sprintf("the access point has a second radio on %s GHz; only the first is reported", r.Band))
		return false
	}
	s.seen[r.Band] = true
	s.radios = append(s.radios, r)
	return true
}

// wlanSet collects the AP's networks, their bands and the BSSID of each band.
type wlanSet struct {
	order []string
	by    map[string]*model.APWLAN
}

func (s *wlanSet) get(ssid string) *model.APWLAN {
	if s.by == nil {
		s.by = map[string]*model.APWLAN{}
	}
	w, ok := s.by[ssid]
	if !ok {
		w = &model.APWLAN{SSID: ssid}
		s.by[ssid] = w
		s.order = append(s.order, ssid)
	}
	return w
}

func (s *wlanSet) band(ssid, band string) {
	w := s.get(ssid)
	for _, b := range w.Bands {
		if b == band {
			return
		}
	}
	w.Bands = append(w.Bands, band)
}

func (s *wlanSet) bssid(ssid, band, mac string) {
	s.band(ssid, band)
	w := s.get(ssid)
	if w.BSSIDs == nil {
		w.BSSIDs = map[string]string{}
	}
	if _, dup := w.BSSIDs[band]; !dup {
		w.BSSIDs[band] = mac
	}
}

func (s *wlanSet) list() []model.APWLAN {
	var out []model.APWLAN
	for _, name := range s.order {
		if w := s.by[name]; len(w.Bands) > 0 {
			out = append(out, *w)
		}
	}
	return out
}

var _ connector.APReader = (*APReader)(nil)
