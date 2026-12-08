// Package connector is the contract between a vendor (a real switch or access
// point, reached by whatever API it offers) and the rest of the sidecar.
//
// A connector only READS, and only returns the vendor-neutral types in
// internal/model. Everything vendor specific stays behind it. The rule of
// internal/model carries over: a connector never fabricates a value; anything
// it cannot read is left unavailable and the render layer decides what to show.
//
// Writes are a separate, capability-based contract (docs/23). The conformance
// suite in internal/connector/conformance is what every connector must pass.
package connector

import (
	"context"
	"errors"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// Identity is what the persona catalogue needs to choose a UniFi persona for a
// real switch. Fields the vendor cannot give are left zero/nil: never guessed.
type Identity struct {
	// Layout is the physical front-panel ports in order, as the device reports them.
	Layout []model.PortSpec
	// PoE says whether the switch can power devices; nil = not known.
	PoE *bool
	// SKU is the chassis part number ("" = not read).
	SKU string
}

// SwitchReader is one real switch, read-only.
type SwitchReader interface {
	// Vendor names the connector ("aoscx", "mist-switch", ...), for logs and the support matrix.
	Vendor() string
	// Identify reads what the persona catalogue needs. It may be called once and cached.
	Identify(ctx context.Context) (Identity, error)
	// Fetch returns one observation. A failure returns an error and no snapshot;
	// the caller keeps its previous snapshot and lets it age.
	Fetch(ctx context.Context) (model.SwitchSnapshot, error)
	// Close releases the vendor session. It must be safe to call twice.
	Close(ctx context.Context) error
}

// APIdentity is what the persona catalogue needs to choose a UniFi persona for
// a real access point. Fields the vendor cannot give are left zero: never guessed.
type APIdentity struct {
	// Model is the vendor's own model string ("AP47"); required.
	Model string
	// Bands are the radio bands the AP reports ("2.4", "5", "6"); may be empty
	// if the vendor does not say.
	Bands []string
}

// APReader is one real access point, read-only.
type APReader interface {
	Vendor() string
	Identify(ctx context.Context) (APIdentity, error)
	// Fetch returns one observation; on failure an error and no snapshot.
	Fetch(ctx context.Context) (model.APSnapshot, error)
	Close(ctx context.Context) error
}

// ErrUnsupported is returned by a writer for a setting its hardware or API
// cannot do.
var ErrUnsupported = errors.New("connector: setting not supported by this connector")
