package aoscx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Removing one VLAN from a port's trunk list without a moment in which the port
// has none. Observed on a real v10.17 switch (lab pair, 2026-12-08, spare port,
// eight times): PATCH of vlan_trunks MERGES (only null clears, which leaves the
// port with no tagged VLANs for a moment); DELETE of a list element is 404; a PUT
// of the interface's writable object with a shorter vlan_trunks replaces the
// list and leaves mode, native VLAN and everything else as it was.
//
// A PUT writes the whole object, so the transport admits one only if the body is
// exactly what was just read from that port (GET ?selector=writable) with
// vlan_trunks reduced to a subset of what was read. Nothing else can ride along.

const trunkReadMaxAge = 30 * time.Second

type trunkRead struct {
	obj map[string]json.RawMessage
	at  time.Time
}

// trunkGuard remembers the last writable read of each port. It is shared by the
// session (which records the reads) and the transport filter (which checks the PUT).
type trunkGuard struct {
	mu   sync.Mutex
	read map[string]trunkRead
	now  func() time.Time
}

func newTrunkGuard(now func() time.Time) *trunkGuard {
	if now == nil {
		now = time.Now
	}
	return &trunkGuard{read: map[string]trunkRead{}, now: now}
}

func (g *trunkGuard) remember(port string, obj map[string]json.RawMessage) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.read[port] = trunkRead{obj: obj, at: g.now()}
}

func (g *trunkGuard) get(port string) (trunkRead, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r, ok := g.read[port]
	return r, ok && g.now().Sub(r.at) <= trunkReadMaxAge
}

// compactEqual reports whether two JSON values are the same apart from spacing.
func compactEqual(a, b json.RawMessage) bool {
	var x, y bytes.Buffer
	if json.Compact(&x, a) != nil || json.Compact(&y, b) != nil {
		return false
	}
	return bytes.Equal(x.Bytes(), y.Bytes())
}

// trunkIDsOfRead is the VLAN ids in a read vlan_trunks value (object keyed by id
// or list of URIs).
func trunkIDsOfRead(raw json.RawMessage) []int { return TrunkIDs(raw) }

// TrunkPUTAllowedIn admits the one PUT shape described above, on a port the
// scope allows.
func TrunkPUTAllowedIn(version string, sc Scope, g *trunkGuard) func(*http.Request) bool {
	prefix := "/rest/" + version + "/system/interfaces/"
	vlanPrefix := "/rest/" + version + "/system/vlans/"
	return func(r *http.Request) bool {
		if r.Method != http.MethodPut || r.URL.RawQuery != "" || r.GetBody == nil {
			return false
		}
		raw := r.URL.EscapedPath()
		if !strings.HasPrefix(raw, prefix) {
			return false
		}
		port, err := url.PathUnescape(strings.TrimPrefix(raw, prefix))
		if err != nil || !sc.PortOK(port) {
			return false
		}
		read, ok := g.get(port)
		if !ok {
			return false
		}
		rc, err := r.GetBody()
		if err != nil {
			return false
		}
		defer rc.Close()
		b, err := io.ReadAll(io.LimitReader(rc, 1<<20))
		if err != nil {
			return false
		}
		var body map[string]json.RawMessage
		if json.Unmarshal(b, &body) != nil || len(body) != len(read.obj) {
			return false
		}
		for k, v := range read.obj {
			got, has := body[k]
			if !has {
				return false
			}
			if k == "vlan_trunks" {
				continue
			}
			if !compactEqual(v, got) {
				return false
			}
		}
		// vlan_trunks: a list of VLAN URIs, every one already on the port
		var uris []string
		if json.Unmarshal(body["vlan_trunks"], &uris) != nil {
			return false
		}
		have := map[int]bool{}
		for _, id := range trunkIDsOfRead(read.obj["vlan_trunks"]) {
			have[id] = true
		}
		for _, u := range uris {
			if !strings.HasPrefix(u, vlanPrefix) {
				return false
			}
			var id int
			if _, err := fmt.Sscanf(strings.TrimPrefix(u, vlanPrefix), "%d", &id); err != nil || !have[id] {
				return false
			}
		}
		return true
	}
}

// WritablePort reads the port's writable object (GET ?selector=writable) and
// remembers it for a following RemoveTrunks.
func (s *Session) WritablePort(ctx context.Context, port string) (map[string]json.RawMessage, error) {
	b, err := s.Get(ctx, "system/interfaces/"+url.PathEscape(port)+"?selector=writable")
	if err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("aoscx: port %s writable: not a JSON object", port)
	}
	if s.trunks != nil {
		s.trunks.remember(port, m)
	}
	return m, nil
}

// RemoveTrunks makes the port's trunk list exactly keep (a subset of what the
// port has now), in one request. It reads the port first; nothing but
// vlan_trunks changes.
func (s *Session) RemoveTrunks(ctx context.Context, port string, keep []int) error {
	if s.trunks == nil {
		return errors.New("aoscx: this session cannot write")
	}
	obj, err := s.WritablePort(ctx, port)
	if err != nil {
		return err
	}
	var uris []string
	for _, id := range keep {
		uris = append(uris, vlanRef(s.version, id))
	}
	if uris == nil {
		uris = []string{}
	}
	body := map[string]json.RawMessage{}
	for k, v := range obj {
		body[k] = v
	}
	body["vlan_trunks"], _ = json.Marshal(uris)
	pb, _ := json.Marshal(body)
	return s.writeCall(ctx, http.MethodPut, "system/interfaces/"+url.PathEscape(port), pb)
}
