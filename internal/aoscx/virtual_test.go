package aoscx

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// Findings of the first run against a virtual AOS-CX switch (docs/11,
// 2026-12-11). The replies here are fakes with the shape that image was then
// read to send: "searching" ports, an empty chassis poe_power, an interface
// "ubt" of type "ubt", a port with transmit counters only.

func searching() PoEInterface {
	var p PoEInterface
	json.Unmarshal([]byte(`{"measurements":{"power_drawn":0},"status":{"port":{"powering_status":"searching"}}}`), &p)
	return p
}

// A switch whose ports answer PoE reads but whose chassis has no PoE power to
// give, and which powers nothing, has no PoE: no port reports a PoE state.
func TestNoPoEHardwareIsUnavailableNotSearching(t *testing.T) {
	for name, c := range map[string]struct {
		chassis    map[string]any
		delivering bool
		wantPoE    bool
	}{
		"no poe_power on the chassis":           {chassis: map[string]any{}, wantPoE: false},
		"a zero budget":                         {chassis: map[string]any{"poe_power": map[string]any{"available_power": 0}}, wantPoE: false},
		"a budget, nothing plugged in":          {chassis: map[string]any{"poe_power": map[string]any{"available_power": 370}}, wantPoE: true},
		"no budget reported but a port powered": {chassis: map[string]any{}, delivering: true, wantPoE: true},
		"the chassis cannot be read":            {chassis: nil, wantPoE: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSwitch(t)
			f.chassis = c.chassis
			for port := range f.raw.PoE {
				f.raw.PoE[port] = searching()
			}
			if c.delivering {
				var p PoEInterface
				json.Unmarshal([]byte(`{"measurements":{"power_drawn":4.2},"status":{"port":{"powering_status":"delivering"}}}`), &p)
				f.raw.PoE["1/1/2"] = p
			}
			s := f.session(t)
			res, err := s.FetchSwitch(context.Background(), Layout24SR10(), "t", at)
			if err != nil {
				t.Fatal(err)
			}
			if res.NoPoE == c.wantPoE {
				t.Errorf("NoPoE = %v", res.NoPoE)
			}
			for _, p := range res.Snapshot.Ports {
				if p.NativeID != "1/1/1" {
					continue
				}
				if (p.PoE != nil) != c.wantPoE {
					t.Errorf("1/1/1 PoE = %+v, want reported=%v", p.PoE, c.wantPoE)
				}
				if p.PoE != nil {
					if st, _ := p.PoE.Status.Get(); st != "searching" {
						t.Errorf("status %q", st)
					}
				}
			}
			got, err := s.ProbePoE(context.Background(), Layout24SR10())
			if err != nil || got != c.wantPoE {
				t.Errorf("ProbePoE = %v, %v; want %v", got, err, c.wantPoE)
			}
		})
	}
}

// An interface that is neither a port nor named lagN (the virtual switch lists
// one called "ubt") is never a link aggregation group and never holds
// addresses, even if it lists member interfaces and the MAC table names it.
func TestANonPortInterfaceIsNeverAnAggregate(t *testing.T) {
	f := newSwitch(t)
	f.raw.Interfaces["ubt"] = Interface{Type: "ubt", Interfaces: []byte(`["/rest/v10.18/system/interfaces/1%2F1%2F3"]`)}
	f.vlans = map[int]map[string]any{10: {
		"dynamic,02:aa:bb:cc:00:21": map[string]any{"mac_addr": "02:aa:bb:cc:00:21", "from": "dynamic", "port": "/rest/v10.18/system/interfaces/ubt"},
	}}
	s := f.session(t)
	res, err := s.FetchSwitch(context.Background(), Layout24SR10(), "t", at)
	if err != nil {
		t.Fatal(err)
	}
	ci, err := s.FetchClients(context.Background(), Layout24SR10())
	if err != nil {
		t.Fatal(err)
	}
	snap := res.Snapshot
	ci.Apply(&snap)
	if len(snap.Aggregates) != 0 || len(snap.MACs) != 0 {
		t.Fatalf("aggregates %+v, MACs %+v", snap.Aggregates, snap.MACs)
	}
	for _, p := range snap.Ports {
		if p.NativeID == "ubt" {
			t.Fatal("ubt is in the port list")
		}
	}
	found := false
	for _, u := range res.Unmapped {
		found = found || u == "ubt"
	}
	if !found {
		t.Errorf("ubt must be listed as outside the layout, not dropped: %v", res.Unmapped)
	}
	if up := DetectUplinks(Layout24SR10(), map[string]PortConfig{"ubt": {Members: []string{"1/1/3"}, VLANMode: "native-untagged", Trunks: []int{10}}}); contains(up, "ubt") || contains(up, "1/1/3") {
		t.Errorf("ubt or its member taken for an uplink: %v", up)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// A port that is up and reports one byte counter but not the other: the
// missing one is unavailable, and so is its rate. Neither is zero.
func TestAMissingCounterOfAnUpPortIsUnavailable(t *testing.T) {
	var in Interface
	if err := json.Unmarshal([]byte(`{"type":"system","link_state":"up","statistics":{"tx_bytes":42},"rate_statistics":{"tx_bytes_per_second":3}}`), &in); err != nil {
		t.Fatal(err)
	}
	res := Normalize(RawObservation{Interfaces: map[string]Interface{"1/1/4": in}}, []PortSpec{{NativeID: "1/1/4", Kind: model.KindAccess}}, "t", "t", time.Now())
	p := res.Snapshot.Ports[0]
	if up, _ := p.LinkUp.Get(); !up {
		t.Fatal("link")
	}
	if p.RxBytes.Known() || p.RxBps.Known() || p.RxPackets.Known() {
		t.Errorf("rx: %+v %+v", p.RxBytes, p.RxBps)
	}
	if v, ok := p.TxBytes.Get(); !ok || v != 42 {
		t.Errorf("tx: %+v", p.TxBytes)
	}
}

func TestLayoutSummaryNamesNoModel(t *testing.T) {
	got := LayoutSummary([]PortSpec{{NativeID: "1/1/1", Kind: model.KindAccess}, {NativeID: "1/1/2", Kind: model.KindUplink}, {NativeID: "1/1/3", Kind: model.KindUplink}}, LayoutReport{})
	if got != "the switch reports all 3 ports of the layout in use (1 access, 2 uplink-class) and no physical port outside it" {
		t.Fatal(got)
	}
}

// What the reader has to say about the PoE budget is logged when it changes,
// not on every poll: a switch without PoE has no budget at any poll.
func TestPoEBudgetIsNotLoggedOnEveryPoll(t *testing.T) {
	polls := func(t *testing.T, f *fakeSwitch, n int) string {
		t.Helper()
		var buf bytes.Buffer
		log.SetOutput(&buf)
		defer log.SetOutput(os.Stderr)
		r := NewReader(f.session(t))
		defer r.Close(context.Background())
		for i := 0; i < n; i++ {
			if _, err := r.Fetch(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		return buf.String()
	}
	t.Run("ports answer, no PoE power: the no-PoE note once, nothing about the budget", func(t *testing.T) {
		f := newSwitch(t)
		f.chassis = map[string]any{"poe_power": map[string]any{}}
		for port := range f.raw.PoE {
			f.raw.PoE[port] = searching()
		}
		out := polls(t, f, 3)
		if strings.Count(out, "treated as having no PoE") != 1 || strings.Contains(out, "budget") {
			t.Errorf("log:\n%s", out)
		}
	})
	t.Run("no PoE port at all and no budget: said once", func(t *testing.T) {
		f := newSwitch(t)
		f.chassis = map[string]any{}
		f.raw.PoE = map[string]PoEInterface{}
		if out := polls(t, f, 3); strings.Count(out, "reports no PoE power budget") != 1 {
			t.Errorf("log:\n%s", out)
		}
	})
	t.Run("a failed read: said once, and once more when it is read again", func(t *testing.T) {
		f := newSwitch(t) // no chassis resource: 404
		var buf bytes.Buffer
		log.SetOutput(&buf)
		defer log.SetOutput(os.Stderr)
		r := NewReader(f.session(t))
		defer r.Close(context.Background())
		for i := 0; i < 3; i++ {
			if i == 2 {
				f.mu.Lock()
				f.chassis = map[string]any{"poe_power": map[string]any{"available_power": 370}}
				f.mu.Unlock()
			}
			snap, err := r.Fetch(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if w, ok := snap.PoEBudgetW.Get(); ok != (i == 2) || (ok && w != 370) {
				t.Errorf("poll %d: budget %v %v", i, w, ok)
			}
		}
		if out := buf.String(); strings.Count(out, "PoE budget not read") != 1 || strings.Count(out, "the PoE budget is read again") != 1 {
			t.Errorf("log:\n%s", out)
		}
	})
}
