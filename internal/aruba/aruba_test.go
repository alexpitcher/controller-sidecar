package aruba

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

const apIP = "192.0.2.10"

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "aruba", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeInstant is an Instant AP's REST API as the REST API Guide describes it.
type fakeInstant struct {
	t  *testing.T
	mu sync.Mutex
	// replies maps a show command to its reply; a missing command answers the
	// documented parse error (Status-code 6)
	replies  map[string][]byte
	sids     map[string]bool
	logins   int
	logouts  int
	commands []string
	nonGET   []string
}

func newFakeInstant(t *testing.T) (*fakeInstant, *httptest.Server) {
	f := &fakeInstant{t: t, sids: map[string]bool{}, replies: map[string][]byte{
		"show aps":              fixture(t, "instant/show-aps.json"),
		"show stats ap " + apIP: fixture(t, "instant/show-stats-ap.json"),
		"show clients":          fixture(t, "instant/show-clients.json"),
		"show client debug":     fixture(t, "instant/show-client-debug.json"),
		"show network":          fixture(t, "instant/show-network.json"),
		"show version":          fixture(t, "instant/show-version.json"),
	}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeInstant) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method != http.MethodGet {
		f.nonGET = append(f.nonGET, r.Method+" "+r.URL.Path)
	}
	switch r.URL.Path {
	case "/rest/login":
		var in struct{ User, Passwd string }
		json.NewDecoder(r.Body).Decode(&in)
		if in.User != "admin" || in.Passwd != "pw" {
			w.Write([]byte(`{"Status": "Failed", "Error message": "Login failed"}`))
			return
		}
		f.logins++
		sid := "sid" + strings.Repeat("x", f.logins)
		f.sids[sid] = true
		json.NewEncoder(w).Encode(map[string]string{"Status": "Success", "sid": sid})
	case "/rest/logout":
		var in struct{ SID string }
		json.NewDecoder(r.Body).Decode(&in)
		delete(f.sids, in.SID)
		f.logouts++
		w.Write([]byte(`{"Status-code": 0, "message": "User logout successfully"}`))
	case "/rest/show-cmd":
		if strings.Contains(r.URL.RawQuery, "+") {
			f.t.Errorf("spaces must be sent as %%20: %s", r.URL.RawQuery)
		}
		q := r.URL.Query()
		if !f.sids[q.Get("sid")] {
			w.Write([]byte(`{"Status-code": 1, "message": "Invalid session id or session id has expired"}`))
			return
		}
		cmd := q.Get("cmd")
		f.commands = append(f.commands, cmd)
		if b, ok := f.replies[cmd]; ok && q.Get("iap_ip_addr") == apIP {
			w.Write(b)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"Status": "Failed", "Status-code": 6, "CLI Command executed": cmd + "\n",
			"Error message": "cli output: \n\nCOMMAND=" + cmd + "\n% Parse error.\n"})
	default:
		http.NotFound(w, r)
	}
}

func instantReader(t *testing.T, url string) *InstantReader {
	t.Helper()
	c, err := NewInstantClient(Options{BaseURL: url, Username: "admin", Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	return &InstantReader{Client: c, APIP: apIP}
}

func TestInstantReaderPassesTheConnectorSuite(t *testing.T) {
	_, srv := newFakeInstant(t)
	conformance.RunAP(t, func(t *testing.T) connector.APReader { return instantReader(t, srv.URL) })
}

func radio(t *testing.T, s model.APSnapshot, band string) model.APRadio {
	t.Helper()
	for _, r := range s.Radios {
		if r.Band == band {
			return r
		}
	}
	t.Fatalf("no %s GHz radio in %+v", band, s.Radios)
	return model.APRadio{}
}

func TestInstantSnapshotIsWhatTheAPReported(t *testing.T) {
	f, srv := newFakeInstant(t)
	r := instantReader(t, srv.URL)
	ctx := context.Background()

	id, err := r.Identify(ctx)
	if err != nil || id.Model != "AP-315" || strings.Join(id.Bands, ",") != "5,2.4" {
		t.Fatalf("identity %+v err %v", id, err)
	}
	s, err := r.Fetch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Warnings) != 0 {
		t.Errorf("warnings: %v", s.Warnings)
	}
	if up, _ := s.UptimeSec.Get(); up != 2*86400+3*3600+44*60+55 {
		t.Errorf("uptime %d", up)
	}
	if cpu, ok := s.CPUPct.Get(); !ok || cpu != 8 {
		t.Errorf("cpu %v %v: want the newest Usage row", cpu, ok)
	}
	if s.MemPct.Known() {
		t.Error("the AP reports free megabytes, not a percentage: memory must stay unavailable")
	}

	// the band of each radio comes from show stats ap ("5.0 GHz Channel:149E"), not from its number
	r5, r24 := radio(t, s, "5"), radio(t, s, "2.4")
	want := func(name string, o model.Optional[int], v int) {
		if got, ok := o.Get(); !ok || got != v {
			t.Errorf("%s = %d (known %v), want %d", name, got, ok, v)
		}
	}
	want("5 channel", r5.Channel, 149)
	want("5 width", r5.WidthMHz, 80)
	want("5 power", r5.TxPowerDBm, 20)
	want("5 util", r5.UtilAllPct, 25)
	want("5 noise", r5.NoiseFloorDBm, -91)
	want("5 clients", r5.NumClients, 1)
	want("2.4 channel", r24.Channel, 1)
	want("2.4 width", r24.WidthMHz, 20)
	want("2.4 noise", r24.NoiseFloorDBm, -85)
	want("2.4 clients", r24.NumClients, 1)

	// only this AP's clients; the third row belongs to the other cluster member
	if len(s.Clients) != 2 {
		t.Fatalf("clients: %+v", s.Clients)
	}
	c := s.Clients[0]
	if c.MAC != "02:00:00:00:01:01" || c.Band != "5" || c.SSID != "lab-net" || c.BSSID != "02:00:00:00:02:10" || c.Proto != "ac" {
		t.Errorf("client 0: %+v", c)
	}
	if snr, ok := c.SNR.Get(); !ok || snr != 47 {
		t.Errorf("snr %v %v", snr, ok)
	}
	if c.RSSI.Known() {
		t.Error("Instant reports signal in dB, not dBm: RSSI must stay unavailable")
	}
	if c.Hostname != "" || c.IP != "" {
		t.Errorf("client name or address copied without the opt-in: %+v", c)
	}

	// enabled, active networks in this AP's zone; a BSSID only where a client was seen on it
	if len(s.WLANs) != 2 {
		t.Fatalf("wlans: %+v", s.WLANs)
	}
	if w := s.WLANs[0]; w.SSID != "lab-net" || strings.Join(w.Bands, ",") != "5,2.4" || w.BSSIDs["5"] != "02:00:00:00:02:10" || w.BSSIDs["2.4"] != "" {
		t.Errorf("wlan 0: %+v", w)
	}
	if w := s.WLANs[1]; w.SSID != "lab-guest" || strings.Join(w.Bands, ",") != "2.4" || w.BSSIDs["2.4"] != "02:00:00:00:02:01" {
		t.Errorf("wlan 1: %+v", w)
	}

	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.logins != 1 || f.logouts != 1 || len(f.sids) != 0 {
		t.Errorf("logins %d logouts %d live sessions %d: want one session, closed", f.logins, f.logouts, len(f.sids))
	}
	for _, m := range f.nonGET {
		if m != "POST /rest/login" && m != "POST /rest/logout" {
			t.Errorf("the reader sent %s", m)
		}
	}
}

func TestInstantNamesAreOptIn(t *testing.T) {
	_, srv := newFakeInstant(t)
	r := instantReader(t, srv.URL)
	r.Names = true
	s, err := r.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.Clients[0].Hostname != "laptop-one" || s.Clients[0].IP != "192.0.2.101" {
		t.Errorf("%+v", s.Clients[0])
	}
}

func TestInstantExpiredSessionIsRenewedOnce(t *testing.T) {
	f, srv := newFakeInstant(t)
	r := instantReader(t, srv.URL)
	ctx := context.Background()
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.sids = map[string]bool{} // the AP's 15 minute inactivity timeout
	f.mu.Unlock()
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatalf("fetch after expiry: %v", err)
	}
	if n := r.Client.Logins(); n != 2 {
		t.Errorf("logins %d, want 2", n)
	}
}

// The REST guide spells the command "show client debug", the CLI reference
// "show clients debug". Whichever the AP accepts is used; neither is a warning.
func TestInstantClientDebugSpelling(t *testing.T) {
	f, srv := newFakeInstant(t)
	f.replies["show clients debug"] = f.replies["show client debug"]
	delete(f.replies, "show client debug")
	r := instantReader(t, srv.URL)
	s, err := r.Fetch(context.Background())
	if err != nil || s.Clients[0].BSSID == "" || len(s.Warnings) != 0 {
		t.Fatalf("err %v clients %+v warnings %v", err, s.Clients, s.Warnings)
	}

	delete(f.replies, "show clients debug")
	r = instantReader(t, srv.URL)
	for i := 0; i < 2; i++ {
		s, err = r.Fetch(context.Background())
		if err != nil || s.Clients[0].BSSID != "" || len(s.Warnings) != 1 || s.WLANs[0].BSSIDs != nil {
			t.Fatalf("err %v clients %+v warnings %v", err, s.Clients, s.Warnings)
		}
	}
	f.mu.Lock()
	n := 0
	for _, c := range f.commands {
		if strings.Contains(c, "debug") {
			n++
		}
	}
	f.mu.Unlock()
	if n != 4 { // both spellings once per reader, however many polls follow
		t.Errorf("%d debug commands sent; a refused command must not be retried every poll", n)
	}
}

func TestInstantRadioWithoutABandIsNotGuessed(t *testing.T) {
	f, srv := newFakeInstant(t)
	b := strings.Replace(string(f.replies["show stats ap "+apIP]), "5.0 GHz Channel:149E", "5.0 GHz Channel:36E", 1)
	f.replies["show stats ap "+apIP] = []byte(b)
	s, err := instantReader(t, srv.URL).Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Radios) != 1 || s.Radios[0].Band != "2.4" {
		t.Errorf("radios %+v", s.Radios)
	}
	// the radio and the client that was on its channel are both reported as left out
	if len(s.Warnings) != 2 || len(s.Clients) != 1 {
		t.Errorf("warnings %v clients %+v", s.Warnings, s.Clients)
	}
}

func TestInstantFailuresAreErrorsNotSnapshots(t *testing.T) {
	f, srv := newFakeInstant(t)
	ctx := context.Background()

	c, _ := NewInstantClient(Options{BaseURL: srv.URL, Username: "admin", Password: "wrong-secret"})
	if _, err := (&InstantReader{Client: c, APIP: apIP}).Fetch(ctx); err == nil || strings.Contains(err.Error(), "wrong-secret") {
		t.Fatalf("bad password: %v", err)
	}

	r := instantReader(t, srv.URL)
	r.APIP = "192.0.2.99"
	if _, err := r.Fetch(ctx); err == nil {
		t.Fatal("an AP that is not in the cluster must be an error")
	}

	delete(f.replies, "show network")
	if _, err := instantReader(t, srv.URL).Fetch(ctx); !errors.Is(err, ErrInstantParse) {
		t.Fatalf("a refused core command: %v", err)
	}
}

func TestClientsRefuseAnythingButTheirSessionPOSTs(t *testing.T) {
	hit := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit++ }))
	defer srv.Close()
	ic, _ := NewInstantClient(Options{BaseURL: srv.URL, Username: "u", Password: "p"})
	ac, _ := NewAOS8Client(Options{BaseURL: srv.URL, Username: "u", Password: "p"})
	for _, tc := range []struct {
		h            *http.Client
		method, path string
	}{
		{ic.http, "POST", "/rest/ssid"}, {ic.http, "POST", "/rest/login?sid=x"}, {ic.http, "POST", "/rest/reboot"}, {ic.http, "PUT", "/rest/login"},
		{ac.http, "POST", "/v1/configuration/object/ssid_prof"}, {ac.http, "POST", "/v1/api/logout"}, {ac.http, "POST", "/v1/configuration/object/write_memory"}, {ac.http, "DELETE", "/v1/api/login"},
	} {
		req, _ := http.NewRequest(tc.method, srv.URL+tc.path, strings.NewReader("{}"))
		if _, err := tc.h.Do(req); err == nil {
			t.Errorf("%s %s must be blocked", tc.method, tc.path)
		}
	}
	if hit != 0 {
		t.Errorf("%d blocked requests reached the network", hit)
	}
	if _, err := NewInstantClient(Options{BaseURL: "http://192.0.2.1:4343", Username: "u", Password: "p"}); err == nil {
		t.Error("plain http to a device must be refused")
	}
}

// fakeAOS8 is a mobility controller's API as the AOS 8 API pages describe it.
type fakeAOS8 struct {
	mu       sync.Mutex
	replies  map[string][]byte
	uids     map[string]bool
	logins   int
	logouts  int
	nonGET   []string
	commands []string
}

func newFakeAOS8(t *testing.T) (*fakeAOS8, *httptest.Server) {
	f := &fakeAOS8{uids: map[string]bool{}, replies: map[string][]byte{
		"show ap active ap-name lab-ap-315":      fixture(t, "aos8/show-ap-active.json"),
		"show ap bss-table ap-name lab-ap-315":   fixture(t, "aos8/show-ap-bss-table.json"),
		"show ap association ap-name lab-ap-315": fixture(t, "aos8/show-ap-association.json"),
	}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method != http.MethodGet {
			f.nonGET = append(f.nonGET, r.Method+" "+r.URL.Path)
		}
		authed := func() bool {
			ck, err := r.Cookie("SESSION")
			return err == nil && f.uids[ck.Value] && r.URL.Query().Get("UIDARUBA") == ck.Value
		}
		switch r.URL.Path {
		case "/v1/api/login":
			r.ParseForm()
			if r.PostForm.Get("username") != "admin" || r.PostForm.Get("password") != "pw" {
				w.Write([]byte(`{"_global_result": {"status":"1", "status_str": "Unauthorized request, authentication failed"}}`))
				return
			}
			f.logins++
			uid := "uid-" + strings.Repeat("x", f.logins)
			f.uids[uid] = true
			http.SetCookie(w, &http.Cookie{Name: "SESSION", Value: uid})
			w.Write([]byte(`{"_global_result": {"status": "0", "status_str": "You've logged in successfully.", "UIDARUBA": "` + uid + `"}}`))
		case "/v1/api/logout":
			if ck, err := r.Cookie("SESSION"); err == nil {
				delete(f.uids, ck.Value)
			}
			f.logouts++
			w.Write([]byte(`{"_global_result": {"status": "0", "status_str": "You've been logged out successfully.", "UIDARUBA": "(null)"}}`))
		case "/v1/configuration/showcommand":
			if !authed() {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			cmd := r.URL.Query().Get("command")
			f.commands = append(f.commands, cmd)
			if b, ok := f.replies[cmd]; ok {
				w.Write(b)
				return
			}
			w.Write([]byte(`{"_data": ["% Invalid input"]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func aos8Reader(t *testing.T, url string) *AOS8Reader {
	t.Helper()
	c, err := NewAOS8Client(Options{BaseURL: url, Username: "admin", Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	return &AOS8Reader{Client: c, APName: "lab-ap-315"}
}

func TestAOS8ReaderPassesTheConnectorSuite(t *testing.T) {
	_, srv := newFakeAOS8(t)
	conformance.RunAP(t, func(t *testing.T) connector.APReader { return aos8Reader(t, srv.URL) })
}

func TestAOS8SnapshotIsWhatTheControllerReported(t *testing.T) {
	f, srv := newFakeAOS8(t)
	r := aos8Reader(t, srv.URL)
	ctx := context.Background()
	id, err := r.Identify(ctx)
	if err != nil || id.Model != "AP-315" || strings.Join(id.Bands, ",") != "2.4,5" {
		t.Fatalf("identity %+v err %v", id, err)
	}
	s, err := r.Fetch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if up, _ := s.UptimeSec.Get(); up != 2*86400+11*3600+5*60+44 {
		t.Errorf("uptime %d", up)
	}
	r5, r24 := radio(t, s, "5"), radio(t, s, "2.4")
	for name, got := range map[string][2]int{
		"5 channel": {mustInt(r5.Channel), 36}, "5 width": {mustInt(r5.WidthMHz), 80}, "5 eirp": {mustInt(r5.TxPowerDBm), 18}, "5 clients": {mustInt(r5.NumClients), 1},
		"2.4 channel": {mustInt(r24.Channel), 6}, "2.4 width": {mustInt(r24.WidthMHz), 20}, "2.4 eirp": {mustInt(r24.TxPowerDBm), 12},
	} {
		if got[0] != got[1] {
			t.Errorf("%s = %d, want %d", name, got[0], got[1])
		}
	}
	if r5.NoiseFloorDBm.Known() || r5.UtilAllPct.Known() {
		t.Error("the commands read give no noise floor or utilisation: they must stay unavailable")
	}
	if len(s.WLANs) != 2 || s.WLANs[0].SSID != "lab-net" || s.WLANs[0].BSSIDs["5"] != "02:00:00:00:04:10" || s.WLANs[0].BSSIDs["2.4"] != "02:00:00:00:04:00" {
		t.Errorf("wlans %+v", s.WLANs)
	}
	// the third association has no "A" flag: it is not a current client
	if len(s.Clients) != 2 {
		t.Fatalf("clients %+v", s.Clients)
	}
	c := s.Clients[0]
	if c.MAC != "02:00:00:00:05:01" || c.Band != "5" || c.BSSID != "02:00:00:00:04:10" || c.Proto != "ac" || mustInt(c.VLAN) != 130 || mustInt(c.Channel) != 36 {
		t.Errorf("client 0 %+v", c)
	}
	if up, _ := c.UptimeSec.Get(); up != 7*60+51 || !c.AssocTime.Equal(s.ObservedAt.Add(-471e9)) {
		t.Errorf("assoc time %d %v", up, c.AssocTime)
	}
	if c.RSSI.Known() || c.SNR.Known() {
		t.Error("no signal is read for a client: it must stay unavailable")
	}
	if s.Clients[1].Proto != "n" || s.Clients[1].Band != "2.4" {
		t.Errorf("client 1 %+v", s.Clients[1])
	}

	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.logins != 1 || f.logouts != 1 || len(f.uids) != 0 {
		t.Errorf("logins %d logouts %d live %d", f.logins, f.logouts, len(f.uids))
	}
	if len(f.nonGET) != 1 || f.nonGET[0] != "POST /v1/api/login" {
		t.Errorf("non-GET requests: %v", f.nonGET)
	}
	for _, c := range f.commands {
		if !strings.HasSuffix(c, " ap-name lab-ap-315") {
			t.Errorf("command %q is not scoped to the one AP", c)
		}
	}
}

func mustInt(o model.Optional[int]) int { v, _ := o.Get(); return v }

func TestAOS8BandFromThePhyColumnBefore89(t *testing.T) {
	f, srv := newFakeAOS8(t)
	f.replies["show ap bss-table ap-name lab-ap-315"] = fixture(t, "aos8/show-ap-bss-table.pre-8.9.json")
	s, err := aos8Reader(t, srv.URL).Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if mustInt(radio(t, s, "5").Channel) != 36 || mustInt(radio(t, s, "5").WidthMHz) != 80 || mustInt(radio(t, s, "2.4").Channel) != 6 || mustInt(radio(t, s, "2.4").TxPowerDBm) != 19 {
		t.Errorf("radios %+v", s.Radios)
	}
}

func TestAOS8ExpiredSessionAndFailures(t *testing.T) {
	f, srv := newFakeAOS8(t)
	ctx := context.Background()
	r := aos8Reader(t, srv.URL)
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.uids = map[string]bool{}
	f.mu.Unlock()
	if _, err := r.Fetch(ctx); err != nil || r.Client.Logins() != 2 {
		t.Fatalf("after expiry: err %v logins %d", err, r.Client.Logins())
	}

	r = aos8Reader(t, srv.URL)
	r.APName = "not-there"
	if _, err := r.Fetch(ctx); err == nil {
		t.Fatal("an AP the controller does not list must be an error")
	}
	r.APName = "x | include y"
	if _, err := r.Fetch(ctx); err == nil {
		t.Fatal("a name that is not a plain AP name must be refused")
	}
	c, _ := NewAOS8Client(Options{BaseURL: srv.URL, Username: "admin", Password: "no"})
	if _, err := (&AOS8Reader{Client: c, APName: "lab-ap-315"}).Fetch(ctx); err == nil {
		t.Fatal("a failed login must be an error")
	}
}

func TestParseChannel(t *testing.T) {
	for in, want := range map[string][2]int{"36": {36, 20}, "44+": {44, 40}, "40-": {40, 40}, "149E": {149, 80}, "37S": {37, 160}, "52E*": {52, 80}} {
		ch, w, ok := ParseChannel(in)
		if !ok || ch != want[0] || w != want[1] {
			t.Errorf("%q = %d/%d %v", in, ch, w, ok)
		}
	}
	for _, in := range []string{"", "-", "AM", "36E+149E", "0"} {
		if _, _, ok := ParseChannel(in); ok {
			t.Errorf("%q must not parse", in)
		}
	}
}

func TestParseTablesKeepsEmptyCellsAndSpacesInTheirColumn(t *testing.T) {
	text := "junk before\n\nClient List\n-----------\nName  IP Address  Auth Method\n----  ----------  -----------\n      192.0.2.1   MAC Address\nhost  192.0.2.2\n\nNumber of Clients :2\n"
	ts := parseTables(text)
	if len(ts) != 1 || ts[0].Title != "Client List" || len(ts[0].Rows) != 2 {
		t.Fatalf("%+v", ts)
	}
	if r := ts[0].Rows[0]; r[0] != "" || r[1] != "192.0.2.1" || r[2] != "MAC Address" {
		t.Errorf("row 0 %q", r)
	}
	if r := ts[0].Rows[1]; r[0] != "host" || r[2] != "" {
		t.Errorf("row 1 %q", r)
	}
}

// What probe-shape prints for an Instant reply must carry the structure the
// parsers depend on and none of the values.
func TestTextShapeHasStructureAndNoValues(t *testing.T) {
	var all []string
	for _, f := range []string{"show-aps", "show-stats-ap", "show-clients", "show-client-debug", "show-network", "show-version"} {
		var r showReply
		if err := json.Unmarshal(fixture(t, "instant/"+f+".json"), &r); err != nil {
			t.Fatal(err)
		}
		all = append(all, TextShape(r.Output, false)...)
	}
	all = append(all, TextShape("per-ap-settings 02:00:00:00:09:01\n hostname lab-ap-315\n ip-address 192.0.2.10 255.255.255.0 192.0.2.1 192.0.2.2 \"\"\n a-channel 0 0\n g-channel 11 18\nwlan ssid-profile lab-net\n wpa-passphrase 0123456789abcdef0123456789abcdef\n", true)...)
	if rows := TextShape("lab-ap-315 192.0.2.10 access\nlaptop-one on lab-net\n", false); len(rows) != 1 || rows[0] != "2 other line(s), not shown" {
		t.Errorf("unparsed lines must only be counted: %q", rows)
	}
	got := strings.Join(all, "\n")
	for _, want := range []string{`table "2 Access Points": 2 row(s)`, "radio0 Channel", `key "5.0 GHz Channel"`, `table "Client List": 3 row(s)`, "| BSSID |",
		"line a-channel 0 0", "line g-channel 11 18", "line per-ap-settings <arg>", "line wpa-passphrase <arg>", "line hostname <arg>"} {
		if !strings.Contains(got, want) {
			t.Errorf("shape lacks %q", want)
		}
	}
	for _, leak := range []string{"02:00:00", "192.0.2", "lab-ap-315", "lab-net", "lab-guest", "laptop-one", "SYNTHETIC01", "0123456789abcdef", "149E", "employee"} {
		if strings.Contains(got, leak) {
			t.Errorf("shape leaks %q:\n%s", leak, got)
		}
	}
}

func TestProbeAllowlist(t *testing.T) {
	for typ, cmds := range map[string][]string{
		"aruba-instant": {"show aps", "show running-config", "show stats ap 192.0.2.10", "show network lab-net"},
		"aruba-aos8":    {"show ap active ap-name x", "show ap bss-table", "show ap database", "show ap radio-summary", "show version"},
	} {
		for _, c := range cmds {
			if !ProbeAllowed(typ, c) {
				t.Errorf("%s: %q must be allowed", typ, c)
			}
		}
	}
	for _, c := range []string{"reload", "show tech-support", "show aps | include x", "write memory", "show apsx", "copy running-config tftp"} {
		if ProbeAllowed("aruba-instant", c) || ProbeAllowed("aruba-aos8", c) {
			t.Errorf("%q must be refused", c)
		}
	}
}

// The shapes a real controller returned (VMC 8.13.3.2, no access points,
// docs/11 2026-12-11): an empty table is its title with an empty list beside
// _meta and _data; a command naming an AP that does not exist answers the same
// empty table, not an error; show version is an object with _data only.
func TestAOS8EmptyControllerIsAnErrorNotASnapshot(t *testing.T) {
	f, srv := newFakeAOS8(t)
	empty := fixture(t, "aos8/show-ap-active.empty.json")
	f.replies["show ap active ap-name lab-ap-315"] = empty
	f.replies["show ap database"] = []byte(`{"AP Database": [], "_data": ["Total APs:0"], "_meta": ["Name"]}`)
	r := aos8Reader(t, srv.URL)
	ctx := context.Background()
	if _, err := r.Identify(ctx); err == nil || !strings.Contains(err.Error(), "lists no access point") {
		t.Fatalf("identify on an empty controller: %v", err)
	}
	if s, err := r.Fetch(ctx); err == nil {
		t.Fatalf("fetch on an empty controller returned a snapshot: %+v", s)
	}
	f.replies["show version"] = fixture(t, "aos8/show-version.json")
	rows, err := r.Client.Show(ctx, "show version")
	if err != nil || len(rows) != 0 {
		t.Fatalf("a reply with _data only must be no rows and no error: %v %v", rows, err)
	}
	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.logins != 1 || f.logouts != 1 {
		t.Errorf("a reader that fails must still log out: logins %d logouts %d", f.logins, f.logouts)
	}
}

// An access point that the controller lists as active but that broadcasts
// nothing (for example unlicensed: its BSS table is empty) is reported with no
// radios, no networks and no clients. Nothing is invented for it.
func TestAOS8ActiveAPWithNoBSSHasNoRadios(t *testing.T) {
	f, srv := newFakeAOS8(t)
	emptyBSS := []byte(`{"Aruba AP BSS Table": [], "_data": ["Num APs:0"], "_meta": ["bss", "ess"]}`)
	emptyAssoc := []byte(`{"Association Table": [], "_data": ["Num Clients:0"], "_meta": ["Name", "bssid", "mac"]}`)
	f.replies["show ap bss-table ap-name lab-ap-315"] = emptyBSS
	f.replies["show ap association ap-name lab-ap-315"] = emptyAssoc
	r := aos8Reader(t, srv.URL)
	ctx := context.Background()
	id, err := r.Identify(ctx)
	if err != nil || id.Model != "AP-315" || len(id.Bands) != 0 {
		t.Fatalf("identity %+v err %v: the model is known, the bands are not", id, err)
	}
	s, err := r.Fetch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Radios) != 0 || len(s.WLANs) != 0 || len(s.Clients) != 0 {
		t.Fatalf("radios %+v wlans %+v clients %+v", s.Radios, s.WLANs, s.Clients)
	}
	if s.Health != model.SourceOK || !s.UptimeSec.Known() {
		t.Errorf("the read itself succeeded: health %q uptime known %v", s.Health, s.UptimeSec.Known())
	}
}

// An access point the controller knows but does not list as active (seen on a
// Mobility Controller 8.13.3.2 while a joining AP-305 was upgrading its image,
// docs/11 2026-12-11: a row in show ap database, the active table empty) is
// identified from the database row and reported as not connected, with no
// radio, network or client.
func TestAOS8APInTheDatabaseButNotActive(t *testing.T) {
	f, srv := newFakeAOS8(t)
	f.replies["show ap active ap-name lab-ap-315"] = fixture(t, "aos8/show-ap-active.empty.json")
	f.replies["show ap database"] = fixture(t, "aos8/show-ap-database.inactive.json")
	r := aos8Reader(t, srv.URL)
	ctx := context.Background()
	id, err := r.Identify(ctx)
	if err != nil || id.Model != "AP-305" || len(id.Bands) != 0 {
		t.Fatalf("identity %+v err %v", id, err)
	}
	s, err := r.Fetch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if up, known := s.Connected.Get(); !known || up {
		t.Errorf("connected %v known %v, want known and false", up, known)
	}
	if len(s.Radios) != 0 || len(s.WLANs) != 0 || len(s.Clients) != 0 || s.UptimeSec.Known() {
		t.Fatalf("something was invented: %+v", s)
	}
	if len(s.Warnings) != 1 || !strings.Contains(s.Warnings[0], `"Upgrading"`) || !strings.Contains(s.Warnings[0], `"UI"`) {
		t.Errorf("warnings %v", s.Warnings)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.commands {
		if strings.HasPrefix(c, "show ap bss-table") || strings.HasPrefix(c, "show ap association") {
			t.Errorf("an inactive AP's radio tables were asked for: %q", c)
		}
	}
}

// Up on the controller but inactive (no network configured for it): the
// database Status is "Up 7m:13s" with flags "2I" and the active table is
// empty (Mobility Controller 8.13.3.2, docs/11 2026-12-12). The AP is
// connected, its uptime is the one in the Status cell, and it has no radios.
func TestAOS8APUpButInactive(t *testing.T) {
	f, srv := newFakeAOS8(t)
	f.replies["show ap active ap-name lab-ap-315"] = fixture(t, "aos8/show-ap-active.empty.json")
	f.replies["show ap database"] = bytes.ReplaceAll(bytes.ReplaceAll(fixture(t, "aos8/show-ap-database.inactive.json"),
		[]byte(`"Upgrading"`), []byte(`"Up 7m:13s"`)), []byte(`"UI"`), []byte(`"2I"`))
	s, err := aos8Reader(t, srv.URL).Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if up, known := s.Connected.Get(); !known || !up {
		t.Errorf("connected %v known %v, want known and true", up, known)
	}
	if d, ok := s.UptimeSec.Get(); !ok || d != 433 {
		t.Errorf("uptime %d known %v, want 433", d, ok)
	}
	if len(s.Radios) != 0 || len(s.WLANs) != 0 || len(s.Clients) != 0 {
		t.Fatalf("something was invented: %+v", s)
	}
}

// The rows a Mobility Controller 8.13.3.2 returned for an AP-305 with one
// 5 GHz network and its 2.4 GHz radio off by profile (docs/11 2026-12-12;
// identifiers replaced): the unused radio cells of the active table are null,
// and there is no BSS and so no radio for 2.4 GHz.
func TestAOS8ObservedAP305WithOneNetwork(t *testing.T) {
	f, srv := newFakeAOS8(t)
	f.replies["show ap active ap-name lab-ap-315"] = fixture(t, "aos8/show-ap-active.observed-305.json")
	f.replies["show ap bss-table ap-name lab-ap-315"] = fixture(t, "aos8/show-ap-bss-table.observed-305.json")
	f.replies["show ap association ap-name lab-ap-315"] = []byte(`{"Association Table": [], "_data": ["Num Clients:0"], "_meta": ["Name"]}`)
	r := aos8Reader(t, srv.URL)
	ctx := context.Background()
	id, err := r.Identify(ctx)
	if err != nil || id.Model != "AP-305" || strings.Join(id.Bands, ",") != "5" {
		t.Fatalf("identity %+v err %v", id, err)
	}
	s, err := r.Fetch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Radios) != 1 || len(s.Warnings) != 0 {
		t.Fatalf("radios %+v warnings %v", s.Radios, s.Warnings)
	}
	r5 := radio(t, s, "5")
	if mustInt(r5.Channel) != 116 || mustInt(r5.WidthMHz) != 80 || mustInt(r5.TxPowerDBm) != 9 || mustInt(r5.NumClients) != 0 || !r5.NumClients.Known() {
		t.Errorf("5 GHz radio %+v", r5)
	}
	if len(s.WLANs) != 1 || s.WLANs[0].SSID != "hpen-test-1" || s.WLANs[0].BSSIDs["5"] != "02:00:00:00:04:10" || len(s.WLANs[0].Bands) != 1 {
		t.Errorf("wlans %+v", s.WLANs)
	}
	if up, _ := s.UptimeSec.Get(); up != 17*60+40 {
		t.Errorf("uptime %d", up)
	}
	if c, _ := s.Connected.Get(); !c || len(s.Clients) != 0 {
		t.Errorf("connected %v clients %v", c, s.Clients)
	}
}
