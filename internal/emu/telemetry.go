package emu

// controller-sidecar addition: attach live telemetry providers to devices.

import (
	"fmt"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

// TelemetryProvider supplies the observation overlaid on a device's informs.
// It is called once per inform, outside the device lock, and must be fast and
// non-blocking (serve a cached snapshot; never do vendor I/O here).
type TelemetryProvider interface {
	Telemetry(now time.Time) inform.Telemetry
}

// ScanRequester is implemented by a provider that can answer the controller's
// "quick-scan" / "spectrum-scan" commands (the Airtime Scan button).
type ScanRequester interface {
	RequestScan()
}

// SetTelemetry attaches p to the device with the given MAC. Must be called
// before Start. A nil p detaches.
func (e *Emu) SetTelemetry(mac string, p TelemetryProvider) error {
	norm, err := normalizeMAC(mac)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.started {
		return fmt.Errorf("emu: cannot SetTelemetry after Start")
	}
	d, ok := e.devices[norm]
	if !ok {
		return fmt.Errorf("emu: unknown device %q", mac)
	}
	d.telemetry = p
	return nil
}
