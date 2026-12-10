package aoss

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c"
	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c/snmptest"
)

func health(t *testing.T, a *snmptest.Agent) *Health {
	t.Helper()
	c, err := snmpv2c.Dial(snmpv2c.Options{Address: a.Addr(), Community: "synthetic-ro", Timeout: time.Second, Retries: -1})
	if err != nil {
		t.Fatal(err)
	}
	h := &Health{C: c}
	t.Cleanup(h.Close)
	return h
}

func TestSNMPFillsUptimeCPUMemoryAndPoEBudget(t *testing.T) {
	a := snmptest.New(t, "synthetic-ro")
	a.Ticks("1.3.6.1.2.1.1.3.0", 123456)
	a.Int("1.3.6.1.4.1.11.2.14.11.5.1.9.6.1.0", 7)
	a.Int("1.3.6.1.4.1.11.2.14.11.5.1.1.2.1.1.1.5.1", 1000)
	a.Int("1.3.6.1.4.1.11.2.14.11.5.1.1.2.1.1.1.6.1", 250)
	a.Gauge("1.3.6.1.2.1.105.1.3.1.1.2.1", 195)
	var snap model.SwitchSnapshot
	if notes := health(t, a).Apply(t.Context(), &snap); len(notes) != 0 {
		t.Fatalf("notes: %v", notes)
	}
	if v, _ := snap.UptimeSec.Get(); v != 1234 {
		t.Errorf("uptime %d", v)
	}
	if v, _ := snap.CPUPct.Get(); v != 7 {
		t.Errorf("cpu %v", v)
	}
	if v, _ := snap.MemPct.Get(); v != 75 {
		t.Errorf("memory %v", v)
	}
	if v, _ := snap.PoEBudgetW.Get(); v != 195 {
		t.Errorf("PoE budget %v", v)
	}
	if a.NonReadPDUs() != 0 {
		t.Error("something other than a read was sent")
	}
}

// What the agent does not implement stays unknown; nothing is invented.
func TestSNMPObjectsThatDoNotAnswerStayUnknown(t *testing.T) {
	a := snmptest.New(t, "synthetic-ro")
	a.Ticks("1.3.6.1.2.1.1.3.0", 500)
	var snap model.SwitchSnapshot
	notes := health(t, a).Apply(t.Context(), &snap)
	if !snap.UptimeSec.Known() || snap.CPUPct.Known() || snap.MemPct.Known() || snap.PoEBudgetW.Known() {
		t.Fatalf("%+v", snap)
	}
	if j := strings.Join(notes, "\n"); !strings.Contains(j, "CPU") || !strings.Contains(j, "memory") || strings.Contains(j, "PoE") {
		t.Errorf("notes: %q", j)
	}
}

func TestSNMPSilentAgentIsOneNoteAndNoValues(t *testing.T) {
	a := snmptest.New(t, "synthetic-ro")
	a.Silence(true)
	var snap model.SwitchSnapshot
	notes := health(t, a).Apply(t.Context(), &snap)
	if len(notes) != 1 || strings.Contains(notes[0], "synthetic-ro") || snap.UptimeSec.Known() {
		t.Fatalf("%v %+v", notes, snap)
	}
	var none *Health
	if n := none.Apply(t.Context(), &snap); n != nil {
		t.Fatalf("off must read nothing: %v", n)
	}
}

// The CPU figure is read before the poll's own REST requests, so it is not
// the load of the poll that reads it; and the finer PoE draw is preferred.
func TestSNMPIsReadBeforeThePollsRESTRequests(t *testing.T) {
	const cpu = "1.3.6.1.4.1.11.2.14.11.5.1.9.6.1.0"
	a := snmptest.New(t, "synthetic-ro")
	a.Int(cpu, 7)
	f := newFake(t)
	r := f.reader(t)
	defer r.Close(t.Context())
	r.SNMP = health(t, a)
	if _, err := r.Identify(t.Context()); err != nil {
		t.Fatal(err)
	}
	inner := f.srv.Config.Handler
	f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		a.Int(cpu, 99) // what the object would say once the poll's work has begun
		inner.ServeHTTP(w, req)
	})
	f.set(t, "ports/1/poe/stats", func(m map[string]any) { m["actual_power_drawn_in_watts"] = 6.7; m["power_class"] = 4 })
	snap, err := r.Fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := snap.Ports[0].PoE.DrawnWatts.Get(); w != 6.7 {
		t.Errorf("drawn watts %v, want the finer figure 6.7", w)
	}
	if c, ok := snap.Ports[0].PoE.Class.Get(); !ok || c != 4 {
		t.Errorf("PoE class %v %v, want 4", c, ok)
	}
	if v, ok := snap.CPUPct.Get(); !ok || v != 7 {
		t.Fatalf("CPU %v %v, want the value from before the REST requests", v, ok)
	}
}

// On the one chassis read, the CPU object did not match the console: a
// chassis reports no CPU, and keeps the other SNMP values.
func TestAChassisReportsNoCPU(t *testing.T) {
	a := snmptest.New(t, "synthetic-ro")
	a.Ticks("1.3.6.1.2.1.1.3.0", 500)
	a.Int("1.3.6.1.4.1.11.2.14.11.5.1.9.6.1.0", 30)
	f := newFake(t)
	chassis(t, f)
	r := f.reader(t)
	defer r.Close(t.Context())
	r.SNMP = health(t, a)
	snap, err := r.Fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if snap.CPUPct.Known() || !snap.UptimeSec.Known() {
		t.Fatalf("CPU known=%v uptime known=%v", snap.CPUPct.Known(), snap.UptimeSec.Known())
	}
}

// Seen on a lab 5406R: a line card without PoE showed the chassis's PoE budget.
func TestNoPoEBudgetOnPortsWithoutPoE(t *testing.T) {
	a := snmptest.New(t, "synthetic-ro")
	a.Ticks("1.3.6.1.2.1.1.3.0", 500)
	a.Gauge("1.3.6.1.2.1.105.1.3.1.1.2.1", 873)
	f := newFake(t)
	f.set(t, "system/status/switch", func(m map[string]any) { m["is_poe_supported"] = false })
	r := f.reader(t)
	defer r.Close(t.Context())
	r.SNMP = health(t, a)
	snap, err := r.Fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if snap.PoEBudgetW.Known() || !snap.UptimeSec.Known() {
		t.Fatalf("budget known=%v uptime known=%v", snap.PoEBudgetW.Known(), snap.UptimeSec.Known())
	}
}
