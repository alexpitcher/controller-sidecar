package snmpv2c_test

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c"
	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c/snmptest"
)

func dial(t *testing.T, a *snmptest.Agent, community string) *snmpv2c.Client {
	t.Helper()
	c, err := snmpv2c.Dial(snmpv2c.Options{Address: a.Addr(), Community: community, Timeout: time.Second, Retries: -1, MaxRepetitions: 3})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestMessageRoundTripsEveryValueType(t *testing.T) {
	in := snmpv2c.Message{Community: "c", PDU: snmpv2c.PDUResponse, RequestID: 0x7fffffff, VarBinds: []snmpv2c.VarBind{
		{OID: snmpv2c.MustOID("1.3.6.1.2.1.1.1.0"), Value: snmpv2c.Value{Type: snmpv2c.TagOctetString, Bytes: []byte(strings.Repeat("x", 300))}},
		{OID: snmpv2c.MustOID("1.0.8802.1.1.2.1.4.1.1.5.0.7.1"), Value: snmpv2c.Value{Type: snmpv2c.TagInteger, Int: -129}},
		{OID: snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.6.4294967295"), Value: snmpv2c.Value{Type: snmpv2c.TagCounter64, Uint: 1<<64 - 1}},
		{OID: snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.10.1"), Value: snmpv2c.Value{Type: snmpv2c.TagCounter32, Uint: 1<<32 - 1}},
		{OID: snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.5.1"), Value: snmpv2c.Value{Type: snmpv2c.TagGauge32, Uint: 128}},
		{OID: snmpv2c.MustOID("1.3.6.1.2.1.1.3.0"), Value: snmpv2c.Value{Type: snmpv2c.TagTimeTicks, Uint: 0}},
		{OID: snmpv2c.MustOID("1.3.6.1.2.1.1.2.0"), Value: snmpv2c.Value{Type: snmpv2c.TagOID, OID: snmpv2c.MustOID("1.3.6.1.4.1.99999.1.200")}},
		{OID: snmpv2c.MustOID("1.3.6.1.2.1.4.20.1.1.1"), Value: snmpv2c.Value{Type: snmpv2c.TagIPAddress, Bytes: []byte{192, 0, 2, 1}}},
		{OID: snmpv2c.MustOID("1.3.6.1.2.1.9.9"), Value: snmpv2c.Value{Type: snmpv2c.TagNoSuchInstance}},
	}}
	b, err := in.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	out, err := snmpv2c.Unmarshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip changed the message:\n in  %+v\n out %+v", in, out)
	}
	for i := range b {
		if _, err := snmpv2c.Unmarshal(b[:i]); err == nil {
			t.Fatalf("a message cut at byte %d decoded without error", i)
		}
	}
}

func TestWalkStaysInTheSubtreeAndPagesThroughIt(t *testing.T) {
	a := snmptest.New(t, "ro")
	for i := 1; i <= 8; i++ {
		a.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.8.%d", i), int64(i))
	}
	a.Int("1.3.6.1.2.1.2.2.1.9.1", 99)
	c := dial(t, a, "ro")
	vbs, err := c.Walk(context.Background(), snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.8"))
	if err != nil || len(vbs) != 8 {
		t.Fatalf("%v, %d rows", err, len(vbs))
	}
	if n, _ := vbs[7].Value.Number(); n != 8 {
		t.Fatalf("last row %+v", vbs[7])
	}
	if vbs, err := c.Walk(context.Background(), snmpv2c.MustOID("1.3.6.1.2.1.99")); err != nil || len(vbs) != 0 {
		t.Fatalf("an absent table must walk empty without error: %v %v", err, vbs)
	}
	got, err := c.Get(context.Background(), snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.9.1"), snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.9.2"))
	if err != nil || got[0].Value.Int != 99 || !got[1].Value.Missing() {
		t.Fatalf("%v %+v", err, got)
	}
	if a.NonReadPDUs() != 0 {
		t.Fatal("the client sent something other than a read")
	}
}

func TestNoReplyIsAnErrorAndCancellationInterruptsTheWait(t *testing.T) {
	a := snmptest.New(t, "ro")
	a.Int("1.3.6.1.2.1.1.7.0", 2)
	oid := snmpv2c.MustOID("1.3.6.1.2.1.1.7.0")
	if _, err := dial(t, a, "wrong").Get(context.Background(), oid); err == nil {
		t.Fatal("a community the agent does not accept must end in an error")
	}
	a.Silence(true)
	c, err := snmpv2c.Dial(snmpv2c.Options{Address: a.Addr(), Community: "ro", Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	if _, err := c.Get(ctx, oid); err == nil {
		t.Fatal("want an error")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("cancellation did not interrupt the wait")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := c.Get(context.Background(), oid); err == nil {
		t.Fatal("a closed client must refuse")
	}
}
