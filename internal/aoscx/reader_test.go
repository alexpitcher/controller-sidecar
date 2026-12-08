package aoscx

import (
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
)

// The AOS-CX reader must pass the same suite every connector passes, against the
// existing fake AOS-CX switch.
func TestReaderPassesTheConnectorSuite(t *testing.T) {
	conformance.RunSwitch(t, func(t *testing.T) connector.SwitchReader {
		f := newSwitch(t)
		return NewReader(f.session(t))
	})
}

func TestReaderIdentifyReportsLayoutAndSKU(t *testing.T) {
	f := newSwitch(t)
	r := NewReader(f.session(t))
	defer r.Close(t.Context())
	id, err := r.Identify(t.Context())
	if err != nil || len(id.Layout) == 0 {
		t.Fatalf("%v %+v", err, id)
	}
	if err := conformance.CheckIdentity(id); err != nil {
		t.Fatal(err)
	}
}
