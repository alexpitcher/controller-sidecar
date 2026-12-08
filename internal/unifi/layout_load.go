package unifi

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"
)

//go:embed layouts.json
var layoutsJSON []byte

type portGroup struct {
	First       int    `json:"first"`
	Last        int    `json:"last"`
	Name        string `json:"name"`
	Role        string `json:"role"`
	Connector   string `json:"connector"`
	SpeedsMbps  []int  `json:"speeds_mbps"`
	PoEMaxWatts int    `json:"poe_max_watts"`
	IsUplink    bool   `json:"is_uplink"`
}

type radioData struct {
	Name        string `json:"name"`
	Radio       string `json:"radio"`
	BandGHz     string `json:"band_ghz"`
	NSS         int    `json:"nss"`
	MaxWidthMHz int    `json:"max_width_mhz"`
	AntennaGain int    `json:"antenna_gain"`
	MaxTxPower  int    `json:"max_tx_power"`
	Notes       string `json:"notes"`
}

type layoutData struct {
	SpecSource        string      `json:"spec_source"`
	MinNetworkVersion string      `json:"min_network_version"`
	PortGroups        []portGroup `json:"port_groups"`
	Unnumbered        []string    `json:"unnumbered"`
	Radios            []radioData `json:"radios"`
	Unverified        []string    `json:"unverified"`
}

var (
	layoutsOnce sync.Once
	layoutsAll  map[string]Layout
)

// layouts loads layouts.json once: one loader for every model, no per-model code.
func layouts() map[string]Layout {
	layoutsOnce.Do(func() {
		var f struct {
			Models map[string]layoutData `json:"models"`
		}
		if err := json.Unmarshal(layoutsJSON, &f); err != nil {
			panic("unifi: layouts.json: " + err.Error())
		}
		layoutsAll = map[string]Layout{}
		for code, d := range f.Models {
			l, err := d.build()
			if err != nil {
				panic(fmt.Sprintf("unifi: layouts.json %s: %v", code, err))
			}
			layoutsAll[code] = l
		}
	})
	return layoutsAll
}

func (d layoutData) build() (Layout, error) {
	l := Layout{SpecSource: d.SpecSource, MinNetworkVersion: d.MinNetworkVersion, Unnumbered: d.Unnumbered, Unverified: d.Unverified}
	for _, g := range d.PortGroups {
		if g.First < 1 || g.Last < g.First {
			return Layout{}, fmt.Errorf("port group %d-%d", g.First, g.Last)
		}
		if g.Name != "" && g.First != g.Last {
			return Layout{}, fmt.Errorf("a named port group must be one port (%q)", g.Name)
		}
		for i := g.First; i <= g.Last; i++ {
			name := g.Name
			if name == "" {
				name = portName(i)
			}
			l.Ports = append(l.Ports, PortDesc{Idx: i, Name: name, Role: g.Role, Connector: g.Connector,
				SpeedsMbps: g.SpeedsMbps, PoEMaxWatts: g.PoEMaxWatts, IsUplink: g.IsUplink})
		}
	}
	for _, r := range d.Radios {
		l.Radios = append(l.Radios, RadioDesc{Name: r.Name, Radio: r.Radio, BandGHz: r.BandGHz, NSS: r.NSS,
			MaxWidthMHz: r.MaxWidthMHz, AntennaGain: r.AntennaGain, MaxTxPower: r.MaxTxPower, Notes: r.Notes})
	}
	return l, nil
}

// LayoutModels lists the model codes that have a researched layout, sorted by the caller.
func LayoutModels() []string {
	var out []string
	for k := range layouts() {
		out = append(out, k)
	}
	return out
}
