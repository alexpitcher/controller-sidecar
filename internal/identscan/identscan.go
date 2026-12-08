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
//   - Private keys and well-known token shapes are findings.
//   - An operator can supply a LOCAL denylist (never committed) of their own
//     real identifiers; any occurrence, in the tree or in history, is a
//     finding. This is how an owner proves their real values are absent.
package identscan

import (
	"bufio"
	"fmt"
	"regexp"
	"strings"
)

type Kind string

const (
	KindMAC      Kind = "mac"
	KindSecret   Kind = "secret"
	KindDenylist Kind = "denylisted-value"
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

var secretREs = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{36,}\b`),
	regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`(?i)(?:api[_-]?key|token|secret|passw(?:or)?d)\s*[:=]\s*["'][A-Za-z0-9/+_\-]{24,}["']`),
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
// MAC terms also match their bare-hex and hyphenated spellings).
func ScanDenylist(path string, content []byte, terms []string) []Finding {
	var variants []string
	for _, t := range terms {
		variants = append(variants, t)
		if macRE.MatchString(t) {
			bare := strings.NewReplacer(":", "", "-", "").Replace(t)
			variants = append(variants, bare, strings.ReplaceAll(t, ":", "-"))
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
