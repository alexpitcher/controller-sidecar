package mist

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// APReader reads one Mist-managed access point; it implements connector.APReader.
type APReader struct {
	Client *Client
	MAC    string // the AP's MAC, any spelling
	// Names copies client hostnames into the snapshot (telemetry.include_real_client_names).
	Names bool
	// Source labels snapshots ("mist-live" when empty).
	Source string
	// Enrich, if set, adds data the core read does not cover (WLAN list,
	// neighbours, spectrum, attempts). It runs only after a successful core read.
	Enrich func(ctx context.Context, snap *model.APSnapshot)
	// Now is the clock (time.Now when nil); tests set it.
	Now func() time.Time

	mu     sync.Mutex
	closed bool
}

// ClientIdleAge is how long a station's last_seen may stand still while Mist still lists
// it. Mist's stats/clients ignores its duration parameter and returns the AP's live
// station table, dropping a departed client within about two minutes (lab evidence,
// the test-bed record, 2026-12-08), while an idle associated phone's last_seen stops moving until
// Mist's own inactivity deauth after about 30 minutes: ten minutes made a sleeping,
// associated phone vanish from the controller.
const ClientIdleAge = 35 * time.Minute

func (r *APReader) Vendor() string { return "mist-ap" }

func (r *APReader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Identify reads the AP's model and which radio bands it reports.
func (r *APReader) Identify(ctx context.Context) (connector.APIdentity, error) {
	if err := ctx.Err(); err != nil {
		return connector.APIdentity{}, err
	}
	stats, err := r.Client.GetAPStats(ctx)
	if err != nil {
		return connector.APIdentity{}, err
	}
	ap, ok := find(stats, r.MAC)
	if !ok {
		return connector.APIdentity{}, ErrAPNotFound
	}
	if ap.Model == nil || *ap.Model == "" {
		return connector.APIdentity{}, errors.New("mist: the AP reports no model")
	}
	id := connector.APIdentity{Model: *ap.Model}
	if rs := ap.RadioStat; rs != nil {
		if rs.Band24 != nil {
			id.Bands = append(id.Bands, "2.4")
		}
		if rs.Band5 != nil {
			id.Bands = append(id.Bands, "5")
		}
		if rs.Band6 != nil {
			id.Bands = append(id.Bands, "6")
		}
	}
	return id, nil
}

// Fetch reads the site's AP stats and wireless clients and builds the snapshot.
func (r *APReader) Fetch(ctx context.Context) (model.APSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.APSnapshot{}, err
	}
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return model.APSnapshot{}, errors.New("mist: reader closed")
	}
	stats, err := r.Client.GetAPStats(ctx)
	if err != nil {
		return model.APSnapshot{}, err
	}
	cr, err := r.Client.GetWirelessClients(ctx, "5m", 1000)
	if err != nil {
		return model.APSnapshot{}, err
	}
	if cr.MaybeTruncated {
		log.Printf("mist: client list is exactly the requested limit; some clients may be missing")
	}
	src := r.Source
	if src == "" {
		src = "mist-live"
	}
	snap, err := NormalizeAP(stats, cr.Clients, r.MAC, src, r.now(), NormalizeOptions{IncludeNames: r.Names, MaxClientAge: ClientIdleAge})
	if err != nil {
		return snap, err
	}
	if r.Enrich != nil {
		r.Enrich(ctx, &snap)
	}
	return snap, nil
}

func (r *APReader) Close(context.Context) error {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	return nil
}

var _ connector.APReader = (*APReader)(nil)

// SwitchReader reads one Mist-managed switch; it implements connector.SwitchReader.
//
// Mist does not report a switch's physical front-panel layout, and its port
// naming differs by vendor family, so the reader never derives one: the
// operator supplies it (Layout) and NormalizeSwitch matches Mist's port ids
// against it exactly, failing loudly rather than mapping by guess.
type SwitchReader struct {
	Client *Client
	MAC    string
	Layout []model.PortSpec
	Source string // "mist-switch-live" when empty
	Now    func() time.Time

	mu       sync.Mutex
	closed   bool
	lastWarn string
}

func (r *SwitchReader) Vendor() string { return "mist-switch" }

func (r *SwitchReader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Identify returns the supplied layout and the model Mist reports for the
// switch as the SKU (Mist's own model string, e.g. "EX4100-24T").
func (r *SwitchReader) Identify(ctx context.Context) (connector.Identity, error) {
	if err := ctx.Err(); err != nil {
		return connector.Identity{}, err
	}
	if len(r.Layout) == 0 {
		return connector.Identity{}, errors.New("mist-switch: Mist does not report a physical port layout; one must be supplied")
	}
	want, ok := model.NormalizeMAC(r.MAC)
	if !ok {
		return connector.Identity{}, errors.New("mist: bad switch MAC")
	}
	stats, err := r.Client.GetSwitchStats(ctx)
	if err != nil {
		return connector.Identity{}, err
	}
	id := connector.Identity{Layout: append([]model.PortSpec(nil), r.Layout...)}
	found := false
	for _, s := range stats {
		if m, _ := model.NormalizeMAC(s.MAC); m == want {
			found = true
			if s.Model != nil {
				id.SKU = *s.Model
			}
		}
	}
	if !found {
		return connector.Identity{}, ErrSwitchNotFound
	}
	return id, nil
}

// Fetch reads the site's switch stats and this switch's ports.
func (r *SwitchReader) Fetch(ctx context.Context) (model.SwitchSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.SwitchSnapshot{}, err
	}
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return model.SwitchSnapshot{}, errors.New("mist: reader closed")
	}
	stats, err := r.Client.GetSwitchStats(ctx)
	if err != nil {
		return model.SwitchSnapshot{}, err
	}
	ports, err := r.Client.GetSwitchPorts(ctx, r.MAC)
	if err != nil {
		return model.SwitchSnapshot{}, err
	}
	src := r.Source
	if src == "" {
		src = "mist-switch-live"
	}
	res, err := NormalizeSwitch(stats, ports, r.MAC, r.Layout, src, r.now())
	key := strings.Join(res.Warnings, "\n")
	r.mu.Lock()
	changed := key != r.lastWarn
	r.lastWarn = key
	r.mu.Unlock()
	if changed {
		for _, w := range res.Warnings {
			log.Printf("mist switch warning: %s", w)
		}
	}
	if errors.Is(err, ErrPortNaming) {
		log.Printf("%v (refusing to map by guess; run probe-mist to see Mist's port ids)", err)
	}
	if err != nil {
		return model.SwitchSnapshot{}, err
	}
	return res.Snapshot, nil
}

func (r *SwitchReader) Close(context.Context) error {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	return nil
}

var _ connector.SwitchReader = (*SwitchReader)(nil)
