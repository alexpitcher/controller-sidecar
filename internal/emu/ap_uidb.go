package emu

// Access-point facts the controller's own hardware database states for every
// AP model, applied by one generic step before persona_facts.json: Wi-Fi
// generation flags on the radio rows (features ax / be) and a minimum port
// count (numberOfPorts). Nothing here names a model.
//
// The data is a reduction of testdata/unifi/uidb-uap.json (the 11.1.61
// controller's uidb.json, captured by the lab pair, the lab-pair record); a test checks
// the embedded file is exactly that reduction. Regenerate with
// `go run ./cmd/controller-sidecar ap-uidb testdata/unifi/uidb-uap.json > internal/emu/ap_uidb.json`.

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

//go:embed ap_uidb.json
var apUIDBJSON []byte

// UIDBRadio is one radio's database facts. Gain and MaxPower are nil when the
// database does not state them (never zero-filled).
type UIDBRadio struct {
	Gain     *int `json:"gain,omitempty"`
	MaxPower *int `json:"max_power,omitempty"`
	MaxSpeed int  `json:"max_speed_mbps"`
}

// APUIDB is one AP model's database facts.
type APUIDB struct {
	SKU         string               `json:"sku"`
	AX          bool                 `json:"ax"`
	BE          bool                 `json:"be"`
	AC          bool                 `json:"ac"`
	Radios      map[string]UIDBRadio `json:"radios"`
	Ports       int                  `json:"ports"`
	MinFirmware string               `json:"min_firmware,omitempty"`
}

// RadioNames lists the radios the database gives the model, in band order.
func (e APUIDB) RadioNames() []string {
	var out []string
	for _, r := range []string{"ng", "na", "6e"} {
		if _, ok := e.Radios[r]; ok {
			out = append(out, r)
		}
	}
	return out
}

type apUIDBFile struct {
	Provenance map[string]any    `json:"_provenance"`
	Models     map[string]APUIDB `json:"models"`
}

// ReduceAPUIDB turns the full captured AP extract into the embedded reduction.
func ReduceAPUIDB(raw []byte) ([]byte, error) {
	var in struct {
		Prov    map[string]any `json:"_provenance"`
		Devices map[string]struct {
			Network struct {
				Model    string `json:"model"`
				Ports    int    `json:"numberOfPorts"`
				MinFW    string `json:"minimumFirmwareRequired"`
				Features struct {
					AX bool `json:"ax"`
					BE bool `json:"be"`
					AC bool `json:"ac"`
				} `json:"features"`
				Radios map[string]struct {
					Gain     *int `json:"gain"`
					MaxPower *int `json:"maxPower"`
					Speed    int  `json:"maxSpeedMegabitsPerSecond"`
				} `json:"radios"`
			} `json:"network"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	out := apUIDBFile{Provenance: map[string]any{}, Models: map[string]APUIDB{}}
	for _, k := range []string{"network_application_version", "source", "uidb_json_sha256", "uidb_version_field"} {
		if v, ok := in.Prov[k]; ok {
			out.Provenance[k] = v
		}
	}
	skus := make([]string, 0, len(in.Devices))
	for k := range in.Devices {
		skus = append(skus, k)
	}
	sort.Strings(skus)
	for _, sku := range skus {
		n := in.Devices[sku].Network
		if n.Model == "" {
			return nil, fmt.Errorf("emu: uidb entry %q has no model code", sku)
		}
		e := APUIDB{SKU: sku, AX: n.Features.AX, BE: n.Features.BE, AC: n.Features.AC, Ports: n.Ports, MinFirmware: n.MinFW, Radios: map[string]UIDBRadio{}}
		for r, v := range n.Radios {
			e.Radios[r] = UIDBRadio{Gain: v.Gain, MaxPower: v.MaxPower, MaxSpeed: v.Speed}
		}
		if prev, dup := out.Models[n.Model]; dup {
			if prev.AX != e.AX || prev.BE != e.BE || prev.Ports != e.Ports {
				return nil, fmt.Errorf("emu: uidb model %s appears twice with different facts (%s, %s)", n.Model, prev.SKU, sku)
			}
			continue
		}
		out.Models[n.Model] = e
	}
	return json.MarshalIndent(out, "", " ")
}

var (
	uidbOnce sync.Once
	uidbAll  apUIDBFile
)

func apUIDB() apUIDBFile {
	uidbOnce.Do(func() {
		if err := json.Unmarshal(apUIDBJSON, &uidbAll); err != nil {
			panic("emu: ap_uidb.json: " + err.Error())
		}
	})
	return uidbAll
}

// APUIDBFor returns the database facts for an AP model code.
func APUIDBFor(code string) (APUIDB, bool) {
	e, ok := apUIDB().Models[code]
	return e, ok
}

// APUIDBModels lists the model codes in the database reduction, sorted.
func APUIDBModels() []string {
	var out []string
	for k := range apUIDB().Models {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// applyUIDB lays the database's facts over a profile. It only ADDS: a flag the
// database states, and ports the profile lacks (never fewer ports than a
// profile already has: a profile can know a port the database does not list).
func (e APUIDB) apply(p ModelProfile) ModelProfile {
	p = e.addMissingRadios(p)
	for i := len(p.Ports); i < e.Ports; i++ {
		idx := i + 1
		// The database gives a count, not names: the profile's own naming rule
		// (eth0, eth1, ...) is followed, media GE. Unverified, see docs/27.
		p.Ports = append(append([]inform.Port(nil), p.Ports...), inform.Port{
			IfName: "eth" + strconv.Itoa(idx-1), Name: "eth" + strconv.Itoa(idx-1), PortIdx: idx, Media: "GE"})
	}
	if len(p.Radios) == 0 || (!e.AX && !e.BE) {
		return p
	}
	radios := append([]inform.Radio(nil), p.Radios...)
	for i := range radios {
		m := map[string]any{}
		for k, v := range radios[i].Extra {
			m[k] = v
		}
		if e.AX {
			m["is_11ax"] = true
		}
		if e.BE {
			m["is_11be"] = true
		}
		radios[i].Extra = m
	}
	p.Radios = radios
	return p
}

// perStreamMbps are the IEEE 802.11 PHY rates for ONE spatial stream at the
// width a model's database "max speed" is quoted at, short guard interval:
// 11n 40 MHz MCS7 = 150 (72.2 at 20 MHz), 11ac 80 MHz MCS9 = 433.3. The
// database's maxSpeed for an 11n or 11ac radio is streams x one of these, so
// the stream count is that quotient when it is a whole number. Anything else
// (11ax and 11be rates, vendor "turbo" rates) is NOT derived: those come from
// published specs in persona_facts.json.
func perStreamMbps(band string, ac bool) []float64 {
	switch band {
	case "ng":
		return []float64{150, 72.2}
	case "na":
		if ac {
			return []float64{433.3, 150, 72.2}
		}
		return []float64{150, 72.2}
	}
	return nil
}

// DerivedStreams returns the stream count the database's max speed implies for
// an 11n or 11ac radio, and false when it implies none (or the model is
// 11ax/11be, where the arithmetic is not trusted).
func (e APUIDB) DerivedStreams(band string) (int, bool) {
	r, ok := e.Radios[band]
	if !ok || e.AX || e.BE || r.MaxSpeed <= 0 {
		return 0, false
	}
	for _, rate := range perStreamMbps(band, e.AC) {
		q := float64(r.MaxSpeed) / rate
		n := float64(int(q + 0.5))
		if n >= 1 && n <= 8 && q-n < 0.02 && n-q < 0.02 {
			return int(n), true
		}
	}
	return 0, false
}

// bandDefaults are the operating widths the profiles carry for a radio.
var bandDefaults = map[string]struct{ name, ht string }{
	"ng": {"wifi-ng", "20"}, "na": {"wifi-na", "40"}, "6e": {"wifi-6e", "80"},
}

// addMissingRadios adds every radio the database lists that the profile lacks,
// with the streams the database speed implies (0 when it implies none: a
// persona fact must then supply it, and a test fails if none does), power and
// gain from the database, and defaults for the rest. A radio the profile
// already has is left alone, except that its stream count is corrected where
// the database speed implies a different whole number for an 11n/11ac radio.
func (e APUIDB) addMissingRadios(p ModelProfile) ModelProfile {
	have := map[string]int{}
	for i, r := range p.Radios {
		have[r.Radio] = i
	}
	radios := append([]inform.Radio(nil), p.Radios...)
	for i := range radios {
		if n, ok := e.DerivedStreams(radios[i].Radio); ok && radios[i].NSS != n {
			radios[i].NSS = n
		}
	}
	for _, band := range e.RadioNames() {
		if _, ok := have[band]; ok {
			continue
		}
		u := e.Radios[band]
		d := bandDefaults[band]
		r := inform.Radio{Name: d.name, Radio: band, HT: d.ht, MinTxPower: 5, Channel: defaultChannel(band)}
		if n, ok := e.DerivedStreams(band); ok {
			r.NSS = n
		}
		switch {
		case u.MaxPower != nil:
			r.MaxTxPower = *u.MaxPower
		default:
			// The database gives no power for this radio: use the other radio's, which
			// is a stand-in, not a measurement (docs/27).
			for _, o := range radios {
				if o.MaxTxPower > 0 {
					r.MaxTxPower = o.MaxTxPower
					break
				}
			}
		}
		if u.Gain != nil {
			r.AntennaGain = *u.Gain
		}
		radios = append(radios, r)
	}
	// Keep the controller's order: ng, na, 6e.
	order := map[string]int{"ng": 0, "na": 1, "6e": 2}
	sort.SliceStable(radios, func(i, j int) bool { return order[radios[i].Radio] < order[radios[j].Radio] })
	p.Radios = radios
	return p
}

// NewProfile builds a profile for a database AP model the profile source never
// listed. Everything in it comes from the database or is a stated default; it
// has never been adopted (docs/27).
func (e APUIDB) NewProfile(code string) ModelProfile {
	display := e.SKU
	if i := strings.Index(display, " ("); i > 0 {
		display = display[:i]
	}
	p := ModelProfile{Model: code, ModelDisplay: display, Type: "uap", Version: e.MinFirmware,
		Ports: []PortSpec{{IfName: "eth0", Name: "eth0", PortIdx: 1, Media: "GE", IsUplink: true}}}
	return e.apply(p)
}
