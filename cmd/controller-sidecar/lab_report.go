package main

// The run report: what actually happened during a lab run, measured, and
// checked against the M0 gate in docs/07 ("60 minutes connected; reconnects
// after restart and controller downtime; ... all controller-origin commands
// logged by type"). It contains roles, model codes, state names and counts
// only: no MACs, addresses, SSIDs or client data, so it can be pasted into the
// evidence log as is.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"time"
)

// M0Gate is the continuous-connected time the gate asks for.
const M0Gate = 60 * time.Minute

type transition struct {
	AtSec float64 `json:"at_sec"`
	State string  `json:"state"`
}

type deviceReport struct {
	Role                string             `json:"role"`
	Model               string             `json:"model"`
	TimeInStateSec      map[string]float64 `json:"time_in_state_sec"`
	LongestConnectedSec float64            `json:"longest_connected_sec"`
	Transitions         []transition       `json:"transitions"`
	ControllerReplies   map[string]int     `json:"controller_replies"`

	cur          string
	curSince     time.Time
	connectSince time.Time
}

type runReport struct {
	start time.Time
	devs  []*deviceReport
	byRol map[string]*deviceReport
}

func newRunReport(now time.Time) *runReport {
	crashRep.Load().markStarted() // runLab is past its start: an error from here on is not a refused start
	return &runReport{start: now, byRol: map[string]*deviceReport{}}
}

func (r *runReport) add(role, model string) {
	d := &deviceReport{Role: role, Model: model, TimeInStateSec: map[string]float64{}, ControllerReplies: map[string]int{}}
	r.devs = append(r.devs, d)
	r.byRol[role] = d
	crashRep.Load().setPersona(role, model) // a crash report names the personas
}

// sample records the device's current state at time now. Call it regularly.
func (r *runReport) sample(role, state string, now time.Time) {
	d := r.byRol[role]
	if d == nil {
		return
	}
	if d.cur == "" {
		d.cur, d.curSince = state, now
		d.Transitions = append(d.Transitions, transition{now.Sub(r.start).Seconds(), state})
		if state == "CONNECTED" {
			d.connectSince = now
		}
		return
	}
	if state == d.cur {
		return
	}
	d.close(now)
	d.cur, d.curSince = state, now
	d.Transitions = append(d.Transitions, transition{now.Sub(r.start).Seconds(), state})
	if state == "CONNECTED" {
		d.connectSince = now
	}
}

// close accounts the interval that ends now.
func (d *deviceReport) close(now time.Time) {
	span := now.Sub(d.curSince)
	d.TimeInStateSec[d.cur] += span.Seconds()
	if d.cur == "CONNECTED" && span.Seconds() > d.LongestConnectedSec {
		d.LongestConnectedSec = span.Seconds()
	}
}

func (r *runReport) finish(now time.Time, replies func(role string) map[string]int) {
	for _, d := range r.devs {
		if d.cur != "" {
			d.close(now)
			d.curSince = now
		}
		if replies != nil {
			d.ControllerReplies = replies(d.Role)
		}
	}
}

// keepalive and config replies are routine; anything else is worth listing.
var routine = map[string]bool{"noop": true, "setparam": true, "setstate": true}

// Text prints the human summary and the M0 gate verdict.
func (r *runReport) Text(w io.Writer, now time.Time) {
	fmt.Fprintf(w, "\n=== LAB RUN REPORT (%s) ===\n", now.Sub(r.start).Round(time.Second))
	for _, d := range r.devs {
		fmt.Fprintf(w, "%s (%s):\n", d.Role, d.Model)
		states := make([]string, 0, len(d.TimeInStateSec))
		for s := range d.TimeInStateSec {
			states = append(states, s)
		}
		sort.Strings(states)
		for _, s := range states {
			fmt.Fprintf(w, "  %-10s %s\n", s, (time.Duration(d.TimeInStateSec[s] * float64(time.Second))).Round(time.Second))
		}
		fmt.Fprintf(w, "  longest continuous CONNECTED: %s\n", (time.Duration(d.LongestConnectedSec * float64(time.Second))).Round(time.Second))
		fmt.Fprintf(w, "  state transitions: %d\n", len(d.Transitions))
		var cmds, other []string
		for c, n := range d.ControllerReplies {
			cmds = append(cmds, fmt.Sprintf("%s=%d", c, n))
			if !routine[c] {
				other = append(other, c)
			}
		}
		sort.Strings(cmds)
		sort.Strings(other)
		fmt.Fprintf(w, "  controller replies: %v\n", cmds)
		if len(other) > 0 {
			fmt.Fprintf(w, "  non-routine controller commands seen (each was acknowledged virtually; none reached a real device): %v\n", other)
		}
	}
	fmt.Fprintf(w, "M0 gate, evidence for this run only:\n")
	for _, d := range r.devs {
		ok := time.Duration(d.LongestConnectedSec*float64(time.Second)) >= M0Gate
		fmt.Fprintf(w, "  %-7s >= %s continuously CONNECTED: %s\n", d.Role, M0Gate, map[bool]string{true: "YES", false: "NO"}[ok])
	}
	fmt.Fprintf(w, "  restart survival and controller-downtime reconnection are NOT measured by one run: run again with -state-dir, and stop/start the controller, then compare reports.\n")
	fmt.Fprintf(w, "  The gate needs a REAL controller; a run against a stub proves nothing about it.\n")
}

// WriteJSON saves the report (0600).
func (r *runReport) WriteJSON(path string, now time.Time) error {
	doc := map[string]any{
		"started_utc": r.start.UTC().Format(time.RFC3339), "duration_sec": now.Sub(r.start).Seconds(),
		"m0_gate_continuous_sec": M0Gate.Seconds(), "devices": r.devs,
	}
	b, err := json.MarshalIndent(doc, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}
