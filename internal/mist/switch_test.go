package mist

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

const swMAC = "02:00:00:00:0c:01"

func layout() []model.PortSpec {
	var l []model.PortSpec
	for i := 1; i <= 24; i++ {
		l = append(l, model.PortSpec{NativeID: "1/1/" + itoa(i), Kind: model.KindAccess, CapableMbps: 10000})
	}
	for i := 25; i <= 28; i++ {
		l = append(l, model.PortSpec{NativeID: "1/1/" + itoa(i), Kind: model.KindUplink, CapableMbps: 25000})
	}
	return l
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func swPorts(t *testing.T) []SwitchPort {
	t.Helper()
	b, err := os.ReadFile("../../testdata/mist/switch-ports.synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Data struct {
			Results []SwitchPort `json:"results"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f.Data.Results
}

func swStats(t *testing.T) []SwitchStat {
	t.Helper()
	b, err := os.ReadFile("../../testdata/mist/switch-devices.synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Data []SwitchStat `json:"data"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f.Data
}

var t0 = time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)

func TestNormalizeSwitchMapsDocumentedFields(t *testing.T) {
	res, err := NormalizeSwitch(swStats(t), swPorts(t), swMAC, layout(), "mist-test", t0)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]model.Port{}
	for _, p := range res.Snapshot.Ports {
		by[p.NativeID] = p
	}
	if len(res.Snapshot.Ports) != 28 {
		t.Fatalf("ports = %d", len(res.Snapshot.Ports))
	}
	p1 := by["1/1/1"]
	if up, _ := p1.LinkUp.Get(); !up {
		t.Error("1/1/1 link")
	}
	if v, _ := p1.SpeedMbps.Get(); v != 10000 {
		t.Errorf("speed = %d", v)
	}
	if v, _ := p1.RxBytes.Get(); v != 123456789012 {
		t.Errorf("rx = %d", v)
	}
	if v, _ := p1.PoE.DrawnWatts.Get(); v != 23.1 {
		t.Errorf("poe draw = %v", v)
	}
	if s, _ := p1.PoE.Status.Get(); s != "delivering" {
		t.Errorf("poe status = %q", s)
	}
	// disabled => admin down; PoE disabled mapped
	if a, ok := by["1/1/4"].AdminUp.Get(); !ok || a {
		t.Error("1/1/4 is admin-down")
	}
	if s, _ := by["1/1/4"].PoE.Status.Get(); s != "disabled" {
		t.Errorf("1/1/4 poe = %q", s)
	}
	// a link-down port carries no speed; a known-zero counter stays zero
	if by["1/1/3"].SpeedMbps.Known() {
		t.Error("a link-down port must not carry a speed")
	}
	if v, ok := by["1/1/3"].TxBytes.Get(); !ok || v != 0 {
		t.Errorf("a reported zero is a KNOWN zero: %d %v", v, ok)
	}
	// ports Mist never reported are unavailable, not down
	for _, id := range []string{"1/1/23", "1/1/24"} {
		if by[id].LinkUp.Known() || by[id].AdminUp.Known() {
			t.Errorf("%s has no Mist record: state must be unavailable", id)
		}
	}
	if strings.Join(res.Unmatched, ",") != "1/1/23,1/1/24" || len(res.Warnings) != 1 {
		t.Errorf("unmatched=%v warnings=%v", res.Unmatched, res.Warnings)
	}
	if c, _ := res.Snapshot.Connected.Get(); !c {
		t.Error("status connected")
	}
	if res.Snapshot.DeviceLastSeen.IsZero() {
		t.Error("device last_seen must be carried")
	}
}

func TestNormalizeSwitchIgnoresOtherSwitchesAndNonLayoutPorts(t *testing.T) {
	res, _ := NormalizeSwitch(swStats(t), swPorts(t), swMAC, layout(), "t", t0)
	for _, p := range res.Snapshot.Ports {
		if p.NativeID == "lag2" || p.NativeID == "2/1/1" {
			t.Fatalf("non-layout record leaked into the snapshot: %s", p.NativeID)
		}
	}
	// the foreign record claimed 1/1/1 is down+disabled; ours is up
	for _, p := range res.Snapshot.Ports {
		if p.NativeID == "1/1/1" {
			if up, _ := p.LinkUp.Get(); !up {
				t.Fatal("another switch's record overwrote ours")
			}
		}
	}
}

func TestPoEStatusNeverGuessed(t *testing.T) {
	f, tr := false, true
	w := 3.5
	ports := swPorts(t)
	for i := range ports {
		if ports[i].PortID == "1/1/9" {
			ports[i].PoEOn, ports[i].PoEDisabled, ports[i].PowerDraw = &f, &f, &w
		}
	}
	_ = tr
	res, _ := NormalizeSwitch(swStats(t), ports, swMAC, layout(), "t", t0)
	for _, p := range res.Snapshot.Ports {
		if p.NativeID == "1/1/9" {
			if p.PoE == nil || p.PoE.Status.Known() {
				t.Fatalf("poe_on=false & not disabled could be searching/denied/absent: status must stay unavailable: %+v", p.PoE)
			}
			if v, _ := p.PoE.DrawnWatts.Get(); v != 3.5 {
				t.Errorf("draw %v", v)
			}
		}
	}
}

func TestSwitchNotFoundAndWrongNaming(t *testing.T) {
	if _, err := NormalizeSwitch(swStats(t), swPorts(t), "02:00:00:00:0c:99", layout(), "t", t0); !errors.Is(err, ErrSwitchNotFound) {
		t.Fatalf("got %v", err)
	}
	if _, err := NormalizeSwitch(nil, nil, swMAC, layout(), "t", t0); !errors.Is(err, ErrSwitchNotFound) {
		t.Fatalf("got %v", err)
	}
	// Juniper-style naming (what the vendor's own switch example uses)
	var juniper []SwitchPort
	for i := 0; i < 24; i++ {
		juniper = append(juniper, SwitchPort{PortID: "ge-0/0/" + itoa(i), MAC: "020000000c01"})
	}
	_, err := NormalizeSwitch(swStats(t), juniper, swMAC, layout(), "t", t0)
	if !errors.Is(err, ErrPortNaming) {
		t.Fatalf("mismatched naming must be refused, not guessed: %v", err)
	}
	if !strings.Contains(err.Error(), "ge-0/0/0") {
		t.Errorf("the error must show what Mist called its ports: %v", err)
	}
	if _, err := NormalizeSwitch(swStats(t), swPorts(t), "bad", layout(), "t", t0); err == nil {
		t.Error("bad MAC")
	}
}

func TestDisconnectedSwitchIsRecorded(t *testing.T) {
	st := swStats(t)
	d := "disconnected"
	st[0].Status = &d
	res, _ := NormalizeSwitch(st, swPorts(t), swMAC, layout(), "t", t0)
	if c, ok := res.Snapshot.Connected.Get(); !ok || c {
		t.Fatal("disconnected must map to a known false")
	}
}

// ---- client against a fake Mist ----

type fakeSW struct {
	srv    *httptest.Server
	mu     sync.Mutex
	hits   []string
	pages  int
	evilNx bool
}

func newFakeSW(t *testing.T, all []SwitchPort) *fakeSW {
	t.Helper()
	f := &fakeSW{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.hits = append(f.hits, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Token "+token {
			http.Error(w, "", 401)
			return
		}
		if r.URL.Path != "/api/v1/sites/"+site+"/stats/ports/search" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		start := 0
		if c := q.Get("search_after"); c != "" {
			for i := range all {
				if "after-"+all[i].PortID == c {
					start = i + 1
				}
			}
		}
		const size = 10
		end := start + size
		if end > len(all) {
			end = len(all)
		}
		page := map[string]any{"results": all[start:end], "total": len(all), "limit": size}
		if end < len(all) {
			host := f.srv.URL
			if f.evilNx {
				host = "http://attacker.invalid"
			}
			page["next"] = host + "/api/v1/sites/" + site + "/stats/ports/search?search_after=after-" + all[end-1].PortID
		}
		f.pages++
		json.NewEncoder(w).Encode(page)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func TestGetSwitchPortsFollowsCursorAndSendsTheRightQuery(t *testing.T) {
	f := newFakeSW(t, swPorts(t))
	c, _ := NewClient(Options{BaseURL: f.srv.URL, Token: token, SiteID: site})
	ports, err := c.GetSwitchPorts(context.Background(), "02:00:00:00:0C:01")
	if err != nil || len(ports) != 29 {
		t.Fatalf("got %d ports, %v", len(ports), err)
	}
	if f.pages != 3 {
		t.Errorf("pages = %d, want 3 (29 records, 10 per page)", f.pages)
	}
	q := f.hits[0]
	for _, want := range []string{"device_type=switch", "mac=020000000c01", "limit=100"} {
		if !strings.Contains(q, want) {
			t.Errorf("first query %q lacks %q (Mist MACs are bare hex)", q, want)
		}
	}
	if !strings.Contains(f.hits[1], "search_after=after-") {
		t.Errorf("second page must carry the cursor: %q", f.hits[1])
	}
	for _, h := range f.hits {
		if !strings.HasPrefix(h, "GET ") {
			t.Fatalf("non-GET: %s", h)
		}
	}
}

func TestNextLinkCannotRedirectTheToken(t *testing.T) {
	var leaked sync.Mutex
	var hit bool
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Lock()
		hit = true
		leaked.Unlock()
	}))
	defer evil.Close()
	f := newFakeSW(t, swPorts(t))
	f.evilNx = true // every `next` points at a hostile host
	c, _ := NewClient(Options{BaseURL: f.srv.URL, Token: token, SiteID: site})
	ports, err := c.GetSwitchPorts(context.Background(), swMAC)
	if err != nil || len(ports) != 29 {
		t.Fatalf("paging uses only the cursor value from `next`: %d %v", len(ports), err)
	}
	leaked.Lock()
	defer leaked.Unlock()
	if hit {
		t.Fatal("the token was sent to a host taken from a `next` link")
	}
	for _, h := range f.hits {
		if strings.Contains(h, "attacker") {
			t.Fatal("hostile next link was followed")
		}
	}
}

func TestPortsPagingIsBoundedAndStopsOnRepeatedCursor(t *testing.T) {
	// a server that always returns the same cursor must not loop forever
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]any{{"port_id": "1/1/1"}},
			"next":    "http://x/api/v1/sites/" + site + "/stats/ports/search?search_after=same",
		})
	}))
	defer srv.Close()
	c, _ := NewClient(Options{BaseURL: srv.URL, Token: token, SiteID: site})
	if _, err := c.GetSwitchPorts(context.Background(), swMAC); err != nil {
		t.Fatal(err)
	}
	if calls > 3 {
		t.Fatalf("repeated cursor must end paging, made %d calls", calls)
	}
	if _, err := c.GetSwitchPorts(context.Background(), "nope"); err == nil {
		t.Error("bad MAC must be rejected before any request")
	}
}

func TestGetSwitchStatsUsesTypeSwitch(t *testing.T) {
	var q string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q = r.URL.RawQuery
		json.NewEncoder(w).Encode(swStats(t))
	}))
	defer srv.Close()
	c, _ := NewClient(Options{BaseURL: srv.URL, Token: token, SiteID: site})
	got, err := c.GetSwitchStats(context.Background())
	if err != nil || len(got) != 1 || !strings.Contains(q, "type=switch") {
		t.Fatalf("%v %q %v", got, q, err)
	}
}
