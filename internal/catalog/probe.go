package catalog

import (
	"context"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// ProbeFingerprint reads what the persona choice needs from a live switch session:
// port counts from the layout, whether it powers devices, and its chassis part
// number. Anything that cannot be read is left unknown, never guessed.
func ProbeFingerprint(ctx context.Context, s *aoscx.Session, layout []model.PortSpec) Fingerprint {
	fp := FingerprintOf(layout)
	if p, err := s.ProbePoE(ctx, layout); err == nil {
		fp.PoE = &p
	}
	if sku, err := s.FetchPartNumber(ctx); err == nil {
		fp.SKU = sku
	}
	return fp
}
