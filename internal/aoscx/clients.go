package aoscx

// Client insight reads (owner-approved 2026-12-06): the switch's learned MAC
// table and LLDP neighbours, GET only.
//
// Endpoints, from the AOS-CX REST reference (v10.13 pages fetched 2026-12-06):
//
//	GET /system/vlans                          the VLAN ids
//	GET /system/vlans/<id>/macs?depth=1        MAC entries; each has mac_addr,
//	                                           from (dynamic|static|VSX|...),
//	                                           port (a reference to the Port), vlan
//	GET /system/interfaces/<n>/lldp_neighbors?depth=2
//	                                           entries keyed "<chassis_id>,<port_id>"
//	                                           with neighbor_info (chassis_name,
//	                                           chassis_description, port_description,
//	                                           mgmt_ip_list)
//
// UNVERIFIED against real firmware: what depth=1 returns for the `port`
// reference (a URI string or an object), and the exact neighbor_info keys. The
// parsers accept both reference forms and ignore what they do not recognise;
// `acceptance` reports counts so the first real run settles it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

const (
	maxVLANs   = 256
	maxMACRows = 20000
)

// ClientInsight is what FetchClients returns.
type ClientInsight struct {
	MACs []model.MACEntry
	// LAGMACs are the addresses the switch learned on a LAG interface: Port is
	// the LAG's name ("lag1"). They belong to no layout port and are never
	// placed on one; complete exactly when MACs is (MACsRead).
	LAGMACs   []model.MACEntry
	Neighbors []model.Neighbor
	// MACsRead / NeighborsRead: the table was read COMPLETELY. False means not
	// read (never an empty table).
	MACsRead, NeighborsRead bool
	// Partial lists reads that failed without failing the others.
	Partial []string
}

// portFromRef reduces a port reference (a REST path or an object with a name)
// to the native port name, e.g. "/rest/v10.18/system/ports/1%2F1%2F5" -> "1/1/5".
func portFromRef(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		for _, pre := range []string{"/system/interfaces/", "/system/ports/"} {
			if i := strings.LastIndex(s, pre); i >= 0 {
				s = s[i+len(pre):]
				break
			}
		}
		if i := strings.IndexAny(s, "?#"); i >= 0 {
			s = s[:i]
		}
		if d, err := url.PathUnescape(s); err == nil {
			s = d
		}
		return s
	}
	// Real firmware (FL.10.18, observed 2026-12-06): a one-key map
	// {"1/1/5": "/rest/v10.18/system/interfaces/1%2F1%2F5"}; the key is the name.
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) == nil {
		if n, ok := m["name"]; ok {
			var name string
			if json.Unmarshal(n, &name) == nil {
				return name
			}
		}
		if len(m) == 1 {
			for k := range m {
				if d, err := url.PathUnescape(k); err == nil {
					k = d
				}
				return k
			}
		}
	}
	return ""
}

// mgmtIPs accepts the list form and the comma-separated string the real
// firmware returns for neighbor_info.mgmt_ip_list.
func mgmtIPs(raw json.RawMessage) []string {
	var l []string
	if json.Unmarshal(raw, &l) == nil {
		return l
	}
	var s string
	if json.Unmarshal(raw, &s) == nil && s != "" {
		var out []string
		for _, p := range strings.Split(s, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	return nil
}

func vlanFromRef(raw json.RawMessage, fallback int) int {
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return n
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		s = s[strings.LastIndex(s, "/")+1:]
		if d, err := url.PathUnescape(s); err == nil {
			s = d
		}
		if v, err := strconv.Atoi(s); err == nil {
			return v
		}
	}
	var o struct {
		ID int `json:"id"`
	}
	if json.Unmarshal(raw, &o) == nil && o.ID != 0 {
		return o.ID
	}
	return fallback
}

// FetchClients reads the MAC table and LLDP neighbours for the layout's ports.
// A failed MAC read leaves MACs nil and records Partial; a failed LLDP read
// likewise. The caller decides what "not read" means; it must never render as
// an empty table.
func (s *Session) FetchClients(ctx context.Context, layout []PortSpec) (ClientInsight, error) {
	var ci ClientInsight
	macsOK := true

	// VLAN ids
	body, err := s.Get(ctx, "system/vlans")
	if err != nil {
		return ci, fmt.Errorf("aoscx: vlans: %w", err)
	}
	var vlans map[string]json.RawMessage
	if err := json.Unmarshal(body, &vlans); err != nil {
		return ci, errors.New("aoscx: vlans: not a JSON object")
	}
	var ids []int
	for k := range vlans {
		if d, err := url.PathUnescape(k); err == nil {
			k = d
		}
		k = k[strings.LastIndex(k, "/")+1:]
		if id, err := strconv.Atoi(k); err == nil {
			ids = append(ids, id)
		}
	}
	sort.Ints(ids)
	if len(ids) > maxVLANs {
		ci.Partial = append(ci.Partial, fmt.Sprintf("%d VLANs, reading the first %d", len(ids), maxVLANs))
		ids = ids[:maxVLANs]
	}

	inLayout := map[string]bool{}
	for _, p := range layout {
		inLayout[p.NativeID] = true
	}
	for _, id := range ids {
		b, err := s.Get(ctx, "system/vlans/"+strconv.Itoa(id)+"/macs?depth=2")
		var se *StatusError
		switch {
		case err == nil:
		case errors.As(err, &se) && se.Status == http.StatusNotFound:
			continue // a VLAN with no MAC table resource
		case ctx.Err() != nil:
			return ClientInsight{}, ctx.Err()
		default:
			macsOK = false
			ci.Partial = append(ci.Partial, fmt.Sprintf("vlan %d macs: %v", id, err))
			continue
		}
		var coll map[string]struct {
			MAC  string          `json:"mac_addr"`
			From string          `json:"from"`
			Port json.RawMessage `json:"port"`
			VLAN json.RawMessage `json:"vlan"`
		}
		if err := json.Unmarshal(b, &coll); err != nil {
			macsOK = false
			ci.Partial = append(ci.Partial, fmt.Sprintf("vlan %d macs: undecodable", id))
			continue
		}
		for _, e := range coll {
			mac, ok := model.NormalizeMAC(e.MAC)
			if !ok {
				continue
			}
			port := portFromRef(e.Port)
			onLAG := strings.HasPrefix(port, lagPrefix) && !inLayout[port]
			if port == "" || (!inLayout[port] && !onLAG) {
				continue // learned on an interface outside the layout: not placed on a persona port
			}
			if len(ci.MACs)+len(ci.LAGMACs) >= maxMACRows {
				macsOK = false
				ci.Partial = append(ci.Partial, "MAC table larger than the read limit, truncated")
				break
			}
			entry := model.MACEntry{Port: port, MAC: mac, VLAN: vlanFromRef(e.VLAN, id), Static: e.From != "" && e.From != "dynamic"}
			if onLAG {
				ci.LAGMACs = append(ci.LAGMACs, entry) // kept apart: never placed on a member port
				continue
			}
			ci.MACs = append(ci.MACs, entry)
		}
	}
	ci.MACsRead = macsOK
	if !macsOK {
		ci.MACs, ci.LAGMACs = nil, nil // incomplete is "not read", never a partial table presented as complete
	}
	sort.Slice(ci.LAGMACs, func(i, j int) bool {
		a, b := ci.LAGMACs[i], ci.LAGMACs[j]
		if a.Port != b.Port {
			return a.Port < b.Port
		}
		if a.MAC != b.MAC {
			return a.MAC < b.MAC
		}
		return a.VLAN < b.VLAN
	})
	sort.Slice(ci.MACs, func(i, j int) bool {
		a, b := ci.MACs[i], ci.MACs[j]
		if a.Port != b.Port {
			return a.Port < b.Port
		}
		return a.MAC < b.MAC
	})

	// LLDP neighbours, one GET per layout port
	nbOK := true
	for _, spec := range layout {
		b, err := s.Get(ctx, "system/interfaces/"+url.PathEscape(spec.NativeID)+"/lldp_neighbors?depth=2")
		var se *StatusError
		switch {
		case err == nil:
		case errors.As(err, &se) && se.Status == http.StatusNotFound:
			continue
		case ctx.Err() != nil:
			return ClientInsight{}, ctx.Err()
		default:
			nbOK = false
			ci.Partial = append(ci.Partial, spec.NativeID+" lldp: "+err.Error())
			continue
		}
		var coll map[string]struct {
			ChassisID    string `json:"chassis_id"`
			PortID       string `json:"port_id"`
			NeighborInfo *struct {
				ChassisName string          `json:"chassis_name"`
				ChassisDesc string          `json:"chassis_description"`
				PortDesc    string          `json:"port_description"`
				MgmtIPs     json.RawMessage `json:"mgmt_ip_list"`
			} `json:"neighbor_info"`
		}
		if err := json.Unmarshal(b, &coll); err != nil {
			nbOK = false
			ci.Partial = append(ci.Partial, spec.NativeID+" lldp: undecodable")
			continue
		}
		for key, e := range coll {
			n := model.Neighbor{Port: spec.NativeID, ChassisID: e.ChassisID, PortID: e.PortID}
			if n.ChassisID == "" || n.PortID == "" { // the key is "<chassis_id>,<port_id>"
				if c, p, ok := strings.Cut(key, ","); ok {
					if d, err := url.PathUnescape(c); err == nil {
						c = d
					}
					if d, err := url.PathUnescape(p); err == nil {
						p = d
					}
					n.ChassisID, n.PortID = c, p
				}
			}
			if n.ChassisID == "" {
				continue
			}
			if e.NeighborInfo != nil {
				n.Name, n.Description, n.PortDescription = e.NeighborInfo.ChassisName, e.NeighborInfo.ChassisDesc, e.NeighborInfo.PortDesc
				n.MgmtIPs = mgmtIPs(e.NeighborInfo.MgmtIPs)
			}
			ci.Neighbors = append(ci.Neighbors, n)
		}
	}
	ci.NeighborsRead = nbOK
	if !nbOK {
		ci.Neighbors = nil
	}
	sort.Slice(ci.Neighbors, func(i, j int) bool {
		a, b := ci.Neighbors[i], ci.Neighbors[j]
		if a.Port != b.Port {
			return a.Port < b.Port
		}
		return a.ChassisID < b.ChassisID
	})
	return ci, nil
}

// Apply copies the insight onto a snapshot, marking each table known only when
// it was read completely.
func (c ClientInsight) Apply(snap *model.SwitchSnapshot) {
	snap.MACsKnown, snap.NeighborsKnown = c.MACsRead, c.NeighborsRead
	if c.MACsRead {
		snap.MACs = c.MACs
	}
	snap.AggregateMACsKnown = c.MACsRead
	for i := range snap.Aggregates {
		snap.Aggregates[i].MACs = nil
	}
	for _, m := range c.LAGMACs {
		at := -1
		for i := range snap.Aggregates {
			if snap.Aggregates[i].Name == m.Port {
				at = i
			}
		}
		if at < 0 { // a LAG whose members were not read
			snap.Aggregates = append(snap.Aggregates, model.Aggregate{Name: m.Port})
			at = len(snap.Aggregates) - 1
		}
		snap.Aggregates[at].MACs = append(snap.Aggregates[at].MACs, m)
	}
	sortAggregates(snap.Aggregates)
	if c.NeighborsRead {
		snap.Neighbors = c.Neighbors
	}
}
