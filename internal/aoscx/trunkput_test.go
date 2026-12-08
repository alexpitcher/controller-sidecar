package aoscx

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// trunkSwitch is a tiny TLS switch holding one port, behaving as the real v10.17
// did in the lab: GET ?selector=writable gives vlan_trunks as an object keyed by
// id, a PUT replaces the list, a PATCH merges it.
type trunkSwitch struct {
	srv   *httptest.Server
	mu    sync.Mutex
	port  map[string]any
	puts  int
	nulls int
}

func newTrunkSwitch(t *testing.T, trunks ...int) *trunkSwitch {
	t.Helper()
	f := &trunkSwitch{port: map[string]any{
		"name": "1/1/22", "vlan_mode": "native-untagged", "vlan_tag": map[string]string{"1": "/rest/v10.17/system/vlans/1"},
		"description": "keep me", "admin": "up",
	}}
	f.setTrunks(trunks)
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *trunkSwitch) setTrunks(ids []int) {
	m := map[string]string{}
	for _, id := range ids {
		m[itoa(id)] = "/rest/v10.17/system/vlans/" + itoa(id)
	}
	f.port["vlan_trunks"] = m
}

func (f *trunkSwitch) handle(w http.ResponseWriter, r *http.Request) {
	base := "/rest/v10.17/"
	if r.Method == http.MethodPost && r.URL.Path == base+"login" {
		http.SetCookie(w, &http.Cookie{Name: "id", Value: "s", Path: "/"})
		w.Header().Set("X-Csrf-Token", "c")
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == base+"logout" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.EscapedPath() != base+"system/interfaces/1%2F1%2F22" {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		json.NewEncoder(w).Encode(f.port)
	case http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		json.Unmarshal(b, &body)
		f.puts++
		uris, _ := body["vlan_trunks"].([]any)
		ids := []int{}
		for _, u := range uris {
			var id int
			s := u.(string)
			for _, c := range s[len("/rest/v10.17/system/vlans/"):] {
				id = id*10 + int(c-'0')
			}
			ids = append(ids, id)
		}
		f.setTrunks(ids)
		w.WriteHeader(200)
	case http.MethodPatch:
		b, _ := io.ReadAll(r.Body)
		if string(b) == `{"vlan_trunks":null}` {
			f.nulls++
			f.setTrunks(nil)
		}
		w.WriteHeader(204)
	}
}

func (f *trunkSwitch) session(t *testing.T) *Session {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(f.srv.Certificate())
	sc := LabScope([]string{"1/1/24"}, []int{1})
	s, err := NewSession(Options{BaseURL: f.srv.URL, Version: "v10.17", Username: "u", Password: "pw-123456", RootCAs: pool, AllowWrites: true, Scope: &sc})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func trunksOf(f *trunkSwitch) []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, _ := json.Marshal(f.port["vlan_trunks"])
	return TrunkIDs(raw)
}

// Removing one VLAN is one PUT: the others never leave the port, nothing else changes.
func TestRemoveTrunksIsOnePUTAndTouchesNothingElse(t *testing.T) {
	f := newTrunkSwitch(t, 3000, 3901, 3902)
	s := f.session(t)
	if err := s.RemoveTrunks(context.Background(), "1/1/22", []int{3000, 3902}); err != nil {
		t.Fatal(err)
	}
	if got := trunksOf(f); !sameInts(got, []int{3000, 3902}) || f.puts != 1 || f.nulls != 0 {
		t.Fatalf("trunks %v, puts %d, clears %d", got, f.puts, f.nulls)
	}
	if f.port["description"] != "keep me" || f.port["vlan_mode"] != "native-untagged" {
		t.Fatalf("something else changed: %v", f.port)
	}
}

// The transport refuses a PUT that adds a VLAN, changes another property, or has
// no fresh read behind it.
func TestTrunkPUTIsRefusedUnlessItOnlyRemoves(t *testing.T) {
	f := newTrunkSwitch(t, 3000, 3901)
	s := f.session(t)
	ctx := context.Background()
	obj, err := s.WritablePort(ctx, "1/1/22")
	if err != nil {
		t.Fatal(err)
	}
	put := func(mod func(map[string]json.RawMessage)) error {
		body := map[string]json.RawMessage{}
		for k, v := range obj {
			body[k] = v
		}
		mod(body)
		pb, _ := json.Marshal(body)
		return s.writeCall(ctx, http.MethodPut, "system/interfaces/1%2F1%2F22", pb)
	}
	add := func(b map[string]json.RawMessage) {
		b["vlan_trunks"] = json.RawMessage(`["/rest/v10.17/system/vlans/3000","/rest/v10.17/system/vlans/3901","/rest/v10.17/system/vlans/3999"]`)
	}
	other := func(b map[string]json.RawMessage) {
		b["vlan_trunks"] = json.RawMessage(`["/rest/v10.17/system/vlans/3000"]`)
		b["description"] = json.RawMessage(`"changed"`)
	}
	missing := func(b map[string]json.RawMessage) {
		delete(b, "description")
		b["vlan_trunks"] = json.RawMessage(`[]`)
	}
	for name, mod := range map[string]func(map[string]json.RawMessage){"adds a VLAN": add, "changes another key": other, "drops a key": missing} {
		if err := put(mod); err == nil {
			t.Errorf("%s: the transport must refuse", name)
		}
	}
	if f.puts != 0 {
		t.Fatalf("a refused PUT reached the switch (%d)", f.puts)
	}
	// a port the scope denies
	if err := s.writeCall(ctx, http.MethodPut, "system/interfaces/1%2F1%2F24", []byte(`{}`)); err == nil {
		t.Error("an uplink must be refused")
	}
}

// A restore that only removes VLANs uses the gapless path; one that must add falls back.
func TestRestoreRemovingVLANsNeverClearsThePort(t *testing.T) {
	f := newTrunkSwitch(t, 3000, 3901, 3902)
	s := f.session(t)
	w := NewVLANWriter(s)
	saved := map[string]json.RawMessage{
		"vlan_mode": json.RawMessage(`"native-untagged"`), "vlan_tag": json.RawMessage(`{"1":"/rest/v10.17/system/vlans/1"}`),
		"vlan_trunks": json.RawMessage(`{"3000":"/rest/v10.17/system/vlans/3000"}`),
	}
	if err := w.RestorePortVLAN(context.Background(), "1/1/22", saved); err != nil {
		t.Fatal(err)
	}
	if got := trunksOf(f); !sameInts(got, []int{3000}) || f.nulls != 0 || f.puts != 1 {
		t.Fatalf("trunks %v, clears %d, puts %d", got, f.nulls, f.puts)
	}
}

// The VLAN writer's trunk-remove is that same single PUT, end to end through the
// writer contract (lab pair V4, 2026-12-08).
func TestWriterTrunkRemoveIsOnePUTAndTheOthersStay(t *testing.T) {
	f := newTrunkSwitch(t, 3000, 3901, 3902)
	w := NewVLANWriter(f.session(t))
	ctx := context.Background()
	cur, err := w.ReadPortVLAN(ctx, "1/1/22")
	if err != nil {
		t.Fatal(err)
	}
	if w.PlanPortVLAN(cur, "trunk-remove", 3901) {
		t.Fatal("a present member must not plan as a no-op")
	}
	if err := w.ApplyPortVLAN(ctx, "1/1/22", cur, "trunk-remove", 3901); err != nil {
		t.Fatal(err)
	}
	got, _ := w.ReadPortVLAN(ctx, "1/1/22")
	if !w.PortVLANApplied(got, "trunk-remove", 3901) || !sameInts(got.Tagged, []int{3000, 3902}) {
		t.Fatalf("read-back %v", got.Tagged)
	}
	if f.puts != 1 || f.nulls != 0 {
		t.Fatalf("puts %d, clears %d: the others must never leave the port", f.puts, f.nulls)
	}
	if !w.PlanPortVLAN(got, "trunk-remove", 3901) {
		t.Fatal("an absent member must plan as a no-op")
	}
}
