package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/obs"
)

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuf) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func scrapeURL(t *testing.T, out *syncBuf, path string) string {
	t.Helper()
	re := regexp.MustCompile(`http://(127\.0\.0\.1:\d+)/` + path)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if m := re.FindStringSubmatch(out.String()); m != nil {
			return "http://" + m[1] + "/" + path
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no metrics URL in output:\n%s", out.String())
	return ""
}

func fetch(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestLabMetricsAndHealth(t *testing.T) {
	sw := newLiveSwitch(t)
	mini := newMini(t)
	o := apOpts(t)
	o.ConfigPath = writeLiveConfig(t, sw, mini.srv.URL+"/inform")
	o.FixturePath, o.LiveAOSCX, o.AckReadOnly = "", true, true
	o.pollInterval, o.Duration = 80*time.Millisecond, 6*time.Second
	o.MetricsAddr = "127.0.0.1:0"

	out := &syncBuf{}
	done := make(chan error, 1)
	go func() { done <- runLab(context.Background(), o, out) }()

	metricsURL := scrapeURL(t, out, "metrics")
	healthURL := scrapeURL(t, out, "healthz")

	// wait until both devices are adopted and the switch has been polled. The
	// poll counter's line is there from the start (with 0), so it is the
	// snapshot's line, present only once a poll has succeeded, that is waited for:
	// waiting for the counter's name let the checks run before the first poll
	// on a loaded machine ("no observation yet").
	var body string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, body = fetch(t, metricsURL)
		if strings.Contains(body, `sidecar_device_state{device="switch",state="CONNECTED"} 1`) &&
			strings.Contains(body, `sidecar_device_state{device="ap",state="CONNECTED"} 1`) &&
			strings.Contains(body, `sidecar_snapshot_stale{source="aoscx"} 0`) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, want := range []string{
		`sidecar_device_state{device="switch",state="CONNECTED"} 1`,
		`sidecar_device_state{device="switch",state="PENDING"} 0`,
		`sidecar_device_state{device="ap",state="CONNECTED"} 1`,
		`sidecar_poll_failures_total{source="aoscx"} 0`,
		`sidecar_poll_consecutive_failures{source="aoscx"} 0`,
		`sidecar_snapshot_stale{source="aoscx"} 0`,
		`sidecar_aoscx_logins_total 1`,
		`sidecar_switch_ports{state="up"} 3`, // 1/1/1, 1/1/2, 1/1/25 are up in the fake switch
		`sidecar_switch_poe_drawn_watts 18.5`,
		`sidecar_ap_radios 2`, // the replayed AP43 example has 2.4 and 5 GHz
		`sidecar_ap_clients 1`,
		`sidecar_ap_connected 1`,
		`sidecar_controller_replies_total{command="set-adopt",device="switch"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %q", want)
		}
	}
	if !regexp.MustCompile(`sidecar_controller_replies_total\{command="noop",device="ap"\} \d+`).MatchString(body) {
		t.Error("controller noop replies must be counted per device")
	}

	// identifiers must never appear in metrics or health output
	code, health := fetch(t, healthURL)
	mac := regexp.MustCompile(`(?i)([0-9a-f]{2}[:-]){5}[0-9a-f]{2}|\b[0-9a-f]{12}\b`)
	for name, text := range map[string]string{"metrics": body, "healthz": health} {
		if m := mac.FindString(text); m != "" {
			t.Errorf("%s leaks an identifier %q", name, m)
		}
		for _, bad := range []string{"Live_demo_only", "android", "live-pw-123", "monitor", "127.0.0.1", "10.0.0."} {
			if strings.Contains(text, bad) {
				t.Errorf("%s leaks %q", name, bad)
			}
		}
	}
	var doc struct {
		Status string `json:"status"`
		Checks []struct {
			Name    string `json:"name"`
			Healthy bool   `json:"healthy"`
		} `json:"checks"`
	}
	if err := json.Unmarshal([]byte(health), &doc); err != nil {
		t.Fatalf("health JSON: %v\n%s", err, health)
	}
	names := map[string]bool{}
	for _, c := range doc.Checks {
		names[c.Name] = c.Healthy
	}
	for _, want := range []string{"device_switch", "device_ap", "source_aoscx"} {
		if _, ok := names[want]; !ok {
			t.Errorf("health lacks check %q: %v", want, names)
		}
	}
	if code != 200 || doc.Status != "ok" {
		t.Errorf("a fully adopted, freshly polled lab must be healthy: %d %s", code, health)
	}

	// read-only
	req, _ := http.NewRequest("POST", metricsURL, nil)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("POST to /metrics = %d", resp.StatusCode)
		}
		resp.Body.Close()
	}

	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestMetricsAddrSafety(t *testing.T) {
	for addr, ok := range map[string]bool{"127.0.0.1:0": true, "localhost:0": true, ":9109": false, "0.0.0.0:9109": false, "192.0.2.5:9109": false} {
		o := goodOpts(t)
		o.MetricsAddr = addr
		_, err := planLab(o)
		if (err == nil) != ok {
			t.Errorf("%q: err=%v want ok=%v", addr, err, ok)
		}
		if !ok && err != nil && !strings.Contains(fmt.Sprint(err), "loopback") {
			t.Errorf("%q: error should explain loopback: %v", addr, err)
		}
	}
	o := goodOpts(t)
	o.MetricsAddr, o.MetricsNonLoopback = "0.0.0.0:9109", true
	if _, err := planLab(o); err != nil {
		t.Errorf("explicit allowance must plan: %v", err)
	}
}

func TestClientCountMetricsCarryNoIdentifiers(t *testing.T) {
	reg := &obs.Registry{}
	snap := model.SwitchSnapshot{MACsKnown: true, MACs: []model.MACEntry{{Port: "1/1/5", MAC: "02:aa:00:00:00:01"}, {Port: "1/1/5", MAC: "02:aa:00:00:00:02"}},
		NeighborsKnown: true, Neighbors: []model.Neighbor{{Port: "1/1/1", ChassisID: "02:bb:00:00:00:01", Name: "secret-name"}}}
	registerClientCounts(reg, func() (model.SwitchSnapshot, bool) { return snap, true })
	var b strings.Builder
	reg.WriteMetrics(&b)
	text := b.String()
	for _, want := range []string{"sidecar_switch_mac_table_read 1", "sidecar_switch_learned_macs 2", "sidecar_switch_lldp_neighbours 1"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "02:aa") || strings.Contains(text, "secret-name") {
		t.Errorf("metrics must carry counts only:\n%s", text)
	}
	snap.MACsKnown, snap.MACs = false, nil
	b.Reset()
	reg.WriteMetrics(&b)
	if !strings.Contains(b.String(), "sidecar_switch_mac_table_read 0") || !strings.Contains(b.String(), "sidecar_switch_learned_macs 0") {
		t.Errorf("an unread table is reported as unread:\n%s", b.String())
	}
}
