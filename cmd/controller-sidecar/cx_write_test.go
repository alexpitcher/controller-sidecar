package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

// writeSwitch is a TLS AOS-CX that keeps per-port admin, description and PoE
// state and accepts the documented PATCH shapes. ignoreWrites makes it ACK
// writes without applying them, to prove read-back verification.
type writeSwitch struct {
	srv          *httptest.Server
	mu           sync.Mutex
	cliShape     bool
	uc           map[string]map[string]any // real user_config semantics: merge, null resets
	admin        map[string]string
	desc         map[string]string
	poeOff       map[string]bool
	log          []string
	ignoreWrites bool
	// failGetsAfterPatch makes that many GETs return 500 after the first PATCH
	failGetsAfterPatch int
	// ignoreFromPatch>0 acknowledges but ignores every PATCH from that number on
	ignoreFromPatch int
	patchCount      int

	// VLANs and Port resources (owner-approved scope)
	vlans map[int]string
	ports map[string]map[string]any
}

func newWriteSwitch(t *testing.T) *writeSwitch {
	t.Helper()
	w := &writeSwitch{cliShape: true, admin: map[string]string{}, desc: map[string]string{}, poeOff: map[string]bool{}, vlans: map[int]string{}, ports: map[string]map[string]any{}}
	w.srv = httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.log = append(w.log, r.Method+" "+r.URL.EscapedPath())
		base := "/rest/v10.18/"
		switch {
		case r.Method == "POST" && r.URL.Path == base+"login":
			http.SetCookie(rw, &http.Cookie{Name: "id", Value: "abc", Path: "/"})
			rw.Header().Set("X-Csrf-Token", "tok")
			return
		case r.Method == "POST" && r.URL.Path == base+"logout":
			return
		}
		if c, err := r.Cookie("id"); err != nil || c.Value != "abc" || r.Header.Get("x-csrf-token") != "tok" {
			http.Error(rw, "", 401)
			return
		}
		// VLAN and Port resources
		if p := strings.TrimPrefix(r.URL.EscapedPath(), base); strings.HasPrefix(p, "system/vlans") || p == "system/interfaces" {
			w.serveVLANOrPort(rw, r, strings.TrimPrefix(p, "system/"))
			return
		}
		rest := strings.TrimPrefix(r.URL.EscapedPath(), base+"system/interfaces/")
		poe := strings.HasSuffix(rest, "/poe_interface")
		port := strings.ReplaceAll(strings.TrimSuffix(rest, "/poe_interface"), "%2F", "/")
		switch r.Method {
		case "GET":
			if w.patchCount >= 1 && w.failGetsAfterPatch > 0 {
				w.failGetsAfterPatch--
				http.Error(rw, "", 500)
				return
			}
			if poe {
				json.NewEncoder(rw).Encode(map[string]any{"config": map[string]any{"admin_disable": w.poeOff[port]}})
				return
			}
			a := w.admin[port]
			if a == "" {
				a = "up"
			}
			out := map[string]any{"admin": a, "description": w.desc[port], "link_state": "up",
				"hw_intf_info": map[string]any{"speeds": "100,1000,2500,5000", "forced_speeds": []string{"100-full"}}}
			if m := w.uc[port]; m != nil {
				out["user_config"] = m
			}
			if w.admin[port] == "" && w.cliShape { // CLI "no shutdown": admin null, no user_config
				out["admin"] = nil
			}
			for k, v := range w.ports[port] { // VLAN properties live on the same resource
				out[k] = v
			}
			json.NewEncoder(rw).Encode(out)
		case "PATCH":
			b, _ := io.ReadAll(r.Body)
			var v struct {
				Admin       *string `json:"admin"`
				Description *string `json:"description"`
				UserConfig  *struct {
					Admin *string `json:"admin"`
				} `json:"user_config"`
				Config *struct {
					AdminDisable *bool `json:"admin_disable"`
				} `json:"config"`
			}
			json.Unmarshal(b, &v)
			var vb map[string]any
			json.Unmarshal(b, &vb)
			if raw, only := vb["user_config"]; only && len(vb) == 1 {
				if w.uc == nil {
					w.uc = map[string]map[string]any{}
				}
				if m, ok := raw.(map[string]any); ok {
					if w.uc[port] == nil {
						w.uc[port] = map[string]any{}
					}
					for k, x := range m {
						w.uc[port][k] = x
					}
				} else {
					delete(w.uc, port) // null: back to switch defaults
				}
				w.patchCount++
				rw.WriteHeader(204)
				return
			}
			_, hasMode := vb["vlan_mode"]
			_, hasTag := vb["vlan_tag"]
			_, hasTrunks := vb["vlan_trunks"]
			if hasMode || hasTag || hasTrunks {
				if w.ports[port] == nil {
					w.ports[port] = map[string]any{}
				}
				for k, x := range vb {
					// real FL.10.18 semantics (lab tester 2026-12-07): vlan_trunks is a
					// MERGE: null clears, {} and [] change nothing, a map adds its ids.
					if k == "vlan_trunks" {
						if x == nil {
							delete(w.ports[port], k)
							continue
						}
						if l, ok := x.([]any); ok { // a list of references: merge by id (tail of the reference)
							nm := map[string]any{}
							for _, ref := range l {
								if rs, ok := ref.(string); ok {
									nm[rs[strings.LastIndex(rs, "/")+1:]] = ref
								}
							}
							x = nm
						}
						if nm, ok := x.(map[string]any); ok {
							cur, _ := w.ports[port][k].(map[string]any)
							if cur == nil {
								cur = map[string]any{}
							}
							for id, ref := range nm {
								cur[id] = ref
							}
							if len(cur) > 0 {
								w.ports[port][k] = cur
							}
						}
						continue
					}
					w.ports[port][k] = x
				}
				rw.WriteHeader(204)
				return
			}
			w.patchCount++
			if !w.ignoreWrites && !(w.ignoreFromPatch > 0 && w.patchCount >= w.ignoreFromPatch) {
				if v.Admin != nil {
					w.admin[port] = *v.Admin
				}
				if v.Description != nil {
					w.desc[port] = *v.Description
				}
				if v.Config != nil && v.Config.AdminDisable != nil {
					w.poeOff[port] = *v.Config.AdminDisable
				}
			}
			rw.WriteHeader(204)
		default:
			http.Error(rw, "", 405)
		}
	}))
	t.Cleanup(w.srv.Close)
	return w
}

func (w *writeSwitch) patches() (n int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, l := range w.log {
		if strings.HasPrefix(l, "PATCH") {
			n++
		}
	}
	return
}

func (w *writeSwitch) session(t *testing.T, allow bool) *aoscx.Session {
	pool := x509.NewCertPool()
	pool.AddCert(w.srv.Certificate())
	s, err := aoscx.NewSession(aoscx.Options{BaseURL: w.srv.URL, Version: "v10.18", Username: "monitor", Password: "pw-123456", RootCAs: pool, AllowWrites: allow})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestWriterAppliesVerifiesAndAudits(t *testing.T) {
	sw := newWriteSwitch(t)
	audit := filepath.Join(t.TempDir(), "audit.jsonl")
	w := &writeguard.Writer{S: sw.session(t, true), Policy: writeguard.DefaultPolicy(), Audit: audit}
	ctx := context.Background()

	for _, o := range []writeguard.Op{
		{Port: "1/1/5", Kind: writeguard.KindAdmin, Value: "down"},
		{Port: "1/1/5", Kind: writeguard.KindDescription, Value: "lab test"},
		{Port: "1/1/6", Kind: writeguard.KindPoE, Value: "off"},
	} {
		r := w.Do(ctx, o, false)
		if r.Err != nil || !r.Applied || !r.Verified {
			t.Fatalf("%s: %+v", o, r)
		}
	}
	if sw.admin["1/1/5"] != "down" || sw.desc["1/1/5"] != "lab test" || !sw.poeOff["1/1/6"] {
		t.Fatalf("switch state not changed: %+v %+v %+v", sw.admin, sw.desc, sw.poeOff)
	}
	// revert restores the previous value and verifies it
	r := w.Do(ctx, writeguard.Op{Port: "1/1/5", Kind: writeguard.KindAdmin, Value: "up"}, false)
	back := w.Revert(ctx, r)
	if back.Err != nil || sw.admin["1/1/5"] != "down" {
		// Revert of "up" restores Before ("down")
		t.Fatalf("revert: %+v state=%v", back, sw.admin["1/1/5"])
	}
	b, _ := os.ReadFile(audit)
	if !strings.Contains(string(b), `"verified":true`) || strings.Contains(string(b), "pw-123456") || strings.Contains(string(b), "127.0.0.1") {
		t.Errorf("audit log wrong or leaking:\n%s", b)
	}
	if st, _ := os.Stat(audit); st.Mode().Perm() != 0o600 {
		t.Errorf("audit mode %v", st.Mode().Perm())
	}
}

func TestWriterDryRunSendsNoWrite(t *testing.T) {
	sw := newWriteSwitch(t)
	w := &writeguard.Writer{S: sw.session(t, true), Policy: writeguard.DefaultPolicy(), Audit: filepath.Join(t.TempDir(), "a.jsonl")}
	r := w.Do(context.Background(), writeguard.Op{Port: "1/1/5", Kind: writeguard.KindAdmin, Value: "down"}, true)
	if r.Err != nil || !r.DryRun || r.Applied || sw.patches() != 0 {
		t.Fatalf("%+v patches=%d", r, sw.patches())
	}
}

func TestWriterDetectsAnIgnoredWriteAndReverts(t *testing.T) {
	sw := newWriteSwitch(t)
	sw.ignoreWrites = true // the switch says 204 but changes nothing
	w := &writeguard.Writer{S: sw.session(t, true), Policy: writeguard.DefaultPolicy(), Audit: filepath.Join(t.TempDir(), "a.jsonl")}
	r := w.Do(context.Background(), writeguard.Op{Port: "1/1/5", Kind: writeguard.KindAdmin, Value: "down"}, false)
	if r.Err == nil || !strings.Contains(r.Err.Error(), "verification failed") || r.Verified || !r.Reverted {
		t.Fatalf("a write that did not take must fail verification and attempt a revert: %+v", r)
	}
}

// The policy and the transport both refuse the uplink, LAG members, 1/1/1 by
// default, unknown kinds and bad values: zero PATCHes reach the switch.
func TestWritesToProtectedPortsNeverReachTheSwitch(t *testing.T) {
	sw := newWriteSwitch(t)
	w := &writeguard.Writer{S: sw.session(t, true), Policy: writeguard.DefaultPolicy().WithPort("1/1/25"), Audit: filepath.Join(t.TempDir(), "a.jsonl")} // even if an operator tries to allow it
	for _, o := range []writeguard.Op{
		{Port: "1/1/25", Kind: writeguard.KindAdmin, Value: "down"},
		{Port: "1/1/27", Kind: writeguard.KindPoE, Value: "off"},
		{Port: "1/1/28", Kind: writeguard.KindDescription, Value: "x"},
		{Port: "1/1/1", Kind: writeguard.KindAdmin, Value: "down"}, // not in the default set
		{Port: "1/1/5", Kind: "vlan", Value: "10"},
		{Port: "1/1/5", Kind: writeguard.KindAdmin, Value: "sideways"},
		{Port: "1/1/5", Kind: writeguard.KindDescription, Value: strings.Repeat("x", 65)},
		{Port: "2/1/1", Kind: writeguard.KindAdmin, Value: "down"},
	} {
		r := w.Do(context.Background(), o, false)
		if r.Err == nil || r.Applied {
			t.Errorf("%s must be refused: %+v", o, r)
		}
	}
	if sw.patches() != 0 {
		t.Fatalf("%d PATCH(es) reached the switch", sw.patches())
	}
	// an operator may explicitly allow the AP port, but not the uplink
	w2 := &writeguard.Writer{S: sw.session(t, true), Policy: writeguard.DefaultPolicy().WithPort("1/1/1"), Audit: filepath.Join(t.TempDir(), "a.jsonl")}
	if r := w2.Do(context.Background(), writeguard.Op{Port: "1/1/1", Kind: writeguard.KindDescription, Value: "ap"}, false); r.Err != nil || !r.Verified {
		t.Fatalf("explicitly allowed 1/1/1: %+v", r)
	}
}

// A session without AllowWrites cannot send PATCH at all, and with it the
// transport still blocks every shape outside the allowlist.
func TestTransportBlocksUnallowlistedWrites(t *testing.T) {
	sw := newWriteSwitch(t)
	ro := sw.session(t, false)
	if err := ro.Patch(context.Background(), "system/interfaces/1%2F1%2F5", []byte(`{"admin":"down"}`)); err == nil {
		t.Fatal("a read-only session must refuse PATCH")
	}
	rw := sw.session(t, true)
	for _, c := range []struct{ path, body string }{
		{"system/interfaces/1%2F1%2F25", `{"admin":"down"}`},
		{"system/interfaces/1%2F1%2F5", `{"admin":"down","description":"x"}`},
		{"system/interfaces/1%2F1%2F5", `{"admin":"reboot"}`},
		{"system/interfaces/1%2F1%2F5", `{"admin":"up","user_config":{"admin":"down"}}`},
		{"system/interfaces/1%2F1%2F5", `{"admin":"up","user_config":{"admin":"up","x":1}}`},
		{"system/interfaces/1%2F1%2F5/poe_interface", `{"config":{"priority":"low"}}`},
		{"system/vrfs/mgmt", `{"x":1}`},
		{"system/interfaces/1%2F1%2F5?x=1", `{"admin":"down"}`},
		{"fullconfigs/running-config", `{}`},
	} {
		if err := rw.Patch(context.Background(), c.path, []byte(c.body)); err == nil {
			t.Errorf("PATCH %s %s must be blocked", c.path, c.body)
		}
	}
	if sw.patches() != 0 {
		t.Fatalf("%d blocked PATCH(es) reached the switch", sw.patches())
	}
}

func TestCXWriteCommandRefusalsAndDryRun(t *testing.T) {
	if err := cxWriteMain([]string{"-config", "x", "-port", "1/1/5", "-set", "admin=down"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "ack-write-access") {
		t.Fatalf("needs the write ack: %v", err)
	}
	// refused before any network contact, with no config reachable
	for _, set := range []string{"admin=down", "vlan=10"} {
		port := "1/1/25"
		if set == "vlan=10" {
			port = "1/1/5"
		}
		cfg := &config.Config{}
		var out bytes.Buffer
		err := runCXWrite(context.Background(), cfg, cxWriteOpts{Port: port, Set: set}, &out)
		if err == nil {
			t.Errorf("%s on %s must be refused", set, port)
		}
	}
	sw := newWriteSwitch(t)
	cfg := writeCfg(t, sw)
	var out bytes.Buffer
	err := runCXWrite(context.Background(), cfg, cxWriteOpts{Port: "1/1/5", Set: "admin=down", AuditLog: filepath.Join(t.TempDir(), "a.jsonl")}, &out)
	if err != nil || !strings.Contains(out.String(), "DRY RUN") || sw.patches() != 0 {
		t.Fatalf("%v\n%s", err, out.String())
	}
	out.Reset()
	err = runCXWrite(context.Background(), cfg, cxWriteOpts{Port: "1/1/5", Set: "description=hello", Apply: true, RevertAfter: 50 * time.Millisecond, AuditLog: filepath.Join(t.TempDir(), "a.jsonl")}, &out)
	if err != nil || !strings.Contains(out.String(), "APPLIED and verified") || !strings.Contains(out.String(), "restored description") || sw.desc["1/1/5"] != "" {
		t.Fatalf("%v\n%s desc=%q", err, out.String(), sw.desc["1/1/5"])
	}
}

func writeCfg(t *testing.T, sw *writeSwitch) *config.Config {
	t.Helper()
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: sw.srv.Certificate().Raw}), 0o600)
	pw := filepath.Join(dir, "pw")
	os.WriteFile(pw, []byte("pw-123456\n"), 0o600)
	b, _ := os.ReadFile("../../config.lab.example.yaml")
	c := string(b)
	c = strings.Replace(c, "http://192.0.2.10:8080/inform", "http://192.0.2.10:8080/inform", 1)
	c = strings.Replace(c, "enabled: false\n    base_url: \"https://cx-test.example.invalid\"", "enabled: true\n    base_url: \""+sw.srv.URL+"\"", 1)
	c = strings.Replace(c, "REPLACE_WITH_READ_ONLY_USER", "monitor", 1)
	c = strings.Replace(c, "file:/run/secrets/aoscx-password", "file:"+pw, 1)
	c = strings.Replace(c, "/run/secrets/aoscx-ca.pem", ca, 1)
	p := filepath.Join(dir, "lab.yaml")
	os.WriteFile(p, []byte(c), 0o600)
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// Review finding (an external review): a revert that is only ACKed must not be reported
// as reverted; recovery needs a read-back that shows the previous value.
func TestRevertIsReportedOnlyAfterReadBackShowsThePreviousValue(t *testing.T) {
	sw := newWriteSwitch(t)
	sw.failGetsAfterPatch = 1 // the verification read fails after the PATCH applied
	sw.ignoreFromPatch = 2    // the revert is ACKed but not applied
	w := &writeguard.Writer{S: sw.session(t, true), Policy: writeguard.DefaultPolicy(), Audit: filepath.Join(t.TempDir(), "a.jsonl")}
	r := w.Do(context.Background(), writeguard.Op{Port: "1/1/5", Kind: writeguard.KindAdmin, Value: "down"}, false)
	if r.Err == nil || !r.RevertAttempted || r.Reverted || !strings.Contains(r.Err.Error(), "read-back does not show") {
		t.Fatalf("an ACKed-but-ignored revert must NOT be reported as reverted: %+v", r)
	}
	if sw.admin["1/1/5"] != "down" {
		t.Fatal("the fake switch should still show the unreverted change")
	}
	// and a revert that does take effect is verified
	sw2 := newWriteSwitch(t)
	sw2.failGetsAfterPatch = 1
	w2 := &writeguard.Writer{S: sw2.session(t, true), Policy: writeguard.DefaultPolicy(), Audit: filepath.Join(t.TempDir(), "a.jsonl")}
	r2 := w2.Do(context.Background(), writeguard.Op{Port: "1/1/5", Kind: writeguard.KindAdmin, Value: "down"}, false)
	if !r2.Reverted || sw2.admin["1/1/5"] != "up" {
		t.Fatalf("a revert that took effect is verified: %+v state=%q", r2, sw2.admin["1/1/5"])
	}
}

func TestCXWriteWithoutAnUsableAuditTrailWritesNothing(t *testing.T) {
	for name, audit := range map[string]string{
		"none":    "",
		"missing": filepath.Join(t.TempDir(), "no", "dir", "a.jsonl"),
	} {
		sw := newWriteSwitch(t)
		w := &writeguard.Writer{S: sw.session(t, true), Policy: writeguard.DefaultPolicy(), Audit: audit}
		r := w.Do(context.Background(), writeguard.Op{Port: "1/1/5", Kind: writeguard.KindAdmin, Value: "down"}, false)
		if r.Err == nil || r.Applied || sw.patches() != 0 {
			t.Errorf("%s: must refuse with zero PATCHes: %+v patches=%d", name, r, sw.patches())
		}
	}
}

// -revert-after records a pending revert; -recover restores it after a process
// death.
func TestPendingRevertIsRecoverable(t *testing.T) {
	sw := newWriteSwitch(t)
	sw.desc["1/1/5"] = "keep me"
	cfg := writeCfg(t, sw)
	audit := filepath.Join(t.TempDir(), "a.jsonl")
	// simulate a process that applied a change and died: change applied, pending recorded
	w := &writeguard.Writer{S: sw.session(t, true), Policy: writeguard.DefaultPolicy(), Audit: audit}
	if r := w.Do(context.Background(), writeguard.Op{Port: "1/1/5", Kind: writeguard.KindDescription, Value: "temp"}, false); r.Err != nil {
		t.Fatal(r.Err)
	}
	if err := writePending(audit, []pendingEntry{{Port: "1/1/5", Kind: "description", Before: "keep me"}}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runCXWrite(context.Background(), cfg, cxWriteOpts{Recover: true, AuditLog: audit}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if sw.desc["1/1/5"] != "keep me" || len(readPending(audit)) != 0 {
		t.Fatalf("not recovered: %q pending=%v\n%s", sw.desc["1/1/5"], readPending(audit), out.String())
	}
}

// ---- VLANs and port membership (owner-approved scope, 2026-12-06) ----

// vlanSwitch extends the write switch with VLANs and Port resources.
func TestVLANTransportAllowsOnlyTheReservedRangeAndPrefix(t *testing.T) {
	sw := newWriteSwitch(t)
	s := sw.session(t, true)
	ctx := context.Background()
	for name, body := range map[string]string{
		"production vlan id": `{"id":10,"name":"hpen-x"}`,
		"low edge":           `{"id":3899,"name":"hpen-x"}`,
		"high edge":          `{"id":4000,"name":"hpen-x"}`,
		"wrong prefix":       `{"id":3901,"name":"lab-x"}`,
		"unknown field":      `{"id":3901,"name":"hpen-x","voice":true}`,
		"bad admin":          `{"id":3901,"name":"hpen-x","admin":"maybe"}`,
		"no name":            `{"id":3901}`,
	} {
		if err := s.Post(ctx, "system/vlans", []byte(body)); err == nil {
			t.Errorf("%s must be refused: %s", name, body)
		}
	}
	for _, id := range []string{"10", "1", "3899", "4000", "abc", "3901/macs"} {
		if err := s.Delete(ctx, "system/vlans/"+id); err == nil {
			t.Errorf("DELETE vlans/%s must be refused", id)
		}
	}
	for _, c := range []struct{ port, body string }{
		{"1%2F1%2F25", `{"vlan_mode":"access"}`}, {"1%2F1%2F28", `{"vlan_mode":"access"}`},
		{"1%2F1%2F5", `{"vlan_mode":"hybrid"}`}, {"1%2F1%2F5", `{"vlan_mode":"access","routing":true}`},
		{"lag2", `{"vlan_mode":"access"}`},
	} {
		if err := s.Patch(ctx, "system/interfaces/"+c.port, []byte(c.body)); err == nil {
			t.Errorf("PATCH interfaces/%s %s must be refused", c.port, c.body)
		}
	}
	if n := sw.vlanWrites(); n != 0 {
		t.Fatalf("%d refused VLAN or port write(s) reached the switch", n)
	}
}

func TestVLANCreateTagRevertDeleteOnAnAllowedPort(t *testing.T) {
	sw := newWriteSwitch(t)
	audit := filepath.Join(t.TempDir(), "a.jsonl")
	w := &writeguard.Writer{S: sw.session(t, true), Policy: writeguard.DefaultPolicy(), Audit: audit}
	ctx := context.Background()

	if r := w.DoVLAN(ctx, writeguard.VLANOp{Action: "create", ID: 3901, Name: "hpen-test"}, true); r.Err != nil || r.Applied || len(sw.vlans) != 0 {
		t.Fatalf("dry run writes nothing: %+v", r)
	}
	if r := w.DoVLAN(ctx, writeguard.VLANOp{Action: "create", ID: 3901, Name: "hpen-test"}, false); r.Err != nil || !r.Verified {
		t.Fatalf("%+v", r)
	}
	if sw.vlans[3901] != "hpen-test" {
		t.Fatalf("vlans: %v", sw.vlans)
	}
	// the port starts as access in VLAN 10 (map form, as the switch reports it)
	sw.ports["1/1/5"] = map[string]any{"vlan_mode": "access", "vlan_tag": map[string]any{"10": "/rest/v10.18/system/vlans/10"}}
	pr := w.DoPortVLAN(ctx, writeguard.PortVLANOp{Port: "1/1/5", Mode: "access", VLAN: 3901}, false)
	if pr.Err != nil || !pr.Verified {
		t.Fatalf("%+v", pr)
	}
	if got := sw.portTag("1/1/5"); got != 3901 {
		t.Fatalf("port tag = %d", got)
	}
	// deleting a VLAN a port still uses is refused
	if r := w.DoVLAN(ctx, writeguard.VLANOp{Action: "delete", ID: 3901}, false); r.Err == nil || !strings.Contains(r.Err.Error(), "still uses VLAN") {
		t.Fatalf("a VLAN in use must not be deleted: %+v", r)
	}
	// revert restores the exact previous VLAN
	rv := w.RevertPortVLAN(ctx, pr)
	if rv.Err != nil || !rv.Reverted || sw.portTag("1/1/5") != 10 {
		t.Fatalf("%+v tag=%d", rv, sw.portTag("1/1/5"))
	}
	if r := w.DoVLAN(ctx, writeguard.VLANOp{Action: "delete", ID: 3901}, false); r.Err != nil || !r.Verified {
		t.Fatalf("%+v", r)
	}
	if len(sw.vlans) != 0 {
		t.Fatalf("the VLAN must be gone: %v", sw.vlans)
	}
	b, _ := os.ReadFile(audit)
	if !strings.Contains(string(b), `"target":"cx-vlan"`) || !strings.Contains(string(b), `"target":"cx-port-vlan"`) || !strings.Contains(string(b), `"phase":"intent"`) {
		t.Errorf("audit:\n%s", b)
	}
}

func TestPortVLANTrunkAddKeepsTheNativeVLAN(t *testing.T) {
	sw := newWriteSwitch(t)
	w := &writeguard.Writer{S: sw.session(t, true), Policy: writeguard.DefaultPolicy(), Audit: filepath.Join(t.TempDir(), "a.jsonl")}
	ctx := context.Background()
	w.DoVLAN(ctx, writeguard.VLANOp{Action: "create", ID: 3902, Name: "hpen-trunk"}, false)
	sw.ports["1/1/6"] = map[string]any{"vlan_mode": "native-untagged", "vlan_tag": map[string]any{"20": "x"}, "vlan_trunks": []any{"/rest/v10.18/system/vlans/30"}}
	r := w.DoPortVLAN(ctx, writeguard.PortVLANOp{Port: "1/1/6", Mode: "trunk-add", VLAN: 3902}, false)
	if r.Err != nil || !r.Verified {
		t.Fatalf("%+v", r)
	}
	if sw.portTag("1/1/6") != 20 {
		t.Fatalf("the native VLAN must stay: %d", sw.portTag("1/1/6"))
	}
	got := sw.portTrunks("1/1/6")
	if len(got) != 2 {
		t.Fatalf("trunks: %v (the existing 30 stays, 3902 is added; list form is kept)", got)
	}
	if rv := w.RevertPortVLAN(ctx, r); rv.Err != nil || !rv.Reverted || len(sw.portTrunks("1/1/6")) != 1 {
		t.Fatalf("%+v %v", rv, sw.portTrunks("1/1/6"))
	}
}

func TestVLANPolicyRefusalsSendNothing(t *testing.T) {
	sw := newWriteSwitch(t)
	w := &writeguard.Writer{S: sw.session(t, true), Policy: writeguard.DefaultPolicy(), Audit: filepath.Join(t.TempDir(), "a.jsonl")}
	ctx := context.Background()
	for _, o := range []writeguard.VLANOp{
		{Action: "create", ID: 10, Name: "hpen-x"}, {Action: "create", ID: 3901, Name: "prod"}, {Action: "delete", ID: 10}, {Action: "rename", ID: 3901},
	} {
		if r := w.DoVLAN(ctx, o, false); r.Err == nil || r.Applied {
			t.Errorf("%v must be refused: %+v", o, r)
		}
	}
	// a production VLAN on a port, the uplink, the AP port, an unknown VLAN
	w.DoVLAN(ctx, writeguard.VLANOp{Action: "create", ID: 3903, Name: "hpen-ok"}, false)
	sw.ports["1/1/5"] = map[string]any{"vlan_mode": "access", "vlan_tag": map[string]any{"10": "x"}}
	for _, o := range []writeguard.PortVLANOp{
		{Port: "1/1/5", Mode: "access", VLAN: 10}, {Port: "1/1/25", Mode: "access", VLAN: 3903}, {Port: "1/1/27", Mode: "trunk-add", VLAN: 3903},
		{Port: "1/1/1", Mode: "access", VLAN: 3903}, {Port: "1/1/5", Mode: "access", VLAN: 3999}, {Port: "1/1/5", Mode: "bridge", VLAN: 3903},
	} {
		if r := w.DoPortVLAN(ctx, o, false); r.Err == nil || r.Applied {
			t.Errorf("%v must be refused: %+v", o, r)
		}
	}
	if sw.portTag("1/1/5") != 10 {
		t.Fatal("the port must be untouched")
	}
}

func (w *writeSwitch) serveVLANOrPort(rw http.ResponseWriter, r *http.Request, p string) {
	switch {
	case p == "vlans" && r.Method == "GET":
		out := map[string]any{"1": map[string]any{}}
		for id := range w.vlans {
			out[strconv.Itoa(id)] = map[string]any{}
		}
		json.NewEncoder(rw).Encode(out)
	case p == "vlans" && r.Method == "POST":
		var v struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &v)
		w.vlans[v.ID] = v.Name
		rw.WriteHeader(201)
	case strings.HasPrefix(p, "vlans/") && r.Method == "GET":
		id, _ := strconv.Atoi(strings.TrimPrefix(p, "vlans/"))
		if name, ok := w.vlans[id]; ok {
			json.NewEncoder(rw).Encode(map[string]any{"id": id, "name": name})
		} else {
			http.NotFound(rw, r)
		}
	case strings.HasPrefix(p, "vlans/") && r.Method == "DELETE":
		id, _ := strconv.Atoi(strings.TrimPrefix(p, "vlans/"))
		delete(w.vlans, id)
		rw.WriteHeader(204)
	case p == "interfaces" && r.Method == "GET":
		out := map[string]any{}
		for n, m := range w.ports {
			e := map[string]any{"name": n}
			for k, v := range m {
				e[k] = v
			}
			out[n] = e
		}
		json.NewEncoder(rw).Encode(out)
	default:
		http.Error(rw, "", 405)
	}
}

// vlanWrites counts POST, DELETE and PATCH requests that touched VLANs or Ports.
func (w *writeSwitch) vlanWrites() (n int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, l := range w.log {
		if (strings.HasPrefix(l, "POST ") && strings.Contains(l, "system/vlans")) || strings.HasPrefix(l, "DELETE ") || (strings.HasPrefix(l, "PATCH ") && strings.Contains(l, "system/interfaces")) {
			n++
		}
	}
	return
}

func (w *writeSwitch) portTag(port string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	raw, _ := json.Marshal(w.ports[port]["vlan_tag"])
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		for k := range m {
			if v, err := strconv.Atoi(k); err == nil {
				return v
			}
		}
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		v, _ := strconv.Atoi(s[strings.LastIndex(s, "/")+1:])
		return v
	}
	return 0
}

func (w *writeSwitch) portTrunks(port string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	switch t := w.ports[port]["vlan_trunks"].(type) {
	case []any:
		for _, x := range t {
			out = append(out, fmt.Sprint(x))
		}
	case map[string]any:
		for k := range t {
			out = append(out, k)
		}
	}
	return out
}

func TestCXWriteVLANCommandEndToEndWithRevertAfterAndRecover(t *testing.T) {
	sw := newWriteSwitch(t)
	cfg := writeCfg(t, sw)
	audit := filepath.Join(t.TempDir(), "a.jsonl")
	run := func(set, port string, apply bool, revert time.Duration) (string, error) {
		var out bytes.Buffer
		err := runCXWrite(context.Background(), cfg, cxWriteOpts{Port: port, Set: set, Apply: apply, RevertAfter: revert, AuditLog: audit}, &out)
		return out.String(), err
	}
	if out, err := run("vlan-create=3905:hpen-e2e", "", false, 0); err != nil || !strings.Contains(out, "DRY RUN") || len(sw.vlans) != 0 {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := run("vlan-create=3905:hpen-e2e", "", true, 0); err != nil || sw.vlans[3905] != "hpen-e2e" {
		t.Fatalf("%v\n%s", err, out)
	}
	sw.ports["1/1/7"] = map[string]any{"vlan_mode": "access", "vlan_tag": map[string]any{"20": "/rest/v10.18/system/vlans/20"}}
	out, err := run("vlan-access=3905", "1/1/7", true, 50*time.Millisecond)
	if err != nil || !strings.Contains(out, "restored port 1/1/7 exactly") || sw.portTag("1/1/7") != 20 {
		t.Fatalf("%v tag=%d\n%s", err, sw.portTag("1/1/7"), out)
	}
	if len(readPending(audit)) != 0 {
		t.Fatalf("pending must be cleared after a verified revert: %v", readPending(audit))
	}
	// a process that died while the VLAN was on the port: -recover puts it back
	w := &writeguard.Writer{S: sw.session(t, true), Policy: writeguard.DefaultPolicy(), Audit: audit}
	pr := w.DoPortVLAN(context.Background(), writeguard.PortVLANOp{Port: "1/1/7", Mode: "access", VLAN: 3905}, false)
	if pr.Err != nil || sw.portTag("1/1/7") != 3905 {
		t.Fatalf("%+v", pr)
	}
	writePending(audit, []pendingEntry{{Port: "1/1/7", Kind: "port-vlan", Mode: "access", VLAN: 3905, BeforeVLAN: pr.Before()}})
	var rec bytes.Buffer
	if err := runCXWrite(context.Background(), cfg, cxWriteOpts{Recover: true, AuditLog: audit}, &rec); err != nil || sw.portTag("1/1/7") != 20 {
		t.Fatalf("%v tag=%d\n%s", err, sw.portTag("1/1/7"), rec.String())
	}
	if out, err := run("vlan-delete=3905", "", true, 0); err != nil || len(sw.vlans) != 0 {
		t.Fatalf("%v\n%s", err, out)
	}
	// refusals before any network contact
	for _, c := range []struct{ set, port string }{
		{"vlan-create=10:hpen-x", ""}, {"vlan-create=3905:prod", ""}, {"vlan-access=10", "1/1/7"}, {"vlan-access=3905", "1/1/25"}, {"vlan-access=3905", ""}, {"vlan-delete=10", ""},
	} {
		if _, err := run(c.set, c.port, true, 0); err == nil {
			t.Errorf("%s on %q must be refused", c.set, c.port)
		}
	}
}

// Real firmware (observed 2026-12-06): an access port with no explicit mode
// reports vlan_mode null (and a spare port vlan_tag null). The revert must
// write those nulls back and the VLAN-in-use check must read the LAG object.
func TestRevertRestoresAnImplicitNullVLANMode(t *testing.T) {
	sw := newWriteSwitch(t)
	audit := filepath.Join(t.TempDir(), "a.jsonl")
	w := &writeguard.Writer{S: sw.session(t, true), Policy: writeguard.DefaultPolicy(), Audit: audit}
	ctx := context.Background()
	if r := w.DoVLAN(ctx, writeguard.VLANOp{Action: "create", ID: 3901, Name: "hpen-test"}, false); r.Err != nil {
		t.Fatalf("%+v", r)
	}
	sw.ports["1/1/20"] = map[string]any{"vlan_mode": nil, "vlan_tag": nil}
	pr := w.DoPortVLAN(ctx, writeguard.PortVLANOp{Port: "1/1/20", Mode: "access", VLAN: 3901}, false)
	if pr.Err != nil || !pr.Verified {
		t.Fatalf("%+v", pr)
	}
	rv := w.RevertPortVLAN(ctx, pr)
	if rv.Err != nil || !rv.Reverted {
		t.Fatalf("revert of a null mode must work: %+v", rv)
	}
	if sw.ports["1/1/20"]["vlan_mode"] != nil || sw.ports["1/1/20"]["vlan_tag"] != nil {
		t.Fatalf("not restored to null: %v", sw.ports["1/1/20"])
	}
}

// Real firmware: vlan_trunks PATCH is a merge, only null clears it. A trunk-add
// on a port with no trunks, and on a port that already has one, must both revert
// to exactly the saved set.
func TestTrunkAddRevertClearsWithNullOnMergeSemantics(t *testing.T) {
	for name, before := range map[string]map[string]any{
		"empty":    {"vlan_mode": "native-untagged", "vlan_tag": map[string]any{"1": "/rest/v10.18/system/vlans/1"}},
		"existing": {"vlan_mode": "native-untagged", "vlan_tag": map[string]any{"1": "/rest/v10.18/system/vlans/1"}, "vlan_trunks": map[string]any{"61": "/rest/v10.18/system/vlans/61"}},
	} {
		sw := newWriteSwitch(t)
		w := &writeguard.Writer{S: sw.session(t, true), Policy: writeguard.DefaultPolicy(), Audit: filepath.Join(t.TempDir(), "a.jsonl")}
		ctx := context.Background()
		if r := w.DoVLAN(ctx, writeguard.VLANOp{Action: "create", ID: 3901, Name: "hpen-test"}, false); r.Err != nil {
			t.Fatalf("%s: %+v", name, r)
		}
		sw.ports["1/1/7"] = map[string]any{}
		for k, v := range before {
			if m, ok := v.(map[string]any); ok { // the fake mutates in place: give it a copy
				c := map[string]any{}
				for a, b := range m {
					c[a] = b
				}
				v = c
			}
			sw.ports["1/1/7"][k] = v
		}
		pr := w.DoPortVLAN(ctx, writeguard.PortVLANOp{Port: "1/1/7", Mode: "trunk-add", VLAN: 3901}, false)
		if pr.Err != nil || !pr.Verified {
			t.Fatalf("%s: %+v", name, pr)
		}
		rv := w.RevertPortVLAN(ctx, pr)
		if rv.Err != nil || !rv.Reverted {
			t.Fatalf("%s revert: %+v", name, rv)
		}
		got, _ := sw.ports["1/1/7"]["vlan_trunks"].(map[string]any)
		want, _ := before["vlan_trunks"].(map[string]any)
		if len(got) != len(want) {
			t.Fatalf("%s: trunks after revert %v, want %v", name, got, want)
		}
		for id := range want {
			if _, ok := got[id]; !ok {
				t.Fatalf("%s: lost %s: %v", name, id, got)
			}
		}
	}
}

func TestDoLinkForcesVerifiesAndRevertsExactly(t *testing.T) {
	sw := newWriteSwitch(t)
	sw.uc = map[string]map[string]any{"1/1/5": {"admin": "up", "eee": false}}
	w := &writeguard.Writer{S: sw.session(t, true), Policy: writeguard.DefaultPolicy(), Audit: filepath.Join(t.TempDir(), "a.jsonl")}
	ctx := context.Background()
	r := w.DoLink(ctx, writeguard.LinkOp{Port: "1/1/5", Speed: "100", Duplex: "full"}, false)
	if r.Err != nil || !r.Verified {
		t.Fatalf("%+v", r)
	}
	got := sw.uc["1/1/5"]
	if got["autoneg"] != "off" || got["speeds"] != "100" || got["duplex"] != "full" || got["admin"] != "up" {
		t.Fatalf("user_config = %v (siblings must be kept)", got)
	}
	back := w.RevertLink(ctx, r)
	if back.Err != nil || !back.Reverted {
		t.Fatalf("%+v", back)
	}
	got = sw.uc["1/1/5"]
	if _, has := got["autoneg"]; has || got["admin"] != "up" || got["eee"] != false {
		t.Fatalf("revert must restore exactly: %v", got)
	}
	// 1000 is supported but not forceable: autoneg on, advertising only that speed.
	r2 := w.DoLink(ctx, writeguard.LinkOp{Port: "1/1/5", Speed: "1000", Duplex: "full"}, false)
	if r2.Err != nil || !r2.Verified || sw.uc["1/1/5"]["autoneg"] != "on" || sw.uc["1/1/5"]["speeds"] != "1000" {
		t.Fatalf("%+v %v", r2, sw.uc["1/1/5"])
	}
	if b := w.RevertLink(ctx, r2); b.Err != nil || !b.Reverted {
		t.Fatalf("%+v", b)
	}
	for _, bad := range []writeguard.LinkOp{{Port: "1/1/25", Speed: "100", Duplex: "full"}, {Port: "1/1/5", Speed: "10000", Duplex: "full"}, {Port: "1/1/5", Speed: "1000", Duplex: "half"}} {
		if d := w.DoLink(ctx, bad, false); d.Err == nil {
			t.Fatalf("%v must be refused", bad)
		}
	}
}

func TestUserConfigTransportShapes(t *testing.T) {
	ok := []string{`null`, `{"autoneg":"off","speeds":"1000","duplex":"full"}`, `{"admin":"down","eee":false,"split_count":"none"}`}
	bad := []string{`{"autoneg":"maybe"}`, `{"speeds":"7"}`, `{"admin":"reboot"}`, `{"nested":{"a":1}}`, `{"eee":{"x":1}}`, `{}`}
	for _, b := range ok {
		if !aoscx.ValidUserConfigBody([]byte(b)) {
			t.Errorf("%s should pass", b)
		}
	}
	for _, b := range bad {
		if aoscx.ValidUserConfigBody([]byte(b)) {
			t.Errorf("%s must be refused", b)
		}
	}
}

func TestAOSCXPortWriterPassesTheConnectorSuite(t *testing.T) {
	conformance.RunPortWriter(t, func(t *testing.T) (connector.PortWriter, string) {
		return aoscx.NewPortWriter(newWriteSwitch(t).session(t, true)), "1/1/5"
	})
}

func TestAOSCXLinkWriterPassesTheConnectorSuite(t *testing.T) {
	conformance.RunLinkWriter(t, func(t *testing.T) (connector.LinkWriter, string) {
		return aoscx.NewLinkWriter(newWriteSwitch(t).session(t, true)), "1/1/5"
	})
}

func TestAOSCXVLANWriterPassesTheConnectorSuite(t *testing.T) {
	conformance.RunVLANWriter(t, func(t *testing.T) (connector.VLANWriter, string, int, string) {
		return aoscx.NewVLANWriter(newWriteSwitch(t).session(t, true)), "1/1/5", 3901, "hpen-conf"
	})
}
