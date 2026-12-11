package junos

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// savedKey is the key of a port's stored VLAN properties in PortVLANState.Saved.
const savedKey = "junos"

// portSaved is what RestorePortVLAN needs: the port's own statements, and the
// id each member token stood for when they were read.
type portSaved struct {
	Cfg ifaceCfg       `json:"cfg"`
	IDs map[string]int `json:"ids"`
}

var vlanNameText = regexp.MustCompile(`^` + textPat + `{1,32}$`)

// ReadVLAN finds a VLAN by id. Its name is the one it was asked for with when
// this connector created it (kept in the description), else its Junos name.
func (w *Writer) ReadVLAN(ctx context.Context, id int) (string, bool, error) {
	t, err := readVLANs(ctx, w.C.Config)
	if err != nil {
		return "", false, err
	}
	return vlanName(t, id)
}

func vlanName(t vlanTable, id int) (string, bool, error) {
	key, ok := t.names[id]
	if !ok {
		return "", false, nil
	}
	if key == vlanKey(id) && t.desc[key] != "" {
		return t.desc[key], true, nil
	}
	return key, true, nil
}

// CreateVLAN creates [edit vlans hpen-<id>] with the id and, as its
// description, the name asked for.
func (w *Writer) CreateVLAN(ctx context.Context, id int, name string) error {
	if !w.Scope.vlanOK(id) {
		return blocked("VLAN %d is not in this connector's write scope", id)
	}
	if !vlanNameText.MatchString(name) {
		return blocked("a VLAN name must be 1 to 32 printable ASCII characters without a double quote or a backslash")
	}
	t, err := readVLANs(ctx, w.C.Config)
	if err != nil {
		return blocked("the VLANs could not be read before the write: %v", err)
	}
	key := vlanKey(id)
	if other, ok := t.names[id]; ok {
		return blocked("VLAN %d already exists (as %q)", id, other)
	}
	if _, ok := t.ids[key]; ok {
		return blocked("a VLAN named %s already exists with another id", key)
	}
	lines := []string{"set vlans " + key + " vlan-id " + strconv.Itoa(id), `set vlans ` + key + ` description "` + name + `"`}
	return w.C.Configure(ctx, w.Scope, fmt.Sprintf("create VLAN %d", id), lines, func(ctx context.Context, get configReader) error {
		t, err := readVLANs(ctx, get)
		if err != nil {
			return err
		}
		if n, ok, _ := vlanName(t, id); !ok || n != name {
			return fmt.Errorf("%w: VLAN %d reads %q (exists: %v) after the commit", connector.ErrReadBackMismatch, id, n, ok)
		}
		return nil
	})
}

// DeleteVLAN removes a VLAN this connector created. A VLAN under any other
// name is not deleted.
func (w *Writer) DeleteVLAN(ctx context.Context, id int) error {
	if !w.Scope.vlanOK(id) {
		return blocked("VLAN %d is not in this connector's write scope", id)
	}
	t, err := readVLANs(ctx, w.C.Config)
	if err != nil {
		return blocked("the VLANs could not be read before the write: %v", err)
	}
	key, ok := t.names[id]
	if !ok {
		return nil
	}
	if key != vlanKey(id) {
		return blocked("VLAN %d is named %q, not %s: this connector did not create it", id, key, vlanKey(id))
	}
	return w.C.Configure(ctx, w.Scope, fmt.Sprintf("delete VLAN %d", id), []string{"delete vlans " + key}, func(ctx context.Context, get configReader) error {
		t, err := readVLANs(ctx, get)
		if err != nil {
			return err
		}
		if _, ok := t.names[id]; ok {
			return fmt.Errorf("%w: VLAN %d is still there after the commit", connector.ErrReadBackMismatch, id)
		}
		return nil
	})
}

// VLANUsers lists every interface (ports, aggregates and any other) whose
// configuration uses the VLAN, as a member in any form or as its native VLAN.
func (w *Writer) VLANUsers(ctx context.Context, id int) ([]string, error) {
	t, err := readVLANs(ctx, w.C.Config)
	if err != nil {
		return nil, err
	}
	cfg, err := w.C.Config(ctx, filterInterfaces)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range cfg.at("interfaces").kids("interface") {
		c := ifaceOf(n)
		uses := c.Native == id
		for _, m := range c.Members {
			uses = uses || t.covers(m, id)
		}
		if uses {
			out = append(out, n.text("name"))
		}
	}
	sort.Strings(out)
	return out, nil
}

// portState turns a port's statements into the neutral state. An access port
// (or one with no mode: access is the default) has its one member as the
// untagged VLAN; a trunk has its native-vlan-id untagged and its other
// members tagged.
func portState(port string, c ifaceCfg, t vlanTable) (connector.PortVLANState, error) {
	if c.OldStyle {
		return connector.PortVLANState{}, fmt.Errorf("junos: port %s is configured in the older software style (port-mode), which this connector does not write", port)
	}
	saved := portSaved{Cfg: c, IDs: map[string]int{}}
	var ids []int
	for _, m := range c.Members {
		id, ok := t.resolve(m)
		if !ok {
			return connector.PortVLANState{}, fmt.Errorf("junos: port %s has the VLAN member %q, a form this connector does not model (a range, \"all\" or an undefined name)", port, m)
		}
		saved.IDs[m] = id
		ids = append(ids, id)
	}
	st := connector.PortVLANState{}
	if c.Mode == "trunk" {
		st.Native = c.Native
		for _, id := range ids {
			if id != c.Native {
				st.Tagged = append(st.Tagged, id)
			}
		}
		sort.Ints(st.Tagged)
	} else {
		if len(ids) > 1 {
			return connector.PortVLANState{}, fmt.Errorf("junos: port %s is not a trunk and has %d VLAN members", port, len(ids))
		}
		if len(ids) == 1 {
			st.Native = ids[0]
		}
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		return connector.PortVLANState{}, err
	}
	st.Saved = map[string]json.RawMessage{savedKey: raw}
	return st, nil
}

func readPortState(ctx context.Context, get configReader, port string) (connector.PortVLANState, error) {
	c, err := readIface(ctx, get, port)
	if err != nil {
		return connector.PortVLANState{}, err
	}
	t, err := readVLANs(ctx, get)
	if err != nil {
		return connector.PortVLANState{}, err
	}
	return portState(port, c, t)
}

// ReadPortVLAN reads a port's VLAN membership from the committed configuration.
func (w *Writer) ReadPortVLAN(ctx context.Context, port string) (connector.PortVLANState, error) {
	return readPortState(ctx, w.C.Config, port)
}

func applied(s connector.PortVLANState, mode string, id int) bool {
	if mode == "access" {
		return s.Native == id
	}
	in := false
	for _, t := range s.Tagged {
		in = in || t == id
	}
	if mode == "trunk-remove" {
		return !in
	}
	return in
}

func (w *Writer) PlanPortVLAN(cur connector.PortVLANState, mode string, id int) bool {
	return applied(cur, mode, id)
}

func (w *Writer) PortVLANApplied(got connector.PortVLANState, mode string, id int) bool {
	return applied(got, mode, id)
}

func savedOf(saved map[string]json.RawMessage) (portSaved, error) {
	var s portSaved
	raw, ok := saved[savedKey]
	if !ok {
		return s, fmt.Errorf("junos: the saved port state has no %q entry", savedKey)
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, fmt.Errorf("junos: the saved port state is not readable: %w", err)
	}
	return s, nil
}

const esPath = " unit 0 family ethernet-switching"

// ApplyPortVLAN sends one membership change as one commit, so every other
// member stays on the port throughout.
//
//   - access: on an access port the one member is replaced; on a trunk the
//     VLAN becomes the native VLAN (and a member).
//   - trunk-add: on a trunk the VLAN is added as a member; an access port
//     becomes a trunk whose native VLAN is the VLAN it was in.
//   - trunk-remove: the member is taken out.
func (w *Writer) ApplyPortVLAN(ctx context.Context, port string, cur connector.PortVLANState, mode string, id int) error {
	if mode != "access" && mode != "trunk-add" && mode != "trunk-remove" {
		return blocked("VLAN mode %q is not one this connector knows", mode)
	}
	if id < 1 || id > 4094 {
		return blocked("VLAN %d is not a VLAN id", id)
	}
	now, err := w.writable(ctx, port)
	if err != nil {
		return err
	}
	s, err := savedOf(cur.Saved)
	if err != nil {
		return blocked("%v", err)
	}
	// the state the caller planned from must still be the port's
	if !sameVLANConfig(now, s.Cfg) {
		return blocked("port %s changed since it was read; nothing was sent", port)
	}
	base := "interfaces " + port
	tok := strconv.Itoa(id)
	var lines []string
	has := false
	for _, m := range s.Cfg.Members {
		has = has || s.IDs[m] == id
	}
	switch mode {
	case "access":
		if s.Cfg.Mode == "trunk" {
			if !has {
				lines = append(lines, "set "+base+esPath+" vlan members "+tok)
			}
			lines = append(lines, "set "+base+" native-vlan-id "+tok)
		} else {
			for _, m := range s.Cfg.Members {
				lines = append(lines, "delete "+base+esPath+" vlan members "+m)
			}
			if s.Cfg.Mode == "" {
				lines = append(lines, "set "+base+esPath+" interface-mode access")
			}
			lines = append(lines, "set "+base+esPath+" vlan members "+tok)
		}
	case "trunk-add":
		if s.Cfg.Mode != "trunk" {
			lines = append(lines, "set "+base+esPath+" interface-mode trunk")
			if cur.Native != 0 {
				lines = append(lines, "set "+base+" native-vlan-id "+strconv.Itoa(cur.Native))
			}
		}
		lines = append(lines, "set "+base+esPath+" vlan members "+tok)
	case "trunk-remove":
		for _, m := range s.Cfg.Members {
			if s.IDs[m] == id {
				lines = append(lines, "delete "+base+esPath+" vlan members "+m)
			}
		}
		if len(lines) == 0 {
			return nil
		}
	}
	return w.C.Configure(ctx, w.Scope, fmt.Sprintf("port %s VLAN %s %d", port, mode, id), lines, func(ctx context.Context, get configReader) error {
		got, err := readPortState(ctx, get, port)
		if err != nil {
			return err
		}
		if !applied(got, mode, id) {
			return fmt.Errorf("%w: port %s does not show VLAN %d as %s after the commit", connector.ErrReadBackMismatch, port, id, mode)
		}
		return nil
	})
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// sameVLANConfig compares the statements RestorePortVLAN puts back.
func sameVLANConfig(a, b ifaceCfg) bool {
	return a.Family == b.Family && a.Mode == b.Mode && a.Native == b.Native && sameSet(a.Members, b.Members) && (a.Unit == b.Unit || a.Family)
}

// RestorePortVLAN puts the saved statements back: the members, the mode and
// the native VLAN, each only where it differs, in one commit. Anything else
// under the port is left as it is.
func (w *Writer) RestorePortVLAN(ctx context.Context, port string, saved map[string]json.RawMessage) error {
	want, err := savedOf(saved)
	if err != nil {
		return blocked("%v", err)
	}
	now, err := w.writable(ctx, port)
	if err != nil {
		return err
	}
	if sameVLANConfig(now, want.Cfg) {
		return nil
	}
	base := "interfaces " + port
	var lines []string
	switch {
	case !want.Cfg.Family && now.Family && !want.Cfg.Unit:
		lines = append(lines, "delete "+base+" unit 0")
	case !want.Cfg.Family && now.Family:
		lines = append(lines, "delete "+base+esPath)
	case want.Cfg.Family:
		in := func(list []string, v string) bool {
			for _, x := range list {
				if x == v {
					return true
				}
			}
			return false
		}
		for _, m := range now.Members {
			if !in(want.Cfg.Members, m) {
				lines = append(lines, "delete "+base+esPath+" vlan members "+m)
			}
		}
		if want.Cfg.Mode != now.Mode {
			if want.Cfg.Mode == "" {
				lines = append(lines, "delete "+base+esPath+" interface-mode")
			} else {
				lines = append(lines, "set "+base+esPath+" interface-mode "+want.Cfg.Mode)
			}
		}
		for _, m := range want.Cfg.Members {
			if !in(now.Members, m) {
				lines = append(lines, "set "+base+esPath+" vlan members "+m)
			}
		}
	}
	if want.Cfg.Native != now.Native {
		if want.Cfg.Native == 0 {
			lines = append(lines, "delete "+base+" native-vlan-id")
		} else {
			lines = append(lines, "set "+base+" native-vlan-id "+strconv.Itoa(want.Cfg.Native))
		}
	}
	return w.C.Configure(ctx, w.Scope, fmt.Sprintf("port %s VLAN restore", port), lines, func(ctx context.Context, get configReader) error {
		got, err := readIface(ctx, get, port)
		if err != nil {
			return err
		}
		if !sameVLANConfig(got, want.Cfg) {
			return fmt.Errorf("%w: port %s does not show its saved VLAN statements after the commit", connector.ErrReadBackMismatch, port)
		}
		return nil
	})
}

// PortVLANRestored reports whether a read-back carries the saved statements.
func (w *Writer) PortVLANRestored(got connector.PortVLANState, saved map[string]json.RawMessage) bool {
	a, err1 := savedOf(got.Saved)
	b, err2 := savedOf(saved)
	return err1 == nil && err2 == nil && sameVLANConfig(a.Cfg, b.Cfg)
}
