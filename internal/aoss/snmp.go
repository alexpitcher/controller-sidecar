package aoss

// An optional second, read-only source for what the REST API does not offer:
// uptime, CPU, memory use and the PoE budget, over SNMPv2c (GET and GETBULK
// only; this client has no SET). Off unless the operator configures it. It
// needs an SNMP read community on the switch, which this project never
// configures.
//
// Objects, and where each is defined (docs/SOURCES.md):
//
//	sysUpTime.0              1.3.6.1.2.1.1.3.0                    RFC 3418, hundredths of a second
//	hpSwitchCpuStat.0        1.3.6.1.4.1.11.2.14.11.5.1.9.6.1.0   HP STATISTICS-MIB, "CPU utilization in percent"
//	hpLocalMemTotalBytes.s   1.3.6.1.4.1.11.2.14.11.5.1.1.2.1.1.1.5.<slot>   HP NETSWITCH-MIB
//	hpLocalMemFreeBytes.s    ...1.6.<slot>                        HP NETSWITCH-MIB
//	pethMainPsePower.g       1.3.6.1.2.1.105.1.3.1.1.2.<group>    RFC 3621, nominal PSE power in watts
//
// NOT VERIFIED on any switch: that a 2530 on YA/YB.16 implements each of them.
// An object that does not answer leaves its value unavailable.

import (
	"context"
	"fmt"

	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c"
)

var (
	oidSysUpTime = snmpv2c.MustOID("1.3.6.1.2.1.1.3.0")
	oidCPU       = snmpv2c.MustOID("1.3.6.1.4.1.11.2.14.11.5.1.9.6.1.0")
	oidMemTotal  = snmpv2c.MustOID("1.3.6.1.4.1.11.2.14.11.5.1.1.2.1.1.1.5")
	oidMemFree   = snmpv2c.MustOID("1.3.6.1.4.1.11.2.14.11.5.1.1.2.1.1.1.6")
	oidPSEPower  = snmpv2c.MustOID("1.3.6.1.2.1.105.1.3.1.1.2")
)

// Health reads the supplementary values. The zero value (nil C) reads nothing.
type Health struct {
	C *snmpv2c.Client
}

// sum adds the numeric rows under root; ok is false when there is none.
func (h *Health) sum(ctx context.Context, root snmpv2c.OID) (int64, bool, error) {
	rows, err := h.C.Walk(ctx, root)
	if err != nil {
		return 0, false, err
	}
	var total int64
	n := 0
	for _, r := range rows {
		if v, ok := r.Value.Number(); ok && v >= 0 {
			total += v
			n++
		}
	}
	return total, n > 0, nil
}

// Apply fills what answers and returns one note per value that did not.
func (h *Health) Apply(ctx context.Context, snap *model.SwitchSnapshot) []string {
	if h == nil || h.C == nil {
		return nil
	}
	var notes []string
	miss := func(what string, err error) {
		if err != nil {
			notes = append(notes, fmt.Sprintf("SNMP: %s not read: %v", what, err))
		} else {
			notes = append(notes, fmt.Sprintf("SNMP: the switch has no value for %s", what))
		}
	}
	vbs, err := h.C.Get(ctx, oidSysUpTime, oidCPU)
	if err != nil {
		// nothing answers: say it once, not once per object
		return []string{fmt.Sprintf("SNMP: not read (uptime, CPU, memory and PoE budget stay unknown): %v", err)}
	}
	for _, vb := range vbs {
		v, ok := vb.Value.Number()
		switch {
		case vb.OID.Cmp(oidSysUpTime) == 0 && ok && v >= 0:
			snap.UptimeSec = model.Some(v / 100)
		case vb.OID.Cmp(oidSysUpTime) == 0:
			miss("uptime", nil)
		case vb.OID.Cmp(oidCPU) == 0 && ok && v >= 0 && v <= 100:
			snap.CPUPct = model.Some(float64(v))
		case vb.OID.Cmp(oidCPU) == 0:
			miss("CPU", nil)
		}
	}
	total, tok, err := h.sum(ctx, oidMemTotal)
	free, fok, ferr := h.sum(ctx, oidMemFree)
	switch {
	case err != nil || ferr != nil:
		if err == nil {
			err = ferr
		}
		miss("memory", err)
	case !tok || !fok || total <= 0 || free > total:
		miss("memory", nil)
	default:
		snap.MemPct = model.Some(float64(total-free) * 100 / float64(total))
	}
	if w, ok, err := h.sum(ctx, oidPSEPower); err != nil {
		miss("PoE budget", err)
	} else if ok {
		snap.PoEBudgetW = model.Some(float64(w))
	}
	// no PSE rows: a switch without PoE, nothing to report
	return notes
}

// Close releases the socket; safe on a nil or empty Health.
func (h *Health) Close() {
	if h != nil && h.C != nil {
		_ = h.C.Close()
	}
}
