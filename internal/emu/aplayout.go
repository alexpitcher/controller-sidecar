package emu

import (
	"strconv"

	"github.com/alexpitcher/controller-sidecar/internal/unifi"
)

var bandOfRadio = map[string]string{"ng": "2.4", "na": "5", "6e": "6"}

// APLayout returns the layout the AP telemetry renders against. A persona with
// a researched layout (E7, U6-Enterprise) uses it; any other access point in
// the controller's hardware database gets a layout derived from that database
// (its radios and ports by name), which is unverified until someone adopts it.
func APLayout(p unifi.Persona) unifi.Layout {
	if l := p.Layout(); len(l.Radios) > 0 {
		return l
	}
	mp, ok := Profile(p.ModelCode)
	if !ok {
		return unifi.Layout{}
	}
	l := unifi.Layout{SpecSource: "controller hardware database profile " + p.ModelCode + " (not adopted by the project)",
		Unverified: []string{"the whole layout: derived from the controller database, never observed on a controller"}}
	for _, pt := range mp.Ports {
		role := "access"
		if pt.IsUplink {
			role = "uplink"
		}
		l.Ports = append(l.Ports, unifi.PortDesc{Idx: pt.PortIdx, Name: "Port " + strconv.Itoa(pt.PortIdx), Role: role, Connector: "RJ45", IsUplink: pt.IsUplink})
	}
	for _, r := range mp.Radios {
		w, _ := strconv.Atoi(r.HT)
		l.Radios = append(l.Radios, unifi.RadioDesc{Name: r.Name, Radio: r.Radio, BandGHz: bandOfRadio[r.Radio], NSS: r.NSS, MaxWidthMHz: w, AntennaGain: r.AntennaGain, MaxTxPower: r.MaxTxPower})
	}
	return l
}
