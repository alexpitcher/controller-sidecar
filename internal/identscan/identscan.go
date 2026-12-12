// Package identscan finds identifiers and secrets that must not be committed
// (AGENTS.md: "Keep secrets out of Git, including ... local serial/MAC
// identifiers and SSIDs"). It exists because that rule was broken once by
// accident (a real device MAC copied into a test), so it is now enforced by
// the build.
//
// Rules:
//   - A MAC-looking string is a finding unless it is locally administered
//     (the second hex digit of the first octet is 2, 6, a or e: every virtual
//     address this project generates is) or an allowlist rule matches that
//     path and that exact value.
//   - A MAC written as a decimal integer is a finding on the same terms. Some
//     devices key their JSON by the address read as a little-endian 48-bit
//     number (first octet in the low byte; seen on Nokia Beacons, 2026-12-09),
//     which no hex pattern catches. Only the two places that form is known to
//     appear are checked, an all-digit JSON key and a "router-id" value:
//     any long number could otherwise be mistaken for one.
//   - Private keys and well-known token shapes are findings.
//   - A Wi-Fi password in a device reply is a finding: a JSON key such as
//     PreSharedKey with any value other than an empty one or a "<...>"
//     placeholder. Nokia Beacons return the password as readable text in their
//     wireless settings (docs/32), so a capture that was not scrubbed must not
//     be committable as a fixture.
//   - An operator can supply a LOCAL denylist (never committed) of their own
//     real identifiers; any occurrence, in the tree or in history, is a
//     finding. This is how an owner proves their real values are absent.
package identscan

import (
	"bufio"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type Kind string

const (
	KindMAC      Kind = "mac"
	KindSecret   Kind = "secret"
	KindDenylist Kind = "denylisted-value"
	// KindPrefix is a private (RFC 1918) network written in the short form
	// some devices print: fewer than four octets and a length ("a.b.c/24").
	KindPrefix Kind = "private-network-prefix"
)

type Finding struct {
	Path string
	Line int
	Kind Kind
	// Masked is a shortened form of the match: reports must not spread the very
	// value they flag.
	Masked string
}

func (f Finding) String() string {
	return fmt.Sprintf("%s:%d: %s %s", f.Path, f.Line, f.Kind, f.Masked)
}

var macRE = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?:[:-][0-9a-f]{2}){5}\b`)

// decMACREs find a decimal integer in the positions where a device is known to
// write a MAC as a number; the digits are the first submatch.
var decMACREs = []*regexp.Regexp{
	regexp.MustCompile(`"(\d{9,15})"\s*:`),
	regexp.MustCompile(`(?i)"router-id(?:-str)?"\s*:\s*"?(\d{9,15})\b`),
}

// macFromLittleEndian reads n as a 48-bit integer whose low byte is the first
// octet of a MAC. ok=false when n does not fit in 48 bits.
func macFromLittleEndian(digits string) (mac string, ok bool) {
	n, err := strconv.ParseUint(digits, 10, 64)
	if err != nil || n >= 1<<48 {
		return "", false
	}
	var b [6]string
	for i := range b {
		b[i] = fmt.Sprintf("%02x", byte(n>>(8*i)))
	}
	return strings.Join(b[:], ":"), true
}

// decimalForms returns a canonical MAC as a decimal integer in both byte
// orders, for the denylist.
func decimalForms(mac string) []string {
	hex := strings.NewReplacer(":", "", "-", "").Replace(mac)
	be, err := strconv.ParseUint(hex, 16, 64)
	if err != nil || len(hex) != 12 {
		return nil
	}
	var le uint64
	for i := 0; i < 6; i++ {
		le |= (be >> (8 * (5 - i)) & 0xff) << (8 * i)
	}
	return []string{strconv.FormatUint(le, 10), strconv.FormatUint(be, 10)}
}

// shortPrefixRE finds a private network prefix written with two or three
// octets and a length, the form Junos prints for a network whose last octets
// are zero ("a.b.c/24" for a.b.c.0/24). A real one of a lab's management
// network went into a published fixture in that form: the scrub of the time
// looked for four octets (2026-12-11). The first submatch is the prefix.
//
// It must not follow a digit, a letter, ".", "/", "-" or "_" (so "ge-10/0/8"
// and "1/1/10/8" are not prefixes) and must not be followed by a digit, "."
// or "/". A one-octet form ("10/8") is not looked for: with the trailing
// zero octets dropped it can only be a whole block, which names no network.
var shortPrefixRE = regexp.MustCompile(`(?:^|[^0-9A-Za-z./_-])((?:10\.\d{1,3}(?:\.\d{1,3})?|172\.(?:1[6-9]|2\d|3[01])(?:\.\d{1,3})?|192\.168(?:\.\d{1,3})?)/\d{1,2})(?:[^0-9./]|$)`)

// wholeBlock are the RFC 1918 blocks themselves in that form: they name no
// particular network.
var wholeBlock = map[string]bool{"172.16/12": true, "192.168/16": true}

// shortPrefixes returns the private short-form prefixes of a line.
func shortPrefixes(l string) []string {
	var out []string
	for len(l) > 0 {
		loc := shortPrefixRE.FindStringSubmatchIndex(l)
		if loc == nil {
			break
		}
		p := l[loc[2]:loc[3]]
		ok := !wholeBlock[p]
		// every octet at most 255 and the length at most 32
		addr, length, _ := strings.Cut(p, "/")
		for _, o := range strings.Split(addr, ".") {
			if n, err := strconv.Atoi(o); err != nil || n > 255 {
				ok = false
			}
		}
		if n, err := strconv.Atoi(length); err != nil || n > 32 {
			ok = false
		}
		if ok {
			out = append(out, p)
		}
		l = l[loc[3]:] // the character after the match may start the next one
	}
	return out
}

var secretREs = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{36,}\b`),
	regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`(?i)(?:api[_-]?key|token|secret|passw(?:or)?d)\s*[:=]\s*["'][A-Za-z0-9/+_\-]{24,}["']`),
}

// wifiKeyRE finds a JSON key that holds Wi-Fi key material and its string
// value (the first submatch).
var wifiKeyRE = regexp.MustCompile(`(?i)"(?:PreSharedKey|KeyPassphrase|SAEPassphrase|WEPKey|radiusPassword)"\s*:\s*"([^"]*)"`)

// placeholder reports whether a value is empty or a scrubbing placeholder
// such as "<REDACTED>".
func placeholder(v string) bool {
	return v == "" || (strings.HasPrefix(v, "<") && strings.HasSuffix(v, ">"))
}

// LocallyAdministered reports whether mac has the locally-administered bit set
// (so it cannot be a vendor-assigned hardware address).
func LocallyAdministered(mac string) bool {
	if len(mac) < 2 {
		return false
	}
	c := strings.ToLower(mac)[1]
	return c == '2' || c == '6' || c == 'a' || c == 'e'
}

// AllowRule permits MACs matching Value (a regexp, whole-match, case
// insensitive) in files whose path matches Glob.
type AllowRule struct {
	glob  *regexp.Regexp
	value *regexp.Regexp
	Raw   string
}

// globToRE: "**" matches any characters including "/", "*" any but "/".
func globToRE(g string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(g); i++ {
		switch {
		case strings.HasPrefix(g[i:], "**"):
			b.WriteString(".*")
			i++
		case g[i] == '*':
			b.WriteString("[^/]*")
		case g[i] == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(g[i])))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// ParseAllowlist reads "glob<TAB>regexp" lines; "#" starts a comment.
func ParseAllowlist(src string) ([]AllowRule, error) {
	var rules []AllowRule
	sc := bufio.NewScanner(strings.NewReader(src))
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("allowlist line %d: want <glob><TAB><regexp>", n)
		}
		g, err := globToRE(strings.TrimSpace(parts[0]))
		if err != nil {
			return nil, fmt.Errorf("allowlist line %d: %w", n, err)
		}
		v, err := regexp.Compile("(?i)^(?:" + strings.TrimSpace(parts[1]) + ")$")
		if err != nil {
			return nil, fmt.Errorf("allowlist line %d: %w", n, err)
		}
		rules = append(rules, AllowRule{glob: g, value: v, Raw: line})
	}
	return rules, sc.Err()
}

func allowed(rules []AllowRule, path, mac string) bool {
	for _, r := range rules {
		if r.glob.MatchString(path) && r.value.MatchString(mac) {
			return true
		}
	}
	return false
}

func mask(s string) string {
	if len(s) <= 6 {
		return strings.Repeat("*", len(s))
	}
	return s[:4] + strings.Repeat("*", len(s)-4)
}

// ScanFile scans one file's content for MACs and secrets.
func ScanFile(path string, content []byte, rules []AllowRule) []Finding {
	var out []Finding
	line := 0
	for _, l := range strings.Split(string(content), "\n") {
		line++
		for _, m := range macRE.FindAllString(l, -1) {
			norm := strings.ReplaceAll(strings.ToLower(m), "-", ":")
			if LocallyAdministered(norm) || allowed(rules, path, norm) {
				continue
			}
			out = append(out, Finding{path, line, KindMAC, mask(m)})
		}
		for _, re := range decMACREs {
			for _, m := range re.FindAllStringSubmatch(l, -1) {
				norm, ok := macFromLittleEndian(m[1])
				if !ok || LocallyAdministered(norm) || allowed(rules, path, norm) {
					continue
				}
				out = append(out, Finding{path, line, KindMAC, mask(m[1])})
			}
		}
		for _, p := range shortPrefixes(l) {
			if allowed(rules, path, p) {
				continue
			}
			out = append(out, Finding{path, line, KindPrefix, mask(p)})
		}
		for _, m := range wifiKeyRE.FindAllStringSubmatch(l, -1) {
			if !placeholder(m[1]) {
				out = append(out, Finding{path, line, KindSecret, mask(m[0])})
			}
		}
		for _, re := range secretREs {
			if m := re.FindString(l); m != "" {
				out = append(out, Finding{path, line, KindSecret, mask(m)})
			}
		}
	}
	return out
}

// ParseDenylist reads one term per line ("#" comments, blanks ignored). Terms
// shorter than 6 characters are rejected: they would match everything.
func ParseDenylist(src string) ([]string, error) {
	var terms []string
	sc := bufio.NewScanner(strings.NewReader(src))
	for sc.Scan() {
		t := strings.TrimSpace(sc.Text())
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if len(t) < 6 {
			return nil, fmt.Errorf("denylist term %q is too short to be a meaningful identifier", mask(t))
		}
		terms = append(terms, strings.ToLower(t))
	}
	return terms, sc.Err()
}

// ScanDenylist finds any occurrence of a denylisted term (case-insensitive;
// MAC terms also match their bare-hex and hyphenated spellings, and the
// address written as a decimal integer in either byte order).
func ScanDenylist(path string, content []byte, terms []string) []Finding {
	var variants []string
	for _, t := range terms {
		variants = append(variants, t)
		if macRE.MatchString(t) {
			bare := strings.NewReplacer(":", "", "-", "").Replace(t)
			variants = append(variants, bare, strings.ReplaceAll(t, ":", "-"))
			variants = append(variants, decimalForms(t)...)
		}
	}
	var out []Finding
	line := 0
	for _, l := range strings.Split(strings.ToLower(string(content)), "\n") {
		line++
		for _, v := range variants {
			if strings.Contains(l, v) {
				out = append(out, Finding{path, line, KindDenylist, mask(v)})
				break
			}
		}
	}
	return out
}
