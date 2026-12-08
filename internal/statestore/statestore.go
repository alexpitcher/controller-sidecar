// Package statestore persists emulated-device adoption state across restarts.
//
// The state holds the adoption authkey, a secret. Files are written 0600 in a
// 0700 directory via an atomic temp-file rename, and a file that is readable
// by group or other is REFUSED on load rather than trusted (a state file that
// anyone could have edited could redirect or impersonate a device). The
// directory is git-ignored (state/).
package statestore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

const formatVersion = 1

type file struct {
	Format int                 `json:"format"`
	MAC    string              `json:"mac"`
	State  inform.SessionState `json:"state"`
}

type FileStore struct{ dir string }

// NewFileStore creates dir (0700) if needed and refuses an existing directory
// that group or other can access.
func NewFileStore(dir string) (*FileStore, error) {
	if dir == "" {
		return nil, errors.New("statestore: empty directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("statestore: %w", err)
	}
	st, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("statestore: %w", err)
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("statestore: %s is not a directory", dir)
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("statestore: %s is accessible to group/other (mode %v); chmod 700", dir, st.Mode().Perm())
	}
	return &FileStore{dir: dir}, nil
}

// path maps a MAC to its file. The MAC is normalized, so no caller-supplied
// string can contain a path separator or "..".
func (f *FileStore) path(mac string) (string, string, error) {
	n, ok := model.NormalizeMAC(mac)
	if !ok {
		return "", "", fmt.Errorf("statestore: bad MAC")
	}
	return filepath.Join(f.dir, strings.ReplaceAll(n, ":", "-")+".json"), n, nil
}

// Load returns ok=false when no state exists. A present-but-unusable file is
// an ERROR, never "no state": silently re-adopting would create a duplicate
// device in the controller.
func (f *FileStore) Load(mac string) (inform.SessionState, bool, error) {
	p, n, err := f.path(mac)
	if err != nil {
		return inform.SessionState{}, false, err
	}
	st, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return inform.SessionState{}, false, nil
	}
	if err != nil {
		return inform.SessionState{}, false, fmt.Errorf("statestore: %w", err)
	}
	if !st.Mode().IsRegular() {
		return inform.SessionState{}, false, fmt.Errorf("statestore: %s is not a regular file", filepath.Base(p))
	}
	if st.Mode().Perm()&0o077 != 0 {
		return inform.SessionState{}, false, fmt.Errorf("statestore: %s is accessible to group/other (mode %v); refusing to trust it", filepath.Base(p), st.Mode().Perm())
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return inform.SessionState{}, false, fmt.Errorf("statestore: %w", err)
	}
	var rec file
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rec); err != nil {
		return inform.SessionState{}, false, fmt.Errorf("statestore: %s is corrupt: %w", filepath.Base(p), err)
	}
	if rec.Format != formatVersion || rec.MAC != n {
		return inform.SessionState{}, false, fmt.Errorf("statestore: %s is for a different device or format", filepath.Base(p))
	}
	return rec.State, true, nil
}

// Save writes atomically (temp file, fsync, rename) with mode 0600.
func (f *FileStore) Save(mac string, s inform.SessionState) error {
	p, n, err := f.path(mac)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(file{Format: formatVersion, MAC: n, State: s}, "", " ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(f.dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("statestore: %w", err)
	}
	name := tmp.Name()
	cleanup := func() { tmp.Close(); os.Remove(name) }
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("statestore: %w", err)
	}
	if _, err := tmp.Write(b); err != nil {
		cleanup()
		return fmt.Errorf("statestore: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("statestore: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("statestore: %w", err)
	}
	if err := os.Rename(name, p); err != nil {
		os.Remove(name)
		return fmt.Errorf("statestore: %w", err)
	}
	return nil
}

// Delete removes a device's state (idempotent). Used on a controller factory
// reset ("setdefault"), after which the device is genuinely pending again.
func (f *FileStore) Delete(mac string) error {
	p, _, err := f.path(mac)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("statestore: %w", err)
	}
	return nil
}
