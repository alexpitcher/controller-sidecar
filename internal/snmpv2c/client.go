package snmpv2c

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// Options configure a Client.
type Options struct {
	// Address is host or host:port; the port defaults to 161.
	Address string
	// Community is the read community.
	Community string
	// Timeout is how long to wait for one reply (2s when zero).
	Timeout time.Duration
	// Retries is how many times a request is re-sent after a timeout (2 when zero; negative for none).
	Retries int
	// MaxRepetitions is the GetBulk page size (20 when zero).
	MaxRepetitions int
}

// Client talks to one agent. It is safe for concurrent use; requests are serialised.
type Client struct {
	o    Options
	mu   sync.Mutex
	conn net.Conn
	id   int32
}

// ErrClosed is returned by a request on a closed client.
var ErrClosed = errors.New("snmpv2c: client is closed")

// Dial opens the UDP socket. Nothing is sent until the first request.
func Dial(o Options) (*Client, error) {
	if o.Address == "" {
		return nil, errors.New("snmpv2c: no address")
	}
	if o.Community == "" {
		return nil, errors.New("snmpv2c: no community")
	}
	if _, _, err := net.SplitHostPort(o.Address); err != nil {
		o.Address = net.JoinHostPort(o.Address, "161")
	}
	if o.Timeout <= 0 {
		o.Timeout = 2 * time.Second
	}
	if o.Retries == 0 {
		o.Retries = 2
	} else if o.Retries < 0 {
		o.Retries = 0
	}
	if o.MaxRepetitions <= 0 {
		o.MaxRepetitions = 20
	}
	conn, err := net.Dial("udp", o.Address)
	if err != nil {
		return nil, fmt.Errorf("snmpv2c: %w", err)
	}
	return &Client{o: o, conn: conn, id: int32(time.Now().UnixNano() & 0x3fffffff)}, nil
}

// Close releases the socket. It is safe to call twice.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	c.conn = nil
	return err
}

// AgentError is an error-status the agent returned.
type AgentError struct {
	Status, Index int32
}

func (e *AgentError) Error() string {
	n := map[int32]string{1: "tooBig", 2: "noSuchName", 5: "genErr", 6: "noAccess", 16: "authorizationError"}[e.Status]
	if n == "" {
		n = "an error"
	}
	return fmt.Sprintf("snmpv2c: the agent answered %s (status %d, index %d)", n, e.Status, e.Index)
}

// roundTrip sends one request and waits for the reply with the same request-id.
func (c *Client) roundTrip(ctx context.Context, pdu byte, f1, f2 int32, oids []OID) ([]VarBind, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return nil, ErrClosed
	}
	c.id = (c.id + 1) & 0x7fffffff
	req := Message{Community: c.o.Community, PDU: pdu, RequestID: c.id, ErrorStatus: f1, ErrorIndex: f2}
	for _, o := range oids {
		req.VarBinds = append(req.VarBinds, VarBind{OID: o, Value: Value{Type: TagNull}})
	}
	out, err := req.Marshal()
	if err != nil {
		return nil, err
	}
	// a cancelled context interrupts the wait
	conn := c.conn
	stop := context.AfterFunc(ctx, func() { conn.SetReadDeadline(time.Unix(1, 0)) })
	defer stop()
	buf := make([]byte, 65535)
	for attempt := 0; attempt <= c.o.Retries; attempt++ {
		if _, err := conn.Write(out); err != nil {
			return nil, fmt.Errorf("snmpv2c: send: %w", err)
		}
		conn.SetReadDeadline(time.Now().Add(c.o.Timeout))
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			n, err := conn.Read(buf)
			if err != nil {
				if cerr := ctx.Err(); cerr != nil {
					return nil, cerr
				}
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					break // re-send
				}
				return nil, fmt.Errorf("snmpv2c: receive: %w", err)
			}
			resp, err := Unmarshal(buf[:n])
			if err != nil || resp.PDU != PDUResponse || resp.RequestID != req.RequestID {
				continue // not the answer to this request
			}
			if resp.ErrorStatus != 0 {
				return nil, &AgentError{Status: resp.ErrorStatus, Index: resp.ErrorIndex}
			}
			return resp.VarBinds, nil
		}
	}
	return nil, fmt.Errorf("snmpv2c: no reply from %s after %d attempt(s) (unreachable, SNMP disabled, or the community is not accepted)", c.o.Address, c.o.Retries+1)
}

// Get reads the named objects. An object the agent does not have comes back
// with Value.Missing() true; it is not an error.
func (c *Client) Get(ctx context.Context, oids ...OID) ([]VarBind, error) {
	vbs, err := c.roundTrip(ctx, PDUGet, 0, 0, oids)
	if err != nil {
		return nil, err
	}
	if len(vbs) != len(oids) {
		return nil, fmt.Errorf("snmpv2c: asked for %d objects, the agent answered %d", len(oids), len(vbs))
	}
	return vbs, nil
}

// Walk reads every object under root, in order. An empty result means the
// agent has nothing there; it is not an error.
func (c *Client) Walk(ctx context.Context, root OID) ([]VarBind, error) {
	var out []VarBind
	next := root
	reps := int32(c.o.MaxRepetitions)
	for {
		vbs, err := c.roundTrip(ctx, PDUGetBulk, 0, reps, []OID{next})
		if err != nil {
			var ae *AgentError
			if errors.As(err, &ae) && ae.Status == 1 && reps > 1 {
				reps /= 2 // tooBig: ask for less
				continue
			}
			return nil, err
		}
		if len(vbs) == 0 {
			return out, nil
		}
		for _, vb := range vbs {
			if vb.Value.Type == TagEndOfMibView || !vb.OID.HasPrefix(root) {
				return out, nil
			}
			if vb.OID.Cmp(next) <= 0 {
				return nil, fmt.Errorf("snmpv2c: the agent's walk of %s does not advance (at %s)", root, vb.OID)
			}
			out = append(out, vb)
			next = vb.OID
		}
	}
}
