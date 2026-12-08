package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// inRepo runs fn inside a fresh git repository seeded with files.
func inRepo(t *testing.T, files map[string]string, fn func(run func(args ...string) (string, error), dir string)) {
	t.Helper()
	dir := t.TempDir()
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)
	git := func(args ...string) {
		c := exec.Command("git", args...)
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	for name, content := range files {
		os.MkdirAll(filepath.Dir(name), 0o755)
		os.WriteFile(name, []byte(content), 0o644)
	}
	git("add", "-A")
	git("commit", "-q", "-m", "seed")
	fn(func(args ...string) (string, error) {
		var out bytes.Buffer
		err := scanMain(args, &out)
		return out.String(), err
	}, dir)
}

func TestScanCleanRepo(t *testing.T) {
	inRepo(t, map[string]string{"a.go": `mac := "02:00:00:aa:00:01"`}, func(run func(...string) (string, error), _ string) {
		out, err := run()
		if err != nil || !strings.Contains(out, "identifier scan clean: 1 files") {
			t.Fatalf("%v\n%s", err, out)
		}
	})
}

func TestScanFlagsVendorMACAndMasksIt(t *testing.T) {
	inRepo(t, map[string]string{"docs/x.md": "ok\nthe core switch is 00:1b:44:11:3a:b7\n", "ok.txt": "fine"}, func(run func(...string) (string, error), _ string) {
		out, err := run()
		if err == nil || !strings.Contains(out, "docs/x.md:2: mac") {
			t.Fatalf("want a finding at docs/x.md:2: %v\n%s", err, out)
		}
		if strings.Contains(strings.ToLower(out), "00:1b:44") {
			t.Fatalf("the report must not repeat the value:\n%s", out)
		}
	})
}

func TestScanAllowlistFile(t *testing.T) {
	inRepo(t, map[string]string{
		"vendor_test.go": `m := "` + "00:15:6d" + `:00:00:01"`, // assembled so this file carries no literal
		"allow.txt":      "vendor_test.go\t00:15:6d:[0-9a-f:]+\n",
	}, func(run func(...string) (string, error), _ string) {
		if out, err := run("-allowlist", "allow.txt"); err != nil {
			t.Fatalf("allowlisted value must pass: %v\n%s", err, out)
		}
		if _, err := run("-allowlist", "missing.txt"); err == nil {
			t.Fatal("an explicitly named but missing allowlist must be an error")
		}
	})
}

func TestScanDenylistTreeAndHistory(t *testing.T) {
	inRepo(t, map[string]string{"a.txt": "nothing here"}, func(run func(...string) (string, error), dir string) {
		// the denylist is LOCAL: written after the commit, never tracked
		os.WriteFile("deny.txt", []byte("00:1b:44:11:3a:b7\n"), 0o644)
		git := func(args ...string) {
			c := exec.Command("git", args...)
			c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		// the maintainer's real value slipped into a commit, then was removed
		os.WriteFile("a.txt", []byte("oops 001b44113ab7"), 0o644)
		git("commit", "-q", "-am", "oops")
		os.WriteFile("a.txt", []byte("clean again"), 0o644)
		git("commit", "-q", "-am", "fix")

		if out, err := run("-denylist", "deny.txt"); err != nil || !strings.Contains(out, "absent") || strings.Contains(out, "every commit") {
			t.Fatalf("the tip is clean: %v\n%s", err, out)
		}
		out, err := run("-denylist", "deny.txt", "-history")
		if err == nil || !strings.Contains(out, "commit ") {
			t.Fatalf("-history must find the value in an old commit (bare-hex spelling): %v\n%s", err, out)
		}
		// and the tree itself
		os.WriteFile("a.txt", []byte("back: 00-1B-44-11-3A-B7"), 0o644)
		git("add", "a.txt") // only a.txt: the denylist itself stays untracked
		if out, err := run("-denylist", "deny.txt"); err == nil || !strings.Contains(out, "a.txt:1: denylisted-value") {
			t.Fatalf("the tree must be flagged too: %v\n%s", err, out)
		}
		if _, err := run("-history"); err == nil {
			t.Fatal("-history without a denylist must be an error, not a silent pass")
		}
	})
}

func TestScanRefusesATrackedDenylist(t *testing.T) {
	inRepo(t, map[string]string{"deny.txt": "00:1b:44:11:3a:b7\n", "a.txt": "x"}, func(run func(...string) (string, error), _ string) {
		_, err := run("-denylist", "deny.txt")
		if err == nil || !strings.Contains(err.Error(), "tracked by git") {
			t.Fatalf("a tracked denylist must be refused: %v", err)
		}
	})
}

// Regression for the gap that let a real identifier reach a commit: a brand-new
// file must be scanned BEFORE it is added to git.
func TestScanSeesUntrackedFilesButNotIgnoredOnes(t *testing.T) {
	inRepo(t, map[string]string{"a.txt": "fine", ".gitignore": "ignored.txt\n"}, func(run func(...string) (string, error), _ string) {
		os.WriteFile("new_test.go", []byte("m := \""+"00:15:6d"+":00:00:01\""), 0o644) // untracked, not ignored
		out, err := run()
		if err == nil || !strings.Contains(out, "new_test.go:1: mac") {
			t.Fatalf("an untracked file must be scanned before git add: %v\n%s", err, out)
		}
		os.Remove("new_test.go")
		os.WriteFile("ignored.txt", []byte("m := \""+"00:15:6d"+":00:00:01\""), 0o644) // git-ignored: local by definition
		if out, err := run(); err != nil {
			t.Fatalf("git-ignored files are not scanned: %v\n%s", err, out)
		}
	})
}

func TestUntrackedDenylistIsNotScannedAsAFinding(t *testing.T) {
	inRepo(t, map[string]string{"a.txt": "clean"}, func(run func(...string) (string, error), _ string) {
		os.WriteFile("mine.txt", []byte("00:1b:44:11:3a:b7\n"), 0o644) // untracked and NOT ignored: still must not flag itself
		out, err := run("-denylist", "mine.txt")
		if err != nil || !strings.Contains(out, "absent") {
			t.Fatalf("the denylist file itself must be skipped: %v\n%s", err, out)
		}
	})
}
