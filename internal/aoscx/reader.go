package aoscx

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

// Reader is the AOS-CX implementation of connector.SwitchReader: it reads the
// switch's REST API through a Session and returns the vendor-neutral snapshot.
// It reads only; the Session's own allowlist still guards every request.
type Reader struct {
	S *Session
	// Layout, if set, is used instead of deriving one (the service has already
	// chosen its persona from a layout found at start).
	Layout []PortSpec
	// Clients adds the MAC table and LLDP neighbours to each snapshot.
	Clients bool
	// Source labels snapshots ("aoscx-live" when empty).
	Source string
	// Now is the clock (time.Now when nil); tests set it.
	Now func() time.Time

	mu       sync.Mutex
	layout   []PortSpec
	lastKey  string
	nWarning int
	// Warnings is the discovery report from the last Fetch (extra or missing ports,
	// speed mismatches, VSF members) and PartialErrors lists per-port problems that did not
	// fail the poll; both are for the caller's log.
	warnings []string
	partial  []string
	// The base MAC does not change: read once. A failed read is logged and not
	// repeated, so an unsupported attribute is one refused request, not one per poll.
	chassisTried bool
	chassisMAC   string
	noPoE        bool // the last Fetch found a switch that answers PoE reads without PoE power
	// budgetNote is what the last Fetch had to say about the PoE budget read
	// ("" = read). It is logged when it changes, not on every poll: a switch
	// without PoE never has a budget to read.
	budgetNote string
}

// NewReader wraps an open Session.
func NewReader(s *Session) *Reader { return &Reader{S: s} }

func (r *Reader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// LayoutWarnings is how many discovery warnings the last Fetch found (for the status page).
func (r *Reader) LayoutWarnings() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.nWarning
}

var _ connector.SwitchReader = (*Reader)(nil)

func (r *Reader) Vendor() string { return "aoscx" }

// Identify derives the physical port layout from the device and probes PoE and
// the chassis part number. A PoE or part-number read that fails is left unknown.
func (r *Reader) Identify(ctx context.Context) (connector.Identity, error) {
	ifaces, err := r.S.FetchInterfaces(ctx)
	if err != nil {
		return connector.Identity{}, err
	}
	layout := DeriveLayout(ifaces)
	r.mu.Lock()
	r.layout = layout
	r.mu.Unlock()
	id := connector.Identity{Layout: append([]model.PortSpec(nil), layout...)}
	if p, err := r.S.ProbePoE(ctx, layout); err == nil {
		id.PoE = &p
	}
	if sku, err := r.S.FetchPartNumber(ctx); err == nil {
		id.SKU = sku
	}
	return id, nil
}

// Fetch reads one observation against the layout found by Identify (which it
// calls first if nobody has).
func (r *Reader) Fetch(ctx context.Context) (model.SwitchSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.SwitchSnapshot{}, err
	}
	r.mu.Lock()
	layout := r.layout
	if layout == nil && r.Layout != nil {
		layout, r.layout = r.Layout, r.Layout
	}
	r.mu.Unlock()
	if layout == nil {
		if _, err := r.Identify(ctx); err != nil {
			return model.SwitchSnapshot{}, err
		}
		r.mu.Lock()
		layout = r.layout
		r.mu.Unlock()
	}
	src := r.Source
	if src == "" {
		src = "aoscx-live"
	}
	res, err := r.S.FetchSwitch(ctx, layout, src, r.now())
	for _, pe := range res.PartialErrors {
		log.Printf("aoscx partial: %s", pe)
	}
	r.mu.Lock()
	r.warnings = append([]string(nil), res.Layout.Warnings...)
	r.partial = append([]string(nil), res.PartialErrors...)
	r.nWarning = len(res.Layout.Warnings)
	key := strings.Join(res.Layout.Warnings, "\n")
	changed := key != r.lastKey
	r.lastKey = key
	r.mu.Unlock()
	// layout findings are logged when they change, not on every poll
	if changed {
		for _, w := range res.Layout.Warnings {
			log.Printf("aoscx layout warning: %s", w)
		}
		if key == "" && err == nil {
			log.Printf("aoscx layout check: %s", LayoutSummary(layout, res.Layout))
		}
	}
	r.mu.Lock()
	poeChanged := err == nil && res.NoPoE != r.noPoE
	if err == nil {
		r.noPoE = res.NoPoE
	}
	r.mu.Unlock()
	if poeChanged && res.NoPoE {
		log.Printf("aoscx: %s", NoPoENote)
	} else if poeChanged {
		log.Printf("aoscx: the switch now reports PoE power; its ports' PoE state is reported again")
	}
	if errors.Is(err, ErrLayoutMismatch) {
		log.Printf("aoscx: %v (refusing to report state for this device)", err)
	}
	if err != nil {
		return model.SwitchSnapshot{}, err
	}
	// real uptime and hostname replace the emulator's invented ones
	if si, serr := r.S.FetchSystem(ctx, r.now()); serr != nil {
		log.Printf("aoscx system info not read this poll (health stays unknown): %v", serr)
	} else {
		si.Apply(&res.Snapshot)
	}
	r.mu.Lock()
	tried := r.chassisTried
	r.chassisTried = true
	r.mu.Unlock()
	if !tried {
		mac, merr := r.S.FetchSystemMAC(ctx)
		if merr != nil {
			log.Printf("aoscx base MAC not read (the topology will not number the upstream port of the uplink; not tried again until restart): %v", merr)
		}
		r.mu.Lock()
		r.chassisMAC = mac
		r.mu.Unlock()
	}
	r.mu.Lock()
	res.Snapshot.ChassisMAC = r.chassisMAC
	r.mu.Unlock()
	if cpu, mem, uerr := r.S.FetchUtilization(ctx); uerr != nil {
		log.Printf("aoscx CPU/memory not read this poll (left unknown): %v", uerr)
	} else {
		res.Snapshot.CPUPct, res.Snapshot.MemPct = model.Some(cpu), model.Some(mem)
	}
	w, perr := r.S.FetchPoEBudget(ctx)
	note := ""
	switch {
	case perr == nil:
		res.Snapshot.PoEBudgetW = model.Some(w)
	case errors.Is(perr, ErrNoPoEBudget) && res.NoPoE:
		note = "none" // said above with the no-PoE note; not a failed read
	case errors.Is(perr, ErrNoPoEBudget):
		note = "the switch reports no PoE power budget (the controller is told none); not said again while that stays so"
	default:
		note = "PoE budget not read (the controller is told none; not said again while the reason stays the same): " + perr.Error()
	}
	r.mu.Lock()
	prev := r.budgetNote
	r.budgetNote = note
	r.mu.Unlock()
	switch {
	case note == prev || note == "none":
	case note == "":
		log.Printf("aoscx: the PoE budget is read again")
	default:
		log.Printf("aoscx: %s", note)
	}
	if r.Clients {
		ci, cerr := r.S.FetchClients(ctx, layout)
		if cerr != nil {
			log.Printf("aoscx client tables not read this poll (reported as unknown, not empty): %v", cerr)
		} else {
			for _, p := range ci.Partial {
				log.Printf("aoscx clients partial: %s", p)
			}
			ci.Apply(&res.Snapshot)
		}
	}
	return res.Snapshot, nil
}

// Warnings returns the discovery warnings and partial errors of the last Fetch.
func (r *Reader) Warnings() (discovery, partial []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.warnings...), append([]string(nil), r.partial...)
}

// Close logs out. It is safe to call twice.
func (r *Reader) Close(ctx context.Context) error {
	return r.S.Close(ctx) // already a no-op once logged out
}
