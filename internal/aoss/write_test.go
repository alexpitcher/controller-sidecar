package aoss

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

// fakeWSwitch is a stateful ArubaOS-Switch for the write tests: ports 1..4
// (4 is in trunk group Trk1, 3 has no PoE), a VLAN table and the port
// memberships. It encodes this project's reading of Aruba's sample code, with
// the assumptions listed in write.go; it is not a 2530.
type fakeWSwitch struct {
	srv *httptest.Server

	mu       sync.Mutex
	readOnly bool   // the account is an operator: every write is 403
	reject   string // when set, every write is answered 400 with this body and changes nothing
	sessions map[string]bool
	next     int
	ports    map[string]map[string]any
	poe      map[string]map[string]any
	vlans    map[int]string
	members  []membership
	writes   []string // "METHOD path body" of every write that reached the switch
}

func newWFake(t *testing.T) *fakeWSwitch {
	t.Helper()
	f := &fakeWSwitch{sessions: map[string]bool{}, ports: map[string]map[string]any{}, poe: map[string]map[string]any{},
		vlans: map[int]string{1: "DEFAULT_VLAN", 10: "users"}}
	for _, id := range []string{"1", "2", "3", "4"} {
		f.ports[id] = map[string]any{"uri": "/ports/" + id, "id": id, "name": "", "is_port_enabled": true, "is_port_up": false,
			"config_mode": "PCM_AUTO", "trunk_mode": "PTT_NONE", "lacp_status": "LAS_DISABLED", "trunk_group": ""}
		if id != "3" {
			f.poe[id] = map[string]any{"uri": "/ports/" + id + "/poe", "port_id": id, "is_poe_enabled": true, "poe_priority": "PPP_LOW",
				"poe_allocation_method": "PPAM_USAGE", "allocated_power_in_watts": 17, "port_configured_type": "", "pre_standard_detect_enabled": false}
		}
		f.members = append(f.members, membership{VLAN: 1, Port: id, Mode: modeUntagged})
	}
	f.ports["4"]["trunk_group"] = "Trk1"
	f.members = append(f.members, membership{VLAN: 10, Port: "1", Mode: modeTagged})
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeWSwitch) setMember(m membership) {
	out := f.members[:0:0]
	for _, x := range f.members {
		same := x.Port == m.Port && x.VLAN == m.VLAN
		// a port is untagged in one VLAN only: the new one replaces the old
		moved := x.Port == m.Port && m.Mode == modeUntagged && x.Mode == modeUntagged
		if !same && !moved {
			out = append(out, x)
		}
	}
	f.members = append(out, m)
}

func (f *fakeWSwitch) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path, ok := strings.CutPrefix(r.URL.Path, "/rest/v4/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	body, _ := io.ReadAll(r.Body)
	cookie := r.Header.Get("cookie")
	if path == "login-sessions" {
		switch r.Method {
		case http.MethodPost:
			f.next++
			c := "sessionId=w" + strconv.Itoa(f.next)
			f.sessions[c] = true
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"cookie": c})
		case http.MethodDelete:
			delete(f.sessions, cookie)
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	if !f.sessions[cookie] {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	seg := strings.Split(path, "/")
	if r.Method != http.MethodGet {
		if f.readOnly {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		f.writes = append(f.writes, r.Method+" "+path+" "+string(body))
		if f.reject != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(f.reject))
			return
		}
	}
	var in map[string]any
	_ = json.Unmarshal(body, &in)
	switch {
	case r.Method == http.MethodGet && path == "ports":
		var l []any
		for _, id := range []string{"1", "2", "3", "4"} {
			l = append(l, f.ports[id])
		}
		reply(map[string]any{"port_element": l})
	case len(seg) == 2 && seg[0] == "ports" && f.ports[seg[1]] != nil:
		if r.Method == http.MethodPut {
			for k, v := range in {
				f.ports[seg[1]][k] = v
			}
		}
		reply(f.ports[seg[1]])
	case len(seg) == 3 && seg[0] == "ports" && seg[2] == "poe" && f.poe[seg[1]] != nil:
		if r.Method == http.MethodPut {
			m, _ := in["poe_allocation_method"].(string)
			if m == "" {
				m, _ = f.poe[seg[1]]["poe_allocation_method"].(string)
			}
			if _, has := in["allocated_power_in_watts"]; has && m != "PPAM_VALUE" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message":"allocated_power_in_watts can be set only when poe_allocation_method is PPAM_VALUE"}`))
				return
			}
			for k, v := range in {
				f.poe[seg[1]][k] = v
			}
		}
		reply(f.poe[seg[1]])
	case r.Method == http.MethodPost && path == "vlans":
		id := int(in["vlan_id"].(float64))
		if _, dup := f.vlans[id]; dup {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.vlans[id] = in["name"].(string)
		w.WriteHeader(http.StatusCreated)
		reply(in)
	case len(seg) == 2 && seg[0] == "vlans":
		id, _ := strconv.Atoi(seg[1])
		name, ok := f.vlans[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodDelete {
			delete(f.vlans, id)
			out := f.members[:0:0]
			for _, m := range f.members {
				if m.VLAN != id {
					out = append(out, m)
				}
			}
			f.members = out
			w.WriteHeader(http.StatusNoContent)
			return
		}
		reply(map[string]any{"vlan_id": id, "name": name})
	case r.Method == http.MethodGet && path == "vlans-ports":
		rows := append([]membership(nil), f.members...)
		sort.Slice(rows, func(i, j int) bool {
			return rows[i].VLAN < rows[j].VLAN || rows[i].VLAN == rows[j].VLAN && rows[i].Port < rows[j].Port
		})
		reply(map[string]any{"vlan_port_element": rows})
	case seg[0] == "vlans-ports" && (r.Method == http.MethodPost || r.Method == http.MethodPut):
		var m membership
		if json.Unmarshal(body, &m) != nil || f.vlans[m.VLAN] == "" || f.ports[m.Port] == nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.setMember(m)
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		}
		reply(m)
	case len(seg) == 2 && seg[0] == "vlans-ports" && r.Method == http.MethodDelete:
		v, p, _ := splitVLANPort(seg[1])
		out := f.members[:0:0]
		for _, m := range f.members {
			if m.VLAN != v || m.Port != p {
				out = append(out, m)
			}
		}
		f.members = out
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

// writer builds a Writer whose transport may write ports 1 to 3 and the test
// VLAN range. Port 4 (a trunk member) is listed on purpose in one test only.
func (f *fakeWSwitch) writer(t *testing.T, ports ...string) *Writer {
	t.Helper()
	if len(ports) == 0 {
		ports = []string{"1", "2", "3"}
	}
	sc := &WriteScope{Ports: map[string]bool{}, VLANMin: 3900, VLANMax: 3999}
	for _, p := range ports {
		sc.Ports[p] = true
	}
	s, err := NewSession(Options{BaseURL: f.srv.URL, Version: "v4", Username: fakeUser, Password: fakePass, Write: sc})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(t.Context()) })
	return &Writer{S: s}
}

func (f *fakeWSwitch) wrote() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.writes...)
}

func TestPortWriterPassesTheSuite(t *testing.T) {
	conformance.RunPortWriter(t, func(t *testing.T) (connector.PortWriter, string) { return newWFake(t).writer(t), "2" })
}

func TestVLANWriterPassesTheSuite(t *testing.T) {
	conformance.RunVLANWriter(t, func(t *testing.T) (connector.VLANWriter, string, int, string) {
		return newWFake(t).writer(t), "2", 3900, "sidecar-test"
	})
}

// What reaches the switch is exactly the documented shape, and nothing else.
func TestWritesSendOnlyTheDocumentedShapes(t *testing.T) {
	f := newWFake(t)
	w := f.writer(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(w.WritePortSetting(ctx, "2", connector.SettingDescription, "desk"))
	must(w.WritePortSetting(ctx, "2", connector.SettingAdmin, "down"))
	must(w.WritePortSetting(ctx, "2", connector.SettingPoE, "off"))
	must(w.CreateVLAN(ctx, 3900, "sidecar-test"))
	cur, err := w.ReadPortVLAN(ctx, "2")
	must(err)
	must(w.ApplyPortVLAN(ctx, "2", cur, "trunk-add", 3900))
	cur, err = w.ReadPortVLAN(ctx, "2")
	must(err)
	must(w.ApplyPortVLAN(ctx, "2", cur, "access", 3900))
	want := []string{
		`PUT ports/2 {"id":"2","name":"desk"}`,
		`PUT ports/2 {"id":"2","is_port_enabled":false}`,
		`PUT ports/2/poe {"is_poe_enabled":false,"poe_allocation_method":"PPAM_USAGE","poe_priority":"PPP_LOW","port_configured_type":"","port_id":"2","pre_standard_detect_enabled":false}`,
		`POST vlans {"name":"sidecar-test","vlan_id":3900}`,
		`POST vlans-ports {"vlan_id":3900,"port_id":"2","port_mode":"POM_TAGGED_STATIC"}`,
		`PUT vlans-ports/3900-2 {"vlan_id":3900,"port_id":"2","port_mode":"POM_UNTAGGED"}`,
	}
	got := f.wrote()
	if len(got) != len(want) {
		t.Fatalf("writes: %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("write %d:\n got %s\nwant %s", i, got[i], want[i])
		}
	}
}

// The transport's own allowlist: the guard is not involved here, so each of
// these would reach the switch if the transport let it.
func TestTransportRefusesWritesOutsideItsScope(t *testing.T) {
	f := newWFake(t)
	w := f.writer(t)
	ctx := t.Context()
	for name, do := range map[string]func() error{
		"a port outside the list": func() error {
			return w.S.change(ctx, http.MethodPut, "ports/4", map[string]any{"id": "4", "name": "x"})
		},
		"a trunk group": func() error {
			return w.S.change(ctx, http.MethodPut, "ports/Trk1", map[string]any{"id": "Trk1", "name": "x"})
		},
		"another field of a port": func() error {
			return w.S.change(ctx, http.MethodPut, "ports/2", map[string]any{"id": "2", "config_mode": "PCM_100FDX"})
		},
		"two port fields at once": func() error {
			return w.S.change(ctx, http.MethodPut, "ports/2", map[string]any{"id": "2", "name": "x", "is_port_enabled": false})
		},
		"a body naming another port": func() error {
			return w.S.change(ctx, http.MethodPut, "ports/2", map[string]any{"id": "1", "name": "x"})
		},
		"a VLAN outside the range": func() error { return w.CreateVLAN(ctx, 20, "x") },
		"VLAN 1":                   func() error { return w.DeleteVLAN(ctx, 1) },
		"an existing VLAN outside the range": func() error {
			return w.DeleteVLAN(ctx, 10)
		},
		"a VLAN with extra settings": func() error {
			return w.S.change(ctx, http.MethodPost, "vlans", map[string]any{"vlan_id": 3900, "name": "x", "is_management_vlan": true})
		},
		"a membership in a VLAN the port was never read on": func() error {
			return w.S.change(ctx, http.MethodPost, "vlans-ports", membership{VLAN: 10, Port: "2", Mode: modeUntagged})
		},
		"a forbidden-mode membership": func() error {
			return w.S.change(ctx, http.MethodPost, "vlans-ports", membership{VLAN: 3900, Port: "2", Mode: "POM_FORBIDDEN"})
		},
		"removing a port from a VLAN outside the range": func() error {
			return w.S.change(ctx, http.MethodDelete, "vlans-ports/10-1", nil)
		},
		"the CLI resource": func() error { return w.S.change(ctx, http.MethodPost, "cli", map[string]any{"cmd": "reload"}) },
		"a reboot":         func() error { return w.S.change(ctx, http.MethodPost, "system/reboot", map[string]any{}) },
		"the management user": func() error {
			return w.S.change(ctx, http.MethodPut, "management-user/manager", map[string]any{"name": "x"})
		},
		"PoE of a port outside the list": func() error {
			return w.S.change(ctx, http.MethodPut, "ports/4/poe", map[string]any{"port_id": "4", "is_poe_enabled": false})
		},
	} {
		if err := do(); !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := f.wrote(); len(got) != 0 {
		t.Fatalf("writes reached the switch: %q", got)
	}
}

// A trunk member is refused by the writer even when someone lists it.
func TestATrunkMemberIsNeverWritten(t *testing.T) {
	f := newWFake(t)
	w := f.writer(t, "4")
	for _, s := range []connector.PortSetting{connector.SettingAdmin, connector.SettingDescription, connector.SettingPoE} {
		if err := w.WritePortSetting(t.Context(), "4", s, map[connector.PortSetting]string{connector.SettingAdmin: "down", connector.SettingDescription: "x", connector.SettingPoE: "off"}[s]); !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("%s: %v", s, err)
		}
	}
	if got := f.wrote(); len(got) != 0 {
		t.Fatalf("writes reached the switch: %q", got)
	}
	tm, err := w.S.TrunkMembers(t.Context())
	if err != nil || len(tm) != 1 || !tm["4"] {
		t.Fatalf("%v %v", tm, err)
	}
}

func TestAPortWithoutPoEIsUnsupportedNotOff(t *testing.T) {
	w := newWFake(t).writer(t)
	if _, err := w.ReadPortSetting(t.Context(), "3", connector.SettingPoE); !errors.Is(err, connector.ErrUnsupported) {
		t.Fatalf("%v", err)
	}
	if err := w.WritePortSetting(t.Context(), "3", connector.SettingPoE, "off"); !errors.Is(err, connector.ErrUnsupported) {
		t.Fatalf("%v", err)
	}
}

func TestAnAccountThatCannotWriteSaysSo(t *testing.T) {
	f := newWFake(t)
	f.readOnly = true
	w := f.writer(t)
	if err := w.WritePortSetting(t.Context(), "2", connector.SettingDescription, "x"); !errors.Is(err, connector.ErrNoWriteAccess) {
		t.Fatalf("%v", err)
	}
	f.mu.Lock()
	open := len(f.sessions)
	f.mu.Unlock()
	if open != 1 {
		t.Fatalf("%d sessions open after a refused write, want 1", open)
	}
}

// A port goes back onto its original VLAN, which lies outside the write range,
// and its other memberships are untouched throughout.
func TestRestorePutsThePortBackOnItsOwnVLANs(t *testing.T) {
	f := newWFake(t)
	w := f.writer(t)
	ctx := t.Context()
	before, err := w.ReadPortVLAN(ctx, "1")
	if err != nil || before.Native != 1 || len(before.Tagged) != 1 || before.Tagged[0] != 10 {
		t.Fatalf("%+v %v", before, err)
	}
	if err := w.CreateVLAN(ctx, 3900, "sidecar-test"); err != nil {
		t.Fatal(err)
	}
	if err := w.ApplyPortVLAN(ctx, "1", before, "access", 3900); err != nil {
		t.Fatal(err)
	}
	mid, _ := w.ReadPortVLAN(ctx, "1")
	if mid.Native != 3900 || len(mid.Tagged) != 1 || mid.Tagged[0] != 10 {
		t.Fatalf("after access: %+v", mid)
	}
	// a new process, as after a crash: only the guard's saved state is known
	w2 := f.writer(t)
	if err := w2.RestorePortVLAN(ctx, "1", before.Saved); err != nil {
		t.Fatal(err)
	}
	after, err := w2.ReadPortVLAN(ctx, "1")
	if err != nil || !w2.PortVLANRestored(after, before.Saved) {
		t.Fatalf("%+v %v", after, err)
	}
	for _, wr := range f.wrote() {
		if strings.Contains(wr, "vlans-ports/10-") || strings.Contains(wr, `"vlan_id":10`) {
			t.Errorf("the port's other membership was sent: %s", wr)
		}
	}
}

func TestAReadOnlySessionCannotWrite(t *testing.T) {
	f := newWFake(t)
	s, err := NewSession(Options{BaseURL: f.srv.URL, Version: "v4", Username: fakeUser, Password: fakePass})
	if err != nil {
		t.Fatal(err)
	}
	w := &Writer{S: s}
	if err := w.WritePortSetting(t.Context(), "2", connector.SettingDescription, "x"); !errors.Is(err, safety.ErrMutationBlocked) {
		t.Fatalf("%v", err)
	}
	if _, err := NewSession(Options{BaseURL: f.srv.URL, Version: "v4", Write: &WriteScope{}}); err == nil {
		t.Fatal("a write session without a login was accepted")
	}
}

// A write the switch rejects: the error carries the switch's own reason, and
// the guard, seeing the value unchanged, sends no second write.
func TestARejectedWriteSaysWhyAndIsNotReverted(t *testing.T) {
	f := newWFake(t)
	f.reject = `{"message": "synthetic reason:\n field x"}`
	w := f.writer(t)
	sc := connector.Scope{Writable: func(string) bool { return true }, Denied: func(string) bool { return false }}
	g := &writeguard.Writer{V: w, Policy: writeguard.LabPolicy(sc), Audit: filepath.Join(t.TempDir(), "audit.jsonl")}
	res := g.Do(t.Context(), writeguard.Op{Port: "2", Kind: writeguard.KindDescription, Value: "desk"}, false)
	if res.Err == nil || res.Applied || res.RevertAttempted {
		t.Fatalf("%+v", res)
	}
	for _, want := range []string{"HTTP 400", "synthetic reason:", "nothing changed, no revert was needed"} {
		if !strings.Contains(res.Err.Error(), want) {
			t.Errorf("missing %q in %v", want, res.Err)
		}
	}
	if got := f.wrote(); len(got) != 1 {
		t.Fatalf("writes sent: %q", got)
	}
}

// A port that allocates PoE by value keeps its wattage in the request.
func TestPoEWriteKeepsTheWattageOnlyWhenAllocatedByValue(t *testing.T) {
	f := newWFake(t)
	f.mu.Lock()
	f.poe["2"]["poe_allocation_method"] = "PPAM_VALUE"
	f.mu.Unlock()
	w := f.writer(t)
	if err := w.WritePortSetting(t.Context(), "2", connector.SettingPoE, "off"); err != nil {
		t.Fatal(err)
	}
	if got := f.wrote(); len(got) != 1 || !strings.Contains(got[0], `"allocated_power_in_watts":17`) {
		t.Fatalf("%q", got)
	}
}
