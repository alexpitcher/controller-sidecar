package model

import (
	"encoding/json"
	"testing"
)

func TestZeroValueIsUnavailable(t *testing.T) {
	var o Optional[bool]
	if o.Known() {
		t.Fatal("zero Optional must be unavailable")
	}
	b, _ := json.Marshal(o)
	if string(b) != "null" {
		t.Fatalf("got %s", b)
	}
}

func TestFalseAndZeroAreKnown(t *testing.T) {
	f, z := Some(false), Some(0.0)
	if v, ok := f.Get(); !ok || v {
		t.Fatal("false must be a known value")
	}
	b, _ := json.Marshal(z)
	if string(b) != "0" {
		t.Fatalf("got %s", b)
	}
}

func TestRoundTripNull(t *testing.T) {
	var o Optional[int64]
	if err := json.Unmarshal([]byte("null"), &o); err != nil || o.Known() {
		t.Fatal("null must decode as unavailable")
	}
	if err := json.Unmarshal([]byte("7"), &o); err != nil || !o.Known() {
		t.Fatal("7 must decode as known")
	}
}
