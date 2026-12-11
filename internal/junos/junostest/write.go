package junostest

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The configuration requests: lock, load, compare, commit (plain, confirmed,
// check), rollback, unlock, and reading the configuration as XML. Written from
// Juniper's NETCONF guide (docs/SOURCES.md 68); the XML form of the
// configuration is from general knowledge of Junos and was not checked
// against a device.

type writeState struct {
	lockedBy *conn
	cand     Config
	// prev is the configuration before the last commit ("rollback 1").
	prev         Config
	hasPrev      bool
	pending      bool // a confirmed commit awaits its confirmation
	loaded       []string
	commits      []string
	refuseLogins bool
}

// Knobs for the write path, set through Fake.Set on State.
type WriteKnobs struct {
	// Dirty makes the candidate differ from the active configuration before
	// anything is loaded (somebody else's uncommitted change).
	Dirty bool
	// Ignore: a loaded statement containing this text is accepted and not applied.
	Ignore string
	// LoseManagement refuses every new login after a confirmed commit.
	LoseManagement bool
	// RefuseCommit makes every commit fail with this message.
	RefuseCommit string
	// NoVLANPermission refuses a load that touches [edit vlans], as a class
	// without routing-control is refused on a vJunos-switch 24.4R2.
	NoVLANPermission bool
}

// Loaded are the statements loaded so far, in order.
func (f *Fake) Loaded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.w.loaded...)
}

// Commits are the commits received: "confirmed", "commit" or "check".
func (f *Fake) Commits() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.w.commits...)
}

// Pending reports whether a confirmed commit awaits its confirmation.
func (f *Fake) Pending() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.w.pending
}

// ExpireConfirm is the rollback deadline passing: an unconfirmed commit is undone.
func (f *Fake) ExpireConfirm() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.w.pending {
		f.st.Cfg, f.w.pending = f.w.prev.clone(), false
	}
	f.w.refuseLogins = false
}

func (f *Fake) sessionEnded(c *conn) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.w.lockedBy == c {
		f.w.lockedBy = nil
	}
}

func warning(msg string) string {
	return "<rpc-error>\n<error-severity>warning</error-severity>\n<error-message>\n" + esc(msg) + "\n</error-message>\n</rpc-error>\n"
}

// write answers the configuration requests. The caller holds f.mu.
func (f *Fake) write(c *conn, name string, req el) (string, bool) {
	w := &f.w
	switch name {
	case "lock-configuration", "unlock-configuration", "load-configuration", "commit-configuration", "get-configuration":
	default:
		return "", false
	}
	if c.user != WriteUser {
		return rpcError("permission denied"), true
	}
	mine := w.lockedBy == c
	switch name {
	case "lock-configuration":
		if w.lockedBy != nil {
			return rpcError("configuration database locked by: " + WriteUser), true
		}
		w.lockedBy, w.cand = c, f.st.Cfg.clone()
		return "", true // a granted lock is an empty reply, as the vJunos-switch 24.4R2 gave it
	case "unlock-configuration":
		if !mine {
			return rpcError("configuration database is not locked by this session"), true
		}
		w.lockedBy = nil
		return "<ok/>", true
	case "get-configuration":
		if req.attr("compare") == "rollback" {
			cur := f.st.Cfg
			if mine {
				cur = w.cand
			}
			diff := diffLines(f.st.Cfg.setLines(), cur.setLines())
			if f.st.Write.Dirty {
				diff = append(diff, "+   host-name somebody-else;")
			}
			body := ""
			if len(diff) > 0 {
				body = "[edit]\n" + strings.Join(diff, "\n") + "\n"
			}
			return "<configuration-information>\n<configuration-output>\n" + esc(body) + "</configuration-output>\n</configuration-information>", true
		}
		cfgEl, _ := req.kid("configuration")
		return f.st.Cfg.xml(cfgEl), true
	case "load-configuration":
		if !mine {
			return rpcError("configuration database is not locked by this session"), true
		}
		if req.attr("rollback") == "1" {
			if !w.hasPrev {
				return rpcError("rollback 1 does not exist"), true
			}
			w.cand = w.prev.clone()
			return "<load-configuration-results>\n<ok/>\n</load-configuration-results>", true
		}
		set, ok := req.kid("configuration-set")
		if req.attr("action") != "set" || req.attr("format") != "text" || !ok {
			return rpcError("syntax error"), true
		}
		out := "<load-configuration-results>\n"
		for _, line := range strings.Split(set.Text, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if f.st.Write.NoVLANPermission && (strings.HasPrefix(line, "set vlans ") || strings.HasPrefix(line, "delete vlans ")) {
				w.cand = f.st.Cfg.clone()
				return rpcError("permission denied for vlans"), true
			}
			w.loaded = append(w.loaded, line)
			if ig := f.st.Write.Ignore; ig != "" && strings.Contains(line, ig) {
				continue
			}
			found, err := w.cand.apply(line)
			if err != nil {
				w.cand = f.st.Cfg.clone()
				return rpcError(err.Error()), true
			}
			if !found {
				out += warning("statement not found")
			}
		}
		return out + "<ok/>\n</load-configuration-results>", true
	case "commit-configuration":
		if msg := f.st.Write.RefuseCommit; msg != "" {
			return rpcError(msg), true
		}
		cand := f.st.Cfg
		if mine {
			cand = w.cand
		}
		if err := cand.validate(); err != nil {
			return rpcError(err.Error()), true
		}
		_, check := req.kid("check")
		_, confirmed := req.kid("confirmed")
		switch {
		case check:
			w.commits = append(w.commits, "check")
		case confirmed:
			if t, ok := req.kid("confirm-timeout"); !ok || strings.TrimSpace(t.Text) == "" {
				return rpcError("this fake wants an explicit confirm-timeout"), true
			}
			w.commits = append(w.commits, "confirmed")
			w.prev, w.hasPrev = f.st.Cfg.clone(), true
			f.st.Cfg, w.pending = cand.clone(), true
			if f.st.Write.LoseManagement {
				w.refuseLogins = true
			}
		default:
			w.commits = append(w.commits, "commit")
			if !(w.pending && sameLines(cand.setLines(), f.st.Cfg.setLines())) {
				w.prev, w.hasPrev = f.st.Cfg.clone(), true
			}
			f.st.Cfg, w.pending = cand.clone(), false
		}
		return "<ok/>", true
	}
	return "", false
}

func sameLines(a, b []string) bool { return strings.Join(a, "\n") == strings.Join(b, "\n") }

func diffLines(active, cand []string) []string {
	in := func(list []string, v string) bool {
		for _, x := range list {
			if x == v {
				return true
			}
		}
		return false
	}
	var out []string
	for _, l := range active {
		if !in(cand, l) {
			out = append(out, "-   "+l)
		}
	}
	for _, l := range cand {
		if !in(active, l) {
			out = append(out, "+   "+l)
		}
	}
	return out
}

// setLines renders the configuration as sorted statements, for comparing.
func (c Config) setLines() []string {
	var out []string
	for name, i := range c.Ifaces {
		b := "interfaces " + name
		if i.Description != "" {
			out = append(out, b+` description "`+i.Description+`"`)
		}
		if i.Disable {
			out = append(out, b+" disable")
		}
		if i.Native != 0 {
			out = append(out, b+" native-vlan-id "+strconv.Itoa(i.Native))
		}
		if i.AE != "" {
			out = append(out, b+" ether-options 802.3ad "+i.AE)
		}
		if i.Unit || i.switching() {
			out = append(out, b+" unit 0")
		}
		if i.switching() {
			out = append(out, b+" unit 0 family ethernet-switching")
		}
		if i.Mode != "" {
			out = append(out, b+" unit 0 family ethernet-switching interface-mode "+i.Mode)
		}
		for _, m := range i.Members {
			out = append(out, b+" unit 0 family ethernet-switching vlan members "+m)
		}
	}
	for name, id := range c.VLANs {
		out = append(out, "vlans "+name+" vlan-id "+strconv.Itoa(id))
		if d := c.VLANDesc[name]; d != "" {
			out = append(out, `vlans `+name+` description "`+d+`"`)
		}
	}
	for name, off := range c.PoE {
		out = append(out, "poe interface "+name)
		if off {
			out = append(out, "poe interface "+name+" disable")
		}
	}
	sort.Strings(out)
	return out
}

var (
	ifName  = `(\S+)`
	es      = ` unit 0 family ethernet-switching`
	reDesc  = regexp.MustCompile(`^set interfaces ` + ifName + ` description "(.*)"$`)
	reDelD  = regexp.MustCompile(`^delete interfaces ` + ifName + ` description$`)
	reDis   = regexp.MustCompile(`^(set|delete) interfaces ` + ifName + ` disable$`)
	rePoE   = regexp.MustCompile(`^set poe interface ` + ifName + `( disable)?$`)
	rePoED  = regexp.MustCompile(`^delete poe interface ` + ifName + ` disable$`)
	reVLAN  = regexp.MustCompile(`^set vlans (\S+) vlan-id (\d+)$`)
	reVDesc = regexp.MustCompile(`^set vlans (\S+) description "(.*)"$`)
	reVDel  = regexp.MustCompile(`^delete vlans (\S+)$`)
	reMode  = regexp.MustCompile(`^set interfaces ` + ifName + es + ` interface-mode (access|trunk)$`)
	reModeD = regexp.MustCompile(`^delete interfaces ` + ifName + es + ` interface-mode$`)
	reMem   = regexp.MustCompile(`^(set|delete) interfaces ` + ifName + es + ` vlan members (\S+)$`)
	reFamD  = regexp.MustCompile(`^delete interfaces ` + ifName + es + `$`)
	reUnitD = regexp.MustCompile(`^delete interfaces ` + ifName + ` unit 0$`)
	reNat   = regexp.MustCompile(`^set interfaces ` + ifName + ` native-vlan-id (\d+)$`)
	reNatD  = regexp.MustCompile(`^delete interfaces ` + ifName + ` native-vlan-id$`)
)

func (c *Config) iface(name string) *IfCfg {
	if c.Ifaces[name] == nil {
		c.Ifaces[name] = &IfCfg{}
	}
	return c.Ifaces[name]
}

// apply loads one configuration-mode statement. found is false when a delete
// named something that is not there (Junos warns and carries on).
func (c *Config) apply(line string) (found bool, err error) {
	switch {
	case reDesc.MatchString(line):
		m := reDesc.FindStringSubmatch(line)
		c.iface(m[1]).Description = m[2]
	case reDelD.MatchString(line):
		i := c.iface(reDelD.FindStringSubmatch(line)[1])
		if i.Description == "" {
			return false, nil
		}
		i.Description = ""
	case reDis.MatchString(line):
		m := reDis.FindStringSubmatch(line)
		i := c.iface(m[2])
		if m[1] == "delete" && !i.Disable {
			return false, nil
		}
		i.Disable = m[1] == "set"
	case rePoE.MatchString(line):
		m := rePoE.FindStringSubmatch(line)
		c.PoE[m[1]] = m[2] != "" || (m[2] == "" && c.PoE[m[1]])
	case rePoED.MatchString(line):
		m := rePoED.FindStringSubmatch(line)
		if off, ok := c.PoE[m[1]]; !ok || !off {
			return false, nil
		}
		c.PoE[m[1]] = false
	case reVLAN.MatchString(line):
		m := reVLAN.FindStringSubmatch(line)
		c.VLANs[m[1]], _ = strconv.Atoi(m[2])
	case reVDesc.MatchString(line):
		m := reVDesc.FindStringSubmatch(line)
		c.VLANDesc[m[1]] = m[2]
	case reVDel.MatchString(line):
		n := reVDel.FindStringSubmatch(line)[1]
		if _, ok := c.VLANs[n]; !ok {
			return false, nil
		}
		delete(c.VLANs, n)
		delete(c.VLANDesc, n)
	case reMode.MatchString(line):
		m := reMode.FindStringSubmatch(line)
		i := c.iface(m[1])
		i.Mode, i.Unit, i.Family = m[2], true, true
	case reModeD.MatchString(line):
		i := c.iface(reModeD.FindStringSubmatch(line)[1])
		if i.Mode == "" {
			return false, nil
		}
		i.Mode = ""
	case reMem.MatchString(line):
		m := reMem.FindStringSubmatch(line)
		i := c.iface(m[2])
		at := -1
		for k, v := range i.Members {
			if v == m[3] {
				at = k
			}
		}
		if m[1] == "set" {
			if at < 0 {
				i.Members = append(i.Members, m[3])
			}
			i.Unit, i.Family = true, true
		} else {
			if at < 0 {
				return false, nil
			}
			i.Members = append(i.Members[:at], i.Members[at+1:]...)
		}
	case reFamD.MatchString(line):
		i := c.iface(reFamD.FindStringSubmatch(line)[1])
		if !i.switching() {
			return false, nil
		}
		i.Mode, i.Members, i.Family = "", nil, false
	case reUnitD.MatchString(line):
		i := c.iface(reUnitD.FindStringSubmatch(line)[1])
		if !i.Unit && !i.switching() {
			return false, nil
		}
		i.Mode, i.Members, i.Family, i.Unit = "", nil, false, false
	case reNat.MatchString(line):
		m := reNat.FindStringSubmatch(line)
		c.iface(m[1]).Native, _ = strconv.Atoi(m[2])
	case reNatD.MatchString(line):
		i := c.iface(reNatD.FindStringSubmatch(line)[1])
		if i.Native == 0 {
			return false, nil
		}
		i.Native = 0
	default:
		return false, fmt.Errorf("syntax error: %s", line)
	}
	return true, nil
}

// validate is the commit check: what Junos is expected to refuse.
func (c Config) validate() error {
	ids := map[int]string{}
	for name, id := range c.VLANs {
		if other, dup := ids[id]; dup {
			return fmt.Errorf("vlan-id %d is used by %s and %s", id, other, name)
		}
		ids[id] = name
	}
	for name, i := range c.Ifaces {
		if i.Mode != "trunk" && len(i.Members) > 1 {
			return fmt.Errorf("interface %s: an access interface can be a member of one VLAN only", name)
		}
		for _, m := range i.Members {
			if _, ok := c.VLANs[m]; ok {
				continue
			}
			if id, err := strconv.Atoi(m); err == nil && ids[id] != "" {
				continue
			}
			return fmt.Errorf("interface %s: VLAN %s is not defined", name, m)
		}
	}
	return nil
}

// xml renders the part of the configuration a filter asks for.
func (c Config) xml(filter el) string {
	var b strings.Builder
	b.WriteString(`<configuration junos:commit-seconds="1700000000" junos:commit-user="test">` + "\n")
	_, wantIf := filter.kid("interfaces")
	_, wantVLANs := filter.kid("vlans")
	_, wantPoE := filter.kid("poe")
	if len(filter.Kids) == 0 {
		wantIf, wantVLANs, wantPoE = true, true, true
	}
	if wantIf {
		only := ""
		if ifs, _ := filter.kid("interfaces"); len(ifs.Kids) > 0 {
			if n, ok := ifs.Kids[0].kid("name"); ok {
				only = strings.TrimSpace(n.Text)
			}
		}
		var names []string
		for n := range c.Ifaces {
			if only == "" || n == only {
				names = append(names, n)
			}
		}
		sort.Strings(names)
		if len(names) > 0 {
			b.WriteString("<interfaces>\n")
			for _, n := range names {
				i := c.Ifaces[n]
				b.WriteString("<interface>\n" + t("name", n))
				if i.Description != "" {
					b.WriteString(t("description", i.Description))
				}
				if i.Disable {
					b.WriteString("<disable/>\n")
				}
				if i.Native != 0 {
					b.WriteString(t("native-vlan-id", strconv.Itoa(i.Native)))
				}
				if i.AE != "" {
					b.WriteString("<ether-options>\n<ieee-802.3ad>\n" + t("bundle", i.AE) + "</ieee-802.3ad>\n</ether-options>\n")
				}
				if i.Unit || i.switching() {
					b.WriteString("<unit>\n" + t("name", "0"))
					if i.switching() {
						b.WriteString("<family>\n<ethernet-switching>\n")
						if i.Mode != "" {
							b.WriteString(t("interface-mode", i.Mode))
						}
						if len(i.Members) > 0 {
							b.WriteString("<vlan>\n")
							for _, m := range i.Members {
								b.WriteString(t("members", m))
							}
							b.WriteString("</vlan>\n")
						}
						b.WriteString("</ethernet-switching>\n</family>\n")
					}
					b.WriteString("</unit>\n")
				}
				b.WriteString("</interface>\n")
			}
			b.WriteString("</interfaces>\n")
		}
	}
	if wantVLANs && len(c.VLANs) > 0 {
		var names []string
		for n := range c.VLANs {
			names = append(names, n)
		}
		sort.Strings(names)
		b.WriteString("<vlans>\n")
		for _, n := range names {
			b.WriteString("<vlan>\n" + t("name", n) + t("vlan-id", strconv.Itoa(c.VLANs[n])))
			if d := c.VLANDesc[n]; d != "" {
				b.WriteString(t("description", d))
			}
			b.WriteString("</vlan>\n")
		}
		b.WriteString("</vlans>\n")
	}
	if wantPoE && len(c.PoE) > 0 {
		var names []string
		for n := range c.PoE {
			names = append(names, n)
		}
		sort.Strings(names)
		b.WriteString("<poe>\n")
		for _, n := range names {
			b.WriteString("<interface>\n" + t("name", n))
			if c.PoE[n] {
				b.WriteString("<disable/>\n")
			}
			b.WriteString("</interface>\n")
		}
		b.WriteString("</poe>\n")
	}
	b.WriteString("</configuration>")
	return b.String()
}
