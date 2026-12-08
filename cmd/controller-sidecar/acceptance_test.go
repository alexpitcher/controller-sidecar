package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func accCfg(t *testing.T, sw *liveSwitch) *config.Config {
	t.Helper()
	p := writeLiveConfig(t, sw, "http://192.0.2.10:8080/inform")
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestAcceptanceRefusesWithoutAck(t *testing.T) {
	if err := acceptanceMain([]string{"-config", "x.yaml"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "ack-read-only-access") {
		t.Fatalf("%v", err)
	}
	if err := acceptanceMain(nil, &bytes.Buffer{}); err == nil {
		t.Fatal("-config is required")
	}
}

func TestWriteGuardNegativeControl(t *testing.T) {
	if err := writeGuardNegativeControl(); err != nil {
		t.Fatal(err)
	}
}

// The CX leg against the repo's fake switch: layout passes, counters are
// compared, only GET plus login/logout reach the switch.
func TestAcceptanceCXLegAgainstFakeSwitch(t *testing.T) {
	sw := newLiveSwitch(t)
	cfg := accCfg(t, sw)
	var out bytes.Buffer
	err := runAcceptance(context.Background(), cfg, accOpts{Legs: "aoscx,guard", Gap: 50 * time.Millisecond, ReportPath: filepath.Join(t.TempDir(), "r.json")}, &out)
	text := out.String()
	for _, want := range []string{"PASS  G1", "INFO  C3", "acceptance:", "results written"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	// the fake switch serves only 25 interfaces and frozen counters: the checks
	// must notice both rather than pass
	if !strings.Contains(text, "FAIL  C1 ") || !strings.Contains(text, "missing=[1/1/26 1/1/27 1/1/28]") || !strings.Contains(text, "FAIL  C1b") {
		t.Errorf("a switch with missing ports must fail the layout check:\n%s", text)
	}
	if err == nil || !strings.Contains(text, "FAIL  C4") {
		t.Errorf("frozen counters must fail C4:\n%s\n%v", text, err)
	}
	if bad := sw.nonGET(); len(bad) != 2 { // login + logout only
		t.Errorf("only login and logout may be non-GET: %v", bad)
	}
	for _, leak := range []string{"live-pw-123", "monitor"} {
		if strings.Contains(text, leak) {
			t.Errorf("output leaks %q", leak)
		}
	}
}

func TestAcceptanceExpectationsAndCounters(t *testing.T) {
	snap := func(link bool, rx int64, kind model.PortKind) model.SwitchSnapshot {
		return model.SwitchSnapshot{Ports: []model.Port{{NativeID: "1/1/25", Kind: kind, LinkUp: model.Some(link), SpeedMbps: model.Some[int64](10000), RxBytes: model.Some(rx), TxBytes: model.Some(rx)}}}
	}
	var res []CheckResult
	add := func(id string, s Status, f string, a ...any) {
		res = append(res, CheckResult{id, s, fmt.Sprintf(f, a...)})
	}
	portsExpect(snap(true, 1, model.KindUplink), accOpts{Uplinks: "1/1/25"}, "T", add)
	portsExpect(snap(false, 1, model.KindUplink), accOpts{Uplinks: "1/1/25"}, "T", add)
	portsExpect(snap(true, 1, model.KindAccess), accOpts{Uplinks: "1/1/25"}, "T", add)
	portsExpect(snap(true, 1, model.KindUplink), accOpts{Uplinks: "1/1/99"}, "T", add)
	want := []Status{Pass, Fail, Fail, Fail}
	for i, w := range want {
		if res[i].Status != w {
			t.Errorf("expectation %d: %+v", i, res[i])
		}
	}
	res = nil
	counterCheck("C", snap(true, 10, model.KindUplink), snap(true, 20, model.KindUplink), add)
	counterCheck("C", snap(true, 20, model.KindUplink), snap(true, 5, model.KindUplink), add)  // reset
	counterCheck("C", snap(true, 20, model.KindUplink), snap(true, 20, model.KindUplink), add) // frozen
	for i, w := range []Status{Pass, Fail, Fail} {
		if res[i].Status != w {
			t.Errorf("counter case %d: %+v", i, res[i])
		}
	}
}

func TestCrossCheckReportsDisagreementsAndIgnoresUnknown(t *testing.T) {
	p := func(id string, link model.Optional[bool], speed int64, poe string) model.Port {
		return model.Port{NativeID: id, LinkUp: link, SpeedMbps: model.Some(speed), PoE: &model.PoE{Status: model.Some(model.PoEStatus(poe))}}
	}
	cx := model.SwitchSnapshot{Ports: []model.Port{p("1/1/1", model.Some(true), 1000, "delivering"), p("1/1/2", model.Some(true), 1000, "searching"), p("1/1/3", model.None[bool](), 0, "searching"), p("1/1/4", model.Some(false), 0, "disabled")}}
	mw := model.SwitchSnapshot{Ports: []model.Port{p("1/1/1", model.Some(true), 1000, "delivering"), p("1/1/2", model.Some(true), 2500, "delivering"), p("1/1/3", model.Some(true), 1000, "x"), p("1/1/4", model.Some(true), 1000, "x")}}
	var res []CheckResult
	add := func(id string, s Status, f string, a ...any) {
		res = append(res, CheckResult{id, s, fmt.Sprintf(f, a...)})
	}
	crossCheck(cx, mw, add)
	d := res[0].Detail
	if res[0].Status != Fail || !strings.Contains(d, "1/1/2 speed cx=1000 mist=2500") || !strings.Contains(d, "1/1/4 link cx=false mist=true") || strings.Contains(d, "1/1/3") {
		t.Fatalf("%+v", res[0])
	}
	res = nil
	crossCheck(cx, cx, add)
	if res[0].Status != Pass {
		t.Fatalf("identical sources agree: %+v", res[0])
	}
}

// The AP leg against the vendor example payloads: the real AP47 reports three
// radios; the example AP's bands decide pass or fail, and no client MAC or
// name ever appears in the output.
func TestAcceptanceAPLeg(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rd := func(n string) []map[string]any {
			b, _ := os.ReadFile("../../testdata/mist/" + n)
			var f struct {
				Data []map[string]any `json:"data"`
			}
			json.Unmarshal(b, &f)
			return f.Data
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/stats/devices"):
			d := rd("ap-device-stats.example.json")
			d[0]["mac"] = "5c5b358e6fea"
			json.NewEncoder(w).Encode(d)
		case strings.HasSuffix(r.URL.Path, "/stats/clients"):
			d := rd("wireless-clients.example.json")
			d[0]["last_seen"] = float64(time.Now().Unix())
			json.NewEncoder(w).Encode(d)
		}
	}))
	defer srv.Close()
	c, _ := mist.NewClient(mist.Options{BaseURL: srv.URL, Token: "tok-123456", SiteID: "s"})
	cfg := &config.Config{}
	cfg.Sources.Mist.APMAC = "5c5b358e6fea"
	var out bytes.Buffer
	runAcceptance(context.Background(), cfg, accOpts{Legs: "mist-ap", mistOverride: c, Gap: time.Millisecond}, &out)
	text := out.String()
	for _, want := range []string{"D1c", "D1 ", "D1x", "clients attributed to this AP: 1", "B4"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "da:db:fc") || strings.Contains(text, "android") {
		t.Errorf("no client identifiers in output:\n%s", text)
	}
}

func TestAcceptanceMistSwitchLeg(t *testing.T) {
	fm := newFakeMist(t)
	cfg := &config.Config{}
	cfg.Sources.Mist.SwitchMAC = testSwitchMAC
	var out bytes.Buffer
	runAcceptance(context.Background(), cfg, accOpts{Legs: "mist-switch", mistOverride: fm.client(t), Gap: 20 * time.Millisecond, Uplinks: "1/1/25"}, &out)
	text := out.String()
	for _, want := range []string{"PASS  B1 ", "PASS  B1c", "PASS  B1d", "PASS  B4"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	if n := fm.count("POST") + fm.count("PUT") + fm.count("DELETE"); n != 0 {
		t.Errorf("only GETs may reach Mist: %d", n)
	}
	if strings.Contains(text, testToken) {
		t.Error("token leaked")
	}
}
