package aoscx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// FetchSwitch polls the switch once and normalizes it onto layout.
//
// Requests per poll: 1 collection GET (interfaces, depth=2) plus 1 GET per
// access port for PoE, plus 1 GET of the chassis' PoE power while no port is
// powering anything (docs/04 warns GETs cost the switch CPU; keep
// polling.aoscx_seconds >= 20). The PoE sub-resource path
// /system/interfaces/<name>/poe_interface is documented; whether a
// wildcard (%2A) works for it is unverified, so it is not used.
//
// A failure of the interface collection fails the poll (the caller keeps its
// previous snapshot and lets it age). A failure of one port's PoE only makes
// that port's PoE unavailable and is listed in PartialErrors.
func (s *Session) FetchSwitch(ctx context.Context, layout []PortSpec, source string, now time.Time) (Result, error) {
	ifaces, err := s.FetchInterfaces(ctx)
	if err != nil {
		return Result{}, err
	}
	raw := RawObservation{Interfaces: ifaces, PoE: map[string]PoEInterface{}}

	report, err := Discover(raw.Interfaces, layout)
	if err != nil {
		return Result{Layout: report}, err // wrong device / stack: report nothing rather than nonsense
	}

	var partial []string
	for _, spec := range layout {
		if spec.Kind != model.KindAccess {
			continue
		}
		if _, present := raw.Interfaces[spec.NativeID]; !present {
			continue
		}
		b, err := s.Get(ctx, "system/interfaces/"+url.PathEscape(spec.NativeID)+"/poe_interface")
		var se *StatusError
		switch {
		case err == nil:
			var p PoEInterface
			if json.Unmarshal(b, &p) == nil {
				raw.PoE[spec.NativeID] = p
			} else {
				partial = append(partial, spec.NativeID+": undecodable PoE reply")
			}
		case errors.As(err, &se) && se.Status == http.StatusNotFound:
			// no PoE on this port: leave PoE nil (no data source), not zero
		case ctx.Err() != nil:
			return Result{}, ctx.Err()
		default:
			partial = append(partial, spec.NativeID+": "+err.Error())
		}
	}
	// A switch without PoE hardware can still answer the per-port read, with a
	// port that is forever "searching" (reported from a virtual AOS-CX switch
	// by the lab tester, 2026-12-11; its replies have not been read by the
	// project, see agent-inbox). What tells it from a PoE switch with nothing plugged in is
	// the chassis: it has no PoE power to give. Only then, and only while no
	// port shows power at work, is PoE left out: unavailable, not "searching".
	noPoE := false
	if len(raw.PoE) > 0 && !anyPowering(raw.PoE) {
		if _, err := s.FetchPoEBudget(ctx); errors.Is(err, ErrNoPoEBudget) {
			raw.PoE, noPoE = map[string]PoEInterface{}, true
		} else if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
	}
	res := Normalize(raw, layout, source, "live AOS-CX REST "+s.version, now)
	res.PartialErrors = partial
	res.Layout = report
	res.NoPoE = noPoE
	return res, nil
}

func anyPowering(poe map[string]PoEInterface) bool {
	for _, p := range poe {
		if p.powering() {
			return true
		}
	}
	return false
}

// FetchInterfaces reads every interface in one GET (depth=2), keyed by its
// decoded name. A malformed interface is skipped, not fatal.
func (s *Session) FetchInterfaces(ctx context.Context) (map[string]Interface, error) {
	body, err := s.Get(ctx, "system/interfaces?depth=2")
	if err != nil {
		return nil, err
	}
	var coll map[string]json.RawMessage
	if err := json.Unmarshal(body, &coll); err != nil {
		return nil, fmt.Errorf("aoscx: interfaces: not a JSON object")
	}
	out := map[string]Interface{}
	for name, v := range coll {
		if len(v) > 0 && v[0] == '"' {
			return nil, ErrDepthNotHonoured
		}
		var in Interface
		if err := json.Unmarshal(v, &in); err != nil {
			continue
		}
		if dec, err := url.PathUnescape(name); err == nil {
			name = dec
		}
		out[name] = in
	}
	return out, nil
}
