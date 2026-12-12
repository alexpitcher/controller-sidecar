package centraltest

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"io"
	"math"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A fake of new Central's streaming API (docs/39): a WebSocket endpoint that
// sends CloudEvents in protobuf.
//
// BUILT FROM DOCUMENTATION: the endpoints, the Subscriber-Id header, the
// event-types parameter, the CloudEvent envelope and every field number of
// the event messages come from HPE's streaming pages and the .proto files
// linked from them (docs/SOURCES.md 77 to 79). Nothing was recorded from
// Central. Which of the envelope's three data fields Central uses is not
// known; the fake can use any (DataField).

// The streaming endpoints and event type prefixes.
const (
	StreamAP       = "/network-monitoring/v1alpha1/ap-events"
	StreamClients  = "/network-monitoring/v1/clients-events"
	StreamSwitch   = "/network-monitoring/v1/switch-events"
	PrefixSwitch   = "com.hpe.greenlake.network-monitoring.v1.switch"
	PrefixAP       = "com.hpe.greenlake.network-monitoring.v1alpha1.aps."
	PrefixClients  = "com.hpe.greenlake.network-monitoring.v1.clients."
	streamQueueMax = 10000
)

// StreamConn is one streaming connection the fake accepted.
type StreamConn struct {
	Path, SubscriberID, EventTypes, Auth string
	c                                    net.Conn
	closed                               bool
}

// PB builds a protobuf message field by field.
type PB []byte

func (p PB) tag(num, typ int) PB { return binary.AppendUvarint(p, uint64(num)<<3|uint64(typ)) }

// Str adds a string (or bytes) field.
func (p PB) Str(num int, s string) PB {
	p = p.tag(num, 2)
	p = binary.AppendUvarint(p, uint64(len(s)))
	return append(p, s...)
}

// Msg adds an embedded message.
func (p PB) Msg(num int, m PB) PB { return p.Str(num, string(m)) }

// Int adds a varint field (an enum, a bool as 0/1, an integer).
func (p PB) Int(num int, v int64) PB { return binary.AppendUvarint(p.tag(num, 0), uint64(v)) }

// Float adds a 32-bit float field.
func (p PB) Float(num int, v float32) PB {
	return binary.LittleEndian.AppendUint32(p.tag(num, 5), math.Float32bits(v))
}

// Time adds a google.protobuf.Timestamp field.
func (p PB) Time(num int, t time.Time) PB {
	return p.Msg(num, PB{}.Int(1, t.Unix()).Int(2, int64(t.Nanosecond())))
}

// CloudEvent wraps data in the envelope: id 1, source 2, spec_version 3, type
// 4, the data in field dataField (6 binary_data, 7 text_data, 8 proto_data as
// an Any), and the time attribute. HPE's page does not show how the time is
// carried; the fake puts a Timestamp in field 9 only when at is not zero.
func CloudEvent(id, typ string, at time.Time, data PB, dataField int) []byte {
	ev := PB{}.Str(1, id).Str(2, "synthetic-source").Str(3, "1.0").Str(4, typ)
	switch dataField {
	case 8:
		ev = ev.Msg(8, PB{}.Str(1, "type.googleapis.com/synthetic").Str(2, string(data)))
	case 7:
		ev = ev.Str(7, string(data))
	default:
		ev = ev.Str(6, string(data))
	}
	if !at.IsZero() {
		ev = ev.Time(9, at)
	}
	return ev
}

// APState starts an access point state event's message (operation 1,
// timestamp 2 as RFC 3339 text, serial_number 4); the caller adds the rest.
func APState(op int, at time.Time, serial string) PB {
	return PB{}.Int(1, int64(op)).Str(2, at.UTC().Format(time.RFC3339)).Str(4, serial)
}

// APStat starts an access point statistics message (timestamp 1, serial_number 3).
func APStat(at time.Time, serial string) PB {
	return PB{}.Str(1, at.UTC().Format(time.RFC3339)).Str(3, serial)
}

// ClientState is a StreamClientMessage holding a ClientState. status 2 is
// CONNECTED, 3 DISCONNECTED.
func ClientState(mac, serial string, status int, at time.Time, radioMAC, wlan, band, channel string, snr int) PB {
	details := PB{}.Str(1, mac).Int(5, int64(status)).Str(6, serial).Str(7, HostName).Str(10, ClientIP).Int(14, 20).
		Time(18, at.Add(-10*time.Minute)).Time(19, at)
	return PB{}.Msg(1, PB{}.Msg(1, details).Str(3, radioMAC).Str(4, wlan).Str(5, band).Str(6, channel).Str(7, "802.11ax").Int(10, int64(snr)))
}

// ClientStats is a StreamClientMessage holding a ClientStats.
func ClientStats(mac, serial string, at time.Time, tx, rx, txPkts, rxPkts, txRetry, rxRetry int64, snr int) PB {
	return PB{}.Msg(2, PB{}.Str(3, mac).Time(5, at).Str(6, serial).Int(9, tx).Int(10, rx).Int(11, txPkts).Int(12, rxPkts).
		Int(17, txRetry).Int(18, rxRetry).Int(21, int64(snr)))
}

// serveStream upgrades the request and keeps the connection until it ends.
func (f *Fake) serveStream(w http.ResponseWriter, r *http.Request) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || r.Header.Get("Sec-WebSocket-Key") == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "not a websocket request"})
		return
	}
	prefix := PrefixAP
	switch r.URL.Path {
	case StreamClients:
		prefix = PrefixClients
	case StreamSwitch:
		prefix = PrefixSwitch
	}
	types := r.URL.Query().Get("event-types")
	for _, t := range strings.Split(types, ",") {
		if t != "" && !strings.HasPrefix(t, prefix) { // HPE: an unknown event type is refused
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": "invalid event type"})
			return
		}
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	c, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+
		base64.StdEncoding.EncodeToString(sum[:])+"\r\n\r\n")
	sc := &StreamConn{Path: r.URL.Path, SubscriberID: r.Header.Get("Subscriber-Id"), EventTypes: types, Auth: r.Header.Get("Authorization"), c: c}
	f.mu.Lock()
	f.streams = append(f.streams, sc)
	queued := f.queue[sc.Path]
	delete(f.queue, sc.Path)
	f.mu.Unlock()
	for _, m := range queued { // what was sent while nobody listened (Central queues for 15 minutes)
		writeFrame(c, 0x2, m)
	}
	f.readStream(sc, rw.Reader)
}

func writeFrame(c net.Conn, op byte, payload []byte) error {
	h := []byte{0x80 | op}
	switch n := len(payload); {
	case n < 126:
		h = append(h, byte(n))
	case n < 1<<16:
		h = binary.BigEndian.AppendUint16(append(h, 126), uint16(n))
	default:
		h = binary.BigEndian.AppendUint64(append(h, 127), uint64(n))
	}
	c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := c.Write(append(h, payload...))
	return err
}

// readStream reads what the client sends: pings are answered and counted, a
// data frame is counted (the connector must never send one).
func (f *Fake) readStream(sc *StreamConn, br *bufio.Reader) {
	defer func() {
		sc.c.Close()
		f.mu.Lock()
		sc.closed = true
		f.mu.Unlock()
	}()
	for {
		var h [2]byte
		if _, err := io.ReadFull(br, h[:]); err != nil {
			return
		}
		op, n := h[0]&0x0f, int(h[1]&0x7f)
		if h[1]&0x80 == 0 || n > 125 {
			return // a client frame must be masked; the connector sends only short control frames
		}
		buf := make([]byte, 4+n)
		if _, err := io.ReadFull(br, buf); err != nil {
			return
		}
		for i := range buf[4:] {
			buf[4+i] ^= buf[i%4]
		}
		f.mu.Lock()
		switch op {
		case 0x9:
			f.Pings++
		case 0x0, 0x1, 0x2:
			f.ClientDataFrames++
		}
		f.mu.Unlock()
		switch op {
		case 0x9:
			writeFrame(sc.c, 0xA, buf[4:])
		case 0x8:
			return
		}
	}
}

// Streams returns the connections accepted so far, open or not.
func (f *Fake) Streams() []StreamConn {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []StreamConn
	for _, s := range f.streams {
		out = append(out, *s)
	}
	return out
}

// OpenStreams counts the connections that are open now.
func (f *Fake) OpenStreams() int {
	n := 0
	for _, s := range f.Streams() {
		if !s.closed {
			n++
		}
	}
	return n
}

// WaitStreams waits until n connections are open.
func (f *Fake) WaitStreams(t testing.TB, n int) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if f.OpenStreams() == n {
			return
		}
	}
	t.Fatalf("%d streaming connection(s) open, want %d", f.OpenStreams(), n)
}

// Emit sends one message on an endpoint to every open connection; with none
// open it is queued for the next one.
func (f *Fake) Emit(path string, msg []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sent := false
	for _, s := range f.streams {
		if s.Path == path && !s.closed {
			writeFrame(s.c, 0x2, msg)
			sent = true
		}
	}
	if !sent && len(f.queue[path]) < streamQueueMax {
		if f.queue == nil {
			f.queue = map[string][][]byte{}
		}
		f.queue[path] = append(f.queue[path], msg)
	}
}

// PingStreams sends a ping to every open connection.
func (f *Fake) PingStreams() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.streams {
		if !s.closed {
			writeFrame(s.c, 0x9, []byte("synthetic"))
		}
	}
}

// DropStreams cuts every open connection without a close frame; CloseStreams
// ends them with one, as Central does when the token expires.
func (f *Fake) DropStreams() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.streams {
		s.c.Close()
		s.closed = true // at once, so that what is emitted next is queued
	}
}

func (f *Fake) CloseStreams(code int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.streams {
		if !s.closed {
			writeFrame(s.c, 0x8, binary.BigEndian.AppendUint16(nil, uint16(code)))
		}
	}
}

// StreamCounts returns the pings and the data frames received from clients.
func (f *Fake) StreamCounts() (pings, dataFrames int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Pings, f.ClientDataFrames
}

// SwitchEvent wraps a switch message in the StreamSwitchMessage oneof: 1
// Switch, 2 Interface, 6 DeviceStats, 7 InterfaceStats.
func SwitchEvent(which int, body PB) PB { return PB{}.Msg(which, body) }

// SwitchState starts a switch state message (operation 1, timestamp 2,
// serial_number 4); SwitchStat a statistics message (timestamp 1,
// serial_number 3). Their timestamps are google.protobuf.Timestamp.
func SwitchState(op int, at time.Time, serial string) PB {
	return PB{}.Int(1, int64(op)).Time(2, at).Str(4, serial)
}

func SwitchStat(at time.Time, serial string) PB { return PB{}.Time(1, at).Str(3, serial) }
