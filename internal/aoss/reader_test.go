package aoss

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

const (
	fakeUser = "monitor"
	fakePass = "synthetic-password"
)

// fakeSwitch is an ArubaOS-Switch REST server built from the documentation and
// the synthetic fixture: the documented login/cookie/logout flow in front of
// the fixture's resources. It is this project's reading of the API, not a 2530.
type fakeSwitch struct {
	srv *httptest.Server

	mu       sync.Mutex
	res      map[string]json.RawMessage
	sessions map[string]bool
	next     int
	methods  map[string]int
	logouts  int
	sawPass  bool            // the password appeared in a URL or header
	denied   map[string]bool // resources this account may not read (403)
	bad      map[string]bool // resources answered 400 with an HTML page, as a real 2530 did
	gets     map[string]int
}

func newFake(t *testing.T) *fakeSwitch {
	t.Helper()
	b, err := os.ReadFile("../../testdata/aoss/synthetic-2530-24g-poep.json")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSwitch{sessions: map[string]bool{}, methods: map[string]int{}}
	if err := json.Unmarshal(b, &f.res); err != nil {
		t.Fatal(err)
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSwitch) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.methods[r.Method]++
	if strings.Contains(r.URL.String(), fakePass) || strings.Contains(strings.Join(r.Header.Values("cookie"), " "), fakePass) {
		f.sawPass = true
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/rest/v4/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	cookie := r.Header.Get("cookie")
	if path == "login-sessions" {
		switch r.Method {
		case http.MethodPost:
			var in struct{ UserName, Password string }
			b, _ := io.ReadAll(r.Body)
			if json.Unmarshal(b, &in) != nil || in.UserName != fakeUser || in.Password != fakePass {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message": "Authentication failed."}`))
				return
			}
			if len(f.sessions) >= 5 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			f.next++
			c := "sessionId=synthetic" + string(rune('A'+f.next))
			f.sessions[c] = true
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"uri": "/rest/v4/login-sessions", "cookie": c})
		case http.MethodDelete:
			if !f.sessions[cookie] {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			delete(f.sessions, cookie)
			f.logouts++
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}
	if !f.sessions[cookie] {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if f.gets == nil {
		f.gets = map[string]int{}
	}
	f.gets[path]++
	if f.bad[path] {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("<HTML><TITLE>400 Bad Request</TITLE><H1>Bad Request</H1>Access is unauthorized.<P></HTML>"))
		return
	}
	if f.denied[path] {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	body, ok := f.res[path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("content-type", "application/json")
	_, _ = w.Write(body)
}

func (f *fakeSwitch) set(t *testing.T, path string, edit func(m map[string]any)) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var m map[string]any
	if err := json.Unmarshal(f.res[path], &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	f.res[path] = b
}

func (f *fakeSwitch) expireSessions() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions = map[string]bool{}
}

func (f *fakeSwitch) reader(t *testing.T) *Reader {
	t.Helper()
	s, err := NewSession(Options{BaseURL: f.srv.URL, Version: "v4", Username: fakeUser, Password: fakePass})
	if err != nil {
		t.Fatal(err)
	}
	return &Reader{S: s, Clients: true}
}

func TestReaderPassesTheConnectorSuite(t *testing.T) {
	conformance.RunSwitch(t, func(t *testing.T) connector.SwitchReader { return newFake(t).reader(t) })
}

func TestIdentifyReadsLayoutPoEAndSKU(t *testing.T) {
	r := newFake(t).reader(t)
	defer r.Close(t.Context())
	id, err := r.Identify(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	access, cages := 0, 0
	for _, p := range id.Layout {
		if p.Kind == model.KindUplink {
			cages++
		} else {
			access++
		}
	}
	if access != 24 || cages != 4 || id.SKU != "J9773A" || id.PoE == nil || !*id.PoE {
		t.Fatalf("access=%d cages=%d sku=%q poe=%v", access, cages, id.SKU, id.PoE)
	}
	if p := id.Layout[0]; p.NativeID != "1" || p.CapableMbps != 1000 || len(p.SpeedsMbps) != 3 {
		t.Fatalf("port 1: %+v", p)
	}
	if p := id.Layout[24]; p.NativeID != "25" || p.CapableMbps != 0 {
		t.Fatalf("a cage's speed is not known from its sub_type: %+v", p)
	}
}

func TestFetchMapsWhatTheSwitchReportsAndNothingElse(t *testing.T) {
	r := newFake(t).reader(t)
	defer r.Close(t.Context())
	snap, err := r.Fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p := func(id string) model.Port {
		for _, x := range snap.Ports {
			if x.NativeID == id {
				return x
			}
		}
		t.Fatalf("no port %s", id)
		return model.Port{}
	}
	if snap.Hostname != "synthetic-2530" || snap.UptimeSec.Known() || snap.CPUPct.Known() || snap.MemPct.Known() || snap.PoEBudgetW.Known() {
		t.Errorf("host name read, health the API does not give left unknown: %+v", snap)
	}

	p1 := p("1")
	if v, _ := p1.LinkUp.Get(); !v {
		t.Error("port 1 link")
	}
	if v, _ := p1.SpeedMbps.Get(); v != 1000 {
		t.Errorf("port 1 speed %d", v)
	}
	if v, ok := p1.FullDuplex.Get(); !ok || !v {
		t.Error("port 1 duplex")
	}
	if v, ok := p1.Autoneg.Get(); !ok || !v {
		t.Error("port 1 autoneg")
	}
	if rx, _ := p1.RxBytes.Get(); rx != 64000 {
		t.Errorf("port 1 rx bytes %d", rx)
	}
	if e, _ := p1.RxErrors.Get(); e != 2 {
		t.Errorf("port 1 rx errors %d", e)
	}
	if p1.RxDropped.Known() {
		t.Error("the API has no rx drop counter: it must stay unknown")
	}
	if bps, _ := p1.TxBps.Get(); bps != 1000 {
		t.Errorf("8000 bit/s is 1000 byte/s, got %v", bps)
	}
	if p1.Description != "synthetic-ap" || p1.PoE == nil {
		t.Fatalf("port 1: %+v", p1)
	}
	if st, _ := p1.PoE.Status.Get(); st != "delivering" {
		t.Errorf("port 1 PoE status %q", st)
	}
	if w, _ := p1.PoE.DrawnWatts.Get(); w != 6.2 {
		t.Errorf("port 1 PoE watts %v", w)
	}
	if p1.PoE.AllocatedWatts.Known() {
		t.Error("allocated power is not read: it must stay unknown")
	}

	p2 := p("2")
	if v, ok := p2.FullDuplex.Get(); !ok || v {
		t.Error("port 2 is half duplex")
	}
	if p2.Autoneg.Known() {
		t.Error("a config mode other than PCM_AUTO says nothing certain about autonegotiation")
	}
	if st, _ := p2.PoE.Status.Get(); st != "searching" || p2.PoE.DrawnWatts.Known() {
		t.Errorf("port 2 PoE: %+v", p2.PoE)
	}

	if v, ok := p("3").AdminUp.Get(); !ok || v {
		t.Error("port 3 is disabled")
	}
	if p3 := p("3"); p3.SpeedMbps.Known() || p3.FullDuplex.Known() {
		t.Error("a port without link has no speed or duplex")
	}
	if st, _ := p("4").PoE.Status.Get(); st != "disabled" {
		t.Errorf("port 4 PoE status %q", st)
	}
	// delivering, but its power resource does not answer: status kept, power unknown
	if p5 := p("5"); p5.PoE == nil || p5.PoE.DrawnWatts.Known() {
		t.Errorf("port 5: %+v", p5.PoE)
	}
	// in the layout but absent from the ports resource: unknown, never down
	if p24 := p("24"); p24.LinkUp.Known() || p24.AdminUp.Known() {
		t.Errorf("port 24 must be unavailable: %+v", p24)
	}
	// present in ports but absent from the statistics
	if p23 := p("23"); !p23.LinkUp.Known() || p23.RxBytes.Known() {
		t.Errorf("port 23: %+v", p23)
	}
	if p25 := p("25"); p25.Kind != model.KindUplink || p25.PoE != nil {
		t.Errorf("port 25 is a cage without PoE: %+v", p25)
	}
	if p("26").LAG != "Trk1" {
		t.Error("port 26 is in Trk1")
	}

	if snap.ChassisMAC != "02:00:5e:00:00:aa" {
		t.Errorf("chassis MAC %q", snap.ChassisMAC)
	}
	if p1.VLANMode != "access" || p1.NativeVLAN != 1 || p1.TrunkVLANs != nil || p("2").NativeVLAN != 20 {
		t.Errorf("access VLANs: %+v / %d", p1, p("2").NativeVLAN)
	}
	if p25 := p("25"); p25.VLANMode != "native-untagged" || p25.NativeVLAN != 1 || len(p25.TrunkVLANs) != 2 || p25.TrunkVLANs[1] != 20 {
		t.Errorf("port 25 VLANs: %q %d %v", p25.VLANMode, p25.NativeVLAN, p25.TrunkVLANs)
	}
	if p26 := p("26"); p26.VLANMode != "" || p26.NativeVLAN != 0 {
		t.Errorf("a trunk member has no membership of its own: %+v", p26)
	}
	if p1.LACP != "" {
		t.Errorf("LACP disabled must be empty, got %q", p1.LACP)
	}
	if p25 := p("25"); p25.SFPPart != "1000SX" || p25.SFPSerial != "SYNTHSFP01" || p25.SFPVendor != "" {
		t.Errorf("port 25 optics: %q %q %q", p25.SFPVendor, p25.SFPPart, p25.SFPSerial)
	} else if v, _ := p25.SFPRxDBm.Get(); v != -6.8 {
		t.Errorf("port 25 rx power %v", v)
	}
	if p("27").SFPSerial != "" || p("27").SFPTempC.Known() {
		t.Error("an empty cage has no optics data")
	}
	if !snap.MACsKnown || len(snap.MACs) != 3 {
		t.Fatalf("MAC table: known=%v %+v", snap.MACsKnown, snap.MACs)
	}
	if m := snap.MACs[0]; m.MAC != "02:00:5e:00:00:01" || m.Port != "1" || m.VLAN != 10 {
		t.Errorf("first MAC: %+v", m)
	}
	if !snap.NeighborsKnown || len(snap.Neighbors) != 2 {
		t.Fatalf("neighbours: known=%v %+v", snap.NeighborsKnown, snap.Neighbors)
	}
	if n := snap.Neighbors[0]; n.ChassisID != "02:00:5e:00:01:01" || n.PortID != "eth0" || len(n.MgmtIPs) != 1 || n.MgmtIPs[0] != "192.0.2.50" {
		t.Errorf("first neighbour: %+v", n)
	}
	if n := snap.Neighbors[0]; n.ChassisIDSubtype != "macAddress" || n.PortIDSubtype != "interfaceName" ||
		strings.Join(n.CapsSupported, ",") != "bridge,wlanAccessPoint,router" || strings.Join(n.CapsEnabled, ",") != "bridge,wlanAccessPoint" {
		t.Errorf("first neighbour's LLDP detail: %+v", n)
	}
	if n := snap.Neighbors[1]; n.ChassisIDSubtype != "" || n.CapsSupported != nil {
		t.Errorf("a subtype value not seen in any source must stay empty: %+v", n)
	}
	if n := snap.Neighbors[1]; n.ChassisID != "core-1" || n.Description != "synthetic gateway" || len(n.MgmtIPs) != 1 {
		t.Errorf("second neighbour: %+v", n)
	}
}

func TestOnlyGETLoginAndLogoutReachTheSwitch(t *testing.T) {
	f := newFake(t)
	r := f.reader(t)
	for range 3 {
		if _, err := r.Fetch(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.methods[http.MethodPost] != 1 || f.methods[http.MethodDelete] != 1 || f.logouts != 1 || len(f.sessions) != 0 {
		t.Errorf("one login reused and one logout expected: %v, logouts %d, open %d", f.methods, f.logouts, len(f.sessions))
	}
	for m := range f.methods {
		if m != http.MethodGet && m != http.MethodPost && m != http.MethodDelete {
			t.Errorf("method %s reached the switch", m)
		}
	}
	if f.sawPass {
		t.Error("the password appeared outside the login body")
	}
}

func TestTransportRefusesEveryWrite(t *testing.T) {
	f := newFake(t)
	s := f.reader(t).S
	for _, c := range []struct{ method, path string }{
		{http.MethodPut, "ports/1"},
		{http.MethodPost, "vlans"},
		{http.MethodPost, "cli"},
		{http.MethodPost, "login-sessions?x=1"},
		{http.MethodDelete, "vlans/10"},
		{http.MethodDelete, "login-sessions/1"},
	} {
		req, _ := http.NewRequest(c.method, s.url(c.path), strings.NewReader("{}"))
		if _, err := s.http.Do(req); !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("%s %s: %v", c.method, c.path, err)
		}
	}
	if n := len(f.methods); n != 0 {
		t.Errorf("%d request(s) reached the switch", n)
	}
}

func TestAnExpiredSessionLogsInAgainOnce(t *testing.T) {
	f := newFake(t)
	r := f.reader(t)
	defer r.Close(t.Context())
	if _, err := r.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.expireSessions()
	if _, err := r.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	if r.S.Logins() != 2 {
		t.Errorf("logins %d, want 2", r.S.Logins())
	}
}

func TestFailuresAreErrorsNotSnapshots(t *testing.T) {
	t.Run("wrong password, and the error does not carry it", func(t *testing.T) {
		f := newFake(t)
		s, _ := NewSession(Options{BaseURL: f.srv.URL, Version: "v4", Username: fakeUser, Password: "wrong-synthetic-pw"})
		_, err := NewReader(s).Fetch(t.Context())
		if err == nil || strings.Contains(err.Error(), "wrong-synthetic-pw") || strings.Contains(err.Error(), f.srv.URL) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("a required resource missing", func(t *testing.T) {
		f := newFake(t)
		r := f.reader(t)
		defer r.Close(t.Context())
		if _, err := r.Identify(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		delete(f.res, "port-statistics")
		f.mu.Unlock()
		var se *StatusError
		if _, err := r.Fetch(t.Context()); !errors.As(err, &se) || se.Status != http.StatusNotFound {
			t.Fatalf("%v", err)
		}
	})
	t.Run("no ports reported", func(t *testing.T) {
		f := newFake(t)
		f.set(t, "system/status/switch", func(m map[string]any) { m["blades"] = []any{} })
		r := f.reader(t)
		defer r.Close(t.Context())
		if _, err := r.Identify(t.Context()); !errors.Is(err, ErrNoPorts) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("a stack", func(t *testing.T) {
		f := newFake(t)
		f.set(t, "system/status/switch", func(m map[string]any) { m["switch_type"] = "ST_STACKED" })
		r := f.reader(t)
		defer r.Close(t.Context())
		if _, err := r.Identify(t.Context()); !errors.Is(err, ErrStacked) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("port names that do not match the ports resource", func(t *testing.T) {
		f := newFake(t)
		f.set(t, "ports", func(m map[string]any) {
			for _, p := range m["port_element"].([]any) {
				p.(map[string]any)["id"] = "A" + p.(map[string]any)["id"].(string)
			}
		})
		r := f.reader(t)
		defer r.Close(t.Context())
		if _, err := r.Fetch(t.Context()); !errors.Is(err, ErrPortNaming) {
			t.Fatalf("%v", err)
		}
	})
}

func TestClientTablesThatCannotBeReadAreUnknownNotEmpty(t *testing.T) {
	f := newFake(t)
	f.mu.Lock()
	delete(f.res, "mac-table")
	delete(f.res, "lldp/remote-device")
	f.mu.Unlock()
	r := f.reader(t)
	defer r.Close(t.Context())
	snap, err := r.Fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if snap.MACsKnown || snap.NeighborsKnown {
		t.Errorf("unread tables reported as read: %v %v", snap.MACsKnown, snap.NeighborsKnown)
	}
}

func TestASwitchWithoutPoEReportsNoPoE(t *testing.T) {
	f := newFake(t)
	f.set(t, "system/status/switch", func(m map[string]any) { m["is_poe_supported"] = false })
	r := f.reader(t)
	defer r.Close(t.Context())
	id, err := r.Identify(t.Context())
	if err != nil || id.PoE == nil || *id.PoE {
		t.Fatalf("%v %v", err, id.PoE)
	}
	snap, err := r.Fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range snap.Ports {
		if p.PoE != nil {
			t.Fatalf("port %s has PoE data on a switch without PoE", p.NativeID)
		}
	}
}

func TestSessionOptions(t *testing.T) {
	ok := Options{BaseURL: "https://switch.example.net", Version: "v4", Username: "u", Password: "p"}
	if _, err := NewSession(ok); err != nil {
		t.Fatal(err)
	}
	anon := ok
	anon.Username, anon.Password = "", ""
	if _, err := NewSession(anon); err != nil {
		t.Fatalf("a switch with no user configured needs no credentials: %v", err)
	}
	lab := ok
	lab.BaseURL, lab.AllowHTTP = "http://switch.example.net", true
	if _, err := NewSession(lab); err != nil {
		t.Fatalf("plain http with the explicit opt-in: %v", err)
	}
	for name, edit := range map[string]func(*Options){
		"plain http without the opt-in": func(o *Options) { o.BaseURL = "http://switch.example.net" },
		"no version":                    func(o *Options) { o.Version = "" },
		"a path as version":             func(o *Options) { o.Version = "v4/../x" },
		"a user without a password":     func(o *Options) { o.Password = "" },
		"credentials in the URL":        func(o *Options) { o.BaseURL = "https://u:p@switch.example.net" },
		"a pin and a CA":                func(o *Options) { o.PinnedCertSHA256, o.CAFile = strings.Repeat("ab", 32), "/nonexistent" },
	} {
		o := ok
		edit(&o)
		if _, err := NewSession(o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestAnonymousReadSendsNoLogin(t *testing.T) {
	f := newFake(t)
	f.mu.Lock()
	f.sessions[""] = true // a switch with no user configured answers without a cookie
	f.mu.Unlock()
	s, err := NewSession(Options{BaseURL: f.srv.URL, Version: "v4"})
	if err != nil {
		t.Fatal(err)
	}
	r := NewReader(s)
	if _, err := r.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.methods[http.MethodPost] != 0 || f.methods[http.MethodDelete] != 0 {
		t.Errorf("login or logout sent without credentials: %v", f.methods)
	}
}

// An account below manager level: the switch refuses some GETs. A required
// resource fails the poll with the path named; an optional one is left unknown.
// Either way the session count on the switch does not grow.
func TestARefusedResourceIsNamedAndLeaksNoSession(t *testing.T) {
	f := newFake(t)
	f.denied = map[string]bool{"mac-table": true}
	r := f.reader(t)
	for range 4 {
		snap, err := r.Fetch(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if snap.MACsKnown || !snap.NeighborsKnown {
			t.Fatalf("the refused table must be unknown and the other read: %v %v", snap.MACsKnown, snap.NeighborsKnown)
		}
	}
	f.mu.Lock()
	logins := f.methods[http.MethodPost]
	f.mu.Unlock()
	if logins != 2 {
		t.Fatalf("%d logins for four polls: a refused optional resource must cost one extra login, not one per poll", logins)
	}
	f.mu.Lock()
	open := len(f.sessions)
	f.denied = map[string]bool{"port-statistics": true}
	f.mu.Unlock()
	if open != 1 {
		t.Fatalf("%d sessions open on the switch after four polls, want 1", open)
	}
	_, err := r.Fetch(t.Context())
	var ae *AccessError
	if !errors.As(err, &ae) || ae.Path != "port-statistics" || ae.Status != http.StatusForbidden || !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("%v", err)
	}
	if !strings.Contains(err.Error(), "port-statistics") || !strings.Contains(err.Error(), "403") {
		t.Fatalf("the error must name the path and the status: %v", err)
	}
	if err := r.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sessions) != 0 {
		t.Fatalf("%d sessions left open", len(f.sessions))
	}
}

// chassis turns the fixture into a modular chassis: card A (J9986A, 24 PoE
// copper), card B (J9993A, 8 cages), an empty slot, 32 ports named A1.., B1..
func chassis(t *testing.T, f *fakeSwitch) {
	t.Helper()
	f.set(t, "system/status/switch", func(m map[string]any) {
		m["product_number"] = "J9821A"
		var a, b []any
		for i := 1; i <= 24; i++ {
			a = append(a, map[string]any{"port_name": "A" + strconv.Itoa(i), "type": "PT_RJ45", "sub_type": "10/100/1000T", "poe_status": "POES_SEARCHING"})
		}
		for i := 1; i <= 8; i++ {
			b = append(b, map[string]any{"port_name": "B" + strconv.Itoa(i), "type": "PT_GBIC"})
		}
		m["oobm_ports"] = []any{map[string]any{"port_id": 1, "port_name": "OOBM", "type": "PT_RJ45", "operStatus": "OPER_UP"}}
		m["blades"] = []any{
			map[string]any{"product_number": "J9986A", "data_ports": a},
			map[string]any{"product_number": "J9993A", "data_ports": b},
			map[string]any{"product_number": "", "data_ports": []any{}},
		}
	})
	rename := func(path, key string) {
		f.set(t, path, func(m map[string]any) {
			for _, e := range m[key].([]any) {
				p := e.(map[string]any)
				n, _ := strconv.Atoi(p["id"].(string))
				if n <= 24 {
					p["id"] = "A" + strconv.Itoa(n)
				} else {
					p["id"] = "B" + strconv.Itoa(n-24)
				}
			}
		})
	}
	f.set(t, "lldp/remote-device", func(m map[string]any) {
		m["lldp_remote_device_element"] = []any{map[string]any{"local_port": "OOBM", "chassis_type": "RCT_LOCALLY_ASSIGNED", "chassis_id": "mgmt-core", "port_id": "1/1/1"}}
	})
	f.set(t, "mac-table", func(m map[string]any) {
		m["mac_table_entry_element"] = []any{map[string]any{"mac_address": "02005e-000009", "port_id": "OOBM", "vlan_id": 1}}
	})
	rename("ports", "port_element")
	rename("port-statistics", "port_statistics_element")
}

// A modular chassis: letter-prefixed ports over several cards, an empty slot.
func TestModularChassisLayoutAndSlots(t *testing.T) {
	f := newFake(t)
	chassis(t, f)
	r := f.reader(t)
	defer r.Close(t.Context())
	id, err := r.Identify(t.Context())
	if err != nil || len(id.Layout) != 32 || id.Layout[0].NativeID != "A1" || id.Layout[24].NativeID != "B1" || id.SKU != "J9821A" {
		t.Fatalf("whole chassis: %v n=%d sku=%q", err, len(id.Layout), id.SKU)
	}
	snap, err := r.Fetch(t.Context())
	if err != nil || len(snap.Ports) != 32 {
		t.Fatalf("%v %d", err, len(snap.Ports))
	}
	for _, p := range snap.Ports {
		if strings.EqualFold(p.NativeID, "oobm") {
			t.Fatal("the out-of-band management port was presented as a switch port")
		}
	}
	for _, n := range snap.Neighbors {
		if strings.EqualFold(n.Port, "oobm") {
			t.Fatal("a neighbour on the out-of-band management port was reported")
		}
	}
	if len(snap.Neighbors) != 0 || len(snap.MACs) != 0 {
		t.Fatalf("only the OOBM neighbour and address exist in this fake: %v %v", snap.Neighbors, snap.MACs)
	}
	if v, ok := snap.Ports[0].LinkUp.Get(); !ok || !v || snap.Ports[0].Kind != model.KindAccess || snap.Ports[24].Kind != model.KindUplink {
		t.Fatalf("A1 %+v / B1 kind %s", snap.Ports[0], snap.Ports[24].Kind)
	}

	one := f.reader(t)
	one.Slots = []string{"a"}
	defer one.Close(t.Context())
	id, err = one.Identify(t.Context())
	if err != nil || len(id.Layout) != 24 || id.SKU != "J9986A" {
		t.Fatalf("slot A alone is its line card: %v n=%d sku=%q", err, len(id.Layout), id.SKU)
	}
	if snap, err = one.Fetch(t.Context()); err != nil || len(snap.Ports) != 24 || snap.Ports[23].NativeID != "A24" {
		t.Fatalf("%v %d", err, len(snap.Ports))
	}
	none := f.reader(t)
	none.Slots = []string{"F"}
	defer none.Close(t.Context())
	if _, err := none.Identify(t.Context()); !errors.Is(err, ErrNoPorts) {
		t.Fatalf("an empty slot: %v", err)
	}
}

// Seen on a real 2530: vlans-ports answered 400 with an HTML page. The poll
// goes on, the membership stays unknown, and the resource is asked for once.
func TestAResourceAnswered400IsAskedOnceAndLeftUnknown(t *testing.T) {
	f := newFake(t)
	f.bad = map[string]bool{"vlans-ports": true}
	r := f.reader(t)
	defer r.Close(t.Context())
	for range 3 {
		snap, err := r.Fetch(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if snap.Ports[0].NativeVLAN != 0 || snap.Ports[0].VLANMode != "" {
			t.Fatalf("membership must be unknown: %+v", snap.Ports[0])
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gets["vlans-ports"] != 1 || f.methods[http.MethodPost] != 1 {
		t.Fatalf("vlans-ports asked %d times, %d logins", f.gets["vlans-ports"], f.methods[http.MethodPost])
	}
}

// Seen on a lab 5406R: a switch managed by Aruba Central answers the sign-in
// with 405. The error says what that is and what to do, and carries no password.
func TestLoginRefusedByACentralManagedSwitchSaysSo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = w.Write([]byte("REST server is in read only mode since device is managed by Aruba Central"))
	}))
	defer srv.Close()
	s, err := NewSession(Options{BaseURL: srv.URL, Version: "v4", Username: fakeUser, Password: fakePass})
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewReader(s).Identify(t.Context())
	if err == nil {
		t.Fatal("a refused sign-in returned an identity")
	}
	for _, want := range []string{"HTTP 405", "managed by Aruba Central", "support mode"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
	if strings.Contains(err.Error(), fakePass) {
		t.Error("the password is in the error")
	}
}

// Reported by the lab for the same 5406R, not seen by this client: until the
// switch was removed from its management system and reloaded, every request
// got 401 with this text. The error says it is not a wrong password.
func TestLoginRefusedWithManagerCredentialsTextSaysSo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("Configure the manager credentials and login session to access the switch."))
	}))
	defer srv.Close()
	s, err := NewSession(Options{BaseURL: srv.URL, Version: "v4", Username: fakeUser, Password: fakePass})
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewReader(s).Identify(t.Context())
	if err == nil {
		t.Fatal("a refused sign-in returned an identity")
	}
	for _, want := range []string{"HTTP 401", "Configure the manager credentials", "not a wrong password", "reloaded"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
	if strings.Contains(err.Error(), fakePass) {
		t.Error("the password is in the error")
	}
}

// As a lab 5406R zl2 (KB.16.11) answered: no is_poe_supported at the top
// level, one per line card, and an up 10G port with oper_mode OM_10_GIG_FD.
func TestChassisPoEComesFromTheLineCards(t *testing.T) {
	f := newFake(t)
	chassis(t, f)
	f.set(t, "system/status/switch", func(m map[string]any) {
		delete(m, "is_poe_supported")
		blades := m["blades"].([]any)
		blades[0].(map[string]any)["is_poe_supported"] = true
		blades[1].(map[string]any)["is_poe_supported"] = false
		blades[1].(map[string]any)["data_ports"].([]any)[0].(map[string]any)["oper_mode"] = "OM_10_GIG_FD"
		blades[1].(map[string]any)["data_ports"].([]any)[1].(map[string]any)["sub_type"] = "10GbE-T"
		m["blades"] = append(blades, map[string]any{"slot_id": "D"})
	})
	f.set(t, "ports", func(m map[string]any) {
		for _, e := range m["port_element"].([]any) {
			if p := e.(map[string]any); p["id"] == "B1" {
				p["is_port_up"] = true
			}
		}
	})
	for slots, want := range map[string]bool{"": true, "A": true, "B": false} {
		r := f.reader(t)
		if slots != "" {
			r.Slots = []string{slots}
		}
		id, err := r.Identify(t.Context())
		if err != nil || id.PoE == nil || *id.PoE != want {
			t.Fatalf("slots %q: %v PoE=%v, want %v", slots, err, id.PoE, want)
		}
		for _, sp := range id.Layout {
			// the sub_type names the top rate only: no list of speeds is claimed
			if sp.NativeID == "B2" && (sp.CapableMbps != 10000 || sp.SpeedsMbps != nil) {
				t.Fatalf("B2: capable %d speeds %v", sp.CapableMbps, sp.SpeedsMbps)
			}
		}
		if slots == "B" {
			_ = r.Close(t.Context())
			continue // the fixture has records for too few B ports to fetch that card alone
		}
		snap, err := r.Fetch(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range snap.Ports {
			if p.NativeID == "A24" {
				continue // the fixture gives this port no record in the ports resource
			}
			if card := p.NativeID[:1]; (p.PoE != nil) != (card == "A") {
				t.Fatalf("slots %q: port %s PoE data present=%v", slots, p.NativeID, p.PoE != nil)
			}
			if p.NativeID == "B1" {
				if d, ok := p.FullDuplex.Get(); !ok || !d {
					t.Fatalf("B1 duplex not read from OM_10_GIG_FD")
				}
			}
		}
		_ = r.Close(t.Context())
	}
}

// A trunk group is listed with its members even with nothing learned on it,
// and an address the MAC table reports on the group goes to the group, never
// to a member port. That the table names the group as port_id is an assumption.
func TestTrunkGroupsBecomeAggregates(t *testing.T) {
	f := newFake(t)
	f.set(t, "ports", func(m map[string]any) {
		for _, e := range m["port_element"].([]any) {
			p := e.(map[string]any)
			switch p["id"] {
			case "3", "4":
				p["trunk_group"] = "Trk1"
			case "7":
				p["trunk_group"] = "Trk2"
			}
		}
	})
	f.set(t, "mac-table", func(m map[string]any) {
		m["mac_table_entry_element"] = []any{
			map[string]any{"mac_address": "02005e-000009", "port_id": "Trk1", "vlan_id": 1},
			map[string]any{"mac_address": "02005e-00000a", "port_id": "Trk9", "vlan_id": 1},
		}
	})
	r := f.reader(t)
	defer r.Close(t.Context())
	snap, err := r.Fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !snap.AggregateMACsKnown || len(snap.Aggregates) != 2 || len(snap.MACs) != 0 {
		t.Fatalf("%+v macs=%v", snap.Aggregates, snap.MACs)
	}
	a, b := snap.Aggregates[0], snap.Aggregates[1]
	if a.Name != "Trk1" || strings.Join(a.Members, ",") != "3,4,26" || len(a.MACs) != 1 || a.MACs[0].Port != "Trk1" {
		t.Errorf("Trk1: %+v", a)
	}
	if b.Name != "Trk2" || strings.Join(b.Members, ",") != "7" || len(b.MACs) != 0 {
		t.Errorf("Trk2: %+v", b)
	}
}
