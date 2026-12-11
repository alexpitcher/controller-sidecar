package central

import (
	"encoding/binary"
	"errors"
	"math"
	"time"
)

// A reader for the protobuf wire format, enough to take named fields out of
// the messages of Central's streaming API by their field numbers. The numbers
// come from the .proto text HPE publishes on its developer pages
// (docs/SOURCES.md 78); nothing is generated and no dependency is added
// (docs/39).

var errPB = errors.New("central: a stream message is not well-formed protobuf")

// pbField is one field of a message: Num and the wire type, with the value
// as a varint or fixed number (Val) or as bytes (Data).
type pbField struct {
	Num  int
	Type int // 0 varint, 1 64-bit, 2 length-delimited, 5 32-bit
	Val  uint64
	Data []byte
}

// pbEach calls fn for every field of a message, in order. fn returning false
// stops the walk.
func pbEach(b []byte, fn func(f pbField) bool) error {
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 || tag>>3 == 0 || tag>>3 > 1<<29 {
			return errPB
		}
		b = b[n:]
		f := pbField{Num: int(tag >> 3), Type: int(tag & 7)}
		switch f.Type {
		case 0:
			v, n := binary.Uvarint(b)
			if n <= 0 {
				return errPB
			}
			f.Val, b = v, b[n:]
		case 1:
			if len(b) < 8 {
				return errPB
			}
			f.Val, b = binary.LittleEndian.Uint64(b), b[8:]
		case 2:
			l, n := binary.Uvarint(b)
			if n <= 0 || l > uint64(len(b)-n) {
				return errPB
			}
			f.Data, b = b[n:n+int(l)], b[n+int(l):]
		case 5:
			if len(b) < 4 {
				return errPB
			}
			f.Val, b = uint64(binary.LittleEndian.Uint32(b)), b[4:]
		default:
			return errPB
		}
		if !fn(f) {
			return nil
		}
	}
	return nil
}

// pbString returns the first occurrence of a string field, without walking
// further: the way an event's device is read before anything else.
func pbString(b []byte, num int) (string, bool) {
	var out string
	found := false
	pbEach(b, func(f pbField) bool {
		if f.Num == num && f.Type == 2 {
			out, found = string(f.Data), true
			return false
		}
		return true
	})
	return out, found
}

func (f pbField) str() string      { return string(f.Data) }
func (f pbField) i32() int         { return int(int32(f.Val)) }
func (f pbField) float32() float64 { return float64(math.Float32frombits(uint32(f.Val))) }

// pbTimestamp reads a google.protobuf.Timestamp (seconds = 1, nanos = 2).
func pbTimestamp(b []byte) time.Time {
	var s, n int64
	if pbEach(b, func(f pbField) bool {
		switch f.Num {
		case 1:
			s = int64(f.Val)
		case 2:
			n = int64(int32(f.Val))
		}
		return true
	}) != nil || s <= 0 {
		return time.Time{}
	}
	return time.Unix(s, n).UTC()
}
