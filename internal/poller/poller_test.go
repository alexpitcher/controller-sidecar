package poller

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type hinted struct{ d time.Duration }

func (h hinted) Error() string              { return "rate limited" }
func (h hinted) BackoffHint() time.Duration { return h.d }

func run(t *testing.T, p *Poller[int], d time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	p.Run(ctx)
}

func TestFirstFetchIsImmediateAndLatestServedWithoutBlocking(t *testing.T) {
	var n atomic.Int64
	p := &Poller[int]{Name: "t", Interval: time.Hour, Fetch: func(context.Context) (int, error) { return int(n.Add(1)), nil }}
	if _, ok := p.Latest(); ok {
		t.Fatal("no value before the first fetch")
	}
	run(t, p, 100*time.Millisecond)
	if v, ok := p.Latest(); !ok || v != 1 || n.Load() != 1 {
		t.Fatalf("v=%d ok=%v fetches=%d (an hourly poller fetches once at start)", v, ok, n.Load())
	}
}

func TestKeepsLastGoodValueOnFailure(t *testing.T) {
	var n atomic.Int64
	p := &Poller[int]{Name: "t", Interval: 10 * time.Millisecond, MaxBackoff: 20 * time.Millisecond,
		Fetch: func(context.Context) (int, error) {
			if n.Add(1) == 1 {
				return 42, nil
			}
			return 0, errors.New("boom")
		}}
	run(t, p, 150*time.Millisecond)
	if v, ok := p.Latest(); !ok || v != 42 {
		t.Fatalf("last good value must survive failures: %d %v", v, ok)
	}
	st := p.Status()
	if st.Successes != 1 || st.Failures < 2 || st.ConsecutiveFailures != st.Failures || st.LastError == nil {
		t.Fatalf("%+v", st)
	}
}

func TestBackoffDoublesCapsAndResets(t *testing.T) {
	p := &Poller[int]{Interval: 100 * time.Millisecond, MaxBackoff: 500 * time.Millisecond}
	err := errors.New("x")
	for consecutive, want := range map[int]time.Duration{
		1: 100 * time.Millisecond, 2: 200 * time.Millisecond, 3: 400 * time.Millisecond,
		4: 500 * time.Millisecond, 9: 500 * time.Millisecond,
	} {
		if got := p.next(err, consecutive); got != want {
			t.Errorf("after %d failures: %v, want %v", consecutive, got, want)
		}
	}
	if got := p.next(nil, 0); got != 100*time.Millisecond {
		t.Errorf("success resets to the interval, got %v", got)
	}
}

func TestRetryAfterHintHonouredButNeverShortensBackoff(t *testing.T) {
	p := &Poller[int]{Interval: 100 * time.Millisecond, MaxBackoff: time.Hour}
	if got := p.next(hinted{d: 5 * time.Second}, 1); got != 5*time.Second {
		t.Errorf("hint longer than backoff must win: %v", got)
	}
	if got := p.next(hinted{d: time.Millisecond}, 3); got != 400*time.Millisecond {
		t.Errorf("a tiny hint must not shorten the backoff: %v", got)
	}
	if got := p.next(hinted{}, 1); got != 100*time.Millisecond {
		t.Errorf("no hint = plain backoff: %v", got)
	}
	// wrapped errors still expose the hint
	if got := p.next(errors.Join(errors.New("ctx"), hinted{d: time.Second}), 1); got != time.Second {
		t.Errorf("wrapped hint ignored: %v", got)
	}
}

func TestJitterStaysInBounds(t *testing.T) {
	p := &Poller[int]{Interval: time.Second, Jitter: 0.1}
	for i := 0; i < 500; i++ {
		d := p.next(nil, 0)
		if d < 900*time.Millisecond || d > 1100*time.Millisecond {
			t.Fatalf("jitter out of bounds: %v", d)
		}
	}
}

func TestFetchesNeverOverlapAndStopOnCancel(t *testing.T) {
	var inflight, maxInflight, total atomic.Int64
	p := &Poller[int]{Interval: time.Millisecond, Fetch: func(ctx context.Context) (int, error) {
		c := inflight.Add(1)
		if c > maxInflight.Load() {
			maxInflight.Store(c)
		}
		time.Sleep(5 * time.Millisecond)
		inflight.Add(-1)
		return int(total.Add(1)), nil
	}}
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { p.Run(ctx); close(done) }()
	time.Sleep(80 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if maxInflight.Load() != 1 || total.Load() < 3 {
		t.Fatalf("max in-flight %d, total %d", maxInflight.Load(), total.Load())
	}
}

func TestOnErrorReportsScheduleAndRecoveryClearsError(t *testing.T) {
	var n atomic.Int64
	var seen []int
	p := &Poller[int]{Name: "cx", Interval: 5 * time.Millisecond, MaxBackoff: 10 * time.Millisecond,
		Fetch: func(context.Context) (int, error) {
			if n.Add(1) <= 2 {
				return 0, errors.New("down")
			}
			return 7, nil
		},
		OnError: func(name string, _ error, consecutive int, next time.Duration) {
			if name != "cx" || next <= 0 {
				t.Errorf("bad OnError args %q %v", name, next)
			}
			seen = append(seen, consecutive)
		}}
	run(t, p, 100*time.Millisecond)
	if len(seen) != 2 || seen[0] != 1 || seen[1] != 2 {
		t.Fatalf("OnError consecutive counts = %v", seen)
	}
	if v, ok := p.Latest(); !ok || v != 7 {
		t.Fatal("recovered value expected")
	}
	if st := p.Status(); st.ConsecutiveFailures != 0 || st.LastError != nil {
		t.Fatalf("recovery must clear the failure state: %+v", st)
	}
}

// A read that panics is a failed poll: the service keeps the last good value,
// counts the panic, hands the stack to the process hook and polls again.
func TestAPanicInFetchIsAFailedPollWithItsStack(t *testing.T) {
	var gotName string
	var gotStack []byte
	var values atomic.Int64
	SetHooks(Hooks{
		Panic: func(name string, v any, stack []byte) { gotName, gotStack = name, stack },
		Value: func(string, any) { values.Add(1) },
	})
	defer SetHooks(Hooks{})
	var n atomic.Int64
	var errs []error
	p := &Poller[int]{Name: "sw", Interval: 2 * time.Millisecond, MaxBackoff: 4 * time.Millisecond,
		Fetch: func(context.Context) (int, error) {
			switch n.Add(1) {
			case 1:
				return 7, nil
			case 2:
				var m map[string]int
				m["x"] = 1 // nil map write: a runtime panic
			}
			return 9, nil
		},
		OnError: func(_ string, err error, _ int, _ time.Duration) { errs = append(errs, err) }}
	run(t, p, 100*time.Millisecond)
	var pe *PanicError
	if len(errs) != 1 || !errors.As(errs[0], &pe) {
		t.Fatalf("the panic must reach OnError once as a PanicError: %v", errs)
	}
	if gotName != "sw" || !strings.Contains(string(gotStack), "poller_test.go") {
		t.Fatalf("hook got name %q and a stack without the panicking frame:\n%s", gotName, gotStack)
	}
	st := p.Status()
	if st.Panics != 1 || st.Failures != 1 || st.Successes < 2 {
		t.Fatalf("%+v", st)
	}
	if v, ok := p.Latest(); !ok || v != 9 {
		t.Fatalf("polling must go on after the panic: %v %v", v, ok)
	}
	if values.Load() != int64(st.Successes) {
		t.Fatalf("the value hook must see each good read: %d of %d", values.Load(), st.Successes)
	}
}
