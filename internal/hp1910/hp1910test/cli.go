package hp1910test

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"regexp"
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
	stuck bool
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

var ifaceLine = regexp.MustCompile(`^interface (\S+)$`)

func (c *FakeCLI) shell(ch io.ReadWriter) {
	const host = "lab-1910"
	in := bufio.NewReader(ch)
	unlocked, view, port := false, "user", ""
	prompt := func() {
		switch view {
		case "user":
			fmt.Fprintf(ch, "<%s>", host)
		case "system":
			fmt.Fprintf(ch, "[%s]", host)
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
	prompt()
	for {
		l, ok := read()
		if !ok {
			return
		}
		c.mu.Lock()
		locked, stuck := c.locked, c.stuck
		c.mu.Unlock()
		switch {
		case view == "user" && l == UnlockCommand && !locked:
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
		case view == "user" && l == "system-view" && unlocked:
			view = "system"
		case view == "system" && ifaceLine.MatchString(l):
			name := ifaceLine.FindStringSubmatch(l)[1]
			if _, known := c.f.ifxByName[name]; !known {
				bad()
			} else if !stuck {
				view, port = "interface", name
			}
		case view == "interface":
			x := c.f.ifxByName[port]
			switch {
			case strings.HasPrefix(l, "description "):
				c.f.Str(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.18.%d", x), strings.TrimPrefix(l, "description "))
			case l == "undo description":
				c.f.Str(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.18.%d", x), "")
			case l == "shutdown":
				c.f.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.7.%d", x), 2)
			case l == "undo shutdown":
				c.f.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.7.%d", x), 1)
			case l == "poe enable":
				c.f.Int(fmt.Sprintf("1.3.6.1.2.1.105.1.1.1.3.1.%d", x), 1)
			case l == "undo poe enable":
				c.f.Int(fmt.Sprintf("1.3.6.1.2.1.105.1.1.1.3.1.%d", x), 2)
			default:
				bad()
			}
		default:
			bad()
		}
		prompt()
	}
}
