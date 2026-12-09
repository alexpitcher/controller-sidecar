package aoss

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// VendorName is the connector's name in logs, config (sources.devices type)
// and the support matrix.
const VendorName = "aos-s"

const maxMACRows = 20000

var (
	// ErrNoPorts: system/status/switch listed no front-panel port, so there is
	// nothing to choose a persona from. Nothing is guessed instead.
	ErrNoPorts = errors.New("aoss: the switch reported no physical ports (system/status/switch has no data_ports)")
	// ErrStacked: a stack reports its ports per member, which is not read here.
	ErrStacked = errors.New("aoss: the switch reports itself as stacked; only a standalone switch is supported")
	// ErrPortNaming: the port names of system/status/switch do not match the
	// ids of the ports resource for at least half of the layout.
	ErrPortNaming = errors.New("aoss: port names of system/status/switch do not match the ids of the ports resource")
)

// Reader is the ArubaOS-Switch implementation of connector.SwitchReader.
type Reader struct {
	S *Session
	// Clients adds the MAC table and LLDP neighbours to each snapshot.
	Clients bool
	// Source labels snapshots ("aos-s-live" when empty).
	Source string
	// Now is the clock (time.Now when nil); tests set it.
	Now func() time.Time

	mu      sync.Mutex
	layout  []model.PortSpec
	lastLog string
}

// NewReader wraps a Session.
func NewReader(s *Session) *Reader { return &Reader{S: s} }

var _ connector.SwitchReader = (*Reader)(nil)

func (r *Reader) Vendor() string { return VendorName }

func (r *Reader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// copperSubType is the only sub_type form that is parsed: copper rates in
// Mbit/s separated by slashes ("10/100TX", "100/1000T").
var copperSubType = regexp.MustCompile(`^([0-9]+(?:/[0-9]+)*)TX?$`)

// layoutOf builds the port layout from system/status/switch, in the order the
// switch lists its ports. A port typed PT_RJ45, or with no type, is an access
// port; any other type (PT_GBIC in the recording) is a cage, hence uplink
// class. Ports the switch marks internal are not front-panel ports.
func layoutOf(st switchStatus) ([]model.PortSpec, map[string]dataPort) {
	var layout []model.PortSpec
	byName := map[string]dataPort{}
	for _, b := range st.Blades {
		for _, dp := range b.DataPorts {
			if dp.PortName == "" || dp.IsInternal {
				continue
			}
			if _, dup := byName[dp.PortName]; dup {
				continue
			}
			spec := model.PortSpec{NativeID: dp.PortName, Kind: model.KindAccess}
			if dp.Type != "" && dp.Type != "PT_RJ45" {
				spec.Kind = model.KindUplink
			}
			if m := copperSubType.FindStringSubmatch(dp.SubType); m != nil {
				for _, f := range strings.Split(m[1], "/") {
					if v, err := strconv.ParseInt(f, 10, 64); err == nil && v > 0 {
						spec.SpeedsMbps = append(spec.SpeedsMbps, v)
					}
				}
				sort.Slice(spec.SpeedsMbps, func(i, j int) bool { return spec.SpeedsMbps[i] < spec.SpeedsMbps[j] })
				if n := len(spec.SpeedsMbps); n > 0 {
					spec.CapableMbps = spec.SpeedsMbps[n-1]
				}
			}
			byName[dp.PortName] = dp
			layout = append(layout, spec)
		}
	}
	return layout, byName
}

func (r *Reader) switchStatus(ctx context.Context) (switchStatus, error) {
	var st switchStatus
	if err := r.S.getJSON(ctx, "system/status/switch", &st); err != nil {
		return st, err
	}
	if st.SwitchType == "ST_STACKED" {
		return st, ErrStacked
	}
	return st, nil
}

// Identify reads the port layout, PoE capability and part number from
// system/status/switch.
func (r *Reader) Identify(ctx context.Context) (connector.Identity, error) {
	st, err := r.switchStatus(ctx)
	if err != nil {
		return connector.Identity{}, err
	}
	layout, _ := layoutOf(st)
	if len(layout) == 0 {
		return connector.Identity{}, ErrNoPorts
	}
	r.mu.Lock()
	r.layout = layout
	r.mu.Unlock()
	return connector.Identity{Layout: append([]model.PortSpec(nil), layout...), PoE: st.IsPoESupported, SKU: strings.TrimSpace(st.ProductNumber)}, nil
}

// Fetch reads one observation. The switch status, the ports and their
// statistics must all answer; the host name, per-port PoE power and the client
// tables are best effort and stay unavailable when they do not.
func (r *Reader) Fetch(ctx context.Context) (model.SwitchSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.SwitchSnapshot{}, err
	}
	r.mu.Lock()
	layout := r.layout
	r.mu.Unlock()
	if layout == nil {
		id, err := r.Identify(ctx)
		if err != nil {
			return model.SwitchSnapshot{}, err
		}
		layout = id.Layout
	}
	st, err := r.switchStatus(ctx)
	if err != nil {
		return model.SwitchSnapshot{}, err
	}
	_, hw := layoutOf(st)
	var pr portsReply
	if err := r.S.getJSON(ctx, "ports", &pr); err != nil {
		return model.SwitchSnapshot{}, err
	}
	var sr statsReply
	if err := r.S.getJSON(ctx, "port-statistics", &sr); err != nil {
		return model.SwitchSnapshot{}, err
	}
	ports := map[string]portElement{}
	for _, p := range pr.Ports {
		ports[p.ID] = p
	}
	stats := map[string]portStats{}
	for _, s := range sr.Stats {
		stats[s.ID] = s
	}

	src := r.Source
	if src == "" {
		src = VendorName + "-live"
	}
	snap := model.SwitchSnapshot{Source: src, Provenance: "live ArubaOS-Switch REST API", ObservedAt: r.now(), Health: model.SourceOK}
	poeCapable := st.IsPoESupported != nil && *st.IsPoESupported
	var unmatched, notes []string
	for _, spec := range layout {
		port := model.Port{NativeID: spec.NativeID, Kind: spec.Kind}
		pe, found := ports[spec.NativeID]
		if !found {
			unmatched = append(unmatched, spec.NativeID)
			snap.Ports = append(snap.Ports, port)
			continue
		}
		port.Description = pe.Name
		port.LAG = pe.TrunkGroup
		if pe.Enabled != nil {
			port.AdminUp = model.Some(*pe.Enabled)
		}
		if pe.Up != nil {
			port.LinkUp = model.Some(*pe.Up)
		}
		if pe.ConfigMode == "PCM_AUTO" {
			port.Autoneg = model.Some(true)
		}
		up := pe.Up != nil && *pe.Up
		dp := hw[spec.NativeID]
		if up {
			switch {
			case strings.HasSuffix(dp.OperMode, "_FDX"):
				port.FullDuplex = model.Some(true)
			case strings.HasSuffix(dp.OperMode, "_HDX"):
				port.FullDuplex = model.Some(false)
			}
		}
		if s, ok := stats[spec.NativeID]; ok {
			if up && s.SpeedMbps != nil && *s.SpeedMbps > 0 {
				port.SpeedMbps = model.Some(*s.SpeedMbps)
			}
			port.RxBytes, port.TxBytes = opt(s.BytesRx), opt(s.BytesTx)
			port.RxPackets, port.TxPackets = opt(s.PacketsRx), opt(s.PacketsTx)
			port.RxErrors, port.TxErrors = opt(s.ErrorRx), opt(s.ErrorTx)
			port.TxDropped = opt(s.DropTx)
			// the switch reports bits per second, the model carries bytes per second
			if s.BpsRx != nil {
				port.RxBps = model.Some(*s.BpsRx / 8)
			}
			if s.BpsTx != nil {
				port.TxBps = model.Some(*s.BpsTx / 8)
			}
		}
		if poeCapable && dp.PoEStatus != "" {
			status := strings.ToLower(strings.TrimPrefix(dp.PoEStatus, "POES_"))
			poe := &model.PoE{Status: model.Some(model.PoEStatus(status))}
			// power is read only where the port may be delivering it
			if status != "searching" && status != "disabled" {
				var ps poeStats
				if err := r.S.getJSON(ctx, "ports/"+url.PathEscape(spec.NativeID)+"/poe/stats", &ps); err != nil {
					if ctx.Err() != nil {
						return model.SwitchSnapshot{}, ctx.Err()
					}
					notes = append(notes, fmt.Sprintf("port %s PoE power not read: %v", spec.NativeID, err))
				} else {
					poe.DrawnWatts, poe.Volts = optF(ps.ActualWatts), optF(ps.Volts)
				}
			}
			port.PoE = poe
		}
		snap.Ports = append(snap.Ports, port)
	}
	if len(unmatched)*2 >= len(layout) {
		ids := make([]string, 0, len(pr.Ports))
		for _, p := range pr.Ports {
			ids = append(ids, p.ID)
		}
		if len(ids) > 6 {
			ids = ids[:6]
		}
		return model.SwitchSnapshot{}, fmt.Errorf("%w: %d of %d ports have no record (the ports resource has %d, e.g. %q)", ErrPortNaming, len(unmatched), len(layout), len(pr.Ports), ids)
	}
	if len(unmatched) > 0 {
		notes = append(notes, fmt.Sprintf("%d port(s) have no record in the ports resource (state unknown, not down): %v", len(unmatched), unmatched))
	}

	var sys systemStatus
	if err := r.S.getJSON(ctx, "system/status", &sys); err != nil {
		if ctx.Err() != nil {
			return model.SwitchSnapshot{}, ctx.Err()
		}
		notes = append(notes, fmt.Sprintf("host name not read: %v", err))
	} else {
		snap.Hostname = sys.Name
	}
	if r.Clients {
		notes = append(notes, r.clients(ctx, layout, &snap)...)
		if ctx.Err() != nil {
			return model.SwitchSnapshot{}, ctx.Err()
		}
	}
	// findings are logged when they change, not on every poll
	key := strings.Join(notes, "\n")
	r.mu.Lock()
	changed := key != r.lastLog
	r.lastLog = key
	r.mu.Unlock()
	if changed {
		for _, n := range notes {
			log.Printf("aos-s: %s", n)
		}
	}
	return snap, nil
}

// clients adds the MAC table and the LLDP neighbours. A table that cannot be
// read stays "not read" (never an empty table); the returned notes say why.
func (r *Reader) clients(ctx context.Context, layout []model.PortSpec, snap *model.SwitchSnapshot) []string {
	inLayout := map[string]bool{}
	for _, p := range layout {
		inLayout[p.NativeID] = true
	}
	var notes []string
	var mt macTableReply
	if err := r.S.getJSON(ctx, "mac-table", &mt); err != nil {
		notes = append(notes, fmt.Sprintf("MAC table not read (reported as unknown, not empty): %v", err))
	} else {
		other, bad := 0, 0
		for i, e := range mt.Entries {
			if i >= maxMACRows {
				notes = append(notes, fmt.Sprintf("MAC table has %d rows, reading the first %d", len(mt.Entries), maxMACRows))
				break
			}
			if !inLayout[e.PortID] {
				other++ // learned on a trunk group or another logical port
				continue
			}
			mac, ok := model.NormalizeMAC(strings.NewReplacer("-", "", " ", "", ":", "").Replace(e.MAC))
			if !ok {
				bad++
				continue
			}
			snap.MACs = append(snap.MACs, model.MACEntry{Port: e.PortID, MAC: mac, VLAN: e.VLAN})
		}
		snap.MACsKnown = true
		if other > 0 || bad > 0 {
			notes = append(notes, fmt.Sprintf("MAC table: %d row(s) on ports outside the front panel (trunk groups) and %d unreadable address(es) left out", other, bad))
		}
	}
	var lr lldpReply
	if err := r.S.getJSON(ctx, "lldp/remote-device", &lr); err != nil {
		var se *StatusError
		if errors.As(err, &se) && se.Status == http.StatusNotFound {
			notes = append(notes, "LLDP neighbours not read: the switch has no lldp/remote-device resource")
		} else {
			notes = append(notes, fmt.Sprintf("LLDP neighbours not read (reported as unknown, not none): %v", err))
		}
		return notes
	}
	for _, d := range lr.Devices {
		if !inLayout[d.LocalPort] {
			continue
		}
		n := model.Neighbor{Port: d.LocalPort, ChassisID: d.ChassisID, PortID: d.PortID, Name: d.SystemName,
			Description: text(d.SystemDesc), PortDescription: d.PortDescription, MgmtIPs: mgmtAddresses(d.MgmtAddress)}
		// Only the two enum values seen in the recording are translated; any
		// other subtype stays empty rather than guessed.
		if d.ChassisType == "RCT_MAC_ADDRESS" {
			n.ChassisIDSubtype = "macAddress"
			if mac, ok := model.NormalizeMAC(strings.NewReplacer("-", "", " ", "", ":", "").Replace(d.ChassisID)); ok {
				n.ChassisID = mac
			}
		}
		if d.PortType == "LPT_INTERFACE_NAME" {
			n.PortIDSubtype = "interfaceName"
		}
		n.CapsSupported, n.CapsEnabled = lldpCaps(d.CapsSupported), lldpCaps(d.CapsEnabled)
		snap.Neighbors = append(snap.Neighbors, n)
	}
	snap.NeighborsKnown = true
	return notes
}

// lldpCapNames maps the REST API's capability keys to the LLDP-MIB names, in
// LLDP-MIB order. The API has no key for "other".
var lldpCapNames = [][2]string{{"repeater", "repeater"}, {"bridge", "bridge"}, {"wlan_access_point", "wlanAccessPoint"},
	{"router", "router"}, {"telephone", "telephone"}, {"cable_device", "docsisCableDevice"}, {"station_only", "stationOnly"}}

func lldpCaps(m map[string]bool) []string {
	var out []string
	for _, c := range lldpCapNames {
		if m[c[0]] {
			out = append(out, c[1])
		}
	}
	return out
}

// text reads a value that is a string in one source and a list of strings in
// the other.
func text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var l []string
	if json.Unmarshal(raw, &l) == nil {
		return strings.Join(l, "")
	}
	return ""
}

// mgmtAddresses reads remote_management_address, one {address} object or a
// list of them.
func mgmtAddresses(raw json.RawMessage) []string {
	type addr struct {
		Address string `json:"address"`
	}
	var l []addr
	if json.Unmarshal(raw, &l) != nil {
		var one addr
		if json.Unmarshal(raw, &one) != nil {
			return nil
		}
		l = []addr{one}
	}
	var out []string
	for _, a := range l {
		if a.Address != "" {
			out = append(out, a.Address)
		}
	}
	return out
}

func opt(v *int64) model.Optional[int64] {
	if v == nil {
		return model.None[int64]()
	}
	return model.Some(*v)
}

func optF(v *float64) model.Optional[float64] {
	if v == nil {
		return model.None[float64]()
	}
	return model.Some(*v)
}

// Close logs out. It is safe to call twice.
func (r *Reader) Close(ctx context.Context) error { return r.S.Close(ctx) }
