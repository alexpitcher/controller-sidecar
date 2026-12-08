package main

// Managed link settings: forced speed/duplex set in UniFi becomes a verified
// CX user_config change (internal/linkintent, writeguard.DoLink). Same shape as
// lab_vlan_intent.go: the first text is a baseline, state survives a restart.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/linkintent"
	"github.com/alexpitcher/controller-sidecar/internal/render"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

type linkWriter interface {
	DoLink(ctx context.Context, o writeguard.LinkOp, dryRun bool) writeguard.LinkResult
	RevertLink(ctx context.Context, r writeguard.LinkResult) writeguard.LinkResult
}

type linkHandler struct {
	w              linkWriter
	pm             *render.PortMap
	apply          bool
	logf           func(string, ...any)
	uplinkWritable func(native string) bool
	path           string

	mu     sync.Mutex
	prev   linkintent.State // nil until a baseline exists
	first  map[string]writeguard.LinkResult
	counts map[string]int
}

func newLinkHandler(w linkWriter, pm *render.PortMap, apply bool, logf func(string, ...any)) *linkHandler {
	return &linkHandler{w: w, pm: pm, apply: apply, logf: logf, first: map[string]writeguard.LinkResult{}, counts: map[string]int{}}
}

type linkPersisted struct {
	Prev  linkintent.State            `json:"prev"`
	First map[string]linkSavedRestore `json:"first"`
}

type linkSavedRestore struct {
	Op     writeguard.LinkOp `json:"op"`
	Before json.RawMessage   `json:"before"`
	Mbps   int64             `json:"mbps,omitempty"` // link speed before the first change
}

func (h *linkHandler) load() {
	if h.path == "" {
		return
	}
	b, err := os.ReadFile(h.path)
	if err != nil {
		return
	}
	var p linkPersisted
	if json.Unmarshal(b, &p) != nil || p.Prev == nil {
		return
	}
	h.prev = p.Prev
	for port, r := range p.First {
		rr := writeguard.RestoreLinkResult(r.Op, r.Before)
		rr.BeforeMbps = r.Mbps
		h.first[port] = rr
	}
}

func (h *linkHandler) saveLocked() {
	if h.path == "" || h.prev == nil {
		return
	}
	p := linkPersisted{Prev: h.prev, First: map[string]linkSavedRestore{}}
	for port, r := range h.first {
		p.First[port] = linkSavedRestore{Op: r.Op, Before: r.Before(), Mbps: r.BeforeMbps}
	}
	b, _ := json.Marshal(p)
	tmp := h.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, h.path)
	}
}

func (h *linkHandler) Counts() map[string]int {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]int{}
	for k, v := range h.counts {
		out[k] = v
	}
	return out
}

func (h *linkHandler) bump(k string) { h.mu.Lock(); h.counts[k]++; h.mu.Unlock() }

func (h *linkHandler) native(idx int) (string, bool) {
	for _, e := range h.pm.Ports {
		if e.Idx == idx && (!e.Uplink || (h.uplinkWritable != nil && h.uplinkWritable(e.Native))) && e.Native != "" {
			return e.Native, true
		}
	}
	return "", false
}

func (h *linkHandler) handle(ctx context.Context, text string) {
	cur := linkintent.Parse(text)
	h.mu.Lock()
	prev := h.prev
	h.prev = cur
	h.saveLocked()
	h.mu.Unlock()
	if prev == nil && h.uplinkWritable != nil {
		prev = linkintent.State{} // lab-owned switch: apply what the controller already holds (lab E6)
	}
	if prev == nil {
		h.logf("link intent: baseline taken (%d forced port(s)); nothing is written for existing state", len(cur))
		return
	}
	for _, op := range linkintent.Diff(prev, cur) {
		port, ok := h.native(op.Port)
		if !ok {
			h.bump("ignored")
			h.logf("link intent: ignored: persona port %d is unmapped or an uplink; never written", op.Port)
			continue
		}
		dry := !h.apply
		switch op.Kind {
		case "force":
			r := h.w.DoLink(ctx, writeguard.LinkOp{Port: port, Speed: op.Mode.Speed, Duplex: op.Mode.Duplex}, dry)
			if r.Err == nil && !dry && !r.Applied && r.Verified {
				h.bump("ignored")
				h.logf("link intent: %s already set, nothing written", op)
			} else {
				h.report(op.String(), r.Err, dry)
			}
			if r.Err == nil && !dry && r.Applied {
				h.mu.Lock()
				if _, had := h.first[port]; !had { // keep the earliest: the state before this tool touched it
					h.first[port] = r
					h.saveLocked()
				}
				h.mu.Unlock()
			}
		case "restore":
			h.mu.Lock()
			saved, had := h.first[port]
			h.mu.Unlock()
			if !had {
				h.bump("ignored")
				h.logf("link intent: ignored: no saved pre-change state for port %s; not restored", port)
				continue
			}
			if dry {
				h.report(op.String(), nil, true)
				continue
			}
			r := h.w.RevertLink(ctx, saved)
			if r.Err == nil && !r.Reverted {
				r.Err = errNotConfirmed
			}
			if r.Err == nil {
				h.mu.Lock()
				delete(h.first, port)
				h.saveLocked()
				h.mu.Unlock()
			}
			h.report(op.String(), r.Err, false)
			if r.Err == nil {
				h.recoverSpeed(ctx, port, saved.BeforeMbps)
			}
		}
	}
}

// recoverSpeed handles what lab the lab-pair record (17:00Z) saw: after a port is held at a
// lower speed and then restored to automatic, the link can re-train LOWER than it
// was (5G -> 2.5G) and stay there. If it did, the speed it had is pinned once and
// the pin is removed again, which the lab showed brings it back. Anything that
// goes wrong is logged; the restored configuration is never left changed.
func (h *linkHandler) recoverSpeed(ctx context.Context, port string, want int64) {
	lw, ok := h.w.(interface {
		LinkSpeed(context.Context, string) (int64, bool, error)
	})
	if want <= 0 || !ok {
		return
	}
	// A port needs 30-40 s to come back after a speed change (lab, 17:15Z): wait up
	// to 90 s for link, then 15 s more once it is up in case it is still training
	// up, and only then compare with the speed it had.
	read := func() (int64, bool) {
		deadline := time.Now().Add(90 * time.Second)
		var upAt time.Time
		for {
			m, up, err := lw.LinkSpeed(ctx, port)
			up = up && err == nil
			if up && m >= want {
				return m, true
			}
			if up && upAt.IsZero() {
				upAt = time.Now()
			}
			if !up {
				upAt = time.Time{}
			}
			if ctx.Err() != nil || (!upAt.IsZero() && time.Since(upAt) >= 15*time.Second) || time.Now().After(deadline) {
				return m, up
			}
			select {
			case <-ctx.Done():
				return m, false
			case <-time.After(2 * time.Second):
			}
		}
	}
	got, up := read()
	if got >= want || !up {
		if !up {
			h.logf("link intent: WARNING port %s has no link after the restore (it had %d Mb/s before); not touched further", port, want)
		}
		return
	}
	// The lab showed that pinning and unpinning is not reliable (the unpin can itself
	// re-train the link lower, 17:21Z), so nothing more is written: the maintainer is told.
	h.bump("ignored")
	h.logf("link intent: WARNING port %s came back at %d Mb/s after the restore but had %d Mb/s before this tool first changed it. The configuration is back to automatic; the pair re-trained lower. Force %d once from UniFi (and back to auto) or bounce the link if it matters", port, got, want, want)
}

var errNotConfirmed = jsonErr("revert not confirmed by read-back")

type jsonErr string

func (e jsonErr) Error() string { return string(e) }

func (h *linkHandler) report(what string, err error, dry bool) {
	switch {
	case err != nil && errors.Is(err, writeguard.ErrDenied):
		h.bump("ignored")
		h.logf("link intent: ignored %s: %v", what, err)
	case err != nil:
		h.bump("failed")
		h.logf("link intent: FAILED %s: %v", what, err)
	case dry:
		h.bump("dry_run")
		h.logf("link intent: DRY RUN %s; run with -cx-writes-apply to write", what)
	default:
		h.bump("applied")
		h.logf("link intent: APPLIED %s verified by read-back", what)
	}
}
