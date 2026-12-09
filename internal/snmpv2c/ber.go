// Package snmpv2c is a small read-only SNMPv2c client (RFC 3416 over UDP,
// RFC 1901 community framing). It can send GetRequest, GetNextRequest and
// GetBulkRequest and nothing else: there is no SetRequest in this package, so
// a reader built on it cannot change a device.
//
// SNMPv2c sends the community string and all data in clear text. SNMPv3 is not
// implemented.
package snmpv2c

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// BER / SNMP type tags.
const (
	TagInteger     byte = 0x02
	TagOctetString byte = 0x04
	TagNull        byte = 0x05
	TagOID         byte = 0x06
	TagSequence    byte = 0x30
	TagIPAddress   byte = 0x40
	TagCounter32   byte = 0x41
	TagGauge32     byte = 0x42
	TagTimeTicks   byte = 0x43
	TagOpaque      byte = 0x44
	TagCounter64   byte = 0x46

	TagNoSuchObject   byte = 0x80
	TagNoSuchInstance byte = 0x81
	TagEndOfMibView   byte = 0x82

	PDUGet      byte = 0xA0
	PDUGetNext  byte = 0xA1
	PDUResponse byte = 0xA2
	PDUGetBulk  byte = 0xA5
)

// OID is an object identifier.
type OID []uint32

// ParseOID reads dotted notation ("1.3.6.1.2.1.1.1.0"; a leading dot is allowed).
func ParseOID(s string) (OID, error) {
	parts := strings.Split(strings.TrimPrefix(s, "."), ".")
	if len(parts) < 2 {
		return nil, fmt.Errorf("snmpv2c: OID %q is too short", s)
	}
	o := make(OID, len(parts))
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("snmpv2c: OID %q: %v", s, err)
		}
		o[i] = uint32(n)
	}
	return o, nil
}

// MustOID is ParseOID for constants.
func MustOID(s string) OID {
	o, err := ParseOID(s)
	if err != nil {
		panic(err)
	}
	return o
}

func (o OID) String() string {
	var b strings.Builder
	for i, n := range o {
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(strconv.FormatUint(uint64(n), 10))
	}
	return b.String()
}

// HasPrefix reports whether o lies in the subtree rooted at p (and is not p itself).
func (o OID) HasPrefix(p OID) bool {
	if len(o) <= len(p) {
		return false
	}
	for i := range p {
		if o[i] != p[i] {
			return false
		}
	}
	return true
}

// Cmp orders OIDs lexicographically.
func (o OID) Cmp(b OID) int {
	for i := 0; i < len(o) && i < len(b); i++ {
		if o[i] != b[i] {
			if o[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return len(o) - len(b)
}

// Value is one SNMP value. Which field is set depends on Type: Int for
// INTEGER; Uint for Counter32, Gauge32, TimeTicks and Counter64; Bytes for
// OCTET STRING, IpAddress and Opaque; OID for OBJECT IDENTIFIER. Null and the
// three exception types carry nothing.
type Value struct {
	Type  byte
	Int   int64
	Uint  uint64
	Bytes []byte
	OID   OID
}

// Missing reports whether the agent answered that the object does not exist.
func (v Value) Missing() bool {
	return v.Type == TagNoSuchObject || v.Type == TagNoSuchInstance || v.Type == TagEndOfMibView || v.Type == TagNull
}

// Number returns an integer-like value as int64 (ok false for anything else,
// or for an unsigned value too large for int64).
func (v Value) Number() (int64, bool) {
	switch v.Type {
	case TagInteger:
		return v.Int, true
	case TagCounter32, TagGauge32, TagTimeTicks, TagCounter64:
		if v.Uint > 1<<63-1 {
			return 0, false
		}
		return int64(v.Uint), true
	}
	return 0, false
}

// Text returns an OCTET STRING as a string (ok false for anything else).
func (v Value) Text() (string, bool) {
	if v.Type != TagOctetString {
		return "", false
	}
	return string(v.Bytes), true
}

// VarBind is one name and value.
type VarBind struct {
	OID   OID
	Value Value
}

// Message is one SNMPv2c message.
type Message struct {
	Community string
	PDU       byte
	RequestID int32
	// ErrorStatus and ErrorIndex; in a GetBulkRequest these two fields carry
	// non-repeaters and max-repetitions.
	ErrorStatus int32
	ErrorIndex  int32
	VarBinds    []VarBind
}

var errMalformed = errors.New("snmpv2c: truncated or malformed BER")

func appendLen(b []byte, n int) []byte {
	switch {
	case n < 0x80:
		return append(b, byte(n))
	case n < 0x100:
		return append(b, 0x81, byte(n))
	case n < 0x10000:
		return append(b, 0x82, byte(n>>8), byte(n))
	default:
		return append(b, 0x83, byte(n>>16), byte(n>>8), byte(n))
	}
}

func appendTLV(b []byte, tag byte, content []byte) []byte {
	b = append(b, tag)
	b = appendLen(b, len(content))
	return append(b, content...)
}

func intBytes(v int64) []byte {
	n := 1
	for x := v; x > 127 || x < -128; x >>= 8 {
		n++
	}
	out := make([]byte, n)
	for i := n - 1; i >= 0; i-- {
		out[i] = byte(v)
		v >>= 8
	}
	return out
}

func uintBytes(v uint64) []byte {
	out := []byte{byte(v)}
	for v >>= 8; v > 0; v >>= 8 {
		out = append([]byte{byte(v)}, out...)
	}
	if out[0]&0x80 != 0 {
		out = append([]byte{0}, out...)
	}
	return out
}

func appendBase128(b []byte, v uint64) []byte {
	var tmp [10]byte
	i := len(tmp) - 1
	tmp[i] = byte(v & 0x7f)
	for v >>= 7; v > 0; v >>= 7 {
		i--
		tmp[i] = byte(v&0x7f) | 0x80
	}
	return append(b, tmp[i:]...)
}

func oidBytes(o OID) ([]byte, error) {
	if len(o) < 2 || o[0] > 2 || (o[0] < 2 && o[1] > 39) {
		return nil, fmt.Errorf("snmpv2c: OID %v cannot be encoded", []uint32(o))
	}
	b := appendBase128(nil, uint64(o[0])*40+uint64(o[1]))
	for _, n := range o[2:] {
		b = appendBase128(b, uint64(n))
	}
	return b, nil
}

func appendValue(b []byte, v Value) ([]byte, error) {
	switch v.Type {
	case TagInteger:
		return appendTLV(b, v.Type, intBytes(v.Int)), nil
	case TagCounter32, TagGauge32, TagTimeTicks, TagCounter64:
		return appendTLV(b, v.Type, uintBytes(v.Uint)), nil
	case TagOctetString, TagIPAddress, TagOpaque:
		return appendTLV(b, v.Type, v.Bytes), nil
	case TagOID:
		ob, err := oidBytes(v.OID)
		if err != nil {
			return nil, err
		}
		return appendTLV(b, v.Type, ob), nil
	case TagNull, TagNoSuchObject, TagNoSuchInstance, TagEndOfMibView:
		return append(b, v.Type, 0), nil
	}
	return nil, fmt.Errorf("snmpv2c: value type 0x%02x cannot be encoded", v.Type)
}

// Marshal encodes a message.
func (m Message) Marshal() ([]byte, error) {
	var vbs []byte
	for _, vb := range m.VarBinds {
		ob, err := oidBytes(vb.OID)
		if err != nil {
			return nil, err
		}
		one := appendTLV(nil, TagOID, ob)
		if one, err = appendValue(one, vb.Value); err != nil {
			return nil, err
		}
		vbs = appendTLV(vbs, TagSequence, one)
	}
	pdu := appendTLV(nil, TagInteger, intBytes(int64(m.RequestID)))
	pdu = appendTLV(pdu, TagInteger, intBytes(int64(m.ErrorStatus)))
	pdu = appendTLV(pdu, TagInteger, intBytes(int64(m.ErrorIndex)))
	pdu = appendTLV(pdu, TagSequence, vbs)
	body := appendTLV(nil, TagInteger, []byte{1}) // version: SNMPv2c
	body = appendTLV(body, TagOctetString, []byte(m.Community))
	body = appendTLV(body, m.PDU, pdu)
	return appendTLV(nil, TagSequence, body), nil
}

// readTLV splits one element off the front of b.
func readTLV(b []byte) (tag byte, content, rest []byte, err error) {
	if len(b) < 2 {
		return 0, nil, nil, errMalformed
	}
	tag = b[0]
	n := int(b[1])
	b = b[2:]
	if n&0x80 != 0 {
		k := n & 0x7f
		if k == 0 || k > 3 || len(b) < k {
			return 0, nil, nil, errMalformed
		}
		n = 0
		for _, c := range b[:k] {
			n = n<<8 | int(c)
		}
		b = b[k:]
	}
	if len(b) < n {
		return 0, nil, nil, errMalformed
	}
	return tag, b[:n], b[n:], nil
}

func parseInt(c []byte) (int64, error) {
	if len(c) == 0 || len(c) > 8 {
		return 0, errMalformed
	}
	v := int64(int8(c[0]))
	for _, x := range c[1:] {
		v = v<<8 | int64(x)
	}
	return v, nil
}

func parseUint(c []byte) (uint64, error) {
	if len(c) == 0 || len(c) > 9 || (len(c) == 9 && c[0] != 0) {
		return 0, errMalformed
	}
	var v uint64
	for _, x := range c {
		v = v<<8 | uint64(x)
	}
	return v, nil
}

func parseOID(c []byte) (OID, error) {
	if len(c) == 0 || c[len(c)-1]&0x80 != 0 {
		return nil, errMalformed
	}
	var subs []uint64
	var cur uint64
	for _, x := range c {
		cur = cur<<7 | uint64(x&0x7f)
		if cur > 1<<32+79 {
			return nil, errMalformed
		}
		if x&0x80 == 0 {
			subs = append(subs, cur)
			cur = 0
		}
	}
	first := subs[0]
	o := make(OID, 0, len(subs)+1)
	switch {
	case first < 40:
		o = append(o, 0, uint32(first))
	case first < 80:
		o = append(o, 1, uint32(first-40))
	default:
		o = append(o, 2, uint32(first-80))
	}
	for _, s := range subs[1:] {
		if s > 1<<32-1 {
			return nil, errMalformed
		}
		o = append(o, uint32(s))
	}
	return o, nil
}

func parseValue(tag byte, c []byte) (Value, error) {
	v := Value{Type: tag}
	var err error
	switch tag {
	case TagInteger:
		v.Int, err = parseInt(c)
	case TagCounter32, TagGauge32, TagTimeTicks, TagCounter64:
		v.Uint, err = parseUint(c)
	case TagOctetString, TagIPAddress, TagOpaque:
		v.Bytes = append([]byte{}, c...)
	case TagOID:
		v.OID, err = parseOID(c)
	case TagNull, TagNoSuchObject, TagNoSuchInstance, TagEndOfMibView:
	default:
		err = fmt.Errorf("snmpv2c: unknown value type 0x%02x", tag)
	}
	return v, err
}

// Unmarshal decodes a message.
func Unmarshal(b []byte) (Message, error) {
	var m Message
	tag, body, _, err := readTLV(b)
	if err != nil || tag != TagSequence {
		return m, errMalformed
	}
	tag, c, body, err := readTLV(body)
	if err != nil || tag != TagInteger {
		return m, errMalformed
	}
	if ver, err := parseInt(c); err != nil || ver != 1 {
		return m, fmt.Errorf("snmpv2c: message is not SNMPv2c (version field %d)", ver)
	}
	tag, c, body, err = readTLV(body)
	if err != nil || tag != TagOctetString {
		return m, errMalformed
	}
	m.Community = string(c)
	tag, pdu, _, err := readTLV(body)
	if err != nil {
		return m, errMalformed
	}
	m.PDU = tag
	var ints [3]int64
	for i := range ints {
		tag, c, pdu, err = readTLV(pdu)
		if err != nil || tag != TagInteger {
			return m, errMalformed
		}
		if ints[i], err = parseInt(c); err != nil {
			return m, err
		}
	}
	m.RequestID, m.ErrorStatus, m.ErrorIndex = int32(ints[0]), int32(ints[1]), int32(ints[2])
	tag, list, _, err := readTLV(pdu)
	if err != nil || tag != TagSequence {
		return m, errMalformed
	}
	for len(list) > 0 {
		var one []byte
		tag, one, list, err = readTLV(list)
		if err != nil || tag != TagSequence {
			return m, errMalformed
		}
		tag, c, one, err = readTLV(one)
		if err != nil || tag != TagOID {
			return m, errMalformed
		}
		oid, err := parseOID(c)
		if err != nil {
			return m, err
		}
		tag, c, _, err = readTLV(one)
		if err != nil {
			return m, errMalformed
		}
		val, err := parseValue(tag, c)
		if err != nil {
			return m, err
		}
		m.VarBinds = append(m.VarBinds, VarBind{OID: oid, Value: val})
	}
	return m, nil
}
