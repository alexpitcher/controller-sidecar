package main

import (
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

// The write scope of the built-in AOS-CX path, value by value, for the home,
// production and lab cases (issue #7, before step 3 moves how it is built).
// The expectations below are written out as data, not computed from the code
// under test. Every builder in cxScopeBuilders must produce them: today there
// is one, the built-in path; the step that registers AOS-CX through the
// connector registry adds its own, and this test then proves the two equal.

type cxScopeBuilder func(cfg *config.Config, set *aoscx.UplinkSet, lab bool) (connector.Scope, writeguard.Policy)

var cxScopeBuilders = map[string]cxScopeBuilder{
	"built-in (aoscx_builtin.go)": func(cfg *config.Config, set *aoscx.UplinkSet, lab bool) (connector.Scope, writeguard.Policy) {
		sc := cxScopeFor(cfg, set, lab)
		return sc, cxPolicyFor(sc, lab)
	},
}

// portRange is 1/1/lo .. 1/1/hi.
func portRange(lo, hi int) map[string]bool {
	m := map[string]bool{}
	for i := lo; i <= hi; i++ {
		m[fmt.Sprintf("1/1/%d", i)] = true
	}
	return m
}

func portSet(ports ...string) map[string]bool {
	m := map[string]bool{}
	for _, p := range ports {
		m[p] = true
	}
	return m
}

func minus(a map[string]bool, drop ...string) map[string]bool {
	m := map[string]bool{}
	for k := range a {
		m[k] = true
	}
	for _, d := range drop {
		delete(m, d)
	}
	return m
}

// cxPortUniverse is every name the scope is asked about: all of 1/1/0-100 and
// names that must never be writable under any scope.
func cxPortUniverse() []string {
	var out []string
	for i := 0; i <= 100; i++ {
		out = append(out, fmt.Sprintf("1/1/%d", i))
	}
	return append(out, "", "lag1", "lag256", "1/2/1", "2/1/1", "1/1/5 ", " 1/1/5", "1/1/05", "1/1/5:1", "vlan10", "mgmt")
}

type cxScopeWant struct {
	vlanMin, vlanMax int
	reserved, member []int           // exact contents of Scope.Reserved and Scope.Member
	hasReady, ready  bool            // whether Scope.Ready is set, and what it returns
	writable         map[string]bool // Scope.Writable
	denied           map[string]bool // Scope.Denied
	policyPorts      map[string]bool // ports the guard's policy admits a write on
	vlanOK           [][2]int        // inclusive ranges where Scope.VLANOK is true
	portVLANOK       [][2]int        // inclusive ranges where Scope.PortVLANOK is true
}

func inRanges(v int, rs [][2]int) bool {
	for _, r := range rs {
		if v >= r[0] && v <= r[1] {
			return true
		}
	}
	return false
}

func keys(m map[int]bool) []int {
	var out []int
	for k, v := range m {
		if v {
			out = append(out, k)
		}
	}
	sort.Ints(out)
	return out
}

func TestCXScopeValues(t *testing.T) {
	hard := []string{"1/1/25", "1/1/26", "1/1/27", "1/1/28"}
	home := func(uplinks ...string) *config.Config {
		c := &config.Config{}
		c.Personas.Switch.UplinkPorts = uplinks
		return c
	}
	production := func(mgmt []int, uplinks ...string) *config.Config {
		c := home(uplinks...)
		c.Mode = "production"
		c.Personas.Switch.ManagementVLANs = mgmt
		return c
	}
	labOwned := func(mgmt []int, uplinks ...string) *config.Config {
		c := home(uplinks...)
		c.LabOwned.CXSerial = "SERIAL-PIN"
		c.LabOwned.CXMgmtVLANs = mgmt
		return c
	}
	type learn struct {
		ports   []string
		learned bool
	}
	for _, tc := range []struct {
		name  string
		cfg   *config.Config
		lab   bool
		learn *learn // what uplink learning reported after the start, if anything
		want  cxScopeWant
	}{
		{
			name: "home, no uplinks configured",
			cfg:  home(),
			want: cxScopeWant{
				vlanMin: 3900, vlanMax: 3999,
				writable:    portRange(1, 24),
				denied:      portSet(hard...),
				policyPorts: portRange(2, 24),
				vlanOK:      [][2]int{{3900, 3999}},
				portVLANOK:  [][2]int{{3900, 3999}},
			},
		},
		{
			name:  "home, uplink 1/1/23 configured, 1/1/7 learned later",
			cfg:   home("1/1/23"),
			learn: &learn{[]string{"1/1/23", "1/1/7"}, true},
			want: cxScopeWant{
				vlanMin: 3900, vlanMax: 3999,
				writable:    portRange(1, 24),
				denied:      portSet(append(hard, "1/1/23", "1/1/7")...),
				policyPorts: minus(portRange(2, 24), "1/1/23", "1/1/7"),
				vlanOK:      [][2]int{{3900, 3999}},
				portVLANOK:  [][2]int{{3900, 3999}},
			},
		},
		{
			name: "production, management VLAN 10, way out not learned yet: held",
			cfg:  production([]int{10}),
			want: cxScopeWant{
				vlanMin: 2, vlanMax: 4094, reserved: []int{1, 10}, member: []int{10},
				hasReady: true, ready: false,
				writable:    portRange(1, 24),
				denied:      portSet(hard...),
				policyPorts: portSet(), // nothing is written until the port facing this host is known
				vlanOK:      [][2]int{{2, 9}, {11, 4094}},
				portVLANOK:  [][2]int{{2, 4094}},
			},
		},
		{
			name:  "production, management VLAN 10, way out learned as 1/1/24",
			cfg:   production([]int{10}),
			learn: &learn{[]string{"1/1/24"}, true},
			want: cxScopeWant{
				vlanMin: 2, vlanMax: 4094, reserved: []int{1, 10}, member: []int{10},
				hasReady: true, ready: true,
				writable:    portRange(1, 24),
				denied:      portSet(append(hard, "1/1/24")...),
				policyPorts: portRange(2, 23),
				vlanOK:      [][2]int{{2, 9}, {11, 4094}},
				portVLANOK:  [][2]int{{2, 4094}},
			},
		},
		{
			name: "production, no management VLAN, uplink 1/1/24 configured: ready from the start",
			cfg:  production(nil, "1/1/24"),
			want: cxScopeWant{
				vlanMin: 2, vlanMax: 4094, reserved: []int{1},
				hasReady: true, ready: true,
				writable:    portRange(1, 24),
				denied:      portSet(append(hard, "1/1/24")...),
				policyPorts: portRange(2, 23),
				vlanOK:      [][2]int{{2, 4094}},
				portVLANOK:  [][2]int{{2, 4094}},
			},
		},
		{
			name: "lab-owned, management VLAN 99, way out not learned yet: held",
			cfg:  labOwned([]int{99}),
			lab:  true,
			want: cxScopeWant{
				vlanMin: 2, vlanMax: 4094, reserved: []int{1, 99},
				hasReady: true, ready: false,
				writable:    portRange(1, 99),
				denied:      portSet(),
				policyPorts: portSet(),
				vlanOK:      [][2]int{{2, 98}, {100, 4094}},
				portVLANOK:  [][2]int{{2, 98}, {100, 4094}},
			},
		},
		{
			name: "lab-owned, management VLAN 99, uplink 1/1/49 configured",
			cfg:  labOwned([]int{99}, "1/1/49"),
			lab:  true,
			want: cxScopeWant{
				vlanMin: 2, vlanMax: 4094, reserved: []int{1, 99},
				hasReady: true, ready: true,
				writable: portRange(1, 99),
				// the lab scope has no built-in never-write ports: only what is
				// configured or learned is refused, 1/1/25-28 included
				denied:      portSet("1/1/49"),
				policyPorts: minus(portRange(1, 99), "1/1/49"),
				vlanOK:      [][2]int{{2, 98}, {100, 4094}},
				portVLANOK:  [][2]int{{2, 98}, {100, 4094}},
			},
		},
	} {
		for bname, build := range cxScopeBuilders {
			t.Run(tc.name+" / "+bname, func(t *testing.T) {
				set := cxUplinkSet(tc.cfg)
				sc, pol := build(tc.cfg, set, tc.lab)
				if tc.learn != nil {
					set.Replace(tc.learn.ports, tc.learn.learned) // the scope follows the set it was built on
				}
				w := tc.want
				if sc.VLANMin != w.vlanMin || sc.VLANMax != w.vlanMax {
					t.Errorf("VLAN range %d-%d, want %d-%d", sc.VLANMin, sc.VLANMax, w.vlanMin, w.vlanMax)
				}
				if got := fmt.Sprint(keys(sc.Reserved)); got != fmt.Sprint(append([]int{}, w.reserved...)) {
					t.Errorf("Reserved %s, want %v", got, w.reserved)
				}
				if got := fmt.Sprint(keys(sc.Member)); got != fmt.Sprint(append([]int{}, w.member...)) {
					t.Errorf("Member %s, want %v", got, w.member)
				}
				if (sc.Ready != nil) != w.hasReady {
					t.Fatalf("Ready set: %v, want %v", sc.Ready != nil, w.hasReady)
				}
				if sc.Ready != nil && sc.Ready() != w.ready {
					t.Errorf("Ready() = %v, want %v", sc.Ready(), w.ready)
				}
				for _, p := range cxPortUniverse() {
					if got := sc.Writable(p); got != w.writable[p] {
						t.Errorf("Writable(%q) = %v, want %v", p, got, w.writable[p])
					}
					if got := sc.Denied(p); got != w.denied[p] {
						t.Errorf("Denied(%q) = %v, want %v", p, got, w.denied[p])
					}
					admits := pol.Validate(writeguard.Op{Port: p, Kind: writeguard.KindAdmin, Value: "down"}) == nil
					if admits != w.policyPorts[p] {
						t.Errorf("the policy admits a write on %q: %v, want %v", p, admits, w.policyPorts[p])
					}
					// PortOK is what managed mode asks before touching an uplink candidate
					wantOK := (!w.hasReady || w.ready) && w.writable[p] && !w.denied[p]
					if got := sc.PortOK(p); got != wantOK {
						t.Errorf("PortOK(%q) = %v, want %v", p, got, wantOK)
					}
				}
				var anyPort string
				for p := range w.policyPorts {
					anyPort = p
					break
				}
				for v := -1; v <= 4096; v++ {
					if got := sc.VLANOK(v); got != inRanges(v, w.vlanOK) {
						t.Errorf("VLANOK(%d) = %v, want %v", v, got, !got)
					}
					if got := sc.PortVLANOK(v); got != inRanges(v, w.portVLANOK) {
						t.Errorf("PortVLANOK(%d) = %v, want %v", v, got, !got)
					}
					// and the same through the guard's own checks
					if got := pol.ValidateVLAN(writeguard.VLANOp{Action: "delete", ID: v}) == nil; got != inRanges(v, w.vlanOK) {
						t.Errorf("the policy admits deleting VLAN %d: %v, want %v", v, got, !got)
					}
					if anyPort != "" {
						got := pol.ValidatePortVLAN(writeguard.PortVLANOp{Port: anyPort, Mode: "access", VLAN: v}) == nil
						if got != inRanges(v, w.portVLANOK) {
							t.Errorf("the policy admits VLAN %d on %s: %v, want %v", v, anyPort, got, !got)
						}
					}
				}
			})
		}
	}
}

// cx-write builds its policy on its own (cx_write.go, the built-in path): the
// narrow home policy with the configured uplinks, optionally one extra port.
func TestCXWritePolicyValues(t *testing.T) {
	admitted := func(pol writeguard.Policy) map[string]bool {
		m := map[string]bool{}
		for _, p := range cxPortUniverse() {
			if pol.Validate(writeguard.Op{Port: p, Kind: writeguard.KindAdmin, Value: "down"}) == nil {
				m[p] = true
			}
		}
		return m
	}
	same := func(t *testing.T, got, want map[string]bool) {
		t.Helper()
		for _, p := range cxPortUniverse() {
			if got[p] != want[p] {
				t.Errorf("the policy admits a write on %q: %v, want %v", p, got[p], want[p])
			}
		}
	}
	t.Run("no -allow-port", func(t *testing.T) {
		same(t, admitted(writeguard.HomePolicy([]string{"1/1/23"})), minus(portRange(2, 24), "1/1/23"))
	})
	t.Run("-allow-port 1/1/25 is still refused", func(t *testing.T) {
		same(t, admitted(writeguard.HomePolicy(nil).WithPort("1/1/25")), portRange(2, 24))
	})
	t.Run("-allow-port 1/1/1", func(t *testing.T) {
		// the added port is admitted; the configured uplink 1/1/23 stays refused by
		// the guard itself (WithPort keeps the scope), and by the transport as the
		// second layer (TestCXWriteTransportStillRefusesAConfiguredUplink)
		same(t, admitted(writeguard.HomePolicy([]string{"1/1/23"}).WithPort("1/1/1")), minus(portRange(1, 24), "1/1/23"))
	})
}

// The session cx-write opens carries HomeScopeWith(the configured uplinks)
// (newAOSCXSessionW), so the transport refuses a configured uplink whatever
// the guard's policy says.
func TestCXWriteTransportStillRefusesAConfiguredUplink(t *testing.T) {
	allowed := aoscx.WritePATCHAllowedIn("v10.13", aoscx.HomeScopeWith([]string{"1/1/23"}))
	patch := func(port string) bool {
		r, err := http.NewRequest(http.MethodPatch, "https://switch.invalid/rest/v10.13/system/interfaces/"+url.PathEscape(port), strings.NewReader(`{"admin":"down"}`))
		if err != nil {
			t.Fatal(err)
		}
		return allowed(r)
	}
	if !patch("1/1/5") {
		t.Fatal("control: an ordinary access port must be admitted by the transport")
	}
	for _, p := range []string{"1/1/23", "1/1/25", "1/1/28"} {
		if patch(p) {
			t.Errorf("the transport admits a PATCH on %s", p)
		}
	}
}
