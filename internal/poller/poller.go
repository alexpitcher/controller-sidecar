// Package poller runs a vendor fetch on an interval and caches the last good
// result. It is deliberately dumb about vendors: it knows intervals, backoff
// and Retry-After hints, nothing else.
//
// Failure policy (docs/04): a failed poll keeps the previous good value; it is
// never replaced by an invented "everything down" value. A fetch that panics
// is a failed poll (PanicError), not the end of the process. Staleness is decided
// by the consumer from the value's own timestamp.
package poller

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

// PanicError is what a fetch that panicked becomes: a failed poll. A read must
// not take the service down, so the panic is contained here, counted, and
// handed to the process's panic hook with its stack. Only reads run in a
// poller; nothing on the write path is recovered this way.
type PanicError struct {
	Value any
	Stack []byte
}

func (e *PanicError) Error() string { return fmt.Sprintf("the read panicked (contained): %v", e.Value) }

// Hooks are process-wide observers, set once at start by the command. Both are
// optional and must not block.
type Hooks struct {
	// Panic receives each contained panic: the poller's name, the panic value
	// and the stack of the goroutine that panicked.
	Panic func(name string, value any, stack []byte)
	// Value receives each successfully fetched value (to learn which
	// identifiers a later report has to mask). It must not keep or change it.
	Value func(name string, v any)
}

var hooks atomic.Pointer[Hooks]

// SetHooks installs the process-wide observers.
func SetHooks(h Hooks) { hooks.Store(&h) }

// Hinter is implemented by errors that carry a server backoff hint
// (for example mist.RateLimitedError for HTTP 429 Retry-After).
type Hinter interface{ BackoffHint() time.Duration }

// Status is a snapshot of the poller's health for logs and metrics.
type Status struct {
	Successes int
	Failures  int
	// Panics counts the failures that were a contained panic in the fetch.
	Panics              int
	ConsecutiveFailures int
	LastSuccess         time.Time
	LastError           error
	NextDelay           time.Duration
}

type Poller[T any] struct {
	Name     string
	Interval time.Duration
	// Jitter is the +/- fraction applied to every delay (0.1 = 10%), so
	// pollers started together do not stay in lockstep.
	Jitter float64
	// MaxBackoff caps the delay after repeated failures (default 15 minutes).
	MaxBackoff time.Duration
	Fetch      func(ctx context.Context) (T, error)
	// OnError, if set, receives each failure (already scrubbed by the clients).
	OnError func(name string, err error, consecutive int, next time.Duration)

	mu     sync.Mutex
	latest T
	have   bool
	st     Status
	rnd    *rand.Rand
}

// Latest returns the most recent successful fetch. ok=false until the first
// success. It never blocks on vendor I/O.
func (p *Poller[T]) Latest() (T, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.latest, p.have
}

func (p *Poller[T]) Status() Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.st
}

func (p *Poller[T]) jitter(d time.Duration) time.Duration {
	if p.Jitter <= 0 {
		return d
	}
	if p.rnd == nil {
		p.rnd = rand.New(rand.NewSource(time.Now().UnixNano()))
	}
	f := 1 + (p.rnd.Float64()*2-1)*p.Jitter
	return time.Duration(float64(d) * f)
}

// next computes the delay before the next attempt.
func (p *Poller[T]) next(err error, consecutive int) time.Duration {
	if err == nil {
		return p.jitter(p.Interval)
	}
	max := p.MaxBackoff
	if max <= 0 {
		max = 15 * time.Minute
	}
	d := p.Interval
	for i := 1; i < consecutive && d < max; i++ {
		d *= 2
	}
	if d > max {
		d = max
	}
	var h Hinter
	if errors.As(err, &h) {
		if hint := h.BackoffHint(); hint > d {
			d = hint
		}
	}
	return p.jitter(d)
}

// fetch runs Fetch once and turns a panic in it into a *PanicError.
func (p *Poller[T]) fetch(ctx context.Context) (v T, err error) {
	defer func() {
		if r := recover(); r != nil {
			var zero T
			v, err = zero, &PanicError{Value: r, Stack: debug.Stack()}
		}
	}()
	return p.Fetch(ctx)
}

// Run fetches immediately, then repeatedly, until ctx is done. Fetches never
// overlap: the next delay starts when the previous fetch returns.
func (p *Poller[T]) Run(ctx context.Context) {
	for {
		v, err := p.fetch(ctx)
		h := hooks.Load()
		var pe *PanicError
		if errors.As(err, &pe) && h != nil && h.Panic != nil {
			h.Panic(p.Name, pe.Value, pe.Stack) // reported even while stopping
		}
		if ctx.Err() != nil {
			return
		}
		if err == nil && h != nil && h.Value != nil {
			h.Value(p.Name, v)
		}
		p.mu.Lock()
		if err == nil {
			p.latest, p.have = v, true
			p.st.Successes++
			p.st.ConsecutiveFailures = 0
			p.st.LastSuccess = time.Now()
			p.st.LastError = nil
		} else {
			p.st.Failures++
			if pe != nil {
				p.st.Panics++
			}
			p.st.ConsecutiveFailures++
			p.st.LastError = err
		}
		d := p.next(err, p.st.ConsecutiveFailures)
		p.st.NextDelay = d
		consecutive := p.st.ConsecutiveFailures
		p.mu.Unlock()
		if err != nil && p.OnError != nil {
			p.OnError(p.Name, err, consecutive, d)
		}
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}
