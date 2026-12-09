// Package secret reads credentials from files named by "file:<path>"
// references, never from config values or flags. Environment configuration
// (internal/setup FromEnv) writes its secrets to such files first.
package secret

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// Read returns the first line of the referenced file, trimmed. It refuses
// files readable by group/other (a leaked token file is a vendor-API
// compromise) and empty files. The returned error never includes the content.
func Read(ref string) (string, error) {
	path, ok := strings.CutPrefix(ref, "file:")
	if !ok || path == "" {
		return "", errors.New(`secret: reference must be "file:<path>"`)
	}
	st, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("secret: %w", err)
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("secret: %s is not a regular file", path)
	}
	if st.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("secret: %s is accessible to group/other (mode %v); chmod 600", path, st.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("secret: %w", err)
	}
	first, _, _ := strings.Cut(string(b), "\n")
	first = strings.TrimSpace(first)
	if first == "" {
		return "", fmt.Errorf("secret: %s is empty", path)
	}
	return first, nil
}
