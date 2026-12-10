package snmptest_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c"
	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c/snmptest"
)

// A walk in net-snmp's numeric form is loaded object by object with its
// types, and a line that is not understood stops the load.
func TestLoadWalk(t *testing.T) {
	a := snmptest.New(t, "c")
	n, err := a.LoadWalk(`.1.3.6.1.2.1.1.1.0 = STRING: "line one
line two"
.1.3.6.1.2.1.1.2.0 = OID: .1.3.6.1.4.1.99999.1
.1.3.6.1.2.1.1.3.0 = Timeticks: (12345) 0:02:03.45
.1.3.6.1.2.1.1.5.0 = ""
.1.3.6.1.2.1.2.2.1.3.1 = INTEGER: 117
.1.3.6.1.2.1.2.2.1.5.1 = Gauge32: 1000000000
.1.3.6.1.2.1.2.2.1.8.1 = INTEGER: up(1)
.1.3.6.1.2.1.2.2.1.10.1 = Counter32: 7
.1.3.6.1.2.1.31.1.1.1.6.1 = Counter64: 13282213932
.1.0.8802.1.1.2.1.3.7.1.3.20 = Hex-STRING: 02 00 00 00 00 31
.1.3.6.1.2.1.105.1.1.1 = No Such Object available on this agent at this OID
`)
	if err != nil || n != 10 {
		t.Fatalf("%d objects, %v", n, err)
	}
	c, err := snmpv2c.Dial(snmpv2c.Options{Address: a.Addr(), Community: "c", Timeout: time.Second, Retries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	oids := []string{"1.3.6.1.2.1.1.1.0", "1.3.6.1.2.1.1.3.0", "1.3.6.1.2.1.1.5.0", "1.3.6.1.2.1.2.2.1.8.1", "1.3.6.1.2.1.31.1.1.1.6.1", "1.0.8802.1.1.2.1.3.7.1.3.20", "1.3.6.1.2.1.105.1.1.1"}
	var ask []snmpv2c.OID
	for _, o := range oids {
		ask = append(ask, snmpv2c.MustOID(o))
	}
	got, err := c.Get(context.Background(), ask...)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := got[0].Value.Text(); s != "line one\nline two" {
		t.Errorf("multi-line string %q", s)
	}
	if v, ok := got[1].Value.Number(); !ok || v != 12345 || got[1].Value.Type != snmpv2c.TagTimeTicks {
		t.Errorf("timeticks %+v", got[1].Value)
	}
	if s, ok := got[2].Value.Text(); !ok || s != "" {
		t.Errorf("empty string %+v", got[2].Value)
	}
	if v, _ := got[3].Value.Number(); v != 1 {
		t.Errorf("enumerated integer %+v", got[3].Value)
	}
	if v, _ := got[4].Value.Number(); v != 13282213932 || got[4].Value.Type != snmpv2c.TagCounter64 {
		t.Errorf("counter64 %+v", got[4].Value)
	}
	if string(got[5].Value.Bytes) != "\x02\x00\x00\x00\x00\x31" {
		t.Errorf("hex string %x", got[5].Value.Bytes)
	}
	if !got[6].Value.Missing() {
		t.Errorf("an object the walk said does not exist was loaded: %+v", got[6].Value)
	}
	for _, bad := range []string{"not a walk line", ".1.3.6.1 = IpAddress: 192.0.2.1", `.1.3.6.1 = STRING: "never closed`, ".1.3.6.1 = INTEGER: many"} {
		if _, err := snmptest.New(t, "c").LoadWalk(bad); err == nil || !strings.Contains(err.Error(), "snmptest") {
			t.Errorf("%q: loaded, err %v", bad, err)
		}
	}
}
