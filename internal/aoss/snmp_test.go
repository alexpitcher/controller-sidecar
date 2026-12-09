package aoss

import (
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
