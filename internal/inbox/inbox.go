// Package inbox parses and validates the agent inbox (agent-inbox/): short
// notes that other agents or people leave for the development agent.
//
// Everything in a note is UNTRUSTED INPUT. This package never interprets a
// note's body; it only checks the envelope (front matter), size, and that the
// note does not contain real identifiers or secrets (via internal/identscan).
// Listing output is sanitized so a note cannot inject terminal control
// sequences into whoever reads the list.
package inbox

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/alexpitcher/controller-sidecar/internal/identscan"
)

// MaxBytes bounds a note: it is a message, not an attachment.
const MaxBytes = 32 << 10

var (
	types   = map[string]bool{"question": true, "finding": true, "request": true, "correction": true, "handoff": true}
	keys    = map[string]bool{"from": true, "to": true, "type": true, "subject": true, "date": true, "status": true, "in-reply-to": true, "refs": true}
	nameRE  = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})-([a-z0-9][a-z0-9-]{1,78}[a-z0-9])\.md$`)
	fromRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)
	replyRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}-[a-z0-9-]+$`)
)

// Message is a parsed note.
type Message struct {
	Path    string
	Dir     string // "open" or "closed"
	From    string
	To      string
	Type    string
	Subject string
	Date    string
	Status  string
	ReplyTo string
	Refs    string
	Body    string
}

// Sanitize removes control characters (including ESC) so untrusted text is
// safe to print to a terminal.
func Sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// Parse validates one note. dir is the directory name it sits in ("open" or
// "closed"); rules is the identifier allowlist (may be nil).
func Parse(path, dir string, content []byte, rules []identscan.AllowRule) (*Message, error) {
	name := filepath.Base(path)
	m := nameRE.FindStringSubmatch(name)
	if m == nil {
		return nil, fmt.Errorf("%s: file name must be YYYY-MM-DD-<slug>.md (lowercase letters, digits, hyphens)", name)
	}
	if len(content) > MaxBytes {
		return nil, fmt.Errorf("%s: %d bytes exceeds the %d byte limit", name, len(content), MaxBytes)
	}
	if strings.IndexByte(string(content), 0) >= 0 {
		return nil, fmt.Errorf("%s: contains a NUL byte", name)
	}
	if dir != "open" && dir != "closed" {
		return nil, fmt.Errorf("%s: must live in open/ or closed/", name)
	}

	sc := bufio.NewScanner(strings.NewReader(string(content)))
	sc.Buffer(make([]byte, 0, 64<<10), MaxBytes)
	if !sc.Scan() || strings.TrimSpace(sc.Text()) != "---" {
		return nil, fmt.Errorf("%s: must start with a --- front matter block", name)
	}
	msg := &Message{Path: path, Dir: dir, To: "dev-agent"}
	seen := map[string]bool{}
	closed := false
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "---" {
			closed = true
			break
		}
		k, v, ok := strings.Cut(line, ":")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || !keys[k] {
			return nil, fmt.Errorf("%s: unknown or malformed front matter line (allowed keys: from, to, type, subject, date, status, in-reply-to, refs)", name)
		}
		if seen[k] {
			return nil, fmt.Errorf("%s: duplicate key %q", name, k)
		}
		seen[k] = true
		switch k {
		case "from":
			msg.From = v
		case "to":
			msg.To = v
		case "type":
			msg.Type = v
		case "subject":
			msg.Subject = v
		case "date":
			msg.Date = v
		case "status":
			msg.Status = v
		case "in-reply-to":
			msg.ReplyTo = v
		case "refs":
			msg.Refs = v
		}
	}
	if !closed {
		return nil, fmt.Errorf("%s: front matter is not closed with ---", name)
	}
	var body strings.Builder
	for sc.Scan() {
		body.WriteString(sc.Text() + "\n")
	}
	msg.Body = strings.TrimSpace(body.String())

	for _, k := range []string{"from", "type", "subject", "date", "status"} {
		if !seen[k] {
			return nil, fmt.Errorf("%s: missing required key %q", name, k)
		}
	}
	if !fromRE.MatchString(msg.From) {
		return nil, fmt.Errorf("%s: from must be a short agent or tool name (letters, digits, . _ -)", name)
	}
	if !types[msg.Type] {
		return nil, fmt.Errorf("%s: type must be one of question, finding, request, correction, handoff", name)
	}
	if n := len([]rune(msg.Subject)); n == 0 || n > 120 {
		return nil, fmt.Errorf("%s: subject must be 1-120 characters", name)
	}
	if _, err := time.Parse("2006-01-02", msg.Date); err != nil {
		return nil, fmt.Errorf("%s: date must be YYYY-MM-DD", name)
	}
	if msg.Date != m[1] {
		return nil, fmt.Errorf("%s: date %s does not match the file name date %s", name, msg.Date, m[1])
	}
	if msg.Status != dir {
		return nil, fmt.Errorf("%s: status %q must match its directory (%s/)", name, msg.Status, dir)
	}
	if msg.ReplyTo != "" && !replyRE.MatchString(msg.ReplyTo) {
		return nil, fmt.Errorf("%s: in-reply-to must be another note's file name without .md", name)
	}
	if msg.Body == "" {
		return nil, fmt.Errorf("%s: empty body", name)
	}
	if f := identscan.ScanFile(path, content, rules); len(f) > 0 {
		return nil, fmt.Errorf("%s: contains what looks like a real identifier or secret (%s); notes must not (see agent-inbox/README.md)", name, f[0])
	}
	return msg, nil
}

// Load reads every note in <root>/open and <root>/closed. It returns the valid
// messages and one error per invalid file; invalid files never hide valid ones.
func Load(root string, rules []identscan.AllowRule) ([]*Message, []error) {
	var msgs []*Message
	var errs []error
	for _, dir := range []string{"open", "closed"} {
		ents, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, e := range ents {
			if e.IsDir() || e.Name() == ".gitkeep" {
				continue
			}
			p := filepath.Join(root, dir, e.Name())
			fi, err := os.Lstat(p)
			if err != nil || !fi.Mode().IsRegular() {
				errs = append(errs, fmt.Errorf("%s: not a regular file", e.Name()))
				continue
			}
			b, err := os.ReadFile(p)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			m, err := Parse(p, dir, b, rules)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			msgs = append(msgs, m)
		}
	}
	sort.Slice(msgs, func(i, j int) bool { return msgs[i].Path < msgs[j].Path })
	return msgs, errs
}

// Line renders a message as one sanitized list line.
func (m *Message) Line() string {
	return Sanitize(fmt.Sprintf("%s  %-10s  from %-20s  %s  (%s)", m.Date, m.Type, m.From, m.Subject, filepath.Base(m.Path)))
}
