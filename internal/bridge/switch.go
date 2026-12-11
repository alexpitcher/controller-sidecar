// Package bridge connects normalized vendor observations to the emulator.
// It imports neither a vendor adapter nor the emulator: it only turns a
// model.SwitchSnapshot into the inform.Telemetry an emulated device overlays.
package bridge

import (
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/render"
)

// StaleBehavior says what the inform carries once a snapshot is too old.
//
// The inform payload has no field marking data stale, so "keep the last value
// with a stale marker" (docs/04) cannot be expressed to the controller. The
// default therefore degrades to unknown: old data is never presented as
// current. StaleKeep exists for lab use and reports last-known values.
type StaleBehavior int

const (
	StaleUnknown StaleBehavior = iota // default: drop all port state
	StaleKeep
)

// Switch implements emu.TelemetryProvider for a switch persona.
type Switch struct {
	// Snapshot returns the latest cached observation. It must not block or
	// do vendor I/O (it is called on every inform).
	Snapshot func() model.SwitchSnapshot
	Map      *render.PortMap
	MaxAge   time.Duration
	Stale    StaleBehavior

	// OnStale, if set, is called (at most once per transition) when the
	// bridge starts or stops degrading to unknown, for logging/metrics.
	OnStale   func(stale bool, snapshotAge time.Duration)
	lastStale *bool

	// Peer, when set, is told which persona port the AP persona was seen on.
	Peer *Peer

	// Downlinks are the hypervisor personas on this switch's ports (issue #5):
	// what the switch learned on each one's port is reported below it instead.
	Downlinks []*Downlink

	// MAC and IP are the persona's, for the if_table the controller needs before it
	// resolves the switch's uplink ("Connected To"); empty = not sent.
	MAC, IP string

	// Gate, when set, decides whether IP (the real address) is reported or the
	// gate's placeholder (issue #3). IdentityDevice says the persona's MAC is
	// the real switch's own, so every inform carries it.
	Gate           *AddressGate
	IdentityDevice bool

	// ChassisIface also lists the real switch's base MAC as a second interface
	// of the persona. A real UniFi device upstream holds that MAC in its own
	// LLDP table, and the controller numbers the upstream end of the link only
	// when that row matches a MAC of the downlink device (issue #1; lab probe
	// on 11.1.61, docs/11 2026-12-09). The persona's identity stays virtual.
	ChassisIface bool
}

// uplinkIfTable is the switch's eth0 row. The controller only resolves a switch's
// uplink from its LLDP row when the inform carries an if_table entry named like
// the "uplink" field (default "eth0"); without it "Connected To" stays "-" (the test-bed record,
// decompile). Reported only when an uplink port is observed up. chassis is the
// real switch's base MAC ("" = not read), added as eth1 when ChassisIface is set.
func (s *Switch) uplinkIfTable(rows []map[string]any, chassis string) []map[string]any {
	return s.uplinkIfTableAt(rows, chassis, s.IP)
}

// address is what the switch persona reports as its own now: the real address
// once the gate allows it, the placeholder until then.
func (s *Switch) address(now time.Time, attached string) string {
	if attached == "" && s.IdentityDevice {
		attached = attachedIdentity
	}
	if s.Gate.Allow(now, attached) {
		return s.IP
	}
	return s.Gate.Placeholder
}

func (s *Switch) uplinkIfTableAt(rows []map[string]any, chassis, ip string) []map[string]any {
	if s.MAC == "" {
		return nil
	}
	for _, r := range rows {
		if up, _ := r["is_uplink"].(bool); !up {
			continue
		}
		if l, _ := r["up"].(bool); !l {
			continue
		}
		row := map[string]any{"name": "eth0", "mac": s.MAC, "ip": ip, "up": true, "num_port": 1, "full_duplex": true}
		switch sp := r["speed"].(type) {
		case int64:
			if sp > 0 {
				row["speed"], row["max_speed"] = sp, sp
			}
		case int:
			if sp > 0 {
				row["speed"], row["max_speed"] = sp, sp
			}
		}
		out := []map[string]any{row}
		if s.ChassisIface && chassis != "" && chassis != s.MAC {
			second := map[string]any{"name": "eth1", "mac": chassis, "up": true, "num_port": 1, "full_duplex": true}
			for _, k := range []string{"speed", "max_speed"} {
				if v, ok := row[k]; ok {
					second[k] = v
				}
			}
			out = append(out, second)
		}
		return out
	}
	return nil
}

func (s *Switch) Telemetry(now time.Time) inform.Telemetry {
	snap := s.Snapshot()
	res := render.Switch(snap, s.Map, now, s.MaxAge)
	s.noteStale(res.Stale, snap, now)
	if res.Stale && s.Stale == StaleUnknown {
		// Unknown means no observed state. Identity and site configuration are
		// not observations and survive: the port's number, its name, and
		// whether the site designates it an uplink.
		rows := make([]map[string]any, 0, len(res.Rows))
		for _, r := range res.Rows {
			keep := map[string]any{"port_idx": r["port_idx"]}
			for _, k := range []string{"name", "is_uplink"} {
				if v, ok := r[k]; ok {
					keep[k] = v
				}
			}
			rows = append(rows, keep)
		}
		for _, d := range s.Downlinks {
			d.set(downlinkState{}, "unknown: the switch's data is stale")
		}
		return inform.Telemetry{Ports: rows, System: &inform.SystemObs{}, IP: s.address(now, "")} // health is as unknown as the ports
	}
	if s.Peer != nil {
		s.Peer.set(0)
		for _, r := range res.Rows {
			list, _ := r["mac_table"].([]map[string]any)
			for _, m := range list {
				if mac, _ := m["mac"].(string); mac == s.Peer.APMAC {
					if idx, ok := r["port_idx"].(int); ok {
						s.Peer.set(idx)
					}
				}
			}
		}
	}
	for _, d := range s.Downlinks {
		d.take(res.Rows, snap, s.Map)
		if row := d.lldpRow(); row != nil {
			res.LLDP = append(res.LLDP, row)
		}
	}
	t := inform.Telemetry{Ports: res.Rows, LLDP: res.LLDP, System: systemObs(snap), Hostname: snap.Hostname}
	if v, ok := snap.PoEBudgetW.Get(); ok {
		t.TotalMaxPower = &v
	}
	// The declared MAC is sent before the address is decided: the first inform
	// that carries it starts the gate's clock.
	ift := s.uplinkIfTableAt(res.Rows, snap.ChassisMAC, "")
	declared := ""
	if len(ift) > 1 {
		declared, _ = ift[1]["mac"].(string)
	}
	t.IP = s.address(now, declared)
	if ift != nil {
		ift[0]["ip"] = t.IP
		t.Extra = map[string]any{"if_table": ift}
	}
	return t
}

func (s *Switch) noteStale(stale bool, snap model.SwitchSnapshot, now time.Time) {
	if s.OnStale == nil || (s.lastStale != nil && *s.lastStale == stale) {
		return
	}
	s.lastStale = &stale
	var age time.Duration
	if !snap.ObservedAt.IsZero() {
		age = now.Sub(snap.ObservedAt)
	}
	s.OnStale(stale, age)
}

// systemObs reports the observed health of the real switch, if the source gave
// any. A stale snapshot carries none (health is as unknown as the ports).
func systemObs(s model.SwitchSnapshot) *inform.SystemObs {
	o := &inform.SystemObs{}
	if v, ok := s.UptimeSec.Get(); ok {
		o.UptimeSec = &v
	}
	if v, ok := s.CPUPct.Get(); ok {
		o.CPUPct = &v
	}
	if v, ok := s.MemPct.Get(); ok {
		o.MemPct = &v
	}
	return o
}
