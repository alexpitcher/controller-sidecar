package central

// Every test here runs against centraltest, a fake built from HPE's public
// API reference. None has been run against Aruba Central.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/central/centraltest"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

func options(t testing.TB, f *centraltest.Fake) Options {
	t.Helper()
	o := Options{API: API(f.API), BaseURL: f.URL(), ClientID: centraltest.ClientID, ClientSecret: centraltest.ClientCred, MinGap: -1}
	if f.API == "new" {
		o.TokenURL = f.TokenURL()
	} else {
		o.RefreshToken = centraltest.SeedRefresh
		// one state file per fake account, as one service has: a second client
		// of the same account continues from it
		o.TokenStateFile = filepath.Join(f.Dir, "central-token.json")
	}
	return o
}

func client(t testing.TB, f *centraltest.Fake) *Client {
	t.Helper()
	c, err := NewClient(options(t, f))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func apReader(t testing.TB, f *centraltest.Fake) *APReader {
	return &APReader{Client: client(t, f), Serial: centraltest.APSerial}
}

func swReader(t testing.TB, f *centraltest.Fake) *SwitchReader {
	return &SwitchReader{Client: client(t, f), Serial: centraltest.SwitchSerial}
}

var both = []string{"new", "classic"}

func TestAPReaderPassesTheConnectorSuite(t *testing.T) {
	for _, api := range both {
		t.Run(api, func(t *testing.T) {
			f := centraltest.New(t, api)
			conformance.RunAP(t, func(t *testing.T) connector.APReader { return apReader(t, f) })
		})
	}
}

func TestSwitchReaderPassesTheConnectorSuite(t *testing.T) {
	for _, api := range both {
		t.Run(api, func(t *testing.T) {
			f := centraltest.New(t, api)
			conformance.RunSwitch(t, func(t *testing.T) connector.SwitchReader { return swReader(t, f) })
		})
	}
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

func apClient(t *testing.T, s model.APSnapshot, mac string) model.APClient {
	t.Helper()
	for _, c := range s.Clients {
		if c.MAC == mac {
			return c
		}
	}
	t.Fatalf("no client %s", mac)
	return model.APClient{}
}

func some[T comparable](t *testing.T, what string, o model.Optional[T], want T) {
	t.Helper()
	if v, ok := o.Get(); !ok || v != want {
		t.Errorf("%s = %v (known %v), want %v", what, v, ok, want)
	}
}

func TestNewCentralSnapshotIsWhatCentralReported(t *testing.T) {
	f := centraltest.New(t, "new")
	r := apReader(t, f)
	ctx := context.Background()
	id, err := r.Identify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if id.Model != "AP-635" || strings.Join(id.Bands, ",") != "2.4,5,6" {
		t.Errorf("identity %+v", id)
	}
	s, err := r.Fetch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != centraltest.APName || s.DeviceID != centraltest.APSerial || s.IP != centraltest.APIP {
		t.Errorf("identity fields: %q %q %q", s.Name, s.DeviceID, s.IP)
	}
	some(t, "connected", s.Connected, true)
	some(t, "uptime", s.UptimeSec, int64(1702794))
	some(t, "cpu", s.CPUPct, 25.5)
	some(t, "mem", s.MemPct, 45.2)
	if len(s.Radios) != 3 {
		t.Fatalf("%d radios", len(s.Radios))
	}
	r5 := radio(t, s, "5") // channel "36E": a suffix, as Central sent (docs/11)
	some(t, "5 GHz channel", r5.Channel, 36)
	some(t, "5 GHz width", r5.WidthMHz, 80)
	some(t, "5 GHz power", r5.TxPowerDBm, 15)
	some(t, "5 GHz noise", r5.NoiseFloorDBm, -96)
	some(t, "5 GHz util", r5.UtilAllPct, 17)
	some(t, "5 GHz clients", r5.NumClients, 1)
	r24 := radio(t, s, "2.4")
	some(t, "2.4 GHz channel", r24.Channel, 6)
	some(t, "2.4 GHz width", r24.WidthMHz, 20)
	some(t, "2.4 GHz tx util", r24.UtilTxPct, 5)
	some(t, "2.4 GHz rx util", r24.UtilRxPct, 12)
	if r24.MAC != centraltest.Radio24 {
		t.Errorf("radio MAC %q", r24.MAC)
	}
	some(t, "6 GHz width", radio(t, s, "6").WidthMHz, 160)
	// nothing Central does not report is invented
	if r5.RxBytes.Known() || r5.TxBytes.Known() || r5.UtilInterfPct.Known() {
		t.Error("radio counters are not in the documented API and must stay unavailable")
	}
	if len(s.Ports) != 2 {
		t.Fatalf("ports %+v", s.Ports)
	}
	some(t, "eth0 up", s.Ports[0].Up, true)
	some(t, "eth0 speed", s.Ports[0].SpeedMbps, 2500)
	some(t, "eth0 duplex", s.Ports[0].FullDuplex, true)
	some(t, "eth1 up", s.Ports[1].Up, false)
	if s.Ports[1].SpeedMbps.Known() || s.Ports[1].FullDuplex.Known() {
		t.Error(`a port with speed "-" and duplex "Auto" has neither`)
	}
	// the disabled network and the other AP's network are not this AP's
	if len(s.WLANs) != 2 || s.WLANs[0].SSID != centraltest.SSID || s.WLANs[1].SSID != centraltest.GuestSSID {
		t.Fatalf("wlans %+v", s.WLANs)
	}
	if got := s.WLANs[0]; strings.Join(got.Bands, ",") != "2.4,5,6" || got.BSSIDs["2.4"] != centraltest.BSSID24 || got.BSSIDs["5"] != centraltest.BSSID5 || got.BSSIDs["6"] != centraltest.BSSID6 {
		t.Errorf("wlan %+v", got)
	}
	if len(s.Clients) != 3 {
		t.Fatalf("%d clients, want this AP's 3", len(s.Clients))
	}
	c := apClient(t, s, centraltest.Client6)
	if c.Band != "6" || c.SSID != centraltest.SSID || c.BSSID != centraltest.BSSID6 || c.Proto != "ax" {
		t.Errorf("client %+v", c)
	}
	some(t, "client channel", c.Channel, 37)
	some(t, "client snr", c.SNR, 38.0)
	some(t, "client vlan", c.VLAN, 20)
	if c.AssocTime.IsZero() || !c.UptimeSec.Known() {
		t.Error("connectedAt gives the association time")
	}
	// documented new Central has SNR but no signal, rates or counters
	if c.RSSI.Known() || c.TxRateMbps.Known() || c.RxRateMbps.Known() || c.RxBytes.Known() || c.TxBytes.Known() {
		t.Errorf("signal, rates and counters must stay unavailable: %+v", c)
	}
	if c.Hostname != "" || c.IP != "" {
		t.Error("names are opt-in")
	}
	if len(s.Warnings) != 0 {
		t.Errorf("warnings %v", s.Warnings)
	}
	// four GETs for the first poll (details, radios, BSSIDs, clients; later polls reuse the BSSIDs), one for Identify, one token
	if n := len(f.Requests()); n != 6 {
		t.Errorf("%d requests", n)
	}
	if w := f.Writes(); len(w) != 0 {
		t.Errorf("a read sent %+v", w)
	}
}

func TestClassicSnapshotIsWhatCentralReported(t *testing.T) {
	f := centraltest.New(t, "classic")
	r := apReader(t, f)
	ctx := context.Background()
	id, err := r.Identify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if id.Model != "AP-635" || strings.Join(id.Bands, ",") != "5,2.4,6" {
		t.Errorf("identity %+v", id)
	}
	s, err := r.Fetch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	some(t, "connected", s.Connected, true)
	some(t, "uptime", s.UptimeSec, int64(3600))
	some(t, "cpu", s.CPUPct, 56.0)
	some(t, "mem", s.MemPct, 75.0)
	r5 := radio(t, s, "5")
	some(t, "channel", r5.Channel, 149)
	some(t, "width from the E suffix", r5.WidthMHz, 80)
	some(t, "power", r5.TxPowerDBm, 15)
	some(t, "noise floor, sent unsigned", r5.NoiseFloorDBm, -96)
	some(t, "util", r5.UtilAllPct, 17)
	if radio(t, s, "2.4").WidthMHz.Known() {
		t.Error(`channel "6" carries no width: it must stay unavailable, not become 20`)
	}
	some(t, "6 GHz width", radio(t, s, "6").WidthMHz, 160)
	some(t, "eth0 speed", s.Ports[0].SpeedMbps, 2500)
	if s.Ports[1].SpeedMbps.Known() {
		t.Error(`link_speed "Auto" is not a speed`)
	}
	if len(s.WLANs) != 2 || s.WLANs[0].BSSIDs["5"] != centraltest.BSSID5 || s.WLANs[0].BSSIDs["6"] != centraltest.BSSID6 {
		t.Fatalf("wlans %+v", s.WLANs)
	}
	c := apClient(t, s, centraltest.Client5)
	if c.Band != "5" || c.SSID != centraltest.SSID || c.BSSID != centraltest.BSSID5 || c.Proto != "ax" {
		t.Errorf("client %+v", c)
	}
	some(t, "signal", c.RSSI, -52.0)
	some(t, "snr", c.SNR, 40.0)
	some(t, "channel of its radio", c.Channel, 149)
	// HPE's example signal_db is a positive number with no unit: not a dBm value
	if apClient(t, s, centraltest.Client6).RSSI.Known() {
		t.Error("a positive signal_db must stay unavailable")
	}
	if c.TxRateMbps.Known() || c.RxBytes.Known() {
		t.Error("speed has no direction and usage is not a counter: both stay unavailable")
	}
}

// Classic Central's numeric radio band is undocumented: a radio whose name and
// type state no band is left out and reported, never guessed.
func TestClassicRadioWithoutANamedBandIsNotGuessed(t *testing.T) {
	f := centraltest.New(t, "classic")
	radios := f.ClassicAP["radios"].([]map[string]any)
	radios[2]["radio_name"], radios[2]["radio_type"] = "", "802.11ax"
	s, err := apReader(t, f).Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Radios) != 2 || len(s.Warnings) == 0 || !strings.Contains(strings.Join(s.Warnings, " "), "not reported") {
		t.Fatalf("radios %+v warnings %v", s.Radios, s.Warnings)
	}
	for _, c := range s.Clients {
		if c.MAC == centraltest.Client6 {
			t.Error("a client on a radio of unknown band must not be given one")
		}
	}
}

func TestOutOfRangeValuesStayUnavailable(t *testing.T) {
	f := centraltest.New(t, "classic")
	radios := f.ClassicAP["radios"].([]map[string]any)
	radios[0]["tx_power"], radios[0]["utilization"], radios[0]["noise_floor"] = 3456, 200, 0 // HPE's own example values
	s, err := apReader(t, f).Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r5 := radio(t, s, "5")
	if r5.TxPowerDBm.Known() || r5.UtilAllPct.Known() || r5.NoiseFloorDBm.Known() {
		t.Errorf("%+v", r5)
	}
}

func TestTwoRadiosOnOneBandAreReportedNotDuplicated(t *testing.T) {
	f := centraltest.New(t, "new")
	f.Radios[2]["band"] = "5 GHz" // a dual-5 GHz access point
	s, err := apReader(t, f).Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Radios) != 2 || !strings.Contains(strings.Join(s.Warnings, " "), "second radio on 5 GHz") {
		t.Fatalf("radios %d warnings %v", len(s.Radios), s.Warnings)
	}
	if err := conformance.CheckAPSnapshot(s, time.Now().Add(-time.Minute), time.Now().Add(time.Minute)); err != nil {
		t.Error(err)
	}
}

func TestNamesAreOptIn(t *testing.T) {
	for _, api := range both {
		f := centraltest.New(t, api)
		r := apReader(t, f)
		r.Names = true
		s, err := r.Fetch(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if c := apClient(t, s, centraltest.Client5); c.Hostname != centraltest.HostName || c.IP != centraltest.ClientIP {
			t.Errorf("%s: %+v", api, c)
		}
	}
}

func TestClientListIsReadPageByPage(t *testing.T) {
	for _, api := range both {
		f := centraltest.New(t, api)
		f.ExtraClients = 2100
		s, err := apReader(t, f).Fetch(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(s.Clients) != 2103 {
			t.Errorf("%s: %d clients", api, len(s.Clients))
		}
		if n := f.Count("/clients"); n != 3 {
			t.Errorf("%s: %d client requests, want 3 pages", api, n)
		}
	}
}

func TestSwitchSnapshot(t *testing.T) {
	ctx := context.Background()
	t.Run("new", func(t *testing.T) {
		f := centraltest.New(t, "new")
		r := swReader(t, f)
		id, err := r.Identify(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// six physical ports; the aggregate and the VLAN interface are not ports
		if len(id.Layout) != 6 || id.Layout[0].NativeID != "1/1/1" || id.Layout[0].Kind != model.KindAccess || id.Layout[4].Kind != model.KindUplink {
			t.Fatalf("layout %+v", id.Layout)
		}
		if id.SKU != "JL665A" || id.PoE == nil || !*id.PoE {
			t.Errorf("identity %+v", id)
		}
		s, err := r.Fetch(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if s.Hostname != centraltest.SwitchName || s.ChassisMAC != centraltest.SwitchMAC {
			t.Errorf("%q %q", s.Hostname, s.ChassisMAC)
		}
		some(t, "cpu", s.CPUPct, 20.0)
		some(t, "poe budget", s.PoEBudgetW, 370.0)
		p := s.Ports[0]
		some(t, "admin", p.AdminUp, true)
		some(t, "link", p.LinkUp, true)
		some(t, "speed", p.SpeedMbps, int64(1000))
		if p.Description != "synthetic-desk" || p.VLANMode != "access" || p.NativeVLAN != 1 || p.PoE == nil {
			t.Fatalf("port %+v", p)
		}
		some(t, "poe drawn", p.PoE.DrawnWatts, 5.5)
		some(t, "poe class", p.PoE.Class, 4)
		if s.Ports[1].SpeedMbps.Known() || s.Ports[1].PoE != nil {
			t.Error("a port that is down has no speed, and a port without a PoE row has no PoE data")
		}
		if got := s.Ports[2]; fmt.Sprint(got.TrunkVLANs) != "[10 20]" || got.VLANMode != "" {
			t.Errorf("trunk port %+v", got)
		}
		if got := s.Ports[4]; got.LAG != "lag1" || got.SFPPart != "J9150D" || got.SFPSerial != "SYNTHXCVR01" {
			t.Errorf("uplink %+v", got)
		}
		// what Central does not have
		if p.RxBytes.Known() || p.TxBytes.Known() || s.MACsKnown || s.NeighborsKnown {
			t.Error("counters, the MAC table and LLDP are not in the documented API")
		}
	})
	t.Run("classic", func(t *testing.T) {
		f := centraltest.New(t, "classic")
		r := swReader(t, f)
		id, err := r.Identify(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(id.Layout) != 3 || id.Layout[2].Kind != model.KindUplink || id.SKU != "JL665A" || id.PoE == nil || !*id.PoE {
			t.Fatalf("identity %+v", id)
		}
		s, err := r.Fetch(ctx)
		if err != nil {
			t.Fatal(err)
		}
		some(t, "mem", s.MemPct, 35.0)
		if s.UptimeSec.Known() {
			t.Error("the switch uptime has no documented unit and must stay unavailable")
		}
		p := s.Ports[0]
		some(t, "speed", p.SpeedMbps, int64(1000))
		some(t, "drawn", p.PoE.DrawnWatts, 5.5)
		some(t, "allocated", p.PoE.AllocatedWatts, 15.4)
		some(t, "volts", p.PoE.Volts, 54.1)
		some(t, "amps", p.PoE.Amps, 0.102)
		some(t, "class", p.PoE.Class, 4)
		if fmt.Sprint(s.Ports[2].TrunkVLANs) != "[10 20]" || s.Ports[2].PoE != nil {
			t.Errorf("uplink %+v", s.Ports[2])
		}
		if !s.NeighborsKnown || len(s.Neighbors) != 1 {
			t.Fatalf("neighbours %+v", s.Neighbors)
		}
		if n := s.Neighbors[0]; n.Port != "1/1/25" || n.ChassisID != "02:00:00:5c:00:99" || n.ChassisIDSubtype != "macAddress" || n.PortID != "1/1/49" || n.Name != centraltest.NeighborName {
			t.Errorf("neighbour %+v", n)
		}
		// LLDP is read once, not on every poll: each call costs daily quota
		if _, err := r.Fetch(ctx); err != nil {
			t.Fatal(err)
		}
		if n := f.Count("/neighbors"); n != 1 {
			t.Errorf("%d neighbour requests for three reads", n)
		}
	})
}

// A port Central stops listing keeps its place with nothing known; the layout
// read at start never changes under the persona.
func TestSwitchLayoutIsFixedByTheFirstRead(t *testing.T) {
	f := centraltest.New(t, "new")
	r := swReader(t, f)
	ctx := context.Background()
	id, err := r.Identify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.Interfaces = f.Interfaces[1:]
	s, err := r.Fetch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := conformance.CheckSnapshot(s, id, time.Now().Add(-time.Minute), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if s.Ports[0].LinkUp.Known() || s.Ports[0].AdminUp.Known() {
		t.Error("the port Central no longer lists must have nothing known")
	}
}

func TestFailuresAreErrorsNotSnapshots(t *testing.T) {
	ctx := context.Background()
	for _, api := range both {
		for _, frag := range []string{"/aps/", "/bssids", "/clients"} {
			f := centraltest.New(t, api)
			f.Fail[frag] = 500
			s, err := apReader(t, f).Fetch(ctx)
			var se *StatusError
			if !errors.As(err, &se) || se.Code != 500 || s.Health != "" || len(s.Radios) != 0 {
				t.Errorf("%s %s: err=%v snap=%+v", api, frag, err, s)
			}
		}
		f := centraltest.New(t, api)
		f.Fail["/aps/"] = 429
		_, err := apReader(t, f).Fetch(ctx)
		var rl *RateLimitedError
		if !errors.As(err, &rl) {
			t.Errorf("%s: 429 gave %v", api, err)
		}
		f.Fail["/aps/"] = 403
		if _, err := apReader(t, f).Fetch(ctx); !errors.Is(err, connector.ErrAuth) {
			t.Errorf("%s: 403 gave %v", api, err)
		}
		delete(f.Fail, "/aps/")
		gone := &APReader{Client: client(t, f), Serial: "CNNOSUCHAP9"}
		if _, err := gone.Identify(ctx); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: unknown AP gave %v", api, err)
		}
		bad := &APReader{Client: client(t, f), Serial: "x' or 1 eq 1"}
		if _, err := bad.Fetch(ctx); err == nil {
			t.Error("a serial that is not a serial must be refused")
		}
		if n := len(f.Requests()); n > 6 {
			t.Errorf("%s: %d requests", api, n)
		}
	}
}

// ---- tokens ----

func TestNewCentralTokenIsAskedForOnceAndAgainNearItsEnd(t *testing.T) {
	f := centraltest.New(t, "new")
	o := options(t, f)
	now := time.Now()
	o.Now = func() time.Time { return now }
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	r := &APReader{Client: c, Serial: centraltest.APSerial, Now: o.Now}
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := r.Fetch(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if f.TokensIssued() != 1 {
		t.Fatalf("%d tokens for three polls", f.TokensIssued())
	}
	tok := f.Requests()[0]
	if tok.Method != "POST" || tok.Path != "/as/token.oauth2" || len(tok.Query) != 0 ||
		!strings.Contains(tok.Body, "grant_type=client_credentials") || !strings.Contains(tok.Body, "client_id="+centraltest.ClientID) {
		t.Errorf("token request %s %s", tok.Method, tok.Path)
	}
	now = now.Add(7199*time.Second - 4*time.Minute) // inside the last five minutes of its life
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	if f.TokensIssued() != 2 {
		t.Errorf("%d tokens", f.TokensIssued())
	}
	// a token Central no longer accepts: one new token, one retry
	f.ExpireTokens()
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	if f.TokensIssued() != 3 {
		t.Errorf("%d tokens after a 401", f.TokensIssued())
	}
}

func TestARefusedClientIsNotOfferedAgainOnEveryPoll(t *testing.T) {
	f := centraltest.New(t, "new")
	f.RefuseClient = true
	r := apReader(t, f)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if _, err := r.Fetch(ctx); !errors.Is(err, connector.ErrAuth) {
			t.Fatalf("poll %d: %v", i, err)
		}
	}
	if n := len(f.Requests()); n != 1 {
		t.Errorf("the refused secret was sent %d times", n)
	}
}

func stateOf(t *testing.T, path string) tokenState {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var st tokenState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

// Central invalidates a refresh token when it is used. The new pair is on disk
// (0600, whole) before the access token is used, and a restart continues from
// it without spending anything.
func TestRotatedRefreshTokenIsSavedBeforeItIsUsedAndSurvivesARestart(t *testing.T) {
	f := centraltest.New(t, "classic")
	o := options(t, f)
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := (&APReader{Client: c, Serial: centraltest.APSerial}).Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	reqs := f.Requests()
	if reqs[0].Method != "POST" || reqs[0].Path != "/oauth2/token" || reqs[0].Query.Get("refresh_token") != centraltest.SeedRefresh || reqs[0].Body != "" {
		t.Fatalf("first request %s %s", reqs[0].Method, reqs[0].Path)
	}
	st := stateOf(t, o.TokenStateFile)
	if st.RefreshToken != f.CurrentRefresh() || st.RefreshToken == centraltest.SeedRefresh || st.AccessToken == "" || st.ExpiresAt == 0 {
		t.Fatalf("the state file does not hold the rotated pair")
	}
	fi, _ := os.Stat(o.TokenStateFile)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("state file mode %o", fi.Mode().Perm())
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(o.TokenStateFile), ".central-token-*"))
	if len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
	// "restart": the process forgets everything; the seed file still holds the used-up token
	forgetStores()
	c2, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&APReader{Client: c2, Serial: centraltest.APSerial}).Fetch(ctx); err != nil {
		t.Fatalf("after a restart: %v", err)
	}
	if f.TokensIssued() != 1 {
		t.Errorf("a restart inside the access token's life must not refresh: %d refreshes", f.TokensIssued())
	}
	// the access token dies: the saved refresh token (not the seed) renews it
	f.ExpireTokens()
	if _, err := (&APReader{Client: c2, Serial: centraltest.APSerial}).Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	if f.TokensIssued() != 2 || stateOf(t, o.TokenStateFile).RefreshToken != f.CurrentRefresh() {
		t.Errorf("refreshes %d", f.TokensIssued())
	}
	for _, r := range f.Requests()[1:] {
		if r.Path == "/oauth2/token" && r.Query.Get("refresh_token") == centraltest.SeedRefresh {
			t.Error("the used-up seed was sent again")
		}
	}
}

func forgetStores() {
	storesMu.Lock()
	stores = map[string]*tokenStore{}
	storesMu.Unlock()
}

// The state file cannot be written: the service keeps the new pair in memory
// (dropping it would lose access at once), says so, and keeps working.
func TestAnUnwritableStateFileKeepsTheTokenInMemoryAndSaysSo(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)

	f := centraltest.New(t, "classic")
	o := options(t, f)
	dir := filepath.Dir(o.TokenStateFile)
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	os.Chmod(dir, 0o500)
	defer os.Chmod(dir, 0o700)
	r := &APReader{Client: c, Serial: centraltest.APSerial}
	ctx := context.Background()
	s, err := r.Fetch(ctx)
	if err != nil {
		t.Fatalf("the poll must still work: %v", err)
	}
	if !c.Unsaved() || !strings.Contains(strings.Join(s.Warnings, " "), "memory only") || !strings.Contains(logs.String(), "could not be saved") {
		t.Errorf("unsaved=%v warnings=%v log=%q", c.Unsaved(), s.Warnings, logs.String())
	}
	if strings.Contains(logs.String(), f.CurrentRefresh()) || strings.Contains(logs.String(), "SYNTH-ACCESS") {
		t.Error("the warning holds a token")
	}
	// the next refresh uses the pair held in memory, and saves once it can
	os.Chmod(dir, 0o700)
	f.ExpireTokens()
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	if c.Unsaved() || stateOf(t, o.TokenStateFile).RefreshToken != f.CurrentRefresh() {
		t.Error("the pair must be saved as soon as the file can be written")
	}
}

// Two readers of one account share one token store: one refresh, not two (the
// second would send a token Central has already invalidated).
func TestTwoClientsOfOneStateFileRefreshOnce(t *testing.T) {
	f := centraltest.New(t, "classic")
	o := options(t, f)
	a, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	done := make(chan error, 2)
	go func() { _, err := (&APReader{Client: a, Serial: centraltest.APSerial}).Fetch(ctx); done <- err }()
	go func() { _, err := (&SwitchReader{Client: b, Serial: centraltest.SwitchSerial}).Fetch(ctx); done <- err }()
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if f.TokensIssued() != 1 {
		t.Errorf("%d refreshes", f.TokensIssued())
	}
}

// Another process rotated the token and wrote the state file: this one takes
// that pair instead of sending the token it still remembers.
func TestATokenRotatedByAnotherProcessIsAdopted(t *testing.T) {
	f := centraltest.New(t, "classic")
	o := options(t, f)
	a, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ra := &APReader{Client: a, Serial: centraltest.APSerial}
	if _, err := ra.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	// the "other process": its own store on the same file
	held := stores
	forgetStores()
	b, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	f.ExpireTokens()
	if _, err := (&APReader{Client: b, Serial: centraltest.APSerial}).Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	storesMu.Lock()
	stores = held
	storesMu.Unlock()
	issued := f.TokensIssued()
	// a's access token is dead and its refresh token has been spent by b
	if _, err := ra.Fetch(ctx); err != nil {
		t.Fatalf("the first process must continue with the pair on disk: %v", err)
	}
	if f.TokensIssued() != issued {
		t.Errorf("the first process refreshed (%d -> %d) instead of adopting the saved pair", issued, f.TokensIssued())
	}
}

// A new token put in the seed file by the operator wins over a state file
// that descends from the old one.
func TestANewSeedWinsOverTheStateFile(t *testing.T) {
	f := centraltest.New(t, "classic")
	o := options(t, f)
	stale := tokenState{SeedSHA256: seedHash("an-older-seed"), AccessToken: "old-access", RefreshToken: "old-refresh", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	b, _ := json.Marshal(stale)
	os.WriteFile(o.TokenStateFile, b, 0o644)
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&APReader{Client: c, Serial: centraltest.APSerial}).Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.Requests()[0].Query.Get("refresh_token"); got != centraltest.SeedRefresh {
		t.Error("the new seed was not the token sent")
	}
	if fi, _ := os.Stat(o.TokenStateFile); fi.Mode().Perm() != 0o600 {
		t.Errorf("a state file readable by others must be tightened: %o", fi.Mode().Perm())
	}
}

func TestARefusedRefreshTokenSaysWhatToDoAndIsNotRetriedOnEveryPoll(t *testing.T) {
	f := centraltest.New(t, "classic")
	o := options(t, f)
	o.RefreshToken = "SYNTH-REFRESH-REVOKED"
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	r := &APReader{Client: c, Serial: centraltest.APSerial}
	for i := 0; i < 4; i++ {
		_, err = r.Fetch(context.Background())
		if !errors.Is(err, connector.ErrAuth) || !strings.Contains(err.Error(), "make a new token") {
			t.Fatalf("%v", err)
		}
	}
	if n := len(f.Requests()); n != 1 {
		t.Errorf("the refused token was sent %d times", n)
	}
	if _, err := os.Stat(o.TokenStateFile); err == nil {
		t.Error("a refused token must not be written to the state file")
	}
}

// ---- budget ----

func TestClassicDailyBudgetAndTheAccountsReserve(t *testing.T) {
	f := centraltest.New(t, "classic")
	o := options(t, f)
	o.DailyBudget = 7
	now := time.Date(2026, 12, 11, 23, 0, 0, 0, time.UTC)
	o.Now = func() time.Time { return now }
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	r := &APReader{Client: c, Serial: centraltest.APSerial, Now: o.Now}
	ctx := context.Background()
	// refresh + details + BSSIDs + clients = 4; the next poll needs 2 (BSSIDs are cached)
	for i := 0; i < 2; i++ {
		if _, err := r.Fetch(ctx); err != nil {
			t.Fatalf("poll %d: %v", i, err)
		}
	}
	sent := len(f.Requests())
	if _, err := r.Fetch(ctx); !errors.Is(err, ErrBudgetExhausted) {
		t.Fatalf("over the budget: %v", err)
	}
	if got := len(f.Requests()); got > sent+1 {
		t.Errorf("%d requests were sent over the budget", got-sent)
	}
	if used, left := c.Requests(); used != 7 || left < 0 {
		t.Errorf("used %d, account remaining %d", used, left)
	}
	now = now.Add(2 * time.Hour) // past midnight GMT: the quota has reset
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatalf("after midnight GMT: %v", err)
	}

	// the account itself is nearly out (other users): stop although the own budget is not used up
	f2 := centraltest.New(t, "classic")
	f2.RemainingDay = 501
	c2 := client(t, f2)
	r2 := &APReader{Client: c2, Serial: centraltest.APSerial}
	if _, err := r2.Fetch(ctx); err == nil || !errors.Is(err, ErrBudgetExhausted) || !strings.Contains(err.Error(), "reserve") {
		t.Fatalf("below the reserve: %v", err)
	}
	if n := len(f2.Requests()); n > 4 {
		t.Errorf("%d requests", n)
	}
}

func TestNewCentralHourlyBudget(t *testing.T) {
	f := centraltest.New(t, "new")
	o := options(t, f)
	o.HourlyBudget = 5
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	r := &APReader{Client: c, Serial: centraltest.APSerial}
	ctx := context.Background()
	if _, err := r.Fetch(ctx); err != nil { // token + 4
		t.Fatal(err)
	}
	if _, err := r.Fetch(ctx); !errors.Is(err, ErrBudgetExhausted) {
		t.Fatalf("%v", err)
	}
	if n := len(f.Requests()); n != 5 {
		t.Errorf("%d requests", n)
	}
}

func TestRequestsAreSpaced(t *testing.T) {
	f := centraltest.New(t, "new")
	o := options(t, f)
	o.MinGap = 30 * time.Millisecond
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := (&APReader{Client: c, Serial: centraltest.APSerial}).Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 4*30*time.Millisecond {
		t.Errorf("five requests took %s; they must be at least 30 ms apart", d)
	}
}

// ---- what may leave the process ----

func TestBaseURLAndOptions(t *testing.T) {
	ok := Options{API: APINew, BaseURL: "https://gb1.api.central.arubanetworks.com", ClientID: "a", ClientSecret: "b"}
	if _, err := NewClient(ok); err != nil {
		t.Fatal(err)
	}
	classic := Options{API: APIClassic, BaseURL: "https://eu-apigw.central.arubanetworks.com", ClientID: "a", ClientSecret: "b",
		RefreshToken: "r", TokenStateFile: filepath.Join(t.TempDir(), "t.json")}
	if _, err := NewClient(classic); err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(*Options){
		"no api":                         func(o *Options) { o.API = "" },
		"http":                           func(o *Options) { o.BaseURL = "http://gb1.api.central.arubanetworks.com" },
		"another host":                   func(o *Options) { o.BaseURL = "https://central.example.net" },
		"a look-alike host":              func(o *Options) { o.BaseURL = "https://gb1.api.central.arubanetworks.com.example.net" },
		"user in the URL":                func(o *Options) { o.BaseURL = "https://u:p@gb1.api.central.arubanetworks.com" },
		"a classic host for the new API": func(o *Options) { o.BaseURL = "https://eu-apigw.central.arubanetworks.com" },
		"no secret":                      func(o *Options) { o.ClientSecret = "" },
		"a token URL that is not HPE's":  func(o *Options) { o.TokenURL = "https://sso.example.net/as/token.oauth2" },
		"budget over the quota":          func(o *Options) { o.DailyBudget = 6000 },
	}
	for name, edit := range bad {
		o := ok
		edit(&o)
		if _, err := NewClient(o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	c := classic
	c.BaseURL = "https://gb1.api.central.arubanetworks.com"
	if _, err := NewClient(c); err == nil {
		t.Error("a new Central host for the classic API: accepted")
	}
	c = classic
	c.TokenStateFile = ""
	if _, err := NewClient(c); err == nil {
		t.Error("classic without a token state file: accepted")
	}
	c = classic
	c.Write = &WriteScope{ScopeID: "1"}
	if _, err := NewClient(c); err == nil {
		t.Error("writes on classic: accepted")
	}
	// the documented GreenLake platform endpoint
	glp := ok
	glp.GLPWorkspaceID = "0972444909e64fcd945dfd6e8261e26f"
	cl, err := NewClient(glp)
	if err != nil || cl.tokenURL != "https://global.api.greenlake.hpe.com/authorization/v2/oauth2/0972444909e64fcd945dfd6e8261e26f/token" {
		t.Errorf("%v %v", err, cl)
	}
}

// The transport sends GET and the one token request of its generation.
// Everything else is refused before it leaves the process.
func TestOnlyTheTokenRequestMayBePosted(t *testing.T) {
	for _, api := range both {
		f := centraltest.New(t, api)
		c := client(t, f)
		ctx := context.Background()
		try := func(method, path, query string) error {
			req, _ := http.NewRequestWithContext(ctx, method, f.URL()+path+query, strings.NewReader("{}"))
			resp, err := c.http.Do(req)
			if err == nil {
				resp.Body.Close()
			}
			return err
		}
		before := len(f.Requests())
		for _, tc := range [][3]string{
			{"POST", "/monitoring/v1/aps/" + centraltest.APSerial, ""},
			{"POST", "/device_management/v1/device/" + centraltest.APSerial + "/action/reboot", ""},
			{"POST", "/configuration/v2/ap_settings/" + centraltest.APSerial, ""},
			{"POST", "/network-config/v1alpha1/wlan-ssids/x", "?object-type=LOCAL&scope-id=1&device-function=CAMPUS_AP"},
			{"PUT", "/network-config/v1alpha1/radios/x", ""},
			{"PATCH", "/network-config/v1alpha1/radios/x", ""},
			{"DELETE", "/network-config/v1alpha1/wlan-ssids/" + centraltest.SSID, ""},
			{"DELETE", "/monitoring/v1/aps/" + centraltest.APSerial, ""},
			{"POST", "/oauth2/token", "?grant_type=authorization_code&client_id=a&client_secret=b&code=c"},
			{"POST", "/as/token.oauth2", "?x=1"},
			{"POST", "/oauth2/authorize/central/api/login", ""},
		} {
			if err := try(tc[0], tc[1], tc[2]); !errors.Is(err, safety.ErrMutationBlocked) {
				t.Errorf("%s: %s %s was not refused: %v", api, tc[0], tc[1], err)
			}
		}
		if got := len(f.Requests()); got != before {
			t.Errorf("%s: %d refused requests reached the server", api, got-before)
		}
	}
}

// No secret reaches an error, a log line or a snapshot: not the client secret,
// not a refresh token, not an access token, whatever fails. The Classic
// refresh request carries three of them in its URL.
func TestSecretsNeverLeaveTheClient(t *testing.T) {
	var logs bytes.Buffer
	oldOut, oldSlog := log.Writer(), slog.Default()
	log.SetOutput(&logs)
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer func() { log.SetOutput(oldOut); slog.SetDefault(oldSlog) }()

	ctx := context.Background()
	var outputs, secrets []string
	keep := func(v any, err error) {
		if err != nil {
			outputs = append(outputs, err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err))
			for e := errors.Unwrap(err); e != nil; e = errors.Unwrap(e) {
				outputs = append(outputs, fmt.Sprintf("%#v", e))
			}
		}
		b, _ := json.Marshal(v)
		outputs = append(outputs, string(b), fmt.Sprintf("%+v", v))
	}
	secrets = []string{centraltest.ClientCred, centraltest.SeedRefresh, "SYNTH-ACCESS-TOKEN", "SYNTH-REFRESH-TOKEN", "client_secret", "refresh_token="}

	for _, api := range both {
		f := centraltest.New(t, api)
		o := options(t, f)
		c, err := NewClient(o)
		if err != nil {
			t.Fatal(err)
		}
		r := &APReader{Client: c, Serial: centraltest.APSerial, Names: true}
		sw := &SwitchReader{Client: c, Serial: centraltest.SwitchSerial}
		keep(r.Identify(ctx))
		keep(r.Fetch(ctx))
		keep(sw.Identify(ctx))
		keep(sw.Fetch(ctx))
		outputs = append(outputs, fmt.Sprintf("%+v", c), fmt.Sprintf("%+v", r), fmt.Sprintf("%v", o.Write))

		// every monitoring call fails, with a reply that quotes the request and its token
		for _, code := range []int{400, 401, 403, 404, 429, 500} {
			f.Fail["/"] = code
			keep(r.Fetch(ctx))
			keep(sw.Fetch(ctx))
		}
		delete(f.Fail, "/")

		// the access token is refused and the token endpoint answers with text that quotes the secrets
		f.ExpireTokens()
		f.BrokenTokenReply = true
		s, err := r.Fetch(ctx)
		if err == nil {
			t.Errorf("%s: a token reply that is not JSON must fail the poll", api)
		}
		keep(s, err)
		f.BrokenTokenReply = false

		// the credential is refused, with an error body that quotes it
		f.RefuseClient = true
		keep(r.Fetch(ctx))
		f.RefuseClient = false

		// a rotated token, then the server gone: the transport error names a URL
		forgetStores()
		c2, err := NewClient(o)
		if err != nil {
			t.Fatal(err)
		}
		r2 := &APReader{Client: c2, Serial: centraltest.APSerial}
		keep(r2.Fetch(ctx))
		f.ExpireTokens()
		f.Srv.Close()
		s, err = r2.Fetch(ctx)
		if err == nil {
			t.Errorf("%s: a closed server must fail", api)
		}
		keep(s, err)
		keep(nil, r.Close(ctx))

		// a wrong secret
		f3 := centraltest.New(t, api)
		o3 := options(t, f3)
		o3.ClientSecret = strings.Join([]string{"SYNTH", "WRONG", "ee01"}, "-") // not the account's
		secrets = append(secrets, o3.ClientSecret)
		c3, err := NewClient(o3)
		if err != nil {
			t.Fatal(err)
		}
		_, err = (&APReader{Client: c3, Serial: centraltest.APSerial}).Fetch(ctx)
		if !errors.Is(err, connector.ErrAuth) {
			t.Errorf("%s: a wrong secret gave %v", api, err)
		}
		keep(nil, err)

		// a cancelled context during the token request
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		c4, _ := NewClient(options(t, centraltest.New(t, api)))
		_, err = c4.tokens.Token(cctx)
		keep(nil, err)
	}

	outputs = append(outputs, logs.String())
	if len(outputs) < 60 {
		t.Fatalf("only %d outputs were checked", len(outputs))
	}
	for _, out := range outputs {
		for _, secret := range secrets {
			if strings.Contains(out, secret) {
				t.Errorf("%q reached an output: %.300s", secret, out)
			}
		}
	}
}

func TestParsers(t *testing.T) {
	for in, want := range map[string]string{"2.4 GHz": "2.4", "5 GHz": "5", "6 GHz": "6", "5GHZ": "5", "2.4GHZ": "2.4", "5.0 Ghz": "5", "RADIO 2.4 GHz": "2.4",
		"Radio 6 GHz": "6", "802.11ax": "", "": "", "Dual Band": "", "60 GHz": "", "1": ""} {
		if got := bandOf(in); got != want {
			t.Errorf("bandOf(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string][3]int{"36": {36, 0, 1}, "149E": {149, 80, 1}, "36+": {36, 40, 1}, "40-": {40, 40, 1}, "100S": {100, 160, 1},
		"33e": {33, 80, 1}, "6*": {6, 0, 1}, "": {0, 0, 0}, "-": {0, 0, 0}, "AM": {0, 0, 0}, "0": {0, 0, 0}} {
		ch, w, ok := parseChannel(in)
		if ch != want[0] || w != want[1] || ok != (want[2] == 1) {
			t.Errorf("parseChannel(%q) = %d %d %v", in, ch, w, ok)
		}
	}
	for in, want := range map[string]int{"5 Gbps": 5000, "2.5 Gbps": 2500, "1 Gbps": 1000, "100 Mbps": 100, "10 Mbps": 10, "-": 0, "Auto": 0, "1000": 1000, "2500": 2500, "": 0} {
		if got, _ := speedMbps(in); got != want {
			t.Errorf("speedMbps(%q) = %d", in, got)
		}
	}
	var v struct{ A, B, C, D, E text }
	if err := json.Unmarshal([]byte(`{"A":"13","B":-92,"C":null,"D":{"x":1},"E":" 20 MHz "}`), &v); err != nil {
		t.Fatal(err)
	}
	if n, ok := v.A.int(); !ok || n != 13 {
		t.Error("A")
	}
	if n, ok := v.B.int(); !ok || n != -92 {
		t.Error("B")
	}
	if _, ok := v.C.int(); ok || v.D != "" {
		t.Error("C, D")
	}
	if n, ok := v.E.int(); !ok || n != 20 {
		t.Error("E")
	}
}

// First contact (2026-12-11): Central's AP details did not decode into the
// number fields HPE documents. A scalar's JSON type is never a reason to lose
// a reply, a nested part in another shape costs that part and a warning, and
// an error names the key and the two types, never a value.
func TestScalarsOfAnotherJSONTypeDoNotLoseTheReply(t *testing.T) {
	ctx := context.Background()
	f := centraltest.New(t, "new")
	f.AP["uptimeInMillis"] = "1702794777"
	f.AP["apStats"] = map[string]any{"cpuUtilization": "25.5", "memoryUtilization": "n/a", "clientCount": "3"} // the documented object form, as strings
	f.AP["model"] = 635                                                                                        // a number where a string is documented
	f.Radios[0]["clientCount"] = "1"
	f.Radios[1]["clientCount"] = "many"
	f.Clients[0]["snr"] = "31"
	f.Clients[1]["snr"] = map[string]any{"value": 42}
	s, err := apReader(t, f).Fetch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	some(t, "uptime as a string", s.UptimeSec, int64(1702794))
	some(t, "cpu as a string", s.CPUPct, 25.5)
	if s.MemPct.Known() {
		t.Error("an unreadable memory value must stay unavailable")
	}
	some(t, "client count as a string", radio(t, s, "2.4").NumClients, 1)
	if radio(t, s, "5").NumClients.Known() {
		t.Error("an unreadable client count must stay unavailable")
	}
	some(t, "snr as a string", apClient(t, s, centraltest.Client24).SNR, 31.0)
	if apClient(t, s, centraltest.Client5).SNR.Known() {
		t.Error("an SNR that is an object must stay unavailable")
	}

	// a nested part in another shape: that part is lost and said so
	f = centraltest.New(t, "new")
	f.AP["wlans"] = map[string]any{"count": 2}
	f.AP["ports"] = "eth0"
	s, err = apReader(t, f).Fetch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	warn := strings.Join(s.Warnings, " | ")
	if len(s.Radios) != 3 || len(s.Ports) != 0 || !strings.Contains(warn, "wlans are not in the shape") || !strings.Contains(warn, "ports are not in the shape") {
		t.Errorf("radios %d ports %d warnings %s", len(s.Radios), len(s.Ports), warn)
	}

	// a list where an object is documented: the error says which key and which types
	f = centraltest.New(t, "new")
	f.Radios = nil
	f.Fail = map[string]int{}
	f.Switch["switchTrends"] = []any{1, 2}
	_, err = swReader(t, f).Fetch(ctx)
	if err == nil || !strings.Contains(err.Error(), `"switchTrends" is a JSON array where the documentation gives a struct`) {
		t.Errorf("%v", err)
	}
	for _, classic := range []func(*centraltest.Fake){
		func(f *centraltest.Fake) { f.ClassicAP["cpu_utilization"] = "56"; f.ClassicAP["uptime"] = "3600" },
		func(f *centraltest.Fake) { f.ClassicAP["radios"].([]map[string]any)[0]["index"] = "0" },
		func(f *centraltest.Fake) {
			f.ClassicClients[1]["vlan"] = "20"
			f.ClassicClients[1]["signal_db"] = "-52"
		},
	} {
		f := centraltest.New(t, "classic")
		classic(f)
		s, err := apReader(t, f).Fetch(ctx)
		if err != nil || len(s.Radios) != 3 || len(s.Clients) != 3 {
			t.Errorf("classic: %v %d %d", err, len(s.Radios), len(s.Clients))
		}
	}
}

// What the first parsed read of new Central showed (2026-12-11, docs/11):
// apStats is a list, and a port's speed is a bare number. A list of several
// stats is not read: nothing says which is current.
func TestObservedNewCentralShapes(t *testing.T) {
	ctx := context.Background()
	f := centraltest.New(t, "new")
	s, err := apReader(t, f).Fetch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	some(t, "cpu from a list of one", s.CPUPct, 25.5)
	some(t, "port speed from a bare number", s.Ports[0].SpeedMbps, 2500)
	if len(s.Warnings) != 0 {
		t.Errorf("%v", s.Warnings)
	}
	f.AP["apStats"] = []map[string]any{{"cpuUtilization": 10}, {"cpuUtilization": 90}}
	s, err = apReader(t, f).Fetch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.CPUPct.Known() || !strings.Contains(strings.Join(s.Warnings, " "), "apStats (a list of several") {
		t.Errorf("cpu known=%v warnings=%v", s.CPUPct.Known(), s.Warnings)
	}
	f.AP["apStats"] = []any{}
	if s, err = apReader(t, f).Fetch(ctx); err != nil || s.CPUPct.Known() || len(s.Warnings) != 0 {
		t.Errorf("an empty list: %v %v", err, s.Warnings)
	}
	// a radio with no channel, width or power (null): present in the identity, not a serving radio
	f.Radios[0]["status"], f.Radios[0]["channel"], f.Radios[0]["bandwidth"], f.Radios[0]["power"] = "DOWN", nil, nil, nil
	id, err := apReader(t, f).Identify(ctx)
	if err != nil || strings.Join(id.Bands, ",") != "2.4,5,6" {
		t.Errorf("%+v %v", id, err)
	}
	if s, err = apReader(t, f).Fetch(ctx); err != nil || len(s.Radios) != 2 {
		t.Errorf("%v %d radios", err, len(s.Radios))
	}
}

// An access point Central lists as offline is answered like any other (seen
// 2026-12-11, docs/11): no uptime, every radio without channel, width or
// power, no networks. That is a snapshot of a device that is not connected,
// with nothing invented.
func TestAnOfflineAccessPointIsASnapshotOfNothingKnown(t *testing.T) {
	f := centraltest.New(t, "new")
	f.AP["status"], f.AP["uptimeInMillis"], f.AP["wlans"] = "OFFLINE", nil, []any{}
	f.AP["ports"].([]map[string]any)[0]["status"], f.AP["ports"].([]map[string]any)[0]["speed"] = "DOWN", "-"
	for _, list := range [][]map[string]any{f.Radios, f.AP["radios"].([]map[string]any)} {
		for _, rd := range list {
			rd["status"], rd["channel"], rd["bandwidth"], rd["power"] = "DOWN", nil, nil, nil
		}
	}
	f.BSSIDs, f.Clients = nil, nil
	r := apReader(t, f)
	id, err := r.Identify(context.Background())
	if err != nil || id.Model != "AP-635" || len(id.Bands) != 3 {
		t.Fatalf("%+v %v", id, err)
	}
	s, err := r.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	some(t, "connected", s.Connected, false)
	if s.UptimeSec.Known() || len(s.Radios) != 0 || len(s.WLANs) != 0 || len(s.Clients) != 0 || s.Ports[0].SpeedMbps.Known() {
		t.Errorf("%+v", s)
	}
	some(t, "port down", s.Ports[0].Up, false)
}

// The log says when a token is obtained or renewed and, every ten minutes, how
// much of the budget is used: counts and durations, nothing else.
func TestTokenAndBudgetLogLines(t *testing.T) {
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)
	f := centraltest.New(t, "new")
	o := options(t, f)
	now := time.Now()
	o.Now = func() time.Time { return now }
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	r := &APReader{Client: c, Serial: centraltest.APSerial, Now: o.Now}
	ctx := context.Background()
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	now = now.Add(11 * time.Minute)
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Hour)
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	got := logs.String()
	for _, want := range []string{"central: access token obtained (valid for 1h59m59s)", "central: access token renewed (valid for 1h59m59s)", "request(s) in the last hour of this connector's hourly budget of 20"} {
		if !strings.Contains(got, want) {
			t.Errorf("log lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "SYNTH") || strings.Contains(got, centraltest.APSerial) {
		t.Errorf("the log names something:\n%s", got)
	}
}

// After a refusal nothing is sent until the time Central named has passed:
// not by this reader, not by another reader of the same client, not a token
// request, and not by a new process on the same hold file. The poller is given
// the time to wait, and the log says once why and until when (first service
// run, docs/11: the service asked again after 57 s when Central had said 30
// minutes).
func TestNothingIsSentUntilRetryAfterHasPassed(t *testing.T) {
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)
	for _, api := range both {
		logs.Reset()
		f := centraltest.New(t, api)
		o := options(t, f)
		o.HoldFile = filepath.Join(f.Dir, "central-hold.json")
		now := time.Now()
		o.Now = func() time.Time { return now }
		c, err := NewClient(o)
		if err != nil {
			t.Fatal(err)
		}
		r := &APReader{Client: c, Serial: centraltest.APSerial, Now: o.Now}
		ctx := context.Background()
		if _, err := r.Fetch(ctx); err != nil {
			t.Fatal(err)
		}
		f.Fail["/aps/"] = 429
		f.RetryAfter = "1800"
		_, err = r.Fetch(ctx)
		var rl *RateLimitedError
		if !errors.As(err, &rl) || rl.RetryAfter != 30*time.Minute || rl.BackoffHint() != 30*time.Minute {
			t.Fatalf("%s: %v", api, err)
		}
		delete(f.Fail, "/aps/")
		sent := len(f.Requests())
		for _, step := range []time.Duration{time.Minute, 2 * time.Minute, 26 * time.Minute} {
			now = now.Add(step)
			_, err = r.Fetch(ctx)
			if !errors.As(err, &rl) || !rl.Held || rl.BackoffHint() <= 0 || rl.BackoffHint() > 30*time.Minute {
				t.Fatalf("%s: during the hold: %v", api, err)
			}
			if _, err := (&SwitchReader{Client: c, Serial: centraltest.SwitchSerial}).Fetch(ctx); !errors.As(err, &rl) {
				t.Errorf("%s: another reader of the client asked during the hold: %v", api, err)
			}
			f.ExpireTokens() // even a token that needs renewing is not asked for
			// a restart: a new process on the same hold file does not ask either
			forgetStores()
			c2, err := NewClient(o)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := (&APReader{Client: c2, Serial: centraltest.APSerial, Now: o.Now}).Fetch(ctx); !errors.As(err, &rl) || !rl.Held {
				t.Errorf("%s: a restarted service asked during the hold: %v", api, err)
			}
		}
		if got := len(f.Requests()); got != sent {
			t.Fatalf("%s: %d request(s) were sent during the hold", api, got-sent)
		}
		if !strings.Contains(logs.String(), "the reply's headers: ") || !strings.Contains(logs.String(), "Retry-After=1800") || strings.Contains(logs.String(), "SYNTH") {
			t.Errorf("%s: the refusal's headers are not in the log, or a token is:\n%s", api, logs.String())
		}
		if n := strings.Count(logs.String(), "Central refused with HTTP 429. Nothing is sent"); n != 1 {
			t.Errorf("%s: the refusal was logged %d times, want once:\n%s", api, n, logs.String())
		}
		if fi, err := os.Stat(o.HoldFile); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: hold file: %v", api, err)
		}
		now = now.Add(2 * time.Minute) // 31 minutes after the refusal
		if _, err := r.Fetch(ctx); err != nil {
			t.Fatalf("%s: after the hold: %v", api, err)
		}
	}
}

// Retry-After as a date; a 503 with Retry-After; and a refusal that names no
// time: 15 minutes, doubling with each refusal in a row, and back to 15 after
// a success.
func TestHoldForms(t *testing.T) {
	f := centraltest.New(t, "new")
	o := options(t, f)
	now := time.Now().Truncate(time.Second)
	o.Now = func() time.Time { return now }
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	r := &APReader{Client: c, Serial: centraltest.APSerial, Now: o.Now}
	ctx := context.Background()
	hint := func() time.Duration {
		t.Helper()
		_, err := r.Fetch(ctx)
		var rl *RateLimitedError
		if !errors.As(err, &rl) || rl.Held {
			t.Fatalf("want a fresh refusal, got %v", err)
		}
		return rl.BackoffHint()
	}
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	f.Fail["/aps/"], f.RetryAfter = 503, now.Add(20*time.Minute).UTC().Format(http.TimeFormat)
	if d := hint(); d != 20*time.Minute {
		t.Errorf("503 with a date: %s", d)
	}
	f.RetryAfter = ""
	now = now.Add(21 * time.Minute)
	var se *StatusError // a 503 without Retry-After is an ordinary failure, not a hold
	if _, err := r.Fetch(ctx); !errors.As(err, &se) || se.Code != 503 {
		t.Errorf("%v", err)
	}
	f.Fail["/aps/"] = 429
	for i, want := range []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 4 * time.Hour} {
		if d := hint(); d != want {
			t.Errorf("refusal %d without Retry-After: %s, want %s", i+1, d, want)
		}
		now = now.Add(want + time.Second)
	}
	delete(f.Fail, "/aps/")
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	f.Fail["/aps/"] = 429
	if d := hint(); d != 15*time.Minute {
		t.Errorf("after a success the wait starts again at 15 minutes: %s", d)
	}
}

func TestHeaderSummaryHidesWhatCouldIdentify(t *testing.T) {
	h := http.Header{}
	h.Set("Retry-After", "1800")
	h.Set("X-RateLimit-Remaining", "0")
	h.Set("Set-Cookie", "session=abc")
	h.Set("X-Request-Id", "0d6666a3-23fa")
	h.Set("X-Customer-Id", "12345")
	h.Set("Content-Type", "application/json")
	got := headerSummary(h)
	if got != "Content-Type=application/json; Retry-After=1800; Set-Cookie; X-Customer-Id; X-Ratelimit-Remaining=0; X-Request-Id" {
		t.Error(got)
	}
}
