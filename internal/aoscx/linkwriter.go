package aoscx

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// Link speed / duplex / autonegotiation (lab evidence 2a4fcc6, probe 5): the
// AOS-CX interface takes user_config {autoneg: on|off|default, speeds:
// "100"|"1000"|"100,1000", duplex: full|half}; top-level autonegotiation and
// duplex are non-configurable. The one clean way back is PATCH user_config
// null (switch defaults) followed by PATCH of the saved user_config.

var (
	speedTok  = regexp.MustCompile(`\d+`)
	forcedTok = regexp.MustCompile(`(\d+)-(full|half)`)
)

// LinkWriter is the AOS-CX transport for connector.LinkWriter.
type LinkWriter struct{ S *Session }

func NewLinkWriter(s *Session) *LinkWriter { return &LinkWriter{S: s} }

var _ connector.LinkWriter = (*LinkWriter)(nil)

func (*LinkWriter) Vendor() string { return "aoscx" }

func (l *LinkWriter) ReadLink(ctx context.Context, port string) (connector.LinkState, error) {
	var f connector.LinkState
	b, err := l.S.Get(ctx, ifacePath(port))
	if err != nil {
		return f, err
	}
	var v struct {
		UserConfig json.RawMessage `json:"user_config"`
		LinkState  string          `json:"link_state"`
		LinkSpeed  json.RawMessage `json:"link_speed"`
		HW         *struct {
			Speeds       json.RawMessage `json:"speeds"`
			ForcedSpeeds json.RawMessage `json:"forced_speeds"`
		} `json:"hw_intf_info"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return f, errors.New("writeguard: unreadable interface reply")
	}
	f.Saved = v.UserConfig
	if len(f.Saved) == 0 {
		f.Saved = json.RawMessage("null")
	}
	f.Up = v.LinkState == "up"
	var bps int64
	if json.Unmarshal(v.LinkSpeed, &bps) == nil {
		f.Mbps = bps / 1_000_000
	}
	f.Speeds, f.Forced = map[string]bool{}, map[string]bool{}
	if v.HW != nil {
		for _, t := range speedTok.FindAllString(string(v.HW.Speeds), -1) {
			f.Speeds[t] = true
		}
		for _, m := range forcedTok.FindAllStringSubmatch(string(v.HW.ForcedSpeeds), -1) {
			f.Forced[m[1]+"-"+m[2]] = true
		}
	}
	return f, nil
}

func (l *LinkWriter) WriteLink(ctx context.Context, port string, s connector.LinkSetting) error {
	uc := map[string]any{"autoneg": s.Autoneg, "speeds": s.Speeds}
	if s.Duplex != "" {
		uc["duplex"] = s.Duplex
	}
	body, _ := json.Marshal(map[string]any{"user_config": uc})
	return l.S.Patch(ctx, ifacePath(port), body)
}

func (*LinkWriter) LinkMatches(st connector.LinkState, s connector.LinkSetting) bool {
	var m struct {
		Autoneg string `json:"autoneg"`
		Speeds  string `json:"speeds"`
		Duplex  string `json:"duplex"`
	}
	if json.Unmarshal(st.Saved, &m) != nil || m.Autoneg != s.Autoneg || m.Speeds != s.Speeds {
		return false
	}
	return s.Duplex == "" || m.Duplex == s.Duplex
}

func (l *LinkWriter) RestoreLink(ctx context.Context, port string, saved json.RawMessage) error {
	path := ifacePath(port)
	if err := l.S.Patch(ctx, path, []byte(`{"user_config":null}`)); err != nil {
		return err
	}
	if string(saved) != "null" && len(saved) > 0 {
		b, _ := json.Marshal(map[string]json.RawMessage{"user_config": saved})
		if err := l.S.Patch(ctx, path, b); err != nil {
			return err
		}
	}
	return nil
}

func jsonRawEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return string(a) == string(b)
	}
	xb, _ := json.Marshal(x)
	yb, _ := json.Marshal(y)
	return string(xb) == string(yb)
}

// LinkEquivalent compares two user_config values; a missing/null config equals
// an empty one (the firmware may materialise defaults after the reset).
func (*LinkWriter) LinkEquivalent(a, b json.RawMessage) bool {
	norm := func(r json.RawMessage) map[string]json.RawMessage {
		var m map[string]json.RawMessage
		if json.Unmarshal(r, &m) != nil || m == nil {
			return map[string]json.RawMessage{}
		}
		return m
	}
	x, y := norm(a), norm(b)
	for _, k := range []string{"autoneg", "speeds", "duplex", "admin"} { // the keys this tool may have touched
		if !jsonRawEqual(x[k], y[k]) && !(len(x[k]) == 0 && string(y[k]) == "null") && !(len(y[k]) == 0 && string(x[k]) == "null") {
			return false
		}
	}
	return true
}
