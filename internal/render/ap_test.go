package render

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/unifi"
)

const officialAPMAC = "5c5b358e6fea"

func e7() unifi.Layout { return unifi.Personas["E7"].Layout() }

func fixtureData[T any](t *testing.T, name string) []T {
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

// officialSnapshot: the vendor's AP and client examples, joined on one AP.
func officialSnapshot(t *testing.T) (model.APSnapshot, time.Time) {
	t.Helper()
	ap := fixtureData[mist.APStat](t, "ap-device-stats.example.json")[0]
	ap.MAC = officialAPMAC
	clients := fixtureData[mist.WirelessClient](t, "wireless-clients.example.json")
	now := time.Unix(int64(*clients[0].LastSeen), 0).Add(20 * time.Second)
	snap, err := mist.NormalizeAP([]mist.APStat{ap}, clients, officialAPMAC, "test", now, mist.NormalizeOptions{MaxClientAge: 10 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	return snap, now
}

func rowNamed(rows []map[string]any, name string) map[string]any {
	for _, r := range rows {
		if r["name"] == name {
			return r
		}
	}
	return nil
}

func TestAPOfficialExampleGolden(t *testing.T) {
	snap, now := officialSnapshot(t)
	res := AP(snap, e7(), now, time.Minute, APOptions{VAPs: true})
	if res.Stale || len(res.Warnings) != 0 {
		t.Fatalf("stale=%v warnings=%v", res.Stale, res.Warnings)
	}
	got, _ := json.MarshalIndent(map[string]any{
		"ports": res.Ports, "radios": res.Radios, "radio_stats": res.RadioStats, "vaps": res.VAPs,
	}, "", " ")
	got = append(got, '\n')
	const golden = "../../testdata/golden/e7-ap-official.json"
	if *update {
		os.WriteFile(golden, got, 0o644)
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("golden mismatch; run: go test ./internal/render -update (and review the diff)\n%s", got)
	}
}

func TestAPOfficialExampleSpecifics(t *testing.T) {
	snap, now := officialSnapshot(t)
	res := AP(snap, e7(), now, time.Minute, APOptions{VAPs: true})

	ng, na := rowNamed(res.Radios, "wifi-ng"), rowNamed(res.Radios, "wifi-na")
	if ng["channel"] != 11 || ng["tx_power"] != 17 || ng["ht"] != "20" {
		t.Errorf("2.4 GHz: %v", ng)
	}
	if na["channel"] != 36 || na["ht"] != "40" {
		t.Errorf("5 GHz: %v", na)
	}
	if rowNamed(res.Radios, "wifi-6e") != nil || rowNamed(res.RadioStats, "wifi-6e") != nil {
		t.Error("the AP43 example has no 6 GHz radio: none may be reported")
	}
	st := rowNamed(res.RadioStats, "wifi-na")
	if st["num_sta"] != 1 || st["cu_total"] != 13 || st["noise"] != -90 {
		t.Errorf("5 GHz stats: %v", st)
	}
	if len(res.VAPs) != 1 {
		t.Fatalf("vaps: %v", res.VAPs)
	}
	v := res.VAPs[0]
	if v["bssid"] != "5c:5b:35:82:98:f2" || v["radio"] != "na" || v["num_sta"] != 1 || v["channel"] != 36 {
		t.Errorf("vap: %v", v)
	}
	if _, has := v["rx_bytes"]; has {
		t.Error("VAP-level counters are not observed; they must be absent, not zero")
	}
	stas := v["sta_table"].([]any)
	sta := stas[0].(map[string]any)
	// the vendor example reports rssi -39 dBm; UniFi's signal is dBm and its rssi
	// is the signal above the noise floor (Mist's snr)
	if sta["mac"] != "da:db:fc:12:34:56" || sta["signal"] != float64(-39) {
		t.Errorf("station: %v", sta)
	}
	if snr, ok := sta["rssi"].(float64); !ok || snr <= 0 {
		t.Errorf("rssi must be the positive SNR, not dBm: %v", sta["rssi"])
	}
	if noise, ok := sta["noise"].(float64); !ok || noise != sta["signal"].(float64)-sta["rssi"].(float64) {
		t.Errorf("noise is derived as signal minus snr: %v", sta["noise"])
	}
	if sta["tx_rate"] == nil || sta["tx_rate"].(int64) < 1000 {
		t.Errorf("rates are kbps (Mist reports Mbps): %v", sta["tx_rate"])
	}
	if sta["radio_proto"] == nil || sta["uptime"] == nil {
		t.Errorf("protocol and uptime come from the documented client fields: %v", sta)
	}
	if _, has := sta["ip"]; has {
		t.Error("client IPs are off by default, like names")
	}
	if _, has := sta["hostname"]; has {
		t.Error("client names are off by default and must not reach the controller")
	}
	p := res.Ports[0]
	if p["port_idx"] != 1 || p["up"] != true || p["speed"] != 1000 || p["full_duplex"] != true {
		t.Errorf("wired port: %v", p)
	}
}

func TestAPStaleAndDisconnectedReportUnknown(t *testing.T) {
	snap, now := officialSnapshot(t)
	for name, c := range map[string]struct {
		snap model.APSnapshot
		at   time.Time
	}{
		"stale":        {snap, now.Add(time.Hour)},
		"unreachable":  {func() model.APSnapshot { s := snap; s.Health = model.SourceUnreachable; return s }(), now},
		"disconnected": {func() model.APSnapshot { s := snap; s.Connected = model.Some(false); return s }(), now},
	} {
		t.Run(name, func(t *testing.T) {
			res := AP(c.snap, e7(), c.at, time.Minute, APOptions{VAPs: true})
			if !res.Stale || len(res.Radios) != 0 || len(res.RadioStats) != 0 {
				t.Fatalf("%+v", res)
			}
			if res.VAPs == nil || len(res.VAPs) != 0 {
				t.Fatalf("VAPs must be an empty non-nil slice (clears invented ones): %#v", res.VAPs)
			}
			if len(res.Ports) != 1 || len(res.Ports[0]) != 1 {
				t.Fatalf("port row may only carry port_idx: %v", res.Ports)
			}
		})
	}
}

func TestAPVAPsOffOption(t *testing.T) {
	snap, now := officialSnapshot(t)
	res := AP(snap, e7(), now, time.Minute, APOptions{VAPs: false})
	if res.VAPs == nil || len(res.VAPs) != 0 {
		t.Fatalf("VAPs off must still clear invented VAPs: %#v", res.VAPs)
	}
	if len(res.Radios) == 0 {
		t.Error("radios are unaffected by the VAP option")
	}
}

func TestAPFiveFiveSixIsReportedHonestly(t *testing.T) {
	five, five2, six := "5", "5", "6"
	ch1, ch2, ch3 := 36, 100, 37
	ap := mist.APStat{MAC: officialAPMAC, RadioStat: &mist.RadioStats{
		Band24: &mist.RadioStat{Usage: &five, Channel: &ch1},
		Band5:  &mist.RadioStat{Usage: &five2, Channel: &ch2},
		Band6:  &mist.RadioStat{Usage: &six, Channel: &ch3},
	}}
	now := time.Now()
	snap, _ := mist.NormalizeAP([]mist.APStat{ap}, nil, officialAPMAC, "t", now, mist.NormalizeOptions{})
	res := AP(snap, e7(), now, time.Minute, APOptions{VAPs: true})
	if len(res.Radios) != 2 || rowNamed(res.Radios, "wifi-na")["channel"] != 36 || rowNamed(res.Radios, "wifi-6e")["channel"] != 37 {
		t.Fatalf("first 5 GHz radio wins, 6 GHz kept: %v", res.Radios)
	}
	joined := strings.Join(res.Warnings, "|")
	if !strings.Contains(joined, "second AP radio on 5 GHz not reported") {
		t.Errorf("the dropped radio must be warned about: %v", res.Warnings)
	}
}

func TestAPClientsThatCannotBePlacedAreCountedNotInvented(t *testing.T) {
	snap, now := officialSnapshot(t)
	snap.Clients = append(snap.Clients,
		model.APClient{MAC: "aa:bb:cc:00:00:01", Band: "5"},                                        // no BSSID/SSID
		model.APClient{MAC: "aa:bb:cc:00:00:02", Band: "6", BSSID: "02:00:00:00:00:09", SSID: "x"}, // no 6 GHz radio on this AP
	)
	res := AP(snap, e7(), now, time.Minute, APOptions{VAPs: true})
	if len(res.VAPs) != 1 {
		t.Fatalf("unplaceable clients must not create VAPs: %v", res.VAPs)
	}
	joined := strings.Join(res.Warnings, "|")
	if !strings.Contains(joined, "lack a band, BSSID or SSID") || !strings.Contains(joined, "no persona radio") {
		t.Errorf("warnings: %v", res.Warnings)
	}
}

func TestAPCountMismatchWarns(t *testing.T) {
	snap, now := officialSnapshot(t)
	for i := range snap.Radios {
		if snap.Radios[i].Band == "5" {
			snap.Radios[i].NumClients = model.Some(4)
		}
	}
	res := AP(snap, e7(), now, time.Minute, APOptions{VAPs: true})
	if !strings.Contains(strings.Join(res.Warnings, "|"), "Mist radio stat says 4 clients, 1 are attributed") {
		t.Errorf("warnings: %v", res.Warnings)
	}
	// the radio stat reports Mist's own number, not our list length
	if rowNamed(res.RadioStats, "wifi-na")["num_sta"] != 4 {
		t.Error("num_sta must be Mist's radio stat")
	}
}

// The opt-in is decided once, in mist.NormalizeAP; the renderer only forwards
// what the model contains. Test the real pipeline both ways.
func TestAPNamesOnlyOnOptIn(t *testing.T) {
	ap := fixtureData[mist.APStat](t, "ap-device-stats.example.json")[0]
	ap.MAC = officialAPMAC
	clients := fixtureData[mist.WirelessClient](t, "wireless-clients.example.json")
	clients[0].Hostname = "kitchen-ipad"
	now := time.Unix(int64(*clients[0].LastSeen), 0).Add(20 * time.Second)
	for _, names := range []bool{false, true} {
		snap, err := mist.NormalizeAP([]mist.APStat{ap}, clients, officialAPMAC, "t", now, mist.NormalizeOptions{IncludeNames: names})
		if err != nil {
			t.Fatal(err)
		}
		res := AP(snap, e7(), now, time.Minute, APOptions{VAPs: true})
		leaked := strings.Contains(string(mustJSON(res.VAPs)), "kitchen-ipad")
		if leaked != names {
			t.Errorf("IncludeNames=%v but hostname present in rendered rows = %v", names, leaked)
		}
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func TestAPTwoEthernetLinksWarn(t *testing.T) {
	snap, now := officialSnapshot(t)
	snap.Ports = []model.APPort{
		{Name: "eth0", Up: model.Some(true), SpeedMbps: model.Some(10000)},
		{Name: "eth1", Up: model.Some(true), SpeedMbps: model.Some(1000)},
	}
	res := AP(snap, e7(), now, time.Minute, APOptions{})
	if res.Ports[0]["speed"] != 10000 {
		t.Errorf("eth0 is the reported link: %v", res.Ports[0])
	}
	if !strings.Contains(strings.Join(res.Warnings, "|"), "2 Ethernet links up") {
		t.Errorf("warnings: %v", res.Warnings)
	}
}

// The maintainer's AP47 runs 2.4/5/6 (stated 2026-11-13): one radio per band, which
// the E7 persona maps one to one. The official example is a 2.4/5 AP43, so this
// builds the three-radio case explicitly.
func TestAPTriBandMapsOneToOne(t *testing.T) {
	u24, u5, u6 := "24", "5", "6"
	ch24, ch5, ch6 := 6, 149, 37
	w24, w5, w6 := 20, 80, 160
	p24, p5, p6 := 14, 17, 15
	n5, n6 := 1, 2
	ap := mist.APStat{MAC: officialAPMAC, RadioStat: &mist.RadioStats{
		Band24: &mist.RadioStat{Usage: &u24, Channel: &ch24, Bandwidth: &w24, Power: &p24},
		Band5:  &mist.RadioStat{Usage: &u5, Channel: &ch5, Bandwidth: &w5, Power: &p5, NumClients: &n5},
		Band6:  &mist.RadioStat{Usage: &u6, Channel: &ch6, Bandwidth: &w6, Power: &p6, NumClients: &n6},
	}}
	now := time.Now()
	ls := float64(now.Unix())
	rssi := -52.0
	mk := func(mac, band, bssid, ssid string) mist.WirelessClient {
		return mist.WirelessClient{MAC: mac, APMAC: officialAPMAC, Band: band, BSSID: bssid, SSID: ssid, RSSI: &rssi, LastSeen: &ls}
	}
	clients := []mist.WirelessClient{
		mk("aa0000000001", "5", "5c5b35000015", "home"),
		mk("aa0000000002", "6", "5c5b35000026", "home"),
		mk("aa0000000003", "6-dedicated", "5c5b35000026", "home"), // Mist band variants fold onto 6 GHz
	}
	snap, err := mist.NormalizeAP([]mist.APStat{ap}, clients, officialAPMAC, "t", now, mist.NormalizeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	res := AP(snap, e7(), now, time.Minute, APOptions{VAPs: true})
	if len(res.Warnings) != 0 {
		t.Fatalf("a 2.4/5/6 AP must render with no warnings: %v", res.Warnings)
	}
	for name, want := range map[string]struct {
		ch int
		ht string
	}{
		"wifi-ng": {6, "20"}, "wifi-na": {149, "80"}, "wifi-6e": {37, "160"},
	} {
		r := rowNamed(res.Radios, name)
		if r == nil || r["channel"] != want.ch || r["ht"] != want.ht {
			t.Errorf("%s: %v", name, r)
		}
	}
	if len(res.VAPs) != 2 {
		t.Fatalf("one VAP per BSSID: %v", res.VAPs)
	}
	var sixVAP map[string]any
	for _, v := range res.VAPs {
		if v["radio"] == "6e" {
			sixVAP = v
		}
	}
	if sixVAP == nil || sixVAP["num_sta"] != 2 || sixVAP["channel"] != 37 {
		t.Fatalf("both 6 GHz clients (incl. 6-dedicated) belong on the 6 GHz VAP: %v", res.VAPs)
	}
	if rowNamed(res.RadioStats, "wifi-6e")["num_sta"] != 2 {
		t.Error("6 GHz radio stat")
	}
}

// The persona states 2.4 GHz is 2x2; the AP47's data radios can be 4x4. Mist's
// radio_stat carries no spatial-stream count, so nothing here can (or does)
// claim otherwise: the E7 capability keys come from the persona alone.
func TestE7NeverClaimsMoreThanItsSpecOn24GHz(t *testing.T) {
	l := e7()
	if l.Radios[0].Radio != "ng" || l.Radios[0].NSS != 2 {
		t.Fatalf("E7 2.4 GHz is 2x2: %+v", l.Radios[0])
	}
}

// An enabled WLAN with no client is still a VAP, once per band the persona has a radio for.
func TestWLANWithoutClientsIsStillAVAP(t *testing.T) {
	l := unifi.Personas["E7"].Layout()
	now := time.Now()
	s := model.APSnapshot{Health: model.SourceOK, ObservedAt: now, Connected: model.Some(true),
		Radios: []model.APRadio{{Band: "5", Channel: model.Some(36)}, {Band: "6", Channel: model.Some(5)}},
		WLANs:  []model.APWLAN{{SSID: "x", Bands: []string{"5", "6", "2.4"}, BSSIDs: map[string]string{"5": "aa:bb:cc:00:00:05", "6": "aa:bb:cc:00:00:06"}}}}
	res := AP(s, l, now, time.Minute, APOptions{VAPs: true})
	if len(res.VAPs) != 2 {
		t.Fatalf("want 2 VAPs (5 and 6 GHz; 2.4 has no radio): %v", res.VAPs)
	}
	for _, v := range res.VAPs {
		if v["state"] != "RUN" || v["num_sta"] != 0 || v["essid"] != "x" || !strings.HasPrefix(v["bssid"].(string), "aa:bb:cc:00:00:0") {
			t.Fatalf("%v", v)
		}
	}
}

// A WLAN whose BSSID was never observed is not reported, and no address is made up.
func TestWLANWithoutObservedBSSIDIsNotInvented(t *testing.T) {
	l := unifi.Personas["E7"].Layout()
	now := time.Now()
	s := model.APSnapshot{Health: model.SourceOK, ObservedAt: now, Connected: model.Some(true),
		Radios: []model.APRadio{{Band: "5", Channel: model.Some(36)}},
		WLANs:  []model.APWLAN{{SSID: "x", Bands: []string{"5"}}}}
	res := AP(s, l, now, time.Minute, APOptions{VAPs: true})
	if len(res.VAPs) != 0 {
		t.Fatalf("a VAP with an unknown BSSID must not be reported: %v", res.VAPs)
	}
	found := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "no observed BSSID") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a warning, got %v", res.Warnings)
	}
}

// Neighbouring networks become scan_table rows with sta_table's signal convention.
func TestNeighborsBecomeScanTableRows(t *testing.T) {
	l := unifi.Personas["E7"].Layout()
	now := time.Now()
	s := model.APSnapshot{Health: model.SourceOK, ObservedAt: now, Connected: model.Some(true),
		Radios: []model.APRadio{{Band: "5", Channel: model.Some(36), NoiseFloorDBm: model.Some(-96)}},
		Neighbors: []model.APNeighbor{
			{BSSID: "aa:bb:cc:00:00:11", SSID: "next-door", Band: "5", Channel: 44, WidthMHz: 80, RSSIDBm: -70, LastSeen: now.Add(-12 * time.Second)},
			{BSSID: "aa:bb:cc:00:00:12", SSID: "gone", Band: "60", Channel: 1, RSSIDBm: -70}, // a band the persona does not have
		}}
	res := AP(s, l, now, time.Minute, APOptions{})
	if len(res.ScanTable) != 1 {
		t.Fatalf("%v", res.ScanTable)
	}
	r := res.ScanTable[0]
	if r["essid"] != "next-door" || r["radio"] != "na" || r["freq"] != 5220 || r["signal"] != -70 || r["noise"] != -96 || r["rssi"] != 26 || r["bw"] != 80 || r["age"] != 12 {
		t.Fatalf("%v", r)
	}
	if res2 := AP(model.APSnapshot{Health: model.SourceOK, ObservedAt: now, Connected: model.Some(true)}, l, now, time.Minute, APOptions{}); res2.ScanTable != nil {
		t.Fatal("no neighbours must mean no scan_table")
	}
}

func TestSpectrumTableShape(t *testing.T) {
	rssi := -37
	rows := spectrumTable([]model.APSpectrum{
		{Band: "2.4", Channel: 9, NoiseDBm: -92, UtilPct: 75, OtherSSID: "n", OtherRSSI: &rssi},
		{Band: "5", Channel: 36, NoiseDBm: -100, UtilPct: 25},
	}, "2.4")
	if len(rows) != 1 || rows[0]["utilization"] != 75 || rows[0]["interference"] != -37 || rows[0]["other_bss_count"] != 1 || rows[0]["center_freq"] != 2452 || rows[0]["perf_index"] != 25 {
		t.Fatalf("%v", rows)
	}
}

func TestNeighbourWidthIsLimitedToWhatTheScreenKnows(t *testing.T) {
	for _, c := range []struct {
		band string
		in   int
		want int
	}{{"2.4", 40, 40}, {"2.4", 80, 40}, {"5", 160, 80}, {"5", 40, 40}, {"6", 160, 20}, {"6", 20, 20}} {
		if got := listedWidth(c.band, c.in); got != c.want {
			t.Errorf("%s %d: %d want %d", c.band, c.in, got, c.want)
		}
	}
}

func TestStationSatisfactionIsDerivedFromSignalAndRetries(t *testing.T) {
	good := model.APClient{RSSI: model.Some(-50.0)}
	if v, ok := stationSatisfaction(good); !ok || v != 100 {
		t.Fatalf("strong signal: %d %v", v, ok)
	}
	weak := model.APClient{RSSI: model.Some(-85.0)}
	if v, _ := stationSatisfaction(weak); v != 40 {
		t.Fatalf("-85 dBm: %d", v)
	}
	retry := model.APClient{RSSI: model.Some(-50.0), TxPkts: model.Some(int64(90)), TxRetries: model.Some(int64(10))}
	if v, _ := stationSatisfaction(retry); v != 90 {
		t.Fatalf("10%% retries: %d", v)
	}
	if _, ok := stationSatisfaction(model.APClient{}); ok {
		t.Fatal("no signal, no number")
	}
}

// A source that says the AP is disconnected is named as "the source", not as
// one vendor, and its own reason is carried into the warnings.
func TestDisconnectedAPCarriesTheSourcesReason(t *testing.T) {
	now := time.Now()
	s := model.APSnapshot{ObservedAt: now, Health: model.SourceOK, Connected: model.Some(false),
		Warnings: []string{`the controller knows the AP but does not list it as active (status "Down", flags "")`}}
	res := AP(s, unifi.Layout{}, now, time.Minute, APOptions{})
	all := strings.Join(res.Warnings, "|")
	if !res.Stale || strings.Contains(all, "Mist") || !strings.Contains(all, "the source reports the AP disconnected") || !strings.Contains(all, `status "Down"`) {
		t.Fatalf("stale %v warnings %q", res.Stale, all)
	}
	if len(res.Radios) != 0 || len(res.VAPs) != 0 {
		t.Fatalf("a disconnected AP has no radio state: %+v", res)
	}
}
