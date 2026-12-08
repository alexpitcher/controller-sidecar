package mist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// WLANWriter is the Mist transport for Wi-Fi networks. Facts it carries: the
// derived WLAN list says for_site=false for an organisation-template network;
// the client registers each id before an edit or delete; the auth object holds
// the pre-shared key and is only ever compared on type, psk and pairwise.
type WLANWriter struct {
	C *Client
}

func NewWLANWriter(c *Client) *WLANWriter { return &WLANWriter{C: c} }

func (*WLANWriter) Vendor() string { return "mist" }

const wlanRecoveryTimeout = 60 * time.Second

// pairwiseFor maps the security class to Mist's pairwise list (Mist WLAN schema:
// wpa1-ccmp, wpa1-tkip, wpa2-ccmp, wpa2-tkip, wpa3).
func pairwiseFor(security string) []string {
	switch security {
	case "wpa2-psk", "":
		return []string{"wpa2-ccmp"}
	case "wpa2-wpa3-psk":
		return []string{"wpa2-ccmp", "wpa3"}
	case "wpa3-psk":
		return []string{"wpa3"}
	}
	return nil
}

func wlanLeaf(key, value string) (json.RawMessage, error) {
	switch key {
	case "enabled", "hide_ssid", "vlan_enabled", "isolation", "disable_uapsd":
		if value != "true" && value != "false" {
			return nil, fmt.Errorf("%s must be true or false", key)
		}
		return json.RawMessage(value), nil
	case "roam_mode":
		if value != "NONE" && value != "11r" {
			return nil, fmt.Errorf("%s must be NONE or 11r", key)
		}
		return json.Marshal(value)
	case "vlan_id", "max_num_clients":
		n, err := strconv.Atoi(value)
		if err != nil {
			return nil, fmt.Errorf("%s must be an integer", key)
		}
		return json.RawMessage(strconv.Itoa(n)), nil
	case "bands":
		return json.Marshal(strings.Split(value, ","))
	}
	return nil, fmt.Errorf("key %q is not editable", key)
}

func defaultWLANLeaf(key string) (string, json.RawMessage, bool) {
	switch key {
	case "isolation", "disable_uapsd":
		return "false", json.RawMessage("false"), true
	case "roam_mode":
		return "NONE", json.RawMessage(`"NONE"`), true
	}
	return "", nil, false
}

// canonicalWLAN renders a stored value as the guard's canonical string.
func canonicalWLAN(raw json.RawMessage) string {
	var l []string
	if json.Unmarshal(raw, &l) == nil {
		return strings.Join(l, ",")
	}
	return strings.Trim(string(raw), `"`)
}

func (w *WLANWriter) FindWLAN(ctx context.Context, ssid string) (connector.WLANRef, bool, error) {
	raw, err := w.C.GetAny(ctx, "/wlans/derived", nil)
	if err != nil {
		return connector.WLANRef{}, false, err
	}
	var list []struct {
		ID      string `json:"id"`
		SSID    string `json:"ssid"`
		ForSite *bool  `json:"for_site"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return connector.WLANRef{}, false, errors.New("undecodable WLAN list")
	}
	var found []connector.WLANRef
	for _, x := range list {
		if x.SSID == ssid {
			r := connector.WLANRef{ID: x.ID, ForSite: true}
			if x.ForSite != nil {
				r.ForSite, r.SiteKnown = *x.ForSite, true
			}
			found = append(found, r)
		}
	}
	switch len(found) {
	case 0:
		return connector.WLANRef{}, false, nil
	case 1:
		return found[0], true, nil
	}
	return connector.WLANRef{}, false, fmt.Errorf("%d WLANs share the SSID %q: refusing to pick one", len(found), ssid)
}

func (w *WLANWriter) DuplicateSSIDs(ctx context.Context) ([]string, error) {
	raw, err := w.C.GetAny(ctx, "/wlans/derived", nil)
	if err != nil {
		return nil, err
	}
	var list []struct {
		SSID string `json:"ssid"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, errors.New("undecodable WLAN list")
	}
	n := map[string]int{}
	for _, x := range list {
		n[x.SSID]++
	}
	var out []string
	for s, c := range n {
		if c > 1 {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out, nil
}

func (w *WLANWriter) readKey(ctx context.Context, id, key string) (connector.WLANSettingState, error) {
	cur, err := w.C.GetWLANRaw(ctx, id)
	if err != nil {
		return connector.WLANSettingState{}, err
	}
	v, ok := cur[key]
	if !ok || rawNull(v) {
		if defVal, defRaw, hasDef := defaultWLANLeaf(key); hasDef {
			return connector.WLANSettingState{Present: true, Value: defVal, Saved: defRaw}, nil
		}
		return connector.WLANSettingState{}, nil
	}
	return connector.WLANSettingState{Present: true, Value: canonicalWLAN(v), Saved: v}, nil
}

func (w *WLANWriter) ReadWLANSetting(ctx context.Context, id, key string) (connector.WLANSettingState, error) {
	return w.readKey(ctx, id, key)
}

func (w *WLANWriter) WLANSettingIs(st connector.WLANSettingState, key, value string) bool {
	if !st.Present {
		return false
	}
	want, err := wlanLeaf(key, value)
	return st.Value == value || (err == nil && rawEqual(st.Saved, want))
}

func (w *WLANWriter) put(ctx context.Context, id string, m map[string]json.RawMessage) error {
	if err := w.C.AllowWLANEdit(id); err != nil {
		return err
	}
	body, _ := json.Marshal(m)
	err := w.C.PutWLAN(ctx, id, body)
	if errors.Is(err, ErrAuth) {
		return fmt.Errorf("%w; %w", connector.ErrNoWriteAccess, err)
	}
	return err
}

func (w *WLANWriter) WriteWLANSetting(ctx context.Context, id, key, value string) error {
	leaf, err := wlanLeaf(key, value)
	if err != nil {
		return err
	}
	return w.put(ctx, id, map[string]json.RawMessage{key: leaf})
}

func (w *WLANWriter) WLANSettingApplied(ctx context.Context, id, key, value string) (bool, error) {
	want, err := wlanLeaf(key, value)
	if err != nil {
		return false, err
	}
	got, err := w.C.GetWLANRaw(ctx, id)
	if err != nil {
		return false, err
	}
	return rawEqual(got[key], want), nil
}

func (w *WLANWriter) RestoreWLANSetting(ctx context.Context, id, key string, saved connector.WLANSettingState) error {
	if err := w.put(ctx, id, map[string]json.RawMessage{key: saved.Saved}); err != nil {
		return err
	}
	got, err := w.C.GetWLANRaw(ctx, id)
	if err != nil || !rawEqual(got[key], saved.Saved) {
		return connector.ErrReadBackMismatch
	}
	return nil
}

// subAuth keeps only type, psk and pairwise so a read-back that adds defaults
// still compares equal.
func subAuth(raw json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	out := map[string]json.RawMessage{}
	for _, k := range []string{"type", "psk", "pairwise"} {
		if v, ok := m[k]; ok {
			out[k] = v
		}
	}
	b, _ := json.Marshal(out)
	return b
}

func authObject(security, psk string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"type": "psk", "psk": psk, "pairwise": pairwiseFor(security)})
	return b
}

func (w *WLANWriter) ReadWLANAuth(ctx context.Context, id string) (connector.WLANSettingState, error) {
	st, err := w.readKey(ctx, id, "auth")
	st.Value = "" // the auth object holds the passphrase: never exposed as text
	return st, err
}

func (w *WLANWriter) WLANAuthIs(st connector.WLANSettingState, security, psk string) bool {
	return st.Present && rawEqual(subAuth(st.Saved), authObject(security, psk))
}

func (w *WLANWriter) WriteWLANAuth(ctx context.Context, id, security, psk string) error {
	return w.put(ctx, id, map[string]json.RawMessage{"auth": authObject(security, psk)})
}

func (w *WLANWriter) WLANAuthApplied(ctx context.Context, id, security, psk string) (bool, error) {
	got, err := w.C.GetWLANRaw(ctx, id)
	if err != nil {
		return false, err
	}
	return rawEqual(subAuth(got["auth"]), authObject(security, psk)), nil
}

func (w *WLANWriter) RestoreWLANAuth(ctx context.Context, id string, saved connector.WLANSettingState) error {
	if err := w.put(ctx, id, map[string]json.RawMessage{"auth": subAuth(saved.Saved)}); err != nil {
		return err
	}
	got, err := w.C.GetWLANRaw(ctx, id)
	if err != nil || !rawEqual(subAuth(got["auth"]), subAuth(saved.Saved)) {
		return connector.ErrReadBackMismatch
	}
	return nil
}

func (w *WLANWriter) CreateWLAN(ctx context.Context, spec connector.WLANSpec) (string, error) {
	if !ValidDeviceID(spec.APID) {
		return "", errors.New("no AP device id: a test SSID is applied to one AP only")
	}
	cb := map[string]any{
		"ssid": spec.SSID, "enabled": true, "hide_ssid": spec.Hidden, "vlan_enabled": true, "vlan_id": spec.VLAN,
		"bands": spec.Bands, "apply_to": "aps", "ap_ids": []string{spec.APID}, "auth": map[string]any{"type": "open"},
	}
	if spec.PSK != "" {
		cb["auth"] = map[string]any{"type": "psk", "psk": spec.PSK, "pairwise": pairwiseFor(spec.Security)}
	}
	if spec.VLAN == 0 {
		// explicit keys so a later VLAN change can be a verified,
		// exactly-revertible edit; vlan_id is ignored while disabled
		cb["vlan_enabled"], cb["vlan_id"] = false, 1
	}
	body, _ := json.Marshal(cb)
	id, err := w.C.CreateWLAN(ctx, body)
	if err != nil {
		return "", err
	}
	w.C.AllowWLANDelete(id)
	return id, nil
}

func (w *WLANWriter) WLANSSID(ctx context.Context, id string) (string, error) {
	got, err := w.C.GetWLANRaw(ctx, id)
	if err != nil {
		return "", err
	}
	var s string
	json.Unmarshal(got["ssid"], &s)
	return s, nil
}

func (w *WLANWriter) DeleteWLAN(ctx context.Context, id string) error {
	if err := w.C.AllowWLANDelete(id); err != nil {
		return err
	}
	return w.C.DeleteWLAN(ctx, id)
}

var _ connector.WLANWriter = (*WLANWriter)(nil)
