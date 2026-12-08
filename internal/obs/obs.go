// Package obs exposes metrics and a health check for long comparison runs
// (docs/07 M2/M3 need multi-hour observation). Dependency-free: Prometheus
// text exposition and a JSON health document, both read-only (GET/HEAD).
//
// Safety rules enforced here, not left to callers:
//   - binds to loopback unless explicitly told otherwise;
//   - MAC-address-looking label values are redacted (identifiers must not leak
//     through metrics even if a caller slips);
//   - collectors are pull-based and run only on scrape: no goroutines, no
//     vendor I/O (collectors must read cached state).
package obs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Sample struct {
	Name   string
	Help   string
	Type   string // "gauge" or "counter"
	Labels map[string]string
	Value  float64
}

type Collector func() []Sample

// Check is one health finding. Healthy=false makes /healthz return 503.
type Check struct {
	Name    string `json:"name"`
	Healthy bool   `json:"healthy"`
	Detail  string `json:"detail,omitempty"`
}

type HealthFunc func() []Check

type Registry struct {
	mu         sync.Mutex
	collectors []Collector
	healths    []HealthFunc
}

func (r *Registry) AddCollector(c Collector) {
	r.mu.Lock()
	r.collectors = append(r.collectors, c)
	r.mu.Unlock()
}

func (r *Registry) AddHealth(h HealthFunc) {
	r.mu.Lock()
	r.healths = append(r.healths, h)
	r.mu.Unlock()
}

var (
	metricName = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)
	labelName  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
	macLike    = regexp.MustCompile(`(?i)([0-9a-f]{2}[:-]){5}[0-9a-f]{2}|\b[0-9a-f]{12}\b`)
)

// RedactedValue replaces a label value that looks like a MAC address.
const RedactedValue = "redacted"

func cleanLabel(v string) string {
	if macLike.MatchString(v) {
		return RedactedValue
	}
	return v
}

func escape(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, "\n", `\n`)
	return strings.ReplaceAll(v, `"`, `\"`)
}

func (r *Registry) snapshot() ([]Collector, []HealthFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Collector(nil), r.collectors...), append([]HealthFunc(nil), r.healths...)
}

// WriteMetrics renders all samples in Prometheus text format 0.0.4,
// deterministically ordered.
func (r *Registry) WriteMetrics(w interface{ Write([]byte) (int, error) }) {
	cols, _ := r.snapshot()
	type fam struct {
		help, typ string
		lines     []string
	}
	fams := map[string]*fam{}
	for _, c := range cols {
		for _, s := range c() {
			if !metricName.MatchString(s.Name) || (s.Type != "gauge" && s.Type != "counter") {
				continue
			}
			keys := make([]string, 0, len(s.Labels))
			ok := true
			for k := range s.Labels {
				if !labelName.MatchString(k) {
					ok = false
				}
				keys = append(keys, k)
			}
			if !ok {
				continue
			}
			sort.Strings(keys)
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				parts = append(parts, fmt.Sprintf(`%s="%s"`, k, escape(cleanLabel(s.Labels[k]))))
			}
			lbl := ""
			if len(parts) > 0 {
				lbl = "{" + strings.Join(parts, ",") + "}"
			}
			f := fams[s.Name]
			if f == nil {
				f = &fam{help: s.Help, typ: s.Type}
				fams[s.Name] = f
			}
			f.lines = append(f.lines, fmt.Sprintf("%s%s %s", s.Name, lbl, strconv.FormatFloat(s.Value, 'g', -1, 64)))
		}
	}
	names := make([]string, 0, len(fams))
	for n := range fams {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		f := fams[n]
		sort.Strings(f.lines)
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", n, strings.ReplaceAll(f.help, "\n", " "), n, f.typ)
		for _, l := range f.lines {
			b.WriteString(l + "\n")
		}
	}
	w.Write([]byte(b.String()))
}

// Health evaluates all checks. Healthy only if every check is.
func (r *Registry) Health() (bool, []Check) {
	_, hs := r.snapshot()
	var all []Check
	for _, h := range hs {
		all = append(all, h()...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	ok := true
	for i := range all {
		all[i].Detail = cleanLabel(all[i].Detail)
		if !all[i].Healthy {
			ok = false
		}
	}
	return ok, all
}

// Handler serves /metrics and /healthz, GET and HEAD only.
func (r *Registry) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, req *http.Request) {
		if !readOnly(w, req) {
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if req.Method == http.MethodHead {
			return
		}
		r.WriteMetrics(w)
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, req *http.Request) {
		if !readOnly(w, req) {
			return
		}
		ok, checks := r.Health()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if !ok {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		if req.Method == http.MethodHead {
			return
		}
		status := "ok"
		if !ok {
			status = "unhealthy"
		}
		json.NewEncoder(w).Encode(map[string]any{"status": status, "checks": checks})
	})
	return mux
}

func readOnly(w http.ResponseWriter, req *http.Request) bool {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "read-only", http.StatusMethodNotAllowed)
		return false
	}
	return true
}

// ValidateAddr refuses anything but a loopback listen address unless
// allowNonLoopback. ":9109" and "0.0.0.0:9109" listen on every interface and
// are therefore non-loopback.
func ValidateAddr(addr string, allowNonLoopback bool) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("obs: bad listen address %q: %w", addr, err)
	}
	if _, err := strconv.Atoi(port); err != nil {
		return fmt.Errorf("obs: bad port in %q", addr)
	}
	if allowNonLoopback {
		return nil
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("obs: %q is not a loopback address; metrics are not authenticated, so pass the explicit non-loopback flag only if the network is trusted", addr)
}

// Serve listens on addr and serves until ctx is done. It returns the bound
// address (useful with port 0).
func Serve(ctx context.Context, addr string, r *Registry, allowNonLoopback bool) (net.Addr, error) {
	if err := ValidateAddr(addr, allowNonLoopback); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	srv := &http.Server{
		Handler: r.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
	}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(c)
	}()
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			// nothing sensible to do beyond ending; the lab keeps running
			_ = err
		}
	}()
	return ln.Addr(), nil
}
