package hp1910_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/hp1910/hp1910test"
)

// The owner of a real 1910-24G reported its 28 ports as ifType 117
// (gigabitEthernet) and none as type 6: a third party's report, not observed
// by this project. They are ports, and the reader must find them.
func TestPortsTypedGigabitEthernetAreFound(t *testing.T) {
	f := hp1910test.New(t, "JE006A")
	for x := 11; x < 11+28; x++ {
		f.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.3.%d", x), 117)
	}
	r := f.Reader(t)
	id, err := r.Identify(context.Background())
	if err != nil || len(id.Layout) != 28 || id.SKU != "JE006A" {
		t.Fatalf("%v, %d ports", err, len(id.Layout))
	}
	// a model without PoE whose agent has no PoE MIB: no PoE, no error, no note
	snap, err := r.Fetch(context.Background())
	if err != nil || snap.Ports[0].PoE != nil || snap.PoEBudgetW.Known() || len(r.Partial()) != 0 {
		t.Fatalf("%v, PoE %v, notes %v", err, snap.Ports[0].PoE, r.Partial())
	}
}
