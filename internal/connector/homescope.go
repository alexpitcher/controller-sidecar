package connector

import "regexp"

// The write-scope values that are policy, not transport (AGENTS.md "Write
// access"). They live here, below both the guard (internal/writeguard) and
// every vendor transport, so the two share one definition and the guard
// imports no vendor.

// TestVLANMin and TestVLANMax bound the VLANs this project may create or
// delete by default; VLANPrefix starts the name of every VLAN it creates.
const (
	TestVLANMin = 3900
	TestVLANMax = 3999
	VLANPrefix  = "hpen-"
)

// VLANInRange reports whether id is in the project's reserved range.
func VLANInRange(id int) bool { return id >= TestVLANMin && id <= TestVLANMax }

// HomeDeniedPorts are never writable in the home scope: the single real uplink
// and the LAG members (owner records, docs/10 §7). A wrong write there takes
// the production network or the management path down. The names are those of
// the home switch (1/1/N).
var HomeDeniedPorts = map[string]bool{"1/1/25": true, "1/1/26": true, "1/1/27": true, "1/1/28": true}

var homeWritablePort = regexp.MustCompile(`^1/1/([1-9]|1[0-9]|2[0-4])$`) // physical access ports of member 1

// HomeScope is the narrow default the guard falls back to when a policy names
// no scope: ports 1/1/1-24, VLANs 3900-3999, never 1/1/25-28.
func HomeScope() Scope { return HomeScopeWith(nil) }

// HomeScopeWith adds the site's configured uplink ports (personas.switch.uplink_ports)
// to the ports that are never writable, whatever number they have.
func HomeScopeWith(uplinks []string) Scope {
	deny := map[string]bool{}
	for _, u := range uplinks {
		deny[u] = true
	}
	return Scope{
		VLANMin: TestVLANMin, VLANMax: TestVLANMax,
		Writable: func(p string) bool { return homeWritablePort.MatchString(p) },
		Denied:   func(p string) bool { return HomeDeniedPorts[p] || deny[p] },
	}
}
