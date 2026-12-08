package aoscx

// IP neighbours (the ARP and ND table), read per VRF so a MAC can be matched to
// its IP address (owner-approved client insight read, 2026-12-06).
//
//	GET /system/vrfs
//	GET /system/vrfs/<vrf>/neighbors?depth=1     entries with ip_address, mac,
//	                                             port, state, address_family
//
// Fields from the AOS-CX v10.13 `Neighbor` reference (fetched 2026-12-06).
// UNVERIFIED on real firmware: the depth form of `port` (a reference) and that
// every VRF answers; a VRF that does not is recorded in Partial.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// Neighbor is one learned IP-to-MAC binding.
type IPNeighbor struct {
	IP    string
	MAC   string // canonical lowercase colon form
	Port  string // native port or interface name the MAC was learned on; may be a VLAN interface
	State string
	VRF   string
}

// FetchNeighbors reads the IPv4 and IPv6 neighbours of every VRF.
func (s *Session) FetchNeighbors(ctx context.Context) (neighbors []IPNeighbor, partial []string, err error) {
	body, err := s.Get(ctx, "system/vrfs")
	if err != nil {
		return nil, nil, fmt.Errorf("aoscx: vrfs: %w", err)
	}
	var vrfs map[string]json.RawMessage
	if err := json.Unmarshal(body, &vrfs); err != nil {
		return nil, nil, errors.New("aoscx: vrfs: not a JSON object")
	}
	var names []string
	for k := range vrfs {
		if d, e := url.PathUnescape(k); e == nil {
			k = d
		}
		names = append(names, k[strings.LastIndex(k, "/")+1:])
	}
	sort.Strings(names)
	for _, vrf := range names {
		b, err := s.Get(ctx, "system/vrfs/"+url.PathEscape(vrf)+"/neighbors?depth=2")
		var se *StatusError
		switch {
		case err == nil:
		case errors.As(err, &se) && se.Status == http.StatusNotFound:
			continue
		case ctx.Err() != nil:
			return nil, nil, ctx.Err()
		default:
			partial = append(partial, "vrf "+vrf+" neighbors: "+err.Error())
			continue
		}
		var coll map[string]struct {
			IP    string          `json:"ip_address"`
			MAC   string          `json:"mac"`
			Port  json.RawMessage `json:"port"`
			Phy   json.RawMessage `json:"phy_port"` // the physical egress; "port" is the SVI for routed neighbours
			State string          `json:"state"`
		}
		if json.Unmarshal(b, &coll) != nil {
			partial = append(partial, "vrf "+vrf+" neighbors: undecodable")
			continue
		}
		for _, e := range coll {
			mac, ok := model.NormalizeMAC(e.MAC)
			ip := net.ParseIP(e.IP)
			if !ok || ip == nil || e.State == "failed" || e.State == "incomplete" {
				continue
			}
			neighbors = append(neighbors, IPNeighbor{IP: ip.String(), MAC: mac, Port: firstNonEmpty(portFromNeighborRef(e.Phy), portFromNeighborRef(e.Port)), State: e.State, VRF: vrf})
		}
	}
	sort.Slice(neighbors, func(i, j int) bool {
		if neighbors[i].MAC != neighbors[j].MAC {
			return neighbors[i].MAC < neighbors[j].MAC
		}
		return neighbors[i].IP < neighbors[j].IP
	})
	return neighbors, partial, nil
}

// portFromNeighborRef reuses the MAC-table reference parser: the reference is a
// Port resource path or an object with a name.
func portFromNeighborRef(raw json.RawMessage) string { return portFromRef(raw) }

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
