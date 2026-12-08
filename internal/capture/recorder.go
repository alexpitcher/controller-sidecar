package capture

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Direction names for recorded lines.
const (
	DirInform = "device->controller"
	DirReply  = "controller->device"
	DirEvent  = "event"
)

// Recorder writes sanitized JSON lines to <dir>/capture-<UTC time>.jsonl
// (file 0600, directory 0700). It is safe for concurrent use.
type Recorder struct {
	san  *Sanitizer
	mu   sync.Mutex
	f    *os.File
	path string
	// roles maps a real MAC to a role name ("switch", "ap") so no MAC is ever
	// written, not even a pseudonymized one, for the devices themselves.
	roles map[string]string
	start time.Time
	n     map[string]int // per device+direction line counts (sampling)

	// FullReplies keeps controller replies whole (see Sanitizer.ReplyFull)
	// instead of reduced to their shape. For documenting controller commands.
	FullReplies bool

	lastSig map[string]string // per role: signature of the last recorded inform
}

// NewRecorder opens a capture file. roles maps normalized-lowercase MACs to role names.
func NewRecorder(dir string, san *Sanitizer, roles map[string]string) (*Recorder, error) {
	if san == nil {
		return nil, errors.New("capture: sanitizer required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("capture: %s must be accessible only to its owner (chmod 700)", dir)
	}
	now := time.Now().UTC()
	p := filepath.Join(dir, "capture-"+now.Format("20060102T150405Z")+".jsonl")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &Recorder{san: san, f: f, path: p, roles: roles, start: now, n: map[string]int{}, lastSig: map[string]string{}}, nil
}

func (r *Recorder) Path() string { return r.path }

func (r *Recorder) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.f.Close()
}

// shouldKeep samples inform payloads (they repeat every few seconds): the first
// 20 per device, then every 30th. Replies and events are always kept.
func (r *Recorder) shouldKeep(role, dir string) bool {
	if dir != DirInform {
		return true
	}
	r.n[role+dir]++
	n := r.n[role+dir]
	return n <= 20 || n%30 == 0
}

// Record is called by the emulator for every exchange. kind is one of the Dir*
// constants; body is the raw JSON (or event text).
func (r *Recorder) Record(mac, dir string, body []byte) {
	role := r.roles[mac]
	if role == "" {
		role = "device"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []byte
	var err error
	switch dir {
	case DirInform:
		out, err = r.san.Payload(body)
		// Sampling alone hides a change made late in a run (found in the first
		// live write test), so an inform whose NON-volatile content differs from
		// the last recorded one is always kept.
		sig := signature(out)
		changed := err == nil && sig != "" && sig != r.lastSig[role]
		if !r.shouldKeep(role, dir) && !changed {
			return
		}
		if err == nil {
			r.lastSig[role] = sig
		}
	case DirReply:
		if r.FullReplies {
			out, err = r.san.ReplyFull(body)
		} else {
			out, err = r.san.Reply(body)
		}
	}
	line := map[string]any{"t_ms": time.Since(r.start).Milliseconds(), "device": role, "dir": dir}
	if dir == DirReply && r.FullReplies {
		line["local_only"] = true // read by Check: such a capture is not shareable on a green check alone
	}
	if dir == DirEvent {
		line["event"] = r.san.freeText(string(body))
	} else if err != nil {
		line["note"] = "unparseable body omitted"
	} else {
		line["body"] = json.RawMessage(out)
	}
	b, _ := marshal(line)
	r.f.Write(append(b, '\n'))
}

// volatileKeys are the EXACT leaf key names that change on every inform
// without meaning the device's state changed (clocks, byte/packet counters,
// load). Matching is exact, never by substring: a substring such as "stat"
// would drop whole meaningful objects like radio_table_stats (review finding,
// an external review). Radio statistics such as num_sta, cu_total and noise are state.
var volatileKeys = map[string]bool{
	"uptime": true, "_uptime": true, "time": true, "timestamp": true, "last_seen": true, "latency": true,
	"rx_bytes": true, "tx_bytes": true, "rx_packets": true, "tx_packets": true,
	"rx_dropped": true, "tx_dropped": true, "rx_errors": true, "tx_errors": true,
	"rx_multicast": true, "tx_multicast": true, "rx_broadcast": true, "tx_broadcast": true,
	"bytes": true, "bytes-r": true, "rx_bytes-r": true, "tx_bytes-r": true, "rx_rate": true, "tx_rate": true,
	"loadavg_1": true, "loadavg_5": true, "loadavg_15": true, "mem": true, "cpu": true,
}

func volatile(k string) bool { return volatileKeys[strings.ToLower(k)] }

// signature hashes a sanitized inform with volatile keys removed.
func signature(sanitized []byte) string {
	var v any
	if json.Unmarshal(sanitized, &v) != nil {
		return ""
	}
	b, err := json.Marshal(stripVolatile(v))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func stripVolatile(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			if !volatile(k) {
				out[k] = stripVolatile(x)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = stripVolatile(x)
		}
		return out
	}
	return v
}
