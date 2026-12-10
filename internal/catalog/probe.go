package catalog

import (
	"context"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// SwitchProber is what the persona choice asks of a live, read-only switch
// session. The catalog names no vendor; a connector's session satisfies it.
type SwitchProber interface {
	// ProbePoE reports whether the switch powers devices on any port of layout.
	ProbePoE(ctx context.Context, layout []model.PortSpec) (bool, error)
	// FetchPartNumber returns the chassis part number (SKU).
	FetchPartNumber(ctx context.Context) (string, error)
}

// ProbeFingerprint reads what the persona choice needs from a live switch session:
// port counts from the layout, whether it powers devices, and its chassis part
// number. Anything that cannot be read is left unknown, never guessed.
func ProbeFingerprint(ctx context.Context, s SwitchProber, layout []model.PortSpec) Fingerprint {
	fp := FingerprintOf(layout)
	if p, err := s.ProbePoE(ctx, layout); err == nil {
		fp.PoE = &p
	}
	if sku, err := s.FetchPartNumber(ctx); err == nil {
		fp.SKU = sku
	}
	return fp
}
