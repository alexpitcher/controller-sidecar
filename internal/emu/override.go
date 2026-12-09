package emu

// controller-sidecar addition: lab overrides for facts the project has not pinned
// down yet, so a test agent can try a value from the config file instead of
// waiting for a build.

// OverridePoECaps sets poe_caps on every PoE-capable port of a switch model.
func OverridePoECaps(model string, caps int) {
	p, ok := modelRegistry[model]
	if !ok || caps <= 0 {
		return
	}
	ports := append(p.Ports[:0:0], p.Ports...)
	for i := range ports {
		if ports[i].PoECaps != 0 {
			ports[i].PoECaps = caps
		}
	}
	p.Ports = ports
	modelRegistry[model] = p
}

// StripPoE removes PoE capability from every port of a switch model, for a
// real switch that cannot power devices shown under a persona that can. It
// reports whether anything changed.
func StripPoE(model string) bool {
	p, ok := modelRegistry[model]
	if !ok {
		return false
	}
	changed := false
	ports := append(p.Ports[:0:0], p.Ports...)
	for i := range ports {
		if ports[i].PoECaps != 0 {
			ports[i].PoECaps, changed = 0, true
		}
	}
	p.Ports = ports
	modelRegistry[model] = p
	return changed
}

// OverrideRadioCaps sets radio_caps / radio_caps2 on every radio of an AP model
// (they decide whether the controller offers WPA3).
func OverrideRadioCaps(model string, caps, caps2 int) {
	p, ok := modelRegistry[model]
	if !ok || (caps == 0 && caps2 == 0) {
		return
	}
	radios := append(p.Radios[:0:0], p.Radios...)
	for i := range radios {
		radios[i].RadioCaps, radios[i].RadioCaps2 = caps, caps2
	}
	p.Radios = radios
	modelRegistry[model] = p
}

// speedBit maps a speed in Mb/s to its speed_caps bit. Derived from the values
// the controller was observed to accept and show (lab evidence, 11.1.61):
// 1048623 (10/100/1000), 1048808 (100/1000/2.5G/5G), 1057120 (1G/2.5G/10G/25G),
// 1089824 (1G/10G/25G/50G). Bit 20 is autonegotiation. Speeds with no observed bit
// (40G, 100G) are omitted rather than guessed.
var speedBit = map[int64]int{10: 1, 100: 3, 1000: 5, 2500: 6, 5000: 7, 10000: 8, 25000: 13, 50000: 15}

// SpeedCapsOf builds speed_caps from the speeds a port really reports; 0 when none is known.
func SpeedCapsOf(speeds []int64) int {
	caps := 0
	for _, s := range speeds {
		if b, ok := speedBit[s]; ok {
			caps |= 1 << b
		}
	}
	if caps == 0 {
		return 0
	}
	return caps | 1<<20
}

// OverrideSpeedCaps sets speed_caps on single persona ports (idx -> caps).
func OverrideSpeedCaps(model string, caps map[int]int) {
	p, ok := modelRegistry[model]
	if !ok || len(caps) == 0 {
		return
	}
	ports := append(p.Ports[:0:0], p.Ports...)
	for i := range ports {
		if c, ok := caps[ports[i].PortIdx]; ok && c != 0 {
			ports[i].SpeedCaps = c
		}
	}
	p.Ports = ports
	modelRegistry[model] = p
}

// StripPassive24 removes the passive 24 V bit (4) from poe_caps: no managed switch
// this tool sits on offers it, and the controller would show a "24V Passive" mode.
func StripPassive24(model string) {
	p, ok := modelRegistry[model]
	if !ok {
		return
	}
	ports := append(p.Ports[:0:0], p.Ports...)
	for i := range ports {
		if ports[i].PoECaps&4 != 0 && ports[i].PoECaps != 4 {
			ports[i].PoECaps &^= 4
		}
	}
	p.Ports = ports
	modelRegistry[model] = p
}

// OverridePorts sets media and/or speed_caps on persona ports from..to.
func OverridePorts(model string, from, to int, media string, speedCaps int) {
	p, ok := modelRegistry[model]
	if !ok || (media == "" && speedCaps == 0) {
		return
	}
	ports := append(p.Ports[:0:0], p.Ports...)
	for i := range ports {
		if ports[i].PortIdx >= from && ports[i].PortIdx <= to {
			if media != "" {
				ports[i].Media = media
			}
			if speedCaps != 0 {
				ports[i].SpeedCaps = speedCaps
			}
		}
	}
	p.Ports = ports
	modelRegistry[model] = p
}
