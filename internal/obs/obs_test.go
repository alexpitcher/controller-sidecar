package obs

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

func reg() *Registry {
	r := &Registry{}
	r.AddCollector(func() []Sample {
		return []Sample{
			{Name: "sidecar_poll_failures_total", Help: "Failed polls.", Type: "counter", Labels: map[string]string{"source": "aoscx"}, Value: 3},
			{Name: "sidecar_poll_failures_total", Help: "Failed polls.", Type: "counter", Labels: map[string]string{"source": "mist"}, Value: 0},
			{Name: "sidecar_snapshot_age_seconds", Help: "Age.", Type: "gauge", Labels: map[string]string{"source": "aoscx"}, Value: 12.5},
		}
	})
	return r
}

func TestExpositionFormatSortedAndDeterministic(t *testing.T) {
	var a, b bytes.Buffer
	reg().WriteMetrics(&a)
	reg().WriteMetrics(&b)
	if a.String() != b.String() {
		t.Fatal("output must be deterministic")
	}
	want := `# HELP sidecar_poll_failures_total Failed polls.
# TYPE sidecar_poll_failures_total counter
sidecar_poll_failures_total{source="aoscx"} 3
sidecar_poll_failures_total{source="mist"} 0
# HELP sidecar_snapshot_age_seconds Age.
# TYPE sidecar_snapshot_age_seconds gauge
sidecar_snapshot_age_seconds{source="aoscx"} 12.5
`
	if a.String() != want {
		t.Fatalf("got:\n%s", a.String())
	}
}

func TestInvalidSamplesAreDroppedAndValuesEscaped(t *testing.T) {
	r := &Registry{}
	r.AddCollector(func() []Sample {
		return []Sample{
			{Name: "bad name", Type: "gauge", Value: 1},
			{Name: "ok_a", Type: "histogram", Value: 1},
			{Name: "ok_b", Type: "gauge", Labels: map[string]string{"bad-label": "x"}, Value: 1},
			{Name: "ok_c", Help: "h", Type: "gauge", Labels: map[string]string{"k": "a\"b\\c\nd"}, Value: 2},
		}
	})
	var b bytes.Buffer
	r.WriteMetrics(&b)
	out := b.String()
	if strings.Contains(out, "bad name") || strings.Contains(out, "ok_a") || strings.Contains(out, "ok_b") {
		t.Errorf("invalid samples must be dropped:\n%s", out)
	}
	if !strings.Contains(out, `ok_c{k="a\"b\\c\nd"} 2`) {
		t.Errorf("label escaping:\n%s", out)
	}
}

func TestMACLikeLabelValuesAreRedacted(t *testing.T) {
	r := &Registry{}
	r.AddCollector(func() []Sample {
		return []Sample{
			{Name: "m", Type: "gauge", Labels: map[string]string{"device": "00:1b:44:11:3a:b7"}, Value: 1},
			{Name: "m", Type: "gauge", Labels: map[string]string{"device": "001b44113ab7"}, Value: 1},
			{Name: "m", Type: "gauge", Labels: map[string]string{"device": "DA-DB-FC-12-34-56"}, Value: 1},
			{Name: "m", Type: "gauge", Labels: map[string]string{"device": "switch"}, Value: 1},
		}
	})
	r.AddHealth(func() []Check {
		return []Check{{Name: "x", Healthy: false, Detail: "device 00:1b:44:11:3a:b7 is down"}}
	})
	var b bytes.Buffer
	r.WriteMetrics(&b)
	if regexp.MustCompile(`(?i)[0-9a-f]{2}[:-][0-9a-f]{2}[:-]|[0-9a-f]{12}`).MatchString(b.String()) {
		t.Fatalf("a MAC leaked through a label:\n%s", b.String())
	}
	if !strings.Contains(b.String(), `device="switch"`) {
		t.Error("ordinary labels must pass")
	}
	_, checks := r.Health()
	if strings.Contains(checks[0].Detail, "00:1b") {
		t.Fatalf("a MAC leaked through health detail: %q", checks[0].Detail)
	}
}

func get(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestHandlerIsReadOnlyAndRouted(t *testing.T) {
	h := reg().Handler()
	if rec := get(t, h, "GET", "/metrics"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "sidecar_poll_failures_total") ||
		!strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("metrics: %d %v", rec.Code, rec.Header())
	}
	if rec := get(t, h, "HEAD", "/metrics"); rec.Code != 200 || rec.Body.Len() != 0 {
		t.Errorf("HEAD must have no body: %d %d", rec.Code, rec.Body.Len())
	}
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		for _, p := range []string{"/metrics", "/healthz"} {
			if rec := get(t, h, m, p); rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") == "" {
				t.Errorf("%s %s = %d", m, p, rec.Code)
			}
		}
	}
	if rec := get(t, h, "GET", "/debug/pprof/"); rec.Code != 404 {
		t.Errorf("no extra endpoints: %d", rec.Code)
	}
}

func TestHealthzReflectsChecks(t *testing.T) {
	r := &Registry{}
	healthy := true
	r.AddHealth(func() []Check {
		return []Check{{Name: "b-source", Healthy: true}, {Name: "a-source", Healthy: healthy, Detail: "snapshot 4m old"}}
	})
	rec := get(t, r.Handler(), "GET", "/healthz")
	var doc struct {
		Status string  `json:"status"`
		Checks []Check `json:"checks"`
	}
	json.Unmarshal(rec.Body.Bytes(), &doc)
	if rec.Code != 200 || doc.Status != "ok" || len(doc.Checks) != 2 || doc.Checks[0].Name != "a-source" {
		t.Fatalf("%d %+v", rec.Code, doc)
	}
	healthy = false
	rec = get(t, r.Handler(), "GET", "/healthz")
	json.Unmarshal(rec.Body.Bytes(), &doc)
	if rec.Code != 503 || doc.Status != "unhealthy" {
		t.Fatalf("%d %+v", rec.Code, doc)
	}
	// no checks registered at all is healthy (nothing to be unhealthy about)
	if rec := get(t, (&Registry{}).Handler(), "GET", "/healthz"); rec.Code != 200 {
		t.Errorf("empty registry: %d", rec.Code)
	}
}

func TestValidateAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:9109": true, "localhost:9109": true, "[::1]:9109": true, "127.0.0.1:0": true,
		":9109": false, "0.0.0.0:9109": false, "10.0.0.5:9109": false, "example.com:80": false,
		"9109": false, "127.0.0.1:abc": false, "": false,
	} {
		if err := ValidateAddr(addr, false); (err == nil) != want {
			t.Errorf("%q: err=%v want ok=%v", addr, err, want)
		}
	}
	if ValidateAddr("0.0.0.0:9109", true) != nil {
		t.Error("explicit non-loopback allowance must pass")
	}
	if ValidateAddr("garbage", true) == nil {
		t.Error("garbage stays invalid even with the allowance")
	}
}

func TestServeBindsLoopbackAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	addr, err := Serve(ctx, "127.0.0.1:0", reg(), false)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get("http://" + addr.String() + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), "sidecar_snapshot_age_seconds") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	cancel()
	time.Sleep(100 * time.Millisecond)
	if _, err := http.Get("http://" + addr.String() + "/metrics"); err == nil {
		t.Fatal("server must stop when the context is cancelled")
	}
	if _, err := Serve(context.Background(), "0.0.0.0:0", reg(), false); err == nil {
		t.Fatal("non-loopback must be refused by Serve itself")
	}
}
