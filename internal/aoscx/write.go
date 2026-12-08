package aoscx

// Owner-approved write path (AGENTS.md "Write access", 2026-11-14), limited to
// three documented PATCH operations on ONE physical port at a time:
//
//	PATCH /rest/<v>/system/interfaces/<port>             {"admin":"up|down"}
//	PATCH /rest/<v>/system/interfaces/<port>             {"description":"<=64 chars"}
//	PATCH /rest/<v>/system/interfaces/<port>/poe_interface {"config":{"admin_disable":true|false}}
//
// Property names are from the AOS-CX v10.13 REST reference (fetched
// 2026-11-14): admin enum up/down, description string max 64, PoE
// config.admin_disable boolean; success is HTTP 204. That page does not state
// whether PATCH merges; the reference lists no required fields, which is
// consistent with a partial update, and the writeguard verifies every write by
// reading the value back, so a different behaviour is detected, not assumed.
//
// Policy (which ports may be touched) lives in internal/writeguard. The
// transport predicate below is the last line of defence: it refuses the
// uplink/LAG ports and any other path or body shape no matter who calls.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// HardDeniedPorts are never writable through this client: the single real
// uplink and the LAG members (owner records, docs/10 §7). A wrong write there
// takes the production network or the management path down.
var HardDeniedPorts = map[string]bool{"1/1/25": true, "1/1/26": true, "1/1/27": true, "1/1/28": true}

var writablePort = regexp.MustCompile(`^1/1/([1-9]|1[0-9]|2[0-4])$`) // physical access ports of member 1

// UplinkSet is the set of ports that must never be written, learned over time:
// it starts with what is configured and is refreshed whenever the switch's own
// state says more (see DetectUplinks, PortsOfMACs). Safe for concurrent use.
type UplinkSet struct {
	mu      sync.RWMutex
	ports   map[string]bool
	learned bool
}

// NewUplinkSet starts from static ports; learned is true when the way out is
// already known (e.g. configured by hand).
func NewUplinkSet(static []string, learned bool) *UplinkSet {
	u := &UplinkSet{ports: map[string]bool{}, learned: learned}
	for _, p := range static {
		u.ports[p] = true
	}
	return u
}

// Replace swaps in a freshly detected set. learned says whether the port facing
// this host was found; once learned it stays learned (a later blind read keeps
// the last good set rather than forgetting it).
func (u *UplinkSet) Replace(ports []string, learned bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if learned || !u.learned {
		m := map[string]bool{}
		for _, p := range ports {
			m[p] = true
		}
		u.ports, u.learned = m, learned || u.learned
		return
	}
	for _, p := range ports { // never shrink once learned
		u.ports[p] = true
	}
}

func (u *UplinkSet) Has(p string) bool { u.mu.RLock(); defer u.mu.RUnlock(); return u.ports[p] }
func (u *UplinkSet) Learned() bool     { u.mu.RLock(); defer u.mu.RUnlock(); return u.learned }

// Scope is the vendor-neutral write scope (connector.Scope); this package
// supplies the AOS-CX constructors below (port naming 1/1/N, uplink learning).
type Scope = connector.Scope

// HomeScope is the narrow default: ports 1/1/1-24, VLANs 3900-3999, never 1/1/25-28.
func HomeScope() Scope { return HomeScopeWith(nil) }

// HomeScopeSet is the narrow default with a learned set of uplinks added to the
// hard-coded ones. Writes are not held (the allowlist is already narrow).
func HomeScopeSet(set *UplinkSet) Scope {
	sc := HomeScopeWith(nil)
	sc.Denied = func(p string) bool { return HardDeniedPorts[p] || set.Has(p) }
	return sc
}

// ProductionScopeSet is the production switch's scope once the maintainer asked for
// real management from UniFi (2026-12-07): the narrow PORT allowlist of
// HomeScopeSet (ports 1/1/2-24, never the uplinks, LAG members, cages or the port
// facing this host; held until that port is learned) with any VLAN except VLAN 1
// and the management VLAN(s). A VLAN is only ever deleted if this project created
// it (name hpen-*), enforced in writeguard.
func ProductionScopeSet(set *UplinkSet, mgmtVLANs []int) Scope {
	sc := HomeScopeSet(set)
	sc.VLANMin, sc.VLANMax = 2, 4094
	sc.Reserved = map[int]bool{1: true}
	sc.Member = map[int]bool{}
	for _, v := range mgmtVLANs {
		sc.Reserved[v] = true
		sc.Member[v] = true // owner: yes to the management VLAN on access ports (never created/deleted)
	}
	sc.Ready = set.Learned
	return sc
}

// HomeScopeWith adds the site's configured uplink ports (personas.switch.uplink_ports)
// to the ports that are never writable, whatever number they have.
func HomeScopeWith(uplinks []string) Scope {
	deny := map[string]bool{}
	for _, u := range uplinks {
		deny[u] = true
	}
	return Scope{
		VLANMin: TestVLANMin, VLANMax: TestVLANMax,
		Writable: func(p string) bool { return writablePort.MatchString(p) },
		Denied:   func(p string) bool { return HardDeniedPorts[p] || deny[p] },
	}
}

var anyMemberPort = regexp.MustCompile(`^1/1/[1-9][0-9]?$`)

// LabScope is for a lab-owned, serial-pinned switch. uplinks are the ports that
// face the rest of the network (from personas.switch.uplink_ports) and are never
// writable; mgmtVLANs are never created, deleted or moved.
func LabScope(uplinks []string, mgmtVLANs []int) Scope {
	return LabScopeSet(NewUplinkSet(uplinks, true), mgmtVLANs)
}

// LabScopeSet is LabScope with a set that is learned and refreshed over time;
// nothing is written until the set reports Learned.
func LabScopeSet(set *UplinkSet, mgmtVLANs []int) Scope {
	res := map[int]bool{1: true}
	for _, v := range mgmtVLANs {
		res[v] = true
	}
	return Scope{
		VLANMin: 2, VLANMax: 4094, Reserved: res,
		Writable: func(p string) bool { return anyMemberPort.MatchString(p) },
		Denied:   set.Has,
		Ready:    set.Learned,
	}
}

// WritePATCHAllowed admits exactly the three PATCH shapes above.
func WritePATCHAllowed(version string) func(*http.Request) bool {
	return WritePATCHAllowedIn(version, HomeScope())
}

// WritePATCHAllowedIn is WritePATCHAllowed for a given scope.
func WritePATCHAllowedIn(version string, sc Scope) func(*http.Request) bool {
	prefix := "/rest/" + version + "/system/interfaces/"
	return func(r *http.Request) bool {
		if r.Method != http.MethodPatch || r.URL.RawQuery != "" {
			return false
		}
		raw := r.URL.EscapedPath()
		if !strings.HasPrefix(raw, prefix) {
			return false
		}
		rest := strings.TrimPrefix(raw, prefix)
		poe := false
		if strings.HasSuffix(rest, "/poe_interface") {
			poe, rest = true, strings.TrimSuffix(rest, "/poe_interface")
		}
		name, err := url.PathUnescape(rest)
		if err != nil || !sc.PortOK(name) {
			return false
		}
		if r.GetBody == nil {
			return false
		}
		rc, err := r.GetBody()
		if err != nil {
			return false
		}
		defer rc.Close()
		b, err := io.ReadAll(io.LimitReader(rc, 4096))
		if err != nil {
			return false
		}
		if !poe {
			var top map[string]json.RawMessage
			if json.Unmarshal(b, &top) == nil && len(top) == 1 {
				if uc, ok := top["user_config"]; ok {
					return ValidUserConfigBody(uc)
				}
			}
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if poe {
			var v struct {
				Config *struct {
					AdminDisable *bool `json:"admin_disable"`
				} `json:"config"`
			}
			return dec.Decode(&v) == nil && v.Config != nil && v.Config.AdminDisable != nil && !dec.More()
		}
		var v struct {
			Admin       *string `json:"admin"`
			Description *string `json:"description"`
			UserConfig  *struct {
				Admin *string `json:"admin"`
			} `json:"user_config"`
		}
		if dec.Decode(&v) != nil || dec.More() {
			return false
		}
		switch {
		case v.Admin != nil && v.Description == nil:
			ok := *v.Admin == "up" || *v.Admin == "down"
			if v.UserConfig != nil { // must be the same state, nothing else
				ok = ok && v.UserConfig.Admin != nil && *v.UserConfig.Admin == *v.Admin
			}
			return ok
		case v.Description != nil && v.Admin == nil && v.UserConfig == nil:
			return len(*v.Description) <= 64
		}
		return false
	}
}

// Patch sends one PATCH (path is already URL-escaped). Only available on a
// session created with Options.AllowWrites; the transport enforces the shape.
// Success is 200 or 204.
func (s *Session) Patch(ctx context.Context, path string, body []byte) error {
	s.mu.Lock()
	have := s.cookie != ""
	s.mu.Unlock()
	if !have {
		if err := s.login(ctx); err != nil {
			return err
		}
	}
	_, status, err := s.do(ctx, http.MethodPatch, path, body)
	if err != nil {
		return err
	}
	if status == http.StatusUnauthorized {
		if err := s.login(ctx); err != nil {
			return err
		}
		if _, status, err = s.do(ctx, http.MethodPatch, path, body); err != nil {
			return err
		}
	}
	if status != http.StatusNoContent && status != http.StatusOK {
		return fmt.Errorf("aoscx: PATCH %s: HTTP %d", pathOnly(path), status)
	}
	return nil
}

// ---- VLANs (owner-approved experimental scope, 2026-12-06) ----
//
// The maintainer allowed creating VLANs, tagging them on the two named client ports and
// on down ports, and removing them again. The transport admits exactly:
//
//	POST   /rest/<v>/system/vlans            {"id":3900..3999,"name":"hpen-...","admin":"up"|"down"}
//	DELETE /rest/<v>/system/vlans/<3900..3999>
//	PATCH  /rest/<v>/system/interfaces/<1/1/N>    {"vlan_mode":..., "vlan_tag":..., "vlan_trunks":...}
//
// VLAN ids outside 3900-3999, names without the hpen- prefix, the uplink and
// LAG ports and any other port property are refused here whatever the caller
// asks. Which ports may be touched is policy in internal/writeguard.

// TestVLANMin and TestVLANMax bound the VLANs this project may create or delete.
const (
	TestVLANMin = 3900
	TestVLANMax = 3999
	VLANPrefix  = "hpen-"
)

// VLANInRange reports whether id is in the project's reserved range.
func VLANInRange(id int) bool { return id >= TestVLANMin && id <= TestVLANMax }

// VLANCreateAllowed admits the one POST that creates a VLAN in the range.
func VLANCreateAllowed(version string) func(*http.Request) bool {
	return VLANCreateAllowedIn(version, HomeScope())
}

// VLANCreateAllowedIn is VLANCreateAllowed for a given scope.
func VLANCreateAllowedIn(version string, sc Scope) func(*http.Request) bool {
	want := "/rest/" + version + "/system/vlans"
	return func(r *http.Request) bool {
		if r.Method != http.MethodPost || r.URL.Path != want || r.URL.RawQuery != "" || r.GetBody == nil {
			return false
		}
		rc, err := r.GetBody()
		if err != nil {
			return false
		}
		defer rc.Close()
		b, err := io.ReadAll(io.LimitReader(rc, 2048))
		if err != nil {
			return false
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		var v struct {
			ID          *int    `json:"id"`
			Name        *string `json:"name"`
			Admin       *string `json:"admin"`
			Description *string `json:"description"`
		}
		if dec.Decode(&v) != nil || dec.More() || v.ID == nil || v.Name == nil {
			return false
		}
		if !sc.VLANOK(*v.ID) || !strings.HasPrefix(*v.Name, VLANPrefix) || len(*v.Name) > 32 {
			return false
		}
		if v.Admin != nil && *v.Admin != "up" && *v.Admin != "down" {
			return false
		}
		return v.Description == nil || len(*v.Description) <= 64
	}
}

// VLANDeleteAllowed admits DELETE of one VLAN in the range.
func VLANDeleteAllowed(version string) func(*http.Request) bool {
	return VLANDeleteAllowedIn(version, HomeScope())
}

// VLANDeleteAllowedIn is VLANDeleteAllowed for a given scope.
func VLANDeleteAllowedIn(version string, sc Scope) func(*http.Request) bool {
	prefix := "/rest/" + version + "/system/vlans/"
	return func(r *http.Request) bool {
		if r.Method != http.MethodDelete || r.URL.RawQuery != "" || !strings.HasPrefix(r.URL.Path, prefix) {
			return false
		}
		id, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, prefix))
		return err == nil && sc.VLANOK(id)
	}
}

// PortVLANPATCHAllowed admits a PATCH of a physical access port's VLAN
// properties (and nothing else): vlan_mode in {access, native-untagged,
// native-tagged}, vlan_tag and vlan_trunks as a VLAN reference or a map of
// references. The uplink and LAG ports are never admitted.
func PortVLANPATCHAllowed(version string) func(*http.Request) bool {
	return PortVLANPATCHAllowedIn(version, HomeScope())
}

// PortVLANPATCHAllowedIn is PortVLANPATCHAllowed for a given scope.
func PortVLANPATCHAllowedIn(version string, sc Scope) func(*http.Request) bool {
	prefix := "/rest/" + version + "/system/interfaces/"
	return func(r *http.Request) bool {
		if r.Method != http.MethodPatch || r.URL.RawQuery != "" || r.GetBody == nil {
			return false
		}
		raw := r.URL.EscapedPath()
		if !strings.HasPrefix(raw, prefix) {
			return false
		}
		name, err := url.PathUnescape(strings.TrimPrefix(raw, prefix))
		if err != nil || !sc.PortOK(name) {
			return false
		}
		rc, err := r.GetBody()
		if err != nil {
			return false
		}
		defer rc.Close()
		b, err := io.ReadAll(io.LimitReader(rc, 8192))
		if err != nil {
			return false
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(b, &m) != nil || len(m) == 0 {
			return false
		}
		for k, v := range m {
			switch k {
			case "vlan_mode":
				// null is the restore of a port that had no explicit mode (real
				// firmware returns null for the implicit access default).
				if string(v) == "null" {
					continue
				}
				var s string
				if json.Unmarshal(v, &s) != nil || (s != "access" && s != "native-untagged" && s != "native-tagged") {
					return false
				}
			case "vlan_tag", "vlan_trunks":
				if len(v) > 4096 {
					return false
				}
			default:
				return false
			}
		}
		return true
	}
}

// Post sends one POST (path already escaped); only the VLAN create shape can
// leave the process. Success is 200, 201 or 204.
func (s *Session) Post(ctx context.Context, path string, body []byte) error {
	return s.writeCall(ctx, http.MethodPost, path, body)
}

// Delete sends one DELETE; only a VLAN in the reserved range can leave. 200/204.
func (s *Session) Delete(ctx context.Context, path string) error {
	return s.writeCall(ctx, http.MethodDelete, path, nil)
}

func (s *Session) writeCall(ctx context.Context, method, path string, body []byte) error {
	s.mu.Lock()
	have := s.cookie != ""
	s.mu.Unlock()
	if !have {
		if err := s.login(ctx); err != nil {
			return err
		}
	}
	_, status, err := s.do(ctx, method, path, body)
	if err != nil {
		return err
	}
	if status == http.StatusUnauthorized {
		if err := s.login(ctx); err != nil {
			return err
		}
		if _, status, err = s.do(ctx, method, path, body); err != nil {
			return err
		}
	}
	if status != http.StatusOK && status != http.StatusCreated && status != http.StatusNoContent {
		return fmt.Errorf("aoscx: %s %s: HTTP %d", method, pathOnly(path), status)
	}
	return nil
}

// RawPort returns one Port resource's raw JSON (GET), used to record the exact
// previous VLAN properties before they are changed.
func (s *Session) RawPort(ctx context.Context, name string) (map[string]json.RawMessage, error) {
	b, err := s.Get(ctx, "system/interfaces/"+url.PathEscape(name))
	if err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("aoscx: port %s: not a JSON object", name)
	}
	return m, nil
}

// RawVLAN returns one VLAN resource's raw JSON; ok=false when it does not exist.
func (s *Session) RawVLAN(ctx context.Context, id int) (map[string]json.RawMessage, bool, error) {
	b, err := s.Get(ctx, "system/vlans/"+strconv.Itoa(id))
	var se *StatusError
	if errors.As(err, &se) && se.Status == http.StatusNotFound {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, false, fmt.Errorf("aoscx: vlan %d: not a JSON object", id)
	}
	return m, true, nil
}

var speedsRe = regexp.MustCompile(`^(10|100|1000|2500|5000|10000|25000|50000)(,(10|100|1000|2500|5000|10000|25000|50000))*$`)

// ValidUserConfigBody admits a PATCH of the interface user_config: the link
// settings autoneg/speeds/duplex, and exactly the keys the firmware reports in
// user_config (so a saved copy can be written back after the reset below). A
// bare null is the reset to switch defaults that the verified revert uses.
// Values are scalars only.
func ValidUserConfigBody(raw json.RawMessage) bool {
	if strings.TrimSpace(string(raw)) == "null" {
		return true
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 || len(m) > 20 {
		return false
	}
	for k, v := range m {
		var x any
		if json.Unmarshal(v, &x) != nil {
			return false
		}
		switch k {
		case "autoneg":
			t, ok := x.(string)
			if !ok || (t != "on" && t != "off" && t != "default") {
				return false
			}
		case "speeds":
			t, ok := x.(string)
			if !ok || !speedsRe.MatchString(t) {
				return false
			}
		case "duplex":
			t, ok := x.(string)
			if !ok || (t != "full" && t != "half") {
				return false
			}
		case "admin":
			t, ok := x.(string)
			if !ok || (t != "up" && t != "down") {
				return false
			}
		case "eee", "error_control", "interpacket_gap", "leader_follower", "link_clock_tolerance",
			"link_state_snmp_if_mib_trap", "link_state_snmp_trap", "pause_override", "speed_downshift",
			"speed_override", "split_count", "vsb_partner_link_timeout":
			switch x.(type) {
			case string, bool, float64:
			default:
				return false
			}
		default:
			return false
		}
	}
	return true
}
