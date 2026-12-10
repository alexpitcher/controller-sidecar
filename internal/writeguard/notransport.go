package writeguard

import (
	"context"
	"encoding/json"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// noTransport stands in for a switch transport the Writer was not given. The
// guard depends on the connector write interfaces only; whoever builds a
// Writer supplies them. A missing one fails closed (ErrNoTransport): the first
// read errors, so nothing is written.
type noTransport struct{}

func (noTransport) Vendor() string { return "" }

func (noTransport) ReadPortSetting(context.Context, string, connector.PortSetting) (string, error) {
	return "", ErrNoTransport
}
func (noTransport) WritePortSetting(context.Context, string, connector.PortSetting, string) error {
	return ErrNoTransport
}

func (noTransport) ReadLink(context.Context, string) (connector.LinkState, error) {
	return connector.LinkState{}, ErrNoTransport
}
func (noTransport) WriteLink(context.Context, string, connector.LinkSetting) error {
	return ErrNoTransport
}
func (noTransport) LinkMatches(connector.LinkState, connector.LinkSetting) bool { return false }
func (noTransport) RestoreLink(context.Context, string, json.RawMessage) error  { return ErrNoTransport }
func (noTransport) LinkEquivalent(json.RawMessage, json.RawMessage) bool        { return false }
func (noTransport) ReadVLAN(context.Context, int) (string, bool, error) {
	return "", false, ErrNoTransport
}
func (noTransport) CreateVLAN(context.Context, int, string) error             { return ErrNoTransport }
func (noTransport) DeleteVLAN(context.Context, int) error                     { return ErrNoTransport }
func (noTransport) VLANUsers(context.Context, int) ([]string, error)          { return nil, ErrNoTransport }
func (noTransport) PlanPortVLAN(connector.PortVLANState, string, int) bool    { return false }
func (noTransport) PortVLANApplied(connector.PortVLANState, string, int) bool { return false }
func (noTransport) PortVLANRestored(connector.PortVLANState, map[string]json.RawMessage) bool {
	return false
}
func (noTransport) ReadPortVLAN(context.Context, string) (connector.PortVLANState, error) {
	return connector.PortVLANState{}, ErrNoTransport
}
func (noTransport) ApplyPortVLAN(context.Context, string, connector.PortVLANState, string, int) error {
	return ErrNoTransport
}
func (noTransport) RestorePortVLAN(context.Context, string, map[string]json.RawMessage) error {
	return ErrNoTransport
}
