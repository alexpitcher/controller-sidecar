package central

import (
	"context"
	"errors"
	"fmt"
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
	// default: ten minutes for Classic Central, whose daily quota every call
	// counts against, and every poll for new Central.
	BSSIDEvery time.Duration

	mu      sync.Mutex
	closed  bool
	bssids  []bssid
	bssidAt time.Time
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
	if r.Client.api == APINew {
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
	r.mu.Unlock()
	return nil
}

// cachedBSSIDs returns the BSSID list, read again when it is older than
// BSSIDEvery.
func (r *APReader) cachedBSSIDs(ctx context.Context, read func(context.Context) ([]bssid, error)) ([]bssid, error) {
	every := r.BSSIDEvery
	if every == 0 && r.Client.api == APIClassic {
		every = 10 * time.Minute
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
