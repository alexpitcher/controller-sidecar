package mist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

const (
	apMAC = "5c5b358e6fea" // the AP the official client example is attached to
	token = "TOKEN-do-not-leak-1234"
	site  = "96c348a9-d6d7-4732-b4f5-23350a2843cd"
)

func loadFixture[T any](t *testing.T, name string) []T {
	t.Helper()
	b, err := os.ReadFile("../../testdata/mist/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Data []T `json:"data"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f.Data
}

// officialAP is the vendor's AP example, re-keyed to the MAC the official client
// example references so the two fixtures describe one AP.
func officialAP(t *testing.T) APStat {
	ap := loadFixture[APStat](t, "ap-device-stats.example.json")[0]
	ap.MAC = apMAC
	return ap
}

func TestNormalizeOfficialExample(t *testing.T) {
	ap := officialAP(t)
	clients := loadFixture[WirelessClient](t, "wireless-clients.example.json")
	last := time.Unix(int64(*clients[0].LastSeen), 0)
	snap, err := NormalizeAP([]APStat{ap}, clients, "5C:5B:35:8E:6F:EA", "mist-test", last.Add(30*time.Second), NormalizeOptions{MaxClientAge: 10 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := snap.Connected.Get(); !c {
		t.Error("status connected must map to Connected=true")
	}
	if u, _ := snap.UptimeSec.Get(); u != 1593120 {
		t.Errorf("uptime = %d", u)
	}
	if len(snap.Radios) != 2 || snap.Radios[0].Band != "2.4" || snap.Radios[1].Band != "5" {
		t.Fatalf("radios: %+v", snap.Radios)
	}
	r24, r5 := snap.Radios[0], snap.Radios[1]
	if ch, _ := r24.Channel.Get(); ch != 11 {
		t.Errorf("2.4 channel = %d", ch)
	}
	if w, _ := r5.WidthMHz.Get(); w != 40 {
		t.Errorf("5 GHz width = %d", w)
	}
	if p, _ := r5.TxPowerDBm.Get(); p != 17 {
		t.Errorf("5 GHz power = %d", p)
	}
	if n, _ := r5.NumClients.Get(); n != 1 {
		t.Errorf("5 GHz clients = %d", n)
	}
	if len(snap.Clients) != 1 {
		t.Fatalf("clients = %d", len(snap.Clients))
	}
	c := snap.Clients[0]
	if c.MAC != "da:db:fc:12:34:56" || c.Band != "5" || c.BSSID != "5c:5b:35:82:98:f2" || c.SSID == "" {
		t.Errorf("client: %+v", c)
	}
	if r, _ := c.RSSI.Get(); r != -39 {
		t.Errorf("rssi = %v", r)
	}
	if c.Hostname != "" {
		t.Error("real client names must be off by default")
	}
	if len(snap.Warnings) != 0 {
		t.Errorf("warnings: %v", snap.Warnings)
	}
}

func TestClientAttributionAndAge(t *testing.T) {
	ap := officialAP(t)
	mine := loadFixture[WirelessClient](t, "wireless-clients.example.json")[0]
	other := mine
	other.MAC, other.APMAC = "aabbccddeeff", "5c5b35000001"
	wired := WirelessClient{MAC: "112233445566"} // no ap_mac: wired client
	last := time.Unix(int64(*mine.LastSeen), 0)

	snap, _ := NormalizeAP([]APStat{ap}, []WirelessClient{other, wired, mine}, apMAC, "t", last, NormalizeOptions{})
	if len(snap.Clients) != 1 || snap.Clients[0].MAC != "da:db:fc:12:34:56" {
		t.Fatalf("only this AP's clients may be reported: %+v", snap.Clients)
	}
	// stale client record
	snap, _ = NormalizeAP([]APStat{ap}, []WirelessClient{mine}, apMAC, "t", last.Add(time.Hour), NormalizeOptions{MaxClientAge: 10 * time.Minute})
	if len(snap.Clients) != 0 {
		t.Fatal("a client last seen an hour ago must be dropped")
	}
	// names only on opt-in
	snap, _ = NormalizeAP([]APStat{ap}, []WirelessClient{mine}, apMAC, "t", last, NormalizeOptions{IncludeNames: true})
	if snap.Clients[0].Hostname == "" {
		t.Fatal("IncludeNames must copy hostnames")
	}
}

func TestAPNotFoundIsAnErrorNotADownAP(t *testing.T) {
	ap := officialAP(t)
	if _, err := NormalizeAP([]APStat{ap}, nil, "5c5b35000099", "t", time.Now(), NormalizeOptions{}); !errors.Is(err, ErrAPNotFound) {
		t.Fatalf("got %v", err)
	}
	if _, err := NormalizeAP(nil, nil, apMAC, "t", time.Now(), NormalizeOptions{}); !errors.Is(err, ErrAPNotFound) {
		t.Fatalf("empty list: %v", err)
	}
}

func TestRadioBandComesFromUsageNotKeyName(t *testing.T) {
	five, five2, six := "5", "5", "6"
	ap := APStat{MAC: apMAC, RadioStat: &RadioStats{
		Band24: &RadioStat{Usage: &five}, // AP47 5/5/6 plan: the "band_24" slot runs 5 GHz
		Band5:  &RadioStat{Usage: &five2},
		Band6:  &RadioStat{Usage: &six},
	}}
	snap, _ := NormalizeAP([]APStat{ap}, nil, apMAC, "t", time.Now(), NormalizeOptions{})
	if len(snap.Radios) != 3 || snap.Radios[0].Band != "5" || snap.Radios[2].Band != "6" {
		t.Fatalf("radios: %+v", snap.Radios)
	}
	if len(snap.Warnings) != 1 || !strings.Contains(snap.Warnings[0], "cannot represent") {
		t.Fatalf("a 5/5/6 AP must warn that the E7 persona cannot represent it: %v", snap.Warnings)
	}
	// no usage: excluded and said so, never guessed from the key
	ap = APStat{MAC: apMAC, RadioStat: &RadioStats{Band5: &RadioStat{}}}
	snap, _ = NormalizeAP([]APStat{ap}, nil, apMAC, "t", time.Now(), NormalizeOptions{})
	if len(snap.Radios) != 0 || len(snap.Warnings) != 1 {
		t.Fatalf("%+v", snap)
	}
}

func TestNullsStayUnavailable(t *testing.T) {
	ap := APStat{MAC: apMAC}
	snap, _ := NormalizeAP([]APStat{ap}, nil, apMAC, "t", time.Now(), NormalizeOptions{})
	if snap.Connected.Known() || snap.UptimeSec.Known() {
		t.Fatal("absent fields must not become false/0")
	}
	odd := "rebooting"
	ap.Status = &odd
	snap, _ = NormalizeAP([]APStat{ap}, nil, apMAC, "t", time.Now(), NormalizeOptions{})
	if snap.Connected.Known() {
		t.Fatal("an unrecognised status string must stay unavailable")
	}
	disc := "disconnected"
	ap.Status = &disc
	snap, _ = NormalizeAP([]APStat{ap}, nil, apMAC, "t", time.Now(), NormalizeOptions{})
	if c, ok := snap.Connected.Get(); !ok || c {
		t.Fatal("disconnected is a known false")
	}
}

// ---- client against a fake Mist server ----

type fakeMist struct {
	srv       *httptest.Server
	calls     atomic.Int64
	methods   []string
	apTotal   int
	status    int
	retry     string
	lastQuery atomic.Value
}

func newFake(t *testing.T) *fakeMist {
	t.Helper()
	f := &fakeMist{apTotal: 250}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		f.methods = append(f.methods, r.Method)
		f.lastQuery.Store(r.URL.RawQuery)
		if r.Header.Get("Authorization") != "Token "+token {
			http.Error(w, "", http.StatusUnauthorized)
			return
		}
		if f.status != 0 {
			if f.retry != "" {
				w.Header().Set("Retry-After", f.retry)
			}
			http.Error(w, "", f.status)
			return
		}
		switch r.URL.Path {
		case "/api/v1/sites/" + site + "/stats/devices":
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			var out []map[string]any
			for i := (page - 1) * limit; i < page*limit && i < f.apTotal; i++ {
				out = append(out, map[string]any{"mac": fmt.Sprintf("5c5b35%06x", i), "type": "ap"})
			}
			json.NewEncoder(w).Encode(out)
		case "/api/v1/sites/" + site + "/stats/clients":
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			out := make([]map[string]any, 0, limit)
			for i := 0; i < 3; i++ {
				out = append(out, map[string]any{"mac": fmt.Sprintf("aa00000000%02x", i), "ap_mac": apMAC})
			}
			json.NewEncoder(w).Encode(out)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMist) client(t *testing.T) *Client {
	t.Helper()
	c, err := NewClient(Options{BaseURL: f.srv.URL, Token: token, SiteID: site})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPagingFollowsPagesUntilShortPage(t *testing.T) {
	f := newFake(t)
	aps, err := f.client(t).GetAPStats(context.Background())
	if err != nil || len(aps) != 250 {
		t.Fatalf("got %d, %v", len(aps), err)
	}
	if f.calls.Load() != 3 {
		t.Errorf("calls = %d, want 3 pages", f.calls.Load())
	}
	q, _ := f.lastQuery.Load().(string)
	if !strings.Contains(q, "type=ap") || !strings.Contains(q, "page=3") || !strings.Contains(q, "limit=100") {
		t.Errorf("last query %q", q)
	}
	for _, m := range f.methods {
		if m != "GET" {
			t.Fatalf("non-GET %s sent", m)
		}
	}
}

func TestPagingIsBounded(t *testing.T) {
	f := newFake(t)
	f.apTotal = 1_000_000 // a server that never gives a short page
	_, err := f.client(t).GetAPStats(context.Background())
	if err == nil || f.calls.Load() != MaxPages {
		t.Fatalf("calls=%d err=%v: paging must stop at MaxPages", f.calls.Load(), err)
	}
}

func TestRateLimitedReturnsTypedErrorWithoutRetrying(t *testing.T) {
	f := newFake(t)
	f.status, f.retry = http.StatusTooManyRequests, "120"
	_, err := f.client(t).GetAPStats(context.Background())
	var rl *RateLimitedError
	if !errors.As(err, &rl) || rl.RetryAfter != 120*time.Second {
		t.Fatalf("got %v", err)
	}
	if f.calls.Load() != 1 {
		t.Fatalf("a 429 must not be retried inside the client (calls=%d)", f.calls.Load())
	}
	f.status, f.retry = http.StatusTooManyRequests, ""
	_, err = f.client(t).GetAPStats(context.Background())
	if !errors.As(err, &rl) || rl.RetryAfter != 0 {
		t.Fatalf("missing Retry-After must be reported as 0: %v", err)
	}
}

func TestAuthFailure(t *testing.T) {
	f := newFake(t)
	c, _ := NewClient(Options{BaseURL: f.srv.URL, Token: "wrong-token-value", SiteID: site})
	if _, err := c.GetAPStats(context.Background()); !errors.Is(err, ErrAuth) {
		t.Fatalf("got %v", err)
	}
}

func TestClientBudget(t *testing.T) {
	f := newFake(t)
	c, _ := NewClient(Options{BaseURL: f.srv.URL, Token: token, SiteID: site, HourlyBudget: 3})
	now := time.Now()
	c.now = func() time.Time { return now }
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := c.GetWirelessClients(ctx, "5m", 100); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.GetWirelessClients(ctx, "5m", 100); !errors.Is(err, ErrBudgetExhausted) {
		t.Fatalf("4th call must hit the budget: %v", err)
	}
	if f.calls.Load() != 3 || c.RequestsLastHour() != 3 {
		t.Fatalf("calls=%d used=%d", f.calls.Load(), c.RequestsLastHour())
	}
	now = now.Add(61 * time.Minute) // window rolls
	if _, err := c.GetWirelessClients(ctx, "5m", 100); err != nil {
		t.Fatalf("budget must recover after an hour: %v", err)
	}
	if _, err := NewClient(Options{BaseURL: f.srv.URL, Token: token, SiteID: site, HourlyBudget: 6000}); err == nil {
		t.Error("a budget above Mist's own 5000/hour limit is a config error")
	}
}

func TestClientsTruncationFlag(t *testing.T) {
	f := newFake(t)
	r, err := f.client(t).GetWirelessClients(context.Background(), "5m", 3)
	if err != nil || len(r.Clients) != 3 || !r.MaybeTruncated {
		t.Fatalf("%+v %v", r, err)
	}
	r, _ = f.client(t).GetWirelessClients(context.Background(), "5m", 1000)
	if r.MaybeTruncated {
		t.Fatal("not truncated")
	}
}

func TestTokenOnlyGoesToOfficialHosts(t *testing.T) {
	for _, base := range []string{
		"https://api.mist.com.evil.example", "https://example.invalid", "http://api.mist.com",
		"https://user:pw@api.mist.com", "https://mist.com", "ftp://api.mist.com",
	} {
		if _, err := NewClient(Options{BaseURL: base, Token: token, SiteID: site}); err == nil {
			t.Errorf("%s must be refused", base)
		}
	}
	for _, base := range []string{"https://api.mist.com", "https://api.eu.mist.com", "https://API.GC1.MIST.COM"} {
		if _, err := NewClient(Options{BaseURL: base, Token: token, SiteID: site}); err != nil {
			t.Errorf("%s must be accepted: %v", base, err)
		}
	}
}

func TestErrorsNeverContainTokenOrSiteID(t *testing.T) {
	f := newFake(t)
	c := f.client(t)
	f.srv.Close() // connection refused
	_, err := c.GetAPStats(context.Background())
	if err == nil {
		t.Fatal("expected failure")
	}
	for _, bad := range []string{token, site} {
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("error leaks %q: %v", bad, err)
		}
	}
	f2 := newFake(t)
	f2.status = http.StatusInternalServerError
	_, err = f2.client(t).GetAPStats(context.Background())
	if err == nil || strings.Contains(err.Error(), site) || strings.Contains(err.Error(), token) {
		t.Fatalf("HTTP error leaks identifiers: %v", err)
	}
}

func TestClientCannotWrite(t *testing.T) {
	f := newFake(t)
	c := f.client(t)
	req, _ := http.NewRequest("POST", f.srv.URL+"/api/v1/sites/"+site+"/devices", nil)
	if _, err := c.http.Do(req); !errors.Is(err, safety.ErrMutationBlocked) {
		t.Fatalf("POST must be blocked: %v", err)
	}
	if f.calls.Load() != 0 {
		t.Fatal("a write reached Mist")
	}
}

func TestNeverFollowsRedirects(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			leaked.Store(true)
		}
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) }))
	defer srv.Close()
	c, _ := NewClient(Options{BaseURL: srv.URL, Token: token, SiteID: site})
	if _, err := c.GetAPStats(context.Background()); err == nil {
		t.Fatal("redirect is not a valid reply")
	}
	if leaked.Load() {
		t.Fatal("the token followed a redirect")
	}
}

func TestSnapshotFreshness(t *testing.T) {
	s := model.APSnapshot{Health: model.SourceOK, ObservedAt: time.Now()}
	if !s.Fresh(time.Now(), time.Minute) || s.Fresh(time.Now().Add(time.Hour), time.Minute) {
		t.Fatal("freshness")
	}
}

func TestWiredPortsNormalized(t *testing.T) {
	ap := officialAP(t)
	snap, _ := NormalizeAP([]APStat{ap}, nil, apMAC, "t", time.Now(), NormalizeOptions{})
	if len(snap.Ports) < 1 || snap.Ports[0].Name != "eth0" {
		t.Fatalf("ports: %+v", snap.Ports)
	}
	if up, _ := snap.Ports[0].Up.Get(); !up {
		t.Error("eth0 up in the official example")
	}
	if sp, _ := snap.Ports[0].SpeedMbps.Get(); sp != 1000 {
		t.Errorf("eth0 speed = %d", sp)
	}
	// second port exists but carries no traffic: reported as given, not dropped
	for i := 1; i < len(snap.Ports); i++ {
		if snap.Ports[i].Name == "eth0" {
			t.Error("ports must be unique and ordered")
		}
	}
}

// Issue #2: the AP's current address is carried; anything that is not an IPv4 address is unavailable.
func TestNormalizeCarriesTheAPsAddress(t *testing.T) {
	ap := officialAP(t)
	for in, want := range map[string]string{"192.168.95.3": "192.168.95.3", " 10.0.0.9 ": "10.0.0.9", "": "", "0.0.0.0": "", "fe80::1": "", "n/a": ""} {
		ap.IP = in
		snap, err := NormalizeAP([]APStat{ap}, nil, apMAC, "t", time.Now(), NormalizeOptions{})
		if err != nil || snap.IP != want {
			t.Errorf("ip %q: got %q (%v), want %q", in, snap.IP, err, want)
		}
	}
	if officialAP(t).IP == "" {
		t.Error("the official example's ip must decode")
	}
}
