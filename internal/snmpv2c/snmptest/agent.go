// Package snmptest is a fake SNMPv2c agent for tests: an in-memory MIB served
// over UDP on the loopback interface.
package snmptest

import (
	"net"
	"sort"
	"sync"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c"
)

// Agent is a fake device. Set its objects before or between requests.
type Agent struct {
	Community string

	mu      sync.Mutex
	objs    map[string]snmpv2c.VarBind
	sorted  []snmpv2c.OID
	conn    net.PacketConn
	other   int // PDUs that were not Get, GetNext or GetBulk
	reqs    int
	silent  bool
	dropOID snmpv2c.OID
}

// New starts an agent on 127.0.0.1 that stops when the test ends.
func New(t testing.TB, community string) *Agent {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Community: community, objs: map[string]snmpv2c.VarBind{}, conn: conn}
	t.Cleanup(func() { conn.Close() })
	go a.serve()
	return a
}

// Addr is the agent's host:port.
func (a *Agent) Addr() string { return a.conn.LocalAddr().String() }

// Set stores one object (dotted OID).
func (a *Agent) Set(oid string, v snmpv2c.Value) {
	o := snmpv2c.MustOID(oid)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.objs[o.String()] = snmpv2c.VarBind{OID: o, Value: v}
	a.sorted = nil
}

// Int stores an INTEGER.
func (a *Agent) Int(oid string, v int64) {
	a.Set(oid, snmpv2c.Value{Type: snmpv2c.TagInteger, Int: v})
}

// Str stores an OCTET STRING from text.
func (a *Agent) Str(oid, v string) {
	a.Set(oid, snmpv2c.Value{Type: snmpv2c.TagOctetString, Bytes: []byte(v)})
}

// Bytes stores an OCTET STRING.
func (a *Agent) Bytes(oid string, v []byte) {
	a.Set(oid, snmpv2c.Value{Type: snmpv2c.TagOctetString, Bytes: v})
}

// Gauge stores a Gauge32.
func (a *Agent) Gauge(oid string, v uint64) {
	a.Set(oid, snmpv2c.Value{Type: snmpv2c.TagGauge32, Uint: v})
}

// Counter32 stores a Counter32.
func (a *Agent) Counter32(oid string, v uint64) {
	a.Set(oid, snmpv2c.Value{Type: snmpv2c.TagCounter32, Uint: v})
}

// Counter64 stores a Counter64.
func (a *Agent) Counter64(oid string, v uint64) {
	a.Set(oid, snmpv2c.Value{Type: snmpv2c.TagCounter64, Uint: v})
}

// Ticks stores a TimeTicks.
func (a *Agent) Ticks(oid string, v uint64) {
	a.Set(oid, snmpv2c.Value{Type: snmpv2c.TagTimeTicks, Uint: v})
}

// DeleteTree removes the object at a dotted OID and everything under it.
func (a *Agent) DeleteTree(prefix string) {
	p := snmpv2c.MustOID(prefix)
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, vb := range a.objs {
		if vb.OID.HasPrefix(p) || vb.OID.Cmp(p) == 0 {
			delete(a.objs, k)
		}
	}
	a.sorted = nil
}

// Silence makes the agent stop answering (an unreachable device).
func (a *Agent) Silence(on bool) {
	a.mu.Lock()
	a.silent = on
	a.mu.Unlock()
}

// SilenceTree makes the agent ignore requests that name an OID at or under
// prefix ("" to clear), like a device that times out on one table.
func (a *Agent) SilenceTree(prefix string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.dropOID = nil
	if prefix != "" {
		a.dropOID = snmpv2c.MustOID(prefix)
	}
}

// NonReadPDUs is how many PDUs other than Get, GetNext and GetBulk arrived.
func (a *Agent) NonReadPDUs() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.other
}

// Requests is how many requests arrived.
func (a *Agent) Requests() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reqs
}

func (a *Agent) index() []snmpv2c.OID {
	if a.sorted == nil {
		for _, vb := range a.objs {
			a.sorted = append(a.sorted, vb.OID)
		}
		sort.Slice(a.sorted, func(i, j int) bool { return a.sorted[i].Cmp(a.sorted[j]) < 0 })
	}
	return a.sorted
}

// after returns the first object whose OID is greater than o.
func (a *Agent) after(o snmpv2c.OID) (snmpv2c.VarBind, bool) {
	idx := a.index()
	i := sort.Search(len(idx), func(i int) bool { return idx[i].Cmp(o) > 0 })
	if i == len(idx) {
		return snmpv2c.VarBind{}, false
	}
	return a.objs[idx[i].String()], true
}

func (a *Agent) serve() {
	buf := make([]byte, 65535)
	for {
		n, from, err := a.conn.ReadFrom(buf)
		if err != nil {
			return
		}
		req, err := snmpv2c.Unmarshal(buf[:n])
		if err != nil {
			continue
		}
		if out := a.answer(req); out != nil {
			a.conn.WriteTo(out, from)
		}
	}
}

func (a *Agent) answer(req snmpv2c.Message) []byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reqs++
	if a.silent || req.Community != a.Community {
		return nil
	}
	if a.dropOID != nil {
		for _, vb := range req.VarBinds {
			if vb.OID.HasPrefix(a.dropOID) || vb.OID.Cmp(a.dropOID) == 0 {
				return nil
			}
		}
	}
	resp := snmpv2c.Message{Community: req.Community, PDU: snmpv2c.PDUResponse, RequestID: req.RequestID}
	end := func(o snmpv2c.OID) snmpv2c.VarBind {
		return snmpv2c.VarBind{OID: o, Value: snmpv2c.Value{Type: snmpv2c.TagEndOfMibView}}
	}
	switch req.PDU {
	case snmpv2c.PDUGet:
		for _, vb := range req.VarBinds {
			if got, ok := a.objs[vb.OID.String()]; ok {
				resp.VarBinds = append(resp.VarBinds, got)
			} else {
				resp.VarBinds = append(resp.VarBinds, snmpv2c.VarBind{OID: vb.OID, Value: snmpv2c.Value{Type: snmpv2c.TagNoSuchInstance}})
			}
		}
	case snmpv2c.PDUGetNext:
		for _, vb := range req.VarBinds {
			if got, ok := a.after(vb.OID); ok {
				resp.VarBinds = append(resp.VarBinds, got)
			} else {
				resp.VarBinds = append(resp.VarBinds, end(vb.OID))
			}
		}
	case snmpv2c.PDUGetBulk:
		// the client never uses non-repeaters, so every varbind repeats
		reps := int(req.ErrorIndex)
		if reps > 50 {
			reps = 50
		}
		for _, vb := range req.VarBinds {
			cur := vb.OID
			for i := 0; i < reps; i++ {
				got, ok := a.after(cur)
				if !ok {
					resp.VarBinds = append(resp.VarBinds, end(cur))
					break
				}
				resp.VarBinds = append(resp.VarBinds, got)
				cur = got.OID
			}
		}
	default:
		a.other++
		resp.ErrorStatus, resp.ErrorIndex = 17, 1 // notWritable
		resp.VarBinds = req.VarBinds
	}
	out, err := resp.Marshal()
	if err != nil {
		return nil
	}
	return out
}
