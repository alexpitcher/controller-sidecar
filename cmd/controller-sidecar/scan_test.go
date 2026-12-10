package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// cleanGitEnv is this process's environment without any GIT_* variable. Git
// exports GIT_DIR, GIT_WORK_TREE, GIT_INDEX_FILE, GIT_COMMON_DIR and others to
// whatever it runs (a hook, `git rebase -x`), and a session may export them
// itself. A test's git command that inherits them acts on the CALLER's
// repository, not on its scratch directory. Twice on 2026-12-10 that reached
// this project's own metadata: `git rebase -x 'make ci'` put these tests' "seed"
// commits on a worktree's detached HEAD, and a `git init` run with GIT_DIR set
// and no work tree wrote core.bare = true into the configuration every worktree
// shares. So every git command the tests start gets this environment on the
// command itself (scratchGit, scanGitEnv); nothing relies on the order in which
// a test changes the process environment. All GIT_* go, not a list of the
// redirecting ones: configuration passed in the environment (GIT_CONFIG_COUNT
// and its keys) can set core.worktree just as well. One setting is put back:
// no file-system monitor is started for a scratch directory.
func cleanGitEnv() []string {
	out := []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.fsmonitor", "GIT_CONFIG_VALUE_0=false"}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			out = append(out, kv)
		}
	}
	return out
}

// scratchGit runs git in dir, on dir's own repository only, and returns its
// output. It is the one place the tests start git.
func scratchGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(cleanGitEnv(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// inRepo runs fn inside a fresh git repository seeded with files.
func inRepo(t *testing.T, files map[string]string, fn func(run func(args ...string) (string, error), dir string)) {
	t.Helper()
	dir := t.TempDir()
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)
	prev := scanGitEnv
	scanGitEnv = cleanGitEnv()
	defer func() { scanGitEnv = prev }()
	scratchGit(t, dir, "init", "-q")
	for name, content := range files {
		os.MkdirAll(filepath.Dir(name), 0o755)
		os.WriteFile(name, []byte(content), 0o644)
	}
	scratchGit(t, dir, "add", "-A")
	scratchGit(t, dir, "commit", "-q", "-m", "seed")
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
		git := func(args ...string) { scratchGit(t, dir, args...) }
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

// A caller that points git at its own repository (git does, for a hook or a
// rebase exec; a session may export GIT_DIR) must find it untouched after
// everything these tests do with git: init, add, commit, and the scanner's
// reads. The caller here is a repository with a linked worktree, as this
// project's sessions are; "GIT_DIR alone" is the case that wrote core.bare =
// true into the shared configuration.
func TestGitInTheTestsLeavesTheCallersRepositoryAlone(t *testing.T) {
	for name, env := range map[string]func(main, wt string) map[string]string{
		"GIT_DIR alone, a linked worktree's": func(main, wt string) map[string]string {
			return map[string]string{"GIT_DIR": filepath.Join(main, ".git", "worktrees", filepath.Base(wt))}
		},
		"GIT_DIR and GIT_WORK_TREE, a linked worktree's": func(main, wt string) map[string]string {
			return map[string]string{"GIT_DIR": filepath.Join(main, ".git", "worktrees", filepath.Base(wt)), "GIT_WORK_TREE": wt}
		},
		"GIT_DIR alone, the main checkout's": func(main, wt string) map[string]string {
			return map[string]string{"GIT_DIR": filepath.Join(main, ".git")}
		},
		"everything git exports to a hook": func(main, wt string) map[string]string {
			return map[string]string{"GIT_DIR": filepath.Join(main, ".git"), "GIT_WORK_TREE": main,
				"GIT_INDEX_FILE": filepath.Join(main, ".git", "index"), "GIT_COMMON_DIR": filepath.Join(main, ".git"), "GIT_PREFIX": ""}
		},
	} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			main, wt := filepath.Join(base, "main"), filepath.Join(base, "wt")
			os.MkdirAll(main, 0o755)
			scratchGit(t, main, "init", "-q")
			os.WriteFile(filepath.Join(main, "f"), []byte("x"), 0o644)
			scratchGit(t, main, "add", "f")
			scratchGit(t, main, "commit", "-q", "-m", "the caller's commit")
			scratchGit(t, main, "worktree", "add", "-q", wt, "-b", "wtb")
			state := func() string {
				cfg, err := os.ReadFile(filepath.Join(main, ".git", "config"))
				if err != nil {
					t.Fatal(err)
				}
				return strings.Join([]string{
					"config:\n" + string(cfg),
					"core.bare: " + scratchGit(t, main, "config", "--get", "core.bare"),
					"refs:\n" + scratchGit(t, main, "for-each-ref"),
					"main HEAD: " + scratchGit(t, main, "rev-parse", "HEAD"),
					"worktree HEAD: " + scratchGit(t, wt, "rev-parse", "HEAD"),
					"main status: " + scratchGit(t, main, "status", "--porcelain"),
					"worktree status: " + scratchGit(t, wt, "status", "--porcelain"),
				}, "\n")
			}
			before := state()
			if !strings.Contains(before, "core.bare: false") {
				t.Fatalf("the caller's repository must start non-bare:\n%s", before)
			}
			for k, v := range env(main, wt) {
				t.Setenv(k, v)
			}
			inRepo(t, map[string]string{"a.txt": "nothing here"}, func(run func(...string) (string, error), dir string) {
				if out, err := run(); err != nil || !strings.Contains(out, "identifier scan clean: 1 files") {
					t.Fatalf("the scanner must see the scratch repository, not the caller's: %v\n%s", err, out)
				}
				os.WriteFile("a.txt", []byte("changed"), 0o644)
				scratchGit(t, dir, "commit", "-q", "-am", "a second scratch commit")
				os.WriteFile("deny.txt", []byte("00:1b:44:11:3a:b7\n"), 0o644)
				if out, err := run("-denylist", "deny.txt", "-history"); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				if n := strings.Count(scratchGit(t, dir, "log", "--format=%s"), "\n"); n != 2 {
					t.Fatalf("the scratch repository has %d commits, want its own 2", n)
				}
			})
			if after := state(); after != before {
				t.Fatalf("the caller's repository changed.\n--- before\n%s\n--- after\n%s", before, after)
			}
		})
	}
}

// Every git command of this package starts in one of two places: gitLines
// (the scanner, whose environment the tests set) and scratchGit (the tests).
// A third would inherit whatever the caller exported.
func TestGitIsStartedOnlyWhereItsEnvironmentIsSet(t *testing.T) {
	needle := "exec.Command(" + `"git"`
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		src, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(src), needle); n > 0 {
			got[e.Name()] = n
		}
	}
	if len(got) != 2 || got["scan.go"] != 1 || got["scan_test.go"] != 1 {
		t.Fatalf("git is started in %v; want once in scan.go (gitLines) and once in scan_test.go (scratchGit)", got)
	}
}
