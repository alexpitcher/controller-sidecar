package hp1910

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c"
)

// Q-BRIDGE-MIB (RFC 2674) dot1qVlanStaticTable, indexed by VLAN id: the
// VLAN's name, and its member ports as a bit string numbered by bridge port.
var (
	oidVlanStaticName   = snmpv2c.MustOID("1.3.6.1.2.1.17.7.1.4.3.1.1")
	oidVlanStaticEgress = snmpv2c.MustOID("1.3.6.1.2.1.17.7.1.4.3.1.2")
)

// VLANWriter is the HP 1910 implementation of connector.VLANWriter. The VLAN
// table is read over SNMP; a port's membership is read from its stored
// configuration on the command line, because SNMP does not say whether a port
// is an access or a trunk port, and an exact undo needs that. Changes go
// through the command line. Policy, audit, read-back and revert are the
// guard's. Never run on a real switch.
//
// Only access and trunk ports are handled. A hybrid port, a port that permits
// "all" VLANs, a member of a link aggregation and an uplink are never written.
type VLANWriter struct {
	R   *Reader
	CLI *CLI
}

var _ connector.VLANWriter = (*VLANWriter)(nil)

func (*VLANWriter) Vendor() string { return "hp1910" }

// writableConfig reads a port's stored configuration and refuses the ports
// that are never written. Nothing has been changed when it fails.
func writableConfig(ctx context.Context, r *Reader, cli *CLI, port string) (PortConfig, portRef, error) {
	blocked := func(format string, a ...any) (PortConfig, portRef, error) {
		return PortConfig{}, portRef{}, fmt.Errorf("%w: hp1910: "+format, append([]any{safety.ErrMutationBlocked}, a...)...)
	}
	ref, _, err := (&PortWriter{R: r}).port(ctx, port)
	if err != nil {
		return blocked("%v", err)
	}
	if ref.spec.Kind != "access" {
		return blocked("%s is an uplink port; uplinks are never written", port)
	}
	cfg, err := cli.ReadPortConfig(ctx, port)
	if err != nil {
		return blocked("the stored configuration of %s could not be read, so the port is not writable: %v", port, err)
	}
	if cfg.InAggregation {
		return blocked("%s is a member of a link aggregation; such ports are never written", port)
	}
	return cfg, ref, nil
}

func (w *VLANWriter) ReadVLAN(ctx context.Context, id int) (string, bool, error) {
	oid, err := snmpv2c.ParseOID(oidVlanStaticName.String() + "." + strconv.Itoa(id))
	if err != nil {
		return "", false, err
	}
	// an agent without the table at all must not read as "the VLAN does not exist"
	all, err := w.R.column(ctx, oidVlanStaticName)
	if err != nil {
		return "", false, err
	}
	if len(all) == 0 {
		return "", false, fmt.Errorf("hp1910: the switch reports no VLAN table over SNMP (dot1qVlanStaticName), so VLANs cannot be read")
	}
	vbs, err := w.R.C.Get(ctx, oid)
	if err != nil {
		return "", false, fmt.Errorf("hp1910: %w", err)
	}
	if vbs[0].Value.Missing() {
		return "", false, nil
	}
	name, ok := vbs[0].Value.Text()
	if !ok {
		return "", false, fmt.Errorf("hp1910: the name of VLAN %d is not text", id)
	}
	return name, true, nil
}

func (w *VLANWriter) CreateVLAN(ctx context.Context, id int, name string) error {
	return w.CLI.CreateVLAN(ctx, id, name)
}

func (w *VLANWriter) DeleteVLAN(ctx context.Context, id int) error {
	return w.CLI.DeleteVLAN(ctx, id)
}

// VLANUsers lists the ports the switch reports as members of the VLAN.
func (w *VLANWriter) VLANUsers(ctx context.Context, id int) ([]string, error) {
	oid, err := snmpv2c.ParseOID(oidVlanStaticEgress.String() + "." + strconv.Itoa(id))
	if err != nil {
		return nil, err
	}
	vbs, err := w.R.C.Get(ctx, oid)
	if err != nil {
		return nil, fmt.Errorf("hp1910: %w", err)
	}
	if vbs[0].Value.Missing() {
		return nil, nil
	}
	if vbs[0].Value.Type != snmpv2c.TagOctetString {
		return nil, fmt.Errorf("hp1910: the member ports of VLAN %d are not a port list", id)
	}
	base, err := w.R.column(ctx, oidBasePortIfIndex)
	if err != nil {
		return nil, err
	}
	bridge := bridgePorts(base)
	w.R.mu.Lock()
	ports := w.R.ports
	w.R.mu.Unlock()
	if ports == nil {
		if _, err := w.R.Identify(ctx); err != nil {
			return nil, err
		}
		w.R.mu.Lock()
		ports = w.R.ports
		w.R.mu.Unlock()
	}
	name := map[string]string{}
	for _, p := range ports {
		name[p.ifIndex] = p.spec.NativeID
	}
	var out []string
	for i, b := range vbs[0].Value.Bytes {
		for bit := 0; bit < 8; bit++ {
			if b&(0x80>>bit) == 0 {
				continue
			}
			// a member that is not a front-panel port (an aggregate) is still a user
			bp := strconv.Itoa(i*8 + bit + 1)
			if n := name[bridge[bp]]; n != "" {
				out = append(out, n)
			} else {
				out = append(out, "bridge-port-"+bp)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

type savedVLAN struct {
	LinkType string `json:"link_type"`
	Access   int    `json:"access_vlan"`
	PVID     int    `json:"trunk_pvid"`
	Permit   []int  `json:"trunk_permit"`
}

func savedOf(cfg PortConfig) savedVLAN {
	s := savedVLAN{LinkType: cfg.LinkType, Access: cfg.AccessVLAN, PVID: cfg.TrunkPVID, Permit: append([]int{}, cfg.TrunkPermit...)}
	if s.LinkType == "access" {
		s.PVID, s.Permit = 1, []int{}
	} else {
		s.Access = 1
	}
	return s
}

func (s savedVLAN) raw() map[string]json.RawMessage {
	b, _ := json.Marshal(s)
	return map[string]json.RawMessage{"vlan": b}
}

func savedFrom(m map[string]json.RawMessage) (savedVLAN, error) {
	var s savedVLAN
	if err := json.Unmarshal(m["vlan"], &s); err != nil || (s.LinkType != "access" && s.LinkType != "trunk") {
		return s, fmt.Errorf("hp1910: the saved VLAN configuration is not understood")
	}
	return s, nil
}

func (w *VLANWriter) ReadPortVLAN(ctx context.Context, port string) (connector.PortVLANState, error) {
	cfg, _, err := writableConfig(ctx, w.R, w.CLI, port)
	if err != nil {
		return connector.PortVLANState{}, err
	}
	if cfg.LinkType == "hybrid" || cfg.PermitAll {
		return connector.PortVLANState{}, fmt.Errorf("%w: hp1910: %s is a hybrid port or permits all VLANs; its membership is not written", safety.ErrMutationBlocked, port)
	}
	s := savedOf(cfg)
	st := connector.PortVLANState{Saved: s.raw()}
	if s.LinkType == "access" {
		st.Native = s.Access
		return st, nil
	}
	st.Native = s.PVID
	for _, v := range s.Permit {
		if v != s.PVID {
			st.Tagged = append(st.Tagged, v)
		}
	}
	return st, nil
}

func tagged(st connector.PortVLANState, id int) bool {
	for _, v := range st.Tagged {
		if v == id {
			return true
		}
	}
	return false
}

func (*VLANWriter) PlanPortVLAN(cur connector.PortVLANState, mode string, id int) bool {
	return (&VLANWriter{}).PortVLANApplied(cur, mode, id)
}

func (*VLANWriter) PortVLANApplied(got connector.PortVLANState, mode string, id int) bool {
	s, err := savedFrom(got.Saved)
	if err != nil {
		return false
	}
	switch mode {
	case "access":
		return s.LinkType == "access" && got.Native == id
	case "trunk-add":
		return tagged(got, id)
	case "trunk-remove":
		return !tagged(got, id)
	}
	return false
}

func (w *VLANWriter) ApplyPortVLAN(ctx context.Context, port string, cur connector.PortVLANState, mode string, id int) error {
	blocked := func(format string, a ...any) error {
		return fmt.Errorf("%w: hp1910: "+format, append([]any{safety.ErrMutationBlocked}, a...)...)
	}
	s, err := savedFrom(cur.Saved)
	if err != nil {
		return blocked("%v", err)
	}
	if id < 2 || id > 4094 {
		return blocked("VLAN %d is not written", id)
	}
	// the port is read again: what is sent depends on what it is now
	now, _, err := writableConfig(ctx, w.R, w.CLI, port)
	if err != nil {
		return err
	}
	if got, _ := json.Marshal(savedOf(now)); string(got) != string(cur.Saved["vlan"]) {
		return blocked("the configuration of %s changed since it was read; nothing sent", port)
	}
	n := strconv.Itoa(id)
	var lines []string
	switch mode {
	case "access":
		if s.LinkType != "access" {
			return blocked("%s is a trunk port; changing it to an access port is not supported", port)
		}
		lines = []string{"port access vlan " + n}
	case "trunk-add":
		if s.LinkType == "access" {
			// keep the port's untagged VLAN as the trunk's default VLAN
			lines = []string{"port link-type trunk"}
			if s.Access != 1 {
				a := strconv.Itoa(s.Access)
				lines = append(lines, "port trunk pvid vlan "+a, "port trunk permit vlan "+a, "undo port trunk permit vlan 1")
			}
		}
		lines = append(lines, "port trunk permit vlan "+n)
	case "trunk-remove":
		if s.LinkType != "trunk" {
			return blocked("%s is not a trunk port", port)
		}
		if id == s.PVID {
			return blocked("VLAN %d is the default VLAN of %s, not a tagged member", id, port)
		}
		lines = []string{"undo port trunk permit vlan " + n}
	default:
		return blocked("unknown mode %q", mode)
	}
	return w.CLI.Configure(ctx, port, lines...)
}

func (w *VLANWriter) RestorePortVLAN(ctx context.Context, port string, saved map[string]json.RawMessage) error {
	want, err := savedFrom(saved)
	if err != nil {
		return err
	}
	cfg, _, err := writableConfig(ctx, w.R, w.CLI, port)
	if err != nil {
		return err
	}
	if cfg.LinkType == "hybrid" || cfg.PermitAll {
		return fmt.Errorf("hp1910: %s is now a hybrid port or permits all VLANs; it cannot be restored by this code", port)
	}
	cur := savedOf(cfg)
	var lines []string
	if want.LinkType == "access" {
		if cur.LinkType == "trunk" {
			lines = append(lines, "port link-type access")
		}
		if want.Access == 1 {
			lines = append(lines, "undo port access vlan")
		} else {
			lines = append(lines, "port access vlan "+strconv.Itoa(want.Access))
		}
	} else {
		if cur.LinkType != "trunk" {
			return fmt.Errorf("hp1910: %s was a trunk port and is now an access port; it cannot be restored by this code", port)
		}
		has := func(l []int, v int) bool {
			for _, x := range l {
				if x == v {
					return true
				}
			}
			return false
		}
		if want.PVID != cur.PVID {
			if want.PVID == 1 {
				lines = append(lines, "undo port trunk pvid")
			} else {
				lines = append(lines, "port trunk pvid vlan "+strconv.Itoa(want.PVID))
			}
		}
		for _, v := range want.Permit {
			if !has(cur.Permit, v) {
				lines = append(lines, "port trunk permit vlan "+strconv.Itoa(v))
			}
		}
		for _, v := range cur.Permit {
			if !has(want.Permit, v) {
				lines = append(lines, "undo port trunk permit vlan "+strconv.Itoa(v))
			}
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return w.CLI.Configure(ctx, port, lines...)
}

func (*VLANWriter) PortVLANRestored(got connector.PortVLANState, saved map[string]json.RawMessage) bool {
	a, err1 := savedFrom(got.Saved)
	b, err2 := savedFrom(saved)
	if err1 != nil || err2 != nil {
		return false
	}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
