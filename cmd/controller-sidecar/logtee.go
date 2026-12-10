package main

// The service's own log: the last lines in memory (for a crash report written
// while the process still runs) and a small rotating file in the state
// directory (for `bundle`, and for the report of a crash the process did not
// survive). A container has no journal and a read-only root; the state volume
// is the one place it can write, so that is where the file is. Every line is
// masked before it is kept: what is on disk here is what a bundle would show.
// Standard error still gets every line as it is.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	ringLines   = 200     // lines kept in memory
	logFileMax  = 2 << 20 // the file is rotated at this size; one older file is kept
	logFileName = "service.log"
)

func logDir(stateDir string) string { return filepath.Join(stateDir, "log") }

type logTee struct {
	mu   sync.Mutex
	sc   *scrubber
	ring []string
	part []byte
	path string
	f    *os.File
	size int64
}

// newLogTee keeps the ring always and the file when dir can be written.
func newLogTee(sc *scrubber, dir string) (*logTee, error) {
	t := &logTee{sc: sc}
	if dir == "" {
		return t, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return t, err
	}
	t.path = filepath.Join(dir, logFileName)
	return t, t.open()
}

func (t *logTee) open() error {
	f, err := os.OpenFile(t.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	t.f, t.size = f, 0
	if st, err := f.Stat(); err == nil {
		t.size = st.Size()
	}
	return nil
}

// Write never fails: losing a log line must not stop the service.
func (t *logTee) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.part = append(t.part, p...)
	for {
		i := bytes.IndexByte(t.part, '\n')
		if i < 0 {
			break
		}
		t.line(string(t.part[:i]))
		t.part = t.part[i+1:]
	}
	if len(t.part) > 64<<10 { // a line that never ends
		t.line(string(t.part))
		t.part = nil
	}
	return len(p), nil
}

func (t *logTee) line(l string) {
	l = t.sc.apply(strings.TrimRight(l, "\r"))
	if len(t.ring) >= ringLines {
		t.ring = append(t.ring[:0], t.ring[1:]...)
	}
	t.ring = append(t.ring, l)
	if t.f == nil {
		return
	}
	if t.size+int64(len(l))+1 > logFileMax {
		t.f.Close()
		t.f = nil
		_ = os.Rename(t.path, t.path+".1")
		if t.open() != nil {
			return
		}
	}
	n, _ := t.f.WriteString(l + "\n")
	t.size += int64(n)
}

// lines returns the lines in memory, oldest first.
func (t *logTee) lines() []string {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.ring...)
}

func (t *logTee) close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.f != nil {
		t.f.Close()
		t.f = nil
	}
}

// readServiceLog returns the service's own log file, older part first; nil when
// the service has not written one.
func readServiceLog(stateDir string) []byte {
	var out []byte
	for _, name := range []string{logFileName + ".1", logFileName} {
		if b, err := os.ReadFile(filepath.Join(logDir(stateDir), name)); err == nil {
			out = append(out, b...)
		}
	}
	return out
}
