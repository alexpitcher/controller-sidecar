package main

// inbox: list (and validate) the agent inbox. Reads local files only. Note
// bodies are never printed or interpreted here; list lines are sanitized.

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/alexpitcher/controller-sidecar/internal/identscan"
	"github.com/alexpitcher/controller-sidecar/internal/inbox"
)

func inboxMain(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("inbox", flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", "agent-inbox", "inbox directory")
	all := fs.Bool("all", false, "also list closed notes")
	check := fs.Bool("check", false, "validate every note; exit non-zero if any is malformed (CI)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var rules []identscan.AllowRule
	if b, err := os.ReadFile(defaultAllowlist); err == nil {
		rules, _ = identscan.ParseAllowlist(string(b))
	}
	msgs, errs := inbox.Load(*dir, rules)

	open := 0
	for _, m := range msgs {
		if m.Dir == "open" {
			open++
		}
		if m.Dir == "open" || *all {
			fmt.Fprintf(out, "[%s] %s\n", m.Dir, m.Line())
		}
	}
	for _, e := range errs {
		fmt.Fprintf(out, "invalid: %s\n", inbox.Sanitize(e.Error()))
	}
	fmt.Fprintf(out, "%d open, %d closed, %d invalid\n", open, len(msgs)-open, len(errs))
	if *check && len(errs) > 0 {
		return fmt.Errorf("%d invalid inbox note(s)", len(errs))
	}
	return nil
}
