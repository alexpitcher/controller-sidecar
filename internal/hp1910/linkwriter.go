package hp1910

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

// LinkWriter is the HP 1910 implementation of connector.LinkWriter: the
// port's speed and duplex lines. The stored setting is read from the port's
// configuration on the command line; whether the link is up, over SNMP.
// Never run on a real switch.
//
// Forced modes offered: 10 and 100 Mb/s, full or half duplex. 1000 Mb/s is
// never forced: the guard then asks for autonegotiation advertising only that
// speed ("speed auto 1000").
type LinkWriter struct {
	R   *Reader
	CLI *CLI
}

var _ connector.LinkWriter = (*LinkWriter)(nil)

func (*LinkWriter) Vendor() string { return "hp1910" }

type savedLink struct {
	Speed  string `json:"speed"`
	Duplex string `json:"duplex"`
}

func (w *LinkWriter) ReadLink(ctx context.Context, port string) (connector.LinkState, error) {
	cfg, ref, err := writableConfig(ctx, w.R, w.CLI, port)
	if err != nil {
		return connector.LinkState{}, err
	}
	saved, _ := json.Marshal(savedLink{cfg.Speed, cfg.Duplex})
	st := connector.LinkState{Saved: saved, Speeds: map[string]bool{}, Forced: map[string]bool{}}
	for _, s := range ref.spec.SpeedsMbps {
		k := strconv.FormatInt(s, 10)
		st.Speeds[k] = true
		if s == 10 || s == 100 {
			st.Forced[k+"-full"], st.Forced[k+"-half"] = true, true
		}
	}
	pw := &PortWriter{R: w.R}
	if v, err := pw.get(ctx, oidIfOperStatus, ref.ifIndex); err == nil {
		if n, _ := v.Number(); n == 1 {
			st.Up = true
			if hs, err := pw.get(ctx, oidIfHighSpeed, ref.ifIndex); err == nil {
				st.Mbps, _ = hs.Number()
			}
		}
	}
	return st, nil
}

func linkLines(s connector.LinkSetting) ([]string, error) {
	if s.Speeds != "10" && s.Speeds != "100" && s.Speeds != "1000" {
		return nil, fmt.Errorf("speed %q is not one speed of 10, 100 or 1000", s.Speeds)
	}
	switch s.Autoneg {
	case "off":
		if s.Speeds == "1000" || (s.Duplex != "full" && s.Duplex != "half") {
			return nil, fmt.Errorf("a forced %s Mb/s with duplex %q is not supported", s.Speeds, s.Duplex)
		}
		return []string{"speed " + s.Speeds, "duplex " + s.Duplex}, nil
	case "on":
		if s.Duplex != "" {
			return nil, fmt.Errorf("a duplex cannot be set with autonegotiation")
		}
		return []string{"speed auto " + s.Speeds, "undo duplex"}, nil
	}
	return nil, fmt.Errorf("autonegotiation %q is neither on nor off", s.Autoneg)
}

func (w *LinkWriter) WriteLink(ctx context.Context, port string, s connector.LinkSetting) error {
	lines, err := linkLines(s)
	if err != nil {
		return fmt.Errorf("%w: hp1910: %v", safety.ErrMutationBlocked, err)
	}
	if _, _, err := writableConfig(ctx, w.R, w.CLI, port); err != nil {
		return err
	}
	return w.CLI.Configure(ctx, port, lines...)
}

func (*LinkWriter) LinkMatches(st connector.LinkState, s connector.LinkSetting) bool {
	var got savedLink
	if json.Unmarshal(st.Saved, &got) != nil {
		return false
	}
	if s.Autoneg == "off" {
		return got.Speed == s.Speeds && (s.Duplex == "" || got.Duplex == s.Duplex)
	}
	return s.Autoneg == "on" && got.Speed == "auto "+s.Speeds && got.Duplex == ""
}

func (w *LinkWriter) RestoreLink(ctx context.Context, port string, saved json.RawMessage) error {
	var want savedLink
	if string(saved) != "null" {
		if err := json.Unmarshal(saved, &want); err != nil {
			return fmt.Errorf("hp1910: the saved link configuration is not understood")
		}
	}
	if _, _, err := writableConfig(ctx, w.R, w.CLI, port); err != nil {
		return err
	}
	lines := []string{"undo speed", "undo duplex"}
	if want.Speed != "" {
		lines[0] = "speed " + want.Speed
	}
	if want.Duplex != "" {
		lines[1] = "duplex " + want.Duplex
	}
	return w.CLI.Configure(ctx, port, lines...)
}

func (*LinkWriter) LinkEquivalent(a, b json.RawMessage) bool {
	var x, y savedLink
	for _, p := range []struct {
		raw json.RawMessage
		to  *savedLink
	}{{a, &x}, {b, &y}} {
		if len(p.raw) == 0 || string(p.raw) == "null" {
			continue
		}
		if json.Unmarshal(p.raw, p.to) != nil {
			return false
		}
	}
	return x == y
}
