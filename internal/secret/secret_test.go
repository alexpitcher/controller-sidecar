package secret

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s")
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	return "file:" + p
}

func TestReadFirstLineTrimmed(t *testing.T) {
	got, err := Read(write(t, "  hunter2 \nsecond line\n", 0o600))
	if err != nil || got != "hunter2" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestRefusals(t *testing.T) {
	for name, tc := range map[string]struct{ ref, want string }{
		"inline":  {"hunter2", "file:"},
		"empty":   {"file:", "file:"},
		"open":    {write(t, "x\n", 0o644), "chmod 600"},
		"blank":   {write(t, "\n\n", 0o600), "empty"},
		"missing": {"file:/nonexistent/secret", "no such file"},
		"dir":     {"file:" + t.TempDir(), "regular"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Read(tc.ref)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
	if _, err := Read(write(t, "supersecretvalue\n", 0o644)); err != nil && strings.Contains(err.Error(), "supersecretvalue") {
		t.Fatal("error must never contain the secret")
	}
}
