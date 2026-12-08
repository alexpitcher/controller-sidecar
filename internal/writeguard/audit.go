package writeguard

// Audit trail for real-device writes. It FAILS CLOSED: a write is not allowed
// to start unless the audit destination has been verified usable and a
// durable pre-operation "intent" record has been written and synced; if the
// result record cannot be written afterwards the writer HALTS (no further
// change is made) and the failure is reported in the result. (Review finding,
// an external review, 2026-11-14/15.)

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

var ErrAudit = errors.New("writeguard: audit trail unavailable")

type auditor struct {
	path   string
	mu     sync.Mutex
	halted bool
}

// preflight verifies the destination before any change: a path is required,
// its directory must exist and not be a symlink, and an existing file must be a
// regular file (not a symlink), owned by the current user, mode 0600-ish.
func (a *auditor) preflight() error {
	if a.path == "" {
		return fmt.Errorf("%w: no audit log path (writes without an audit trail are refused)", ErrAudit)
	}
	dir := filepath.Dir(a.path)
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("%w: directory %s is missing or not a directory", ErrAudit, dir)
	}
	st, err := os.Lstat(a.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		f, err := os.OpenFile(a.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("%w: cannot create %s: %v", ErrAudit, a.path, err)
		}
		return f.Close()
	case err != nil:
		return fmt.Errorf("%w: %v", ErrAudit, err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a regular file (symlinks and special files are refused)", ErrAudit, a.path)
	}
	if st.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%w: %s is accessible to group/other (mode %v); chmod 600", ErrAudit, a.path, st.Mode().Perm())
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != os.Getuid() {
		return fmt.Errorf("%w: %s is not owned by the current user", ErrAudit, a.path)
	}
	return nil
}

// append writes one JSON line and syncs it. Errors are returned, never swallowed.
func (a *auditor) append(entry map[string]any) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	entry["time"] = time.Now().UTC().Format(time.RFC3339Nano)
	b, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAudit, err)
	}
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAudit, err)
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("%w: write failed: %v", ErrAudit, err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("%w: sync failed: %v", ErrAudit, err)
	}
	return nil
}

func (a *auditor) isHalted() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.halted }
func (a *auditor) halt()          { a.mu.Lock(); a.halted = true; a.mu.Unlock() }
