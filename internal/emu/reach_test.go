package emu

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// Found in the first real M0 run: adoption state stays CONNECTED while the
// controller is down. Reachability must show the outage and the recovery.
func TestReachabilityShowsControllerOutageAndRecovery(t *testing.T) {
	var d *device
	fc := newFakeController(t, func() DeviceState { return d.State() })
	var mode atomic.Int32 // 0 up, 1 HTTP 503, 2 connection dropped
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 1:
			http.Error(w, "starting", http.StatusServiceUnavailable)
		case 2:
			hj, _ := w.(http.Hijacker)
			c, _, _ := hj.Hijack()
			c.Close()
		default:
			fc.handleInform(w, r)
		}
	}))
	defer srv.Close()

	spec := eavSpec()
	e := New(srv.URL+"/inform", WithInformInterval(15*time.Millisecond))
	if err := e.Add(spec); err != nil {
		t.Fatal(err)
	}
	d = e.devices[spec.MAC]
	fc.adoptCalled.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.Start(ctx)
	defer e.Stop()
	wctx, wc := context.WithTimeout(context.Background(), 3*time.Second)
	defer wc()
	if err := e.WaitState(wctx, spec.MAC, StateConnected); err != nil {
		t.Fatal(err)
	}
	waitReach := func(want bool) Reach {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if r, _ := e.Reachability(spec.MAC); r.Unreachable == want {
				return r
			}
			time.Sleep(5 * time.Millisecond)
		}
		r, _ := e.Reachability(spec.MAC)
		t.Fatalf("Unreachable never became %v: %+v", want, r)
		return r
	}
	if r := waitReach(false); r.LastSuccess.IsZero() {
		t.Fatalf("a successful inform records LastSuccess: %+v", r)
	}

	for _, m := range []int32{2, 1} { // connection refused-like, then 503
		mode.Store(m)
		// the controller's noop reply sets a 1 s interval; during an outage no
		// reply arrives, so shorten it to keep the test fast
		d.mu.Lock()
		d.interval = 15 * time.Millisecond
		d.mu.Unlock()
		r := waitReach(true)
		if r.ConsecutiveFailures < UnreachableAfter {
			t.Fatalf("mode %d: %+v", m, r)
		}
		// the adoption state alone would have lied
		if st, _ := e.State(spec.MAC); st != StateConnected {
			t.Fatalf("adoption state is expected to stay CONNECTED: %v", st)
		}
		mode.Store(0)
		waitReach(false)
	}
}

// A device the controller has not adopted yet gets 404; that is expected, not
// an outage.
func TestPendingNotFoundIsNotAnOutage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }))
	defer srv.Close()
	spec := eavSpec()
	e := New(srv.URL+"/inform", WithInformInterval(10*time.Millisecond))
	if err := e.Add(spec); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.Start(ctx)
	defer e.Stop()
	time.Sleep(200 * time.Millisecond)
	if r, _ := e.Reachability(spec.MAC); r.Unreachable || r.ConsecutiveFailures != 0 || r.LastSuccess.IsZero() {
		t.Fatalf("pending 404s are success: %+v", r)
	}
}
