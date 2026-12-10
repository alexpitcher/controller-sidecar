package aoss

// Writes to an ArubaOS-Switch: the transport half only. Which ports and VLANs
// may be changed, the dry run, the audit record, the read-back and the revert
// belong to internal/writeguard; nothing here decides policy. What is here is
// a second, independent allowlist at the transport: a write session can send
// only the request shapes below, only for the ports and the VLAN range it was
// built with.
//
// NOT RUN ON ANY SWITCH. The request shapes come from Aruba's own code
// (docs/SOURCES.md 29, 30):
//
//	PUT    ports/<id>            {"id", "name"} or {"id", "is_port_enabled"}
//	PUT    ports/<id>/poe        the port's PoE settings with is_poe_enabled changed
//	POST   vlans                 {"vlan_id", "name"}
//	DELETE vlans/<id>
//	POST   vlans-ports           {"vlan_id", "port_id", "port_mode"}
//	PUT    vlans-ports/<vlan>-<port>
//	DELETE vlans-ports/<vlan>-<port>
//
// with port_mode POM_UNTAGGED or POM_TAGGED_STATIC. Assumed, not documented:
// that a VLAN that does not exist answers 404; that making a port untagged in
// one VLAN takes it out of the VLAN it was untagged in before (as the CLI
// does); the status codes beyond 200, 201 and 204. HPE's guide says the VLAN
// resources can be read by a manager only (from 16.08), and every write needs
// one. Speed and duplex have no documented write shape and are not offered.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

// WriteScope is what a write session may touch at all, whatever asks.
type WriteScope struct {
	// Ports are the front-panel ports that may be written, by the switch's own
	// names. Trunk groups ("Trk1") can never be listed.
	Ports            map[string]bool
	VLANMin, VLANMax int
}

const (
	modeUntagged = "POM_UNTAGGED"
	modeTagged   = "POM_TAGGED_STATIC"
)

// physPort is a front-panel port name: digits, optionally one leading letter.
var physPort = regexp.MustCompile(`^[A-Za-z]?[0-9]+$`)

func (w *WriteScope) portOK(p string) bool { return physPort.MatchString(p) && w.Ports[p] }
func (w *WriteScope) vlanOK(v int) bool    { return v >= w.VLANMin && v <= w.VLANMax && v > 1 }

// bodyObject reports whether the request body is a JSON object with at least one of,
// and nothing but, the allowed keys, and returns it.
func bodyObject(r *http.Request, allowed ...string) (map[string]json.RawMessage, bool) {
	if r.GetBody == nil {
		return nil, false
	}
	rc, err := r.GetBody()
	if err != nil {
		return nil, false
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, 1<<16))
	if err != nil {
		return nil, false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil || len(m) == 0 {
		return nil, false
	}
	for k := range m {
		ok := false
		for _, a := range allowed {
			ok = ok || a == k
		}
		if !ok {
			return nil, false
		}
	}
	return m, true
}

func str(m map[string]json.RawMessage, k string) string {
	var s string
	_ = json.Unmarshal(m[k], &s)
	return s
}

func num(m map[string]json.RawMessage, k string) int {
	n := -1
	_ = json.Unmarshal(m[k], &n)
	return n
}

var poeKeys = []string{"port_id", "is_poe_enabled", "poe_priority", "poe_allocation_method", "port_configured_type", "pre_standard_detect_enabled", "allocated_power_in_watts"}

// vlanPortOK: a port may be given a membership in the write range, or in a
// VLAN it was read as a member of (to put it back).
func (s *Session) vlanPortOK(v int, p, mode string) bool {
	if !s.write.portOK(p) || (mode != modeUntagged && mode != modeTagged) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write.vlanOK(v) || s.seen[p][v]
}

func splitVLANPort(id string) (int, string, bool) {
	v, p, ok := strings.Cut(id, "-")
	n, err := strconv.Atoi(v)
	return n, p, ok && err == nil
}

// writeAllowed is the transport's allowlist: exactly the request shapes listed
// at the top of this file, within the session's ports and VLAN range.
func (s *Session) writeAllowed(r *http.Request) bool {
	s.wmu.RLock()
	defer s.wmu.RUnlock()
	path, ok := strings.CutPrefix(r.URL.Path, "/rest/"+s.version+"/")
	if !ok || r.URL.RawQuery != "" || s.write == nil {
		return false
	}
	seg := strings.Split(path, "/")
	switch {
	case r.Method == http.MethodPut && len(seg) == 2 && seg[0] == "ports":
		m, ok := bodyObject(r, "id", "name", "is_port_enabled")
		return ok && len(m) == 2 && str(m, "id") == seg[1] && s.write.portOK(seg[1])
	case r.Method == http.MethodPut && len(seg) == 3 && seg[0] == "ports" && seg[2] == "poe":
		m, ok := bodyObject(r, poeKeys...)
		_, has := m["is_poe_enabled"]
		return ok && has && str(m, "port_id") == seg[1] && s.write.portOK(seg[1])
	case r.Method == http.MethodPost && len(seg) == 1 && seg[0] == "vlans":
		m, ok := bodyObject(r, "vlan_id", "name")
		return ok && len(m) == 2 && s.write.vlanOK(num(m, "vlan_id"))
	case r.Method == http.MethodDelete && len(seg) == 2 && seg[0] == "vlans":
		v, err := strconv.Atoi(seg[1])
		return err == nil && s.write.vlanOK(v)
	case r.Method == http.MethodPost && len(seg) == 1 && seg[0] == "vlans-ports":
		m, ok := bodyObject(r, "vlan_id", "port_id", "port_mode")
		return ok && len(m) == 3 && s.vlanPortOK(num(m, "vlan_id"), str(m, "port_id"), str(m, "port_mode"))
	case r.Method == http.MethodPut && len(seg) == 2 && seg[0] == "vlans-ports":
		v, p, ok := splitVLANPort(seg[1])
		m, okb := bodyObject(r, "vlan_id", "port_id", "port_mode")
		return ok && okb && len(m) == 3 && num(m, "vlan_id") == v && str(m, "port_id") == p && s.vlanPortOK(v, p, str(m, "port_mode"))
	case r.Method == http.MethodDelete && len(seg) == 2 && seg[0] == "vlans-ports":
		v, p, ok := splitVLANPort(seg[1])
		return ok && s.write.vlanOK(v) && s.write.portOK(p)
	}
	return false
}

// change sends one write and maps the reply: a refusal by the transport wraps
// safety.ErrMutationBlocked (nothing was sent), a 401 or 403 is
// connector.ErrNoWriteAccess (nothing changed).
func (s *Session) change(ctx context.Context, method, path string, body any) error {
	var b []byte
	if body != nil {
		var err error
		if b, err = json.Marshal(body); err != nil {
			return errors.New("aoss: cannot encode the request")
		}
	}
	s.mu.Lock()
	have := s.cookie != ""
	s.mu.Unlock()
	if !have {
		if err := s.login(ctx); err != nil {
			return err
		}
	}
	reply, status, err := s.send(ctx, method, path, b)
	if err != nil {
		return err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		// an expired session or an account that may not write: one new login tells them apart
		_ = s.Close(ctx)
		if err := s.login(ctx); err != nil {
			return err
		}
		if reply, status, err = s.send(ctx, method, path, b); err != nil {
			return err
		}
	}
	switch status {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("aoss: %s %s: HTTP %d: %w (a manager login is needed)", method, path, status, connector.ErrNoWriteAccess)
	}
	return fmt.Errorf("aoss: %s %s: HTTP %d: the switch said %q", method, path, status, replyText(reply))
}

// replyText is the switch's own explanation of a refusal, bounded and on one
// line. It is the switch's text about a request this process sent; it carries
// no credential.
func replyText(b []byte) string {
	t := strings.Join(strings.Fields(string(b)), " ")
	if len(t) > 300 {
		t = t[:300] + "..."
	}
	return t
}

// Forbid removes ports from what this session may write (ports found to be
// trunk members after the session was built).
func (s *Session) Forbid(ports map[string]bool) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if s.write == nil {
		return
	}
	for p := range ports {
		delete(s.write.Ports, p)
	}
}

// Writer implements connector.PortWriter and connector.VLANWriter on a write
// session. It has no LinkWriter: see the top of this file.
type Writer struct{ S *Session }

var (
	_ connector.PortWriter = (*Writer)(nil)
	_ connector.VLANWriter = (*Writer)(nil)
)

func (w *Writer) Vendor() string { return VendorName }

func (w *Writer) port(ctx context.Context, port string) (portElement, error) {
	var pe portElement
	if !physPort.MatchString(port) {
		return pe, fmt.Errorf("aoss: %q is not a front-panel port", port)
	}
	err := w.S.getJSON(ctx, "ports/"+url.PathEscape(port), &pe)
	return pe, err
}

func (w *Writer) poe(ctx context.Context, port string) (map[string]json.RawMessage, error) {
	if !physPort.MatchString(port) {
		return nil, fmt.Errorf("aoss: %q is not a front-panel port", port)
	}
	var m map[string]json.RawMessage
	err := w.S.getJSON(ctx, "ports/"+url.PathEscape(port)+"/poe", &m)
	var se *StatusError
	if errors.As(err, &se) && se.Status == http.StatusNotFound {
		return nil, fmt.Errorf("aoss: port %s has no PoE: %w", port, connector.ErrUnsupported)
	}
	if err == nil {
		if _, ok := m["is_poe_enabled"]; !ok {
			return nil, fmt.Errorf("aoss: port %s reports no PoE setting: %w", port, connector.ErrUnsupported)
		}
	}
	return m, err
}

// ReadPortSetting reads one setting in the neutral vocabulary.
func (w *Writer) ReadPortSetting(ctx context.Context, port string, s connector.PortSetting) (string, error) {
	switch s {
	case connector.SettingAdmin, connector.SettingDescription:
		pe, err := w.port(ctx, port)
		if err != nil {
			return "", err
		}
		if s == connector.SettingDescription {
			return pe.Name, nil
		}
		if pe.Enabled == nil {
			return "", fmt.Errorf("aoss: port %s did not report whether it is enabled", port)
		}
		return map[bool]string{true: "up", false: "down"}[*pe.Enabled], nil
	case connector.SettingPoE:
		m, err := w.poe(ctx, port)
		if err != nil {
			return "", err
		}
		var on bool
		if json.Unmarshal(m["is_poe_enabled"], &on) != nil {
			return "", fmt.Errorf("aoss: port %s: is_poe_enabled is not a boolean", port)
		}
		return map[bool]string{true: "on", false: "off"}[on], nil
	}
	return "", fmt.Errorf("aoss: unknown port setting %q", s)
}

func onOff(value, on, off string) (bool, error) {
	switch value {
	case on:
		return true, nil
	case off:
		return false, nil
	}
	return false, fmt.Errorf("aoss: value %q is neither %q nor %q", value, on, off)
}

// WritePortSetting sends one change. A port that is a member of a trunk group
// is refused here as well as by the guard.
func (w *Writer) WritePortSetting(ctx context.Context, port string, s connector.PortSetting, value string) error {
	if s != connector.SettingAdmin && s != connector.SettingDescription && s != connector.SettingPoE {
		return fmt.Errorf("aoss: unknown port setting %q", s)
	}
	pe, err := w.port(ctx, port)
	if err != nil {
		return err
	}
	if pe.TrunkGroup != "" {
		return fmt.Errorf("aoss: port %s is a member of %s: %w", port, pe.TrunkGroup, safety.ErrMutationBlocked)
	}
	path := "ports/" + url.PathEscape(port)
	switch s {
	case connector.SettingDescription:
		return w.S.change(ctx, http.MethodPut, path, map[string]any{"id": port, "name": value})
	case connector.SettingAdmin:
		up, err := onOff(value, "up", "down")
		if err != nil {
			return err
		}
		return w.S.change(ctx, http.MethodPut, path, map[string]any{"id": port, "is_port_enabled": up})
	}
	on, err := onOff(value, "on", "off")
	if err != nil {
		return err
	}
	cur, err := w.poe(ctx, port)
	if err != nil {
		return err
	}
	// the port's own PoE settings go back unchanged, in the fields Aruba's
	// module sends; only is_poe_enabled differs. A 2530 on YA.16.11 refuses
	// allocated_power_in_watts unless the port allocates by value ("can be set
	// only when poe_allocation_method is PPAM_VALUE", docs/11 2026-12-10), which
	// is also when Aruba's module sends it.
	body := map[string]any{}
	var method string
	_ = json.Unmarshal(cur["poe_allocation_method"], &method)
	for _, k := range poeKeys {
		if v, ok := cur[k]; ok && (k != "allocated_power_in_watts" || method == "PPAM_VALUE") {
			body[k] = v
		}
	}
	body["port_id"], body["is_poe_enabled"] = port, on
	return w.S.change(ctx, http.MethodPut, path+"/poe", body)
}

// ReadVLAN reads one VLAN's name; a 404 is "does not exist".
func (w *Writer) ReadVLAN(ctx context.Context, id int) (string, bool, error) {
	var v struct {
		Name string `json:"name"`
	}
	err := w.S.getJSON(ctx, "vlans/"+strconv.Itoa(id), &v)
	var se *StatusError
	if errors.As(err, &se) && se.Status == http.StatusNotFound {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v.Name, true, nil
}

func (w *Writer) CreateVLAN(ctx context.Context, id int, name string) error {
	return w.S.change(ctx, http.MethodPost, "vlans", map[string]any{"vlan_id": id, "name": name})
}

func (w *Writer) DeleteVLAN(ctx context.Context, id int) error {
	return w.S.change(ctx, http.MethodDelete, "vlans/"+strconv.Itoa(id), nil)
}

// membership is one row of the vlans-ports resource.
type membership struct {
	VLAN int    `json:"vlan_id"`
	Port string `json:"port_id"`
	Mode string `json:"port_mode"`
}

func (w *Writer) memberships(ctx context.Context) ([]membership, error) {
	var r struct {
		Rows []membership `json:"vlan_port_element"`
	}
	if err := w.S.getJSON(ctx, "vlans-ports", &r); err != nil {
		return nil, err
	}
	return r.Rows, nil
}

// VLANUsers lists the ports that are untagged or tagged members of the VLAN.
func (w *Writer) VLANUsers(ctx context.Context, id int) ([]string, error) {
	rows, err := w.memberships(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range rows {
		if m.VLAN == id && (m.Mode == modeUntagged || m.Mode == modeTagged) {
			out = append(out, m.Port)
		}
	}
	sort.Strings(out)
	return out, nil
}

const savedKey = "memberships"

func stateOf(rows []membership) connector.PortVLANState {
	var st connector.PortVLANState
	for _, m := range rows {
		switch m.Mode {
		case modeUntagged:
			st.Native = m.VLAN
		case modeTagged:
			st.Tagged = append(st.Tagged, m.VLAN)
		}
	}
	sort.Ints(st.Tagged)
	return st
}

func (w *Writer) portRows(ctx context.Context, port string) ([]membership, error) {
	if !physPort.MatchString(port) {
		return nil, fmt.Errorf("aoss: %q is not a front-panel port", port)
	}
	all, err := w.memberships(ctx)
	if err != nil {
		return nil, err
	}
	rows := []membership{}
	for _, m := range all {
		if m.Port == port {
			rows = append(rows, m)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].VLAN < rows[j].VLAN })
	w.S.remember(port, rows)
	return rows, nil
}

// remember records the VLANs a port was read on, so the transport lets the
// port be put back on them.
func (s *Session) remember(port string, rows []membership) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		return
	}
	if s.seen[port] == nil {
		s.seen[port] = map[int]bool{}
	}
	for _, m := range rows {
		s.seen[port][m.VLAN] = true
	}
}

// ReadPortVLAN reads the port's memberships; Saved keeps the rows verbatim.
func (w *Writer) ReadPortVLAN(ctx context.Context, port string) (connector.PortVLANState, error) {
	rows, err := w.portRows(ctx, port)
	if err != nil {
		return connector.PortVLANState{}, err
	}
	st := stateOf(rows)
	raw, err := json.Marshal(rows)
	if err != nil {
		return connector.PortVLANState{}, err
	}
	st.Saved = map[string]json.RawMessage{savedKey: raw}
	return st, nil
}

func hasVLAN(l []int, id int) bool {
	for _, v := range l {
		if v == id {
			return true
		}
	}
	return false
}

func (w *Writer) PlanPortVLAN(cur connector.PortVLANState, mode string, id int) bool {
	return w.PortVLANApplied(cur, mode, id)
}

func (w *Writer) PortVLANApplied(got connector.PortVLANState, mode string, id int) bool {
	switch mode {
	case "access":
		return got.Native == id
	case "trunk-add":
		return hasVLAN(got.Tagged, id)
	case "trunk-remove":
		return !hasVLAN(got.Tagged, id)
	}
	return false
}

func savedRows(saved map[string]json.RawMessage) ([]membership, error) {
	var rows []membership
	if raw, ok := saved[savedKey]; !ok || json.Unmarshal(raw, &rows) != nil {
		return nil, errors.New("aoss: the saved VLAN state of the port is not readable")
	}
	return rows, nil
}

// setMembership creates the row or changes its mode.
func (w *Writer) setMembership(ctx context.Context, port string, have []membership, id int, mode string) error {
	body := membership{VLAN: id, Port: port, Mode: mode}
	for _, m := range have {
		if m.VLAN == id {
			if m.Mode == mode {
				return nil
			}
			return w.S.change(ctx, http.MethodPut, "vlans-ports/"+strconv.Itoa(id)+"-"+url.PathEscape(port), body)
		}
	}
	return w.S.change(ctx, http.MethodPost, "vlans-ports", body)
}

// ApplyPortVLAN sends one membership change. No other membership of the port
// is sent or removed by this call.
func (w *Writer) ApplyPortVLAN(ctx context.Context, port string, cur connector.PortVLANState, mode string, id int) error {
	have, err := savedRows(cur.Saved)
	if err != nil {
		return err
	}
	switch mode {
	case "access":
		return w.setMembership(ctx, port, have, id, modeUntagged)
	case "trunk-add":
		return w.setMembership(ctx, port, have, id, modeTagged)
	case "trunk-remove":
		if !hasVLAN(cur.Tagged, id) {
			return nil
		}
		return w.S.change(ctx, http.MethodDelete, "vlans-ports/"+strconv.Itoa(id)+"-"+url.PathEscape(port), nil)
	}
	return fmt.Errorf("aoss: unknown VLAN mode %q", mode)
}

// RestorePortVLAN puts the saved memberships back: first every saved row is
// made true again (the untagged one first), then rows that were not there
// before are removed. The guard reads back and compares.
func (w *Writer) RestorePortVLAN(ctx context.Context, port string, saved map[string]json.RawMessage) error {
	want, err := savedRows(saved)
	if err != nil {
		return err
	}
	// the saved rows are an earlier read of this port, kept by the guard
	w.S.remember(port, want)
	have, err := w.portRows(ctx, port)
	if err != nil {
		return err
	}
	sort.SliceStable(want, func(i, j int) bool { return want[i].Mode == modeUntagged && want[j].Mode != modeUntagged })
	for _, m := range want {
		if m.Mode != modeUntagged && m.Mode != modeTagged {
			continue
		}
		if err := w.setMembership(ctx, port, have, m.VLAN, m.Mode); err != nil {
			return err
		}
	}
	if have, err = w.portRows(ctx, port); err != nil {
		return err
	}
	for _, m := range have {
		keep := false
		for _, s := range want {
			keep = keep || s.VLAN == m.VLAN
		}
		if !keep {
			if err := w.S.change(ctx, http.MethodDelete, "vlans-ports/"+strconv.Itoa(m.VLAN)+"-"+url.PathEscape(port), nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *Writer) PortVLANRestored(got connector.PortVLANState, saved map[string]json.RawMessage) bool {
	rows, err := savedRows(saved)
	if err != nil {
		return false
	}
	want := stateOf(rows)
	if got.Native != want.Native || len(got.Tagged) != len(want.Tagged) {
		return false
	}
	for i := range want.Tagged {
		if got.Tagged[i] != want.Tagged[i] {
			return false
		}
	}
	return true
}

// TrunkMembers lists the front-panel ports that are members of a trunk group,
// from the ports resource: they are never written.
func (s *Session) TrunkMembers(ctx context.Context) (map[string]bool, error) {
	var pr portsReply
	if err := s.getJSON(ctx, "ports", &pr); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, p := range pr.Ports {
		if p.TrunkGroup != "" {
			out[p.ID] = true
		}
	}
	return out, nil
}
