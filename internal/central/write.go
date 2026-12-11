package central

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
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

// ---- the writers (new Central only) ----
//
// Everything written is a LOCAL profile at the one device's own scope, under
// a name of this project's, created with POST and removed with DELETE. A
// change to a profile that already exists is a DELETE followed by a POST: the
// transport admits no other method, so a profile somebody else made can never
// be modified. NOT VERIFIED (docs/37): that Central accepts these profile
// kinds at device scope, how such a profile combines with what the device
// inherits, and the exact request and reply bodies.
//
// The guard (internal/writeguard) owns policy, audit, backup, read-back and
// revert; these types are transport.

// Writers are the write transports of one access point.
type Writers struct {
	c      *Client
	serial string
	scope  WriteScope
}

// NewWriters builds the writers on a client that carries a write scope.
func NewWriters(c *Client, serial string) (*Writers, error) {
	if c == nil || c.write == nil {
		return nil, errors.New("central: this client has no write scope: it is read-only")
	}
	if err := CheckSerial(serial); err != nil {
		return nil, err
	}
	return &Writers{c: c, serial: serial, scope: *c.write}, nil
}

// DeviceScopeID reads the device's own scope id from Central's inventory
// (GET /network-monitoring/v1/device-inventory, docs/SOURCES.md 64). It fails
// unless Central lists exactly one access point with this serial number.
func DeviceScopeID(ctx context.Context, c *Client, serial string) (string, error) {
	if err := CheckSerial(serial); err != nil {
		return "", err
	}
	if c.api != APINew {
		return "", errors.New("central: a device scope exists in new Central only")
	}
	type item struct {
		Serial  text `json:"serialNumber"`
		Type    text `json:"deviceType"`
		ScopeID text `json:"scopeId"`
	}
	items, _, err := pagedNew[item](ctx, c, "device inventory", "/network-monitoring/v1/device-inventory",
		url.Values{"filter": {"serialNumber eq '" + serial + "'"}})
	if err != nil {
		return "", err
	}
	found := ""
	n := 0
	for _, it := range items {
		if !strings.EqualFold(string(it.Serial), serial) {
			continue
		}
		n++
		if !strings.EqualFold(string(it.Type), "ACCESS_POINT") {
			return "", errors.New("central: the device with this serial number is not an access point: nothing is written")
		}
		found = string(it.ScopeID)
	}
	if n != 1 || !scopeIDOK.MatchString(found) {
		return "", errors.New("central: Central's inventory does not give exactly one scope id for this access point: nothing is written")
	}
	return found, nil
}

func (w *Writers) query() url.Values {
	return url.Values{"object-type": {"LOCAL"}, "scope-id": {w.scope.ScopeID}, "device-function": {"CAMPUS_AP"}}
}

func profilePath(kind, name string) string { return "/network-config/v1alpha1/" + kind + "/" + name }

// readLocal reads this device's own profile of a kind and name; exists is
// false when Central has none (HTTP 404).
func (w *Writers) readLocal(ctx context.Context, kind, name string) (body map[string]any, raw json.RawMessage, exists bool, err error) {
	q := w.query()
	q.Set("view-type", "LOCAL")
	data, err := w.c.do(ctx, "read "+kind+" profile", http.MethodGet, profilePath(kind, name), q, nil)
	if errors.Is(err, ErrNotFound) {
		return nil, json.RawMessage("null"), false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	if json.Unmarshal(data, &body) != nil || body == nil {
		return nil, nil, false, fmt.Errorf("central: the %s profile's reply (%d bytes) is not a JSON object", kind, len(data))
	}
	return body, json.RawMessage(data), true, nil
}

// blocked wraps a refusal made here, before anything is sent, so the guard
// knows nothing changed.
func blocked(format string, a ...any) error {
	return fmt.Errorf("central: %w: "+format, append([]any{safety.ErrMutationBlocked}, a...)...)
}

func (w *Writers) create(ctx context.Context, kind, name string, body map[string]any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return errors.New("central: the profile cannot be encoded")
	}
	_, err = w.c.do(ctx, "create "+kind+" profile", http.MethodPost, profilePath(kind, name), w.query(), b)
	return err
}

func (w *Writers) remove(ctx context.Context, kind, name string) error {
	_, err := w.c.do(ctx, "delete "+kind+" profile", http.MethodDelete, profilePath(kind, name), w.query(), nil)
	return err
}

// replace makes the device's own profile exactly body: the existing one, if
// any, is deleted and the new one created; nil body means none.
func (w *Writers) replace(ctx context.Context, kind, name string, exists bool, body map[string]any) error {
	if exists {
		if err := w.remove(ctx, kind, name); err != nil {
			return err
		}
	}
	if body == nil {
		return nil
	}
	return w.create(ctx, kind, name, body)
}

// planLine is one request an operation would send, for a dry run: the method
// and path with its query, the object, the value before and after, and how it
// is put back.
func (w *Writers) planLine(method, kind, name, before, after, revert string) string {
	return fmt.Sprintf("%s %s?%s | object: the access point's own (device-scope) %s profile %q | before: %s | after: %s | put back: %s",
		method, profilePath(kind, name), encodeQuery(w.query()), kind, name, before, after, revert)
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// ---- LED ----

// LEDWriter writes the access point's LED as an ap-system profile of its own
// ("led": true|false) at device scope. It implements connector.LEDWriter.
type LEDWriter struct{ W *Writers }

func (l LEDWriter) name() string { return l.W.scope.ProfilePrefix + "led" }
func (LEDWriter) Vendor() string { return VendorAP }
func ledOf(b map[string]any) *bool {
	v, ok := b["led"].(bool)
	if !ok {
		return nil
	}
	return &v
}

func (l LEDWriter) ReadLED(ctx context.Context) (connector.LEDState, error) {
	body, raw, exists, err := l.W.readLocal(ctx, "ap-system", l.name())
	if err != nil {
		return connector.LEDState{}, err
	}
	st := connector.LEDState{Explicit: exists, Undoable: true, Saved: map[string]json.RawMessage{"profile": raw}}
	st.Describe = "no device-scope LED profile of this project (the access point's LED is whatever it inherits)"
	if exists {
		st.On = ledOf(body)
		st.Describe = "device-scope ap-system profile " + l.name() + ": led not set"
		if st.On != nil {
			st.Describe = fmt.Sprintf("device-scope ap-system profile %s: led=%v", l.name(), *st.On)
		}
	}
	st.Snapshot, _ = json.Marshal(map[string]any{"kind": "ap-system", "name": l.name(), "scope_id": l.W.scope.ScopeID, "device_scope_profile": raw})
	return st, nil
}

func (l LEDWriter) WriteLED(ctx context.Context, on bool) error {
	_, _, exists, err := l.W.readLocal(ctx, "ap-system", l.name())
	if err != nil {
		return err
	}
	return l.W.replace(ctx, "ap-system", l.name(), exists, map[string]any{"name": l.name(), "led": on})
}

// OthersChanged: the profile holds only its name and "led"; anything else
// that differs between two reads was not this write.
func (LEDWriter) OthersChanged(before, after connector.LEDState) []string {
	return otherKeys(before.Saved["profile"], after.Saved["profile"], "led", "name")
}

func otherKeys(a, b json.RawMessage, ours ...string) []string {
	var x, y map[string]any
	json.Unmarshal(a, &x)
	json.Unmarshal(b, &y)
	skip := map[string]bool{}
	for _, k := range ours {
		skip[k] = true
	}
	seen := map[string]bool{}
	var out []string
	for _, m := range []map[string]any{x, y} {
		for k := range m {
			if !skip[k] && !seen[k] && !sameJSON(x[k], y[k]) {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
}

func (LEDWriter) SameLED(a, b connector.LEDState) bool {
	var x, y any
	json.Unmarshal(a.Saved["profile"], &x)
	json.Unmarshal(b.Saved["profile"], &y)
	return sameJSON(x, y)
}

// RestoreLED makes the device's own LED profile what it was: removed when
// there was none (the access point inherits again), recreated as it was
// otherwise. Read back.
func (l LEDWriter) RestoreLED(ctx context.Context, before connector.LEDState) (bool, error) {
	var want map[string]any
	if err := json.Unmarshal(before.Saved["profile"], &want); err != nil {
		return false, errors.New("central: the saved LED state cannot be read; nothing was sent")
	}
	_, _, exists, err := l.W.readLocal(ctx, "ap-system", l.name())
	if err != nil {
		return false, err
	}
	if err := l.W.replace(ctx, "ap-system", l.name(), exists, want); err != nil {
		return false, err
	}
	got, err := l.ReadLED(ctx)
	if err != nil {
		return false, err
	}
	if !l.SameLED(before, got) {
		return false, fmt.Errorf("central: the LED profile after the restore is not what it was: %w", connector.ErrReadBackMismatch)
	}
	return false, nil
}

// LiveLED: Central's documented monitoring API does not report the LED.
func (LEDWriter) LiveLED(context.Context) (bool, bool) { return false, false }

// PlanLED is the dry run's line for an LED write.
func (l LEDWriter) PlanLED(ctx context.Context, on bool) ([]string, error) {
	st, err := l.ReadLED(ctx)
	if err != nil {
		return nil, err
	}
	after := fmt.Sprintf(`{"led": %v}`, on)
	if st.Explicit {
		return []string{
			l.W.planLine("DELETE", "ap-system", l.name(), st.Describe, "removed (step 1 of 2)", "POST the saved profile"),
			l.W.planLine("POST", "ap-system", l.name(), "removed", after, "DELETE it, then POST the saved profile"),
		}, nil
	}
	return []string{l.W.planLine("POST", "ap-system", l.name(), st.Describe, after, "DELETE the same path and query; read back that it is gone")}, nil
}

// ---- radio ----

// RadioWriter writes a static channel or transmit power for one band as a
// radios profile of its own at device scope, holding one device[] entry per
// band written. It implements connector.RadioWriter. Channel width and
// disabling a radio are refused (docs/37: width is not a static per-radio
// value in Central, and a disabled radio can raise an alert that reaches
// people).
type RadioWriter struct{ W *Writers }

func (r RadioWriter) name() string { return r.W.scope.ProfilePrefix + "radio" }
func (RadioWriter) Vendor() string { return VendorAP }

// radioKeys maps the guard's band to Central's radio-type and channel key
// (docs/SOURCES.md 65). The 6 GHz channel values carry a width
// ("CHAN_37_6GHZ_20MHz") and are not written.
var radioKeys = map[string]struct{ typ, chanKey string }{
	"24": {"RADIO_2DOT4G", "channel-for-2dot4GHz"},
	"5":  {"RADIO_5G", "channel-for-5GHz"},
	"6":  {"RADIO_6G", ""},
}

var (
	chan24 = map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true, 6: true, 7: true, 8: true, 9: true, 10: true, 11: true, 12: true, 13: true, 14: true}
	chan5  = map[int]bool{36: true, 40: true, 44: true, 48: true, 52: true, 56: true, 60: true, 64: true, 100: true, 104: true, 108: true, 112: true, 116: true,
		120: true, 124: true, 128: true, 132: true, 136: true, 140: true, 144: true, 149: true, 153: true, 157: true, 161: true, 165: true, 169: true, 173: true, 177: true}
	powerOK = regexp.MustCompile(`^-?[0-9]{1,2}(\.[0-9])?$`)
)

func (r RadioWriter) key(band, setting string) (typ, key string, err error) {
	k, ok := radioKeys[band]
	if !ok {
		return "", "", fmt.Errorf("central: band %q is not 24, 5 or 6", band)
	}
	switch setting {
	case "channel":
		if k.chanKey == "" {
			return "", "", fmt.Errorf("central: a static 6 GHz channel is not written (Central's value carries a width; docs/37): %w", connector.ErrUnsupported)
		}
		return k.typ, k.chanKey, nil
	case "power":
		return k.typ, "power", nil
	case "bandwidth":
		return "", "", fmt.Errorf("central: channel width is not a per-access-point setting in Central (docs/37): %w", connector.ErrUnsupported)
	case "disabled":
		return "", "", fmt.Errorf("central: disabling a radio is not written (it can raise an alert that reaches people; docs/37): %w", connector.ErrUnsupported)
	}
	return "", "", fmt.Errorf("central: radio setting %q: %w", setting, connector.ErrUnsupported)
}

// entry finds the device[] entry of a radio-type in a profile body.
func entry(body map[string]any, typ string) map[string]any {
	list, _ := body["device"].([]any)
	for _, e := range list {
		if m, ok := e.(map[string]any); ok && m["radio-type"] == typ {
			return m
		}
	}
	return nil
}

// neutral turns Central's value into the guard's: "CHAN_36" is "36".
func neutral(setting string, v any) (string, bool) {
	s, ok := v.(string)
	if !ok || s == "" {
		return "", false
	}
	if setting == "channel" {
		n, err := strconv.Atoi(strings.TrimPrefix(s, "CHAN_"))
		if err != nil || !strings.HasPrefix(s, "CHAN_") {
			return "", false
		}
		return strconv.Itoa(n), true
	}
	return s, true
}

func (r RadioWriter) ReadRadio(ctx context.Context, band, setting string) (connector.RadioState, error) {
	typ, key, err := r.key(band, setting)
	if err != nil {
		return connector.RadioState{}, err
	}
	body, raw, exists, err := r.W.readLocal(ctx, "radios", r.name())
	if err != nil {
		return connector.RadioState{}, err
	}
	st := connector.RadioState{Explicit: exists, Saved: map[string]json.RawMessage{"profile": raw}}
	if e := entry(body, typ); e != nil {
		st.Value, st.HasValue = neutral(setting, e[key])
	}
	st.Snapshot, _ = json.Marshal(map[string]any{"kind": "radios", "name": r.name(), "scope_id": r.W.scope.ScopeID, "device_scope_profile": raw})
	return st, nil
}

// central turns the guard's value into Central's, or refuses it.
func (r RadioWriter) central(band, setting, value string) (string, error) {
	switch setting {
	case "channel":
		n, err := strconv.Atoi(value)
		if err != nil || (band == "24" && !chan24[n]) || (band == "5" && !chan5[n]) {
			return "", fmt.Errorf("central: %q is not a channel Central documents for this band", value)
		}
		return "CHAN_" + strconv.Itoa(n), nil
	case "power":
		if f, err := strconv.ParseFloat(value, 64); err != nil || !powerOK.MatchString(value) || f < 0 || f > 30 {
			return "", fmt.Errorf("central: %q is not a transmit power between 0 and 30 dBm", value)
		}
		return value, nil
	}
	return "", connector.ErrUnsupported
}

// PlanRadio: a write never leaves an override behind, because the profile is
// this project's own and is deleted on restore.
func (r RadioWriter) PlanRadio(cur connector.RadioState, band, setting, value string) (already, createsOverride bool, err error) {
	if _, _, err := r.key(band, setting); err != nil {
		return false, false, err
	}
	if value == "auto" {
		return !cur.HasValue, false, nil
	}
	if _, err := r.central(band, setting, value); err != nil {
		return false, false, err
	}
	return cur.HasValue && cur.Value == value, false, nil
}

// next is the profile body after one change to the saved one.
func (r RadioWriter) next(saved json.RawMessage, band, setting, value string) (map[string]any, error) {
	typ, key, err := r.key(band, setting)
	if err != nil {
		return nil, err
	}
	var body map[string]any
	if err := json.Unmarshal(saved, &body); err != nil {
		return nil, errors.New("central: the saved radio profile cannot be read; nothing was sent")
	}
	if body == nil {
		body = map[string]any{"name": r.name(), "device": []any{}}
	}
	e := entry(body, typ)
	if value == "auto" {
		if e != nil {
			delete(e, key)
		}
	} else {
		v, err := r.central(band, setting, value)
		if err != nil {
			return nil, err
		}
		if e == nil {
			e = map[string]any{"radio-type": typ}
			list, _ := body["device"].([]any)
			body["device"] = append(list, e)
		}
		e[key] = v
	}
	// an entry with nothing but its radio-type is dropped, and a profile with no entry is removed
	var kept []any
	list, _ := body["device"].([]any)
	for _, x := range list {
		if m, ok := x.(map[string]any); !ok || len(m) > 1 {
			kept = append(kept, x)
		}
	}
	if len(kept) == 0 {
		return nil, nil
	}
	body["device"] = kept
	return body, nil
}

func (r RadioWriter) ApplyRadio(ctx context.Context, cur connector.RadioState, band, setting, value string) error {
	body, err := r.next(cur.Saved["profile"], band, setting, value)
	if err != nil {
		return blocked("%v", err)
	}
	return r.W.replace(ctx, "radios", r.name(), cur.Explicit, body)
}

func (RadioWriter) RadioApplied(got, _ connector.RadioState, _, _, value string) bool {
	if value == "auto" {
		return !got.HasValue
	}
	return got.HasValue && got.Value == value
}

// OthersChanged lists what differs between two reads beyond one value of one
// radio: a single write changes exactly one.
func (RadioWriter) OthersChanged(before, after connector.RadioState) []string {
	flat := func(raw json.RawMessage) map[string]string {
		var body map[string]any
		json.Unmarshal(raw, &body)
		out := map[string]string{}
		for k, v := range body {
			if k != "device" && k != "name" {
				b, _ := json.Marshal(v)
				out[k] = string(b)
			}
		}
		list, _ := body["device"].([]any)
		for _, x := range list {
			m, _ := x.(map[string]any)
			typ, _ := m["radio-type"].(string)
			for k, v := range m {
				if k != "radio-type" {
					b, _ := json.Marshal(v)
					out[typ+"/"+k] = string(b)
				}
			}
		}
		return out
	}
	a, b := flat(before.Saved["profile"]), flat(after.Saved["profile"])
	var diff []string
	seen := map[string]bool{}
	for _, m := range []map[string]string{a, b} {
		for k := range m {
			if !seen[k] && a[k] != b[k] {
				seen[k] = true
				diff = append(diff, k)
			}
		}
	}
	if len(diff) <= 1 {
		return nil
	}
	sort.Strings(diff)
	return diff
}

// RestoreRadio makes the device's own radio profile what it was before:
// removed when there was none, recreated as it was otherwise. Read back.
func (r RadioWriter) RestoreRadio(ctx context.Context, before connector.RadioState, _, _ string) (bool, error) {
	var want map[string]any
	if err := json.Unmarshal(before.Saved["profile"], &want); err != nil {
		return false, errors.New("central: the saved radio state cannot be read; nothing was sent")
	}
	_, _, exists, err := r.W.readLocal(ctx, "radios", r.name())
	if err != nil {
		return false, err
	}
	if err := r.W.replace(ctx, "radios", r.name(), exists, want); err != nil {
		return false, err
	}
	got, _, _, err := r.W.readLocal(ctx, "radios", r.name())
	if err != nil {
		return false, err
	}
	if !sameJSON(got, want) {
		return false, fmt.Errorf("central: the radio profile after the restore is not what it was: %w", connector.ErrReadBackMismatch)
	}
	return false, nil
}

// PlanRadioLines is the dry run's lines for a radio write.
func (r RadioWriter) PlanRadioLines(ctx context.Context, band, setting, value string) ([]string, error) {
	cur, err := r.ReadRadio(ctx, band, setting)
	if err != nil {
		return nil, err
	}
	body, err := r.next(cur.Saved["profile"], band, setting, value)
	if err != nil {
		return nil, err
	}
	before := "none (the radio is whatever the access point inherits)"
	if cur.HasValue {
		before = setting + "=" + cur.Value
	}
	after, _ := json.Marshal(body)
	var out []string
	if cur.Explicit {
		out = append(out, r.W.planLine("DELETE", "radios", r.name(), string(cur.Saved["profile"]), "removed (step 1 of 2)", "POST the saved profile"))
	}
	if body != nil {
		back := "DELETE the same path and query; read back that it is gone"
		if cur.Explicit {
			back = "DELETE it, then POST the saved profile; read back"
		}
		out = append(out, r.W.planLine("POST", "radios", r.name(), before, string(after), back))
	}
	return out, nil
}

// ---- Wi-Fi networks ----

// WLANWriter creates, edits and deletes a Wi-Fi network as a wlan-ssids
// profile of this project's own at device scope. Its name must carry the test
// prefix: a network without it (every network that already exists) cannot be
// named by any request this writer or its transport can send. It implements
// connector.WLANWriter.
type WLANWriter struct{ W *Writers }

func (WLANWriter) Vendor() string { return VendorAP }

var ssidOK = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,31}$`)

// own refuses, before anything is sent, a network that is not this project's.
func (w WLANWriter) own(id string) error {
	p := w.W.scope.WLANPrefix
	if p == "" {
		return blocked("no test prefix is configured: no Wi-Fi network can be written")
	}
	if !ssidOK.MatchString(id) || !strings.HasPrefix(id, p) || len(id) == len(p) {
		return blocked("the network's name does not start with the test prefix: an existing network is never changed")
	}
	return nil
}

// FindWLAN looks for the network among this device's own profiles. A name
// without the test prefix is never looked for there: if the access point
// carries it, it is served by another layer (a library, site or group
// profile) and is reported as such, which the guard treats as not editable.
func (w WLANWriter) FindWLAN(ctx context.Context, ssid string) (connector.WLANRef, bool, error) {
	if w.own(ssid) != nil {
		var ap newAP
		if err := w.W.c.get(ctx, "AP details", "/network-monitoring/v1/aps/"+w.W.serial, nil, &ap); err != nil {
			return connector.WLANRef{}, false, err
		}
		ap.parts()
		if len(ap.unread) > 0 {
			return connector.WLANRef{}, false, errors.New("central: the access point's network list could not be read")
		}
		for _, wl := range ap.WLANs {
			if string(wl.Name) == ssid {
				return connector.WLANRef{ID: ssid, ForSite: false, SiteKnown: true}, true, nil
			}
		}
		return connector.WLANRef{}, false, nil
	}
	_, _, exists, err := w.W.readLocal(ctx, "wlan-ssids", ssid)
	if err != nil || !exists {
		return connector.WLANRef{}, false, err
	}
	return connector.WLANRef{ID: ssid, ForSite: true, SiteKnown: true}, true, nil
}

// DuplicateSSIDs: a profile's name is its key at a scope, so two of this
// project's networks cannot share one.
func (WLANWriter) DuplicateSSIDs(context.Context) ([]string, error) { return nil, nil }

func (w WLANWriter) read(ctx context.Context, id string) (map[string]any, error) {
	if err := w.own(id); err != nil {
		return nil, err
	}
	body, _, exists, err := w.W.readLocal(ctx, "wlan-ssids", id)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("central: read network: %w", ErrNotFound)
	}
	return body, nil
}

var bandsToRF = map[string]string{"24": "24GHZ", "5": "5GHZ", "6": "6GHZ", "24,5": "24GHZ_5GHZ", "24,6": "24GHZ_6GHZ", "5,6": "5GHZ_6GHZ", "24,5,6": "BAND_ALL"}

func rfBand(bands []string) (string, bool) {
	order := map[string]int{"24": 0, "5": 1, "6": 2}
	b := append([]string(nil), bands...)
	sort.Slice(b, func(i, j int) bool { return order[b[i]] < order[b[j]] })
	v, ok := bandsToRF[strings.Join(b, ",")]
	return v, ok
}

func bandsOf(rf string) (string, bool) {
	for k, v := range bandsToRF {
		if v == rf {
			return k, true
		}
	}
	return "", false
}

var opmodes = map[string]string{"": "OPEN", "open": "OPEN", "wpa2-psk": "WPA2_PERSONAL", "wpa3-psk": "WPA3_SAE"}

// wlanSetting reads one neutral setting from a profile body.
func wlanSetting(body map[string]any, key string) (string, bool, error) {
	switch key {
	case "enabled":
		v, ok := body["enable"].(bool)
		return strconv.FormatBool(v), ok, nil
	case "hide_ssid":
		v, ok := body["hide-ssid"].(bool)
		return strconv.FormatBool(v), ok, nil
	case "bands":
		s, _ := body["rf-band"].(string)
		v, ok := bandsOf(s)
		return v, ok, nil
	case "vlan_enabled", "vlan_id":
		list, _ := body["vlan-id-range"].([]any)
		id := ""
		if len(list) == 1 {
			id, _ = list[0].(string)
		}
		if key == "vlan_enabled" {
			return strconv.FormatBool(id != ""), true, nil
		}
		return id, id != "", nil
	}
	return "", false, fmt.Errorf("central: network setting %q: %w", key, connector.ErrUnsupported)
}

func (w WLANWriter) ReadWLANSetting(ctx context.Context, id, key string) (connector.WLANSettingState, error) {
	body, err := w.read(ctx, id)
	if err != nil {
		return connector.WLANSettingState{}, err
	}
	v, present, err := wlanSetting(body, key)
	if err != nil {
		return connector.WLANSettingState{}, err
	}
	saved, _ := json.Marshal(v)
	return connector.WLANSettingState{Present: present, Value: v, Saved: saved}, nil
}

func (WLANWriter) WLANSettingIs(st connector.WLANSettingState, _, value string) bool {
	return st.Present && st.Value == value
}

// setWLAN changes one neutral setting in a profile body.
func setWLAN(body map[string]any, key, value string) error {
	switch key {
	case "enabled", "hide_ssid":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("central: %s must be true or false", key)
		}
		body[map[string]string{"enabled": "enable", "hide_ssid": "hide-ssid"}[key]] = b
	case "bands":
		rf, ok := rfBand(strings.Split(value, ","))
		if !ok {
			return fmt.Errorf("central: %q is not a set of bands", value)
		}
		body["rf-band"] = rf
	case "vlan_id":
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 4094 {
			return fmt.Errorf("central: %q is not a VLAN id", value)
		}
		body["vlan-selector"], body["vlan-id-range"] = "VLAN_RANGES", []any{strconv.Itoa(n)}
	case "vlan_enabled":
		if value == "false" {
			delete(body, "vlan-selector")
			delete(body, "vlan-id-range")
		} else if _, ok := body["vlan-id-range"]; !ok {
			return errors.New("central: a VLAN is enabled by giving its id (vlan_id)")
		}
	default:
		return fmt.Errorf("central: network setting %q: %w", key, connector.ErrUnsupported)
	}
	return nil
}

// rewrite reads the network, changes its body and puts it back as a DELETE
// followed by a POST (the transport admits no other method). The network is
// absent between the two requests.
func (w WLANWriter) rewrite(ctx context.Context, id string, change func(map[string]any) error) error {
	body, err := w.read(ctx, id)
	if err != nil {
		return err
	}
	if err := change(body); err != nil {
		return blocked("%v", err)
	}
	return w.W.replace(ctx, "wlan-ssids", id, true, body)
}

func (w WLANWriter) WriteWLANSetting(ctx context.Context, id, key, value string) error {
	return w.rewrite(ctx, id, func(b map[string]any) error { return setWLAN(b, key, value) })
}

func (w WLANWriter) WLANSettingApplied(ctx context.Context, id, key, value string) (bool, error) {
	st, err := w.ReadWLANSetting(ctx, id, key)
	return err == nil && w.WLANSettingIs(st, key, value), err
}

func (w WLANWriter) RestoreWLANSetting(ctx context.Context, id, key string, saved connector.WLANSettingState) error {
	var v string
	if err := json.Unmarshal(saved.Saved, &v); err != nil {
		return errors.New("central: the saved network setting cannot be read; nothing was sent")
	}
	if !saved.Present && key != "vlan_enabled" {
		return fmt.Errorf("central: a network setting that was absent cannot be restored: %w", connector.ErrUnsupported)
	}
	if err := w.WriteWLANSetting(ctx, id, key, v); err != nil {
		return err
	}
	if ok, err := w.WLANSettingApplied(ctx, id, key, v); err != nil || !ok {
		return fmt.Errorf("central: the network setting after the restore is not what it was: %w", errors.Join(connector.ErrReadBackMismatch, err))
	}
	return nil
}

// wlanAuth is the security of a network as saved for a restore. It holds the
// passphrase: it travels only inside WLANSettingState.Saved, which the guard
// never formats.
type wlanAuth struct {
	Opmode   string `json:"opmode"`
	Personal any    `json:"personal-security,omitempty"`
}

func authOf(body map[string]any) wlanAuth {
	op, _ := body["opmode"].(string)
	return wlanAuth{Opmode: op, Personal: body["personal-security"]}
}

func (w WLANWriter) ReadWLANAuth(ctx context.Context, id string) (connector.WLANSettingState, error) {
	body, err := w.read(ctx, id)
	if err != nil {
		return connector.WLANSettingState{}, err
	}
	saved, _ := json.Marshal(authOf(body))
	return connector.WLANSettingState{Present: true, Saved: saved}, nil // Value stays empty: it would hold the passphrase
}

func personal(psk string) map[string]any {
	return map[string]any{"passphrase-format": "STRING", "wpa-passphrase": psk}
}

func (WLANWriter) WLANAuthIs(st connector.WLANSettingState, security, psk string) bool {
	var a wlanAuth
	if json.Unmarshal(st.Saved, &a) != nil {
		return false
	}
	want, ok := opmodes[security]
	if !ok || a.Opmode != want {
		return false
	}
	if want == "OPEN" {
		return a.Personal == nil
	}
	return sameJSON(a.Personal, personal(psk))
}

func setAuth(body map[string]any, security, psk string) error {
	op, ok := opmodes[security]
	if !ok {
		return fmt.Errorf("central: security %q: %w", security, connector.ErrUnsupported)
	}
	body["opmode"] = op
	delete(body, "personal-security")
	if op != "OPEN" {
		if len(psk) < 8 || len(psk) > 63 {
			return errors.New("central: a passphrase is 8 to 63 characters")
		}
		body["personal-security"] = personal(psk)
	}
	return nil
}

func (w WLANWriter) WriteWLANAuth(ctx context.Context, id, security, psk string) error {
	return w.rewrite(ctx, id, func(b map[string]any) error { return setAuth(b, security, psk) })
}

func (w WLANWriter) WLANAuthApplied(ctx context.Context, id, security, psk string) (bool, error) {
	st, err := w.ReadWLANAuth(ctx, id)
	return err == nil && w.WLANAuthIs(st, security, psk), err
}

func (w WLANWriter) RestoreWLANAuth(ctx context.Context, id string, saved connector.WLANSettingState) error {
	var a wlanAuth
	if err := json.Unmarshal(saved.Saved, &a); err != nil || a.Opmode == "" {
		return errors.New("central: the saved network security cannot be read; nothing was sent")
	}
	err := w.rewrite(ctx, id, func(b map[string]any) error {
		b["opmode"] = a.Opmode
		delete(b, "personal-security")
		if a.Personal != nil {
			b["personal-security"] = a.Personal
		}
		return nil
	})
	if err != nil {
		return err
	}
	got, err := w.ReadWLANAuth(ctx, id)
	if err != nil {
		return err
	}
	var b wlanAuth
	json.Unmarshal(got.Saved, &b)
	if !sameJSON(a, b) {
		return fmt.Errorf("central: the network's security after the restore is not what it was: %w", connector.ErrReadBackMismatch)
	}
	return nil
}

// wlanBody is the profile of a new network (field names: docs/SOURCES.md 65).
func (w WLANWriter) wlanBody(spec connector.WLANSpec) (map[string]any, error) {
	if err := w.own(spec.SSID); err != nil {
		return nil, err
	}
	if spec.APID != "" && !strings.EqualFold(spec.APID, w.W.serial) {
		return nil, blocked("the network is for another access point than the one these writers are scoped to")
	}
	rf, ok := rfBand(spec.Bands)
	if !ok {
		return nil, blocked("the network needs one or more of the bands 24, 5, 6")
	}
	body := map[string]any{"ssid": spec.SSID, "essid": map[string]any{"name": spec.SSID}, "enable": true, "hide-ssid": spec.Hidden,
		"rf-band": rf, "forward-mode": "FORWARD_MODE_BRIDGE"}
	if spec.VLAN != 0 {
		if spec.VLAN < 1 || spec.VLAN > 4094 {
			return nil, blocked("not a VLAN id")
		}
		body["vlan-selector"], body["vlan-id-range"] = "VLAN_RANGES", []any{strconv.Itoa(spec.VLAN)}
	}
	if err := setAuth(body, spec.Security, spec.PSK); err != nil {
		return nil, blocked("%v", err)
	}
	return body, nil
}

func (w WLANWriter) CreateWLAN(ctx context.Context, spec connector.WLANSpec) (string, error) {
	body, err := w.wlanBody(spec)
	if err != nil {
		return "", err
	}
	if _, _, exists, err := w.W.readLocal(ctx, "wlan-ssids", spec.SSID); err != nil {
		return "", err
	} else if exists {
		return "", blocked("a network of this name already exists on the access point; it is not replaced")
	}
	if err := w.W.create(ctx, "wlan-ssids", spec.SSID, body); err != nil {
		return "", err
	}
	return spec.SSID, nil
}

func (w WLANWriter) WLANSSID(ctx context.Context, id string) (string, error) {
	body, err := w.read(ctx, id)
	if err != nil {
		return "", err
	}
	e, _ := body["essid"].(map[string]any)
	name, _ := e["name"].(string)
	if name == "" {
		return "", errors.New("central: the network's profile names no ESSID")
	}
	return name, nil
}

func (w WLANWriter) DeleteWLAN(ctx context.Context, id string) error {
	if err := w.own(id); err != nil {
		return err
	}
	return w.W.remove(ctx, "wlan-ssids", id)
}

// PlanCreateWLAN is the dry run's line for a new network. The passphrase is
// not in it.
func (w WLANWriter) PlanCreateWLAN(spec connector.WLANSpec) ([]string, error) {
	body, err := w.wlanBody(spec)
	if err != nil {
		return nil, err
	}
	if _, ok := body["personal-security"]; ok {
		body["personal-security"] = "(a passphrase, not shown)"
	}
	after, _ := json.Marshal(body)
	return []string{w.W.planLine("POST", "wlan-ssids", spec.SSID, "no such network on this access point", string(after), "DELETE the same path and query; read back that it is gone")}, nil
}

var (
	_ connector.LEDWriter   = LEDWriter{}
	_ connector.RadioWriter = RadioWriter{}
	_ connector.WLANWriter  = WLANWriter{}
)
