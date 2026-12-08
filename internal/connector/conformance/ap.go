package conformance

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// RunAP checks the contract's invariants on an APReader built by newReader,
// which must be backed by a healthy fake access point.
func RunAP(t *testing.T, newReader func(t *testing.T) connector.APReader) {
	t.Helper()
	ctx := context.Background()

	t.Run("vendor name", func(t *testing.T) {
		r := newReader(t)
		defer r.Close(ctx)
		if r.Vendor() == "" {
			t.Fatal("Vendor() must name the connector")
		}
	})

	t.Run("identify names the model", func(t *testing.T) {
		r := newReader(t)
		defer r.Close(ctx)
		id, err := r.Identify(ctx)
		if err != nil {
			t.Fatalf("Identify: %v", err)
		}
		if err := CheckAPIdentity(id); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("fetch is a fresh ok snapshot", func(t *testing.T) {
		r := newReader(t)
		defer r.Close(ctx)
		before := time.Now().Add(-time.Second)
		snap, err := r.Fetch(ctx)
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if err := CheckAPSnapshot(snap, before, time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("fetch twice keeps the same radios", func(t *testing.T) {
		r := newReader(t)
		defer r.Close(ctx)
		a, err := r.Fetch(ctx)
		if err != nil {
			t.Fatal(err)
		}
		b, err := r.Fetch(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(a.Radios) != len(b.Radios) {
			t.Fatalf("radio count changed between polls: %d then %d", len(a.Radios), len(b.Radios))
		}
	})

	t.Run("a cancelled context is an error, not a snapshot or a panic", func(t *testing.T) {
		r := newReader(t)
		defer r.Close(ctx)
		c, cancel := context.WithCancel(ctx)
		cancel()
		if snap, err := r.Fetch(c); err == nil {
			t.Fatalf("Fetch on a cancelled context returned a snapshot: %+v", snap.Health)
		}
	})

	t.Run("close is safe twice", func(t *testing.T) {
		r := newReader(t)
		if err := r.Close(ctx); err != nil {
			t.Fatalf("first Close: %v", err)
		}
		if err := r.Close(ctx); err != nil {
			t.Fatalf("second Close: %v", err)
		}
	})
}

var validBands = map[string]bool{"2.4": true, "5": true, "6": true}

// CheckAPIdentity reports the first way an APIdentity breaks the contract.
func CheckAPIdentity(id connector.APIdentity) error {
	if id.Model == "" {
		return fmt.Errorf("Identify returned no model")
	}
	for _, b := range id.Bands {
		if !validBands[b] {
			return fmt.Errorf("band %q is not 2.4, 5 or 6", b)
		}
	}
	return nil
}

// CheckAPSnapshot reports the first way an AP snapshot breaks the contract.
func CheckAPSnapshot(snap model.APSnapshot, lo, hi time.Time) error {
	if snap.Health != model.SourceOK {
		return fmt.Errorf("health %q, want ok", snap.Health)
	}
	if snap.ObservedAt.Before(lo) || snap.ObservedAt.After(hi) {
		return fmt.Errorf("ObservedAt %v is not now", snap.ObservedAt)
	}
	if snap.Source == "" {
		return fmt.Errorf("Source must say where the data came from")
	}
	seen := map[string]bool{}
	for _, r := range snap.Radios {
		if !validBands[r.Band] {
			return fmt.Errorf("radio band %q is not 2.4, 5 or 6", r.Band)
		}
		if seen[r.Band] {
			return fmt.Errorf("two radios on band %s must be reported in Warnings, not duplicated silently", r.Band)
		}
		seen[r.Band] = true
	}
	for _, c := range snap.Clients {
		if _, ok := model.NormalizeMAC(c.MAC); !ok || c.MAC != mustMAC(c.MAC) {
			return fmt.Errorf("client MAC %q is not canonical lowercase colon form", c.MAC)
		}
	}
	return nil
}

func mustMAC(s string) string { m, _ := model.NormalizeMAC(s); return m }
