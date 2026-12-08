package aoscx

// Per-port configuration of the real switch: VLAN membership and link
// aggregation, read from the AOS-CX Port resource (GET /system/interfaces?depth=2: the Port resource
// does not exist on FL.10.18.1002, observed 2026-12-06, so system/ports is a 404).
//
// The Port resource page was not retrievable when this was written, so the
// property names below (vlan_mode, vlan_tag, vlan_trunks, interfaces, lacp)
// are the ones the AOS-CX Ansible and pyaoscx tooling is known to use. They are
// UNVERIFIED against this firmware: `probe-shape` prints the real key names
// and `acceptance` check C7 counts what was parsed. A key that is not present
// leaves the field unknown; nothing is guessed.

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// PortConfig is one Port resource, reduced.
type PortConfig struct {
	Name       string
	VLANMode   string
	NativeVLAN int
	Trunks     []int
	Members    []string // interface names that belong to this port when it is a LAG
	LACP       string
}

func refTail(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		s = s[strings.LastIndex(s, "/")+1:]
		if d, err := url.PathUnescape(s); err == nil {
			s = d
		}
		return s
	}
	var o struct {
		Name string `json:"name"`
		ID   int    `json:"id"`
	}
	if json.Unmarshal(raw, &o) == nil {
		if o.Name != "" {
			return o.Name
		}
		if o.ID != 0 {
			return strconv.Itoa(o.ID)
		}
	}
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return strconv.Itoa(n)
	}
	return ""
}

// FetchPortConfig reads every Port resource.
func (s *Session) FetchPortConfig(ctx context.Context) (map[string]PortConfig, error) {
	b, err := s.Get(ctx, "system/interfaces?depth=2")
	if err != nil {
		return nil, err
	}
	var coll map[string]struct {
		Name       string          `json:"name"`
		VLANMode   string          `json:"vlan_mode"`
		VLANTag    json.RawMessage `json:"vlan_tag"`
		VLANTrunks json.RawMessage `json:"vlan_trunks"`
		Interfaces json.RawMessage `json:"interfaces"` // a list of references, or (real firmware at depth=2) an object keyed by member name
		LACP       string          `json:"lacp"`
		// Effective values: the switch's applied_* keys win over the configured ones.
		AppliedMode   string          `json:"applied_vlan_mode"`
		AppliedTag    json.RawMessage `json:"applied_vlan_tag"`
		AppliedTrunks json.RawMessage `json:"applied_vlan_trunks"`
		// LAG state objects (shape unverified: probe-shape reports only "object").
		LACPStatus json.RawMessage `json:"lacp_status"`
		BondStatus json.RawMessage `json:"bond_status"`
	}
	if err := json.Unmarshal(b, &coll); err != nil {
		return nil, errors.New("aoscx: ports: not a JSON object")
	}
	out := map[string]PortConfig{}
	for key, p := range coll {
		name := p.Name
		if name == "" {
			name = key
			if d, err := url.PathUnescape(name); err == nil {
				name = d
			}
			// the key is either a URI ("/rest/v10.18/system/interfaces/1%2F1%2F5")
			// or the bare name ("1/1/5"); only a URI is cut.
			if i := strings.LastIndex(name, "/system/interfaces/"); i >= 0 {
				name = name[i+len("/system/interfaces/"):]
				if d, err := url.PathUnescape(name); err == nil {
					name = d
				}
			}
		}
		pc := PortConfig{Name: name, VLANMode: p.VLANMode, LACP: p.LACP}
		pc.NativeVLAN = TagID(p.VLANTag)
		pc.Trunks = TrunkIDs(p.VLANTrunks)
		if p.AppliedMode != "" {
			pc.VLANMode = p.AppliedMode
		}
		if id := TagID(p.AppliedTag); id != 0 {
			pc.NativeVLAN = id
		}
		if t := TrunkIDs(p.AppliedTrunks); len(t) > 0 {
			pc.Trunks = t
		}
		sort.Ints(pc.Trunks)
		pc.Members = memberNames(p.Interfaces)
		sort.Strings(pc.Members)
		out[name] = pc
	}
	return out, nil
}

// ApplyPortConfig copies VLAN and aggregation configuration onto the snapshot's
// ports: a LAG port's members get LAG set to the LAG's name.
func ApplyPortConfig(snap *model.SwitchSnapshot, cfg map[string]PortConfig) {
	lagOf := map[string]string{}
	for name, pc := range cfg {
		if strings.HasPrefix(name, "lag") {
			for _, m := range pc.Members {
				lagOf[m] = name
			}
		}
	}
	for i := range snap.Ports {
		p := &snap.Ports[i]
		if pc, ok := cfg[p.NativeID]; ok {
			p.VLANMode, p.NativeVLAN, p.TrunkVLANs, p.LACP = pc.VLANMode, pc.NativeVLAN, pc.Trunks, pc.LACP
		}
		if l, ok := lagOf[p.NativeID]; ok {
			p.LAG = l
		}
	}
}

// TagID reads a single VLAN reference in any of the forms the REST API uses: a
// map {"<id>": "<uri>"}, a plain URI string, an object with an id, or a number.
// 0 means none or unrecognised.
func TagID(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) == nil {
		if id, ok := m["id"]; ok {
			var n int
			if json.Unmarshal(id, &n) == nil {
				return n
			}
		}
		for k := range m {
			if v, err := strconv.Atoi(k); err == nil {
				return v
			}
		}
		return 0
	}
	if v, err := strconv.Atoi(refTail(raw)); err == nil {
		return v
	}
	return 0
}

// TrunkIDs reads a VLAN reference collection: a map keyed by VLAN id or a list
// of references.
func TrunkIDs(raw json.RawMessage) []int {
	var out []int
	if len(raw) == 0 {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) == nil {
		for k := range m {
			if v, err := strconv.Atoi(k); err == nil {
				out = append(out, v)
			}
		}
		return out
	}
	var l []json.RawMessage
	if json.Unmarshal(raw, &l) == nil {
		for _, x := range l {
			if v := TagID(x); v != 0 {
				out = append(out, v)
			}
		}
	}
	return out
}

// memberNames reads a LAG's member list in both forms: a list of references or
// an object keyed by member name ({"1/1/27": {...}, "1/1/28": {...}}).
func memberNames(raw json.RawMessage) []string {
	var l []json.RawMessage
	if json.Unmarshal(raw, &l) == nil {
		var out []string
		for _, i := range l {
			if n := refTail(i); n != "" {
				out = append(out, n)
			}
		}
		return out
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) == nil {
		var out []string
		for k := range m {
			if d, err := url.PathUnescape(k); err == nil {
				k = d
			}
			if i := strings.LastIndex(k, "/system/interfaces/"); i >= 0 {
				k = k[i+len("/system/interfaces/"):]
			}
			out = append(out, k)
		}
		return out
	}
	return nil
}
