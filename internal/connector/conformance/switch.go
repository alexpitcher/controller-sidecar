// Package conformance is the test every SwitchReader must pass. A new
// connector's own test calls RunSwitch with a factory that builds the reader
// against a fake device; passing it is the entry ticket (docs/23, bar item 1).
package conformance

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// RunSwitch checks the contract's invariants on a reader built by newReader.
// The reader must be backed by a healthy fake device with at least one port.
func RunSwitch(t *testing.T, newReader func(t *testing.T) connector.SwitchReader) {
	t.Helper()
	ctx := context.Background()

	t.Run("vendor name", func(t *testing.T) {
		r := newReader(t)
		defer r.Close(ctx)
		if r.Vendor() == "" {
			t.Fatal("Vendor() must name the connector")
		}
	})

	t.Run("identify gives a layout without guessing", func(t *testing.T) {
		r := newReader(t)
		defer r.Close(ctx)
		id, err := r.Identify(ctx)
		if err != nil {
			t.Fatalf("Identify: %v", err)
		}
		if err := CheckIdentity(id); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("fetch is a fresh ok snapshot covering the layout", func(t *testing.T) {
		r := newReader(t)
		defer r.Close(ctx)
		id, err := r.Identify(ctx)
		if err != nil {
			t.Fatal(err)
		}
		before := time.Now().Add(-time.Second)
		snap, err := r.Fetch(ctx)
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if err := CheckSnapshot(snap, id, before, time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("fetch twice is stable in shape", func(t *testing.T) {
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
		if len(a.Ports) != len(b.Ports) {
			t.Fatalf("port count changed between polls: %d then %d", len(a.Ports), len(b.Ports))
		}
	})

	t.Run("a cancelled context is an error, not a snapshot or a panic", func(t *testing.T) {
		r := newReader(t)
		defer r.Close(ctx)
		if _, err := r.Identify(ctx); err != nil {
			t.Fatal(err)
		}
		c, cancel := context.WithCancel(ctx)
		cancel()
		if snap, err := r.Fetch(c); err == nil {
			t.Fatalf("Fetch on a cancelled context returned a snapshot: %+v", snap.Health)
		}
	})

	t.Run("close is safe twice", func(t *testing.T) {
		r := newReader(t)
		if _, err := r.Fetch(ctx); err != nil {
			t.Fatal(err)
		}
		if err := r.Close(ctx); err != nil {
			t.Fatalf("first Close: %v", err)
		}
		if err := r.Close(ctx); err != nil {
			t.Fatalf("second Close: %v", err)
		}
	})
}

// CheckIdentity reports the first way an Identity breaks the contract.
func CheckIdentity(id connector.Identity) error {
	if len(id.Layout) == 0 {
		return fmt.Errorf("Identify returned no ports")
	}
	seen := map[string]bool{}
	for _, p := range id.Layout {
		if p.NativeID == "" {
			return fmt.Errorf("a port has no NativeID: %+v", p)
		}
		if seen[p.NativeID] {
			return fmt.Errorf("duplicate port %q", p.NativeID)
		}
		seen[p.NativeID] = true
	}
	return nil
}

// CheckSnapshot reports the first way a snapshot breaks the contract. lo and hi
// bound when it may have been observed.
func CheckSnapshot(snap model.SwitchSnapshot, id connector.Identity, lo, hi time.Time) error {
	if snap.Health != model.SourceOK {
		return fmt.Errorf("health %q, want ok", snap.Health)
	}
	if snap.ObservedAt.Before(lo) || snap.ObservedAt.After(hi) {
		return fmt.Errorf("ObservedAt %v is not now", snap.ObservedAt)
	}
	if snap.Source == "" {
		return fmt.Errorf("Source must say where the data came from")
	}
	if len(snap.Ports) != len(id.Layout) {
		return fmt.Errorf("%d ports in the snapshot, %d in the layout", len(snap.Ports), len(id.Layout))
	}
	for i, p := range snap.Ports {
		if p.NativeID == "" {
			return fmt.Errorf("a snapshot port has no NativeID: %+v", p)
		}
		if p.NativeID != id.Layout[i].NativeID {
			return fmt.Errorf("snapshot port %d is %q, the layout says %q: order must follow the layout", i, p.NativeID, id.Layout[i].NativeID)
		}
	}
	return nil
}
