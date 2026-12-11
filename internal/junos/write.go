package junos

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

// The write path (docs/38). Built from Juniper's documentation; never run on a
// device.
//
// One change is one confirmed commit: the candidate configuration is locked,
// the statements of this change are loaded, the device commits them with a
// rollback deadline, the change is read back through a second session (which
// also shows that the device can still be reached), and only then is the
// commit confirmed. A change that does not read back is rolled back at once;
// if the device can no longer be reached it rolls back by itself.
//
// The transport can send only the statement shapes of checkLine, and only for
// the ports and VLANs of its WriteScope. Policy (which ports and values, dry
// run, audit, the guard's own read-back and revert) is internal/writeguard's.

// WriteScope is what the write transport may touch at all, whatever asks.
type WriteScope struct {
	// Ports are the only ports whose configuration may be changed.
	Ports map[string]bool
	// VLANMin..VLANMax are the only VLAN ids that may be created or deleted.
	VLANMin, VLANMax int
	// ConfirmMinutes is the rollback deadline of a confirmed commit (2 when zero).
	ConfirmMinutes int

	mu        sync.Mutex
	forbidden map[string]bool
}

// Forbid adds ports that are never written (members of an aggregate).
func (w *WriteScope) Forbid(ports map[string]bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.forbidden == nil {
		w.forbidden = map[string]bool{}
	}
	for p := range ports {
		w.forbidden[p] = true
	}
}

func (w *WriteScope) portOK(p string) bool {
	if w == nil || !IsPort(p) || !w.Ports[p] {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return !w.forbidden[p]
}

func (w *WriteScope) vlanOK(id int) bool {
	return w != nil && id >= w.VLANMin && id <= w.VLANMax && id > 1 && id <= 4094
}

func (w *WriteScope) minutes() int {
	if w.ConfirmMinutes > 0 {
		return w.ConfirmMinutes
	}
	return 2
}

// vlanKey is the name under [edit vlans] of a VLAN this connector creates. The
// name the guard asks for is kept in the VLAN's description: Junos identifies
// a VLAN by its name, and two VLANs may be asked for with the same one.
func vlanKey(id int) string { return connector.VLANPrefix + strconv.Itoa(id) }

const (
	portPat = `((?:ge|mge|xe|et)-\d{1,3}/\d{1,3}/\d{1,3})`
	// textPat: printable ASCII without the double quote and the backslash, so
	// that a quoted text cannot end early or carry an escape.
	textPat = `[\x20\x21\x23-\x5b\x5d-\x7e]`
	// tokenPat is a VLAN as "vlan members" names it: an id or a VLAN's name.
	tokenPat = `([A-Za-z0-9][A-Za-z0-9_.-]{0,63})`
	esPat    = ` unit 0 family ethernet-switching`
)

// The allowlist: every statement shape the transport may load. There is no
// shape for an aggregate (ae) or any interface that is not a front-panel
// port, for system, routing, protocols, firewall, chassis or groups, no
// "deactivate", no range and no wildcard.
var (
	stPort = []*regexp.Regexp{
		regexp.MustCompile(`^set interfaces ` + portPat + ` description "` + textPat + `{1,80}"$`),
		regexp.MustCompile(`^delete interfaces ` + portPat + ` description$`),
		regexp.MustCompile(`^(?:set|delete) interfaces ` + portPat + ` disable$`),
		regexp.MustCompile(`^set poe interface ` + portPat + `(?: disable)?$`),
		regexp.MustCompile(`^delete poe interface ` + portPat + ` disable$`),
		regexp.MustCompile(`^set interfaces ` + portPat + esPat + ` interface-mode (?:access|trunk)$`),
		regexp.MustCompile(`^delete interfaces ` + portPat + esPat + ` interface-mode$`),
		regexp.MustCompile(`^(?:set|delete) interfaces ` + portPat + esPat + ` vlan members ` + tokenPat + `$`),
		regexp.MustCompile(`^delete interfaces ` + portPat + esPat + `$`),
		regexp.MustCompile(`^delete interfaces ` + portPat + ` unit 0$`),
		regexp.MustCompile(`^set interfaces ` + portPat + ` native-vlan-id \d{1,4}$`),
		regexp.MustCompile(`^delete interfaces ` + portPat + ` native-vlan-id$`),
	}
	stVLANSet  = regexp.MustCompile(`^set vlans ` + regexp.QuoteMeta(connector.VLANPrefix) + `(\d{1,4}) vlan-id (\d{1,4})$`)
	stVLANDesc = regexp.MustCompile(`^set vlans ` + regexp.QuoteMeta(connector.VLANPrefix) + `(\d{1,4}) description "` + textPat + `{1,64}"$`)
	stVLANDel  = regexp.MustCompile(`^delete vlans ` + regexp.QuoteMeta(connector.VLANPrefix) + `(\d{1,4})$`)
)

// notChanged is an error that says nothing was changed. It matches
// safety.ErrMutationBlocked, which is how the guard learns that there is
// nothing to revert, without carrying that sentinel's wording ("mutating
// request blocked (v1 is read-only)"), which is wrong for a refusal that came
// from the device.
type notChanged struct{ msg string }

func (e *notChanged) Error() string        { return "junos: nothing was changed: " + e.msg }
func (e *notChanged) Is(target error) bool { return target == safety.ErrMutationBlocked }

func blocked(format string, a ...any) error {
	return &notChanged{msg: fmt.Sprintf(format, a...)}
}

// refusedForPermission reports whether the device's refusal is about what the
// login may do.
func refusedForPermission(err error) (string, bool) {
	var re *RPCError
	if errors.As(err, &re) && strings.Contains(strings.ToLower(re.Message), "permission") {
		return re.Message, true
	}
	return "", false
}

// checkLine is the allowlist and the scope together: a statement must have one
// of the shapes above and name a port, or a VLAN, the scope admits.
func (w *WriteScope) checkLine(line string) error {
	for _, re := range stPort {
		if m := re.FindStringSubmatch(line); m != nil {
			if !w.portOK(m[1]) {
				return blocked("port %s is not in this connector's write scope", m[1])
			}
			return nil
		}
	}
	for _, re := range []*regexp.Regexp{stVLANSet, stVLANDesc, stVLANDel} {
		if m := re.FindStringSubmatch(line); m != nil {
			id, _ := strconv.Atoi(m[1])
			if re == stVLANSet && m[1] != m[2] {
				return blocked("%q names a VLAN whose id is not its name's", line)
			}
			if !w.vlanOK(id) {
				return blocked("VLAN %d is not in this connector's write scope", id)
			}
			return nil
		}
	}
	return blocked("%q is not an allowed configuration statement", line)
}

// Config filters: what a configuration read asks for. Built only from fixed
// text and names that passed IsPort.
const (
	filterInterfaces = "<interfaces/>"
	filterVLANs      = "<vlans/>"
	filterPoE        = "<poe/>"
)

func filterInterface(port string) string {
	return "<interfaces><interface><name>" + escape(port) + "</name></interface></interfaces>"
}

func configRequest(filter string) string {
	return `<get-configuration database="committed"><configuration>` + filter + `</configuration></get-configuration>`
}

// configReader reads part of the committed configuration.
type configReader func(ctx context.Context, filter string) (*node, error)

// Config reads part of the committed configuration on the kept session. It
// changes nothing; it needs a login that may view the configuration, which
// the reader's read-only class may not, so only the writers use it.
func (c *Client) Config(ctx context.Context, filter string) (*node, error) {
	reply, err := c.do(ctx, configRequest(filter))
	if err != nil {
		return nil, err
	}
	return reply.first("configuration"), nil
}

var commentText = regexp.MustCompile(`[^A-Za-z0-9 ._:/-]`)

// compare is the difference between the candidate and the active
// configuration as text; "" when they are equal.
func (s *session) compare(ctx context.Context) (string, error) {
	reply, err := s.rpc(ctx, `<get-configuration compare="rollback" rollback="0" format="text"/>`)
	if err != nil {
		return "", err
	}
	return compareOf(reply)
}

// compareOf reads the comparison reply: a <configuration-information> whose
// <configuration-output> holds the difference as text, or only a line break
// when there is none (the form a vJunos-switch 24.4R2 gave, lab 2026-12-11).
// Any other reply is not taken for "no difference".
func compareOf(reply *node) (string, error) {
	out := reply.at("configuration-information", "configuration-output")
	if out == nil {
		return "", errors.New("junos: the device's answer to the configuration comparison is not understood")
	}
	return strings.TrimSpace(out.Text), nil
}

// Configure applies one change: the statements, in one confirmed commit,
// read back by verify through a second session before it is confirmed.
//
// An error wrapping safety.ErrMutationBlocked means nothing was changed. Any
// other error says what became of the change: rolled back, or left to the
// device's own rollback.
func (c *Client) Configure(ctx context.Context, sc *WriteScope, comment string, lines []string, verify func(context.Context, configReader) error) error {
	if sc == nil {
		return blocked("no write scope")
	}
	if len(lines) == 0 {
		return blocked("nothing to send")
	}
	if verify == nil {
		return blocked("a change without a read-back is not sent")
	}
	for _, l := range lines {
		if err := sc.checkLine(l); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return blocked("%v", err)
	}
	s, err := c.dial(ctx)
	if err != nil {
		if errors.Is(err, connector.ErrAuth) {
			return err
		}
		return blocked("%v", err)
	}
	// what follows a commit must not be cut short by the caller's context: a
	// pending confirmed commit is either confirmed or rolled back
	after, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*c.o.Timeout)
	defer cancel()
	defer s.end(after)
	if _, err := s.rpc(ctx, "<lock-configuration/>"); err != nil {
		if msg, ok := refusedForPermission(err); ok {
			return fmt.Errorf("junos: this login may not change the configuration: %w (the device says: %s)", connector.ErrNoWriteAccess, msg)
		}
		return blocked("the configuration could not be locked: %v", err)
	}
	unlock := func() { _, _ = s.rpc(after, "<unlock-configuration/>") }
	// The candidate must equal the active configuration, or this commit would
	// also commit somebody else's unfinished change.
	diff, err := s.compare(ctx)
	if err != nil {
		unlock()
		return blocked("%v", err)
	}
	if diff != "" {
		unlock()
		return blocked("the candidate configuration already holds uncommitted changes that are not this connector's; nothing was loaded")
	}
	if _, err := s.rpc(ctx, `<load-configuration action="set" format="text"><configuration-set>`+escape(strings.Join(lines, "\n"))+`</configuration-set></load-configuration>`); err != nil {
		unlock() // unlocking discards what was loaded
		// e.g. "permission denied for vlans": the login's class lacks the
		// permission for that part of the configuration (on a vJunos-switch
		// 24.4R2, [edit vlans] needs routing-control)
		if msg, ok := refusedForPermission(err); ok {
			return fmt.Errorf("junos: this login may not change that part of the configuration: %w (the device says: %s)", connector.ErrNoWriteAccess, msg)
		}
		return blocked("the device refused the statements: %v", err)
	}
	if diff, err = s.compare(ctx); err != nil {
		unlock()
		return blocked("%v", err)
	}
	if diff == "" {
		unlock()
		return nil // the configuration already says this
	}
	minutes := sc.minutes()
	log := "controller-sidecar: " + commentText.ReplaceAllString(comment, "")
	if _, err := s.rpc(ctx, fmt.Sprintf(`<commit-configuration><confirmed/><confirm-timeout>%d</confirm-timeout><log>%s</log></commit-configuration>`, minutes, escape(log))); err != nil {
		var re *RPCError
		if errors.As(err, &re) {
			unlock()
			return blocked("the device refused the commit: %v", err)
		}
		return fmt.Errorf("junos: the commit's outcome is unknown (%v); if it was applied, the device rolls it back by itself within %d minute(s)", err, minutes)
	}
	// The change is active, for now. Read it back through a second session.
	verr := func() error {
		s2, err := c.dial(after)
		if err != nil {
			return fmt.Errorf("the device could not be reached again after the commit: %w", err)
		}
		defer s2.end(after)
		return verify(after, func(ctx context.Context, filter string) (*node, error) {
			reply, err := s2.rpc(ctx, configRequest(filter))
			if err != nil {
				return nil, err
			}
			return reply.first("configuration"), nil
		})
	}()
	if verr == nil {
		if _, err := s.rpc(after, "<commit-configuration><log>"+escape(log+" (confirmed)")+"</log></commit-configuration>"); err != nil {
			return fmt.Errorf("junos: the change was applied but could not be confirmed (%v): the device rolls it back by itself within %d minute(s)", err, minutes)
		}
		unlock()
		return nil
	}
	if _, err := s.rpc(after, `<load-configuration rollback="1"/>`); err == nil {
		if _, err = s.rpc(after, "<commit-configuration><log>"+escape(log+" (rolled back: no read-back)")+"</log></commit-configuration>"); err == nil {
			unlock()
			return fmt.Errorf("junos: the change did not read back and was rolled back: %w", verr)
		}
	}
	return fmt.Errorf("junos: the change did not read back (%w) and could not be rolled back from here: the device rolls it back by itself within %d minute(s)", verr, minutes)
}

// ifaceCfg is one port's stored configuration, as far as this connector reads it.
type ifaceCfg struct {
	Present     bool     `json:"present"`     // the interface has a stanza at all
	Description string   `json:"description"` // "" = none
	Disable     bool     `json:"disable"`
	Unit        bool     `json:"unit"`    // unit 0 exists
	Family      bool     `json:"family"`  // family ethernet-switching exists under it
	Mode        string   `json:"mode"`    // interface-mode: "access", "trunk" or "" (not set)
	Members     []string `json:"members"` // "vlan members", as written (ids or names)
	Native      int      `json:"native"`  // native-vlan-id, 0 = none
	// Bundle is the aggregate this port is a member of ("" = none).
	Bundle string `json:"-"`
	// OldStyle: the port is configured in the older software style
	// ("port-mode"), which this connector does not write.
	OldStyle bool `json:"-"`
}

func ifaceOf(n *node) ifaceCfg {
	c := ifaceCfg{Present: n != nil, Description: n.text("description"), Disable: n.has("disable")}
	c.Native, _ = strconv.Atoi(n.text("native-vlan-id"))
	for _, opt := range []string{"ether-options", "gigether-options"} {
		if b := n.text(opt, "ieee-802.3ad", "bundle"); b != "" {
			c.Bundle = b
		}
	}
	for _, u := range n.kids("unit") {
		if u.text("name") != "0" {
			continue
		}
		c.Unit = true
		es := u.at("family", "ethernet-switching")
		if es == nil {
			continue
		}
		c.Family = true
		c.Mode = es.text("interface-mode")
		c.OldStyle = es.has("port-mode")
		for _, m := range es.at("vlan").kids("members") {
			c.Members = append(c.Members, m.Text)
		}
	}
	return c
}

// readIface reads one port's configuration.
func readIface(ctx context.Context, get configReader, port string) (ifaceCfg, error) {
	if !IsPort(port) {
		return ifaceCfg{}, fmt.Errorf("junos: %q is not a front-panel port", port)
	}
	cfg, err := get(ctx, filterInterface(port))
	if err != nil {
		return ifaceCfg{}, err
	}
	for _, n := range cfg.at("interfaces").kids("interface") {
		if n.text("name") == port {
			return ifaceOf(n), nil
		}
	}
	return ifaceCfg{}, nil
}

// vlanTable is the configured VLANs.
type vlanTable struct {
	ids   map[string]int    // name -> id
	names map[int]string    // id -> name
	desc  map[string]string // name -> description
}

func readVLANs(ctx context.Context, get configReader) (vlanTable, error) {
	cfg, err := get(ctx, filterVLANs)
	if err != nil {
		return vlanTable{}, err
	}
	t := vlanTable{ids: map[string]int{}, names: map[int]string{}, desc: map[string]string{}}
	for _, v := range cfg.at("vlans").kids("vlan") {
		id, err := strconv.Atoi(v.text("vlan-id"))
		if err != nil {
			continue // a VLAN with an id list or range: not one this connector names
		}
		name := v.text("name")
		t.ids[name], t.names[id], t.desc[name] = id, name, v.text("description")
	}
	return t, nil
}

// resolve turns one "vlan members" token into a VLAN id; ok=false for a form
// this connector does not model (a range, "all", an undefined name).
func (t vlanTable) resolve(token string) (int, bool) {
	if id, err := strconv.Atoi(token); err == nil {
		return id, id >= 1 && id <= 4094
	}
	id, ok := t.ids[token]
	return id, ok
}

var vlanRange = regexp.MustCompile(`^(\d{1,4})-(\d{1,4})$`)

// covers reports whether a token includes a VLAN id, for any form: an id, a
// name, a range or "all".
func (t vlanTable) covers(token string, id int) bool {
	if token == "all" {
		return true
	}
	if m := vlanRange.FindStringSubmatch(token); m != nil {
		lo, _ := strconv.Atoi(m[1])
		hi, _ := strconv.Atoi(m[2])
		return id >= lo && id <= hi
	}
	got, ok := t.resolve(token)
	return ok && got == id
}

// Writer is the Junos write transport: connector.PortWriter and
// connector.VLANWriter.
type Writer struct {
	C     *Client
	Scope *WriteScope
	// PoE says the switch has PoE; without it the PoE setting is unsupported.
	PoE bool
}

var (
	_ connector.PortWriter = (*Writer)(nil)
	_ connector.VLANWriter = (*Writer)(nil)
)

func (w *Writer) Vendor() string { return VendorName }

// writable refuses a port outside the scope, and a member of an aggregate,
// before anything is sent that could change it.
func (w *Writer) writable(ctx context.Context, port string) (ifaceCfg, error) {
	if !w.Scope.portOK(port) {
		return ifaceCfg{}, blocked("port %s is not in this connector's write scope", port)
	}
	cur, err := readIface(ctx, w.C.Config, port)
	if err != nil {
		return ifaceCfg{}, blocked("port %s could not be read before the write: %v", port, err)
	}
	if cur.Bundle != "" {
		return ifaceCfg{}, blocked("port %s is a member of %s", port, cur.Bundle)
	}
	return cur, nil
}

// AggregateMembers lists the ports that are members of an aggregate.
func (w *Writer) AggregateMembers(ctx context.Context) (map[string]bool, error) {
	cfg, err := w.C.Config(ctx, filterInterfaces)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, n := range cfg.at("interfaces").kids("interface") {
		if ifaceOf(n).Bundle != "" {
			out[n.text("name")] = true
		}
	}
	return out, nil
}

// poeSetting is "on" or "off" for one port from the [edit poe] stanza: the
// port's own entry, else the "all" entry, else off.
func poeSetting(cfg *node, port string) (value string, own bool) {
	var all *node
	for _, n := range cfg.at("poe").kids("interface") {
		switch n.text("name") {
		case port:
			if n.has("disable") {
				return "off", true
			}
			return "on", true
		case "all":
			all = n
		}
	}
	if all != nil && !all.has("disable") {
		return "on", false
	}
	return "off", false
}

func (w *Writer) readSetting(ctx context.Context, get configReader, port string, s connector.PortSetting) (string, error) {
	switch s {
	case connector.SettingDescription, connector.SettingAdmin:
		c, err := readIface(ctx, get, port)
		if err != nil {
			return "", err
		}
		if s == connector.SettingDescription {
			return c.Description, nil
		}
		if c.Disable {
			return "down", nil
		}
		return "up", nil
	case connector.SettingPoE:
		if !w.PoE {
			return "", fmt.Errorf("junos: this switch reports no PoE: %w", connector.ErrUnsupported)
		}
		if !IsPort(port) {
			return "", fmt.Errorf("junos: %q is not a front-panel port", port)
		}
		cfg, err := get(ctx, filterPoE)
		if err != nil {
			return "", err
		}
		v, _ := poeSetting(cfg, port)
		return v, nil
	}
	return "", fmt.Errorf("junos: port setting %q: %w", s, connector.ErrUnsupported)
}

// ReadPortSetting reads one setting from the committed configuration.
func (w *Writer) ReadPortSetting(ctx context.Context, port string, s connector.PortSetting) (string, error) {
	return w.readSetting(ctx, w.C.Config, port, s)
}

var descriptionText = regexp.MustCompile(`^` + textPat + `{1,80}$`)

// WritePortSetting sends one change as one confirmed commit.
func (w *Writer) WritePortSetting(ctx context.Context, port string, s connector.PortSetting, value string) error {
	if s != connector.SettingDescription && s != connector.SettingAdmin && s != connector.SettingPoE {
		return fmt.Errorf("junos: port setting %q: %w", s, connector.ErrUnsupported)
	}
	if s == connector.SettingPoE && !w.PoE {
		return fmt.Errorf("junos: this switch reports no PoE: %w", connector.ErrUnsupported)
	}
	cur, err := w.writable(ctx, port)
	if err != nil {
		return err
	}
	var lines []string
	switch s {
	case connector.SettingDescription:
		// a description that could not be written back exactly is not replaced
		if cur.Description != "" && !descriptionText.MatchString(cur.Description) {
			return blocked("port %s has a description this connector could not put back exactly; it is not replaced", port)
		}
		switch {
		case value == cur.Description:
			return nil
		case value == "":
			lines = []string{"delete interfaces " + port + " description"}
		case !descriptionText.MatchString(value):
			return blocked("a description must be 1 to 80 printable ASCII characters without a double quote or a backslash")
		default:
			lines = []string{`set interfaces ` + port + ` description "` + value + `"`}
		}
	case connector.SettingAdmin:
		switch {
		case value != "up" && value != "down":
			return blocked("admin state %q is neither up nor down", value)
		case (value == "down") == cur.Disable:
			return nil
		case value == "down":
			lines = []string{"set interfaces " + port + " disable"}
		default:
			lines = []string{"delete interfaces " + port + " disable"}
		}
	case connector.SettingPoE:
		cfg, err := w.C.Config(ctx, filterPoE)
		if err != nil {
			return blocked("the PoE configuration could not be read before the write: %v", err)
		}
		now, own := poeSetting(cfg, port)
		switch {
		case value != "on" && value != "off":
			return blocked("PoE %q is neither on nor off", value)
		case value == now:
			return nil
		case value == "off":
			lines = []string{"set poe interface " + port + " disable"}
		case own:
			lines = []string{"delete poe interface " + port + " disable"}
		default:
			lines = []string{"set poe interface " + port}
		}
	}
	return w.C.Configure(ctx, w.Scope, fmt.Sprintf("port %s %s", port, s), lines, func(ctx context.Context, get configReader) error {
		got, err := w.readSetting(ctx, get, port, s)
		if err != nil {
			return err
		}
		if got != value {
			return fmt.Errorf("%w: %s of port %s reads %q after the commit", connector.ErrReadBackMismatch, s, port, got)
		}
		return nil
	})
}
