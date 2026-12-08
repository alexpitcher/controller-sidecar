package capture

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	// a JSON string that is one "key=value" config line (sanitized config text)
	cfgLineTokRE = regexp.MustCompile(`^"[A-Za-z0-9_.\-\[\]:/]{1,160}=`)
	hex32RE      = regexp.MustCompile(`(?i)\b[0-9a-f]{32}\b`)
	hex12RE      = regexp.MustCompile(`(?i)\b[0-9a-f]{12}\b`)
	// JSON string tokens: bare-hex shapes are only meaningful INSIDE strings (a
	// 12-digit decimal byte counter is a number, not a MAC).
	jsonStringRE = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	secretKVRE   = regexp.MustCompile(`(?i)(?:authkey|token|secret|passw(?:or)?d|passphrase|psk)["']?\s*[:=]\s*["']?[A-Za-z0-9/+_\-]{8,}`)
	privKeyRE    = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)
	pseudoMAC    = regexp.MustCompile(`(?i)^02(?::[0-9a-f]{2}){5}$`)
	pseudoIPNet  = &net.IPNet{IP: net.IPv4(10, 254, 0, 0), Mask: net.CIDRMask(16, 32)}
)

// Finding is one thing a capture file still contains that must not be shared.
type Finding struct {
	File string
	Line int
	What string
}

func (f Finding) String() string { return fmt.Sprintf("%s:%d: %s", f.File, f.Line, f.What) }

// Check scans every capture file in dir and reports anything that is not one of
// this package's own pseudonyms: a MAC that is not a locally administered
// pseudonym, an IPv4 outside the pseudonym range, key-looking hex, 12-digit bare
// hex that is not a pseudonym, credential assignments, or key blocks. Findings
// never repeat the matched value.
func Check(dir string) ([]Finding, int, error) { return CheckWith(dir, Options{}) }

// Options tune Check.
type Options struct {
	// AllowFull accepts a capture that holds controller replies kept whole
	// (lab -capture-full-replies). Without it such a file is reported: it is
	// LOCAL ONLY and must be read by a person before it is shared.
	AllowFull bool
}

// CheckWith is Check with options.
func CheckWith(dir string, opt Options) ([]Finding, int, error) {
	files, err := filepath.Glob(filepath.Join(dir, "capture-*.jsonl"))
	if err != nil {
		return nil, 0, err
	}
	sort.Strings(files)
	var out []Finding
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, 0, err
		}
		for i, line := range strings.Split(string(b), "\n") {
			n := i + 1
			base := filepath.Base(f)
			for _, m := range macRE.FindAllString(line, -1) {
				if !pseudoMAC.MatchString(strings.ReplaceAll(m, "-", ":")) {
					out = append(out, Finding{base, n, "a MAC address that is not a capture pseudonym"})
				}
			}
			for _, ip := range ipv4RE.FindAllString(line, -1) {
				if p := net.ParseIP(ip); p != nil && !pseudoIPNet.Contains(p) && !p.IsUnspecified() {
					out = append(out, Finding{base, n, "an IPv4 address outside the pseudonym range"})
				}
			}
			if !opt.AllowFull && strings.Contains(line, `"local_only":true`) {
				out = append(out, Finding{base, n, "full controller replies (LOCAL ONLY): read it by hand before sharing, then run capture-check -reviewed-full"})
			}
			for _, tok := range jsonStringRE.FindAllString(line, -1) {
				// config text (system_cfg, mgmt_cfg) is key=value lines: dotted
				// KEYS are schema, not host names, so look at the values only
				scan := tok
				if (strings.Contains(tok, `\n`) && strings.Contains(tok, "=")) || cfgLineTokRE.MatchString(tok) {
					scan = cfgValuesOnly(tok)
				}
				for _, m := range ipv6RE.FindAllString(scan, -1) {
					if !strings.HasPrefix(strings.ToLower(m), "2001:db8:ffff:") {
						out = append(out, Finding{base, n, "an IPv6 address outside the pseudonym range"})
					}
				}
				for _, m := range hostRE.FindAllString(scan, -1) {
					if isDomainLike(m) {
						out = append(out, Finding{base, n, "a host or domain name (not a capture pseudonym)"})
					}
				}
				if hex32RE.MatchString(tok) {
					out = append(out, Finding{base, n, "32 hex digits in a string (the shape of an adoption key)"})
				}
				if hex12RE.MatchString(tok) {
					out = append(out, Finding{base, n, "12 bare hex digits in a string (the shape of an unseparated MAC)"})
				}
			}
			if secretKVRE.MatchString(line) {
				out = append(out, Finding{base, n, "a credential-looking assignment"})
			}
			if privKeyRE.MatchString(line) {
				out = append(out, Finding{base, n, "a private key block"})
			}
		}
	}
	return out, len(files), nil
}

// cfgValuesOnly keeps the value part of each key=value segment of a JSON-escaped
// multiline string (segments are separated by the two characters \n).
func cfgValuesOnly(tok string) string {
	var out []string
	for _, seg := range strings.Split(tok, `\n`) {
		if i := strings.Index(seg, "="); i >= 0 {
			seg = seg[i+1:]
		} else if strings.HasPrefix(strings.TrimLeft(seg, `" `), "#") {
			continue
		}
		out = append(out, seg)
	}
	return strings.Join(out, " ")
}
