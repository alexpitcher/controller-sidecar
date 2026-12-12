package central

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/central/centraltest"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// Everything here runs against the fake stream of centraltest, which is BUILT
// FROM DOCUMENTATION (docs/39): these tests show the connector agrees with
// HPE's streaming pages and .proto files, not with Central.

const (
	ct          = centraltest.StreamClients
	apS         = centraltest.StreamAP
	streamNewCl = "02:00:00:c1:00:77" // a client only the stream knows
)

var evSeq int

// emit sends one event with a fresh id.
func emit(f *centraltest.Fake, path, kind string, data centraltest.PB) {
	evSeq++
	prefix := centraltest.PrefixAP
	if path == ct {
		prefix = centraltest.PrefixClients
	}
	f.Emit(path, centraltest.CloudEvent(fmt.Sprintf("ev-%d", evSeq), prefix+kind, time.Now(), data, 6))
}

func streamReader(t testing.TB, f *centraltest.Fake) *APReader {
	t.Helper()
	r := apReader(t, f)
	r.Stream = true
	t.Cleanup(func() { r.Close(context.Background()) })
	return r
}

// eventually waits for a condition the code exposes; it never asserts on
// elapsed time.
func eventually(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

// lockedBuf is a log destination that can be read while it is written.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// shifted is a clock that can be moved forward.
type shifted struct {
	mu sync.Mutex
	by time.Duration
}

func (c *shifted) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return time.Now().Add(c.by) }
func (c *shifted) set(d time.Duration) {
	c.mu.Lock()
	c.by = d
	c.mu.Unlock()
}

// started returns a streaming reader that has made its REST read and whose
// two streams are connected.
func started(t testing.TB, f *centraltest.Fake) *APReader { return startedAt(t, f, nil) }

func startedAt(t testing.TB, f *centraltest.Fake, clock func() time.Time) *APReader {
	t.Helper()
	r := streamReader(t, f)
	r.Now = clock
	if _, err := r.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	// connected as the reader sees it, not only as the fake does
	eventually(t, "both streams connected", r.StreamConnected)
	return r
}

// until fetches until ok says the snapshot is the one waited for.
func until(t testing.TB, r *APReader, what string, ok func(model.APSnapshot) bool) model.APSnapshot {
	t.Helper()
	var s model.APSnapshot
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		var err error
		if s, err = r.Fetch(context.Background()); err != nil {
			t.Fatal(err)
		}
		if ok(s) {
			return s
		}
	}
	t.Fatalf("never seen: %s", what)
	return s
}

func hasClient(s model.APSnapshot, mac string) bool {
	for _, c := range s.Clients {
		if c.MAC == mac {
			return true
		}
	}
	return false
}

func restCalls(f *centraltest.Fake) int {
	n := 0
	for _, r := range f.Requests() {
		if strings.HasPrefix(r.Path, "/network-monitoring/") && !strings.HasSuffix(r.Path, "-events") {
			n++
		}
	}
	return n
}

func TestStreamingReaderPassesTheConnectorSuite(t *testing.T) {
	f := centraltest.New(t, "new")
	conformance.RunAP(t, func(t *testing.T) connector.APReader { return streamReader(t, f) })
}

// The stream changes the picture with no further REST request.
func TestStreamEventsChangeTheSnapshotWithoutAnotherRESTRead(t *testing.T) {
	f := centraltest.New(t, "new")
	r := started(t, f)
	before := restCalls(f)
	now := time.Now()

	// the 5 GHz radio moves to channel 149, 40 MHz, 12 dBm; its counters and airtime arrive
	emit(f, apS, "state.radio", centraltest.APState(2, now, centraltest.APSerial).Str(6, centraltest.Radio5).Str(7, "149+").Int(8, 12).Int(10, 2).Int(13, 1).Int(20, 149).Int(22, 2))
	emit(f, apS, "stats.radio", centraltest.APStat(now, centraltest.APSerial).Str(5, centraltest.Radio5).Int(6, 2).Int(8, 1111).Int(9, 2222).Int(10, int64(uint32(0xffffffa1))).Int(12, 33).Int(13, 7).Int(14, 9))
	emit(f, apS, "stats.device", centraltest.APStat(now, centraltest.APSerial).Float(5, 61.5).Float(6, 70.25))
	emit(f, apS, "state.port", centraltest.APState(2, now, centraltest.APSerial).Int(6, 1).Str(7, "eth1").Int(11, 1))
	// a new client, then its counters
	emit(f, ct, "state", centraltest.ClientState(streamNewCl, centraltest.APSerial, 2, now, centraltest.Radio5, centraltest.SSID, "5GHZ", "149", 29))
	emit(f, ct, "stats", centraltest.ClientStats(streamNewCl, centraltest.APSerial, now, 500, 600, 50, 60, 5, 6, 30))

	// each stream delivers in order: wait for the LAST event sent on each
	// (the port state on ap-events, the client's counters on clients-events)
	s := until(t, r, "the last event of each stream: eth1 up and the client's counters", func(s model.APSnapshot) bool {
		port := false
		for _, p := range s.Ports {
			if up, ok := p.Up.Get(); p.Name == "eth1" && ok && up {
				port = true
			}
		}
		for _, c := range s.Clients {
			if _, ok := c.TxBytes.Get(); c.MAC == streamNewCl && ok {
				return port
			}
		}
		return false
	})
	some(t, "cpu", s.CPUPct, 61.5)
	rd := radio(t, s, "5")
	some(t, "channel", rd.Channel, 149)
	some(t, "width", rd.WidthMHz, 40)
	some(t, "power", rd.TxPowerDBm, 12)
	some(t, "noise", rd.NoiseFloorDBm, -95)
	some(t, "utilisation", rd.UtilAllPct, 33)
	some(t, "tx bytes", rd.TxBytes, int64(1111))
	some(t, "rx bytes", rd.RxBytes, int64(2222))
	some(t, "clients on 5", rd.NumClients, 2)
	some(t, "memory", s.MemPct, 70.25)
	// the other radios are as REST gave them
	some(t, "2.4 channel", radio(t, s, "2.4").Channel, 6)
	if _, ok := radio(t, s, "2.4").TxBytes.Get(); ok {
		t.Error("a radio the stream gave no counters for has counters")
	}
	for _, p := range s.Ports {
		if p.Name == "eth1" {
			some(t, "eth1 up", p.Up, true)
			if _, ok := p.SpeedMbps.Get(); ok {
				t.Error("the stream's port speed is the port's maximum and must not become the link speed")
			}
		}
	}
	c := apClient(t, s, streamNewCl)
	if c.Band != "5" || c.SSID != centraltest.SSID || c.BSSID != centraltest.BSSID5 || c.Proto != "ax" {
		t.Errorf("client = %+v", c)
	}
	some(t, "client channel", c.Channel, 149)
	some(t, "client snr", c.SNR, 30.0)
	some(t, "client tx", c.TxBytes, int64(500))
	some(t, "client rx packets", c.RxPkts, int64(60))
	some(t, "client tx retries", c.TxRetries, int64(5))
	some(t, "client vlan", c.VLAN, 20)
	if _, ok := c.RSSI.Get(); ok {
		t.Error("the stream carries no signal strength; one was made up")
	}
	if c.Hostname != "" || c.IP != "" {
		t.Error("client names are opt-in")
	}
	if len(s.Clients) != 4 {
		t.Errorf("%d clients, want the three of the REST read and the streamed one", len(s.Clients))
	}
	if got := restCalls(f); got != before {
		t.Errorf("%d REST request(s) were made for stream events", got-before)
	}
	if time.Since(s.ObservedAt) > time.Minute {
		t.Errorf("a connected stream makes the snapshot current; observed %s", s.ObservedAt)
	}
}

// Events about any other device are dropped: nothing of them is kept.
func TestEventsAboutOtherDevicesAreNotKept(t *testing.T) {
	f := centraltest.New(t, "new")
	r := started(t, f)
	now := time.Now()
	other := "02:00:00:a0:01:20"
	emit(f, apS, "state.radio", centraltest.APState(2, now, centraltest.OtherSerial).Str(6, other).Int(10, 2).Int(13, 1).Int(20, 161))
	emit(f, apS, "state.virtual_access_point", centraltest.APState(1, now, centraltest.OtherSerial).Str(6, other).Str(7, "02:00:00:a0:01:29").Str(8, "synthetic-elsewhere"))
	emit(f, ct, "state", centraltest.ClientState("02:00:00:c1:01:99", centraltest.OtherSerial, 2, now, other, "synthetic-elsewhere", "5GHZ", "161", 20))
	emit(f, ct, "stats", centraltest.ClientStats("02:00:00:c1:01:99", centraltest.OtherSerial, now, 1, 1, 1, 1, 0, 0, 20))
	// a marker event of ours, sent last, shows the others were handled
	emit(f, apS, "stats.device", centraltest.APStat(now, centraltest.APSerial).Float(5, 11).Float(6, 12))
	emit(f, ct, "state", centraltest.ClientState(streamNewCl, centraltest.APSerial, 2, now, centraltest.Radio5, centraltest.SSID, "5GHZ", "36", 29))
	s := until(t, r, "the marker events", func(s model.APSnapshot) bool {
		v, _ := s.CPUPct.Get()
		return v == 11 && hasClient(s, streamNewCl)
	})
	if hasClient(s, "02:00:00:c1:01:99") || len(s.Radios) != 3 || len(s.WLANs) != 2 {
		t.Errorf("another device's events reached the snapshot: %+v", s)
	}
	r.st.mu.Lock()
	defer r.st.mu.Unlock()
	if len(r.st.radios) != 0 || len(r.st.vaps) != 0 || len(r.st.clients) != 1 || len(r.st.gone) != 0 {
		t.Errorf("state kept about another device: %d radios, %d BSSIDs, %d clients, %d departed", len(r.st.radios), len(r.st.vaps), len(r.st.clients), len(r.st.gone))
	}
}

func TestDuplicateAndOutOfOrderEvents(t *testing.T) {
	f := centraltest.New(t, "new")
	r := started(t, f)
	now := time.Now()
	newer := centraltest.APState(2, now, centraltest.APSerial).Str(6, centraltest.Radio5).Int(10, 2).Int(13, 1).Int(20, 100)
	older := centraltest.APState(2, now.Add(-30*time.Second), centraltest.APSerial).Str(6, centraltest.Radio5).Int(10, 2).Int(13, 1).Int(20, 44)
	f.Emit(apS, centraltest.CloudEvent("dup-1", centraltest.PrefixAP+"state.radio", now, newer, 6))
	f.Emit(apS, centraltest.CloudEvent("late-1", centraltest.PrefixAP+"state.radio", now, older, 6)) // arrives after, says before
	// the same event id again with other content: a duplicate is not applied
	f.Emit(apS, centraltest.CloudEvent("dup-1", centraltest.PrefixAP+"state.radio", now,
		centraltest.APState(2, now.Add(time.Second), centraltest.APSerial).Str(6, centraltest.Radio5).Int(10, 2).Int(13, 1).Int(20, 161), 6))
	emit(f, apS, "stats.device", centraltest.APStat(now, centraltest.APSerial).Float(5, 13).Float(6, 14))
	s := until(t, r, "the marker", func(s model.APSnapshot) bool { v, _ := s.CPUPct.Get(); return v == 13 })
	some(t, "channel", radio(t, s, "5").Channel, 100)
	st, _, _ := r.feeds[0].snapshotStats()
	if st.Duplicates != 1 || r.st.outOfDate != 1 {
		t.Errorf("duplicates %d (want 1), out of date %d (want 1)", st.Duplicates, r.st.outOfDate)
	}
}

// The three data fields of the envelope are all read, and garbage is counted
// and survived.
func TestEnvelopeFormsAndMalformedMessages(t *testing.T) {
	f := centraltest.New(t, "new")
	r := started(t, f)
	now := time.Now()
	for i, field := range []int{6, 7, 8} {
		f.Emit(apS, centraltest.CloudEvent(fmt.Sprintf("form-%d", field), centraltest.PrefixAP+"stats.device", time.Time{},
			centraltest.APStat(now.Add(time.Duration(i)*time.Second), centraltest.APSerial).Float(5, float32(20+i)).Float(6, 30), field))
		until(t, r, fmt.Sprintf("an event with its data in field %d", field), func(s model.APSnapshot) bool { v, _ := s.CPUPct.Get(); return v == float64(20+i) })
	}
	f.Emit(apS, []byte{0xff, 0xff, 0xff})
	f.Emit(apS, []byte("not protobuf at all"))
	f.Emit(apS, centraltest.CloudEvent("no-type", "", now, centraltest.PB{}, 6))
	f.Emit(apS, centraltest.CloudEvent("bad-data", centraltest.PrefixAP+"stats.device", now, centraltest.PB{0xff, 0xff}, 6))
	emit(f, apS, "stats.device", centraltest.APStat(now.Add(time.Minute), centraltest.APSerial).Float(5, 44).Float(6, 30))
	until(t, r, "an event after garbage", func(s model.APSnapshot) bool { v, _ := s.CPUPct.Get(); return v == 44 })
	if st, _, _ := r.feeds[0].snapshotStats(); st.Malformed < 3 {
		t.Errorf("malformed = %d, want at least 3", st.Malformed)
	}
	// out-of-range statistics stay out
	emit(f, apS, "stats.device", centraltest.APStat(now.Add(2*time.Minute), centraltest.APSerial).Float(5, 250).Float(6, 31))
	s := until(t, r, "the next statistics", func(s model.APSnapshot) bool { v, _ := s.MemPct.Get(); return v == 31 })
	if v, _ := s.CPUPct.Get(); v == 250 {
		t.Error("a CPU load of 250 % was reported")
	}
}

func TestClientsLeaveRoamAndAgeOut(t *testing.T) {
	f := centraltest.New(t, "new")
	var clk shifted
	clock := clk.now
	r := startedAt(t, f, clock)
	now := time.Now()

	// a client REST listed disconnects: the stream removes it
	emit(f, ct, "state", centraltest.ClientState(centraltest.Client24, centraltest.APSerial, 3, now, centraltest.Radio24, centraltest.SSID, "2.4GHZ", "6", 0))
	// a client REST listed is seen connected to another AP: it roamed
	emit(f, ct, "state", centraltest.ClientState(centraltest.Client5, centraltest.APSerial, 2, now, centraltest.Radio5, centraltest.SSID, "5GHZ", "36", 40))
	emit(f, ct, "state", centraltest.ClientState(centraltest.Client5, centraltest.OtherSerial, 2, now.Add(time.Second), "02:00:00:a0:01:20", centraltest.SSID, "5GHZ", "44", 35))
	// a stale event of the old AP must not bring it back
	emit(f, ct, "state", centraltest.ClientState(centraltest.Client5, centraltest.APSerial, 2, now.Add(-time.Minute), centraltest.Radio5, centraltest.SSID, "5GHZ", "36", 40))
	emit(f, ct, "state", centraltest.ClientState(streamNewCl, centraltest.APSerial, 2, now, centraltest.Radio6, centraltest.SSID, "6GHZ", "37", 33))
	s := until(t, r, "the departures", func(s model.APSnapshot) bool {
		return hasClient(s, streamNewCl) && !hasClient(s, centraltest.Client24) && !hasClient(s, centraltest.Client5)
	})
	if !hasClient(s, centraltest.Client6) {
		t.Error("a client the stream said nothing about was removed")
	}
	some(t, "clients on 2.4", radio(t, s, "2.4").NumClients, 0)

	// nothing more is heard of the streamed client: it ages out, the quiet
	// REST one stays (REST is the authority on clients the stream is silent on)
	clk.set(29 * time.Minute)
	if s, _ := r.Fetch(context.Background()); !hasClient(s, streamNewCl) {
		t.Error("the client aged out too early")
	}
	r.ClientAgeOut = 10 * time.Minute
	s2, err := r.Fetch(context.Background())
	if err != nil || hasClient(s2, streamNewCl) {
		t.Errorf("a client not heard of for 29 minutes is still shown with a 10 minute age-out (err %v)", err)
	}
	// it comes back when it is heard of again
	emit(f, ct, "state", centraltest.ClientState(centraltest.Client24, centraltest.APSerial, 2, clock(), centraltest.Radio24, centraltest.SSID, "2.4GHZ", "6", 22))
	until(t, r, "the returned client", func(s model.APSnapshot) bool { return hasClient(s, centraltest.Client24) })
}

func TestClientCacheIsBounded(t *testing.T) {
	st := newStreamState(centraltest.APSerial, time.Now)
	for i := 0; i < maxStreamClients+50; i++ {
		mac := fmt.Sprintf("02:00:00:%02x:%02x:%02x", i>>16, i>>8&0xff, i&0xff)
		ev := event{typ: evPrefixClient + "state", at: time.Now(), data: centraltest.ClientState(mac, centraltest.APSerial, 2, time.Now(), centraltest.Radio5, centraltest.SSID, "5GHZ", "36", 30)}
		if !st.apply(ev) {
			t.Fatal("not applied")
		}
	}
	if len(st.clients) != maxStreamClients {
		t.Errorf("%d clients held, bound is %d", len(st.clients), maxStreamClients)
	}
	for i := 0; i < 3*maxStreamClients; i++ {
		st.drop(fmt.Sprintf("02:00:01:%02x:%02x:%02x", i>>16, i>>8&0xff, i&0xff), time.Now())
	}
	if len(st.gone) > 2*maxStreamClients {
		t.Errorf("%d departures remembered", len(st.gone))
	}
}

func TestNetworksFollowTheStream(t *testing.T) {
	f := centraltest.New(t, "new")
	r := started(t, f)
	now := time.Now()
	// the guest network is disabled; a new BSSID appears for the main one on 5 GHz
	emit(f, apS, "state.wlan", centraltest.APState(2, now, centraltest.APSerial).Str(6, centraltest.GuestSSID).Int(10, 2).Int(11, 0))
	emit(f, apS, "state.virtual_access_point", centraltest.APState(2, now, centraltest.APSerial).Str(6, centraltest.Radio5).Str(7, "02:00:00:a0:00:2f").Str(8, centraltest.SSID))
	// a radio goes down
	emit(f, apS, "state.radio", centraltest.APState(2, now, centraltest.APSerial).Str(6, centraltest.Radio24).Int(10, 1).Int(13, 2))
	s := until(t, r, "the changed networks", func(s model.APSnapshot) bool { return len(s.WLANs) == 1 && len(s.Radios) == 2 })
	if s.WLANs[0].SSID != centraltest.SSID || s.WLANs[0].BSSIDs["5"] != "02:00:00:a0:00:2f" || s.WLANs[0].BSSIDs["6"] != centraltest.BSSID6 {
		t.Errorf("networks = %+v", s.WLANs)
	}
	// the REST read's own maps were not written to
	if r.base.WLANs[0].BSSIDs["5"] != centraltest.BSSID5 || len(r.base.Radios) != 3 {
		t.Error("the overlay changed the REST read it was laid over")
	}
	// a deleted BSSID is not reported
	emit(f, apS, "state.virtual_access_point", centraltest.APState(3, now.Add(time.Second), centraltest.APSerial).Str(6, centraltest.Radio6).Str(7, centraltest.BSSID6).Str(8, centraltest.SSID))
	until(t, r, "the deleted BSSID", func(s model.APSnapshot) bool { return len(s.WLANs) == 1 && s.WLANs[0].BSSIDs["6"] == "" })
}

// REST is read again only at the reconcile interval, and then wins over what
// the stream said before it.
func TestRESTReconcilesTheStream(t *testing.T) {
	f := centraltest.New(t, "new")
	var clk shifted
	clock := clk.now
	r := startedAt(t, f, clock)
	emit(f, apS, "state.radio", centraltest.APState(2, time.Now(), centraltest.APSerial).Str(6, centraltest.Radio5).Int(10, 2).Int(13, 1).Int(20, 149))
	until(t, r, "the streamed channel", func(s model.APSnapshot) bool { v, _ := radio(t, s, "5").Channel.Get(); return v == 149 })
	n := restCalls(f)
	for i := 0; i < 20; i++ {
		r.Fetch(context.Background())
	}
	if restCalls(f) != n {
		t.Fatalf("%d REST requests in 20 reads inside the reconcile interval", restCalls(f)-n)
	}
	clk.set(31 * time.Minute)
	s, err := r.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := restCalls(f) - n; got != 3 {
		t.Errorf("the reconcile made %d REST requests, want 3 (details, radios, clients; BSSIDs are hourly)", got)
	}
	some(t, "channel after the reconcile", radio(t, s, "5").Channel, 36)

	// a failed reconcile does not fail the read: the stream carries on
	clk.set(62 * time.Minute)
	f.Fail["/aps/"] = http.StatusInternalServerError
	s, err = r.Fetch(context.Background())
	if err != nil || len(s.Radios) != 3 {
		t.Fatalf("a failed reconcile failed the read: %v", err)
	}
}

// With the stream down the snapshot is the REST read at its own age, and says so.
func TestAQuietStreamIsCurrentAndADeadOneIsNot(t *testing.T) {
	f := centraltest.New(t, "new")
	var clk shifted
	r := startedAt(t, f, clk.now)
	clk.set(20 * time.Minute)
	s, _ := r.Fetch(context.Background())
	if age := r.now().Sub(s.ObservedAt); age > time.Minute {
		t.Errorf("a connected stream that sent nothing for 20 minutes made the snapshot %s old: quiet is not disconnected", age)
	}
	if up, ok := s.Connected.Get(); !ok || !up {
		t.Error("a quiet stream changed the access point's state")
	}
	// now the stream cannot be had at all
	f.Fail["-events"] = http.StatusServiceUnavailable
	f.DropStreams()
	s = until(t, r, "the stream being down", func(s model.APSnapshot) bool { return r.now().Sub(s.ObservedAt) > 19*time.Minute })
	if !strings.Contains(strings.Join(s.Warnings, "\n"), "stream is not connected") {
		t.Errorf("warnings = %q", s.Warnings)
	}
	if len(s.Radios) != 3 || s.Health != model.SourceOK {
		t.Error("the REST read was lost with the stream")
	}
}

func TestStreamReconnectsAndHearsWhatWasQueued(t *testing.T) {
	f := centraltest.New(t, "new")
	r := started(t, f)
	id := f.Streams()[0].SubscriberID
	f.DropStreams()
	emit(f, apS, "stats.device", centraltest.APStat(time.Now(), centraltest.APSerial).Float(5, 77).Float(6, 30)) // queued by the fake, as Central does for 15 minutes
	until(t, r, "the queued event after the reconnect", func(s model.APSnapshot) bool { v, _ := s.CPUPct.Get(); return v == 77 })
	for _, s := range f.Streams() {
		if s.SubscriberID != id || !uuidOK.MatchString(id) {
			t.Errorf("subscriber id %q then %q: it must be one UUID for every connection", id, s.SubscriberID)
		}
		if !strings.HasPrefix(s.Auth, "Bearer SYNTH-ACCESS-TOKEN-") {
			t.Error("a stream was opened without the bearer token")
		}
		want := centraltest.PrefixAP + "state.device"
		if s.Path == ct {
			want = centraltest.PrefixClients + "state," + centraltest.PrefixClients + "stats"
		}
		if !strings.HasPrefix(s.EventTypes, want) {
			t.Errorf("%s asked for event types %q", s.Path, s.EventTypes)
		}
	}
	// closed by Central with a close frame: the same
	f.CloseStreams(1008)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && !(len(f.Streams()) >= 6 && f.OpenStreams() == 2); time.Sleep(5 * time.Millisecond) {
	}
	emit(f, apS, "stats.device", centraltest.APStat(time.Now().Add(time.Second), centraltest.APSerial).Float(5, 78).Float(6, 30))
	until(t, r, "an event after Central closed the stream", func(s model.APSnapshot) bool { v, _ := s.CPUPct.Get(); return v == 78 })
}

// The stream is left and rejoined with a new token before the old one ends.
func TestStreamIsRenewedBeforeTheTokenEnds(t *testing.T) {
	f := centraltest.New(t, "new")
	f.TokenLife = 600 // renewed from two minutes before its end
	var clk shifted
	o := options(t, f)
	o.Now = clk.now
	o.StreamPing = 20 * time.Millisecond
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	r := &APReader{Client: c, Serial: centraltest.APSerial, Stream: true}
	defer r.Close(context.Background())
	if _, err := r.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "both streams connected", r.StreamConnected)
	if n := len(f.Streams()); n != 2 || f.TokensIssued() != 1 {
		t.Fatalf("%d connections and %d tokens while the token is good", n, f.TokensIssued())
	}
	clk.set(8*time.Minute + time.Second)
	eventually(t, "each stream reopened once after the token was renewed", func() bool {
		return f.TokensIssued() >= 2 && len(f.Streams()) >= 4 && f.OpenStreams() == 2 && r.StreamConnected()
	})
	ss := f.Streams()
	if len(ss) != 4 || ss[3].Auth == ss[0].Auth || ss[2].Auth == ss[0].Auth {
		t.Errorf("%d connections in all, want each of the two reopened once with the new token", len(ss))
	}
	if f.TokensIssued() != 2 {
		t.Errorf("%d tokens issued, want 2", f.TokensIssued())
	}
}

// A 429 to the streaming connection holds everything, REST included, and is
// remembered across a restart.
func TestARefusedStreamHoldsEverything(t *testing.T) {
	f := centraltest.New(t, "new")
	f.Fail["-events"], f.RetryAfter = http.StatusTooManyRequests, "1800"
	o := options(t, f)
	o.HoldFile = filepath.Join(t.TempDir(), "central-hold.json")
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	r := &APReader{Client: c, Serial: centraltest.APSerial, Stream: true}
	defer r.Close(context.Background())
	r.Fetch(context.Background())
	for end := time.Now().Add(5 * time.Second); c.heldFor() == 0 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	if left := c.heldFor(); left < 29*time.Minute {
		t.Fatalf("held for %s after a 429 with Retry-After 1800", left)
	}
	time.Sleep(50 * time.Millisecond)
	n := len(f.Requests())
	if _, err := (&APReader{Client: c, Serial: centraltest.APSerial}).Fetch(context.Background()); err == nil {
		t.Error("a REST read went out during the hold")
	}
	time.Sleep(100 * time.Millisecond)
	if got := len(f.Requests()); got != n {
		t.Errorf("%d request(s) sent during the hold", got-n)
	}
	if up := f.Count("-events"); up > 2 {
		t.Errorf("%d streaming connections were tried; one refusal per endpoint at most", up)
	}
	log.SetOutput(os.Stderr)
	if out := buf.String(); !strings.Contains(out, "streaming connection was refused with HTTP 429") || strings.Contains(out, "SYNTH-") {
		t.Errorf("log = %s", out)
	}
	// a new process
	forgetStores()
	c2, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	if c2.heldFor() < 29*time.Minute {
		t.Error("the hold did not survive a restart")
	}
}

// No entitlement, or a cluster without streaming: the reader carries on with
// REST, says so once, and does not ask again for a quarter of an hour.
func TestWithoutStreamingTheReaderIsARESTReader(t *testing.T) {
	for _, code := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusBadRequest} {
		f := centraltest.New(t, "new")
		f.Fail["-events"] = code
		var buf lockedBuf
		log.SetOutput(&buf)
		r := streamReader(t, f)
		s, err := r.Fetch(context.Background())
		if err != nil || len(s.Radios) != 3 || len(s.Clients) != 3 {
			log.SetOutput(os.Stderr)
			t.Fatalf("HTTP %d to the stream broke the read: %v", code, err)
		}
		// each stream says it once, after its refusal; then it waits 15 minutes
		eventually(t, "both streams said they are not available", func() bool { return strings.Count(buf.String(), "not available") >= 2 })
		log.SetOutput(os.Stderr)
		if n := f.Count("-events"); n != 2 {
			t.Errorf("HTTP %d: %d streaming connections tried, want one per endpoint", code, n)
		}
		if n := strings.Count(buf.String(), "not available"); n != 2 {
			t.Errorf("HTTP %d: said %d times that streaming is not available, want once per endpoint:\n%s", code, n, buf.String())
		}
		if r.Client.heldFor() != 0 {
			t.Errorf("HTTP %d is not a rate refusal and must not hold REST", code)
		}
	}
}

// The connector sends nothing over a stream but control frames, and answers
// Central's pings.
func TestNothingIsWrittenToAStream(t *testing.T) {
	f := centraltest.New(t, "new")
	o := options(t, f)
	o.StreamPing = 10 * time.Millisecond
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	r := &APReader{Client: c, Serial: centraltest.APSerial, Stream: true}
	if _, err := r.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.WaitStreams(t, 2)
	f.PingStreams()
	emit(f, apS, "stats.device", centraltest.APStat(time.Now(), centraltest.APSerial).Float(5, 5).Float(6, 5))
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if p, _ := f.StreamCounts(); p >= 2 {
			break
		}
	}
	pings, data := f.StreamCounts()
	if pings < 2 || data != 0 {
		t.Errorf("pings %d (want some), data frames sent to Central %d (want none)", pings, data)
	}
	if f.OpenStreams() != 2 {
		t.Error("a ping from Central ended the stream")
	}
	r.Close(context.Background())
	f.WaitStreams(t, 0) // Close ends the connections
	if err := r.Close(context.Background()); err != nil {
		t.Error(err)
	}
	for _, q := range f.Requests() {
		if q.Method != http.MethodGet && q.Path != "/as/token.oauth2" {
			t.Errorf("sent %s %s", q.Method, q.Path)
		}
	}
}

// Two readers of one account share one connection per endpoint.
func TestReadersOfOneAccountShareTheStreams(t *testing.T) {
	f := centraltest.New(t, "new")
	c := client(t, f)
	a := &APReader{Client: c, Serial: centraltest.APSerial, Stream: true}
	b := &APReader{Client: c, Serial: centraltest.OtherSerial, Stream: true}
	a.startStream()
	b.startStream()
	f.WaitStreams(t, 2)
	emit(f, apS, "stats.device", centraltest.APStat(time.Now(), centraltest.OtherSerial).Float(5, 9).Float(6, 9))
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		b.st.mu.Lock()
		got := b.st.hasSys
		b.st.mu.Unlock()
		if got {
			break
		}
	}
	a.st.mu.Lock()
	if a.st.hasSys || !func() bool { b.st.mu.Lock(); defer b.st.mu.Unlock(); return b.st.hasSys }() {
		t.Error("an event went to the wrong reader")
	}
	a.st.mu.Unlock()
	a.Close(context.Background())
	if f.OpenStreams() != 2 {
		t.Error("closing one reader closed the stream the other uses")
	}
	b.Close(context.Background())
	f.WaitStreams(t, 0)
}

// The probe describes what arrived and prints no value.
func TestStreamProbePrintsNoValue(t *testing.T) {
	f := centraltest.New(t, "new")
	r := streamReader(t, f)
	n := restCalls(f)
	st := r.startStream() // as the probe does; the events are then waited for, not timed
	eventually(t, "both streams connected", r.StreamConnected)
	now := time.Now()
	emit(f, apS, "state.radio", centraltest.APState(2, now, centraltest.APSerial).Str(6, centraltest.Radio5).Str(7, "149").Int(8, 12).Int(10, 2).Int(13, 1).Int(20, 149))
	emit(f, apS, "state.virtual_access_point", centraltest.APState(1, now, centraltest.APSerial).Str(6, centraltest.Radio5).Str(7, centraltest.BSSID5).Str(8, centraltest.SSID))
	emit(f, ct, "state", centraltest.ClientState(streamNewCl, centraltest.APSerial, 2, now, centraltest.Radio5, centraltest.SSID, "5GHZ", "149", 29))
	emit(f, ct, "state", centraltest.ClientState("02:00:00:c1:01:99", centraltest.OtherSerial, 2, now, "02:00:00:a0:01:20", "synthetic-elsewhere", "5GHZ", "161", 20))
	eventually(t, "the last event of each stream handled", func() bool {
		st.mu.Lock()
		vaps := len(st.vaps)
		st.mu.Unlock()
		cs, _, _ := r.feeds[1].snapshotStats()
		return vaps == 1 && cs.OtherDevices == 1
	})
	out := strings.Join(r.ProbeStream(context.Background(), time.Millisecond), "\n")
	for _, want := range []string{"stream ap-events: connected now: true", "state.radio: 1 event(s)", "primary_chan x1", "clients.state: 1 event(s)", "about other devices, not kept: 1", "1 client(s)"} {
		if !strings.Contains(out, want) {
			t.Errorf("probe output lacks %q:\n%s", want, out)
		}
	}
	for _, never := range []string{centraltest.SSID, centraltest.BSSID5, centraltest.Radio5, streamNewCl, centraltest.APSerial, centraltest.OtherSerial, centraltest.HostName, centraltest.ClientIP,
		"synthetic-elsewhere", "02:00:00", "SYNTH-", centraltest.ClientID, "149"} {
		if strings.Contains(out, never) {
			t.Errorf("probe output holds %q:\n%s", never, out)
		}
	}
	if restCalls(f) != n {
		t.Error("the stream probe made a REST request")
	}
}

// Nothing secret reaches a log line or an error of the streaming code.
func TestStreamingKeepsSecretsOutOfLogsAndErrors(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	var errs []string
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests, http.StatusInternalServerError} {
		f := centraltest.New(t, "new")
		f.Fail["-events"], f.RetryAfter = code, "60"
		r := streamReader(t, f)
		r.Fetch(context.Background())
		for end := time.Now().Add(3 * time.Second); f.Count("-events") < 2 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		}
		errs = append(errs, strings.Join(r.ProbeStream(context.Background(), 20*time.Millisecond), "\n"))
		r.Close(context.Background())
	}
	// a server that is not a WebSocket server, and one that is not there
	_, err := wsDial(context.Background(), "ws://127.0.0.1:1/x?event-types=secret-query", http.Header{"Authorization": {"Bearer SYNTH-ACCESS-TOKEN-9999"}}, nil)
	errs = append(errs, fmt.Sprint(err))
	_, err = wsDial(context.Background(), "ws://example.invalid/x", nil, nil)
	errs = append(errs, fmt.Sprint(err))
	log.SetOutput(os.Stderr)
	all := buf.String() + strings.Join(errs, "\n")
	for _, never := range []string{centraltest.ClientCred, "SYNTH-ACCESS-TOKEN", centraltest.ClientID, "Bearer", "secret-query", "127.0.0.1"} {
		if strings.Contains(all, never) {
			t.Errorf("%q reached a log line or an error:\n%s", never, all)
		}
	}
	if !strings.Contains(fmt.Sprint(errs), "must be wss") {
		t.Errorf("a plain ws:// connection to another host was not refused: %v", errs)
	}
}

func TestSubscriberID(t *testing.T) {
	a, b := NewSubscriberID(), NewSubscriberID()
	if a == b || !uuidOK.MatchString(a) {
		t.Errorf("subscriber ids %q, %q", a, b)
	}
	f := centraltest.New(t, "new")
	o := options(t, f)
	o.SubscriberID = "not-a-uuid"
	if _, err := NewClient(o); err == nil {
		t.Error("a subscriber id that is not a UUID was accepted")
	}
}

// ---- the switch stream ----

const swS = centraltest.StreamSwitch

func emitSw(f *centraltest.Fake, kind string, which int, body centraltest.PB) {
	evSeq++
	f.Emit(swS, centraltest.CloudEvent(fmt.Sprintf("sw-%d", evSeq), centraltest.PrefixSwitch+kind, time.Now(), centraltest.SwitchEvent(which, body), 8))
}

func streamSwitch(t testing.TB, f *centraltest.Fake, clock func() time.Time) *SwitchReader {
	t.Helper()
	r := swReader(t, f)
	r.Stream, r.Now = true, clock
	t.Cleanup(func() { r.Close(context.Background()) })
	if _, err := r.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the switch stream connected", r.StreamConnected)
	return r
}

func swPort(t testing.TB, s model.SwitchSnapshot, id string) model.Port {
	t.Helper()
	for _, p := range s.Ports {
		if p.NativeID == id {
			return p
		}
	}
	t.Fatalf("no port %s", id)
	return model.Port{}
}

func swUntil(t testing.TB, r *SwitchReader, what string, ok func(model.SwitchSnapshot) bool) model.SwitchSnapshot {
	t.Helper()
	var s model.SwitchSnapshot
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		var err error
		if s, err = r.Fetch(context.Background()); err != nil {
			t.Fatal(err)
		}
		if ok(s) {
			return s
		}
	}
	t.Fatalf("never seen: %s", what)
	return s
}

func TestStreamingSwitchReaderPassesTheConnectorSuite(t *testing.T) {
	f := centraltest.New(t, "new")
	conformance.RunSwitch(t, func(t *testing.T) connector.SwitchReader {
		r := swReader(t, f)
		r.Stream = true
		t.Cleanup(func() { r.Close(context.Background()) })
		return r
	})
}

func TestSwitchStreamChangesTheSnapshotWithoutAnotherRESTRead(t *testing.T) {
	f := centraltest.New(t, "new")
	var clk shifted
	r := streamSwitch(t, f, clk.now)
	before, _ := r.Fetch(context.Background())
	n := restCalls(f)
	now := time.Now()
	// port 1/1/2 comes up at 2.5 Gb/s full duplex; 1/1/1 goes down; counters for 1/1/2
	emitSw(f, "-interface.state", 2, centraltest.SwitchState(3, now, centraltest.SwitchSerial).Str(6, "1/1/2").Int(10, 2).Int(17, 1).Int(18, 1).Int(19, 10))
	emitSw(f, "-interface.state", 2, centraltest.SwitchState(3, now, centraltest.SwitchSerial).Str(6, "1/1/1").Int(10, 2).Int(17, 2).Int(18, 1).Int(19, 4))
	emitSw(f, "-interface.stats", 7, centraltest.SwitchStat(now, centraltest.SwitchSerial).Int(6, 1000).Int(7, 2000).Int(8, 3).Int(9, 4).Int(10, 5).Int(11, 6).Int(12, 70).Int(13, 80).Str(31, "1/1/2").Int(33, 7))
	// an interface that is not in the layout, counters with no port name, and another switch's port
	emitSw(f, "-interface.state", 2, centraltest.SwitchState(1, now, centraltest.SwitchSerial).Str(6, "vlan20").Int(17, 1))
	emitSw(f, "-interface.stats", 7, centraltest.SwitchStat(now, centraltest.SwitchSerial).Int(6, 9).Int(7, 9))
	emitSw(f, "-interface.state", 2, centraltest.SwitchState(3, now, "SGSYNTHSW99").Str(6, "1/1/3").Int(17, 2).Int(18, 2))
	emitSw(f, ".state", 1, centraltest.SwitchState(3, now, centraltest.SwitchSerial).Int(6, 3600000).Str(7, "synthetic-renamed").Int(12, 1))
	emitSw(f, ".stats", 6, centraltest.SwitchStat(now, centraltest.SwitchSerial).Int(5, 63).Int(8, 71).Int(15, 740))
	s := swUntil(t, r, "the switch statistics", func(s model.SwitchSnapshot) bool { v, _ := s.CPUPct.Get(); return v == 63 })

	p2 := swPort(t, s, "1/1/2")
	some(t, "1/1/2 link", p2.LinkUp, true)
	some(t, "1/1/2 speed", p2.SpeedMbps, int64(2500))
	some(t, "1/1/2 duplex", p2.FullDuplex, true)
	some(t, "tx bytes", p2.TxBytes, int64(1000))
	some(t, "rx bytes", p2.RxBytes, int64(2000))
	some(t, "rx errors", p2.RxErrors, int64(3))
	some(t, "tx errors", p2.TxErrors, int64(4))
	some(t, "rx dropped", p2.RxDropped, int64(5))
	some(t, "tx dropped", p2.TxDropped, int64(6))
	some(t, "rx packets", p2.RxPackets, int64(70))
	some(t, "tx packets", p2.TxPackets, int64(80))
	if p2.PoE != nil {
		some(t, "port power", p2.PoE.DrawnWatts, 7.0)
	}
	p1 := swPort(t, s, "1/1/1")
	some(t, "1/1/1 link", p1.LinkUp, false)
	if _, ok := p1.SpeedMbps.Get(); ok {
		t.Error("a port that is down has a link speed")
	}
	if _, ok := p1.TxBytes.Get(); ok {
		t.Error("a port the stream gave no counters for has counters")
	}
	// another switch's event and an interface outside the layout change nothing
	p3, was := swPort(t, s, "1/1/3"), swPort(t, before, "1/1/3")
	if p3.LinkUp != was.LinkUp || p3.AdminUp != was.AdminUp || len(s.Ports) != len(before.Ports) {
		t.Error("an event about another switch, or an interface outside the layout, reached the snapshot")
	}
	if s.Hostname != "synthetic-renamed" {
		t.Errorf("hostname %q", s.Hostname)
	}
	some(t, "memory", s.MemPct, 71.0)
	some(t, "PoE budget", s.PoEBudgetW, 740.0)
	some(t, "connected", s.Connected, true)
	if up, _ := s.UptimeSec.Get(); up < 3600 || up > 3700 {
		t.Errorf("uptime %d s, want the event's hour carried forward", up)
	}
	if restCalls(f) != n {
		t.Errorf("%d REST request(s) for stream events", restCalls(f)-n)
	}
	if r.rest.Ports[1].TxBytes != before.Ports[1].TxBytes {
		t.Error("the overlay changed the REST read it was laid over")
	}

	// an older event is dropped; the reconcile replaces what the stream said before it
	emitSw(f, "-interface.state", 2, centraltest.SwitchState(3, now.Add(-time.Minute), centraltest.SwitchSerial).Str(6, "1/1/2").Int(17, 2).Int(18, 2))
	emitSw(f, ".stats", 6, centraltest.SwitchStat(now.Add(time.Second), centraltest.SwitchSerial).Int(5, 64).Int(8, 71))
	s = swUntil(t, r, "the next statistics", func(s model.SwitchSnapshot) bool { v, _ := s.CPUPct.Get(); return v == 64 })
	some(t, "1/1/2 link after an older event", swPort(t, s, "1/1/2").LinkUp, true)
	clk.set(31 * time.Minute)
	s, err := r.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := restCalls(f) - n; got != 3 {
		t.Errorf("the reconcile made %d REST requests, want 3", got)
	}
	some(t, "1/1/2 link after the reconcile", swPort(t, s, "1/1/2").LinkUp, false)
	some(t, "the stream's counters are kept: REST has none", swPort(t, s, "1/1/2").TxBytes, int64(1000))
	if st := f.Streams()[0]; !strings.HasPrefix(st.EventTypes, centraltest.PrefixSwitch+".state,") || strings.Contains(st.EventTypes, "lldp") {
		t.Errorf("asked for event types %q", st.EventTypes)
	}

	// the probe names no value
	out := strings.Join(r.ProbeStream(context.Background(), 10*time.Millisecond), "\n")
	for _, want := range []string{"stream switch-events: connected now: true", "switch-interface.state: 4 event(s)", "oper_status x", "about other devices, not kept: 1", "(no port_name) x1"} {
		if !strings.Contains(out, want) {
			t.Errorf("probe output lacks %q:\n%s", want, out)
		}
	}
	for _, never := range []string{centraltest.SwitchSerial, "synthetic-renamed", "1/1/2", "vlan20", "SYNTH-", "740"} {
		if strings.Contains(out, never) {
			t.Errorf("probe output holds %q:\n%s", never, out)
		}
	}
}

func TestSwitchStreamDownShowsTheRESTReadAtItsAge(t *testing.T) {
	f := centraltest.New(t, "new")
	var clk shifted
	r := streamSwitch(t, f, clk.now)
	clk.set(20 * time.Minute)
	s, _ := r.Fetch(context.Background())
	if age := clk.now().Sub(s.ObservedAt); age > time.Minute {
		t.Errorf("a quiet connected stream made the snapshot %s old", age)
	}
	f.Fail["-events"] = http.StatusForbidden
	f.DropStreams()
	s = swUntil(t, r, "the stream being down", func(s model.SwitchSnapshot) bool { return clk.now().Sub(s.ObservedAt) > 19*time.Minute })
	if len(s.Ports) != 6 || s.Health != model.SourceOK {
		t.Error("the REST read was lost with the stream")
	}
	if r.Client.heldFor() != 0 {
		t.Error("HTTP 403 to the stream held REST")
	}
}

// However connections end, one stream is connected to at most a dozen times
// an hour.
func TestStreamConnectionAttemptsAreCapped(t *testing.T) {
	f := &feed{}
	for i := 0; i < streamAttemptsPerHour; i++ {
		if w := f.attempt(); w != 0 {
			t.Fatalf("attempt %d must wait %s", i+1, w)
		}
	}
	if w := f.attempt(); w < 59*time.Minute || w > time.Hour {
		t.Errorf("the attempt after %d in an hour waits %s", streamAttemptsPerHour, w)
	}
	f.attempts[0] = time.Now().Add(-61 * time.Minute)
	if w := f.attempt(); w != 0 {
		t.Errorf("an attempt an hour after the first must not wait (%s)", w)
	}
}

// At its end a stream's counts are logged: numbers and event types only.
func TestStreamCountsAreLoggedAtTheEnd(t *testing.T) {
	f := centraltest.New(t, "new")
	r := started(t, f)
	emit(f, apS, "stats.device", centraltest.APStat(time.Now(), centraltest.APSerial).Float(5, 21).Float(6, 22))
	until(t, r, "the event", func(s model.APSnapshot) bool { v, _ := s.CPUPct.Get(); return v == 21 })
	var buf bytes.Buffer
	log.SetOutput(&buf)
	r.Close(context.Background())
	log.SetOutput(os.Stderr)
	out := buf.String()
	if !strings.Contains(out, "central: stream ap-events: connected now: false; connections made: 1; events: 1 (") || !strings.Contains(out, "stats.device x1") || !strings.Contains(out, "central: stream clients-events:") {
		t.Errorf("log at the end:\n%s", out)
	}
	for _, never := range []string{centraltest.APSerial, "SYNTH-", "02:00:00"} {
		if strings.Contains(out, never) {
			t.Errorf("%q in the log:\n%s", never, out)
		}
	}
}

// The stream state itself loses no event: what was applied is in the very
// next picture, whatever was applied around it, and the last word about a
// port stands when events arrive close together and while pictures are taken.
// (The failure of 2026-12-12 was the test above asserting before the last
// event had been applied; this is the check that it was only that.)
func TestAppliedEventsAreNeverLostOrOverwritten(t *testing.T) {
	base := model.APSnapshot{Ports: []model.APPort{{Name: "eth0", Up: model.Some(true)}, {Name: "eth1", Up: model.Some(false)}}}
	picture := func(st *streamState, baseAt time.Time) model.APSnapshot {
		s := base
		s.Ports = append([]model.APPort(nil), base.Ports...)
		st.overlay(&s, baseAt, false, time.Hour)
		return s
	}
	port := func(at time.Time, up int64) event {
		return event{typ: evPrefixAP + "state.port", at: at, data: centraltest.APState(2, at, centraltest.APSerial).Int(6, 1).Str(7, "eth1").Int(11, up)}
	}
	t0 := time.Now().Truncate(time.Second)

	// applied, then seen: every time, with other events before and after it
	for i := 0; i < 200; i++ {
		st := newStreamState(centraltest.APSerial, time.Now)
		st.apply(event{typ: evPrefixAP + "stats.device", at: t0, data: centraltest.APStat(t0, centraltest.APSerial).Float(5, 1).Float(6, 1)})
		if !st.apply(port(t0, 1)) {
			t.Fatal("the port event was not taken")
		}
		st.apply(event{typ: evPrefixAP + "state.radio", at: t0, data: centraltest.APState(2, t0, centraltest.APSerial).Str(6, centraltest.Radio5).Int(10, 2).Int(13, 1).Int(20, 36)})
		if up, ok := picture(st, t0.Add(-time.Minute)).Ports[1].Up.Get(); !ok || !up {
			t.Fatalf("round %d: an applied port event is not in the next picture", i)
		}
		// a REST read made after the event stands against it
		if up, _ := picture(st, t0.Add(time.Minute)).Ports[1].Up.Get(); up {
			t.Fatal("an event older than the REST read overrode it")
		}
	}

	// events one second apart applied by one goroutine while another takes
	// pictures: no picture is torn, and the last word stands
	st := newStreamState(centraltest.APSerial, time.Now)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 1; i <= 2000; i++ {
			st.apply(port(t0.Add(time.Duration(i)*time.Second), int64(i%2)))
		}
	}()
	for {
		picture(st, t0.Add(-time.Minute))
		select {
		case <-done:
			if up, ok := picture(st, t0.Add(-time.Minute)).Ports[1].Up.Get(); !ok || up {
				t.Errorf("after 2000 events ending in down the port is up=%v (known %v)", up, ok)
			}
			// two events in the same second: the later arrival stands
			st.apply(port(t0.Add(2000*time.Second), 1))
			if up, _ := picture(st, t0.Add(-time.Minute)).Ports[1].Up.Get(); !up {
				t.Error("of two events in the same second the first stood")
			}
			// an older one does not
			st.apply(port(t0.Add(1000*time.Second), 0))
			if up, _ := picture(st, t0.Add(-time.Minute)).Ports[1].Up.Get(); !up {
				t.Error("an older event overwrote a newer one")
			}
			return
		default:
		}
	}
}
