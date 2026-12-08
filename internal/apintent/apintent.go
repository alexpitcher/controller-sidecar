// Package apintent turns what the UniFi controller WANTS for the emulated AP
// (the multiline system_cfg of its setparam) into operations on the real,
// lab-owned Mist AP. Managed mode, docs/20-product-plan.md.
//
// Only line shapes OBSERVED on a real 10.6.109 controller are read (docs/15,
// rows 15 and 16); everything else is discarded the moment it is parsed (the
// text carries secrets). Mapping:
//
//	radio.N.channel=<n>            -> Mist radio channel of that band ("auto": left alone)
//	wireless.N.{ssid,status,hide_ssid,security,parent}
//	                               -> a Mist WLAN named by the SSID, on the bands
//	                                  of its parents (wifi-ng 2.4, wifi-na 5,
//	                                  wifi-6e 6); security=none only
//	all wireless.* lines of an SSID vanishing -> that WLAN is DISABLED in Mist
//
// WLAN security is read from aaa.N.* (11.1.61 leaves wireless.N.security=none
// even for WPA): only a WLAN with aaa.N.status=disabled and no wpa keys is open;
// anything else is reported, never written. The aaa.N.br.devname=br0.<id> line
// carries the WLAN's VLAN.
//
// NOT mapped (reported, never guessed): the passphrase (not stored), radio width, power values, a radio switched off. The radio
// index to band map belongs to the persona (E7: 1 = 6 GHz, 2 = 5 GHz, 3 = 2.4).
package apintent

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// RadioBands maps system_cfg radio.N to a Mist band for the E7 persona.
var RadioBands = map[int]string{1: "6", 2: "5", 3: "24"}

// PowerLevels maps UniFi's relative tx power names to dBm for Mist. The
// controller sends no number for them (lab probe 4, 2a4fcc6), so this is a
// documented policy, not an observation: the defaults span the 8-17 dBm range of
// the AP's RF template (lab evidence 2e38d6e). Overridable via lab_owned.power_dbm.
var PowerLevels = map[string]int{"low": 8, "medium": 12, "high": 17}

// widthRe takes the channel width from an ieee_mode such as 11nght40 or 11naht160 or 11naht240 (a 320 MHz suffix on 6 GHz is read the same way).
var widthRe = regexp.MustCompile(`ht(20|40|80|160|240|320)$`)

var parentBand = map[string]string{"wifi-ng": "24", "wifi-na": "5", "wifi-6e": "6"}

// WLAN is one SSID as the controller configured it, merged over its radios.
type WLAN struct {
	SSID           string
	Enabled        bool
	Hide           bool
	Isolation      bool // wireless.N.l2_isolation=enabled -> Mist isolation: true
	IsolationKnown bool
	UAPSD          bool // wireless.N.uapsd=enabled -> Mist disable_uapsd: !UAPSD
	UAPSDKnown     bool
	FastRoam       bool // aaa.N.ft.status=enabled -> Mist roam_mode: "11r" / "NONE"
	FastRoamKnown  bool
	Security       string // "none" only when the controller sends no aaa security for it; anything else is unsupported here
	VLAN           int    // 0 = untagged/default network
	Bands          []string
	// PSK is the WPA2 passphrase, memory only: never persisted, printed or audited.
	PSK string `json:"-"`
}

// String redacts the passphrase wherever a WLAN is formatted.
func (w WLAN) String() string {
	psk := ""
	if w.PSK != "" {
		psk = " psk=<redacted>"
	}
	return fmt.Sprintf("{ssid=%q enabled=%v hide=%v security=%s vlan=%d bands=%v%s}", w.SSID, w.Enabled, w.Hide, w.Security, w.VLAN, w.Bands, psk)
}

// GoString keeps %#v from printing the passphrase too.
func (w WLAN) GoString() string { return w.String() }

// State is the desired AP state; nil maps never occur.
type State struct {
	Channels   map[string]string // band -> "auto" or an integer text
	Power      map[string]string // band -> dBm text, only for txpower_mode=custom
	Disabled   map[string]bool   // band -> radio switched off (txpower_mode=disabled, 11.1.61)
	Width      map[string]string // band -> channel width MHz from the ieee_mode suffix (11nght40 -> 40)
	WLANs      map[string]WLAN   // SSID -> WLAN
	LEDEnabled *bool             `json:"led_enabled,omitempty"` // mgmt_cfg led_enabled baseline/state
	Blocked    []string          `json:"blocked,omitempty"`     // normalized blocked client MACs
}

// internalVAP matches the hidden networks the controller adds itself when wireless
// meshing / element adoption is on (element-<16 hex>, vwire-<16 hex>); they are not the
// owner's Wi-Fi networks and must never reach Mist (the test-bed record, 2026-12-07).
var internalVAP = regexp.MustCompile(`^(element|vwire)-[0-9a-fA-F]+$`)

// Parse keeps only the lines this package understands.
var phyRe = regexp.MustCompile(`^radio\.(\d+)\.phyname$`)

func Parse(text string) State {
	st := State{Width: map[string]string{}, Power: map[string]string{}, Disabled: map[string]bool{}, Channels: map[string]string{}, WLANs: map[string]WLAN{}}
	type raw struct{ ssid, status, hide, security, parent, isolation, uapsd string }
	ws := map[int]*raw{}
	// 11.1.61 keeps wireless.N.security=none even for WPA2/WPA3: security lives
	// in aaa.N.* (docs/11, c914cae). A WLAN is open only when aaa.N says so.
	aaaSecured := map[int]bool{}
	aaaOpen := map[int]bool{}
	aaaVLAN := map[int]int{}
	aaaWPA := map[int]string{}
	aaaPSK := map[int]string{}
	aaaWPA3 := map[int]bool{}
	aaaTrans := map[int]bool{}
	aaaSAE := map[int]string{}
	aaaFT := map[int]string{}
	txMode := map[int]string{}
	txPower := map[int]string{}
	// radio.N.phyname says which band radio N is (observed on a U6ENT: radio.1 is
	// wifi-6e, 2 wifi-na, 3 wifi-ng); it is in every system_cfg, so it wins over the
	// configured table, which only covers a text that has no phyname lines.
	bands := map[int]string{}
	for n, b := range RadioBands {
		bands[n] = b
	}
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		if m := phyRe.FindStringSubmatch(k); m != nil {
			n, _ := strconv.Atoi(m[1])
			switch v {
			case "wifi-ng":
				bands[n] = "24"
			case "wifi-na":
				bands[n] = "5"
			case "wifi-6e":
				bands[n] = "6"
			}
		}
	}
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		parts := strings.Split(k, ".")
		if len(parts) >= 3 && parts[0] == "aaa" {
			n, err := strconv.Atoi(parts[1])
			if err != nil || n < 1 {
				continue
			}
			switch strings.Join(parts[2:], ".") {
			case "status":
				if v == "disabled" {
					aaaOpen[n] = true
				} else {
					aaaSecured[n] = true
				}
			case "wpa":
				aaaSecured[n] = true
				aaaWPA[n] = v
			case "wpa.psk":
				aaaSecured[n] = true
				aaaPSK[n] = v
			case "wpa3.support":
				aaaSecured[n] = true
				aaaWPA3[n] = v == "enabled"
			case "wpa3.transition":
				aaaSecured[n] = true
				aaaTrans[n] = v == "enabled"
			case "sae.psk.1.psk":
				aaaSecured[n] = true
				aaaSAE[n] = v
			case "wpa.key.1.mgmt":
				aaaSecured[n] = true // never read or kept
			case "ft.status":
				aaaFT[n] = v
			case "br.devname":
				if rest, ok := strings.CutPrefix(v, "br0."); ok {
					if id, err := strconv.Atoi(rest); err == nil {
						aaaVLAN[n] = id
					}
				}
			}
			continue
		}
		if len(parts) != 3 {
			continue
		}
		n, err := strconv.Atoi(parts[1])
		if err != nil || n < 1 {
			continue
		}
		switch parts[0] {
		case "radio":
			switch parts[2] {
			case "channel":
				if band, ok := bands[n]; ok {
					st.Channels[band] = v
				}
			case "ieee_mode":
				if m := widthRe.FindStringSubmatch(v); m != nil {
					if band, ok := bands[n]; ok {
						st.Width[band] = m[1]
					}
				}
			case "txpower_mode":
				txMode[n] = v
			case "txpower":
				txPower[n] = v
			}
		case "wireless":
			r := ws[n]
			if r == nil {
				r = &raw{}
				ws[n] = r
			}
			switch parts[2] {
			case "ssid":
				r.ssid = v
			case "status":
				r.status = v
			case "hide_ssid":
				r.hide = v
			case "security":
				r.security = v
			case "parent":
				r.parent = v
			case "l2_isolation":
				r.isolation = v
			case "uapsd":
				r.uapsd = v
			}
		}
	}
	// class decides one VAP: "none" only when aaa says disabled; the PSK classes
	// only with a usable passphrase; everything else fails closed. Mist expresses
	// them as pairwise [wpa2-ccmp] / [wpa2-ccmp, wpa3] / [wpa3] (Mist WLAN schema).
	usable := func(p string) bool { return len(p) >= 8 && len(p) <= 63 }
	class := func(security string, n int) (string, string) {
		switch {
		case aaaOpen[n] && !aaaSecured[n] && security == "none":
			return "none", ""
		case aaaWPA[n] == "2" && !aaaWPA3[n] && usable(aaaPSK[n]):
			return "wpa2-psk", aaaPSK[n]
		case aaaWPA3[n] && aaaTrans[n] && usable(aaaPSK[n]):
			return "wpa2-wpa3-psk", aaaPSK[n]
		case aaaWPA3[n] && !aaaTrans[n]:
			if usable(aaaSAE[n]) {
				return "wpa3-psk", aaaSAE[n]
			}
			if usable(aaaPSK[n]) {
				return "wpa3-psk", aaaPSK[n]
			}
		}
		return "secured-or-unknown", ""
	}
	type vap struct {
		class, psk string
		six        bool
	}
	vaps := map[string][]vap{}
	for n, band := range bands {
		switch txMode[n] {
		case "disabled":
			st.Disabled[band] = true
		case "custom":
			if _, err := strconv.Atoi(txPower[n]); err == nil {
				st.Power[band] = txPower[n]
			}
		case "low", "medium", "high":
			if dbm, ok := PowerLevels[txMode[n]]; ok && dbm > 0 {
				st.Power[band] = strconv.Itoa(dbm)
			}
		}
	}
	idx := make([]int, 0, len(ws))
	for n := range ws {
		idx = append(idx, n)
	}
	sort.Ints(idx)
	for _, n := range idx {
		r := ws[n]
		if r.ssid == "" || internalVAP.MatchString(r.ssid) {
			continue
		}
		w := st.WLANs[r.ssid]
		if w.SSID == "" {
			w = WLAN{SSID: r.ssid, Enabled: r.status == "enabled", Hide: r.hide == "enabled" || r.hide == "true", VLAN: aaaVLAN[n]}
		}
		c, psk := class(r.security, n)
		vaps[r.ssid] = append(vaps[r.ssid], vap{c, psk, r.parent == "wifi-6e"})
		if b, ok := parentBand[r.parent]; ok {
			dup := false
			for _, x := range w.Bands {
				dup = dup || x == b
			}
			if !dup {
				w.Bands = append(w.Bands, b)
			}
		}
		if r.status == "enabled" {
			w.Enabled = true
		}
		if r.isolation == "enabled" || r.isolation == "true" {
			w.Isolation, w.IsolationKnown = true, true
		} else if r.isolation == "disabled" || r.isolation == "false" {
			w.IsolationKnown = true
		}
		if r.uapsd == "enabled" || r.uapsd == "true" {
			w.UAPSD, w.UAPSDKnown = true, true
		} else if r.uapsd == "disabled" || r.uapsd == "false" {
			w.UAPSDKnown = true
		}
		if aaaFT[n] == "enabled" || aaaFT[n] == "true" {
			w.FastRoam, w.FastRoamKnown = true, true
		} else if aaaFT[n] == "disabled" || aaaFT[n] == "false" {
			w.FastRoamKnown = true
		}
		st.WLANs[r.ssid] = w
	}
	// One security per SSID: the non-6 GHz VAPs must agree; a 6 GHz VAP must be
	// WPA3 (6 GHz allows nothing else), anything else fails closed.
	for ssid, list := range vaps {
		w := st.WLANs[ssid]
		w.Security, w.PSK = "secured-or-unknown", ""
		var base *vap
		ok := true
		for i := range list {
			v := &list[i]
			if v.six {
				ok = ok && v.class == "wpa3-psk"
				continue
			}
			if base == nil {
				base = v
			} else if base.class != v.class || base.psk != v.psk {
				ok = false
			}
		}
		switch {
		case !ok:
		case base != nil && base.class == "none":
			hasSix := false
			for _, v := range list {
				hasSix = hasSix || v.six
			}
			if !hasSix {
				w.Security = "none"
			}
		case base != nil:
			w.Security, w.PSK = base.class, base.psk
		default: // only 6 GHz VAPs
			w.Security, w.PSK = "wpa3-psk", list[0].psk
		}
		st.WLANs[ssid] = w
	}
	for k, w := range st.WLANs {
		sort.Strings(w.Bands)
		st.WLANs[k] = w
	}
	return st
}

// Op is one operation on the real AP.
type Op struct {
	Kind  string // radio-channel | radio-power | radio-disabled | wlan-create | wlan-enable | wlan-disable | wlan-remove | wlan-hide
	Band  string
	Value string
	WLAN  WLAN
}

func (o Op) String() string {
	switch o.Kind {
	case "radio-channel":
		return fmt.Sprintf("radio band %s channel %s", o.Band, o.Value)
	case "radio-bandwidth":
		return fmt.Sprintf("radio band %s width %s MHz", o.Band, o.Value)
	case "radio-power":
		if o.Value == "auto" {
			return fmt.Sprintf("radio band %s power auto", o.Band)
		}
		return fmt.Sprintf("radio band %s power %s dBm", o.Band, o.Value)
	case "radio-disabled":
		return fmt.Sprintf("radio band %s disabled=%s", o.Band, o.Value)
	case "wlan-isolation":
		return fmt.Sprintf("%s ssid=%q isolation=%v", o.Kind, o.WLAN.SSID, o.WLAN.Isolation)
	case "wlan-uapsd":
		return fmt.Sprintf("%s ssid=%q uapsd=%v", o.Kind, o.WLAN.SSID, o.WLAN.UAPSD)
	case "wlan-roam":
		return fmt.Sprintf("%s ssid=%q fast_roaming=%v", o.Kind, o.WLAN.SSID, o.WLAN.FastRoam)
	default:
		return fmt.Sprintf("%s ssid=%q bands=%v hide=%v", o.Kind, o.WLAN.SSID, o.WLAN.Bands, o.WLAN.Hide)
	}
}

// Diff compares two consecutive desired states (edge-triggered: the first
// observation is a baseline, the caller passes nothing for it) and returns the
// operations and the reasons for anything left alone.
func Diff(prev, cur State) (ops []Op, skipped []string) {
	bands := make([]string, 0, len(cur.Channels))
	for b := range cur.Channels {
		bands = append(bands, b)
	}
	sort.Strings(bands)
	for _, b := range bands {
		v := cur.Channels[b]
		if prev.Channels[b] == v {
			continue
		}
		if v == "auto" {
			if _, was := strconv.Atoi(prev.Channels[b]); was == nil { // it was a number this process may have set
				ops = append(ops, Op{Kind: "radio-channel", Band: b, Value: "auto"})
			}
			continue
		}
		if _, err := strconv.Atoi(v); err != nil {
			skipped = append(skipped, fmt.Sprintf("band %s channel %q is not a number or auto", b, v))
			continue
		}
		ops = append(ops, Op{Kind: "radio-channel", Band: b, Value: v})
	}
	for _, b := range []string{"24", "5", "6"} {
		// A state restored from an older build carries no widths at all (nil):
		// that is a baseline, never a write.
		if w := cur.Width[b]; w != "" && prev.Width != nil && w != prev.Width[b] {
			ops = append(ops, Op{Kind: "radio-bandwidth", Band: b, Value: w})
		}
		if cur.Power[b] != "" && cur.Power[b] != prev.Power[b] {
			ops = append(ops, Op{Kind: "radio-power", Band: b, Value: cur.Power[b]})
		} else if cur.Power[b] == "" && prev.Power[b] != "" {
			ops = append(ops, Op{Kind: "radio-power", Band: b, Value: "auto"})
		}
		if cur.Disabled[b] != prev.Disabled[b] {
			ops = append(ops, Op{Kind: "radio-disabled", Band: b, Value: fmt.Sprint(cur.Disabled[b])})
		}
	}
	names := map[string]bool{}
	for n := range cur.WLANs {
		names[n] = true
	}
	for n := range prev.WLANs {
		names[n] = true
	}
	ordered := make([]string, 0, len(names))
	for n := range names {
		ordered = append(ordered, n)
	}
	sort.Strings(ordered)
	for _, n := range ordered {
		p, had := prev.WLANs[n]
		c, has := cur.WLANs[n]
		switch {
		case has && !had:
			if c.Security != "none" && !strings.HasSuffix(c.Security, "-psk") || c.Security == "secured-or-unknown" {
				skipped = append(skipped, fmt.Sprintf("WLAN %q: security %q is not carried to Mist (only open, WPA2-PSK, WPA2/WPA3-PSK and WPA3-PSK are)", n, c.Security))
				continue
			}
			if len(c.Bands) == 0 {
				skipped = append(skipped, fmt.Sprintf("WLAN %q: no band could be derived (unknown parent radio)", n))
				continue
			}
			ops = append(ops, Op{Kind: "wlan-create", WLAN: c})
		case had && !has:
			ops = append(ops, Op{Kind: "wlan-remove", WLAN: p}) // gone from the controller
		case has && had:
			if c.Enabled != p.Enabled {
				k := "wlan-disable"
				if c.Enabled {
					k = "wlan-enable"
				}
				ops = append(ops, Op{Kind: k, WLAN: c})
			}
			if c.Hide != p.Hide {
				ops = append(ops, Op{Kind: "wlan-hide", WLAN: c})
			}
			if c.VLAN != p.VLAN {
				ops = append(ops, Op{Kind: "wlan-vlan", WLAN: c})
			}
			// A passphrase restored from disk is unknown (never persisted), so only a
			// KNOWN previous passphrase can differ.
			if c.Security != p.Security || (p.PSK != "" && c.PSK != p.PSK) {
				if strings.HasSuffix(c.Security, "-psk") {
					ops = append(ops, Op{Kind: "wlan-auth", WLAN: c})
				} else {
					skipped = append(skipped, fmt.Sprintf("WLAN %q: security changed to %q, which is not carried to Mist (a secured WLAN is never turned open)", n, c.Security))
				}
			}
			if strings.Join(c.Bands, ",") != strings.Join(p.Bands, ",") && len(c.Bands) > 0 {
				ops = append(ops, Op{Kind: "wlan-bands", WLAN: c})
			}
			// Only emit when both states carried the line, so restoring an older
			// persisted baseline never overwrites existing household WLAN settings.
			if p.IsolationKnown && c.IsolationKnown && c.Isolation != p.Isolation {
				ops = append(ops, Op{Kind: "wlan-isolation", WLAN: c})
			}
			if p.UAPSDKnown && c.UAPSDKnown && c.UAPSD != p.UAPSD {
				ops = append(ops, Op{Kind: "wlan-uapsd", WLAN: c})
			}
			if p.FastRoamKnown && c.FastRoamKnown && c.FastRoam != p.FastRoam {
				ops = append(ops, Op{Kind: "wlan-roam", WLAN: c})
			}
		}
	}
	return
}
