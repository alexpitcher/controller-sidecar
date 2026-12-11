package aoscx

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

const ver = "v10.18"

// fakeSwitch implements the documented AOS-CX login/session behaviour over TLS
// and serves the synthetic fixture. It records every request it sees.
type fakeSwitch struct {
	srv      *httptest.Server
	mu       sync.Mutex
	sessions map[string]string // cookie -> csrf
	seen     []string
	nextID   int
	raw      RawObservation
	// knobs
	depth1    bool                      // answer depth=2 with URIs (depth not honoured)
	poeStatus map[string]int            // per-interface status override for poe_interface
	vlans     map[int]map[string]any    // vlan id -> macs collection (depth=1)
	lldp      map[string]map[string]any // interface -> neighbours collection
	failMACs  bool
	chassis   map[string]any // the chassis subsystem; nil = 404
	// logoutStatus, when set, is what a logout is answered with (and the session stays)
	logoutStatus int
}

func newSwitch(t *testing.T) *fakeSwitch {
	t.Helper()
	b, err := os.ReadFile("../../testdata/aoscx/synthetic-24sr10.json")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSwitch{sessions: map[string]string{}, poeStatus: map[string]int{}}
	if err := json.Unmarshal(b, &f.raw); err != nil {
		t.Fatal(err)
	}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSwitch) chassisNow() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.chassis
}

func (f *fakeSwitch) pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(f.srv.Certificate())
	return p
}

func (f *fakeSwitch) record(r *http.Request) {
	f.mu.Lock()
	f.seen = append(f.seen, r.Method+" "+r.URL.EscapedPath())
	f.mu.Unlock()
}

func (f *fakeSwitch) count(prefix string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.seen {
		if strings.HasPrefix(s, prefix) {
			n++
		}
	}
	return
}

func (f *fakeSwitch) expireAll() {
	f.mu.Lock()
	f.sessions = map[string]string{}
	f.mu.Unlock()
}

func (f *fakeSwitch) handle(w http.ResponseWriter, r *http.Request) {
	f.record(r)
	base := "/rest/" + ver + "/"
	switch {
	case r.Method == http.MethodPost && r.URL.Path == base+"login":
		q := r.URL.Query()
		if r.Header.Get("x-use-csrf-token") != "true" || q.Get("username") != "monitor" || q.Get("password") != "s3cret-pw" {
			http.Error(w, "", http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		f.nextID++
		id, csrf := "sess"+string(rune('0'+f.nextID)), "csrf"+string(rune('0'+f.nextID))
		f.sessions[id] = csrf
		f.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "id", Value: id, Path: "/", HttpOnly: true, Secure: true})
		w.Header().Set("X-Csrf-Token", csrf)
		return
	case r.Method == http.MethodPost && r.URL.Path == base+"logout":
		if f.logoutStatus != 0 {
			w.WriteHeader(f.logoutStatus)
			return
		}
		if c, err := r.Cookie("id"); err == nil {
			f.mu.Lock()
			delete(f.sessions, c.Value)
			f.mu.Unlock()
		}
		return
	}
	// every other request needs a live session: cookie AND csrf header
	c, err := r.Cookie("id")
	f.mu.Lock()
	csrf, ok := "", false
	if err == nil {
		csrf, ok = f.sessions[c.Value]
	}
	f.mu.Unlock()
	if !ok || r.Header.Get("x-csrf-token") != csrf {
		http.Error(w, "", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "read-only", http.StatusMethodNotAllowed)
		return
	}
	switch {
	case r.URL.Path == base+"system/subsystems/chassis,1" && f.chassisNow() != nil:
		json.NewEncoder(w).Encode(f.chassisNow())
	case r.URL.Path == base+"system/vlans":
		out := map[string]any{}
		for id := range f.vlans {
			out[strconv.Itoa(id)] = map[string]any{}
		}
		json.NewEncoder(w).Encode(out)
	case strings.HasPrefix(r.URL.Path, base+"system/vlans/") && strings.HasSuffix(r.URL.Path, "/macs"):
		if f.failMACs {
			http.Error(w, "", 500)
			return
		}
		id, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, base+"system/vlans/"), "/macs"))
		json.NewEncoder(w).Encode(f.vlans[id])
	case strings.HasPrefix(r.URL.EscapedPath(), "/rest/"+ver+"/system/interfaces/") && strings.HasSuffix(r.URL.Path, "/lldp_neighbors"):
		esc := strings.TrimSuffix(strings.TrimPrefix(r.URL.EscapedPath(), "/rest/"+ver+"/system/interfaces/"), "/lldp_neighbors")
		name := strings.ReplaceAll(esc, "%2F", "/")
		if c, ok := f.lldp[name]; ok {
			json.NewEncoder(w).Encode(c)
		} else {
			http.NotFound(w, r)
		}
	case r.URL.Path == base+"system/interfaces" && r.URL.Query().Get("depth") == "2":
		out := map[string]any{}
		for name, in := range f.raw.Interfaces {
			if f.depth1 {
				out[name] = base + "system/interfaces/" + name
				continue
			}
			in.Name = name
			out[name] = in
		}
		json.NewEncoder(w).Encode(out)
	case strings.HasPrefix(r.URL.EscapedPath(), "/rest/"+ver+"/system/interfaces/") && strings.HasSuffix(r.URL.Path, "/poe_interface"):
		esc := strings.TrimSuffix(strings.TrimPrefix(r.URL.EscapedPath(), "/rest/"+ver+"/system/interfaces/"), "/poe_interface")
		name := strings.ReplaceAll(esc, "%2F", "/")
		if st := f.poeStatus[name]; st != 0 {
			http.Error(w, "", st)
			return
		}
		p, ok := f.raw.PoE[name]
		if !ok {
			http.Error(w, "", http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(p)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeSwitch) session(t *testing.T) *Session {
	t.Helper()
	s, err := NewSession(Options{BaseURL: f.srv.URL, Version: ver, Username: "monitor", Password: "s3cret-pw", RootCAs: f.pool()})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var at = time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)

func TestFetchSwitchMatchesFixtureNormalization(t *testing.T) {
	f := newSwitch(t)
	s := f.session(t)
	res, err := s.FetchSwitch(context.Background(), Layout24SR10(), "aoscx-test", at)
	if err != nil {
		t.Fatal(err)
	}
	want := Normalize(f.raw, Layout24SR10(), "aoscx-test", "live AOS-CX REST "+ver, at)
	a, _ := json.Marshal(res.Snapshot.Ports)
	b, _ := json.Marshal(want.Snapshot.Ports)
	if string(a) != string(b) {
		t.Fatalf("live fetch differs from fixture normalization:\n%s\n%s", a, b)
	}
	if len(res.Unmapped) != 2 || len(res.PartialErrors) != 0 {
		t.Fatalf("unmapped=%v partial=%v", res.Unmapped, res.PartialErrors)
	}
	if res.Snapshot.Health != model.SourceOK {
		t.Fatal("health")
	}
	// one login, reused for the whole poll; interface names are escaped
	if f.count("POST ") != 1 {
		t.Errorf("expected exactly one POST (login), saw %v", f.seen)
	}
	if f.count("GET /rest/"+ver+"/system/interfaces/1%2F1%2F1/poe_interface") != 1 {
		t.Errorf("interface name not escaped as 1%%2F1%%2F1: %v", f.seen)
	}
	// 1 collection + one PoE GET per access port present in the data (22: 1/1/23 and 24 are absent)
	if got := f.count("GET "); got != 1+22 {
		t.Errorf("GET count = %d, want 23", got)
	}
}

func TestSessionReusedThenReloggedAfterExpiry(t *testing.T) {
	f := newSwitch(t)
	s := f.session(t)
	ctx := context.Background()
	if _, err := s.Get(ctx, "system/interfaces?depth=2"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "system/interfaces?depth=2"); err != nil {
		t.Fatal(err)
	}
	if s.Logins() != 1 {
		t.Fatalf("logins = %d, want 1 (session reused)", s.Logins())
	}
	f.expireAll() // switch forgot us (20 minute idle timeout)
	if _, err := s.Get(ctx, "system/interfaces?depth=2"); err != nil {
		t.Fatalf("must transparently re-login: %v", err)
	}
	if s.Logins() != 2 {
		t.Fatalf("logins = %d, want 2", s.Logins())
	}
}

func TestCloseLogsOut(t *testing.T) {
	f := newSwitch(t)
	s := f.session(t)
	s.Get(context.Background(), "system/interfaces?depth=2")
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.count("POST /rest/"+ver+"/logout") != 1 {
		t.Fatalf("logout not sent: %v", f.seen)
	}
	f.mu.Lock()
	n := len(f.sessions)
	f.mu.Unlock()
	if n != 0 {
		t.Fatal("session slot leaked on the switch")
	}
	if err := s.Close(context.Background()); err != nil || f.count("POST /rest/"+ver+"/logout") != 1 {
		t.Fatal("second Close must be a no-op")
	}
}

func TestWrongPasswordFailsWithoutLeakingIt(t *testing.T) {
	f := newSwitch(t)
	s, _ := NewSession(Options{BaseURL: f.srv.URL, Version: ver, Username: "monitor", Password: "WRONG-pw-12345", RootCAs: f.pool()})
	_, err := s.Get(context.Background(), "system/interfaces")
	if err == nil || strings.Contains(err.Error(), "WRONG-pw-12345") {
		t.Fatalf("want an error without the password, got %v", err)
	}
}

// The password is in the login query string; transport failures must not echo it.
func TestTransportErrorsNeverContainPasswordOrURL(t *testing.T) {
	dead := httptest.NewTLSServer(http.NotFoundHandler())
	url := dead.URL
	pool := x509.NewCertPool()
	pool.AddCert(dead.Certificate())
	dead.Close() // connection refused
	s, _ := NewSession(Options{BaseURL: url, Version: ver, Username: "monitor", Password: "s3cret-pw", RootCAs: pool, Timeout: 2 * time.Second})
	_, err := s.Get(context.Background(), "system/interfaces")
	if err == nil {
		t.Fatal("expected failure")
	}
	for _, bad := range []string{"s3cret-pw", "password=", "username=", url} {
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("error leaks %q: %v", bad, err)
		}
	}
}

func TestCertificateIsVerified(t *testing.T) {
	f := newSwitch(t)
	// no trust anchor supplied: the self-signed test cert must be rejected
	s, _ := NewSession(Options{BaseURL: f.srv.URL, Version: ver, Username: "monitor", Password: "s3cret-pw"})
	if _, err := s.Get(context.Background(), "system/interfaces"); err == nil {
		t.Fatal("untrusted certificate must fail the request")
	} else if strings.Contains(err.Error(), "s3cret-pw") {
		t.Fatal("leak")
	}
	if f.count("POST ") != 0 {
		t.Fatal("no login may be sent over an unverified connection")
	}
}

func TestNeverFollowsRedirects(t *testing.T) {
	var hit bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) }))
	defer srv.Close()
	s, _ := NewSession(Options{BaseURL: srv.URL, Version: ver, Username: "u", Password: "p"})
	if _, err := s.Get(context.Background(), "system/interfaces"); err == nil {
		t.Fatal("redirect reply is not a valid login")
	}
	if hit {
		t.Fatal("followed a redirect with login credentials")
	}
}

func TestSessionCannotWrite(t *testing.T) {
	f := newSwitch(t)
	s := f.session(t)
	for _, m := range []string{"PUT", "PATCH", "DELETE", "POST"} {
		req, _ := http.NewRequest(m, f.srv.URL+"/rest/"+ver+"/system/interfaces/1%2F1%2F1", nil)
		if _, err := s.http.Do(req); !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("%s must be blocked, got %v", m, err)
		}
	}
	// a POST to login with extra params or a body is not the documented form either
	req, _ := http.NewRequest("POST", f.srv.URL+"/rest/"+ver+"/login?username=a&password=b&x=1", nil)
	if _, err := s.http.Do(req); !errors.Is(err, safety.ErrMutationBlocked) {
		t.Errorf("login with extra params must be blocked: %v", err)
	}
	req, _ = http.NewRequest("POST", f.srv.URL+"/rest/"+ver+"/logout?x=1", nil)
	if _, err := s.http.Do(req); !errors.Is(err, safety.ErrMutationBlocked) {
		t.Errorf("logout with a query must be blocked: %v", err)
	}
	if f.count("PUT")+f.count("PATCH")+f.count("DELETE") != 0 {
		t.Fatal("a write reached the switch")
	}
}

func TestDepthNotHonouredIsAnError(t *testing.T) {
	f := newSwitch(t)
	f.depth1 = true
	_, err := f.session(t).FetchSwitch(context.Background(), Layout24SR10(), "t", at)
	if !errors.Is(err, ErrDepthNotHonoured) {
		t.Fatalf("got %v", err)
	}
}

func TestPartialPoEFailureKeepsSnapshot(t *testing.T) {
	f := newSwitch(t)
	f.poeStatus["1/1/1"] = http.StatusInternalServerError
	res, err := f.session(t).FetchSwitch(context.Background(), Layout24SR10(), "t", at)
	if err != nil {
		t.Fatalf("one port's PoE failing must not fail the poll: %v", err)
	}
	if len(res.PartialErrors) != 1 || !strings.Contains(res.PartialErrors[0], "1/1/1") {
		t.Fatalf("partial = %v", res.PartialErrors)
	}
	p1 := res.Snapshot.Ports[0]
	if p1.PoE != nil {
		t.Error("failed PoE read must leave PoE unavailable, not zero")
	}
	if up, _ := p1.LinkUp.Get(); !up {
		t.Error("link state from the collection must survive")
	}
	if res.Snapshot.Ports[1].PoE == nil {
		t.Error("other ports' PoE must still be present")
	}
}

func TestConstructorRules(t *testing.T) {
	for name, o := range map[string]Options{
		"no version":   {BaseURL: "https://h", Username: "u", Password: "p"},
		"discover":     {BaseURL: "https://h", Version: "discover", Username: "u", Password: "p"},
		"http":         {BaseURL: "http://h", Version: ver, Username: "u", Password: "p"},
		"creds in url": {BaseURL: "https://u:p@h", Version: ver, Username: "u", Password: "p"},
		"no password":  {BaseURL: "https://h", Version: ver, Username: "u"},
		"bad CA":       {BaseURL: "https://h", Version: ver, Username: "u", Password: "p", CAFile: "/nonexistent.pem"},
	} {
		if _, err := NewSession(o); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

// Structural guard: TLS verification can never be switched off in this package.
func TestNoInsecureSkipVerify(t *testing.T) {
	for _, f := range []string{"session.go", "fetch.go", "aoscx.go"} {
		src, _ := os.ReadFile(f)
		if strings.Contains(string(src), "InsecureSkipVerify") {
			t.Errorf("%s mentions InsecureSkipVerify", f)
		}
		if _, err := parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly); err != nil {
			t.Fatal(err)
		}
	}
}

// A process killed without logging out leaves its session; the next start logs it
// out from the ledger before it logs in itself.
func TestLedgerReapsSessionsAKilledProcessLeft(t *testing.T) {
	f := newSwitch(t)
	dir := t.TempDir()
	dead := f.session(t)
	dead.SetLedger(dir)
	dead.Get(context.Background(), "system/interfaces?depth=2") // logs in, then the process "dies": no Close
	f.mu.Lock()
	left := len(f.sessions)
	f.mu.Unlock()
	if left != 1 {
		t.Fatalf("setup: want 1 leaked session, have %d", left)
	}
	fresh := f.session(t)
	fresh.SetLedger(dir)
	if n := fresh.ReapStale(context.Background()); n != 1 {
		t.Fatalf("want 1 session logged out, got %d", n)
	}
	f.mu.Lock()
	left = len(f.sessions)
	f.mu.Unlock()
	if left != 0 {
		t.Fatalf("the leftover session is still on the switch: %d", left)
	}
	// and a clean Close leaves nothing in the ledger
	fresh.Get(context.Background(), "system/interfaces?depth=2")
	fresh.Close(context.Background())
	if n := fresh.ReapStale(context.Background()); n != 0 {
		t.Fatalf("a clean Close must remove its ledger entry, reaped %d", n)
	}
}

// A second start must not log out the sessions of an instance that is still running.
func TestLedgerLeavesALiveInstancesSessionsAlone(t *testing.T) {
	f := newSwitch(t)
	dir := t.TempDir()
	live := f.session(t)
	live.SetLedger(dir)
	live.Get(context.Background(), "system/interfaces?depth=2")
	// make the entry look like it belongs to another running process (our parent)
	path := filepath.Join(dir, "aoscx-sessions.json")
	l := ledgerRead(path)
	for i := range l {
		l[i].PID = os.Getppid()
	}
	ledgerWrite(path, l)
	second := f.session(t)
	second.SetLedger(dir)
	if n := second.ReapStale(context.Background()); n != 0 {
		t.Fatalf("a live instance's session was logged out (%d)", n)
	}
	f.mu.Lock()
	left := len(f.sessions)
	f.mu.Unlock()
	if left != 1 {
		t.Fatalf("the live session must stay on the switch, have %d", left)
	}
}

// A logout the switch refuses leaves a session slot taken (it has six per
// user): Close must say so, and say when it worked.
func TestCloseReportsTheLogoutResult(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	f := newSwitch(t)
	s := f.session(t)
	s.Get(context.Background(), "system/interfaces?depth=2")
	if err := s.Close(context.Background()); err != nil || !strings.Contains(buf.String(), "logged out of the switch") {
		t.Fatalf("a logout that worked is logged: %v %q", err, buf.String())
	}

	buf.Reset()
	f = newSwitch(t)
	f.logoutStatus = http.StatusUnauthorized
	s = f.session(t)
	s.Get(context.Background(), "system/interfaces?depth=2")
	err := s.Close(context.Background())
	if err == nil || !strings.Contains(err.Error(), "logout refused: HTTP 401") {
		t.Fatalf("a refused logout is an error naming the status: %v", err)
	}
	if strings.Contains(buf.String(), "logged out") {
		t.Fatalf("a refused logout is not reported as done: %q", buf.String())
	}
}
