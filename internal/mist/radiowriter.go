package mist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// RadioWriter is the Mist transport for AP radio settings. Facts it carries
// (docs/13): radio_config is read whole, one leaf is changed and the whole
// object is written (the spec does not say whether nested objects merge); a
// device-level radio_config overrides the site and cannot be deleted, so a
// revert of a created leaf writes the schema's neutral value.
type RadioWriter struct {
	C        *Client
	DeviceID string
}

func NewRadioWriter(c *Client, deviceID string) *RadioWriter {
	return &RadioWriter{C: c, DeviceID: deviceID}
}

func (*RadioWriter) Vendor() string { return "mist" }

var radioBandKey = map[string]string{"24": "band_24", "5": "band_5", "6": "band_6"}

func radioNeutral(setting string) json.RawMessage {
	switch setting {
	case "bandwidth":
		return json.RawMessage("0")
	case "disabled":
		return json.RawMessage("false")
	}
	return json.RawMessage("null")
}

func radioLeafValue(value string) json.RawMessage {
	if value == "auto" {
		return json.RawMessage("null")
	}
	return json.RawMessage(value)
}

func dropNullLeaves(rc json.RawMessage) json.RawMessage {
	var obj map[string]json.RawMessage
	if json.Unmarshal(rc, &obj) != nil {
		return rc
	}
	out := map[string]any{}
	for band, raw := range obj {
		var bm map[string]json.RawMessage
		if json.Unmarshal(raw, &bm) != nil {
			out[band] = raw
			continue
		}
		clean := map[string]json.RawMessage{}
		for k, v := range bm {
			if !rawNull(v) {
				clean[k] = v
			}
		}
		if len(clean) > 0 {
			out[band] = clean
		}
	}
	b, _ := json.Marshal(out)
	return b
}

func setRadioLeaf(rc json.RawMessage, band, setting string, leaf json.RawMessage) (json.RawMessage, error) {
	obj := map[string]json.RawMessage{}
	if rc != nil && !rawNull(rc) {
		if err := json.Unmarshal(rc, &obj); err != nil {
			return nil, err
		}
	}
	bm := map[string]json.RawMessage{}
	if b, ok := obj[band]; ok && !rawNull(b) {
		if err := json.Unmarshal(b, &bm); err != nil {
			return nil, err
		}
	}
	bm[setting] = leaf
	bb, _ := json.Marshal(bm)
	obj[band] = bb
	return json.Marshal(obj)
}

func readRadioLeaf(rc json.RawMessage, band, setting string) (json.RawMessage, bool) {
	if rc == nil || rawNull(rc) {
		return nil, false
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(rc, &obj) != nil {
		return nil, false
	}
	var bm map[string]json.RawMessage
	if json.Unmarshal(obj[band], &bm) != nil {
		return nil, false
	}
	v, ok := bm[setting]
	return v, ok
}

func radioManaged(rc json.RawMessage) bool {
	var v struct {
		RRM  *bool `json:"rrm_managed"`
		Full *bool `json:"full_automatic_rrm"`
	}
	if json.Unmarshal(rc, &v) != nil {
		return false
	}
	return (v.RRM != nil && *v.RRM) || (v.Full != nil && *v.Full)
}

func (w *RadioWriter) ReadRadio(ctx context.Context, band, setting string) (connector.RadioState, error) {
	dev, err := w.C.GetDevice(ctx, w.DeviceID)
	if err != nil {
		return connector.RadioState{}, err
	}
	snap, _ := json.Marshal(dev)
	st := connector.RadioState{Snapshot: snap, Saved: map[string]json.RawMessage{}}
	rc, has := dev["radio_config"]
	if has && rawNull(rc) {
		has = false
	}
	if has {
		st.Explicit = true
		st.Saved["radio_config"] = rc
		st.Managed = radioManaged(rc)
		if v, ok := readRadioLeaf(rc, radioBandKey[band], setting); ok {
			st.HasValue, st.Value = true, string(v)
		}
	}
	return st, nil
}

func (w *RadioWriter) PlanRadio(cur connector.RadioState, band, setting, value string) (bool, bool, error) {
	if cur.Explicit {
		if cur.HasValue {
			if cur.Value == value || (value == "auto" && cur.Value == "null") {
				return true, false, nil
			}
		} else if value == "auto" {
			return true, false, nil
		}
	} else if value == "auto" {
		return true, false, nil
	}
	creates := !cur.Explicit || !cur.HasValue
	if _, err := setRadioLeaf(cur.Saved["radio_config"], radioBandKey[band], setting, radioLeafValue(value)); err != nil {
		return false, creates, fmt.Errorf("the existing radio_config is not understood, not writing: %w", err)
	}
	return false, creates, nil
}

func (w *RadioWriter) ApplyRadio(ctx context.Context, cur connector.RadioState, band, setting, value string) error {
	rc, err := setRadioLeaf(cur.Saved["radio_config"], radioBandKey[band], setting, radioLeafValue(value))
	if err != nil {
		return err
	}
	return w.C.PutRadioConfig(ctx, w.DeviceID, rc)
}

func (w *RadioWriter) RadioApplied(got, cur connector.RadioState, band, setting, value string) bool {
	want, err := setRadioLeaf(cur.Saved["radio_config"], radioBandKey[band], setting, radioLeafValue(value))
	if err != nil {
		return false
	}
	g, ok := got.Saved["radio_config"]
	return ok && rawEqual(dropNullLeaves(g), dropNullLeaves(want))
}

func (w *RadioWriter) OthersChanged(before, after connector.RadioState) []string {
	var b, a DeviceRaw
	if json.Unmarshal(before.Snapshot, &b) != nil || json.Unmarshal(after.Snapshot, &a) != nil {
		return []string{"(unreadable snapshot)"}
	}
	return DeviceOthersChanged(b, a, map[string]bool{"radio_config": true})
}

func (w *RadioWriter) RestoreRadio(_ context.Context, before connector.RadioState, band, setting string) (bool, error) {
	// own bounded context: a cancelled or timed-out caller cannot stop recovery
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	bk := radioBandKey[band]
	orig := before.Saved["radio_config"]
	if before.Explicit {
		if err := w.C.PutRadioConfig(ctx, w.DeviceID, orig); err != nil {
			return false, fmt.Errorf("restoring radio_config FAILED: %v (fix the AP by hand; the backup file has the original)", err)
		}
		if got, err := w.C.GetDevice(ctx, w.DeviceID); err == nil {
			if g, ok := got["radio_config"]; ok && rawEqual(g, orig) {
				return false, nil
			}
			// a merging server cannot drop a leaf that did not exist: set it neutral
			if !before.HasValue {
				nr, err := setRadioLeaf(orig, bk, setting, radioNeutral(setting))
				if err == nil && w.C.PutRadioConfig(ctx, w.DeviceID, nr) == nil {
					if got, err := w.C.GetDevice(ctx, w.DeviceID); err == nil {
						if g, ok := got["radio_config"]; ok && rawEqual(g, nr) {
							return true, nil
						}
					}
				}
			}
		}
		return false, errors.New("the restored radio_config does not read back as the original (fix by hand; the backup file has the original)")
	}
	// no device-level radio_config existed: set the leaf neutral
	nr, err := setRadioLeaf(nil, bk, setting, radioNeutral(setting))
	if err == nil && w.C.PutRadioConfig(ctx, w.DeviceID, nr) == nil {
		if got, gerr := w.C.GetDevice(ctx, w.DeviceID); gerr == nil {
			if g, ok := got["radio_config"]; ok && rawEqual(g, nr) {
				return true, nil
			}
		}
	}
	return false, errors.New("the AP had no device-level radio_config and it could not be set back to neutral (fix by hand)")
}

var _ connector.RadioWriter = (*RadioWriter)(nil)
