package emu

// controller-sidecar addition: nothing controller-supplied is logged verbatim.
//
// A controller's mgmt_cfg carries the adoption authkey (the inform session
// itself parses an `authkey=` line out of it), and error response bodies are
// attacker- or controller-controlled text. Raw values must never reach logs,
// because the logs are not protected the way the 0600 state files are.

import (
	"regexp"
	"strings"
	"unicode"
)

// safeMgmtKeys are the only mgmt_cfg properties whose VALUES may be logged.
// Anything else is logged by name only, with the value replaced.
var safeMgmtKeys = map[string]bool{"cfgversion": true, "use_aes_gcm": true}

// redactMgmtCfg summarizes a mgmt_cfg body for logging: allowlisted values are
// shown, every other value (authkey included) is redacted, malformed lines are
// reduced to a count.
func redactMgmtCfg(text string) string {
	var out []string
	malformed := 0
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			malformed++
			continue
		}
		if safeMgmtKeys[k] {
			out = append(out, k+"="+sanitizeLog(strings.TrimSpace(v), 64))
		} else {
			out = append(out, sanitizeLog(k, 40)+"=<redacted>")
		}
	}
	if malformed > 0 {
		out = append(out, "(+malformed lines)")
	}
	return strings.Join(out, " ")
}

var (
	// 32 hex digits is the shape of an adoption authkey; also redact anything
	// that follows a credential-looking name.
	hex32RE    = regexp.MustCompile(`(?i)\b[0-9a-f]{32}\b`)
	secretKVRE = regexp.MustCompile(`(?i)(auth[_-]?key|authkey|key|token|secret|passw(?:or)?d|cookie)(["'\s:=]+)[^\s"',&}]+`)
)

// sanitizeLog makes controller-supplied text safe to log: control characters
// removed, credential-shaped content redacted, length bounded.
func sanitizeLog(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = hex32RE.ReplaceAllString(s, "<redacted>")
	s = secretKVRE.ReplaceAllString(s, "$1$2<redacted>")
	if max > 0 && len(s) > max {
		s = s[:max] + "...(truncated)"
	}
	return s
}
