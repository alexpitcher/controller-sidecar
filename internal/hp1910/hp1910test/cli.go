package hp1910test

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

// Credentials of the fake command line. The unlock command and password are
// made up for the tests: they are not those of any real switch.
const (
	CLIUser        = "test-admin"
	CLIPassword    = "test-login-password"
	UnlockCommand  = "test-unlock-mode on"
	UnlockPassword = "test-unlock-password"
)

// FakeCLI is the fake's command line over SSH. It behaves as the documents
// describe a Comware switch (prompts per view, an error line starting with
// "%"); the unlock exchange follows the community description. It was not
// modelled on a real 1910. A change made through it shows up in the fake's
// SNMP agent, as a change on a real switch would.
type FakeCLI struct {
	f    *Fake
	ln   net.Listener
	key  ssh.Signer
	conf *ssh.ServerConfig

	mu    sync.Mutex
	lines []string // every line received after login, in order
	conns int
	// Locked makes the unlock command unknown (a switch without the hidden mode).
	locked bool
	// stuck makes the interface command leave the prompt in system view.
	stuck  bool
	garble bool
	// seven makes the command line that of Comware 7 as two real switches
	// showed it (docs/11): no unlock, and the memory and PoE outputs in that
	// release's form.
	seven bool
	ports map[string]*portCfg
	vlans map[int]string
}

// StartCLI starts the command line on 127.0.0.1; it stops when the test ends.
func (f *Fake) StartCLI(t testing.TB) *FakeCLI {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	c := &FakeCLI{f: f, key: signer}
	c.conf = &ssh.ServerConfig{PasswordCallback: func(m ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if m.User() == CLIUser && string(pw) == CLIPassword {
			return nil, nil
		}
		return nil, fmt.Errorf("login refused")
	}}
	c.conf.AddHostKey(signer)
	if c.ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.ln.Close() })
	c.mu.Lock()
	c.sync()
	c.mu.Unlock()
	go func() {
		for {
			conn, err := c.ln.Accept()
			if err != nil {
				return
			}
			go c.serve(conn)
		}
	}()
	return c
}

// Addr is host:port of the SSH server.
func (c *FakeCLI) Addr() string { return c.ln.Addr().String() }

// HostKey is the server's host key fingerprint ("SHA256:...").
func (c *FakeCLI) HostKey() string { return ssh.FingerprintSHA256(c.key.PublicKey()) }

// Lines is every line received after login, in order.
func (c *FakeCLI) Lines() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.lines...)
}

// Connections is how many SSH connections were accepted.
func (c *FakeCLI) Connections() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conns
}

// Comware7 makes the command line behave as Comware 7 does on the two real HPE
// Networking CW switches whose output was seen: the login lands in the full
// command line, and "display memory" and "display poe interface" print that
// release's forms. The values are made up.
func (c *FakeCLI) Comware7() { c.mu.Lock(); c.seven = true; c.mu.Unlock() }

// NoHiddenMode makes the switch not know the unlock command.
func (c *FakeCLI) NoHiddenMode() { c.mu.Lock(); c.locked = true; c.mu.Unlock() }

// StayInSystemView makes "interface ..." be accepted without entering the
// interface's view.
func (c *FakeCLI) StayInSystemView() { c.mu.Lock(); c.stuck = true; c.mu.Unlock() }

func (c *FakeCLI) serve(conn net.Conn) {
	defer conn.Close()
	sc, chans, reqs, err := ssh.NewServerConn(conn, c.conf)
	if err != nil {
		return
	}
	defer sc.Close()
	c.mu.Lock()
	c.conns++
	c.mu.Unlock()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			nc.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		ch, creqs, err := nc.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range creqs {
				r.Reply(r.Type == "pty-req" || r.Type == "shell", nil)
			}
		}()
		c.shell(ch)
		ch.Close()
	}
}

var (
	ifaceLine = regexp.MustCompile(`^interface (\S+)$`)
	vlanLine  = regexp.MustCompile(`^(undo )?vlan (\d+)$`)
	numArg    = regexp.MustCompile(`^(.*?) (\d+)$`)
)

// portCfg is the stored configuration of one fake port.
type portCfg struct {
	trunk, hybrid, lag, shutdown, poe bool
	access, pvid                      int
	permit                            map[int]bool // trunk members; VLAN 1 by default
	speed, duplex, description        string
}

func (c *FakeCLI) cfg(port string) *portCfg {
	if c.ports == nil {
		c.ports = map[string]*portCfg{}
	}
	p := c.ports[port]
	if p == nil {
		p = &portCfg{access: 1, pvid: 1, permit: map[int]bool{1: true}, poe: true}
		c.ports[port] = p
	}
	return p
}

// MakeHybrid and JoinAggregation change a fake port's stored configuration.
func (c *FakeCLI) MakeHybrid(port string) { c.mu.Lock(); c.cfg(port).hybrid = true; c.mu.Unlock() }
func (c *FakeCLI) JoinAggregation(port string) {
	c.mu.Lock()
	c.cfg(port).lag = true
	c.mu.Unlock()
}

// Garble makes "display this" print something that is not the documented form.
func (c *FakeCLI) Garble() { c.mu.Lock(); c.garble = true; c.mu.Unlock() }

// sync publishes the VLAN table and port VLANs through the fake SNMP agent.
// The caller holds c.mu.
func (c *FakeCLI) sync() {
	if c.vlans == nil {
		c.vlans = map[int]string{1: "VLAN 0001"}
	}
	c.f.DeleteTree("1.3.6.1.2.1.17.7.1.4.3")
	for id, name := range c.vlans {
		bits := make([]byte, 4)
		for port, x := range c.f.ifxByName {
			p := c.cfg(port)
			member := (!p.trunk && p.access == id) || (p.trunk && (p.permit[id] || p.pvid == id && p.permit[id]))
			if bp := x - c.f.base + 1; member && bp >= 1 && bp <= 32 {
				bits[(bp-1)/8] |= 0x80 >> ((bp - 1) % 8)
			}
		}
		c.f.Str(fmt.Sprintf("1.3.6.1.2.1.17.7.1.4.3.1.1.%d", id), name)
		c.f.Bytes(fmt.Sprintf("1.3.6.1.2.1.17.7.1.4.3.1.2.%d", id), bits)
	}
	for port, x := range c.f.ifxByName {
		p := c.cfg(port)
		pvid := p.access
		if p.trunk {
			pvid = p.pvid
		}
		c.f.Gauge(fmt.Sprintf("1.3.6.1.2.1.17.7.1.4.5.1.1.%d", x-c.f.base+1), uint64(pvid))
	}
}

// displayThis prints a port's configuration in the form of the documented
// example: "#", "interface <name>", one-space indented lines, "#", "return".
// Settings at their default are not printed.
func (c *FakeCLI) displayThis(port string) string {
	p := c.cfg(port)
	var b strings.Builder
	b.WriteString("#\r\ninterface " + port + "\r\n")
	line := func(s string) { b.WriteString(" " + s + "\r\n") }
	if p.description != "" {
		line("description " + p.description)
	}
	switch {
	case p.hybrid:
		line("port link-type hybrid")
		line("undo port hybrid vlan 1")
		line("port hybrid vlan 2 to 4 untagged")
	case p.trunk:
		line("port link-type trunk")
		if !p.permit[1] {
			line("undo port trunk permit vlan 1")
		}
		var ids []int
		for id := range p.permit {
			if id != 1 {
				ids = append(ids, id)
			}
		}
		sort.Ints(ids)
		if len(ids) > 0 {
			var parts []string
			for i := 0; i < len(ids); i++ {
				j := i
				for j+1 < len(ids) && ids[j+1] == ids[j]+1 {
					j++
				}
				if j > i {
					parts = append(parts, fmt.Sprintf("%d to %d", ids[i], ids[j]))
				} else {
					parts = append(parts, fmt.Sprint(ids[i]))
				}
				i = j
			}
			line("port trunk permit vlan " + strings.Join(parts, " "))
		}
		if p.pvid != 1 {
			line(fmt.Sprintf("port trunk pvid vlan %d", p.pvid))
		}
	case p.access != 1:
		line(fmt.Sprintf("port access vlan %d", p.access))
	}
	if p.lag {
		line("port link-aggregation group 1")
	}
	if p.speed != "" {
		line("speed " + p.speed)
	}
	if p.duplex != "" {
		line("duplex " + p.duplex)
	}
	if p.shutdown {
		line("shutdown")
	}
	if c.garble {
		return b.String() + "#\r\n"
	}
	return b.String() + "#\r\nreturn\r\n"
}

// configure applies one interface-view line; false means unknown command.
func (c *FakeCLI) configure(port, l string) bool {
	p, x := c.cfg(port), c.f.ifxByName[port]
	arg := 0
	if m := numArg.FindStringSubmatch(l); m != nil && strings.Contains(l, "vlan") {
		l = m[1]
		arg, _ = strconv.Atoi(m[2])
		if _, exists := c.vlans[arg]; !exists && !strings.HasPrefix(l, "undo") {
			return false
		}
	}
	switch {
	case strings.HasPrefix(l, "description "):
		p.description = strings.TrimPrefix(l, "description ")
		c.f.Str(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.18.%d", x), p.description)
	case l == "undo description":
		p.description = ""
		c.f.Str(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.18.%d", x), "")
	case l == "shutdown", l == "undo shutdown":
		p.shutdown = l == "shutdown"
		c.f.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.7.%d", x), map[bool]int64{true: 2, false: 1}[p.shutdown])
	case l == "poe enable", l == "undo poe enable":
		p.poe = l == "poe enable"
		c.f.Int(fmt.Sprintf("1.3.6.1.2.1.105.1.1.1.3.1.%d", x), map[bool]int64{true: 1, false: 2}[p.poe])
	case l == "port link-type trunk":
		if !p.trunk {
			p.trunk, p.pvid, p.permit = true, 1, map[int]bool{1: true}
		}
	case l == "port link-type access":
		p.trunk, p.access = false, 1
	case l == "port access vlan" && !p.trunk:
		p.access = arg
	case l == "undo port access vlan" && !p.trunk:
		p.access = 1
	case l == "port trunk permit vlan" && p.trunk:
		p.permit[arg] = true
	case l == "undo port trunk permit vlan" && p.trunk:
		delete(p.permit, arg)
	case l == "port trunk pvid vlan" && p.trunk:
		p.pvid = arg
	case l == "undo port trunk pvid" && p.trunk:
		p.pvid = 1
	case strings.HasPrefix(l, "speed "):
		p.speed = strings.TrimPrefix(l, "speed ")
	case l == "undo speed":
		p.speed = ""
	case strings.HasPrefix(l, "duplex "):
		p.duplex = strings.TrimPrefix(l, "duplex ")
	case l == "undo duplex":
		p.duplex = ""
	default:
		return false
	}
	c.sync()
	return true
}

func (c *FakeCLI) shell(ch io.ReadWriter) {
	const host = "lab-1910"
	in := bufio.NewReader(ch)
	unlocked, view, port, vlan := false, "user", "", 0
	prompt := func() {
		switch view {
		case "user":
			fmt.Fprintf(ch, "<%s>", host)
		case "system":
			fmt.Fprintf(ch, "[%s]", host)
		case "vlan":
			fmt.Fprintf(ch, "[%s-vlan%d]", host, vlan)
		default:
			fmt.Fprintf(ch, "[%s-%s]", host, port)
		}
	}
	read := func() (string, bool) {
		l, err := in.ReadString('\n')
		if err != nil {
			return "", false
		}
		l = strings.TrimRight(l, "\r\n")
		c.mu.Lock()
		c.lines = append(c.lines, l)
		c.mu.Unlock()
		fmt.Fprintf(ch, "%s\r\n", l) // the switch echoes what is typed
		return l, true
	}
	bad := func() { fmt.Fprint(ch, " % Unrecognized command found at '^' position.\r\n") }
	c.mu.Lock()
	c.sync()
	c.mu.Unlock()
	prompt()
	for {
		l, ok := read()
		if !ok {
			return
		}
		c.mu.Lock()
		locked, stuck := c.locked, c.stuck
		if c.seven {
			unlocked, locked = true, true
		}
		switch {
		case view == "user" && l == UnlockCommand && !locked:
			c.mu.Unlock()
			fmt.Fprint(ch, "All commands can be displayed and executed. Continue? [Y/N]")
			if a, ok := read(); !ok {
				return
			} else if strings.EqualFold(a, "y") {
				fmt.Fprint(ch, "Please input password:")
				pw, ok := read()
				if !ok {
					return
				}
				if pw == UnlockPassword {
					unlocked = true
				} else {
					fmt.Fprint(ch, "Error: Invalid password.\r\n")
				}
			}
			c.mu.Lock()
		case !unlocked:
			bad()
		case view == "user" && l == "system-view":
			view = "system"
		case view == "user" && l == "display cpu-usage":
			fmt.Fprint(ch, "Slot 1 CPU usage:\r\n       6% in last 5 seconds\r\n      10% in last 1 minute\r\n       5% in last 5 minutes\r\n")
		case view == "user" && l == "display memory" && c.seven:
			fmt.Fprint(ch, "Memory statistics are measured in KB:\r\nSlot 1: \r\n"+
				"             Total      Used      Free    Shared   Buffers    Cached   FreeRatio\r\n"+
				"Mem:       1000000    480000    520000         0      1000    150000       52.0%\r\n"+
				"-/+ Buffers/Cache:    329000    671000\r\nSwap:            0         0         0\r\n"+
				"LowMem:     760000    280000    480000        --        --        --       63.2%\r\n"+
				"HighMem:    240000    200000     40000        --        --        --       16.7%\r\n")
		case view == "user" && l == "display memory":
			fmt.Fprint(ch, "System Total Memory(bytes): 68565040\r\nTotal Used Memory(bytes): 35495496\r\nUsed Rate: 48%\r\n")
		case view == "user" && strings.HasPrefix(l, "display poe interface ") && c.seven:
			name := strings.TrimPrefix(l, "display poe interface ")
			if _, known := c.f.ifxByName[name]; !known {
				bad()
				break
			}
			if !c.f.product.PoE {
				fmt.Fprint(ch, " PoE is disabled.\r\n")
				break
			}
			en, oper, det, mw := "Enabled", "On", "Delivering Power", 3600
			if !c.cfg(name).poe {
				en, oper, det, mw = "Disabled", "Off", "Disabled", 0
			}
			fmt.Fprintf(ch, " PoE Status                 : %s\r\n Power Priority             : Low\r\n Oper                       : %s\r\n"+
				" IEEE Class                 : 4\r\n Detection Status           : %s\r\n Power Mode                 : Signal\r\n"+
				" Current Power              : %-8d mW\r\n Average Power              : 3428     mW\r\n Peak Power                 : 6400     mW\r\n"+
				" Max Power                  : 23200    mW\r\n Electric Current           : 66       mA\r\n Voltage                    : 55.6     V\r\n"+
				" PD Description             : \r\n Legacy PD Detection        : Disabled\r\n PoE force power Status     : Disabled\r\n PD High Inrush             : Disabled\r\n", en, oper, det, mw)
		case view == "user" && strings.HasPrefix(l, "display poe interface "):
			name := strings.TrimPrefix(l, "display poe interface ")
			if _, known := c.f.ifxByName[name]; !known || !c.f.product.PoE {
				bad()
				break
			}
			en, det, mw := "enabled", "delivering-power", 11592
			if !c.cfg(name).poe {
				en, det, mw = "disabled", "disabled", 0
			}
			fmt.Fprintf(ch, " Port Power Enabled               : %s\r\n Port Power Priority              : low\r\n Port Operating Status            : on\r\n"+
				" Port IEEE Class                   : 1\r\n Port Detection Status            : %s\r\n Port Power Mode                   : signal\r\n"+
				" Port Current Power               : %-8d mW\r\n Port Average Power               : 11610    mW\r\n Port Peak Power                   : 11684    mW\r\n"+
				" Port Max Power                    : 30000    mW\r\n Port Current                      : 244      mA\r\n Port Voltage                      : 51.7     V\r\n"+
				" Port PD Description              : \r\n", en, det, mw)
		case view == "system" && ifaceLine.MatchString(l):
			name := ifaceLine.FindStringSubmatch(l)[1]
			if _, known := c.f.ifxByName[name]; !known {
				bad()
			} else if !stuck {
				view, port = "interface", name
			}
		case view == "system" && vlanLine.MatchString(l):
			m := vlanLine.FindStringSubmatch(l)
			id, _ := strconv.Atoi(m[2])
			if m[1] != "" {
				delete(c.vlans, id)
				for _, p := range c.ports {
					delete(p.permit, id)
					if p.access == id {
						p.access = 1
					}
				}
			} else {
				if _, exists := c.vlans[id]; !exists {
					c.vlans[id] = fmt.Sprintf("VLAN %04d", id)
				}
				view, vlan = "vlan", id
			}
			c.sync()
		case view == "vlan" && strings.HasPrefix(l, "name "):
			c.vlans[vlan] = strings.TrimPrefix(l, "name ")
			c.sync()
		case view == "interface" && l == "display this":
			fmt.Fprint(ch, c.displayThis(port))
		case view == "interface":
			if !c.configure(port, l) {
				bad()
			}
		default:
			bad()
		}
		c.mu.Unlock()
		prompt()
	}
}
