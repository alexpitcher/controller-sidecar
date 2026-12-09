package inbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func note(extra string) string {
	return "---\nfrom: review-agent\ntype: finding\nsubject: Port 29 may be the management port\ndate: 2026-11-13\nstatus: open\n" + extra + "---\nThe controller DB diagram shows a lone port 29.\n"
}

const goodName = "2026-11-13-port-29-note.md"

func TestValidNote(t *testing.T) {
	m, err := Parse(goodName, "open", []byte(note("refs: docs/10b-implementation-notes.md\n")), nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.From != "review-agent" || m.Type != "finding" || m.To != "dev-agent" || m.Refs == "" || !strings.Contains(m.Body, "port 29") {
		t.Fatalf("%+v", m)
	}
}

func TestEnvelopeRules(t *testing.T) {
	base := note("")
	cases := map[string]struct {
		name, dir, content, want string
	}{
		"bad file name":   {"note.md", "open", base, "YYYY-MM-DD"},
		"uppercase name":  {"2026-11-13-Note.md", "open", base, "YYYY-MM-DD"},
		"wrong dir":       {goodName, "inbox", base, "open/ or closed/"},
		"status mismatch": {goodName, "closed", base, "must match its directory"},
		"date mismatch":   {"2026-11-14-port-29-note.md", "open", base, "does not match the file name"},
		"no front matter": {goodName, "open", "hello\n", "front matter"},
		"unclosed":        {goodName, "open", "---\nfrom: a\n", "not closed"},
		"unknown key":     {goodName, "open", note("password: x\n"), "unknown or malformed"},
		"duplicate key":   {goodName, "open", note("from: other\n"), "duplicate key"},
		"missing key":     {goodName, "open", strings.Replace(base, "type: finding\n", "", 1), "missing required key"},
		"bad type":        {goodName, "open", strings.Replace(base, "finding", "command", 1), "type must be one of"},
		"bad date":        {"2026-13-45-x-note.md", "open", strings.ReplaceAll(base, "2026-11-13", "2026-13-45"), "YYYY-MM-DD"},
		"bad from":        {goodName, "open", strings.Replace(base, "review-agent", "a b;rm -rf", 1), "from must be"},
		"long subject":    {goodName, "open", strings.Replace(base, "Port 29 may be the management port", strings.Repeat("x", 121), 1), "subject must be"},
		"bad reply ref":   {goodName, "open", note("in-reply-to: ../../etc/passwd\n"), "in-reply-to"},
		"empty body":      {goodName, "open", strings.Split(base, "---\nThe controller")[0] + "---\n\n", "empty body"},
		"too big":         {goodName, "open", base + strings.Repeat("x", MaxBytes), "exceeds"},
		"nul byte":        {goodName, "open", base + "\x00", "NUL"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(c.name, c.dir, []byte(c.content), nil)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want error containing %q, got %v", c.want, err)
			}
		})
	}
}

func TestNotesMayNotCarryIdentifiersOrSecrets(t *testing.T) {
	for name, body := range map[string]string{
		"vendor mac": "the switch is 00:1b:44:11:3a:b7 on my bench",
		"token":      "use api_" + "key = \"abcdefghijklmnopqrstuvwxyz012345\"",
		"key block":  "-----BEGIN OPENSSH " + "PRIVATE KEY-----",
	} {
		_, err := Parse(goodName, "open", []byte(note("")+body+"\n"), nil)
		if err == nil || !strings.Contains(err.Error(), "real identifier or secret") {
			t.Errorf("%s must be refused: %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "00:1b:44:09") {
			t.Errorf("%s: the error must not repeat the value", name)
		}
	}
	// virtual (locally administered) values are fine
	if _, err := Parse(goodName, "open", []byte(note("")+"use 02:00:00:aa:00:01 instead\n"), nil); err != nil {
		t.Fatalf("virtual MACs are allowed: %v", err)
	}
}

func TestSanitizeStripsTerminalControlSequences(t *testing.T) {
	got := Sanitize("ok\x1b[2J\x1b]0;pwned\x07 done\r\nnext")
	if strings.ContainsAny(got, "\x1b\x07\r\n") {
		t.Fatalf("control characters survived: %q", got)
	}
	m := &Message{Path: "x/2026-11-13-a-b.md", Date: "2026-11-13", Type: "finding", From: "a", Subject: "hi\x1b[31m red"}
	if strings.Contains(m.Line(), "\x1b") {
		t.Fatalf("list line carries an escape: %q", m.Line())
	}
}

func TestLoadSeparatesGoodFromBad(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"open", "closed"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	os.WriteFile(filepath.Join(root, "open", ".gitkeep"), nil, 0o644)
	os.WriteFile(filepath.Join(root, "open", goodName), []byte(note("")), 0o644)
	os.WriteFile(filepath.Join(root, "open", "2026-11-13-broken-one.md"), []byte("nonsense"), 0o644)
	closedNote := strings.Replace(note(""), "status: open", "status: closed", 1)
	os.WriteFile(filepath.Join(root, "closed", "2026-11-13-old-note.md"), []byte(closedNote), 0o644)
	os.Symlink("/etc/hostname", filepath.Join(root, "open", "2026-11-13-link-note.md"))

	msgs, errs := Load(root, nil)
	if len(msgs) != 2 || len(errs) != 2 {
		t.Fatalf("msgs=%d errs=%v", len(msgs), errs)
	}
	var sawLink bool
	for _, e := range errs {
		if strings.Contains(e.Error(), "not a regular file") {
			sawLink = true
		}
	}
	if !sawLink {
		t.Error("a symlink must be refused, not followed")
	}
	if _, errs := Load(t.TempDir(), nil); len(errs) == 0 {
		t.Error("a missing inbox is an error")
	}
}
