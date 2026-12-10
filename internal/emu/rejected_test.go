package emu

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

const staleKey = "00112233445566778899aabbccddeeff"

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

// Issue #9: a persona forgotten in UniFi while its service was stopped comes
// back with the key of a record that no longer exists. The controller answers
// HTTP 400; the persona must give the key up by itself and be adoptable again.
func TestForgottenWhileStoppedReturnsToPendingAndIsAdoptedAgain(t *testing.T) {
	store := newMem()
	mac := eavSpec().MAC
	store.Save(mac, inform.SessionState{Key: staleKey, Adopted: true, Cfgversion: "abc"})

	fc := newFakeController(t, nil) // knows nothing of staleKey: 400 "undecryptable"
	e := New(fc.informURL(), WithInformInterval(10*time.Millisecond), WithStateStore(store),
		WithKeyRejectedReset(4, 30*time.Millisecond))
	if err := e.Add(eavSpec()); err != nil {
		t.Fatal(err)
	}
	old := e.AdoptionID(mac)
	if st, _ := e.State(mac); st != StateAdopting || old == "" {
		t.Fatalf("starts on the restored key: %v %q", st, old)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := e.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer e.Stop()

	if err := e.WaitState(waitCtx(t, 5*time.Second), mac, StatePending); err != nil {
		t.Fatalf("the rejected key is never given up: %v", err)
	}
	waitFor(t, "an inform with the default key", fc.sawDefault.Load)
	waitFor(t, "the persisted adoption deleted", func() bool { _, ok := store.get(mac); return !ok })
	if id := e.AdoptionID(mac); id != "" {
		t.Fatalf("unadopted: no adoption id, got %q", id)
	}
	if fc.sawAdopted.Load() {
		t.Fatal("the fake controller accepted the stale key: the test proves nothing")
	}

	fc.adoptCalled.Store(true) // the operator clicks Adopt
	if err := e.WaitState(waitCtx(t, 5*time.Second), mac, StateConnected); err != nil {
		t.Fatal(err)
	}
	if st, ok := store.get(mac); !ok || st.Key != adoptKey {
		t.Fatalf("the new adoption is persisted: %+v %v", st, ok)
	}
	if id := e.AdoptionID(mac); id == "" || id == old {
		t.Fatalf("the re-adoption is another adoption: %q, before %q", id, old)
	}
}

// An adopted persona must stay adopted through anything that is not a steady
// rejection of its key: a controller that restarts or updates itself (503,
// dropped connections, 404), and 400s that do not last.
func TestOnlyASteadyRejectionOfTheKeyResetsTheAdoption(t *testing.T) {
	// what one inform gets; 0 = the connection is dropped, 200 = the controller answers
	outage := []int{400, 400, 400, 503, 400, 400, 400, 0, 400, 400, 400, 404, 502, 0, 0, 400, 400, 400, 200}
	for _, tc := range []struct {
		name  string
		opt   Option
		reply func(n int64) int
	}{
		{"interrupted 400s", WithKeyRejectedReset(4, 0), func(n int64) int { return outage[int(n)%len(outage)] }},
		{"steady 400 for less than the minimum time", WithKeyRejectedReset(4, time.Hour), func(int64) int { return 400 }},
		{"steady 400, default policy", func(*Emu) {}, func(int64) int { return 400 }},
		{"steady 404", WithKeyRejectedReset(4, 0), func(int64) int { return 404 }},
		{"switched off", WithKeyRejectedReset(0, 0), func(int64) int { return 400 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newMem()
			mac := eavSpec().MAC
			store.Save(mac, inform.SessionState{Key: adoptKey, Adopted: true, Cfgversion: "abc"})
			fc := newFakeController(t, nil)
			fc.adoptCalled.Store(true)
			var n atomic.Int64
			var up atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				code := 200
				if !up.Load() {
					code = tc.reply(n.Add(1) - 1)
				}
				switch code {
				case 200:
					fc.handleInform(w, r)
				case 0:
					c, _, _ := w.(http.Hijacker).Hijack()
					c.Close()
				default:
					http.Error(w, "no", code)
				}
			}))
			defer srv.Close()
			e := New(srv.URL+"/inform", WithInformInterval(5*time.Millisecond), WithStateStore(store), tc.opt)
			if err := e.Add(eavSpec()); err != nil {
				t.Fatal(err)
			}
			id := e.AdoptionID(mac)
			d := e.devices[mac]
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if err := e.Start(ctx); err != nil {
				t.Fatal(err)
			}
			defer e.Stop()
			waitFor(t, "60 informs", func() bool {
				d.mu.Lock()
				d.interval = 5 * time.Millisecond // a noop reply sets 1 s
				d.mu.Unlock()
				return n.Load() >= 60
			})
			up.Store(true)
			if err := e.WaitState(waitCtx(t, 5*time.Second), mac, StateConnected); err != nil {
				t.Fatal(err)
			}
			if fc.sawDefault.Load() {
				t.Fatal("the controller saw a default-key inform: the adopted persona would appear as a new device")
			}
			if st, ok := store.get(mac); !ok || st.Key != adoptKey || e.AdoptionID(mac) != id || store.deletes != 0 {
				t.Fatalf("the adoption is kept: %+v %v, %d deletes", st, ok, store.deletes)
			}
		})
	}
}

// The default policy, without waiting for it: steady 400s for just under five
// minutes keep the adoption, however many there were; past five minutes it goes.
func TestDefaultPolicyWaitsFiveMinutes(t *testing.T) {
	e := New("http://10.0.0.5:8080/inform")
	if err := e.Add(eavSpec()); err != nil {
		t.Fatal(err)
	}
	d := e.devices[eavSpec().MAC]
	d.applyResponse([]byte(`{"_type":"cmd","cmd":"set-adopt","key":"` + adoptKey + `"}`))
	run := func(n int, age time.Duration) DeviceState {
		d.mu.Lock()
		d.lastStatus, d.statusRun, d.statusStart = http.StatusBadRequest, n, time.Now().Add(-age)
		d.mu.Unlock()
		d.resetIfKeyRejected()
		return d.State()
	}
	if st := run(1000, 5*time.Minute-time.Second); st != StateAdopting {
		t.Fatalf("under five minutes: the adoption is kept, got %v", st)
	}
	if st := run(5, time.Hour); st != StateAdopting {
		t.Fatalf("fewer than six answers: the adoption is kept, got %v", st)
	}
	if st := run(30, 5*time.Minute+time.Second); st != StatePending || deviceKey(d) != inform.DefaultKey {
		t.Fatalf("five minutes of 400: back to PENDING on the default key, got %v", st)
	}
}
