package emu

// controller-sidecar addition (issue #9): an adopted device whose adoption key
// the controller no longer accepts returns to the unadopted state by itself.
//
// A device drops its key when the controller tells it to (setdefault), which a
// controller does on a forget if the device informs while the forget is
// pending. A device that was not running then keeps a key of a record that no
// longer exists: every inform is answered with HTTP 400 and, without this, it
// stayed that way until its state file was removed by hand.
//
// The condition is deliberately narrow. Only HTTP 400 counts: it is what
// controllers 10.6.109 and 11.1.61 were seen to answer to an inform encrypted
// with the key of a forgotten device (docs/11, 2026-12-07 and 2026-12-10).
// Nothing else does: a controller that is restarting or updating itself was
// seen to answer 503, refuse connections and time out (docs/11, 2026-12-10),
// and a 404 can come from a web server whose application is not up yet. The
// 400s must be consecutive (any other answer, or none, starts the count
// again) and must have lasted a minimum time, so a short burst of them is not
// enough. The minimum is deliberately long: an adopted device wrongly dropped
// to PENDING on a production controller is worse than an operator waiting,
// and the one controller restart on record was three minutes of failures.

import (
	"log"
	"net/http"
	"time"
)

// keyRejectPolicy is when a run of HTTP 400 answers counts as "the key is no
// longer accepted": at least after informs in a row, the first at least minAge
// ago. The zero value means the defaults.
type keyRejectPolicy struct {
	after  int
	minAge time.Duration
}

// The time is what decides at the 10 s interval a restored device starts with;
// the count keeps a slow interval from resetting on two or three answers.
const (
	defaultKeyRejectedAfter  = 6
	defaultKeyRejectedMinAge = 5 * time.Minute
)

// WithKeyRejectedReset changes how many consecutive HTTP 400 answers, over how
// long, make an adopted device give up its key. after < 1 switches the
// behaviour off. The defaults are 6 informs and five minutes.
func WithKeyRejectedReset(after int, minAge time.Duration) Option {
	return func(e *Emu) {
		if after < 1 {
			after = -1
		}
		e.keyReject = keyRejectPolicy{after: after, minAge: minAge}
	}
}

// resetIfKeyRejected is called after an inform was answered with a status other
// than 200 (noteStatus has already counted it). When the policy is met it does
// what a setdefault from the controller does: default key, PENDING, persisted
// adoption deleted.
func (d *device) resetIfKeyRejected() {
	p := d.keyReject
	if p.after == 0 {
		p = keyRejectPolicy{after: defaultKeyRejectedAfter, minAge: defaultKeyRejectedMinAge}
	}
	d.mu.Lock()
	run, age := d.statusRun, time.Since(d.statusStart)
	if p.after < 0 || d.lastStatus != http.StatusBadRequest || !d.session.Adopted() || run < p.after || age < p.minAge {
		d.mu.Unlock()
		return
	}
	// The session's own reset, so the two paths cannot drift apart. It is not a
	// controller command and is not counted or delivered as one.
	d.session.Apply(time.Now(), []byte(`{"_type":"cmd","cmd":"setdefault"}`))
	d.state = StatePending
	d.mu.Unlock()
	log.Printf("[%s] the controller no longer accepts this device's adoption key (HTTP 400 for %d informs in a row, %s): it was forgotten while this service was not running. Back to PENDING with the default key; adopt it again in UniFi",
		d.spec.MAC, run, age.Round(time.Second))
	d.recordEvent("adoption key rejected by the controller, back to PENDING")
	d.persist()
}
