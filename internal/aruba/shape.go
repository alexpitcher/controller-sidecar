package aruba

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// ProbeAllowed reports whether probe-shape may run a show command: for
// Instant, the commands the REST API Guide lists as supported by the
// monitoring API; for a controller, the three the reader uses, plus show ap database (APs that
// are down) and show version (a command that answers as text, not a table).
func ProbeAllowed(typ, cmd string) bool {
	if strings.ContainsAny(cmd, "|;&\n\r") {
		return false
	}
	var ok []string
	switch typ {
	case "aruba-instant":
		ok = []string{"show aps", "show clients", "show client debug", "show clients debug", "show network", "show stats ap", "show version",
			"show summary", "show ap-env", "show running-config", "show wired-port-settings", "show port status"}
	case "aruba-aos8":
		ok = []string{"show ap active", "show ap bss-table", "show ap association", "show ap database", "show ap radio-summary", "show version"}
	}
	for _, p := range ok {
		if cmd == p || strings.HasPrefix(cmd, p+" ") {
			return true
		}
	}
	return false
}

var (
	looksLikeID = regexp.MustCompile(`(?i)[0-9a-f]{2}([:-][0-9a-f]{2}){5}|\d{1,3}(\.\d{1,3}){3}|[0-9a-f:]*::[0-9a-f:]*`)
	smallNumber = regexp.MustCompile(`^-?\d{1,4}$`)
	keyword     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.\-]*$`)
)

// TextShape describes CLI text without any of its values: each table's title,
// column names and row count, and the keys of "key:value" lines. With config
// set (a running configuration, where every line starts with a keyword) other
// lines are given as their first word, arguments replaced by "<arg>" unless
// they are small numbers; otherwise such lines are only counted, because a
// table that failed to parse would put a name first. Anything that still
// looks like an address is dropped. The result is safe to paste into a report.
func TextShape(text string, config bool) []string {
	text = strings.ReplaceAll(text, "\r", "")
	set := map[string]bool{}
	var out []string
	for _, t := range parseTables(text) {
		out = append(out, fmt.Sprintf("table %q: %d row(s); columns: %s", t.Title, len(t.Rows), strings.Join(t.Header, " | ")))
	}
	lines := strings.Split(text, "\n")
	skip := map[int]bool{}
	other := 0
	for i := 1; i < len(lines); i++ {
		if isRuler(lines[i]) {
			skip[i], skip[i-1] = true, true
			if !(i+2 < len(lines) && isRuler(lines[i+2])) {
				for j := i + 1; j < len(lines) && strings.TrimSpace(lines[j]) != ""; j++ {
					skip[j] = true
				}
			}
		}
	}
	for i, l := range lines {
		l = strings.TrimSpace(l)
		if skip[i] || l == "" || strings.HasPrefix(l, "COMMAND=") || strings.HasPrefix(l, "cli output") {
			continue
		}
		if k, _, ok := strings.Cut(l, ":"); ok && len(k) <= 48 && !strings.ContainsAny(k, `"=`) && !looksLikeID.MatchString(l) {
			set["key "+fmt.Sprintf("%q", strings.TrimSpace(k))] = true
			continue
		}
		f := strings.Fields(l)
		if !config {
			other++
			continue
		}
		if !keyword.MatchString(f[0]) {
			continue
		}
		for i := 1; i < len(f); i++ {
			if !smallNumber.MatchString(f[i]) {
				f[i] = "<arg>"
			}
		}
		set["line "+strings.Join(f, " ")] = true
	}
	var rest []string
	for l := range set {
		rest = append(rest, l)
	}
	sort.Strings(rest)
	out = append(out, rest...)
	if other > 0 {
		out = append(out, fmt.Sprintf("%d other line(s), not shown", other))
	}
	kept := out[:0]
	for _, l := range out {
		if !looksLikeID.MatchString(l) {
			kept = append(kept, l)
		}
	}
	return kept
}

// ShowRaw runs one show command and returns the controller's reply as sent.
// An expired session is renewed once.
func (c *AOS8Client) ShowRaw(ctx context.Context, cmd string) ([]byte, error) {
	c.mu.Lock()
	have := c.uid != ""
	c.mu.Unlock()
	if !have {
		if err := c.login(ctx); err != nil {
			return nil, err
		}
	}
	q := url.Values{"command": {cmd}}
	body, status, err := c.get(ctx, "/v1/configuration/showcommand", q)
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnauthorized {
		if err := c.login(ctx); err != nil {
			return nil, err
		}
		if body, status, err = c.get(ctx, "/v1/configuration/showcommand", q); err != nil {
			return nil, err
		}
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("aruba-aos8: %q: HTTP %d", cmd, status)
	}
	return body, nil
}
