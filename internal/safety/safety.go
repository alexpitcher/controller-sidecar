// Package safety enforces the v1 read-only rule (AGENTS.md, docs/04).
//
// Two independent guards:
//   - ReadOnlyTransport: vendor HTTP clients cannot send anything but GET/HEAD.
//   - Classify: every controller-origin command maps to a Disposition that
//     can only be "acknowledge virtually" or "reject". There is deliberately
//     no disposition that performs a real-device write, so no input can
//     produce one.
package safety

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// ErrMutationBlocked is returned for any non-read vendor request.
var ErrMutationBlocked = errors.New("safety: mutating request blocked (v1 is read-only)")

type readOnlyTransport struct {
	next    http.RoundTripper
	session func(*http.Request) bool
	patch   func(*http.Request) bool
	del     func(*http.Request) bool
	put     func(*http.Request) bool
}

// Option adjusts ReadOnlyTransport.
type Option func(*readOnlyTransport)

// WithSessionPOST permits POST requests for which allow returns true, and
// nothing else. It exists solely because AOS-CX REST authenticates with
// POST .../login and ends sessions with POST .../logout (HPE developer docs,
// fetched 2026-11-13). Those create and destroy a login session; they do not
// change switch configuration. allow must be as narrow as possible (exact
// paths, no body); see aoscx.SessionPOSTAllowed. Every other method, and every
// other POST, stays blocked.
func WithSessionPOST(allow func(*http.Request) bool) Option {
	return func(t *readOnlyTransport) { t.session = allow }
}

// WithPATCH permits PATCH requests for which allow returns true, and nothing
// else (owner-approved write path, AGENTS.md "Write access"). allow must
// inspect the exact path and body; PUT, DELETE and other POSTs stay blocked.
func WithPATCH(allow func(*http.Request) bool) Option {
	return func(t *readOnlyTransport) { t.patch = allow }
}

// WithPUT permits PUT requests for which allow returns true, and nothing
// else (owner-approved AP write path, AGENTS.md "Write access", 2026-11-14).
// allow must inspect the exact method, path, query and body; PATCH, DELETE
// and other POSTs stay blocked. See mist.LEDPUTAllowed.
func WithPUT(allow func(*http.Request) bool) Option {
	return func(t *readOnlyTransport) { t.put = allow }
}

// WithDELETE permits DELETE requests for which allow returns true, and nothing
// else (owner-approved VLAN removal, 2026-12-06). allow must inspect the exact
// path.
func WithDELETE(allow func(*http.Request) bool) Option {
	return func(t *readOnlyTransport) { t.del = allow }
}

// ReadOnlyTransport wraps next so that only GET and HEAD can leave the
// process, plus whatever a WithSessionPOST predicate explicitly admits.
// POST/PUT/PATCH/DELETE are otherwise refused.
func ReadOnlyTransport(next http.RoundTripper, opts ...Option) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	t := readOnlyTransport{next: next}
	for _, o := range opts {
		o(&t)
	}
	return t
}

func (t readOnlyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		return t.next.RoundTrip(r)
	case http.MethodPost:
		if t.session != nil && t.session(r) {
			return t.next.RoundTrip(r)
		}
	case http.MethodPatch:
		if t.patch != nil && t.patch(r) {
			return t.next.RoundTrip(r)
		}
	case http.MethodPut:
		if t.put != nil && t.put(r) {
			return t.next.RoundTrip(r)
		}
	case http.MethodDelete:
		if t.del != nil && t.del(r) {
			return t.next.RoundTrip(r)
		}
	}
	// Host and path only: a query string can carry credentials (AOS-CX login
	// takes username/password as query parameters).
	return nil, fmt.Errorf("%w: %s %s%s", ErrMutationBlocked, r.Method, r.URL.Host, r.URL.Path)
}

// Disposition is what the sidecar does with a controller command.
type Disposition int

const (
	// AckVirtual: answer the controller as if done, touch nothing real.
	AckVirtual Disposition = iota
	// Reject: do not act or acknowledge as success; log loudly.
	Reject
)

func (d Disposition) String() string {
	if d == AckVirtual {
		return "ack-virtual"
	}
	return "reject"
}

// Class groups controller commands for logging by type (M0 gate).
type Class string

const (
	ClassKeepalive Class = "keepalive" // noop
	ClassConfig    Class = "config"    // setparam, setstate, cfgversion, authkey
	ClassLifecycle Class = "lifecycle" // upgrade, reboot, setdefault, set-adopt, provision
	ClassUnknown   Class = "unknown"
)

// Command names below are those handled by the pinned upstream emulator's
// inform session (jamesbraid/unifi-emu @5654231, inform/session.go);
// "provision" and "set-locate" are the other lifecycle-style requests named
// in docs/04 and are treated the same way. Anything else is Unknown.
var classes = map[string]Class{
	"noop":     ClassKeepalive,
	"setparam": ClassConfig, "setstate": ClassConfig,
	"cfgversion": ClassConfig, "authkey": ClassConfig,
	"upgrade": ClassLifecycle, "reboot": ClassLifecycle,
	"setdefault": ClassLifecycle, "set-adopt": ClassLifecycle,
	"provision": ClassLifecycle, "set-locate": ClassLifecycle,
	// Observed from a real 10.6.109 controller on 2026-12-06 (the read-only commission, docs/15):
	// the controller sends unset-locate after set-locate, and mesh-halt to an AP
	// when its uplink switch restarts. Both are virtual-only here.
	"unset-locate": ClassLifecycle, "mesh-halt": ClassLifecycle,
	// RF scan buttons (owner clicked Airtime Scan, 2026-12-07): answered from the AP's
	// own scanning radio data, nothing is sent to a real device.
	"quick-scan": ClassConfig, "spectrum-scan": ClassConfig,
	// Switch PoE cycle and AP station block/unblock/kick commands observed on 11.1.61 (2026-12-08).
	"power-cycle": ClassConfig, "block-sta": ClassConfig, "unblock-sta": ClassConfig, "kick-sta": ClassConfig,
}

// Decision is the guard's verdict. There is no field for a real write.
type Decision struct {
	Command     string
	Class       Class
	Disposition Disposition
}

// Classify never returns a disposition that touches a real device.
// Known commands (including lifecycle ones such as upgrade/reboot) are
// acknowledged virtually, against the synthetic identity only; whether a
// virtual ack avoids controller retry/provision loops is UNVERIFIED (docs/10,
// test M0). Unknown commands are rejected.
func Classify(command string) Decision {
	name := strings.ToLower(strings.TrimSpace(command))
	c, ok := classes[name]
	if !ok {
		return Decision{Command: name, Class: ClassUnknown, Disposition: Reject}
	}
	return Decision{Command: name, Class: c, Disposition: AckVirtual}
}
