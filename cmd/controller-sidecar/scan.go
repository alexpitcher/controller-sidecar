package main

// scan-identifiers: fail the build if a real-looking identifier or a secret is
// tracked by git (see internal/identscan). Reads files only; no network.
//
//	controller-sidecar scan-identifiers [-allowlist f] [-denylist f] [-history]
//
// -denylist (or $SIDECAR_DENYLIST) names a LOCAL, uncommitted file of the maintainer's
// real identifiers, one per line; any occurrence in tracked files is a
// finding. With -history, every commit is searched too, which is how to prove
// a scrub worked.

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/identscan"
)

const defaultAllowlist = "scripts/identifier-allowlist.txt"

func scanMain(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("scan-identifiers", flag.ContinueOnError)
	fs.SetOutput(out)
	allow := fs.String("allowlist", defaultAllowlist, "allowlist file (glob<TAB>regexp)")
	deny := fs.String("denylist", os.Getenv("SIDECAR_DENYLIST"), "local file of real identifiers that must never appear (default $SIDECAR_DENYLIST)")
	history := fs.Bool("history", false, "with a denylist: also search every commit")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var rules []identscan.AllowRule
	if b, err := os.ReadFile(*allow); err == nil {
		if rules, err = identscan.ParseAllowlist(string(b)); err != nil {
			return err
		}
	} else if *allow != defaultAllowlist {
		return err
	}
	var terms []string
	if *deny != "" {
		b, err := os.ReadFile(*deny)
		if err != nil {
			return err
		}
		if terms, err = identscan.ParseDenylist(string(b)); err != nil {
			return err
		}
	}

	// Scan tracked files AND untracked-but-not-ignored ones: a new file must be
	// checked before `git add`, not after (this gap once let a real identifier
	// reach a commit). Git-ignored files (the local denylist, state/, configs)
	// are not scanned.
	files, err := gitLines("ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return fmt.Errorf("scan needs a git repository: %w", err)
	}
	tracked, err := gitLines("ls-files", "-z")
	if err != nil {
		return err
	}
	// A tracked denylist would publish the very identifiers it exists to keep
	// out of the repository. Refuse it outright.
	denyPath := ""
	if *deny != "" {
		d := filepath.Clean(*deny)
		if filepath.IsAbs(d) {
			if wd, err := os.Getwd(); err == nil {
				if rel, err := filepath.Rel(wd, d); err == nil {
					d = rel
				}
			}
		}
		for _, f := range tracked {
			if filepath.Clean(f) == d {
				return fmt.Errorf("the denylist %q is tracked by git: it lists your real identifiers and must stay local and untracked (add it to .git/info/exclude)", *deny)
			}
		}
		denyPath = d
	}
	var findings []identscan.Finding
	for _, f := range files {
		if denyPath != "" && filepath.Clean(f) == denyPath {
			continue // the denylist itself lists the values; it is not scanned
		}
		b, err := os.ReadFile(f)
		if err != nil || len(b) > 2<<20 || bytes.IndexByte(b, 0) >= 0 {
			continue // unreadable (e.g. deleted), huge or binary
		}
		findings = append(findings, identscan.ScanFile(f, b, rules)...)
		if len(terms) > 0 {
			findings = append(findings, identscan.ScanDenylist(f, b, terms)...)
		}
	}
	if *history && len(terms) > 0 {
		for _, t := range terms {
			variants := []string{t}
			if bare := strings.NewReplacer(":", "", "-", "").Replace(t); bare != t {
				variants = append(variants, bare, strings.ReplaceAll(t, ":", "-"))
			}
			for _, v := range variants {
				commits, err := gitLines("log", "--all", "--format=%h", "-i", "-F", "-S"+v, "-z")
				if err != nil {
					return err
				}
				for _, c := range commits {
					findings = append(findings, identscan.Finding{Path: "commit " + c, Kind: identscan.KindDenylist, Masked: strings.Repeat("*", 6)})
				}
			}
		}
	} else if *history {
		return fmt.Errorf("-history needs a denylist (-denylist or $SIDECAR_DENYLIST)")
	}

	sort.Slice(findings, func(i, j int) bool {
		if findings[i].Path != findings[j].Path {
			return findings[i].Path < findings[j].Path
		}
		return findings[i].Line < findings[j].Line
	})
	if len(findings) == 0 {
		fmt.Fprintf(out, "identifier scan clean: %d files (tracked and untracked)", len(files))
		if len(terms) > 0 {
			fmt.Fprintf(out, ", %d denylisted term(s) absent", len(terms))
			if *history {
				fmt.Fprintf(out, " from the tree and from every commit")
			}
		}
		fmt.Fprintln(out)
		return nil
	}
	for _, f := range findings {
		fmt.Fprintln(out, f)
	}
	return fmt.Errorf("%d finding(s): remove them, or (for public/test values only) add a scoped allowlist entry", len(findings))
}

// scanGitEnv is the environment of the scanner's git calls; nil means this
// process's own, which is right for the command: under a hook or a rebase exec,
// GIT_DIR names the repository being scanned. The tests set it, so that the
// scanner reads their scratch repository whatever the caller exported.
var scanGitEnv []string

func gitLines(args ...string) ([]string, error) {
	cmd := exec.Command("git", args...)
	cmd.Env = scanGitEnv
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	sep := "\n"
	for _, a := range args {
		if a == "-z" {
			sep = "\x00"
		}
	}
	var out []string
	for _, l := range strings.Split(string(b), sep) {
		if l != "" {
			out = append(out, l)
		}
	}
	return out, nil
}
