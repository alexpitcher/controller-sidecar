package hp1910

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// Product is one 24-port HP 1910 model and its documented front panel.
//
// Sources (docs/SOURCES.md, "HP 1910"): an HPE product comparison export for
// the 1900/1905/1910 family supplied by the maintainer, for all five; the HPE
// OfficeConnect 1910 Switch Series QuickSpecs, read in full, agrees with it
// for JG538A and JG539A. JE007A and JE008A are IEEE 802.3af PoE, not PoE+.
type Product struct {
	Number string // HPE product number
	Name   string
	// Access is the count of RJ-45 access ports and AccessSpeeds what they run at.
	Access       int
	AccessSpeeds []int64
	// Uplinks is the count of SFP or dual-personality ports and UplinkSpeeds theirs.
	Uplinks      int
	UplinkSpeeds []int64
	// PoE says whether the model powers devices.
	PoE bool
	// NoCLI marks a model with no command line at all: it can only be read.
	NoCLI bool
}

var products = map[string]Product{
	"JG538A": {Number: "JG538A", Name: "HP 1910-24 Switch", Access: 24, AccessSpeeds: []int64{10, 100}, Uplinks: 2, UplinkSpeeds: []int64{10, 100, 1000}},
	"JG539A": {Number: "JG539A", Name: "HP 1910-24-PoE+ Switch", Access: 24, AccessSpeeds: []int64{10, 100}, Uplinks: 2, UplinkSpeeds: []int64{10, 100, 1000}, PoE: true},
	"JE006A": {Number: "JE006A", Name: "HP 1910-24G Switch", Access: 24, AccessSpeeds: []int64{10, 100, 1000}, Uplinks: 4, UplinkSpeeds: []int64{1000}},
	"JE007A": {Number: "JE007A", Name: "HP 1910-24G-PoE (365W) Switch", Access: 24, AccessSpeeds: []int64{10, 100, 1000}, Uplinks: 4, UplinkSpeeds: []int64{1000}, PoE: true},
	// Not a 1910: the HPE OfficeConnect 1820-8G, a web-managed switch whose
	// QuickSpecs list SNMP v1/v2c and no command line. It is here because the
	// maintainer has one, so the SNMP reader can be run against real hardware.
	// The QuickSpecs list no MIBs: what its agent answers is not documented.
	"J9979A": {Number: "J9979A", Name: "HPE OfficeConnect 1820 8G Switch", Access: 8, AccessSpeeds: []int64{10, 100, 1000}, NoCLI: true},
	// Not 1910s either: two HPE Networking Comware (CW) switches a lab has, the
	// nearest thing to a 1910 the project can touch. Front panels from HPE's
	// QuickSpecs for the CW 2050 and CW 2150 series (docs/SOURCES.md 52). Added
	// so the reader can be pointed at them; what their agents answer, and
	// whether they belong in this connector at all, is being found out (docs/31).
	"S6X71A": {Number: "S6X71A", Name: "HPE Networking CW 2050 48G PoE+ 4SFP 410W Switch", Access: 48, AccessSpeeds: []int64{10, 100, 1000}, Uplinks: 4, UplinkSpeeds: []int64{1000, 2500}, PoE: true},
	"S6X52A": {Number: "S6X52A", Name: "HPE Networking CW 2150 48G 4SFP+ Switch", Access: 48, AccessSpeeds: []int64{10, 100, 1000}, Uplinks: 4, UplinkSpeeds: []int64{1000, 10000}},
	"JE008A": {Number: "JE008A", Name: "HP 1910-24G-PoE (170W) Switch", Access: 24, AccessSpeeds: []int64{10, 100, 1000}, Uplinks: 4, UplinkSpeeds: []int64{1000}, PoE: true},
}

// Products lists the supported product numbers, sorted.
func Products() []string {
	var out []string
	for k := range products {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// LookupProduct finds a supported model by product number (any case).
func LookupProduct(number string) (Product, bool) {
	p, ok := products[strings.ToUpper(strings.TrimSpace(number))]
	return p, ok
}

// J-numbers (JE006A, J9979A) and the newer S-numbers (S6X71A).
var productNumberRE = regexp.MustCompile(`\b(?:J(?:[A-Z][0-9]{3}|[0-9]{4})|S[0-9][A-Z][0-9]{2})[A-Z]\b`)

// productNumbersIn returns every HPE-style product number in a string the
// device reported, in order.
func productNumbersIn(s string) []string {
	return productNumberRE.FindAllString(strings.ToUpper(s), -1)
}

// layout turns the device's own Ethernet interfaces (in ifIndex order) into
// the port layout. The count must be the documented one: a device with more or
// fewer Ethernet interfaces than the model's front panel is refused rather
// than mapped by guesswork.
//
// Assumption, not verified on hardware: ifIndex order follows the front panel,
// access ports first and the SFP / dual-personality ports last.
func (p Product) layout(names []string) ([]model.PortSpec, error) {
	if len(names) != p.Access+p.Uplinks {
		return nil, fmt.Errorf("%w: %s %s has %d access + %d uplink ports, but the device reports %d Ethernet interfaces", ErrLayoutMismatch, p.Name, p.Number, p.Access, p.Uplinks, len(names))
	}
	out := make([]model.PortSpec, len(names))
	for i, n := range names {
		kind, speeds := model.KindAccess, p.AccessSpeeds
		if i >= p.Access {
			kind, speeds = model.KindUplink, p.UplinkSpeeds
		}
		out[i] = model.PortSpec{NativeID: n, Kind: kind, CapableMbps: speeds[len(speeds)-1], SpeedsMbps: append([]int64(nil), speeds...)}
	}
	return out, nil
}
