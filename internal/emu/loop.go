package emu

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

// informClient is the only HTTP client that carries inform packets
// (controller-sidecar addition; upstream used http.DefaultClient). Informs are
// encrypted with the adoption key and must only ever reach the configured
// controller, so:
//   - redirects are NEVER followed (a 3xx is returned and treated as an error);
//   - environment proxies are ignored (a lab controller is on the LAN);
//   - connections and responses have timeouts.
var informClient = &http.Client{
	Timeout: 20 * time.Second,
	Transport: &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// State returns the device's current adoption state.
func (d *device) State() DeviceState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state
}

// run informs the controller, then sleeps for the current inform interval,
// until ctx is cancelled. The interval is re-read every cycle because
// controller responses (noop interval) can change it.
func (d *device) run(ctx context.Context) {
	for {
		d.informOnce(ctx)
		d.mu.Lock()
		interval := d.interval
		d.mu.Unlock()
		t := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// informStatusHeartbeat is how long a repeating inform status stays silent
// before noteStatus logs it again. Transitions alone are enough evidence for
// a device that gets adopted promptly, but a device the controller never
// lists 404s until the test gives up, and silence there is indistinguishable
// from a wedged emulator. A var, so tests can shorten it.
var informStatusHeartbeat = 60 * time.Second

// noteStatus records the inform's HTTP status and logs transitions plus a
// periodic heartbeat, never every inform: a pending device 404s every
// interval, and logging each one would bury the log lines that matter. The
// first 404 announces "pending, nothing queued"; the first 200 after a run of
// 404s reports the run length, which is the evidence that 404 meant "nothing
// queued" rather than a protocol mismatch. A run that outlives
// informStatusHeartbeat is relogged with its length, so a device stuck
// pending keeps saying so instead of going quiet.
func (d *device) noteStatus(status int) {
	now := time.Now()
	d.mu.Lock()
	d.statusNoted = true
	prev, run := d.lastStatus, d.statusRun
	if status == d.lastStatus {
		d.statusRun++
		run = d.statusRun
		since := now.Sub(d.lastStatusLog)
		if since < informStatusHeartbeat {
			d.mu.Unlock()
			return
		}
		d.lastStatusLog = now
		runLen := now.Sub(d.statusStart)
		d.mu.Unlock()
		hint := ""
		if status == 404 {
			hint = " (the controller does not know this device yet: it appears under Devices once discovered, then click Adopt)"
		}
		log.Printf("[%s] inform: still HTTP %d (%d in a row, %s)%s",
			d.spec.MAC, status, run, runLen.Round(time.Second), hint)
		return
	}
	d.lastStatus, d.statusRun, d.lastStatusLog, d.statusStart = status, 1, now, now
	d.mu.Unlock()
	d.recordEvent(fmt.Sprintf("inform HTTP %d", status)) // controller-sidecar
	// Logging after the unlock: log writes can block on I/O and must not
	// stall State readers (same pattern as applyResponse).
	switch {
	case status == http.StatusNotFound:
		log.Printf("[%s] inform: HTTP %d (nothing queued)", d.spec.MAC, status)
	case prev == 0:
		log.Printf("[%s] inform: HTTP %d", d.spec.MAC, status)
	default:
		log.Printf("[%s] inform: HTTP %d after %d x %d", d.spec.MAC, status, run, prev)
	}
}

// informOnce sends one inform packet and applies the controller's reply.
//
// HTTP 404 is the expected answer while the device is pending — the
// controller has nothing queued for a device nobody adopted — so it is
// not an error; noteStatus logs only the transitions into and out of a
// 404 run, keeping the run itself silent.
//
// The ADOPTING -> CONNECTED transition happens only when a reply arrives to
// an inform that was sent adopted: the state is sampled before applyResponse,
// not after. Sampling after would flip CONNECTED the instant set-adopt lands,
// before the controller has ever seen an adopt-key inform — ADOPTING would be
// unobservable and CONNECTED would claim a handshake that has not finished.
func (d *device) informOnce(ctx context.Context) {
	// controller-sidecar: reachability tracking. An inform is a success only when the
	// controller answered it as expected (HTTP 200 that decodes, or 404 while
	// still pending). Transport errors, redirects, 5xx and undecodable
	// replies are failures. Adoption state alone cannot tell these apart.
	ok := false
	defer func() {
		if ctx.Err() == nil {
			d.noteResult(ok)
		}
	}()
	now := time.Now()
	// controller-sidecar: fetch the observation outside the lock (providers serve a
	// cached snapshot), then attach it for this inform.
	var tel *inform.Telemetry
	if d.telemetry != nil {
		t := d.telemetry.Telemetry(now)
		tel = &t
	}
	d.mu.Lock()
	if tel != nil {
		d.session.SetTelemetry(tel)
	}
	enc, err := d.session.EncodeInform(now)
	payload := d.session.LastPayload() // controller-sidecar
	url := d.session.InformURL()
	key := d.session.AuthKey()
	d.mu.Unlock()
	if d.rec != nil && err == nil { // controller-sidecar: evidence capture (sanitized by the recorder)
		d.rec.Record(d.spec.MAC, RecInform, payload)
	}
	if err != nil {
		log.Printf("[%s] encode inform: %v", d.spec.MAC, err)
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(enc))
	if err != nil {
		log.Printf("[%s] build inform request: %v", d.spec.MAC, err)
		return
	}
	req.Header.Set("Content-Type", "application/x-binary")
	resp, err := informClient.Do(req) // controller-sidecar: owned client (see informClient)
	if err != nil {
		if ctx.Err() == nil { // cancellation mid-flight is shutdown, not an error
			log.Printf("[%s] inform POST %s: %v", d.spec.MAC, url, err)
		}
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Printf("[%s] read inform response: %v", d.spec.MAC, err)
		return
	}
	d.noteStatus(resp.StatusCode)
	switch {
	case resp.StatusCode == http.StatusNotFound:
		// pending, nothing queued: expected and silent. Only a success while
		// pending; an adopted device told 404 has been forgotten.
		ok = d.State() == StatePending
		return
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		// controller-sidecar: a redirect is refused, never followed; the target is not logged
		log.Printf("[%s] inform got %s: REDIRECT REFUSED (informs only ever go to the configured controller)", d.spec.MAC, resp.Status)
		return
	case resp.StatusCode != http.StatusOK:
		// controller-sidecar: controller-supplied text is bounded and credential-redacted
		log.Printf("[%s] inform got %s: %s", d.spec.MAC, resp.Status, sanitizeLog(string(body), 200))
		d.resetIfKeyRejected() // controller-sidecar, issue #9 (rejected.go)
		return
	case len(body) == 0:
		ok = true
		return
	}

	dec, err := inform.Decode(body, key)
	if err != nil {
		log.Printf("[%s] decode inform response: %v", d.spec.MAC, err)
		return
	}
	ok = true
	d.mu.Lock()
	wasAdopting := d.state == StateAdopting
	d.mu.Unlock()
	if d.rec != nil { // controller-sidecar
		d.rec.Record(d.spec.MAC, RecReply, dec.Payload)
	}
	d.applyResponse(dec.Payload)
	// Notifications wait for a settled session: on the inform that completes adoption the
	// controller is still switching the session's encryption, and a burst sent then lost
	// all but the first event (the test-bed record). They are held and sent on a later inform.
	send := d.takeNotifs(wasAdopting, tel)
	if len(send) > 0 {
		d.sendNotifs(ctx, send)
	}
	if wasAdopting {
		d.mu.Lock()
		if d.session.Adopted() && d.state == StateAdopting {
			d.state = StateConnected
			log.Printf("[%s] adoption handshake complete -> CONNECTED", d.spec.MAC)
		}
		d.mu.Unlock()
	}
}

// takeNotifs queues the notifications of this inform and returns those that may be sent
// now. A device restored as already connected is not "settled" on its first inform of
// this process: the controller is still committing that inform's state, and a burst sent
// then dropped the first event (2.4 GHz channel 1, docs/11 2026-12-08). Only informs
// answered while connected count (a restored device spends its first informs in
// ADOPTING, lab evidence 2026-12-08): they wait for the second one, about ten seconds later.
func (d *device) takeNotifs(wasAdopting bool, tel *inform.Telemetry) []map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !wasAdopting && d.state == StateConnected {
		d.answered++
	}
	if tel != nil && len(tel.Notifs) > 0 {
		d.pendingNotifs = append(d.pendingNotifs, tel.Notifs...)
		if len(d.pendingNotifs) > maxNotifs {
			d.pendingNotifs = d.pendingNotifs[len(d.pendingNotifs)-maxNotifs:]
		}
	}
	if !wasAdopting && d.state == StateConnected && d.answered >= 2 {
		send := d.pendingNotifs
		d.pendingNotifs = nil
		return send
	}
	return nil
}

// maxNotifs bounds the notification informs sent after one regular inform.
const maxNotifs = 600

// sendNotifs posts each event as its own notification inform; replies are ignored
// and a failure stops the batch (the next refresh sends them again).
func (d *device) sendNotifs(ctx context.Context, events []map[string]any) {
	if len(events) > maxNotifs {
		events = events[:maxNotifs]
	}
	for _, ev := range events {
		if ctx.Err() != nil {
			return
		}
		d.mu.Lock()
		enc, err := d.session.EncodeNotif(time.Now(), ev)
		url := d.session.InformURL()
		d.mu.Unlock()
		if err != nil {
			return
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(enc))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/x-binary")
		resp, err := informClient.Do(req)
		if err != nil {
			return
		}
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		select { // paced, not a burst
		case <-ctx.Done():
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// UnreachableAfter is how many consecutive failed informs make a device
// report itself unreachable. Three at the 10 s default interval is 30 s: long
// enough to ignore one dropped inform, short enough to show a real outage.
const UnreachableAfter = 3

// Reach is the controller-reachability view of one device (controller-sidecar).
type Reach struct {
	ConsecutiveFailures int
	LastSuccess         time.Time // zero if never
	Unreachable         bool
}

func (d *device) noteResult(ok bool) {
	now := time.Now()
	d.mu.Lock()
	if !d.statusNoted && !ok {
		d.lastStatus, d.statusRun = 0, 0 // no answer at all: the run of equal statuses is over
	}
	d.statusNoted = false
	if ok {
		recovered := d.failStreak >= UnreachableAfter
		d.failStreak = 0
		d.lastOK = now
		d.mu.Unlock()
		if recovered {
			d.recordEvent("controller reachable again")
			log.Printf("[%s] controller reachable again", d.spec.MAC)
		}
		return
	}
	d.failStreak++
	n := d.failStreak
	d.mu.Unlock()
	if n == UnreachableAfter {
		d.recordEvent("controller unreachable")
		log.Printf("[%s] controller UNREACHABLE (%d informs in a row without a valid answer)", d.spec.MAC, n)
	}
}

func (d *device) reach() Reach {
	d.mu.Lock()
	defer d.mu.Unlock()
	return Reach{ConsecutiveFailures: d.failStreak, LastSuccess: d.lastOK, Unreachable: d.failStreak >= UnreachableAfter}
}
