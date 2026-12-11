package main

// Redaction for everything a user is asked to send (the bundle, crash reports,
// the service's own log file). Two layers:
//
//   - patterns: what has a recognisable shape wherever it appears (MAC
//     addresses in every notation the supported vendors print, IPv4 and IPv6
//     addresses, UUIDs, hosts and credentials in URLs, `key: value` secrets and
//     identifiers);
//   - known values: what has no shape (a host name, a serial number, an SSID,
//     a client's name, a password with spaces). The service remembers the
//     identifiers it reads from its devices and its config, and each is
//     replaced literally wherever it appears.
//
// Certificate fingerprints, model names, part numbers and port numbers are
// left readable on purpose: they are needed to find a defect and identify no
// site.

import (
	"encoding/json"
	"net"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

var (
	uuidRE = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	// aa:bb:cc:dd:ee:ff and aa-bb-cc-dd-ee-ff
	macRE = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?:[:-][0-9a-f]{2}){5}\b`)
	// aabb.ccdd.eeff and aabb-ccdd-eeff (Comware, the HP 1910)
	mac3RE = regexp.MustCompile(`(?i)\b[0-9a-f]{4}(?:[.-][0-9a-f]{4}){2}\b`)
	// aabbcc-ddeeff (ArubaOS-Switch)
	mac2RE = regexp.MustCompile(`(?i)\b[0-9a-f]{6}-[0-9a-f]{6}\b`)
	// aabbccddeeff (Mist); a hex letter is required so a 12-digit counter stays
	macBareRE = regexp.MustCompile(`(?i)\b[0-9a-f]{12}\b`)
	hexLetter = regexp.MustCompile(`(?i)[a-f]`)

	secretRE = regexp.MustCompile(`(?i)((?:password|passwd|pwd|secret|token|api[_-]?key|authorization|cookie|community|session[_-]?id|pre[_-]?shared[_-]?key)["']?\s*[:=]\s*)("[^"]*"|'[^']*'|(?:bearer\s+|basic\s+)?\S+)`)
	// a Wi-Fi passphrase may hold spaces: unquoted, the rest of the line goes
	pskRE    = regexp.MustCompile(`(?i)((?:psk|passphrase|wpa[_-]?key)["']?\s*[:=]\s*)("[^"]*"|'[^']*'|[^\r\n]+)`)
	bearerRE = regexp.MustCompile(`(?i)(bearer|token)\s+[A-Za-z0-9._~+/=-]{12,}`)
	// identifiers written as key and value
	identRE = regexp.MustCompile(`(?i)\b((?:serial(?:[_ -]?(?:number|num|no))?|host[_-]?name|sys[_-]?name|device[_-]?name|e?ssid)["']?\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;]+)`)
	// ssid "My Network" (the %q form)
	ssidQuotedRE = regexp.MustCompile(`(?i)\b(e?ssid\s+)("[^"]*")`)

	urlUserRE = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)[^/\s@"']+@`)
	urlHostRE = regexp.MustCompile(`(?i)\b((?:https?|wss?|ssh|snmp)://(?:<redacted>@)?)(\[[^\]\s]+\]|[^/\s:"'<>]+)`)
	ipv4RE    = regexp.MustCompile(`\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b`)
	ipv6RE    = regexp.MustCompile(`[0-9A-Fa-f]*:[0-9A-Fa-f:]*:[0-9A-Fa-f:.]*`)
)

func keepFirstByte(rest string) func(string) string {
	return func(m string) string { return m[:2] + rest }
}

// redact masks everything that has a recognisable shape. It knows no site's
// names; a scrubber adds those.
func redact(s string) string {
	s = urlUserRE.ReplaceAllString(s, `${1}<redacted>@`)
	s = urlHostRE.ReplaceAllStringFunc(s, func(m string) string {
		p := urlHostRE.FindStringSubmatch(m)
		host := strings.Trim(p[2], "[]")
		if ip := net.ParseIP(host); ip != nil {
			if ip.IsLoopback() {
				return m
			}
			return p[1] + "<address>"
		}
		if strings.EqualFold(host, "localhost") || strings.HasPrefix(host, "<") {
			return m
		}
		return p[1] + "<host>"
	})
	s = uuidRE.ReplaceAllString(s, "<id>")
	// MACs keep their first byte, so the kind of address stays visible
	s = macRE.ReplaceAllStringFunc(s, keepFirstByte(":xx:xx:xx:xx:xx"))
	s = mac3RE.ReplaceAllStringFunc(s, keepFirstByte("xx-xxxx-xxxx"))
	s = mac2RE.ReplaceAllStringFunc(s, keepFirstByte("xxxx-xxxxxx"))
	s = macBareRE.ReplaceAllStringFunc(s, func(m string) string {
		if !hexLetter.MatchString(m) {
			return m
		}
		return m[:2] + "xxxxxxxxxx"
	})
	s = pskRE.ReplaceAllString(s, `${1}<redacted>`)
	s = secretRE.ReplaceAllString(s, `${1}<redacted>`)
	s = bearerRE.ReplaceAllString(s, `${1} <redacted>`)
	s = identRE.ReplaceAllString(s, `${1}<redacted>`)
	s = ssidQuotedRE.ReplaceAllString(s, `${1}<redacted>`)
	s = ipv4RE.ReplaceAllStringFunc(s, func(m string) string {
		if strings.HasPrefix(m, "127.") {
			return m // the service's own loopback endpoints say nothing about the site
		}
		return "<address>"
	})
	s = ipv6RE.ReplaceAllStringFunc(s, func(m string) string {
		// a candidate may carry the colon of a following port or sentence
		core := strings.TrimRight(m, ":.")
		ip := net.ParseIP(core)
		if ip == nil || ip.To4() != nil || ip.IsLoopback() || ip.IsUnspecified() {
			return m
		}
		return "<address>" + m[len(core):]
	})
	return s
}

// scrubber is redact plus the known values of one site.
type scrubber struct {
	mu     sync.RWMutex
	lits   map[string]string // lowercased value -> label
	sorted []string          // longest first; nil when lits changed
	full   bool
}

// maxKnown bounds the known values (client names come and go).
const maxKnown = 5000

// Words the service itself prints; a device named like one of them is not
// identified by it, and masking it would make every line unreadable.
var commonWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`switch port ports uplink default guest admin manager operator root user aruba nokia beacon mist unifi
		home test lab main none null true false unknown public private device access point controller network vlan
		trunk lacp name host local wlan wifi wireless radio client clients error warning panic fatal goroutine running
		state enabled disabled auto virtual production management native tagged untagged ethernet`) {
		commonWords[w] = true
	}
}

// interface-like names (eth0, trk1, 1/1/5, A12) identify nothing
var genericName = regexp.MustCompile(`(?i)^(?:[a-z]|eth|ge|xe|te|trk|lag|port|vlan|gi|fa|po|wifi|wlan|radio|slot|ethernet|gigabitethernet|ten-gigabitethernet|virtual)?[0-9/:.\- ]*$`)

// add remembers one value. A secret is masked whatever it looks like; an
// identifier only when it is long enough to be one and is not a common word.
// It reports whether the value is new.
func (sc *scrubber) add(label, v string, secret bool) bool {
	v = strings.TrimSpace(v)
	if sc == nil || len(v) > 256 {
		return false
	}
	low := strings.ToLower(v)
	if secret {
		if len(v) < 3 {
			return false
		}
	} else if len(v) < 4 || commonWords[low] || genericName.MatchString(v) || redact(v) != v {
		// too short, a word, an interface name, or a shape redact masks anyway
		return false
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.lits == nil {
		sc.lits = map[string]string{}
	}
	if _, ok := sc.lits[low]; ok {
		return false
	}
	if len(sc.lits) >= maxKnown {
		sc.full = true
		return false
	}
	sc.lits[low] = label
	sc.sorted = nil
	return true
}

func isWord(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// apply masks the known values (whole words, any case, longest first), then
// everything redact masks.
func (sc *scrubber) apply(s string) string {
	if sc == nil {
		return redact(s)
	}
	sc.mu.Lock()
	if sc.sorted == nil {
		for v := range sc.lits {
			sc.sorted = append(sc.sorted, v)
		}
		sort.Slice(sc.sorted, func(i, j int) bool {
			if len(sc.sorted[i]) != len(sc.sorted[j]) {
				return len(sc.sorted[i]) > len(sc.sorted[j])
			}
			return sc.sorted[i] < sc.sorted[j]
		})
	}
	order, lits := sc.sorted, sc.lits
	sc.mu.Unlock()
	if len(order) == 0 {
		return redact(s)
	}
	low := asciiLower(s)
	type span struct {
		a, z  int
		label string
	}
	var spans []span
	taken := make([]bool, len(s))
	sc.mu.RLock()
	for _, v := range order {
		lv := asciiLower(v)
		from := 0
		for {
			i := strings.Index(low[from:], lv)
			if i < 0 {
				break
			}
			a, z := from+i, from+i+len(lv)
			from = a + 1
			if (a > 0 && isWord(s[a-1]) && isWord(s[a])) || (z < len(s) && isWord(s[z]) && isWord(s[z-1])) || taken[a] || taken[z-1] {
				continue
			}
			for k := a; k < z; k++ {
				taken[k] = true
			}
			spans = append(spans, span{a, z, lits[v]})
			from = z
		}
	}
	sc.mu.RUnlock()
	if len(spans) > 0 {
		sort.Slice(spans, func(i, j int) bool { return spans[i].a < spans[j].a })
		var b strings.Builder
		at := 0
		for _, sp := range spans {
			b.WriteString(s[at:sp.a])
			b.WriteString(sp.label)
			at = sp.z
		}
		b.WriteString(s[at:])
		s = b.String()
	}
	return redact(s)
}

// save writes the known values (0600) so that a later process, `bundle` or the
// next start filing a crash, masks what this one learned. The file stays in
// the state directory and is never part of a bundle.
func (sc *scrubber) save(path string) error {
	sc.mu.RLock()
	b, err := json.Marshal(sc.lits)
	sc.mu.RUnlock()
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (sc *scrubber) load(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var m map[string]string
	if json.Unmarshal(b, &m) != nil {
		return
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.lits == nil {
		sc.lits = map[string]string{}
	}
	for v, label := range m {
		if len(sc.lits) < maxKnown {
			sc.lits[v] = label
		}
	}
	sc.sorted = nil
}

// identifierField names the fields of a snapshot whose text identifies a site
// or a person. Chosen by name, not listed type by type, so a field a later
// connector fills is covered without anyone remembering this file.
var identifierField = regexp.MustCompile(`(?i)serial|host|^name$|ssid|^ip$|mac|description|contact|location|address|label|alias|user|owner`)

// learn walks any value (a model snapshot) and remembers the text of every
// identifier field in it. It reports whether anything was new.
func (sc *scrubber) learn(v any) bool {
	if sc == nil {
		return false
	}
	return sc.walk(reflect.ValueOf(v), "", 0)
}

func labelFor(field string) string {
	f := strings.ToLower(field)
	switch {
	case strings.Contains(f, "serial"):
		return "<serial>"
	case strings.Contains(f, "ssid"):
		return "<ssid>"
	case strings.Contains(f, "host"):
		return "<host>"
	}
	return "<name>"
}

func (sc *scrubber) walk(v reflect.Value, field string, depth int) (grew bool) {
	if depth > 12 || !v.IsValid() {
		return false
	}
	switch v.Kind() {
	case reflect.String:
		if field != "" {
			return sc.add(labelFor(field), v.String(), false)
		}
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			return sc.walk(v.Elem(), field, depth+1)
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			grew = sc.walk(v.Index(i), field, depth+1) || grew
		}
	case reflect.Map:
		it := v.MapRange()
		for it.Next() {
			grew = sc.walk(it.Value(), field, depth+1) || grew
		}
	case reflect.Struct:
		t := v.Type()
		for i := 0; i < v.NumField(); i++ {
			name := t.Field(i).Name
			f := field // a wrapper (Optional) keeps the name of the field holding it
			if t.Field(i).IsExported() {
				f = ""
				if identifierField.MatchString(name) {
					f = name
				}
			}
			grew = sc.walk(v.Field(i), f, depth+1) || grew
		}
	}
	return grew
}

// configKey names the config keys whose value identifies the site or is a
// secret written in place. Keys that name a file (`*_ref`, `*_file`) are read
// for the secret they point to instead.
var (
	configIdentKey  = regexp.MustCompile(`(?i)mac|serial|site|org|user|ssid|name|contact|location|label|client_?id|workspace`)
	configSecretKey = regexp.MustCompile(`(?i)community|password|passwd|secret|token|psk|passphrase|api_?key`)
	configHostKey   = regexp.MustCompile(`(?i)url|host|address|controller|server`)
	configPlainKey  = regexp.MustCompile(`(?i)^(unifi_model|real_model|real_vendor|type|mode|identity|api_version)$|_ref$|_file$|sha256`)
	fileRefRE       = regexp.MustCompile(`file:([^\s"']+)`)
	secretEnvRE     = regexp.MustCompile(`^SIDECAR_[A-Z0-9_]*(PASSWORD|TOKEN|KEY|SECRET|COMMUNITY)[A-Z0-9_]*=(.+)$`)
)

// learnConfig remembers what a config file names: hosts, user names, site and
// device identifiers, and the content of every secret file it points to. The
// file is read as plain YAML, so a connector's own settings are covered
// without this code knowing the connector.
func (sc *scrubber) learnConfig(path string, environ []string) {
	if sc == nil {
		return
	}
	for _, kv := range environ {
		if m := secretEnvRE.FindStringSubmatch(kv); m != nil {
			sc.add("<redacted>", m[2], true)
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, m := range fileRefRE.FindAllStringSubmatch(string(b), -1) {
		if data, err := os.ReadFile(m[1]); err == nil && len(data) < 64<<10 {
			for _, line := range strings.Split(string(data), "\n") {
				sc.add("<redacted>", line, true)
			}
		}
	}
	var doc any
	if yaml.Unmarshal(b, &doc) != nil {
		return
	}
	sc.walkConfig(doc, "")
}

func (sc *scrubber) walkConfig(n any, key string) {
	switch v := n.(type) {
	case map[string]any:
		for k, child := range v {
			sc.walkConfig(child, k)
		}
	case []any:
		for _, child := range v {
			sc.walkConfig(child, key)
		}
	case string:
		switch {
		case key == "" || configPlainKey.MatchString(key) || strings.HasPrefix(v, "file:"):
		case configSecretKey.MatchString(key):
			sc.add("<redacted>", v, true)
		case configHostKey.MatchString(key):
			host := v
			if u, err := url.Parse(v); err == nil && u.Host != "" {
				host = u.Hostname()
			} else if h, _, err := net.SplitHostPort(v); err == nil {
				host = h
			}
			sc.add("<host>", host, false)
		case configIdentKey.MatchString(key):
			sc.add("<name>", v, false)
		}
	}
}
