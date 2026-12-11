package central

import (
	"context"
	"net/http"
	"net/url"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// probe is one documented read, for ProbeShapes.
type probe struct {
	name, path string
	q          url.Values
}

func (c *Client) probeAll(ctx context.Context, ps []probe) []connector.RawReply {
	out := make([]connector.RawReply, 0, len(ps))
	for _, p := range ps {
		body, err := c.do(ctx, p.name, http.MethodGet, p.path, p.q, nil)
		out = append(out, connector.RawReply{Name: p.name, JSON: body, Err: err})
	}
	return out
}

// ProbeShapes repeats the reader's documented reads once, with small pages,
// and returns the raw replies (connector.ShapeProber). Read-only.
func (r *APReader) ProbeShapes(ctx context.Context) []connector.RawReply {
	if err := r.ready(ctx); err != nil {
		return []connector.RawReply{{Name: "access point", Err: err}}
	}
	if r.Client.api == APINew {
		base := "/network-monitoring/v1/aps/" + r.Serial
		return r.Client.probeAll(ctx, []probe{
			{"AP details (GET /network-monitoring/v1/aps/{serial})", base, nil},
			{"AP radios (GET .../aps/{serial}/radios)", base + "/radios", url.Values{"limit": {"10"}}},
			{"BSSID list (GET /network-monitoring/v1/bssids, filter serialNumber)", "/network-monitoring/v1/bssids", url.Values{"limit": {"5"}, "filter": {"serialNumber eq '" + r.Serial + "'"}}},
			{"client list (GET /network-monitoring/v1/clients, serial-number, wireless)", "/network-monitoring/v1/clients", url.Values{"limit": {"5"}, "serial-number": {r.Serial}, "filter": {"clientConnectionType eq 'Wireless'"}}},
			{"device inventory (GET /network-monitoring/v1/device-inventory, filter serialNumber)", "/network-monitoring/v1/device-inventory", url.Values{"limit": {"5"}, "filter": {"serialNumber eq '" + r.Serial + "'"}}},
		})
	}
	return r.Client.probeAll(ctx, []probe{
		{"AP details (GET /monitoring/v1/aps/{serial})", "/monitoring/v1/aps/" + r.Serial, nil},
		{"BSSID list (GET /monitoring/v2/bssids?serial=)", "/monitoring/v2/bssids", url.Values{"serial": {r.Serial}}},
		{"client list (GET /monitoring/v1/clients/wireless?serial=)", "/monitoring/v1/clients/wireless", url.Values{"serial": {r.Serial}, "limit": {"5"}}},
	})
}

// ProbeShapes: see APReader.ProbeShapes.
func (r *SwitchReader) ProbeShapes(ctx context.Context) []connector.RawReply {
	if err := r.ready(ctx); err != nil {
		return []connector.RawReply{{Name: "switch", Err: err}}
	}
	if r.Client.api == APINew {
		base := "/network-monitoring/v1/switches/" + r.Serial
		return r.Client.probeAll(ctx, []probe{
			{"switch details (GET /network-monitoring/v1/switches/{serial})", base, nil},
			{"switch interfaces (GET .../switches/{serial}/interfaces)", base + "/interfaces", url.Values{"limit": {"60"}}},
			{"switch PoE (GET .../switches/{serial}/interface-poe)", base + "/interface-poe", nil},
		})
	}
	// both families' paths: the one that is not this switch's answers with an error, which is itself the finding
	return r.Client.probeAll(ctx, []probe{
		{"switch details (GET /monitoring/v1/switches/{serial})", "/monitoring/v1/switches/" + r.Serial, nil},
		{"CX ports (GET /monitoring/v1/cx_switches/{serial}/ports)", "/monitoring/v1/cx_switches/" + r.Serial + "/ports", nil},
		{"ArubaOS-Switch ports (GET /monitoring/v1/switches/{serial}/ports)", "/monitoring/v1/switches/" + r.Serial + "/ports", nil},
		{"CX PoE (GET /monitoring/v1/cx_switches/{serial}/poe_details)", "/monitoring/v1/cx_switches/" + r.Serial + "/poe_details", nil},
		{"CX LLDP neighbours (GET /monitoring/v1/cx_switches/{serial}/neighbors)", "/monitoring/v1/cx_switches/" + r.Serial + "/neighbors", nil},
	})
}

var (
	_ connector.ShapeProber = (*APReader)(nil)
	_ connector.ShapeProber = (*SwitchReader)(nil)
)
