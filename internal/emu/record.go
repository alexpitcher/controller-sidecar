package emu

// controller-sidecar addition: evidence capture hook.

import "fmt"

// Exchange kinds passed to a Recorder. They equal the capture package's
// direction names (a test pins that).
const (
	RecInform = "device->controller"
	RecReply  = "controller->device"
	RecEvent  = "event"
)

// Recorder receives every exchange of an emulated device. Implementations MUST
// sanitize before storing: payloads contain the adoption key and identifiers.
type Recorder interface {
	Record(mac, kind string, body []byte)
}

// WithRecorder attaches a recorder to every added device.
func WithRecorder(r Recorder) Option { return func(e *Emu) { e.rec = r } }

func (d *device) recordEvent(text string) {
	if d.rec != nil {
		d.rec.Record(d.spec.MAC, RecEvent, []byte(text))
	}
}

var _ = fmt.Sprint
