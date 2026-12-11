package central

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// Central's streaming API (new Central), docs/39. A feed is one WebSocket to
// one streaming endpoint of the account, shared by the readers of that
// account. Every message is a CloudEvent in protobuf whose data is a second
// protobuf message (docs/SOURCES.md 77, 78).
//
// NOT VERIFIED: nothing here has met Central. In particular which of the
// CloudEvent's three data fields Central uses (all three are read), whether
// access point events are wrapped (HPE's page defines no wrapper; none is
// assumed), and how often any event is sent.

// The streaming endpoints HPE documents.
const (
	StreamAP      = "/network-monitoring/v1alpha1/ap-events"
	StreamClients = "/network-monitoring/v1/clients-events"
	StreamSwitch  = "/network-monitoring/v1/switch-events"
)

const (
	evPrefixAP     = "com.hpe.greenlake.network-monitoring.v1alpha1.aps."
	evPrefixClient = "com.hpe.greenlake.network-monitoring.v1.clients."
	evPrefixSwitch = "com.hpe.greenlake.network-monitoring.v1."
)

// The event types the readers use; a connection asks for these only.
var (
	apEventTypes = []string{"state.device", "state.radio", "state.port", "state.virtual_access_point", "state.wlan",
		"stats.device", "stats.radio"}
	clientEventTypes = []string{"state", "stats"}
)

// event is one decoded CloudEvent: its type, time and the data bytes.
type event struct {
	id, typ string
	at      time.Time
	data    []byte
}

// decodeCloudEvent reads the envelope (cloudevents.v1.CloudEvent: id 1, type
// 4, binary_data 6, text_data 7, proto_data 8 as an Any whose value is field
// 2, time 9).
func decodeCloudEvent(b []byte) (event, error) {
	var ev event
	err := pbEach(b, func(f pbField) bool {
		switch {
		case f.Num == 1 && f.Type == 2:
			ev.id = f.str()
		case f.Num == 4 && f.Type == 2:
			ev.typ = f.str()
		case (f.Num == 6 || f.Num == 7) && f.Type == 2:
			ev.data = f.Data
		case f.Num == 8 && f.Type == 2:
			pbEach(f.Data, func(a pbField) bool {
				if a.Num == 2 && a.Type == 2 {
					ev.data = a.Data
				}
				return true
			})
		case f.Num == 9 && f.Type == 2:
			ev.at = pbTimestamp(f.Data)
		}
		return true
	})
	if err != nil {
		return event{}, err
	}
	if ev.typ == "" {
		return event{}, errors.New("central: a stream message has no event type")
	}
	return ev, nil
}

// feed is one streaming connection and its subscribers.
type feed struct {
	c     *Client
	path  string
	types string // the event-types query value

	mu        sync.Mutex
	subs      map[subscriber]bool
	cancel    context.CancelFunc
	done      chan struct{}
	connected bool
	since     time.Time // when the current connection was made
	lastEvent time.Time
	seen      map[string]bool // CloudEvent ids, for duplicates
	seenOrder []string
	stats     feedStats
	said      string // the last refusal that was logged
	attempts  []time.Time
}

// feedStats counts what a feed has done: numbers only.
type feedStats struct {
	Connects, Events, Duplicates, Malformed, OtherDevices int
	ByType                                                map[string]int
}

const seenMax = 4096

// subscribe adds a reader's state to the feed of an endpoint, starting the
// connection with the first subscriber.
// subscriber is a reader's state: it takes an event and says whether the
// event concerned its device.
type subscriber interface{ apply(event) bool }

func (c *Client) subscribe(path string, types []string, prefix string, st subscriber) *feed {
	c.fmu.Lock()
	defer c.fmu.Unlock()
	if c.feeds == nil {
		c.feeds = map[string]*feed{}
	}
	f := c.feeds[path]
	if f == nil {
		full := make([]string, len(types))
		for i, t := range types {
			full[i] = prefix + t
		}
		f = &feed{c: c, path: path, types: strings.Join(full, ","), subs: map[subscriber]bool{}, seen: map[string]bool{}}
		f.stats.ByType = map[string]int{}
		c.feeds[path] = f
	}
	f.mu.Lock()
	f.subs[st] = true
	if f.cancel == nil {
		ctx, cancel := context.WithCancel(context.Background())
		f.cancel, f.done = cancel, make(chan struct{})
		go f.run(ctx, f.done)
	}
	f.mu.Unlock()
	return f
}

// unsubscribe removes a reader; the connection is closed with the last one.
func (f *feed) unsubscribe(st subscriber) {
	f.mu.Lock()
	delete(f.subs, st)
	var cancel context.CancelFunc
	var done chan struct{}
	if len(f.subs) == 0 && f.cancel != nil {
		cancel, done, f.cancel = f.cancel, f.done, nil
	}
	f.mu.Unlock()
	if cancel != nil {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
		// what the stream did, at its end: numbers only
		for _, l := range feedLines(f) {
			log.Printf("central: %s", strings.TrimSpace(l))
		}
	}
}

func (f *feed) isConnected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected
}

func (f *feed) snapshotStats() (feedStats, bool, time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.stats
	s.ByType = map[string]int{}
	for k, v := range f.stats.ByType {
		s.ByType[k] = v
	}
	return s, f.connected, f.lastEvent
}

func (f *feed) setConnected(v bool) {
	f.mu.Lock()
	f.connected = v
	if v {
		f.since = f.c.now()
		f.stats.Connects++
	}
	f.mu.Unlock()
}

// say logs a state of the feed once, until it changes.
func (f *feed) say(msg string) {
	f.mu.Lock()
	same := f.said == msg
	f.said = msg
	f.mu.Unlock()
	if !same && msg != "" {
		log.Printf("central: stream %s: %s", f.path[strings.LastIndex(f.path, "/")+1:], msg)
	}
}

const reasonToken = "the access token is due for renewal"

const (
	streamPingEvery   = 60 * time.Second
	streamBackoffMin  = time.Second
	streamBackoffMax  = 5 * time.Minute
	streamUnavailable = 15 * time.Minute // the wait after a refusal that will not change soon
)

// run keeps the connection: token, connect, read until it ends, back off,
// again. It ends when ctx does.
func (f *feed) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	backoff := streamBackoffMin
	sleep := func(d time.Duration) bool {
		d += time.Duration(rand.Int63n(int64(d)/5 + 1)) // jitter
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		}
	}
	for ctx.Err() == nil {
		// a refusal by Central (REST or stream) holds everything, the stream included
		if left := f.c.heldFor(); left > 0 {
			f.say(fmt.Sprintf("not connecting: Central refused a request and nothing is sent for another %s", left.Round(time.Second)))
			if !sleep(left) {
				return
			}
			continue
		}
		tok, exp, err := f.c.tokenExpiry(ctx)
		if err != nil {
			f.say("no access token: " + err.Error())
			if !sleep(backoff) {
				return
			}
			backoff = min(backoff*2, streamBackoffMax)
			continue
		}
		// a cap on connection attempts, whatever ends the connections: the
		// backoff starts again after a connection that lasted a minute
		if wait := f.attempt(); wait > 0 {
			f.say(fmt.Sprintf("%d connections were tried in the last hour; the next is tried in %s", streamAttemptsPerHour, wait.Round(time.Second)))
			if !sleep(wait) {
				return
			}
			continue
		}
		hdr := http.Header{}
		hdr.Set("Authorization", "Bearer "+tok)
		hdr.Set("Subscriber-Id", f.c.subscriberID)
		dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		conn, err := wsDial(dctx, f.c.streamURL(f.path, f.types), hdr, nil)
		cancel()
		if err != nil {
			var ue *wsUpgradeError
			wait := backoff
			switch {
			case errors.As(err, &ue) && (ue.Code == http.StatusTooManyRequests || (ue.Code == http.StatusServiceUnavailable && ue.Header.Get("Retry-After") != "")):
				log.Printf("central: the streaming connection was refused with HTTP %d; the reply's headers: %s", ue.Code, headerSummary(ue.Header))
				wait = f.c.hold(retryAfter(ue.Header, f.c.now()), ue.Code).RetryAfter
			case errors.As(err, &ue) && ue.Code == http.StatusUnauthorized:
				f.c.tokens.Invalidate(tok)
				f.say("the access token was refused for streaming (HTTP 401)")
			case errors.As(err, &ue):
				// 400 (an event type Central does not know), 403 (no entitlement), 404 (no such endpoint): not soon different
				f.say(fmt.Sprintf("not available: Central answered HTTP %d to the streaming connection (no Advanced subscription, or this cluster does not serve it). The reader continues on REST and tries streaming again in %s", ue.Code, streamUnavailable))
				wait = streamUnavailable
			default:
				f.say("cannot connect: " + err.Error())
			}
			if !sleep(wait) {
				return
			}
			backoff = min(backoff*2, streamBackoffMax)
			continue
		}
		f.setConnected(true)
		f.say("connected")
		started := time.Now()
		reason := f.read(ctx, conn, exp)
		f.setConnected(false)
		conn.close()
		if ctx.Err() != nil {
			return
		}
		f.say("disconnected (" + reason + "); reconnecting")
		if time.Since(started) > time.Minute {
			backoff = streamBackoffMin
		}
		if reason == reasonToken {
			// straight back with the new token (Central queues events for 15
			// minutes), unless the token store still hands out the old one:
			// then wait like after any other end, never loop
			if next, _, err := f.c.tokenExpiry(ctx); err == nil && next != tok {
				continue
			}
		}
		if !sleep(backoff) {
			return
		}
		backoff = min(backoff*2, streamBackoffMax)
	}
}

// streamAttemptsPerHour bounds how often one stream is connected to in an
// hour (they are not counted in the REST budget).
const streamAttemptsPerHour = 12

// attempt records a connection attempt, or returns how long to wait first.
func (f *feed) attempt() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	for len(f.attempts) > 0 && now.Sub(f.attempts[0]) >= time.Hour {
		f.attempts = f.attempts[1:]
	}
	if len(f.attempts) >= streamAttemptsPerHour {
		return f.attempts[0].Add(time.Hour).Sub(now)
	}
	f.attempts = append(f.attempts, now)
	return 0
}

// read handles messages until the connection ends, the token nears its end,
// or ctx is done. It returns why, in words that name nothing.
func (f *feed) read(ctx context.Context, conn *wsConn, renewAt time.Time) string {
	stop := make(chan struct{})
	defer close(stop)
	go func() { // a cancelled context ends a blocked read
		select {
		case <-ctx.Done():
			conn.c.SetReadDeadline(time.Now())
		case <-stop:
		}
	}()
	lastPing := time.Now()
	for {
		if ctx.Err() != nil {
			return "stopped"
		}
		if !renewAt.IsZero() && !f.c.now().Before(renewAt) {
			return reasonToken
		}
		// wake at least every ping interval: a quiet stream is normal, a dead
		// connection is found by the ping that cannot be written or answered
		msg, err := conn.readMessage(time.Now().Add(f.c.pingEvery))
		if err != nil {
			var ne interface{ Timeout() bool }
			if errors.As(err, &ne) && ne.Timeout() && ctx.Err() == nil {
				if time.Since(lastPing) >= f.c.pingEvery {
					if conn.ping() != nil {
						return "the connection is dead"
					}
					lastPing = time.Now()
				}
				continue
			}
			var cl *wsClosed
			if errors.As(err, &cl) {
				return fmt.Sprintf("closed by Central, code %d", cl.Code)
			}
			return "the connection ended"
		}
		f.handle(msg)
	}
}

// handle decodes one message and gives it to the subscribers it concerns.
func (f *feed) handle(msg []byte) {
	ev, err := decodeCloudEvent(msg)
	f.mu.Lock()
	if err != nil {
		f.stats.Malformed++
		f.mu.Unlock()
		return
	}
	f.stats.Events++
	f.lastEvent = f.c.now()
	short := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(ev.typ, evPrefixAP), evPrefixClient), evPrefixSwitch)
	if short == ev.typ {
		short = "other" // a type that was not asked for is counted, not named
	} else if strings.HasPrefix(ev.typ, evPrefixClient) {
		short = "clients." + short
	}
	if len(f.stats.ByType) < 64 {
		f.stats.ByType[short]++
	}
	if ev.id != "" {
		if f.seen[ev.id] {
			f.stats.Duplicates++
			f.mu.Unlock()
			return
		}
		f.seen[ev.id] = true
		f.seenOrder = append(f.seenOrder, ev.id)
		if len(f.seenOrder) > seenMax {
			delete(f.seen, f.seenOrder[0])
			f.seenOrder = f.seenOrder[1:]
		}
	}
	subs := make([]subscriber, 0, len(f.subs))
	for s := range f.subs {
		subs = append(subs, s)
	}
	f.mu.Unlock()
	if ev.at.IsZero() {
		ev.at = f.c.now()
	}
	used := false
	for _, s := range subs {
		if s.apply(ev) {
			used = true
		}
	}
	if !used {
		f.mu.Lock()
		f.stats.OtherDevices++
		f.mu.Unlock()
	}
}

// ---- the state a reader keeps from the stream ----

type radioSt struct {
	mac              string
	band             string
	channel, width   int
	power            int
	hasPower         bool
	status           int // 0 unknown, 1 up, 2 down, 3 disabled
	infoAt           time.Time
	noise            int
	hasNoise         bool
	util, utilTx     int
	utilRx           int
	hasUtil          bool
	txBytes, rxBytes int64
	hasBytes         bool
	statAt           time.Time
	deleted          bool
}

type vapSt struct {
	bssid, essid, radioMAC string
	at                     time.Time
	deleted                bool
}

type wlanSt struct {
	essid   string
	bands   []string
	enabled bool
	known   bool // enabled was stated
	at      time.Time
	deleted bool
}

type portSt struct {
	name    string
	up      bool
	hasUp   bool
	at      time.Time
	deleted bool
}

type clientSt struct {
	mac, band, ssid, radioMAC, proto, host, ip string
	channel, vlan                              int
	snr                                        int
	hasSNR                                     bool
	since                                      time.Time
	stateAt                                    time.Time
	txBytes, rxBytes, txPkts, rxPkts           int64
	txRetry, rxRetry                           int64
	hasStats                                   bool
	statAt                                     time.Time
	heard                                      time.Time // when anything was last heard of it (this side's clock)
	connected                                  bool
}

// streamState is what one reader has learned from the stream about its one
// device. Events about any other device are not kept.
type streamState struct {
	serial string
	now    func() time.Time

	mu           sync.Mutex
	name, ip     string
	connected    *bool
	devAt        time.Time
	cpu, mem     float64
	hasSys       bool
	sysAt        time.Time
	radios       map[string]*radioSt // by radio MAC
	vaps         map[string]*vapSt   // by BSSID
	wlans        map[string]*wlanSt  // by ESSID
	ports        map[int]*portSt     // by port index
	clients      map[string]*clientSt
	gone         map[string]departure // clients the stream saw leave
	fields       map[string]int       // probe: how often a field was present, by "event.field"
	gaps         map[string][]time.Duration
	lastOf       map[string]time.Time
	applied      int
	outOfDate    int
	pendingStats int
}

// maxStreamClients bounds the client cache of one access point.
const maxStreamClients = 4096

func newStreamState(serial string, now func() time.Time) *streamState {
	return &streamState{serial: serial, now: now, radios: map[string]*radioSt{}, vaps: map[string]*vapSt{}, wlans: map[string]*wlanSt{},
		ports: map[int]*portSt{}, clients: map[string]*clientSt{}, gone: map[string]departure{}, fields: map[string]int{}, gaps: map[string][]time.Duration{}, lastOf: map[string]time.Time{}}
}

func eventTime(s string, fallback time.Time) time.Time {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	return fallback
}

// apply takes one event. It reports whether the event concerned this
// reader's device. The device is read from the event first; an event about
// another device is left alone, except that a client this reader holds is
// dropped when it is seen connected elsewhere (roaming).
func (s *streamState) apply(ev event) bool {
	switch {
	case strings.HasPrefix(ev.typ, evPrefixAP):
		kind := strings.TrimPrefix(ev.typ, evPrefixAP)
		serialField := 4 // state messages: serial_number = 4
		if strings.HasPrefix(kind, "stats.") {
			serialField = 3 // stats messages: serial_number = 3
		}
		serial, _ := pbString(ev.data, serialField)
		if !strings.EqualFold(serial, s.serial) {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.note(kind)
		s.applyAP(kind, ev)
		return true
	case strings.HasPrefix(ev.typ, evPrefixClient):
		// StreamClientMessage: client_state = 1, client_stats = 2
		var state, stats []byte
		pbEach(ev.data, func(f pbField) bool {
			if f.Type == 2 && f.Num == 1 {
				state = f.Data
			} else if f.Type == 2 && f.Num == 2 {
				stats = f.Data
			}
			return true
		})
		s.mu.Lock()
		defer s.mu.Unlock()
		switch {
		case state != nil:
			return s.applyClientState(state, ev.at)
		case stats != nil:
			return s.applyClientStats(stats, ev.at)
		}
	}
	return false
}

// note records, for the probe, that an event of a kind arrived and how long
// after the previous one of its kind.
func (s *streamState) note(kind string) {
	now := s.now()
	if last, ok := s.lastOf[kind]; ok && len(s.gaps[kind]) < 512 {
		s.gaps[kind] = append(s.gaps[kind], now.Sub(last))
	}
	s.lastOf[kind] = now
	s.applied++
}

func (s *streamState) has(kind, field string) { s.fields[kind+"."+field]++ }

var bandwidthMHz = map[uint64]int{1: 20, 2: 40, 3: 40, 4: 80, 5: 160, 7: 320, 8: 320} // ChannelBandwidth; 6 (80+80) has no single width
var radioBands = map[uint64]string{1: "2.4", 2: "5", 3: "6"}                          // RadioBand
var wlanBands = map[uint64][]string{1: {"2.4"}, 2: {"5"}, 3: {"6"}, 4: {"2.4", "5"}, 5: {"2.4", "6"}, 6: {"5", "6"}, 7: {"2.4", "5", "6"}}

const opDelete = 3 // EventOperation: ADD 1, UPDATE 2, DELETE 3

func normMAC(v string) string {
	t := strings.ToLower(strings.TrimSpace(v))
	if len(t) == 12 && !strings.ContainsAny(t, ":-.") {
		t = t[0:2] + ":" + t[2:4] + ":" + t[4:6] + ":" + t[6:8] + ":" + t[8:10] + ":" + t[10:12]
	}
	return strings.ReplaceAll(t, "-", ":")
}

// applyAP handles the access point events (field numbers: HPE's AP
// Monitoring .proto, docs/SOURCES.md 78).
func (s *streamState) applyAP(kind string, ev event) {
	var op uint64
	at := ev.at
	switch kind {
	case "state.device": // APInfo: operation 1, timestamp 2, device_name 6, ip_v4 8, status 13
		var name, ip string
		var status *bool
		pbEach(ev.data, func(f pbField) bool {
			switch f.Num {
			case 2:
				at = eventTime(f.str(), at)
			case 6:
				name = f.str()
				s.has(kind, "device_name")
			case 8:
				ip = f.str()
				s.has(kind, "ip_v4")
			case 11:
				s.has(kind, "uptime")
			case 13:
				v := f.Val != 0
				status = &v
				s.has(kind, "status")
			}
			return true
		})
		if at.Before(s.devAt) {
			s.outOfDate++
			return
		}
		s.devAt = at
		if name != "" {
			s.name = name
		}
		if ip != "" {
			s.ip = ip
		}
		if status != nil {
			s.connected = status
		}
	case "state.radio": // RadioInfo: operation 1, timestamp 2, radio_mac_address 6, channel 7, transmit_power 8, band 10, status 13, primary_chan 20, bandwidth 22
		r := radioSt{}
		var chanText string
		pbEach(ev.data, func(f pbField) bool {
			switch f.Num {
			case 1:
				op = f.Val
			case 2:
				at = eventTime(f.str(), at)
			case 6:
				r.mac = normMAC(f.str())
			case 7:
				chanText = f.str()
				s.has(kind, "channel")
			case 8:
				r.power, r.hasPower = f.i32(), true
				s.has(kind, "transmit_power")
			case 10:
				r.band = radioBands[f.Val]
				s.has(kind, "band")
			case 13:
				r.status = int(f.Val)
				s.has(kind, "status")
			case 20:
				r.channel = int(f.Val)
				s.has(kind, "primary_chan")
			case 22:
				r.width = bandwidthMHz[f.Val]
				s.has(kind, "bandwidth")
			}
			return true
		})
		if r.mac == "" {
			return
		}
		if r.channel == 0 {
			if ch, w, ok := parseChannel(chanText); ok {
				r.channel = ch
				if r.width == 0 {
					r.width = w
				}
			}
		}
		cur := s.radios[r.mac]
		if cur != nil && at.Before(cur.infoAt) {
			s.outOfDate++
			return
		}
		if cur == nil {
			cur = &radioSt{mac: r.mac}
			s.radios[r.mac] = cur
		}
		cur.infoAt, cur.deleted = at, op == opDelete
		if r.band != "" {
			cur.band = r.band
		}
		cur.channel, cur.width, cur.power, cur.hasPower, cur.status = r.channel, r.width, r.power, r.hasPower, r.status
	case "stats.radio": // RadioStat: timestamp 1, radio_mac_address 5, band 6, tx_bytes 8, rx_bytes 9, noise_floor 10, total_utilization 12, tx 13, rx 14
		r := radioSt{}
		pbEach(ev.data, func(f pbField) bool {
			switch f.Num {
			case 1:
				at = eventTime(f.str(), at)
			case 5:
				r.mac = normMAC(f.str())
			case 6:
				r.band = radioBands[f.Val]
			case 8:
				r.txBytes, r.hasBytes = int64(f.Val), true
				s.has(kind, "tx_bytes")
			case 9:
				r.rxBytes, r.hasBytes = int64(f.Val), true
				s.has(kind, "rx_bytes")
			case 10:
				r.noise, r.hasNoise = f.i32(), true
				s.has(kind, "noise_floor")
			case 12:
				r.util, r.hasUtil = int(f.Val), true
				s.has(kind, "total_utilization")
			case 13:
				r.utilTx = int(f.Val)
				s.has(kind, "tx_utilization")
			case 14:
				r.utilRx = int(f.Val)
				s.has(kind, "rx_utilization")
			}
			return true
		})
		if r.mac == "" {
			return
		}
		cur := s.radios[r.mac]
		if cur != nil && at.Before(cur.statAt) {
			s.outOfDate++
			return
		}
		if cur == nil {
			cur = &radioSt{mac: r.mac}
			s.radios[r.mac] = cur
		}
		if cur.band == "" {
			cur.band = r.band
		}
		cur.statAt = at
		cur.noise, cur.hasNoise, cur.util, cur.utilTx, cur.utilRx, cur.hasUtil = r.noise, r.hasNoise, r.util, r.utilTx, r.utilRx, r.hasUtil
		cur.txBytes, cur.rxBytes, cur.hasBytes = r.txBytes, r.rxBytes, r.hasBytes
	case "state.virtual_access_point": // VapInfo: operation 1, timestamp 2, radio_mac_address 6, bssid 7, essid 8
		v := vapSt{}
		pbEach(ev.data, func(f pbField) bool {
			switch f.Num {
			case 1:
				op = f.Val
			case 2:
				at = eventTime(f.str(), at)
			case 6:
				v.radioMAC = normMAC(f.str())
			case 7:
				v.bssid = normMAC(f.str())
				s.has(kind, "bssid")
			case 8:
				v.essid = f.str()
				s.has(kind, "essid")
			}
			return true
		})
		if v.bssid == "" {
			return
		}
		if cur := s.vaps[v.bssid]; cur != nil && at.Before(cur.at) {
			s.outOfDate++
			return
		}
		v.at, v.deleted = at, op == opDelete
		s.vaps[v.bssid] = &v
	case "state.wlan": // WlanInfo: operation 1, timestamp 2, essid 6, wlan_band 10, status 11
		w := wlanSt{}
		pbEach(ev.data, func(f pbField) bool {
			switch f.Num {
			case 1:
				op = f.Val
			case 2:
				at = eventTime(f.str(), at)
			case 6:
				w.essid = f.str()
			case 10:
				w.bands = wlanBands[f.Val]
				s.has(kind, "wlan_band")
			case 11:
				w.enabled, w.known = f.Val != 0, true
				s.has(kind, "status")
			}
			return true
		})
		if w.essid == "" {
			return
		}
		if cur := s.wlans[w.essid]; cur != nil && at.Before(cur.at) {
			s.outOfDate++
			return
		}
		w.at, w.deleted = at, op == opDelete
		s.wlans[w.essid] = &w
	case "state.port": // PortInfo: operation 1, timestamp 2, port_index 6, port_name 7, operate_state 11
		p := portSt{}
		idx := -1
		pbEach(ev.data, func(f pbField) bool {
			switch f.Num {
			case 1:
				op = f.Val
			case 2:
				at = eventTime(f.str(), at)
			case 6:
				idx = int(f.Val)
			case 7:
				p.name = f.str()
			case 11:
				p.up, p.hasUp = f.Val != 0, true
				s.has(kind, "operate_state")
			case 14:
				s.has(kind, "speed")
			}
			return true
		})
		if idx < 0 && p.name == "" {
			return
		}
		if idx < 0 {
			idx = 0
		}
		if cur := s.ports[idx]; cur != nil && at.Before(cur.at) {
			s.outOfDate++
			return
		}
		p.at, p.deleted = at, op == opDelete
		s.ports[idx] = &p
	case "stats.device": // APSystemStat: timestamp 1, cpu_utilization 5 (float), memory_utilization 6 (float)
		var cpu, mem float64
		var hasCPU, hasMem bool
		pbEach(ev.data, func(f pbField) bool {
			switch {
			case f.Num == 1:
				at = eventTime(f.str(), at)
			case f.Num == 5 && f.Type == 5:
				cpu, hasCPU = f.float32(), true
				s.has(kind, "cpu_utilization")
			case f.Num == 6 && f.Type == 5:
				mem, hasMem = f.float32(), true
				s.has(kind, "memory_utilization")
			}
			return true
		})
		if at.Before(s.sysAt) {
			s.outOfDate++
			return
		}
		s.sysAt = at
		if hasCPU && hasMem {
			s.cpu, s.mem, s.hasSys = cpu, mem, true
		}
	}
}

// applyClientState handles ClientState (client_details 1 {mac_address 1,
// status 5, connected_device_serial 6, host_name 7, ipv4 10, vlan_id 14,
// connected_since 18}, radio_mac_address 3, wlan_name 4, wireless_band 5,
// wireless_channel 6, phy_type 7, snr 10).
func (s *streamState) applyClientState(b []byte, at time.Time) bool {
	c := clientSt{}
	var serial string
	var status uint64
	pbEach(b, func(f pbField) bool {
		switch f.Num {
		case 1:
			pbEach(f.Data, func(d pbField) bool {
				switch d.Num {
				case 1:
					c.mac = normMAC(d.str())
				case 5:
					status = d.Val
				case 6:
					serial = d.str()
				case 7:
					c.host = d.str()
				case 10:
					c.ip = d.str()
				case 14:
					c.vlan = int(d.Val)
				case 18:
					c.since = pbTimestamp(d.Data)
				case 19:
					if t := pbTimestamp(d.Data); !t.IsZero() {
						at = t
					}
				}
				return true
			})
		case 3:
			c.radioMAC = normMAC(f.str())
		case 4:
			c.ssid = f.str()
		case 5:
			c.band = bandOf(f.str())
		case 6:
			if n, ok := text(f.str()).int(); ok && n > 0 { // "36 (80 MHz)"
				c.channel = n
			}
		case 7:
			c.proto = protoOf(f.str())
		case 10:
			c.snr, c.hasSNR = f.i32(), true
		}
		return true
	})
	if c.mac == "" {
		return false
	}
	cur := s.clients[c.mac]
	ours := strings.EqualFold(serial, s.serial)
	if !ours {
		// another device's client: nothing is kept. If it is one this reader
		// holds, it has roamed away (or the event is older than ours).
		if cur != nil && !at.Before(cur.stateAt) && status == 2 {
			s.drop(c.mac, at)
			s.note("clients.roamed-away")
		}
		return false
	}
	s.note("clients.state")
	for name, present := range map[string]bool{"wlan_name": c.ssid != "", "wireless_band": c.band != "", "wireless_channel": c.channel != 0,
		"radio_mac_address": c.radioMAC != "", "snr": c.hasSNR, "vlan_id": c.vlan != 0, "connected_since": !c.since.IsZero(), "phy_type": c.proto != ""} {
		if present {
			s.has("clients.state", name)
		}
	}
	if g, ok := s.gone[c.mac]; (cur != nil && at.Before(cur.stateAt)) || (cur == nil && ok && at.Before(g.at)) {
		s.outOfDate++
		return true
	}
	if status != 2 { // CLIENT_STATUS_CONNECTED = 2; connecting, disconnected, failed, blocked: not a client of the AP
		s.drop(c.mac, at)
		return true
	}
	delete(s.gone, c.mac)
	if cur == nil {
		if len(s.clients) >= maxStreamClients {
			s.evictOldest()
		}
		cur = &clientSt{mac: c.mac}
		s.clients[c.mac] = cur
	}
	cur.band, cur.ssid, cur.radioMAC, cur.proto, cur.host, cur.ip = c.band, c.ssid, c.radioMAC, c.proto, c.host, c.ip
	cur.channel, cur.vlan, cur.since = c.channel, c.vlan, c.since
	if c.hasSNR {
		cur.snr, cur.hasSNR = c.snr, true
	}
	cur.stateAt, cur.heard, cur.connected = at, s.now(), true
	return true
}

// applyClientStats handles ClientStats (mac_address 3, timestamp 5,
// connected_device_serial 6, tx_bytes 9, rx_bytes 10, tx_data_frames 11,
// rx_data_frames 12, tx_retry_frames 17, rx_retry_frames 18, snr 21). Stats
// for a client whose state has not been seen are not kept: without its band
// and network it could not be shown.
func (s *streamState) applyClientStats(b []byte, at time.Time) bool {
	serial, _ := pbString(b, 6)
	if !strings.EqualFold(serial, s.serial) {
		return false
	}
	c := clientSt{}
	pbEach(b, func(f pbField) bool {
		switch f.Num {
		case 3:
			c.mac = normMAC(f.str())
		case 5:
			if t := pbTimestamp(f.Data); !t.IsZero() {
				at = t
			}
		case 9:
			c.txBytes = int64(f.Val)
		case 10:
			c.rxBytes = int64(f.Val)
		case 11:
			c.txPkts = int64(f.Val)
		case 12:
			c.rxPkts = int64(f.Val)
		case 17:
			c.txRetry = int64(f.Val)
		case 18:
			c.rxRetry = int64(f.Val)
		case 21:
			c.snr, c.hasSNR = f.i32(), true
		}
		return true
	})
	s.note("clients.stats")
	cur := s.clients[c.mac]
	if cur == nil {
		s.pendingStats++
		return true
	}
	if at.Before(cur.statAt) {
		s.outOfDate++
		return true
	}
	cur.txBytes, cur.rxBytes, cur.txPkts, cur.rxPkts, cur.txRetry, cur.rxRetry = c.txBytes, c.rxBytes, c.txPkts, c.rxPkts, c.txRetry, c.rxRetry
	cur.hasStats, cur.statAt, cur.heard = true, at, s.now()
	if c.hasSNR {
		cur.snr, cur.hasSNR = c.snr, true
	}
	return true
}

func (s *streamState) evictOldest() {
	var oldest string
	var when time.Time
	for mac, c := range s.clients {
		if oldest == "" || c.heard.Before(when) {
			oldest, when = mac, c.heard
		}
	}
	delete(s.clients, oldest)
}

// ageOut drops clients not heard of for longer than d.
func (s *streamState) ageOut(d time.Duration) int {
	now, n := s.now(), 0
	for mac, c := range s.clients {
		if now.Sub(c.heard) > d {
			s.drop(mac, c.stateAt)
			n++
		}
	}
	return n
}

// probeLines describes what arrived, for the probe: counts, intervals and
// which fields were present. No value of any field.
func (s *streamState) probeLines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := noteLines(s.lastOf, s.gaps, s.fields)
	out = append(out, fmt.Sprintf("held now: %d radio(s), %d BSSID(s), %d network(s), %d port(s), %d client(s); %d event(s) older than what was held were dropped; %d client stats event(s) came before that client's state",
		len(s.radios), len(s.vaps), len(s.wlans), len(s.ports), len(s.clients), s.outOfDate, s.pendingStats))
	return out
}

// drop forgets a client and remembers that it left, so that a copy of it in
// an older REST read is not shown again.
func (s *streamState) drop(mac string, at time.Time) {
	delete(s.clients, mac)
	if len(s.gone) >= 2*maxStreamClients {
		s.gone = map[string]departure{}
	}
	s.gone[mac] = departure{left: s.now(), at: at}
}

// departure is when a client left: by this side's clock, and by the time of
// the event that said so (an older event must not bring the client back).
type departure struct{ left, at time.Time }

// overlay puts what the stream has said since the REST read of baseAt onto a
// copy of that read. Nothing the stream did not say is changed, and nothing
// is invented: a value the stream lacks stays as REST gave it or unavailable.
func (s *streamState) overlay(snap *model.APSnapshot, baseAt time.Time, names bool, ageOut time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ageOut(ageOut)
	if s.devAt.After(baseAt) {
		if s.name != "" {
			snap.Name = s.name
		}
		if s.ip != "" {
			snap.IP = s.ip
		}
		if s.connected != nil {
			snap.Connected = model.Some(*s.connected)
		}
	}
	if s.hasSys && s.sysAt.After(baseAt) {
		if s.cpu >= 0 && s.cpu <= 100 {
			snap.CPUPct = model.Some(s.cpu)
		}
		if s.mem >= 0 && s.mem <= 100 {
			snap.MemPct = model.Some(s.mem)
		}
	}

	// radios
	bandOfRadio := map[string]string{}
	for _, r := range snap.Radios {
		if r.MAC != "" {
			bandOfRadio[r.MAC] = r.Band
		}
	}
	macs := make([]string, 0, len(s.radios))
	for mac := range s.radios {
		macs = append(macs, mac)
	}
	sort.Strings(macs)
	for _, mac := range macs {
		st := s.radios[mac]
		if st.band != "" {
			bandOfRadio[mac] = st.band
		}
		idx := -1
		for i := range snap.Radios {
			if snap.Radios[i].MAC == mac || (snap.Radios[i].MAC == "" && st.band != "" && snap.Radios[i].Band == st.band) {
				idx = i
				break
			}
		}
		if st.infoAt.After(baseAt) {
			off := st.deleted || st.status == 2 || st.status == 3
			switch {
			case off && idx >= 0: // a radio that is down or disabled broadcasts nothing
				snap.Radios = append(snap.Radios[:idx], snap.Radios[idx+1:]...)
				idx = -1
			case !off && idx < 0 && st.band != "" && st.channel > 0:
				dup := false
				for _, r := range snap.Radios {
					dup = dup || r.Band == st.band
				}
				if !dup {
					snap.Radios = append(snap.Radios, model.APRadio{Band: st.band, MAC: mac})
					idx = len(snap.Radios) - 1
				}
			}
			if idx >= 0 {
				r := &snap.Radios[idx]
				if st.channel > 0 {
					r.Channel = model.Some(st.channel)
				}
				if st.width > 0 {
					r.WidthMHz = model.Some(st.width)
				}
				if st.hasPower {
					r.TxPowerDBm = model.Some(st.power)
				}
			}
		}
		if idx < 0 {
			continue
		}
		r := &snap.Radios[idx]
		if st.hasBytes { // REST has no radio counters at all
			r.TxBytes, r.RxBytes = model.Some(st.txBytes), model.Some(st.rxBytes)
		}
		if st.statAt.After(baseAt) {
			if st.hasNoise && st.noise < 0 {
				r.NoiseFloorDBm = model.Some(st.noise)
			}
			if st.hasUtil {
				r.UtilAllPct, r.UtilTxPct, r.UtilRxPct = pctInt(st.util), pctInt(st.utilTx), pctInt(st.utilRx)
			}
		}
	}

	// networks and BSSIDs
	var wl wlanSet
	for _, w := range snap.WLANs {
		for _, b := range w.Bands {
			wl.band(w.SSID, b)
		}
		for b, mac := range w.BSSIDs {
			wl.bssid(w.SSID, b, mac)
		}
	}
	bssids := make([]string, 0, len(s.vaps))
	for b := range s.vaps {
		bssids = append(bssids, b)
	}
	sort.Strings(bssids)
	for _, b := range bssids {
		v := s.vaps[b]
		if !v.at.After(baseAt) {
			continue
		}
		for _, w := range wl.by { // wherever this BSSID was, it is restated
			for band, m := range w.BSSIDs {
				if m == v.bssid {
					delete(w.BSSIDs, band)
				}
			}
		}
		if band := bandOfRadio[v.radioMAC]; !v.deleted && band != "" && v.essid != "" {
			if w := wl.get(v.essid); w.BSSIDs != nil {
				delete(w.BSSIDs, band)
			}
			wl.bssid(v.essid, band, v.bssid)
		}
	}
	for _, w := range s.wlans {
		if !w.at.After(baseAt) {
			continue
		}
		if w.deleted || (w.known && !w.enabled) {
			if cur := wl.by[w.essid]; cur != nil {
				cur.Bands, cur.BSSIDs = nil, nil // list() leaves out a network with no band
			}
			continue
		}
		for _, b := range w.bands {
			wl.band(w.essid, b)
		}
	}
	snap.WLANs = wl.list()

	// wired ports: link state only; the stream's speed is the port's maximum, not the link's
	for _, p := range s.ports {
		if !p.at.After(baseAt) || !p.hasUp || p.deleted || p.name == "" {
			continue
		}
		for i := range snap.Ports {
			if snap.Ports[i].Name == p.name {
				snap.Ports[i].Up = model.Some(p.up)
			}
		}
	}

	// clients
	var kept []model.APClient
	at := map[string]int{}
	for _, c := range snap.Clients {
		if g, ok := s.gone[c.MAC]; ok && g.left.After(baseAt) {
			continue // the stream saw it leave after REST listed it
		}
		at[c.MAC] = len(kept)
		kept = append(kept, c)
	}
	cmacs := make([]string, 0, len(s.clients))
	for mac := range s.clients {
		cmacs = append(cmacs, mac)
	}
	sort.Strings(cmacs)
	now := s.now()
	for _, mac := range cmacs {
		st := s.clients[mac]
		canon, ok := model.NormalizeMAC(mac)
		band := st.band
		if band == "" {
			band = bandOfRadio[st.radioMAC]
		}
		if !ok || band == "" {
			continue
		}
		i, have := at[canon]
		if !have {
			kept = append(kept, model.APClient{MAC: canon})
			i = len(kept) - 1
			at[canon] = i
		}
		c := &kept[i]
		c.Band, c.SSID, c.LastSeen = band, st.ssid, st.heard
		c.BSSID = ""
		for _, w := range snap.WLANs {
			if w.SSID == st.ssid {
				c.BSSID = w.BSSIDs[band]
			}
		}
		if st.channel > 0 {
			c.Channel = model.Some(st.channel)
		}
		if st.proto != "" {
			c.Proto = st.proto
		}
		if st.hasSNR && st.snr > 0 {
			c.SNR = model.Some(float64(st.snr))
		}
		if st.vlan > 0 && st.vlan < 4095 {
			c.VLAN = model.Some(st.vlan)
		}
		if !st.since.IsZero() {
			c.AssocTime = st.since
			if up := int64(now.Sub(st.since).Seconds()); up >= 0 {
				c.UptimeSec = model.Some(up)
			}
		}
		if st.hasStats {
			c.TxBytes, c.RxBytes = model.Some(st.txBytes), model.Some(st.rxBytes)
			c.TxPkts, c.RxPkts = model.Some(st.txPkts), model.Some(st.rxPkts)
			c.TxRetries, c.RxRetries = model.Some(st.txRetry), model.Some(st.rxRetry)
		}
		if names {
			c.Hostname, c.IP = st.host, st.ip
		}
	}
	snap.Clients = kept
	// the per-radio client count follows the client list it is shown beside
	perBand := map[string]int{}
	for _, c := range kept {
		perBand[c.Band]++
	}
	for i := range snap.Radios {
		if _, had := snap.Radios[i].NumClients.Get(); had || len(s.clients) > 0 || len(s.gone) > 0 {
			snap.Radios[i].NumClients = model.Some(perBand[snap.Radios[i].Band])
		}
	}
}

func pctInt(v int) model.Optional[int] {
	if v >= 0 && v <= 100 {
		return model.Some(v)
	}
	return model.None[int]()
}

// noteLines describes events by kind: count, intervals, which fields were
// present. No value.
func noteLines(lastOf map[string]time.Time, allGaps map[string][]time.Duration, present map[string]int) []string {
	var kinds []string
	for k := range lastOf {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	var out []string
	for _, k := range kinds {
		gaps := append([]time.Duration(nil), allGaps[k]...)
		sort.Slice(gaps, func(i, j int) bool { return gaps[i] < gaps[j] })
		line := fmt.Sprintf("%s: %d event(s)", k, len(gaps)+1)
		if len(gaps) > 0 {
			line += fmt.Sprintf("; interval min %s, median %s, max %s", gaps[0].Round(time.Second), gaps[len(gaps)/2].Round(time.Second), gaps[len(gaps)-1].Round(time.Second))
		}
		var fields []string
		for f, n := range present {
			if strings.HasPrefix(f, k+".") {
				fields = append(fields, fmt.Sprintf("%s x%d", strings.TrimPrefix(f, k+"."), n))
			}
		}
		sort.Strings(fields)
		if len(fields) > 0 {
			line += "; fields present: " + strings.Join(fields, ", ")
		}
		out = append(out, line)
	}
	return out
}

// feedLines describes a feed for the probe: numbers only.
func feedLines(f *feed) []string {
	s, connected, last := f.snapshotStats()
	line := fmt.Sprintf("stream %s: connected now: %v; connections made: %d; events: %d (about other devices, not kept: %d; duplicates: %d; malformed: %d)",
		f.path[strings.LastIndex(f.path, "/")+1:], connected, s.Connects, s.Events, s.OtherDevices, s.Duplicates, s.Malformed)
	if !last.IsZero() {
		line += fmt.Sprintf("; last event %s ago", f.c.now().Sub(last).Round(time.Second))
	}
	out := []string{line}
	var types []string
	for k, n := range s.ByType {
		types = append(types, fmt.Sprintf("%s x%d", k, n))
	}
	sort.Strings(types)
	if len(types) > 0 {
		out = append(out, "  all devices, by event type: "+strings.Join(types, ", "))
	}
	return out
}
