package aoscx

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// VLANWriter is the AOS-CX transport for connector.VLANWriter: the VLAN
// table (system/vlans) and per-port membership (vlan_mode, vlan_tag,
// vlan_trunks on the interface). Policy and verification are in
// internal/writeguard.
type VLANWriter struct{ S *Session }

func NewVLANWriter(s *Session) *VLANWriter { return &VLANWriter{S: s} }

var _ connector.VLANWriter = (*VLANWriter)(nil)

func (*VLANWriter) Vendor() string { return "aoscx" }

// PortVLANKeys are the three properties the writer may touch.
var PortVLANKeys = []string{"vlan_mode", "vlan_tag", "vlan_trunks"}

func (v *VLANWriter) ReadVLAN(ctx context.Context, id int) (string, bool, error) {
	raw, ok, err := v.S.RawVLAN(ctx, id)
	if err != nil || !ok {
		return "", ok, err
	}
	var name string
	json.Unmarshal(raw["name"], &name)
	return name, true, nil
}

func (v *VLANWriter) CreateVLAN(ctx context.Context, id int, name string) error {
	body, _ := json.Marshal(map[string]any{"id": id, "name": name, "admin": "up"})
	return v.S.Post(ctx, "system/vlans", body)
}

func (v *VLANWriter) DeleteVLAN(ctx context.Context, id int) error {
	return v.S.Delete(ctx, "system/vlans/"+strconv.Itoa(id))
}

func (v *VLANWriter) VLANUsers(ctx context.Context, id int) ([]string, error) {
	cfg, err := v.S.FetchPortConfig(ctx)
	if err != nil {
		return nil, err
	}
	var users []string
	for name, pc := range cfg {
		if pc.NativeVLAN == id || containsInt(pc.Trunks, id) {
			users = append(users, name)
		}
	}
	return users, nil
}

func containsInt(l []int, x int) bool {
	for _, y := range l {
		if y == x {
			return true
		}
	}
	return false
}

func stateOf(cur map[string]json.RawMessage) connector.PortVLANState {
	st := connector.PortVLANState{Native: TagID(cur["vlan_tag"]), Tagged: TrunkIDs(cur["vlan_trunks"]), Saved: map[string]json.RawMessage{}}
	for _, k := range PortVLANKeys {
		if val, ok := cur[k]; ok {
			st.Saved[k] = val
		}
	}
	return st
}

func (v *VLANWriter) ReadPortVLAN(ctx context.Context, port string) (connector.PortVLANState, error) {
	cur, err := v.S.RawPort(ctx, port)
	if err != nil {
		return connector.PortVLANState{}, err
	}
	return stateOf(cur), nil
}

func vlanRef(version string, id int) string {
	return "/rest/" + version + "/system/vlans/" + strconv.Itoa(id)
}

// tagValue renders a single VLAN reference in the form the port already uses:
// a map {"<id>": "<uri>"} (default) or a plain URI string.
func tagValue(existing json.RawMessage, version string, id int) json.RawMessage {
	if len(existing) > 0 && existing[0] == '"' {
		b, _ := json.Marshal(vlanRef(version, id))
		return b
	}
	b, _ := json.Marshal(map[string]string{strconv.Itoa(id): vlanRef(version, id)})
	return b
}

// trunksValue renders the trunk list in the existing form.
func trunksValue(existing json.RawMessage, version string, ids []int) json.RawMessage {
	if len(existing) > 0 && existing[0] == '[' {
		var l []string
		for _, id := range ids {
			l = append(l, vlanRef(version, id))
		}
		b, _ := json.Marshal(l)
		return b
	}
	m := map[string]string{}
	for _, id := range ids {
		m[strconv.Itoa(id)] = vlanRef(version, id)
	}
	b, _ := json.Marshal(m)
	return b
}

func isNative(mode string) bool { return mode == "native-untagged" || mode == "native-tagged" }

func modeOf(before map[string]json.RawMessage) string {
	var m string
	json.Unmarshal(before["vlan_mode"], &m)
	return m
}

// planAccess decides what "make VLAN id this port's native/access VLAN" writes.
// noop: it already is. A port that has tagged members keeps its trunk-style mode
// (an access port ignores its trunk list, lab 17:21Z); one an earlier run left as
// access is put back to native-untagged.
func planAccess(before map[string]json.RawMessage, version string, id int) (body map[string]json.RawMessage, noop bool) {
	mode := modeOf(before)
	native := isNative(mode)
	hasTrunks := len(TrunkIDs(before["vlan_trunks"])) > 0
	same := TagID(before["vlan_tag"]) == id
	body = map[string]json.RawMessage{}
	switch {
	case same && (native || mode == "access" && !hasTrunks):
		return nil, true
	case hasTrunks:
		if !native {
			body["vlan_mode"] = json.RawMessage(`"native-untagged"`)
		}
		if !same {
			body["vlan_tag"] = tagValue(before["vlan_tag"], version, id)
		}
	default:
		body["vlan_mode"] = json.RawMessage(`"access"`)
		body["vlan_tag"] = tagValue(before["vlan_tag"], version, id)
	}
	return body, false
}

func (v *VLANWriter) planTrunkAdd(before map[string]json.RawMessage, id int) (body map[string]json.RawMessage, noop bool) {
	ids := TrunkIDs(before["vlan_trunks"])
	native := isNative(modeOf(before))
	if containsInt(ids, id) && native {
		return nil, true // already true, mode included (lab E4)
	}
	body = map[string]json.RawMessage{}
	if !containsInt(ids, id) {
		ids = append(ids, id)
		body["vlan_trunks"] = trunksValue(before["vlan_trunks"], v.S.Version(), ids)
	}
	if !native {
		body["vlan_mode"] = json.RawMessage(`"native-untagged"`) // a tagged VLAN needs a trunk-style port; the native VLAN stays
	}
	return body, false
}

func (v *VLANWriter) PlanPortVLAN(cur connector.PortVLANState, mode string, id int) bool {
	switch mode {
	case "access":
		_, noop := planAccess(cur.Saved, v.S.Version(), id)
		return noop
	case "trunk-add":
		_, noop := v.planTrunkAdd(cur.Saved, id)
		return noop
	case "trunk-remove":
		return !containsInt(TrunkIDs(cur.Saved["vlan_trunks"]), id)
	}
	return false
}

func (v *VLANWriter) ApplyPortVLAN(ctx context.Context, port string, cur connector.PortVLANState, mode string, id int) error {
	var body map[string]json.RawMessage
	switch mode {
	case "access":
		body, _ = planAccess(cur.Saved, v.S.Version(), id)
	case "trunk-add":
		body, _ = v.planTrunkAdd(cur.Saved, id)
	case "trunk-remove":
		return v.removeTrunk(ctx, port, cur, id)
	default:
		return errors.New("aoscx: unknown VLAN mode " + mode)
	}
	pb, _ := json.Marshal(body)
	return v.S.Patch(ctx, "system/interfaces/"+url.PathEscape(port), pb)
}

// removeTrunk takes one VLAN out of a port's tagged list while the others stay
// on it: one PUT of the port's own writable object (lab pair, real v10.17,
// 2026-12-08, never leaves a gap). If the switch refuses the PUT it falls back
// to clearing the list and writing the rest, which does leave a short gap.
func (v *VLANWriter) removeTrunk(ctx context.Context, port string, cur connector.PortVLANState, id int) error {
	var want []int
	for _, t := range TrunkIDs(cur.Saved["vlan_trunks"]) {
		if t != id {
			want = append(want, t)
		}
	}
	if v.S.RemoveTrunks(ctx, port, want) == nil {
		return nil
	}
	path := "system/interfaces/" + url.PathEscape(port)
	if err := v.S.Patch(ctx, path, []byte(`{"vlan_trunks":null}`)); err != nil {
		return errors.New("clearing vlan_trunks: " + err.Error())
	}
	if len(want) == 0 {
		return nil
	}
	pb, _ := json.Marshal(map[string]json.RawMessage{"vlan_trunks": trunksValue(cur.Saved["vlan_trunks"], v.S.Version(), want)})
	return v.S.Patch(ctx, path, pb)
}

func (v *VLANWriter) PortVLANApplied(got connector.PortVLANState, mode string, id int) bool {
	switch mode {
	case "access":
		m := modeOf(got.Saved)
		okMode := m == "access" || isNative(m) && len(got.Tagged) > 0
		return okMode && got.Native == id
	case "trunk-add":
		return containsInt(got.Tagged, id)
	case "trunk-remove":
		return !containsInt(got.Tagged, id)
	}
	return false
}

// subsetInts reports whether every id of a is in b.
func subsetInts(a, b []int) bool {
	for _, x := range a {
		if !containsInt(b, x) {
			return false
		}
	}
	return true
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[int]int{}
	for _, x := range a {
		m[x]++
	}
	for _, x := range b {
		m[x]--
	}
	for _, c := range m {
		if c != 0 {
			return false
		}
	}
	return true
}

// restoreBody is what a restore writes from the saved properties: a property
// that was absent goes back to the AOS-CX default (access, VLAN 1).
func (v *VLANWriter) restoreBody(saved map[string]json.RawMessage) map[string]json.RawMessage {
	body := map[string]json.RawMessage{}
	for _, k := range PortVLANKeys {
		if val, ok := saved[k]; ok {
			body[k] = val
		}
	}
	if _, ok := body["vlan_mode"]; !ok {
		body["vlan_mode"] = json.RawMessage(`"access"`)
	}
	if _, ok := body["vlan_tag"]; !ok && string(body["vlan_mode"]) == `"access"` {
		body["vlan_tag"] = tagValue(nil, v.S.Version(), 1)
	}
	return body
}

func (v *VLANWriter) RestorePortVLAN(ctx context.Context, port string, saved map[string]json.RawMessage) error {
	body := v.restoreBody(saved)
	path := "system/interfaces/" + url.PathEscape(port)
	// Observed on FL.10.18.1002 (lab tester, 2026-12-07): a PATCH of vlan_trunks is
	// a MERGE. {} and [] change nothing, and a smaller map does not drop the
	// extra id; only null clears the property. So: clear first when the current
	// trunks differ from the saved ones, then write the saved ones (if any).
	wantTrunks := TrunkIDs(body["vlan_trunks"])
	delete(body, "vlan_trunks")
	if cur, err := v.S.RawPort(ctx, port); err == nil {
		curTrunks := TrunkIDs(cur["vlan_trunks"])
		if !sameInts(curTrunks, wantTrunks) {
			// Only removing VLANs: one PUT of the port's own writable object, so the
			// VLANs that stay never leave the port (lab pair, real v10.17, 2026-12-08).
			// Anything else, or a PUT the switch refuses, falls back to clear and re-add.
			if subsetInts(wantTrunks, curTrunks) && v.S.RemoveTrunks(ctx, port, wantTrunks) == nil {
				goto trunksDone
			}
			if err := v.S.Patch(ctx, path, []byte(`{"vlan_trunks":null}`)); err != nil {
				return errors.New("clearing vlan_trunks: " + err.Error())
			}
			if len(wantTrunks) > 0 {
				body["vlan_trunks"] = trunksValue(saved["vlan_trunks"], v.S.Version(), wantTrunks)
			}
		}
	} else if val, ok := saved["vlan_trunks"]; ok {
		body["vlan_trunks"] = val // cannot read the port: fall back to restoring the saved value as is
	}
trunksDone:
	if len(body) == 0 {
		body["vlan_mode"] = saved["vlan_mode"]
	}
	pb, _ := json.Marshal(body)
	return v.S.Patch(ctx, path, pb)
}

func (v *VLANWriter) PortVLANRestored(got connector.PortVLANState, saved map[string]json.RawMessage) bool {
	body := v.restoreBody(saved)
	return modeOf(got.Saved) == modeOf(body) && got.Native == TagID(body["vlan_tag"]) && sameInts(got.Tagged, TrunkIDs(body["vlan_trunks"]))
}
