package central

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
)

// WriteScope is the whole of what a writing client may send besides GET and
// the token request (new Central only; docs/37, "Writes"). It names ONE
// device, by its own scope id in Central's configuration hierarchy, and the
// name prefixes of the profiles this project creates there.
//
// A request is admitted only when all of this holds; anything else is refused
// by the transport before it leaves the process:
//
//   - the method is POST (create) or DELETE;
//   - the path is one profile of the three kinds the writers use:
//     /network-config/v1alpha1/{radios|ap-system|wlan-ssids}/{name};
//   - the query is exactly object-type=LOCAL, scope-id=<this device>,
//     device-function=CAMPUS_AP. Without them Central would create or delete a
//     LIBRARY profile (HPE: "the profile will default to being created and
//     stored at the Library Level"), and another scope id would reach other
//     devices;
//   - the profile's name starts with ProfilePrefix (radios, ap-system) or
//     WLANPrefix (wlan-ssids), so a profile somebody else made, at any scope,
//     can never be replaced or deleted: an existing network is out of reach.
type WriteScope struct {
	ScopeID       string // the device's scopeId (GET /network-monitoring/v1/device-inventory)
	ProfilePrefix string // "sidecar-" when empty
	WLANPrefix    string // the test SSID prefix; no network write without it

	host string
}

var (
	scopeIDOK     = regexp.MustCompile(`^[0-9]{1,12}$`)
	profilePathRe = regexp.MustCompile(`^/network-config/v1alpha1/(radios|ap-system|wlan-ssids)/([A-Za-z0-9][A-Za-z0-9_.-]{0,63})$`)
	prefixOK      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{2,31}$`)
)

// DefaultProfilePrefix names the radio and system profiles this project creates.
const DefaultProfilePrefix = "sidecar-"

func (w *WriteScope) check() error {
	if !scopeIDOK.MatchString(w.ScopeID) {
		return errors.New("central: the write scope must be one device's scope id (digits)")
	}
	if w.ProfilePrefix == "" {
		w.ProfilePrefix = DefaultProfilePrefix
	}
	if !prefixOK.MatchString(w.ProfilePrefix) || (w.WLANPrefix != "" && !prefixOK.MatchString(w.WLANPrefix)) {
		return errors.New("central: a profile name prefix must be 3 to 32 letters, digits, '_', '.' or '-'")
	}
	return nil
}

// allowed reports whether one request is inside the scope.
func (w *WriteScope) allowed(r *http.Request) bool {
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		return false
	}
	if w.host == "" || r.URL.Host != w.host {
		return false
	}
	m := profilePathRe.FindStringSubmatch(r.URL.Path)
	if m == nil {
		return false
	}
	q := r.URL.Query()
	if len(q) != 3 || len(q["object-type"]) != 1 || len(q["scope-id"]) != 1 || len(q["device-function"]) != 1 {
		return false
	}
	if q.Get("object-type") != "LOCAL" || q.Get("scope-id") != w.ScopeID || q.Get("device-function") != "CAMPUS_AP" {
		return false
	}
	prefix := w.ProfilePrefix
	if m[1] == "wlan-ssids" {
		prefix = w.WLANPrefix
	}
	return prefix != "" && strings.HasPrefix(m[2], prefix) && len(m[2]) > len(prefix)
}
