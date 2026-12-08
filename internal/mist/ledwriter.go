package mist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// LEDWriter is the Mist transport for the AP indicator LED. The facts it
// carries (see writeguard history, observed on the real AP 2026-11-14): an AP
// inherits its LED from the site setting; writing the device creates a
// device-level override; a null led is stored as a literal null and cannot be
// removed by any allowlisted request, so a revert of an AP that had no
// override writes an explicit value equal to the inherited one.
type LEDWriter struct {
	C        *Client
	DeviceID string
}

func NewLEDWriter(c *Client, deviceID string) *LEDWriter { return &LEDWriter{C: c, DeviceID: deviceID} }

func (*LEDWriter) Vendor() string { return "mist" }

func rawNull(r json.RawMessage) bool { return strings.TrimSpace(string(r)) == "null" }

func rawEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return string(a) == string(b)
	}
	return reflect.DeepEqual(x, y)
}

func ledEnabledOf(r json.RawMessage) (bool, bool) {
	var v struct {
		Enabled *bool `json:"enabled"`
	}
	if json.Unmarshal(r, &v) != nil || v.Enabled == nil {
		return false, false
	}
	return *v.Enabled, true
}

// DeviceOthersChanged lists the device keys (other than skip and the
// server-maintained modified_time) whose values differ, appeared or went.
// Key names only: values can carry identifiers.
func DeviceOthersChanged(before, after DeviceRaw, skip map[string]bool) []string {
	var bad []string
	seen := map[string]bool{}
	for k, bv := range before {
		if skip[k] || k == "modified_time" {
			continue
		}
		seen[k] = true
		if av, ok := after[k]; !ok || !rawEqual(bv, av) {
			bad = append(bad, k)
		}
	}
	for k := range after {
		if !skip[k] && k != "modified_time" && !seen[k] {
			bad = append(bad, k)
		}
	}
	sort.Strings(bad)
	return bad
}

func (w *LEDWriter) ReadLED(ctx context.Context) (connector.LEDState, error) {
	dev, err := w.C.GetDevice(ctx, w.DeviceID)
	if err != nil {
		return connector.LEDState{}, err
	}
	snap, _ := json.Marshal(dev)
	st := connector.LEDState{Snapshot: snap, Saved: map[string]json.RawMessage{}}
	if l, ok := dev["led"]; ok {
		st.Explicit, st.Undoable = true, true
		st.Saved["led"] = l
		var b bytes.Buffer
		if json.Compact(&b, l) == nil {
			st.Describe = "device-level " + b.String()
		} else {
			st.Describe = "device-level unreadable"
		}
		if en, ok := ledEnabledOf(l); ok {
			st.On = &en
		}
	} else {
		st.Describe = "inherited (no device-level led setting)"
	}
	if stat, err := w.C.GetAPStatRaw(ctx, w.DeviceID); err == nil {
		if l, ok := stat["led"]; ok && !rawNull(l) {
			st.Saved["effective"] = l
			if !st.Explicit {
				st.Undoable = true
			}
		}
	}
	return st, nil
}

func (w *LEDWriter) WriteLED(ctx context.Context, on bool) error {
	body, _ := json.Marshal(map[string]any{"enabled": on})
	return w.C.PutLED(ctx, w.DeviceID, body)
}

func (w *LEDWriter) OthersChanged(before, after connector.LEDState) []string {
	var b, a DeviceRaw
	if json.Unmarshal(before.Snapshot, &b) != nil || json.Unmarshal(after.Snapshot, &a) != nil {
		return []string{"(unreadable snapshot)"}
	}
	return DeviceOthersChanged(b, a, map[string]bool{"led": true})
}

func (w *LEDWriter) SameLED(a, b connector.LEDState) bool {
	al, aok := a.Saved["led"]
	bl, bok := b.Saved["led"]
	return (!aok && !bok) || (aok && bok && rawEqual(al, bl))
}

const ledRecoveryTimeout = 60 * time.Second

func (w *LEDWriter) RestoreLED(_ context.Context, before connector.LEDState) (bool, error) {
	// own bounded context: a cancelled or timed-out caller cannot stop recovery
	ctx, cancel := context.WithTimeout(context.Background(), ledRecoveryTimeout)
	defer cancel()
	orig, had := before.Saved["led"]
	if had {
		// A device-level value existed (possibly a literal null): put it back exactly.
		if err := w.C.PutLED(ctx, w.DeviceID, orig); err != nil {
			return false, fmt.Errorf("restoring the led override FAILED: %v (fix the AP's LED setting by hand)", err)
		}
		got, err := w.C.GetDevice(ctx, w.DeviceID)
		if l, ok := got["led"]; err != nil || !ok || !rawEqual(l, orig) {
			return false, errors.New("the restored led override does not match the original (fix by hand)")
		}
		return false, nil
	}
	// No device-level value existed and none can be deleted: write an explicit
	// value equal to the inherited one (never null).
	eff, ok := before.Saved["effective"]
	if !ok {
		return false, errors.New("the AP had no device-level led setting, Mist cannot delete one, and the inherited value is unknown; " +
			"set the LED explicitly in the Mist UI (fix by hand)")
	}
	if err := w.C.PutLED(ctx, w.DeviceID, eff); err != nil {
		return false, fmt.Errorf("the explicit restore FAILED: %v (fix the AP's LED setting by hand)", err)
	}
	got, err := w.C.GetDevice(ctx, w.DeviceID)
	if l, ok := got["led"]; err != nil || !ok || !rawEqual(l, eff) {
		return false, errors.New("the explicit restore did not read back as the inherited value (fix by hand)")
	}
	return true, nil
}

func (w *LEDWriter) LiveLED(ctx context.Context) (bool, bool) {
	st, err := w.C.GetAPStatRaw(ctx, w.DeviceID)
	if err != nil {
		return false, false
	}
	l, ok := st["led"]
	if !ok {
		return false, false
	}
	return ledEnabledOf(l)
}

var _ connector.LEDWriter = (*LEDWriter)(nil)
