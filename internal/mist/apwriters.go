package mist

import (
	"context"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// Actions is the Mist implementation of connector.APActions for one AP.
type Actions struct {
	C        *Client
	DeviceID string
}

func (a Actions) Locate(ctx context.Context, on bool) error {
	return a.C.LocateAP(ctx, a.DeviceID, on)
}

func (a Actions) DisconnectClients(ctx context.Context, macs []string) error {
	return a.C.DisconnectClients(ctx, macs)
}

func (a Actions) SyncBlockedClients(ctx context.Context, macs []string) (bool, int, error) {
	return a.C.SyncBlockedClients(ctx, a.DeviceID, macs)
}

func (a Actions) BlockedClients(ctx context.Context) ([]string, error) {
	return a.C.BlockedClients(ctx, a.DeviceID)
}

var _ connector.APActions = Actions{}
