package aoscx

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// UplinkMinMbps is the capability at or above which a front-panel port is
// treated as a high-speed (uplink-class) port rather than an access port. The
// 25G/50G ports of the CX 6300M fall above it, its 10G Smart Rate ports below.
const UplinkMinMbps = 25000

// DeriveLayout builds the port layout from what the switch itself reports, so
// no hardware variant needs a hard-coded layout: physical ("system") ports of
// stack member 1, ordered by port number, classed by their reported maximum
// speed. A port whose maximum speed is not reported is treated as access.
// VSF members other than 1 are ignored here, as Discover does.
func DeriveLayout(ifaces map[string]Interface) []PortSpec {
	type p struct {
		n    int
		spec PortSpec
	}
	var ps []p
	for name, in := range ifaces {
		if in.Type != "system" {
			continue
		}
		m := portName.FindStringSubmatch(name)
		if m == nil || m[1] != "1" || m[2] != "1" {
			continue
		}
		n, _ := strconv.Atoi(m[3])
		spec := PortSpec{NativeID: name, Kind: model.KindAccess}
		if in.HWIntfInfo != nil {
			if mb, ok := maxMbps(in.HWIntfInfo.MaxSpeed, in.HWIntfInfo.Speeds); ok {
				spec.CapableMbps = mb
				spec.SpeedsMbps = speedList(in.HWIntfInfo.Speeds)
				if mb >= UplinkMinMbps {
					spec.Kind = model.KindUplink
				}
			}
			// A cage (SFP, SFP+, SFP28, QSFP...) is uplink-class whatever its speed.
			if c := strings.ToUpper(string(in.HWIntfInfo.Connector)); strings.Contains(c, "SFP") {
				spec.Kind = model.KindUplink
			}
		}
		ps = append(ps, p{n, spec})
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].n < ps[j].n })
	out := make([]PortSpec, len(ps))
	for i, x := range ps {
		out[i] = x.spec
	}
	return out
}

// DeviceLayout returns the layout of THIS switch, read from the device. If the
// interfaces cannot be read or no physical port is found, it falls back to the
// 24SR10 expectation so a one-off read failure never changes what a command does.
func (s *Session) DeviceLayout(ctx context.Context) []PortSpec {
	ifaces, err := s.FetchInterfaces(ctx)
	if err != nil {
		return Layout24SR10()
	}
	if l := DeriveLayout(ifaces); len(l) > 0 {
		return l
	}
	return Layout24SR10()
}

// DetectUplinks finds, from the switch's own data, the ports that must never be
// written because they face the rest of the network, so nobody has to list them:
//   - cage ports and ports of 25 Gb/s and up (uplink-class, see DeriveLayout);
//   - members of a LAG (aggregated links are inter-switch links);
//   - ports already configured as trunks (native VLAN with tagged VLANs) when the
//     tool starts: that is how a switch is wired to its neighbours.
//
// Anything configured under personas.switch.uplink_ports is added to this, never
// used instead of it. Sorted, without duplicates.
func DetectUplinks(layout []PortSpec, cfg map[string]PortConfig) []string {
	set := map[string]bool{}
	for _, s := range layout {
		if s.Kind == model.KindUplink {
			set[s.NativeID] = true
		}
	}
	for name, pc := range cfg {
		if strings.HasPrefix(name, "lag") {
			for _, m := range pc.Members {
				set[m] = true
			}
		}
		if portName.MatchString(name) && pc.VLANMode != "" && pc.VLANMode != "access" && len(pc.Trunks) > 0 {
			set[name] = true
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// PortsOfMACs returns the ports on which any of the given MACs is learned: with
// this host's own MAC and its gateway's MAC, that is the port facing us.
func PortsOfMACs(macs []model.MACEntry, want []string) []string {
	w := map[string]bool{}
	for _, m := range want {
		if n, ok := model.NormalizeMAC(m); ok {
			w[n] = true
		}
	}
	set := map[string]bool{}
	for _, e := range macs {
		if n, ok := model.NormalizeMAC(e.MAC); ok && w[n] && e.Port != "" {
			set[e.Port] = true
		}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// ProbePoE reports whether the switch can power devices. A switch without PoE
// answers 404 to its first access port's poe_interface read. One that answers
// has PoE unless the chassis reports no PoE power to give and no access port
// shows power at work (as FetchSwitch decides; a virtual AOS-CX switch answers
// the per-port read with a port that is "searching"). GET only.
func (s *Session) ProbePoE(ctx context.Context, layout []PortSpec) (bool, error) {
	budgetRead := false
	for _, sp := range layout {
		if sp.Kind != model.KindAccess {
			continue
		}
		b, err := s.Get(ctx, "system/interfaces/"+url.PathEscape(sp.NativeID)+"/poe_interface")
		var se *StatusError
		switch {
		case err == nil:
		case errors.As(err, &se) && se.Status == http.StatusNotFound:
			if budgetRead {
				continue // this port has no PoE; another may
			}
			return false, nil
		default:
			return false, err
		}
		var p PoEInterface
		if json.Unmarshal(b, &p) == nil && p.powering() {
			return true, nil
		}
		if !budgetRead {
			if _, err := s.FetchPoEBudget(ctx); !errors.Is(err, ErrNoPoEBudget) {
				return true, nil // a budget, or one that could not be read: the port answered
			}
			budgetRead = true
		}
	}
	if budgetRead {
		return false, nil
	}
	return false, errors.New("aoscx: no access port to probe for PoE")
}

// speedList reads every integer of a "speeds" string ("100,1000,2500,5000"),
// ascending and without duplicates.
func speedList(s flexString) []int64 {
	seen := map[int64]bool{}
	var out []int64
	for _, d := range digits.FindAllString(string(s), -1) {
		if n, err := strconv.ParseInt(d, 10, 64); err == nil && n > 0 && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// LAGMembers are the interfaces that belong to a link aggregation: inter-switch links.
func LAGMembers(cfg map[string]PortConfig) []string {
	var out []string
	for name, pc := range cfg {
		if strings.HasPrefix(name, "lag") {
			out = append(out, pc.Members...)
		}
	}
	sort.Strings(out)
	return out
}

// PoEFourPair reports whether the first access port's PSE is a 4-pair (802.3bt)
// one: poe_interface.config.cfg_power_pairs is "alt-a-and-alt-b" (2-pair af/at
// PSEs report "alt-a"; lab observation on a 24SR10 and 24SR5, the test-bed record 15:47Z).
// False when it cannot be read.
func (s *Session) PoEFourPair(ctx context.Context, layout []PortSpec) bool {
	for _, sp := range layout {
		if sp.Kind != model.KindAccess {
			continue
		}
		b, err := s.Get(ctx, "system/interfaces/"+url.PathEscape(sp.NativeID)+"/poe_interface")
		if err != nil {
			return false
		}
		var v struct {
			Config struct {
				Pairs string `json:"cfg_power_pairs"`
			} `json:"config"`
		}
		return json.Unmarshal(b, &v) == nil && v.Config.Pairs == "alt-a-and-alt-b"
	}
	return false
}
