// Package capture records what the emulated devices send and what the
// controller answers, in a form that is SAFE TO SHARE (docs/05 research task 4:
// "capture redacted pending/adopt/connected inform transitions and controller
// replies"). It exists so the first run against a real controller turns the
// "unverified" items into facts without leaking anything.
//
// Two different sanitizers, because the two directions differ:
//
//   - Payload (device to controller): our own synthetic inform JSON. Its STRUCTURE
//     is the evidence, so it is kept whole, but identifiers are pseudonymized
//     (MACs, IP addresses, serials, hostnames, SSIDs) and credentials dropped.
//     Pseudonyms are stable within one capture, so relationships survive (this
//     station is on that BSSID) without exposing real values.
//   - Reply (controller to device): controller-authored and potentially full of
//     site configuration (SSIDs, passphrases, network plans). Only the SHAPE is
//     kept: key names and value types, with a small allowlist of harmless
//     values (command names, intervals). mgmt_cfg keeps key names only.
//
// ReplyFull (lab -capture-full-replies) is the exception: it keeps a reply whole
// (credentials redacted, identifiers pseudonymized) to document the command schema.
//
// A capture must still pass `controller-sidecar capture-check` before it is shared.
package capture

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strings"
)

// Sanitizer pseudonymizes with a random per-capture salt: the same input always
// maps to the same pseudonym within a capture, and nothing links captures.
type Sanitizer struct{ salt []byte }

func NewSanitizer() (*Sanitizer, error) {
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return &Sanitizer{salt: salt}, nil
}

// NewSanitizerWithSalt is for deterministic tests.
func NewSanitizerWithSalt(salt []byte) *Sanitizer { return &Sanitizer{salt: salt} }

func (s *Sanitizer) h(kind, v string) []byte {
	m := hmac.New(sha256.New, s.salt)
	m.Write([]byte(kind + "\x00" + v))
	return m.Sum(nil)
}

var (
	macRE     = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?:[:-][0-9a-f]{2}){5}\b`)
	bareMACRE = regexp.MustCompile(`(?i)\b[0-9a-f]{12}\b`)
	ipv4RE    = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	// IPv6 in its full (8 groups) or compressed (::) forms. Plain h:m:s times
	// and MACs (replaced first) do not match.
	ipv6RE = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{1,4}:){7}[0-9a-f]{1,4}\b|(?:[0-9a-f]{1,4}:){1,7}:(?:[0-9a-f]{1,4}(?::[0-9a-f]{1,4}){0,6})?|::(?:[0-9a-f]{1,4}(?::[0-9a-f]{1,4}){0,6})?`)
	// Host and domain names (a dotted name with an alphabetic top label).
	hostRE = regexp.MustCompile(`(?i)\b(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,24}\b`)
)

// fileLikeSuffix are top labels that are file names or versions, not domains.
var fileLikeSuffix = map[string]bool{"bin": true, "json": true, "cfg": true, "log": true, "txt": true, "tar": true, "gz": true,
	"pem": true, "crt": true, "key": true, "conf": true, "sh": true, "py": true, "js": true, "xml": true, "html": true, "tgz": true, "fw": true}

func isDomainLike(m string) bool {
	i := strings.LastIndex(m, ".")
	return i > 0 && !fileLikeSuffix[strings.ToLower(m[i+1:])] && !strings.HasSuffix(strings.ToLower(m), ".invalid")
}

// ipv6 pseudonym in 2001:db8:ffff::/48 (documentation space).
func (s *Sanitizer) ipv6(v string) string {
	h := s.h("ip6", strings.ToLower(v))
	return fmt.Sprintf("2001:db8:ffff::%02x%02x", h[0], h[1])
}

// hostname pseudonym under the reserved .invalid TLD.
func (s *Sanitizer) hostname(v string) string {
	h := s.h("dns", strings.ToLower(v))
	return fmt.Sprintf("host-%02x%02x%02x%02x.invalid", h[0], h[1], h[2], h[3])
}

// freeTextFull is freeText plus IPv6 addresses and host/domain names, for
// controller replies kept whole.
func (s *Sanitizer) freeTextFull(t string) string {
	t = s.freeText(t)
	t = ipv6RE.ReplaceAllStringFunc(t, func(m string) string {
		if strings.HasPrefix(strings.ToLower(m), "2001:db8:ffff:") {
			return m
		}
		return s.ipv6(m)
	})
	return hostRE.ReplaceAllStringFunc(t, func(m string) string {
		if !isDomainLike(m) {
			return m
		}
		return s.hostname(m)
	})
}

// MAC pseudonym: locally administered, so it can never be a real address.
func (s *Sanitizer) mac(m string) string {
	h := s.h("mac", strings.ToLower(strings.ReplaceAll(m, "-", ":")))
	return fmt.Sprintf("02:%02x:%02x:%02x:%02x:%02x", h[0], h[1], h[2], h[3], h[4])
}

// IPv4 pseudonym in 10.254.0.0/16 (private, never a real site address of ours).
func (s *Sanitizer) ip(v string) string {
	if net.ParseIP(v) == nil {
		return v // not an address (e.g. a version string like 7.5.2.16967)
	}
	h := s.h("ip", v)
	return fmt.Sprintf("10.254.%d.%d", h[0], h[1])
}

func (s *Sanitizer) token(kind, v string) string {
	h := s.h(kind, v)
	return fmt.Sprintf("%s-%02x%02x%02x", kind, h[0], h[1], h[2])
}

// keys whose values are dropped outright (case-insensitive).
var dropKeys = map[string]bool{
	"x_authkey": true, "authkey": true, "key": true, "token": true, "password": true,
	"x_passphrase": true, "passphrase": true, "psk": true, "x_psk": true, "secret": true,
	"x_iapp_key": true, "cookie": true, "x_shadow": true,
}

// keys whose string values are pseudonymized as opaque names.
var nameKeys = map[string]string{
	"serial": "serial", "hostname": "host", "essid": "ssid", "ssid": "ssid", "name_ssid": "ssid",
	"username": "user", "x_username": "user", "chassis_name": "host", "chassis_descr": "label", "port_desc": "label", "wlan_id": "id", "ap_id": "id", "site_id": "id",
}

// Payload sanitizes one device-to-controller JSON payload.
func (s *Sanitizer) Payload(raw []byte) ([]byte, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("capture: payload is not JSON: %w", err)
	}
	return marshal(s.walkPayload("", v))
}

func (s *Sanitizer) walkPayload(key string, v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			lk := strings.ToLower(k)
			if dropKeys[lk] {
				out[k] = "<dropped>"
				continue
			}
			out[k] = s.walkPayload(lk, x)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = s.walkPayload(key, x)
		}
		return out
	case string:
		if kind, ok := nameKeys[key]; ok && t != "" {
			return s.token(kind, t)
		}
		return s.freeText(t)
	default:
		return v
	}
}

// freeText pseudonymizes MACs and IPv4 addresses embedded in any string
// (inform_url, hostnames in URLs, descriptions).
func (s *Sanitizer) freeText(t string) string {
	t = macRE.ReplaceAllStringFunc(t, s.mac)
	// bare 12-hex MACs (Mist spells them this way) inside strings
	t = bareMACRE.ReplaceAllStringFunc(t, func(m string) string { return s.mac(m) })
	return ipv4RE.ReplaceAllStringFunc(t, s.ip)
}

// replySafeValues are string values of these keys that carry no site
// information (protocol vocabulary).
var replySafeKeys = map[string]bool{"_type": true, "cmd": true}

// mgmtSafeKeys mirrors the emulator's log allowlist.
var mgmtSafeKeys = map[string]bool{"cfgversion": true, "use_aes_gcm": true}

const maxShapeItems = 3

// Reply reduces one controller-to-device JSON reply to its shape.
func (s *Sanitizer) Reply(raw []byte) ([]byte, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("capture: reply is not JSON: %w", err)
	}
	return marshal(shape("", v))
}

// ReplyFull keeps a controller reply WHOLE (every key, value and array item)
// so the controller's command schema can be documented, and removes only what
// is private: credential-like keys and mgmt_cfg lines are redacted, names,
// SSIDs, serials and addresses are pseudonymized (as for payloads). Use it
// only against an isolated test controller whose configuration is not secret;
// capture-check still gates sharing.
func (s *Sanitizer) ReplyFull(raw []byte) ([]byte, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("capture: reply is not JSON: %w", err)
	}
	return marshal(s.walkReplyFull("", v))
}

// secretKeyPart marks a key whose value must never be kept, in any reply.
var secretKeyParts = []string{"key", "pass", "secret", "token", "psk", "pwd", "auth", "shadow", "cookie", "cert", "private"}

func secretKey(k string) bool {
	for _, p := range secretKeyParts {
		if strings.Contains(k, p) {
			return true
		}
	}
	return false
}

func (s *Sanitizer) walkReplyFull(key string, v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			lk := strings.ToLower(k)
			switch {
			case dropKeys[lk] || secretKey(lk):
				out[k] = "<dropped>"
			case lk == "mgmt_cfg" || lk == "system_cfg":
				out[k] = s.cfgTextFull(x)
			default:
				out[k] = s.walkReplyFull(lk, x)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = s.walkReplyFull(key, x)
		}
		return out
	case string:
		if kind, ok := nameKeys[key]; ok && t != "" {
			return s.token(kind, t)
		}
		return s.freeTextFull(t)
	default:
		return v
	}
}

// cfgTextFull keeps a controller config text (mgmt_cfg, system_cfg: multiline
// key=value with "# section" comments) IN ORDER and with every key verbatim,
// because the key names ARE the schema. Values are redacted when the key looks
// like a credential or the value is key-shaped hex, SSIDs/hostnames are
// pseudonymized, and other values go through freeTextFull. (the read-only commission: the old
// code rewrote dotted keys such as wireless.1.name as host names and left
// 32-hex keys in place.)
func (s *Sanitizer) cfgTextFull(x any) any {
	str, ok := x.(string)
	if !ok {
		return "<non-string config text>"
	}
	var lines []string
	for _, l := range strings.Split(str, "\n") {
		l = strings.TrimRight(l, "\r ")
		if strings.TrimSpace(l) == "" {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			c := strings.TrimSpace(l)
			if cfgCommentRE.MatchString(c) {
				lines = append(lines, c)
			} else {
				lines = append(lines, "# <comment>")
			}
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			lines = append(lines, "<malformed line>")
			continue
		}
		k = strings.TrimSpace(k)
		if !cfgKeyRE.MatchString(k) {
			lines = append(lines, "<odd key>="+"<redacted>")
			continue
		}
		lk := strings.ToLower(k)
		last := lk[strings.LastIndex(lk, ".")+1:]
		switch {
		case secretKey(lk) || hex32RE.MatchString(v):
			lines = append(lines, k+"=<redacted>")
		case last == "ssid" || last == "essid" || last == "hostname":
			lines = append(lines, k+"="+s.token("name", v))
		default:
			lines = append(lines, k+"="+s.freeTextFull(v))
		}
	}
	return lines
}

var (
	cfgKeyRE = regexp.MustCompile(`^[A-Za-z0-9_.\-\[\]:/]{1,160}$`)
	// only known section titles are kept; any other comment could be a site label
	cfgCommentRE = regexp.MustCompile(`^#\s?(?:unifi|system|users|vlan|bridge|netconf|dhcpc|dhcpd|route|resolv|switch|sshd|ntpclient|misc|aaa|wireless|radio|wlan|apmgr|stamgr|mesh|syslog|qos|iptables|ebtables|ath\d*|connectivity|bandsteering|wifiuplink)$`)
)

func shape(key string, v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			lk := strings.ToLower(k)
			switch {
			case dropKeys[lk]:
				out[k] = "<dropped>"
			case lk == "mgmt_cfg":
				out[k] = mgmtShape(x)
			default:
				out[k] = shape(lk, x)
			}
		}
		return out
	case []any:
		n := len(t)
		out := make([]any, 0, maxShapeItems+1)
		for i := 0; i < n && i < maxShapeItems; i++ {
			out = append(out, shape(key, t[i]))
		}
		if n > maxShapeItems {
			out = append(out, fmt.Sprintf("<+%d more items>", n-maxShapeItems))
		}
		return out
	case string:
		if replySafeKeys[key] {
			return t
		}
		return "<string>"
	case float64, bool, nil:
		// numbers and booleans carry no names or addresses; intervals,
		// versions of the config and flags are exactly what we want to see
		return v
	default:
		return "<value>"
	}
}

// mgmtShape lists mgmt_cfg key names, with values only for the safe keys.
func mgmtShape(x any) any {
	str, ok := x.(string)
	if !ok {
		return "<non-string mgmt_cfg>"
	}
	var lines []string
	for _, l := range strings.Split(str, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			lines = append(lines, "<malformed>")
			continue
		}
		k = strings.TrimSpace(k)
		if mgmtSafeKeys[k] {
			lines = append(lines, k+"="+v)
		} else {
			lines = append(lines, k+"=<redacted>")
		}
	}
	sort.Strings(lines)
	return lines
}

// marshal encodes without HTML escaping: capture files are read by people, and
// "<redacted>" must not become "\u003credacted\u003e".
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}
