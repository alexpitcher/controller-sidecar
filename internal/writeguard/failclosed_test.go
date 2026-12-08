package writeguard

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/mist"
)

// Review findings (an external review): the audit trail fails CLOSED, backups are never
// overwritten, and recovery does not depend on the caller's context.

func TestAuditUnavailableMeansZeroWrites(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]func(w *APWriter){
		"no audit path":     func(w *APWriter) { w.Audit = "" },
		"missing directory": func(w *APWriter) { w.Audit = filepath.Join(dir, "nope", "a.jsonl") },
		"a directory":       func(w *APWriter) { w.Audit = dir },
		"group readable": func(w *APWriter) {
			p := filepath.Join(dir, "gr.jsonl")
			os.WriteFile(p, nil, 0o640)
			os.Chmod(p, 0o640)
			w.Audit = p
		},
		"a symlink": func(w *APWriter) {
			real := filepath.Join(dir, "real.jsonl")
			os.WriteFile(real, nil, 0o600)
			l := filepath.Join(dir, "link.jsonl")
			os.Symlink(real, l)
			w.Audit = l
		},
	}
	for name, mutate := range cases {
		f := newFakeMist()
		w, _ := apWriter(t, f)
		mutate(w)
		res := w.Do(context.Background(), APOp{KindLED, "off"}, false)
		if res.Err == nil || res.Applied || len(f.puts) != 0 {
			t.Errorf("%s: must refuse with zero PUTs: %+v puts=%v", name, res, f.puts)
		}
	}
}

func TestAuditAppendReportsErrorsAndWriterHalts(t *testing.T) {
	a := &auditor{path: filepath.Join(t.TempDir(), "missing", "a.jsonl")}
	if err := a.append(map[string]any{"x": 1}); err == nil {
		t.Fatal("append to an unwritable destination must return an error, not swallow it")
	}
	a2 := &auditor{path: filepath.Join(t.TempDir(), "a.jsonl")}
	if err := a2.preflight(); err != nil {
		t.Fatal(err)
	}
	a2.halt()
	f := newFakeMist()
	w, _ := apWriter(t, f)
	w.aud = a2
	if res := w.Do(context.Background(), APOp{KindLED, "off"}, false); res.Err == nil || len(f.puts) != 0 {
		t.Fatalf("a halted writer makes no further change: %+v", res)
	}
}

func TestIntentIsRecordedBeforeTheChange(t *testing.T) {
	f := newFakeMist()
	w, dir := apWriter(t, f)
	res := w.Do(context.Background(), APOp{KindLED, "off"}, false)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "audit.jsonl"))
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) < 2 || !strings.Contains(lines[0], `"phase":"intent"`) || !strings.Contains(lines[1], `"phase":"result"`) {
		t.Fatalf("intent must come first, then the result:\n%s", b)
	}
}

func TestTwoBackupsInTheSameSecondAreBothKept(t *testing.T) {
	f := newFakeMist()
	w, dir := apWriter(t, f)
	d1 := mist.DeviceRaw{"name": []byte(`"one"`)}
	d2 := mist.DeviceRaw{"name": []byte(`"two"`)}
	p1, err1 := w.saveBackup(d1)
	p2, err2 := w.saveBackup(d2)
	if err1 != nil || err2 != nil || p1 == p2 {
		t.Fatalf("%v %v %q %q", err1, err2, p1, p2)
	}
	b1, _ := os.ReadFile(p1)
	b2, _ := os.ReadFile(p2)
	if !strings.Contains(string(b1), "one") || !strings.Contains(string(b2), "two") {
		t.Fatal("the earlier backup was overwritten")
	}
	for _, p := range []string{p1, p2} {
		if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
			t.Errorf("backup mode %v", st.Mode().Perm())
		}
	}
	// a symlinked or group-readable backup directory is refused
	bad := filepath.Join(dir, "badbk")
	os.Mkdir(bad, 0o755)
	os.Chmod(bad, 0o755)
	w.Backup = bad
	if _, err := w.saveBackup(d1); err == nil {
		t.Error("a group-readable backup directory must be refused")
	}
	link := filepath.Join(dir, "linkbk")
	os.Symlink(bad, link)
	w.Backup = link
	if _, err := w.saveBackup(d1); err == nil {
		t.Error("a symlinked backup directory must be refused")
	}
}

// Recovery uses its own context: a cancelled caller cannot prevent the restore.
func TestRecoveryIgnoresACancelledCallerContext(t *testing.T) {
	f := newFakeMist()
	w, _ := apWriter(t, f)
	res := w.Do(context.Background(), APOp{KindLED, "off"}, false)
	if res.Err != nil || !res.Verified {
		t.Fatalf("%+v", res)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rv := w.Revert(ctx, res)
	if rv.Err != nil || !rv.Reverted {
		t.Fatalf("a revert with a cancelled caller context must still complete: %+v", rv)
	}
}
