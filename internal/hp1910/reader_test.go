package hp1910_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/hp1910"
	"github.com/alexpitcher/controller-sidecar/internal/hp1910/hp1910test"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c"
	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c/snmptest"
)

func TestReaderPassesTheConnectorSuite(t *testing.T) {
	for _, number := range hp1910.Products() {
		t.Run(number, func(t *testing.T) {
			conformance.RunSwitch(t, func(t *testing.T) connector.SwitchReader {
				return hp1910test.New(t, number).Reader(t)
			})
		})
	}
}

func TestIdentifyReportsTheDocumentedLayout(t *testing.T) {
	for number, want := range map[string]struct {
		access, uplinks int
		accessMbps      int64
		poe             bool
	}{
		"JG538A": {24, 2, 100, false},
		"JG539A": {24, 2, 100, true},
		"JE006A": {24, 4, 1000, false},
		"JE007A": {24, 4, 1000, true},
		"JE008A": {24, 4, 1000, true},
		"J9979A": {8, 0, 1000, false},
	} {
		f := hp1910test.New(t, number)
		id, err := f.Reader(t).Identify(context.Background())
		if err != nil {
			t.Fatalf("%s: %v", number, err)
		}
		var access, uplinks int
		for _, p := range id.Layout {
			if p.Kind == model.KindUplink {
				uplinks++
			} else {
				access++
			}
		}
		if access != want.access || uplinks != want.uplinks || id.Layout[0].CapableMbps != want.accessMbps || (uplinks > 0 && id.Layout[len(id.Layout)-1].CapableMbps != 1000) {
			t.Errorf("%s: %d access + %d uplinks, first %+v", number, access, uplinks, id.Layout[0])
		}
		if id.SKU != number || id.PoE == nil || *id.PoE != want.poe {
			t.Errorf("%s: SKU %q PoE %v", number, id.SKU, id.PoE)
		}
		if id.Layout[0].NativeID == "" || strings.HasPrefix(id.Layout[0].NativeID, "virtual") {
			t.Errorf("%s: first port %q", number, id.Layout[0].NativeID)
		}
		if f.NonReadPDUs() != 0 {
			t.Errorf("%s: the reader sent something other than a read", number)
		}
	}
}

func TestTheModelIsNeverGuessed(t *testing.T) {
	ctx := context.Background()
	// the device does not say what it is: refused until the operator names it
	f := hp1910test.New(t, "JG538A")
	f.DeleteTree("1.3.6.1.2.1.47")
	r := f.Reader(t)
	if _, err := r.Identify(ctx); err == nil || !strings.Contains(err.Error(), "settings.model") {
		t.Fatalf("want a request for settings.model, got %v", err)
	}
	r.Model = "jg538a"
	if id, err := r.Identify(ctx); err != nil || id.SKU != "JG538A" {
		t.Fatalf("%v %+v", err, id)
	}
	// the operator's model contradicts the device
	r = hp1910test.New(t, "JG538A").Reader(t)
	r.Model = "JE006A"
	if _, err := r.Identify(ctx); err == nil {
		t.Fatal("a configured model the device contradicts must be refused")
	}
	// a product number that is not a supported 1910-24
	f = hp1910test.New(t, "JG538A")
	f.Str("1.3.6.1.2.1.47.1.1.1.1.13.1", "Some Other Switch JG540A")
	if _, err := f.Reader(t).Identify(ctx); err == nil || !strings.Contains(err.Error(), "JG540A") {
		t.Fatalf("want JG540A refused, got %v", err)
	}
	// a logical interface typed as Ethernet that is not a bridge port is left out
	// (shape from a third-party report of a real 1910-24G: more interface rows
	// than bridge ports)
	f = hp1910test.New(t, "JG538A")
	f.Int("1.3.6.1.2.1.2.2.1.3.200", 6)
	if id, err := f.Reader(t).Identify(ctx); err != nil || len(id.Layout) != 26 {
		t.Fatalf("%v, %d ports", err, len(id.Layout))
	}
	// the wrong number of ports: an extra bridge port, or no bridge table to
	// tell the extra interface apart
	f = hp1910test.New(t, "JG538A")
	f.Int("1.3.6.1.2.1.2.2.1.3.200", 6)
	f.Int("1.3.6.1.2.1.17.1.4.1.2.27", 200)
	if _, err := f.Reader(t).Identify(ctx); !errors.Is(err, hp1910.ErrLayoutMismatch) {
		t.Fatalf("want hp1910.ErrLayoutMismatch, got %v", err)
	}
	f = hp1910test.New(t, "JG538A")
	f.Int("1.3.6.1.2.1.2.2.1.3.200", 6)
	f.DeleteTree("1.3.6.1.2.1.17.1.4")
	if _, err := f.Reader(t).Identify(ctx); !errors.Is(err, hp1910.ErrLayoutMismatch) {
		t.Fatalf("want hp1910.ErrLayoutMismatch, got %v", err)
	}
}

func TestFetchReportsWhatTheSwitchSaysAndNothingElse(t *testing.T) {
	f := hp1910test.New(t, "JG538A")
	f.Str("1.3.6.1.2.1.31.1.1.1.18.11", " printer ")
	f.Int("1.3.6.1.2.1.10.7.2.1.19.14", 2)            // port 4: half duplex
	f.Int("1.3.6.1.2.1.26.5.1.1.1.14.1", 2)           // port 4: autonegotiation off
	f.Gauge("1.3.6.1.2.1.17.7.1.4.5.1.1.4", 20)       // port 4: PVID 20
	f.Int("1.3.6.1.2.1.2.2.1.8.15", 5)                // port 5: dormant
	f.DeleteTree("1.3.6.1.2.1.31.1.1.1.6.16")         // port 6: no 64-bit octet counter
	f.DeleteTree("1.3.6.1.2.1.2.2.1.14.17")           // port 7: no error counter
	f.DeleteTree("1.3.6.1.2.1.31.1.1.1.2.18")         // port 8: no multicast packet counter
	f.DeleteTree("1.3.6.1.2.1.2.2.1.8.19")            // port 9: missing from the status table
	f.Counter64("1.3.6.1.2.1.31.1.1.1.6.20", 1<<64-1) // port 10: a counter too large for the model
	f.DeleteTree("1.3.6.1.2.1.2.2.1.10.20")           // ... and no 32-bit one
	r := f.Reader(t)
	snap, err := r.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.Hostname != "lab-1910" || snap.Source != "hp1910-live" {
		t.Errorf("hostname %q source %q", snap.Hostname, snap.Source)
	}
	if up, ok := snap.UptimeSec.Get(); !ok || up != 1234 {
		t.Errorf("uptime %v %v", up, ok)
	}
	if snap.CPUPct.Known() || snap.MemPct.Known() || snap.PoEBudgetW.Known() || snap.MACsKnown || snap.NeighborsKnown {
		t.Error("something that was never read is reported as known")
	}
	if len(snap.Ports) != 26 {
		t.Fatalf("%d ports", len(snap.Ports))
	}
	p := snap.Ports
	if p[0].NativeID != "Ethernet1/0/1" || p[0].Description != "printer" || p[0].Kind != model.KindAccess || p[25].Kind != model.KindUplink || p[25].NativeID != "GigabitEthernet1/0/26" {
		t.Errorf("port 1 %+v, port 26 %q %s", p[0], p[25].NativeID, p[25].Kind)
	}
	if v, _ := p[0].SpeedMbps.Get(); v != 100 {
		t.Errorf("port 1 speed %d", v)
	}
	if v, _ := p[24].SpeedMbps.Get(); v != 1000 {
		t.Errorf("port 25 speed %d", v)
	}
	if v, ok := p[0].RxBytes.Get(); !ok || v != 5_000_000_000 {
		t.Errorf("port 1 rx bytes %d: the 64-bit counter must win", v)
	}
	if v, ok := p[0].RxPackets.Get(); !ok || v != 13 {
		t.Errorf("port 1 rx packets %d, want unicast + multicast + broadcast", v)
	}
	if v, _ := p[0].TxDropped.Get(); v != 5 {
		t.Errorf("port 1 tx dropped %d", v)
	}
	if p[0].PoE != nil {
		t.Error("a model without PoE must report no PoE data source")
	}
	// link down: no speed, no duplex; admin down is its own fact
	if up, ok := p[1].LinkUp.Get(); !ok || up || p[1].SpeedMbps.Known() || p[1].FullDuplex.Known() {
		t.Errorf("port 2 %+v", p[1])
	}
	if adm, ok := p[2].AdminUp.Get(); !ok || adm {
		t.Errorf("port 3 admin %v %v", adm, ok)
	}
	if fd, ok := p[3].FullDuplex.Get(); !ok || fd {
		t.Errorf("port 4 duplex %v %v", fd, ok)
	}
	if an, ok := p[3].Autoneg.Get(); !ok || an || p[3].NativeVLAN != 20 || p[0].NativeVLAN != 1 {
		t.Errorf("port 4 autoneg %v %v vlan %d", an, ok, p[3].NativeVLAN)
	}
	if p[4].LinkUp.Known() {
		t.Error("port 5 is dormant: neither up nor down")
	}
	if v, ok := p[5].RxBytes.Get(); !ok || v != 1005 {
		t.Errorf("port 6 rx bytes %d: want the 32-bit counter when there is no 64-bit one", v)
	}
	if p[6].RxErrors.Known() || !p[6].TxErrors.Known() {
		t.Error("port 7: a counter the switch does not have must be unavailable, not zero")
	}
	if p[7].RxPackets.Known() {
		t.Error("port 8: a packet total with a part missing must be unavailable")
	}
	if p[8].LinkUp.Known() || p[8].SpeedMbps.Known() {
		t.Error("port 9: missing from the poll must be unavailable, not down")
	}
	if p[9].RxBytes.Known() {
		t.Error("port 10: a counter that does not fit must be unavailable")
	}
	if f.NonReadPDUs() != 0 {
		t.Error("the reader sent something other than a read")
	}
}

func TestPoEIsReportedOnlyWhenItsPortsCanBeMatched(t *testing.T) {
	f := hp1910test.New(t, "JG539A")
	f.AddPoE(true)
	snap, err := f.Reader(t).Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st0, _ := snap.Ports[0].PoE.Status.Get()
	st1, _ := snap.Ports[1].PoE.Status.Get()
	if st0 != "delivering" || st1 != "searching" || snap.Ports[0].PoE.DrawnWatts.Known() {
		t.Errorf("port 1 %q port 2 %q", st0, st1)
	}
	if snap.Ports[24].PoE != nil {
		t.Error("an uplink with no PoE row must have no PoE")
	}
	if w, ok := snap.PoEBudgetW.Get(); !ok || w != 180 {
		t.Errorf("budget %v %v", w, ok)
	}

	// port numbers that are positions, not interface numbers: not guessed at
	f = hp1910test.New(t, "JG539A")
	f.AddPoE(false)
	r := f.Reader(t)
	if snap, err = r.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if snap.Ports[0].PoE != nil || len(r.Partial()) != 1 {
		t.Errorf("PoE %+v, notes %v", snap.Ports[0].PoE, r.Partial())
	}

	// no PoE MIB at all
	r = hp1910test.New(t, "JG539A").Reader(t)
	if snap, err = r.Fetch(context.Background()); err != nil || snap.Ports[0].PoE != nil || snap.PoEBudgetW.Known() || len(r.Partial()) != 1 {
		t.Errorf("%v PoE %+v notes %v", err, snap.Ports[0].PoE, r.Partial())
	}
}

func TestClientTablesAreOptInAndNeverInvented(t *testing.T) {
	ctx := context.Background()
	f := hp1910test.New(t, "JG538A")
	f.AddClients()
	r := f.Reader(t)
	snap, err := r.Fetch(ctx)
	if err != nil || snap.MACsKnown || snap.NeighborsKnown || len(snap.MACs)+len(snap.Neighbors) != 0 {
		t.Fatalf("client tables must stay unread unless asked for: %v %+v", err, snap.MACs)
	}
	r.Clients = true
	if snap, err = r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	want := []model.MACEntry{
		{Port: "Ethernet1/0/1", MAC: "02:00:00:00:00:01", VLAN: 1},
		{Port: "Ethernet1/0/4", MAC: "02:00:00:00:00:02", VLAN: 20, Static: true},
	}
	if !snap.MACsKnown || len(snap.MACs) != 2 || snap.MACs[0] != want[0] || snap.MACs[1] != want[1] {
		t.Errorf("MACs %+v", snap.MACs)
	}
	// one named by the local port table, one found through the bridge port number
	if !snap.NeighborsKnown || len(snap.Neighbors) != 2 || snap.Neighbors[1].Port != "Ethernet1/0/4" {
		t.Fatalf("neighbours %+v", snap.Neighbors)
	}
	n := snap.Neighbors[0]
	if n.Port != "Ethernet1/0/1" || n.ChassisID != "02:00:00:00:00:aa" || n.PortID != "eth0" || n.Name != "neighbour" || len(n.MgmtIPs) != 1 || n.MgmtIPs[0] != "192.0.2.9" {
		t.Errorf("neighbour %+v", n)
	}
	n = snap.Neighbors[1]
	if n.ChassisIDSubtype != "macAddress" || n.PortIDSubtype != "interfaceName" || strings.Join(n.CapsSupported, ",") != "bridge,router" ||
		strings.Join(n.CapsEnabled, ",") != "bridge" || strings.Join(n.MgmtIPs, ",") != "192.0.2.10,2001:db8::5" {
		t.Errorf("full LLDP row %+v", n)
	}
	// the other encoding seen on a real switch; a value that fits neither form is not guessed
	if strings.Join(snap.Neighbors[0].CapsSupported, ",") != "bridge,router" || snap.Neighbors[0].CapsEnabled != nil {
		t.Errorf("capabilities %v / %v", snap.Neighbors[0].CapsSupported, snap.Neighbors[0].CapsEnabled)
	}
	if len(r.Partial()) != 2 {
		t.Errorf("want a note for the skipped address and one for the unmatched neighbour: %v", r.Partial())
	}

	// a switch with neither table: unknown, not empty
	r = hp1910test.New(t, "JG538A").Reader(t)
	r.Clients = true
	if snap, err = r.Fetch(ctx); err != nil || snap.MACsKnown || snap.NeighborsKnown {
		t.Errorf("%v known %v %v", err, snap.MACsKnown, snap.NeighborsKnown)
	}

	// a forwarding database with no VLAN map: not reported with an invented VLAN
	f = hp1910test.New(t, "JG538A")
	f.AddClients()
	f.DeleteTree("1.3.6.1.2.1.17.7.1.4.2")
	r = f.Reader(t)
	r.Clients = true
	if snap, err = r.Fetch(ctx); err != nil || snap.MACsKnown || len(snap.MACs) != 0 {
		t.Errorf("%v %+v", err, snap.MACs)
	}

	// a client table that times out does not fail the poll and is not "empty"
	f = hp1910test.New(t, "JG538A")
	f.AddClients()
	f.SilenceTree("1.0.8802")
	r = f.Reader(t)
	r.Clients = true
	if snap, err = r.Fetch(ctx); err != nil || snap.MACsKnown || snap.NeighborsKnown || len(snap.Ports) != 26 {
		t.Errorf("%v known %v %v", err, snap.MACsKnown, snap.NeighborsKnown)
	}
}

func TestAnUnreadableSwitchIsAnErrorNotASnapshot(t *testing.T) {
	ctx := context.Background()
	f := hp1910test.New(t, "JG538A")
	r := f.Reader(t)
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	f.SilenceTree("1.3.6.1.2.1.2.2.1.14") // one table stops answering
	if snap, err := r.Fetch(ctx); err == nil {
		t.Fatalf("a table that cannot be read must fail the poll, got %d ports", len(snap.Ports))
	}
	f.SilenceTree("")
	f.Silence(true)
	if _, err := r.Fetch(ctx); err == nil {
		t.Fatal("a silent switch must fail the poll")
	}
	f.Silence(false)
	f.DeleteTree("1.3.6.1.2.1.2.2.1.8") // a MIB view that hides the interface table
	if _, err := r.Fetch(ctx); err == nil {
		t.Fatal("no interface status at all must fail the poll, not report every port unknown")
	}
}

// The 1820-8G as it was observed on real hardware: identified from sysDescr
// alone, eight ports, and duplex unavailable (not invented) even with link up.
func TestThe1820AsObserved(t *testing.T) {
	f := hp1910test.New1820(t)
	r := f.Reader(t)
	id, err := r.Identify(context.Background())
	if err != nil || id.SKU != "J9979A" || len(id.Layout) != 8 || id.Layout[0].NativeID != "1" || id.Layout[7].NativeID != "8" {
		t.Fatalf("%v %+v", err, id)
	}
	snap, err := r.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p := snap.Ports
	if up, _ := p[0].LinkUp.Get(); !up || p[0].FullDuplex.Known() || p[0].Autoneg.Known() {
		t.Errorf("port 1: %+v", p[0])
	}
	if v, _ := p[0].SpeedMbps.Get(); v != 1000 || p[4].SpeedMbps.Known() {
		t.Errorf("speeds: %v %v", p[0].SpeedMbps, p[4].SpeedMbps)
	}
	if v, ok := p[0].RxBytes.Get(); !ok || v != 4_000_000_000_001 {
		t.Errorf("rx bytes %d", v)
	}
	if p[0].RxPackets.Known() || p[0].NativeVLAN != 0 {
		t.Error("something the switch did not report is known")
	}
	if f.NonReadPDUs() != 0 {
		t.Fatal("something other than a read reached the switch")
	}
}

// Throughput is computed from two polls of the byte counters, and is
// unavailable where that cannot be done honestly.
func TestThroughputIsComputedBetweenPolls(t *testing.T) {
	f := hp1910test.New1820(t)
	r := f.Reader(t)
	now := time.Unix(1_700_000_000, 0)
	r.Now = func() time.Time { return now }
	snap, err := r.Fetch(context.Background())
	if err != nil || snap.Ports[0].RxBps.Known() {
		t.Fatalf("first poll: %v, rate known %v", err, snap.Ports[0].RxBps.Known())
	}
	now = now.Add(30 * time.Second)
	f.Counter64("1.3.6.1.2.1.31.1.1.1.6.1", 4_000_000_000_001+3000) // port 1: 3000 bytes in 30 s
	f.Counter64("1.3.6.1.2.1.31.1.1.1.6.2", 5)                      // port 2: the counter went backwards
	f.DeleteTree("1.3.6.1.2.1.31.1.1.1.6.3")                        // port 3: the counter is gone
	if snap, err = r.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if v, ok := snap.Ports[0].RxBps.Get(); !ok || v != 100 {
		t.Errorf("port 1 rx rate %v %v, want 100 B/s", v, ok)
	}
	if v, ok := snap.Ports[0].TxBps.Get(); !ok || v != 0 {
		t.Errorf("port 1 tx rate %v %v: an unchanged counter is a real zero", v, ok)
	}
	if snap.Ports[1].RxBps.Known() || snap.Ports[2].RxBps.Known() {
		t.Error("a reset or missing counter must give no rate")
	}
}

// The rate cannot stick at zero: after polls that failed (the switch did not
// answer) and after a counter reset, the next poll in which the counter has
// advanced reports a rate again, measured over the time since the last
// reading that succeeded.
func TestThroughputRecoversAfterFailedPollsAndCounterReset(t *testing.T) {
	const rxPort1 = "1.3.6.1.2.1.31.1.1.1.6.1"
	f := hp1910test.New1820(t)
	r := f.Reader(t)
	now := time.Unix(1_700_000_000, 0)
	r.Now = func() time.Time { return now }
	ctx := context.Background()
	rx := func(want float64, known bool, what string) {
		t.Helper()
		snap, err := r.Fetch(ctx)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if v, ok := snap.Ports[0].RxBps.Get(); ok != known || v != want {
			t.Errorf("%s: rx rate %v (known %v), want %v (known %v)", what, v, ok, want, known)
		}
	}
	const base = 4_000_000_000_001
	rx(0, false, "first poll")

	// an outage: polls fail while the counter keeps running
	f.Silence(true)
	for i := 0; i < 2; i++ {
		now = now.Add(60 * time.Second)
		if _, err := r.Fetch(ctx); err == nil {
			t.Fatal("a poll of a silent switch must fail")
		}
	}
	f.Silence(false)
	now = now.Add(60 * time.Second)
	f.Counter64(rxPort1, base+18_000)
	rx(100, true, "first poll after the outage (18000 bytes in 180 s)")

	now = now.Add(60 * time.Second)
	f.Counter64(rxPort1, base+18_000+6_000)
	rx(100, true, "poll after recovery")

	// the switch restarted: the counter starts again from a small number
	now = now.Add(60 * time.Second)
	f.Counter64(rxPort1, 500)
	rx(0, false, "poll that sees the reset")
	now = now.Add(60 * time.Second)
	f.Counter64(rxPort1, 500+1_200)
	rx(20, true, "poll after the reset")
}

// The shape of a real V1910-24G, as its owner's walk showed it: the
// reader finds the model and the 28 ports in order, takes the switch's default
// port description for no label, gives a port without link no speed or
// duplex, reads the VLAN map despite its time marks, and places a neighbour by
// bridge port when the local port table names the port by a MAC address.
func TestReadsTheShapeOfARealV1910(t *testing.T) {
	f := hp1910test.NewV1910(t)
	r := f.Reader(t)
	r.Clients = true
	ctx := context.Background()
	id, err := r.Identify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if id.SKU != "JE006A" || id.PoE == nil || *id.PoE || len(id.Layout) != 28 {
		t.Fatalf("identity: sku %q poe %v, %d ports", id.SKU, id.PoE, len(id.Layout))
	}
	snap, err := r.Fetch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if notes := r.Partial(); len(notes) != 0 {
		t.Errorf("partial: %v", notes)
	}
	for i, p := range snap.Ports {
		want, kind := fmt.Sprintf("GigabitEthernet1/0/%d", i+1), model.KindAccess
		if i >= 24 {
			kind = model.KindUplink
		}
		if p.NativeID != want || p.Kind != kind {
			t.Errorf("port %d is %s (%s), want %s (%s)", i+1, p.NativeID, p.Kind, want, kind)
		}
		if p.Description != "" {
			t.Errorf("%s: the default description %q was taken for a label", p.NativeID, p.Description)
		}
		if p.PoE != nil {
			t.Errorf("%s: PoE on a model without it", p.NativeID)
		}
	}
	down, up, slow := snap.Ports[0], snap.Ports[19], snap.Ports[21]
	if l, ok := down.LinkUp.Get(); !ok || l || down.SpeedMbps.Known() || down.FullDuplex.Known() {
		t.Errorf("a port without link: link %v, speed %v, duplex %v", down.LinkUp, down.SpeedMbps, down.FullDuplex)
	}
	if v, _ := up.SpeedMbps.Get(); v != 1000 {
		t.Errorf("port 20 speed %v", up.SpeedMbps)
	}
	if d, ok := up.FullDuplex.Get(); !ok || !d {
		t.Errorf("port 20 duplex %v", up.FullDuplex)
	}
	if v, _ := slow.SpeedMbps.Get(); v != 100 {
		t.Errorf("port 22 speed %v", slow.SpeedMbps)
	}
	if v, _ := up.RxBytes.Get(); v != 5_000_000_020 {
		t.Errorf("port 20 rx %v: the 64-bit counter was not used", up.RxBytes)
	}
	if snap.Ports[13].NativeVLAN != 10 || snap.Ports[0].NativeVLAN != 1 {
		t.Errorf("VLANs: port 14 %d, port 1 %d", snap.Ports[13].NativeVLAN, snap.Ports[0].NativeVLAN)
	}
	if !snap.MACsKnown || len(snap.MACs) != 3 {
		t.Fatalf("MAC table known %v: %+v", snap.MACsKnown, snap.MACs)
	}
	if m := snap.MACs[2]; m.Port != "GigabitEthernet1/0/24" || m.VLAN != 20 || m.MAC != "02:00:00:00:00:03" {
		t.Errorf("the VLAN 20 address: %+v", m)
	}
	if !snap.NeighborsKnown || len(snap.Neighbors) != 3 {
		t.Fatalf("neighbours known %v: %+v", snap.NeighborsKnown, snap.Neighbors)
	}
	// port 20: a chassis id that is a network address is reported as the address
	n := snap.Neighbors[0]
	if n.Port != "GigabitEthernet1/0/20" || n.ChassisIDSubtype != "networkAddress" || n.ChassisID != "192.0.2.9" || n.PortID != "port-a" || n.Name != "neighbour-1" {
		t.Errorf("the neighbour on port 20: %+v", n)
	}
	if len(n.MgmtIPs) != 1 || n.MgmtIPs[0] != "192.0.2.9" || strings.Join(n.CapsEnabled, ",") != "bridge,telephone" {
		t.Errorf("its address and capabilities: %v %v", n.MgmtIPs, n.CapsEnabled)
	}
	// port 24: two neighbours on one port, placed by bridge port number
	m, l := snap.Neighbors[1], snap.Neighbors[2]
	if m.ChassisIDSubtype != "macAddress" {
		m, l = l, m
	}
	if m.Port != "GigabitEthernet1/0/24" || m.ChassisID != "02:00:00:00:00:41" || m.PortID != "02:00:00:00:00:42" || len(m.CapsEnabled) != 0 {
		t.Errorf("the MAC-named neighbour on port 24: %+v", m)
	}
	if l.Port != "GigabitEthernet1/0/24" || l.ChassisIDSubtype != "local" || l.ChassisID != "local-id" || l.PortID != "02:00:00:00:00:43" {
		t.Errorf("the locally named neighbour on port 24: %+v", l)
	}
	if f.NonReadPDUs() != 0 {
		t.Fatal("something other than a read reached the switch")
	}
}

// A walk somebody took of a real switch can be replayed through the reader:
// set HP1910_WALK_DIR to a directory of snmpwalk -On files (one or more
// objects per file). Skipped otherwise; no such walk is in the repository.
func TestReplayOfAWalk(t *testing.T) {
	dir := os.Getenv("HP1910_WALK_DIR")
	if dir == "" {
		t.Skip("HP1910_WALK_DIR is not set")
	}
	a := snmptest.New(t, hp1910test.Community)
	files, _ := filepath.Glob(filepath.Join(dir, "*.txt"))
	for _, name := range files {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.LoadWalk(string(b)); err != nil {
			t.Fatalf("%s: %v", filepath.Base(name), err)
		}
	}
	c, err := snmpv2c.Dial(snmpv2c.Options{Address: a.Addr(), Community: hp1910test.Community, Timeout: time.Second, Retries: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r := &hp1910.Reader{C: c, Clients: true}
	id, err := r.Identify(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	snap, err := r.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	up, labelled := 0, 0
	for _, p := range snap.Ports {
		if l, _ := p.LinkUp.Get(); l {
			up++
		}
		if p.Description != "" {
			labelled++
		}
	}
	for _, n := range snap.Neighbors {
		t.Logf("neighbour on %s: chassis %s %q, port %s %q, name %q, addresses %v, capabilities %v / %v", n.Port, n.ChassisIDSubtype, n.ChassisID, n.PortIDSubtype, n.PortID, n.Name, n.MgmtIPs, n.CapsSupported, n.CapsEnabled)
	}
	t.Logf("%s, %d ports (%d with link, %d labelled); MAC table known %v, %d addresses; neighbours known %v, %d; notes %v",
		id.SKU, len(snap.Ports), up, labelled, snap.MACsKnown, len(snap.MACs), snap.NeighborsKnown, len(snap.Neighbors), r.Partial())
	if a.NonReadPDUs() != 0 {
		t.Fatal("something other than a read was sent")
	}
}
