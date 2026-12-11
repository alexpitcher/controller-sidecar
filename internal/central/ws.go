package central

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// A WebSocket client for exactly what Central's streaming API needs (RFC
// 6455): the upgrade request with extra headers, reading text, binary and
// continuation frames, answering ping, and close. It SENDS only control
// frames (ping, pong, close): there is no way to send a data frame, so
// nothing can be written to Central over a stream.
//
// Written here instead of adding a dependency (docs/39, "Dependencies").

const (
	wsOpContinuation = 0x0
	wsOpText         = 0x1
	wsOpBinary       = 0x2
	wsOpClose        = 0x8
	wsOpPing         = 0x9
	wsOpPong         = 0xA
	wsMaxMessage     = 8 << 20
	wsGUID           = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
)

// wsUpgradeError is a refusal of the upgrade request: an ordinary HTTP reply.
type wsUpgradeError struct {
	Code   int
	Header http.Header
}

func (e *wsUpgradeError) Error() string {
	return fmt.Sprintf("central: the streaming connection was refused: HTTP %d", e.Code)
}

// wsClosed is the server's close frame.
type wsClosed struct{ Code int }

func (e *wsClosed) Error() string {
	return fmt.Sprintf("central: the stream was closed by Central (code %d)", e.Code)
}

type wsConn struct {
	c   net.Conn
	br  *bufio.Reader
	wmu sync.Mutex
}

// wsDial opens the connection. rawURL is wss:// (or ws:// to loopback, for
// tests). The error never holds the URL's query or a header value.
func wsDial(ctx context.Context, rawURL string, hdr http.Header, tlsCfg *tls.Config) (*wsConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return nil, errors.New("central: bad streaming URL")
	}
	secure := u.Scheme == "wss"
	if !secure && !(u.Scheme == "ws" && isLoopback(u.Hostname())) {
		return nil, errors.New("central: a streaming connection must be wss")
	}
	addr := u.Host
	if u.Port() == "" {
		addr = net.JoinHostPort(u.Hostname(), map[bool]string{true: "443", false: "80"}[secure])
	}
	d := net.Dialer{Timeout: 20 * time.Second}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("central: streaming connection: %w", stripAddr(err))
	}
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	} else {
		c.SetDeadline(time.Now().Add(30 * time.Second))
	}
	if secure {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if tlsCfg != nil {
			cfg = tlsCfg.Clone()
		}
		cfg.ServerName = u.Hostname()
		tc := tls.Client(c, cfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			c.Close()
			return nil, fmt.Errorf("central: streaming connection: TLS: %w", err)
		}
		c = tc
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		c.Close()
		return nil, errors.New("central: no random bytes")
	}
	key := base64.StdEncoding.EncodeToString(nonce[:])
	var req strings.Builder
	fmt.Fprintf(&req, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n", u.RequestURI(), u.Host, key)
	for k, vs := range hdr {
		for _, v := range vs {
			if strings.ContainsAny(k+v, "\r\n") {
				c.Close()
				return nil, errors.New("central: bad header for the streaming connection")
			}
			fmt.Fprintf(&req, "%s: %s\r\n", k, v)
		}
	}
	req.WriteString("\r\n")
	if _, err := io.WriteString(c, req.String()); err != nil {
		c.Close()
		return nil, fmt.Errorf("central: streaming connection: %w", stripAddr(err))
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("central: streaming connection: the reply to the upgrade is not HTTP: %w", stripAddr(err))
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		c.Close()
		return nil, &wsUpgradeError{Code: resp.StatusCode, Header: resp.Header}
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	if resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		c.Close()
		return nil, errors.New("central: streaming connection: the server's upgrade reply does not answer this request")
	}
	c.SetDeadline(time.Time{})
	return &wsConn{c: c, br: br}, nil
}

// stripAddr removes addresses from a network error (net.OpError prints them).
func stripAddr(err error) error {
	var oe *net.OpError
	if errors.As(err, &oe) && oe.Err != nil {
		return fmt.Errorf("%s: %w", oe.Op, oe.Err)
	}
	return err
}

// readMessage returns the next data message. Pings are answered, pongs
// dropped; a close frame is answered and returned as *wsClosed. deadline
// bounds the wait (zero: none).
func (w *wsConn) readMessage(deadline time.Time) ([]byte, error) {
	w.c.SetReadDeadline(deadline)
	var msg []byte
	started := false
	for {
		var h [2]byte
		if _, err := io.ReadFull(w.br, h[:]); err != nil {
			return nil, stripAddr(err)
		}
		fin, op := h[0]&0x80 != 0, h[0]&0x0f
		masked, n := h[1]&0x80 != 0, uint64(h[1]&0x7f)
		switch n {
		case 126:
			var b [2]byte
			if _, err := io.ReadFull(w.br, b[:]); err != nil {
				return nil, stripAddr(err)
			}
			n = uint64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			if _, err := io.ReadFull(w.br, b[:]); err != nil {
				return nil, stripAddr(err)
			}
			n = binary.BigEndian.Uint64(b[:])
		}
		if n > wsMaxMessage || uint64(len(msg))+n > wsMaxMessage {
			return nil, errors.New("central: a stream message is larger than this connector accepts")
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(w.br, mask[:]); err != nil {
				return nil, stripAddr(err)
			}
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(w.br, payload); err != nil {
			return nil, stripAddr(err)
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
		switch op {
		case wsOpPing:
			w.control(wsOpPong, payload)
		case wsOpPong:
		case wsOpClose:
			code := 1005
			if len(payload) >= 2 {
				code = int(binary.BigEndian.Uint16(payload))
			}
			w.control(wsOpClose, payload[:min(len(payload), 2)])
			return nil, &wsClosed{Code: code}
		case wsOpText, wsOpBinary:
			msg, started = payload, true
			if fin {
				return msg, nil
			}
		case wsOpContinuation:
			if !started {
				return nil, errors.New("central: a stream frame continues nothing")
			}
			msg = append(msg, payload...)
			if fin {
				return msg, nil
			}
		default:
			return nil, errors.New("central: an unknown stream frame")
		}
	}
}

// control sends one control frame (masked, as a client must). There is no
// method that sends a data frame.
func (w *wsConn) control(op byte, payload []byte) error {
	if len(payload) > 125 {
		payload = payload[:125]
	}
	var mask [4]byte
	rand.Read(mask[:])
	frame := make([]byte, 0, 6+len(payload))
	frame = append(frame, 0x80|op, 0x80|byte(len(payload)))
	frame = append(frame, mask[:]...)
	for i, b := range payload {
		frame = append(frame, b^mask[i%4])
	}
	w.wmu.Lock()
	defer w.wmu.Unlock()
	w.c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := w.c.Write(frame)
	return err
}

func (w *wsConn) ping() error { return w.control(wsOpPing, nil) }

// close sends a normal close frame and closes the connection.
func (w *wsConn) close() {
	w.control(wsOpClose, []byte{0x03, 0xe8}) // 1000
	w.c.Close()
}
