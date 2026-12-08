package bridge

import "sync/atomic"

// Peer connects the switch persona and the AP persona: where the AP is plugged in.
// The switch side finds the persona port whose MAC table holds the AP persona's MAC
// (the real AP's port, learned from the switch itself, not configured); the AP side
// reports that port as its wired uplink, which is what makes the controller draw the
// switch-to-AP line (lab #3 17:40Z: an AP if_table plus an lldp_table naming the
// switch persona and "Port N" gives a WIRED edge on 11.1.61).
type Peer struct {
	SwitchMAC string // the switch persona's MAC
	APMAC     string // the AP persona's MAC
	port      atomic.Int64
}

// Port is the switch persona port the AP is on, 0 when not seen.
func (p *Peer) Port() int { return int(p.port.Load()) }

func (p *Peer) set(idx int) { p.port.Store(int64(idx)) }
