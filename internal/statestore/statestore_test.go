package statestore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

const mac = "02:00:00:aa:00:01"

func state() inform.SessionState {
	return inform.SessionState{Key: "00112233445566778899aabbccddeeff", Cfgversion: "abc", Adopted: true, InformURL: "http://10.0.0.5:8080/inform", Version: "7.5.2"}
}

func newStore(t *testing.T) (*FileStore, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	s, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func TestSaveLoadRoundTripAndModes(t *testing.T) {
	s, dir := newStore(t)
	if _, ok, err := s.Load(mac); ok || err != nil {
		t.Fatalf("no state yet: ok=%v err=%v", ok, err)
	}
	if err := s.Save(mac, state()); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Load("02:00:00:AA:00:01") // any MAC spelling
	if !ok || err != nil || got.Key != state().Key || got.Cfgversion != "abc" || !got.Adopted {
		t.Fatalf("%+v %v %v", got, ok, err)
	}
	st, _ := os.Stat(filepath.Join(dir, "02-00-00-aa-00-01.json"))
	if st.Mode().Perm() != 0o600 {
		t.Errorf("state file mode = %v, want 0600", st.Mode().Perm())
	}
	if d, _ := os.Stat(dir); d.Mode().Perm() != 0o700 {
		t.Errorf("state dir mode = %v, want 0700", d.Mode().Perm())
	}
	// no temp files left behind
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("leftover files: %v", ents)
	}
}

func TestOverwriteIsAtomicReplacement(t *testing.T) {
	s, _ := newStore(t)
	s.Save(mac, state())
	n := state()
	n.Cfgversion = "def"
	if err := s.Save(mac, n); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Load(mac); got.Cfgversion != "def" {
		t.Fatalf("%+v", got)
	}
}

func TestUnusableStateIsAnErrorNotNoState(t *testing.T) {
	s, dir := newStore(t)
	p := filepath.Join(dir, "02-00-00-aa-00-01.json")
	cases := map[string]struct {
		content string
		mode    os.FileMode
		want    string
	}{
		"group readable": {`{}`, 0o640, "refusing to trust"},
		"world readable": {`{}`, 0o644, "refusing to trust"},
		"garbage":        {`not json`, 0o600, "corrupt"},
		"unknown field":  {`{"format":1,"mac":"` + mac + `","state":{},"extra":1}`, 0o600, "corrupt"},
		"wrong format":   {`{"format":2,"mac":"` + mac + `","state":{}}`, 0o600, "different device or format"},
		"another device": {`{"format":1,"mac":"02:00:00:aa:00:99","state":{}}`, 0o600, "different device or format"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			os.Remove(p)
			if err := os.WriteFile(p, []byte(tc.content), tc.mode); err != nil {
				t.Fatal(err)
			}
			os.Chmod(p, tc.mode)
			_, ok, err := s.Load(mac)
			if ok || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got ok=%v err=%v", tc.want, ok, err)
			}
			if err != nil && strings.Contains(err.Error(), "00112233445566778899aabbccddeeff") {
				t.Fatal("error leaks the key")
			}
		})
	}
	os.Remove(p)
	os.Symlink("/etc/passwd", p)
	if _, _, err := s.Load(mac); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("a symlink must be refused: %v", err)
	}
}

func TestDeleteIsIdempotent(t *testing.T) {
	s, _ := newStore(t)
	s.Save(mac, state())
	if err := s.Delete(mac); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(mac); err != nil {
		t.Fatalf("second delete: %v", err)
	}
	if _, ok, _ := s.Load(mac); ok {
		t.Fatal("state should be gone")
	}
}

func TestMACCannotEscapeTheDirectory(t *testing.T) {
	s, dir := newStore(t)
	for _, bad := range []string{"../../etc/passwd", "02:00:00:aa:00:01/../x", "", "zz", "/abs/path"} {
		if err := s.Save(bad, state()); err == nil {
			t.Errorf("Save(%q) must fail", bad)
		}
		if _, _, err := s.Load(bad); err == nil {
			t.Errorf("Load(%q) must fail", bad)
		}
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 0 {
		t.Fatalf("nothing may be written for invalid MACs: %v", ents)
	}
}

func TestDirectoryRules(t *testing.T) {
	open := filepath.Join(t.TempDir(), "open")
	os.Mkdir(open, 0o755)
	os.Chmod(open, 0o755)
	if _, err := NewFileStore(open); err == nil || !strings.Contains(err.Error(), "chmod 700") {
		t.Fatalf("a group/other-accessible directory must be refused: %v", err)
	}
	if _, err := NewFileStore(""); err == nil {
		t.Error("empty dir")
	}
	f := filepath.Join(t.TempDir(), "f")
	os.WriteFile(f, nil, 0o600)
	if _, err := NewFileStore(f); err == nil {
		t.Error("a file is not a directory")
	}
}
