package aoscx

// A killed process (SIGKILL, power loss) never logs out, and AOS-CX allows only a
// few REST sessions per user (6): after a few kills the service cannot log in
// until someone runs `https-server session close all` on the switch. The ledger
// remembers every session this tool opened, in a 0600 file in the state
// directory, and a later start logs the leftovers out first.
//
// The file holds session cookies of the switch (they only matter while the switch
// still honours them); it is kept private like the rest of the state directory.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

var ledgerMu sync.Mutex

type ledgerEntry struct {
	Cookie string `json:"cookie"`
	CSRF   string `json:"csrf"`
	PID    int    `json:"pid,omitempty"`
}

// pidAlive reports whether another process with this pid is running (a live
// instance's sessions must not be logged out by a second start).
func pidAlive(pid int) bool {
	if pid <= 0 || pid == os.Getpid() {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

// SetLedger turns the ledger on for this session: its logins are recorded in dir
// and removed again on Close. An empty dir leaves it off.
func (s *Session) SetLedger(dir string) {
	if dir == "" {
		return
	}
	s.mu.Lock()
	s.ledger = filepath.Join(dir, "aoscx-sessions.json")
	s.mu.Unlock()
}

func ledgerRead(path string) []ledgerEntry {
	var l []ledgerEntry
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &l)
	}
	return l
}

func ledgerWrite(path string, l []ledgerEntry) {
	b, _ := json.Marshal(l)
	tmp := path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}

func (s *Session) ledgerAdd(cookie, csrf string) {
	if s.ledger == "" {
		return
	}
	ledgerMu.Lock()
	defer ledgerMu.Unlock()
	ledgerWrite(s.ledger, append(ledgerRead(s.ledger), ledgerEntry{cookie, csrf, os.Getpid()}))
}

func (s *Session) ledgerRemove(cookie string) {
	if s.ledger == "" || cookie == "" {
		return
	}
	ledgerMu.Lock()
	defer ledgerMu.Unlock()
	var keep []ledgerEntry
	for _, e := range ledgerRead(s.ledger) {
		if e.Cookie != cookie {
			keep = append(keep, e)
		}
	}
	ledgerWrite(s.ledger, keep)
}

// ReapStale logs out every session an earlier process left in the ledger and
// returns how many the switch accepted. Call it before the first login. Entries
// the switch no longer knows are simply dropped.
func (s *Session) ReapStale(ctx context.Context) int {
	if s.ledger == "" {
		return 0
	}
	ledgerMu.Lock()
	var old, live []ledgerEntry
	for _, e := range ledgerRead(s.ledger) {
		if pidAlive(e.PID) {
			live = append(live, e) // another running instance owns it: leave it alone
		} else {
			old = append(old, e)
		}
	}
	ledgerWrite(s.ledger, live)
	ledgerMu.Unlock()
	n := 0
	for _, e := range old {
		u := *s.base
		u.Path = "/rest/" + s.version + "/logout"
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), http.NoBody)
		if err != nil {
			continue
		}
		req.Header.Set("x-csrf-token", e.CSRF)
		req.AddCookie(&http.Cookie{Name: "id", Value: e.Cookie})
		resp, err := s.http.Do(req)
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode < 300 {
			n++
		}
	}
	return n
}
