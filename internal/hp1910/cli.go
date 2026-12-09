package hp1910

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

// CLI is the write transport: the switch's full command line over SSH.
//
// How that command line is reached on a 1910 is not in the manufacturer's
// documentation: the documented "limited CLI" has twelve commands and none of
// them configures a port. Community sources describe a hidden mode command
// with a fixed password that opens the full Comware command set (docs/31).
// Both the command and its password are handed in as secrets; neither is in
// this repository.
//
// The command syntax is from the H3C S5120-SI Switch Series command
// references, Release 1515 (docs/SOURCES.md): the same operating system
// family, a different switch series. It is assumed to apply to the 1910 and
// has never been run on one.
//
// The transport can send only the lines allowed by checkLine. It never sends
// "save": a change stays in the running configuration, so a reboot undoes it.
type CLI struct {
	o CLIOptions
}

// CLIOptions configure the transport. Every field but Timeout is required.
type CLIOptions struct {
	// Address is host or host:port (port 22 when omitted).
	Address            string
	Username, Password string
	// HostKeySHA256 is the switch's SSH host key fingerprint in the form
	// ssh-keygen prints ("SHA256:..."). A different key ends the connection
	// before anything is sent.
	HostKeySHA256 string
	// UnlockCommand and UnlockPassword open the full command line.
	UnlockCommand, UnlockPassword string
	// Timeout bounds each wait for the switch (10s when zero).
	Timeout time.Duration
}

// NewCLI checks the options; nothing is contacted until a write.
func NewCLI(o CLIOptions) (*CLI, error) {
	var missing []string
	for k, v := range map[string]string{"address": o.Address, "username": o.Username, "password": o.Password,
		"host key fingerprint": o.HostKeySHA256, "unlock command": o.UnlockCommand, "unlock password": o.UnlockPassword} {
		if strings.TrimSpace(v) == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("hp1910 cli: missing %s", strings.Join(missing, ", "))
	}
	if !strings.HasPrefix(o.HostKeySHA256, "SHA256:") {
		return nil, errors.New(`hp1910 cli: the host key fingerprint must be in the "SHA256:..." form ssh-keygen -lf prints`)
	}
	if !plainLine.MatchString(o.UnlockCommand) || !plainLine.MatchString(o.UnlockPassword) {
		return nil, errors.New("hp1910 cli: the unlock command and password must each be one line of printable characters")
	}
	if _, _, err := net.SplitHostPort(o.Address); err != nil {
		o.Address = net.JoinHostPort(o.Address, "22")
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	return &CLI{o: o}, nil
}

var (
	plainLine = regexp.MustCompile(`^[\x20-\x7e]{1,128}$`)
	// portName is a front-panel Ethernet interface as the switch names it.
	portName = regexp.MustCompile(`^(GigabitEthernet|Ethernet)\d{1,2}/\d{1,2}/\d{1,2}$`)
	// descriptionText: 1 to 80 printable ASCII characters. "?" is left out
	// because the command line treats it as a request for help.
	descriptionText = regexp.MustCompile(`^[\x20-\x3e\x40-\x7e]{1,80}$`)

	userPrompt   = regexp.MustCompile(`^<[^<>\[\]]{1,64}>$`)
	systemPrompt = regexp.MustCompile(`^\[[^<>\[\]]{1,64}\]$`)
	confirmAsk   = regexp.MustCompile(`\[Y/N\]:?$`)
	passwordAsk  = regexp.MustCompile(`(?i)password:$`)
)

// interfaceCommands are the only configuration lines that can be sent, all in
// Ethernet interface view.
var interfaceCommands = map[string]bool{
	"undo description": true,
	"shutdown":         true,
	"undo shutdown":    true,
	"poe enable":       true,
	"undo poe enable":  true,
}

// checkLine is the allowlist: the exact shapes of line the transport may send
// once the command line is unlocked. view is "user", "system" or "interface".
func checkLine(view, line string) error {
	ok := false
	switch view {
	case "user":
		ok = line == "system-view"
	case "system":
		ok = strings.HasPrefix(line, "interface ") && portName.MatchString(strings.TrimPrefix(line, "interface "))
	case "interface":
		ok = interfaceCommands[line] ||
			(strings.HasPrefix(line, "description ") && descriptionText.MatchString(strings.TrimPrefix(line, "description ")) &&
				strings.TrimSpace(strings.TrimPrefix(line, "description ")) != "")
	}
	if !ok {
		return fmt.Errorf("%w: hp1910 cli: %q is not an allowed command in %s view", safety.ErrMutationBlocked, line, view)
	}
	return nil
}

// Configure sends one configuration line for one port: log in, unlock, enter
// system view, enter the port's interface view, send the line, disconnect.
// Anything refused before the line is sent wraps safety.ErrMutationBlocked.
func (c *CLI) Configure(ctx context.Context, port, line string) error {
	// check everything before a connection exists
	if err := checkLine("system", "interface "+port); err != nil {
		return err
	}
	if err := checkLine("interface", line); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %v", safety.ErrMutationBlocked, err)
	}
	sh, err := c.open(ctx)
	if err != nil {
		return fmt.Errorf("%w: %v", safety.ErrMutationBlocked, err)
	}
	defer sh.close()
	if err := sh.unlock(ctx, c.o.UnlockCommand, c.o.UnlockPassword); err != nil {
		return fmt.Errorf("%w: %v", safety.ErrMutationBlocked, err)
	}
	sys, err := sh.run(ctx, "user", "system-view", systemPrompt)
	if err != nil {
		return fmt.Errorf("%w: %v", safety.ErrMutationBlocked, err)
	}
	// the interface view's prompt is the system prompt with the port's name: if
	// the switch shows anything else, the line is not sent
	want := regexp.MustCompile(`^` + regexp.QuoteMeta(strings.TrimSuffix(sys, "]")+"-"+port+"]") + `$`)
	if _, err := sh.run(ctx, "system", "interface "+port, want); err != nil {
		return fmt.Errorf("%w: %v", safety.ErrMutationBlocked, err)
	}
	// from here the change may have been made: the caller must read back
	if _, err := sh.run(ctx, "interface", line, want); err != nil {
		return err
	}
	return nil
}

type shell struct {
	client  *ssh.Client
	sess    *ssh.Session
	in      interface{ Write([]byte) (int, error) }
	out     chan []byte
	buf     []byte
	timeout time.Duration
}

func (c *CLI) open(ctx context.Context) (*shell, error) {
	want := c.o.HostKeySHA256
	cfg := &ssh.ClientConfig{
		User: c.o.Username,
		Auth: []ssh.AuthMethod{
			ssh.Password(c.o.Password),
			ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range answers {
					answers[i] = c.o.Password
				}
				return answers, nil
			}),
		},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if got := ssh.FingerprintSHA256(key); got != want {
				return fmt.Errorf("hp1910 cli: the switch's SSH host key is %s, not the pinned one: refusing to connect", got)
			}
			return nil
		},
		Timeout: c.o.Timeout,
	}
	d := net.Dialer{Timeout: c.o.Timeout}
	conn, err := d.DialContext(ctx, "tcp", c.o.Address)
	if err != nil {
		return nil, fmt.Errorf("hp1910 cli: %w", err)
	}
	conn.SetDeadline(time.Now().Add(c.o.Timeout))
	cc, chans, reqs, err := ssh.NewClientConn(conn, c.o.Address, cfg)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("hp1910 cli: ssh: %w", err)
	}
	conn.SetDeadline(time.Time{})
	client := ssh.NewClient(cc, chans, reqs)
	sess, err := client.NewSession()
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("hp1910 cli: ssh session: %w", err)
	}
	sh := &shell{client: client, sess: sess, out: make(chan []byte, 64), timeout: c.o.Timeout}
	stdout, err1 := sess.StdoutPipe()
	stdin, err2 := sess.StdinPipe()
	// a wide terminal so that the switch does not wrap a long line
	err3 := sess.RequestPty("vt100", 200, 250, ssh.TerminalModes{})
	if err := errors.Join(err1, err2, err3); err != nil {
		sh.close()
		return nil, fmt.Errorf("hp1910 cli: ssh terminal: %w", err)
	}
	if err := sess.Shell(); err != nil {
		sh.close()
		return nil, fmt.Errorf("hp1910 cli: ssh shell: %w", err)
	}
	sh.in = stdin
	go func() {
		defer close(sh.out)
		for {
			b := make([]byte, 4096)
			n, err := stdout.Read(b)
			if n > 0 {
				sh.out <- b[:n]
			}
			if err != nil {
				return
			}
		}
	}()
	// the first prompt: the limited command line's user view
	if _, _, err := sh.expect(ctx, userPrompt); err != nil {
		sh.close()
		return nil, err
	}
	return sh, nil
}

func (s *shell) close() {
	s.sess.Close()
	s.client.Close()
}

// expect reads until the last line of output matches one of the patterns. It
// returns the output before that line, the line, and which pattern matched.
func (s *shell) expect(ctx context.Context, pats ...*regexp.Regexp) (before, last string, err error) {
	t := time.NewTimer(s.timeout)
	defer t.Stop()
	for {
		text := strings.ReplaceAll(string(s.buf), "\r", "")
		i := strings.LastIndexByte(text, '\n')
		tail := strings.TrimSpace(text[i+1:])
		for _, p := range pats {
			if p.MatchString(tail) {
				s.buf = nil
				return text[:i+1], tail, nil
			}
		}
		select {
		case b, ok := <-s.out:
			if !ok {
				return "", "", errors.New("hp1910 cli: the switch closed the connection")
			}
			s.buf = append(s.buf, b...)
		case <-t.C:
			return "", "", errors.New("hp1910 cli: timed out waiting for the switch's prompt")
		case <-ctx.Done():
			return "", "", ctx.Err()
		}
	}
}

func (s *shell) send(line string) error {
	if _, err := s.in.Write([]byte(line + "\n")); err != nil {
		return fmt.Errorf("hp1910 cli: send: %w", err)
	}
	return nil
}

// unlock opens the full command line. Its exchange is not logged or returned:
// the output could contain what was typed.
func (s *shell) unlock(ctx context.Context, command, password string) error {
	if err := s.send(command); err != nil {
		return err
	}
	sentPassword := false
	for step := 0; step < 4; step++ {
		_, last, err := s.expect(ctx, confirmAsk, passwordAsk, userPrompt)
		if err != nil {
			return err
		}
		switch {
		case userPrompt.MatchString(last):
			if !sentPassword {
				return errors.New("hp1910 cli: the switch did not ask for the unlock password; the full command line is not open")
			}
			return nil
		case passwordAsk.MatchString(last):
			if sentPassword {
				return errors.New("hp1910 cli: the switch asked for the unlock password again; it was not accepted")
			}
			sentPassword = true
			err = s.send(password)
		default:
			err = s.send("y")
		}
		if err != nil {
			return err
		}
	}
	return errors.New("hp1910 cli: the unlock exchange did not finish")
}

// run sends one allowlisted line and waits for the expected prompt. A reply
// with an error marker, or any other prompt, is an error. It returns the prompt.
func (s *shell) run(ctx context.Context, view, line string, want *regexp.Regexp) (string, error) {
	if err := checkLine(view, line); err != nil {
		return "", err
	}
	if err := s.send(line); err != nil {
		return "", err
	}
	out, last, err := s.expect(ctx, userPrompt, systemPrompt)
	if err != nil {
		return "", err
	}
	for _, l := range strings.Split(out, "\n") {
		// an error from the command line is assumed to be a line starting with
		// "%" or a "^" marking the position; not confirmed on a 1910
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "%") || l == "^" {
			return "", fmt.Errorf("hp1910 cli: the switch refused %q: %s", line, l)
		}
	}
	if !want.MatchString(last) {
		return "", fmt.Errorf("hp1910 cli: after %q the switch shows prompt %q, which is not the expected view", line, last)
	}
	return last, nil
}
