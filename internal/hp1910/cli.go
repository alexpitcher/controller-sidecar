package hp1910

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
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
	// NoUnlock says the login already lands in the full command line, as on
	// Comware 7 (seen on two HPE Networking CW switches, docs/11): nothing is
	// sent to open it, and UnlockCommand and UnlockPassword must be empty.
	NoUnlock bool
	// Timeout bounds each wait for the switch (10s when zero).
	Timeout time.Duration
}

// NewCLI checks the options; nothing is contacted until a write.
func NewCLI(o CLIOptions) (*CLI, error) {
	var missing []string
	required := map[string]string{"address": o.Address, "username": o.Username, "password": o.Password, "host key fingerprint": o.HostKeySHA256}
	if o.NoUnlock {
		if o.UnlockCommand != "" || o.UnlockPassword != "" {
			return nil, errors.New("hp1910 cli: an unlock command or password was given for a command line that needs no unlock; give neither")
		}
	} else {
		required["unlock command"], required["unlock password"] = o.UnlockCommand, o.UnlockPassword
	}
	for k, v := range required {
		if strings.TrimSpace(v) == "" {
			missing = append(missing, k)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		return nil, fmt.Errorf("hp1910 cli: missing %s", strings.Join(missing, ", "))
	}
	if !strings.HasPrefix(o.HostKeySHA256, "SHA256:") {
		return nil, errors.New(`hp1910 cli: the host key fingerprint must be in the "SHA256:..." form ssh-keygen -lf prints`)
	}
	if !o.NoUnlock && (!plainLine.MatchString(o.UnlockCommand) || !plainLine.MatchString(o.UnlockPassword)) {
		return nil, errors.New("hp1910 cli: the unlock command and password must each be one line of printable characters")
	}
	if !o.NoUnlock && notAnUnlock.MatchString(strings.TrimSpace(o.UnlockCommand)) {
		return nil, errors.New("hp1910 cli: the unlock command is a command that changes, saves or restarts the switch; it is refused")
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

// The allowlist: the exact shapes of line the transport may send once the
// command line is unlocked, per view. Nothing else can leave the process.
// There is no "save", no "reboot", no range or "all" form, and no line for
// VLAN 1's existence, routing, users, aggregation or the management interface.
var (
	userLines      = regexp.MustCompile(`^(system-view|display cpu-usage|display memory|display poe interface (GigabitEthernet|Ethernet)\d{1,2}/\d{1,2}/\d{1,2})$`)
	systemLines    = regexp.MustCompile(`^(interface (GigabitEthernet|Ethernet)\d{1,2}/\d{1,2}/\d{1,2}|(undo )?vlan \d{1,4})$`)
	interfaceLines = regexp.MustCompile(`^(display this|undo description|shutdown|undo shutdown|poe enable|undo poe enable|` +
		`port link-type (access|trunk)|port access vlan \d{1,4}|undo port access vlan|` +
		`port trunk permit vlan \d{1,4}|undo port trunk permit vlan \d{1,4}|port trunk pvid vlan \d{1,4}|undo port trunk pvid|` +
		`speed (10|100|1000)|speed auto (10|100|1000)|undo speed|duplex (full|half)|undo duplex)$`)
	// vlanNameText: 1 to 32 printable ASCII characters without "?".
	vlanNameText = regexp.MustCompile(`^[\x21-\x3e\x40-\x7e][\x20-\x3e\x40-\x7e]{0,31}$`)
	lastNumber   = regexp.MustCompile(`\d{1,4}$`)
)

// notAnUnlock is what the unlock command may not be. The command itself is a
// credential the operator supplies and cannot be allowlisted here; it is the
// one line sent without passing checkLine, and its confirmation is answered.
// So the commands the switch's documented limited command line has for
// resetting, restarting, upgrading and readdressing it, and the configuration
// commands of the full one, are refused as its first word.
var notAnUnlock = regexp.MustCompile(`(?i)^(initialize|reboot|upgrade|ipsetup|password|telnet|ping|quit|summary|save|reset|system-view|undo|display|startup|boot-loader|format|delete)\b`)

// checkLine is the allowlist. view is "user", "system", "interface" or "vlan".
func checkLine(view, line string) error {
	ok := false
	switch view {
	case "user":
		ok = userLines.MatchString(line)
	case "system":
		ok = systemLines.MatchString(line)
		if ok && !strings.HasPrefix(line, "interface ") {
			// a VLAN is created or removed by number; never VLAN 1
			n, _ := strconv.Atoi(lastNumber.FindString(line))
			ok = n >= 2 && n <= 4094
		}
	case "interface":
		ok = interfaceLines.MatchString(line) ||
			(strings.HasPrefix(line, "description ") && descriptionText.MatchString(strings.TrimPrefix(line, "description ")) &&
				strings.TrimSpace(strings.TrimPrefix(line, "description ")) != "")
		if ok && strings.Contains(line, " vlan ") {
			n, _ := strconv.Atoi(lastNumber.FindString(line))
			ok = n >= 1 && n <= 4094
		}
	case "vlan":
		ok = strings.HasPrefix(line, "name ") && vlanNameText.MatchString(strings.TrimPrefix(line, "name "))
	}
	if !ok {
		return fmt.Errorf("%w: hp1910 cli: %q is not an allowed command in %s view", safety.ErrMutationBlocked, line, view)
	}
	return nil
}

// isDisplay reports whether an allowed line only reads.
func isDisplay(line string) bool { return strings.HasPrefix(line, "display ") }

// session is one login: unlocked, with the view it is in.
type session struct {
	sh   *shell
	view string
	base string // the system view's prompt without its closing bracket
	want *regexp.Regexp
	sent bool // a line that changes configuration has been sent
}

// blocked marks an error as "nothing was changed" unless a change was sent.
func (s *session) blocked(err error) error {
	if err == nil || s.sent || errors.Is(err, safety.ErrMutationBlocked) {
		return err
	}
	return fmt.Errorf("%w: %v", safety.ErrMutationBlocked, err)
}

// with logs in, opens the full command line, runs fn and disconnects.
func (c *CLI) with(ctx context.Context, fn func(*session) error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %v", safety.ErrMutationBlocked, err)
	}
	sh, err := c.open(ctx)
	if err != nil {
		return fmt.Errorf("%w: %v", safety.ErrMutationBlocked, err)
	}
	defer sh.close()
	if !c.o.NoUnlock {
		if err := sh.unlock(ctx, c.o.UnlockCommand, c.o.UnlockPassword); err != nil {
			return fmt.Errorf("%w: %v", safety.ErrMutationBlocked, err)
		}
	}
	s := &session{sh: sh, view: "user", want: userPrompt}
	return s.blocked(fn(s))
}

// run sends one allowlisted line in the current view and returns its output.
// The prompt afterwards must be the current view's.
func (s *session) run(ctx context.Context, line string) (string, error) {
	if err := checkLine(s.view, line); err != nil {
		return "", err
	}
	if s.view != "user" && !isDisplay(line) {
		s.sent = true
	}
	out, last, err := s.sh.exchange(ctx, line)
	if err != nil {
		return "", err
	}
	if !s.want.MatchString(last) {
		return "", fmt.Errorf("hp1910 cli: after %q the switch shows prompt %q, which is not the expected view", line, last)
	}
	return out, nil
}

// enter sends a line that changes view and checks the new prompt before
// anything else is sent. It never counts as a change.
func (s *session) enter(ctx context.Context, line, view string, want *regexp.Regexp) error {
	if err := checkLine(s.view, line); err != nil {
		return err
	}
	_, last, err := s.sh.exchange(ctx, line)
	if err != nil {
		return err
	}
	if !want.MatchString(last) {
		return fmt.Errorf("hp1910 cli: after %q the switch shows prompt %q, which is not the expected view", line, last)
	}
	if view == "system" {
		s.base = strings.TrimSuffix(last, "]")
	}
	s.view, s.want = view, want
	return nil
}

func (s *session) system(ctx context.Context) error {
	return s.enter(ctx, "system-view", "system", systemPrompt)
}

// iface enters a port's interface view: the prompt must be the system prompt
// with exactly that port's name.
func (s *session) iface(ctx context.Context, port string) error {
	if err := s.system(ctx); err != nil {
		return err
	}
	return s.enter(ctx, "interface "+port, "interface", regexp.MustCompile(`^`+regexp.QuoteMeta(s.base+"-"+port+"]")+`$`))
}

// Configure sends configuration lines for one port, in order, in one login.
// Every line is checked against the allowlist before a connection is opened.
// An error wraps safety.ErrMutationBlocked when no change was sent.
func (c *CLI) Configure(ctx context.Context, port string, lines ...string) error {
	if err := checkLine("system", "interface "+port); err != nil {
		return err
	}
	if len(lines) == 0 {
		return fmt.Errorf("%w: hp1910 cli: nothing to send", safety.ErrMutationBlocked)
	}
	for _, l := range lines {
		if err := checkLine("interface", l); err != nil {
			return err
		}
		if isDisplay(l) {
			return fmt.Errorf("%w: hp1910 cli: %q is not a configuration line", safety.ErrMutationBlocked, l)
		}
	}
	return c.with(ctx, func(s *session) error {
		if err := s.iface(ctx, port); err != nil {
			return err
		}
		for _, l := range lines {
			if _, err := s.run(ctx, l); err != nil {
				return err
			}
		}
		return nil
	})
}

// ReadPortConfig reads one port's stored configuration ("display this" in
// its interface view). It changes nothing.
func (c *CLI) ReadPortConfig(ctx context.Context, port string) (PortConfig, error) {
	if err := checkLine("system", "interface "+port); err != nil {
		return PortConfig{}, err
	}
	var cfg PortConfig
	err := c.with(ctx, func(s *session) error {
		if err := s.iface(ctx, port); err != nil {
			return err
		}
		out, err := s.run(ctx, "display this")
		if err != nil {
			return err
		}
		cfg, err = parsePortConfig(port, out)
		return err
	})
	return cfg, err
}

// CreateVLAN creates a VLAN and names it; DeleteVLAN removes one.
func (c *CLI) CreateVLAN(ctx context.Context, id int, name string) error {
	line, nameLine := "vlan "+strconv.Itoa(id), "name "+name
	if err := errors.Join(checkLine("system", line), checkLine("vlan", nameLine)); err != nil {
		return fmt.Errorf("%w: %v", safety.ErrMutationBlocked, err)
	}
	return c.with(ctx, func(s *session) error {
		if err := s.system(ctx); err != nil {
			return err
		}
		s.sent = true // "vlan N" creates the VLAN as it enters its view
		if err := s.enter(ctx, line, "vlan", regexp.MustCompile(`^`+regexp.QuoteMeta(s.base+"-vlan"+strconv.Itoa(id)+"]")+`$`)); err != nil {
			return err
		}
		_, err := s.run(ctx, nameLine)
		return err
	})
}

func (c *CLI) DeleteVLAN(ctx context.Context, id int) error {
	line := "undo vlan " + strconv.Itoa(id)
	if err := checkLine("system", line); err != nil {
		return err
	}
	return c.with(ctx, func(s *session) error {
		if err := s.system(ctx); err != nil {
			return err
		}
		s.sent = true
		_, err := s.run(ctx, line)
		return err
	})
}

// Health reads CPU, memory and, for the named ports, PoE measurements, all
// with display commands in user view. It changes nothing.
func (c *CLI) Health(ctx context.Context, poePorts []string) (Health, error) {
	for _, p := range poePorts {
		if err := checkLine("user", "display poe interface "+p); err != nil {
			return Health{}, err
		}
	}
	h := Health{PoE: map[string]PoEReading{}}
	err := c.with(ctx, func(s *session) error {
		out, err := s.run(ctx, "display cpu-usage")
		if err != nil {
			return err
		}
		if h.CPUPct, err = parseCPUUsage(out); err != nil {
			return err
		}
		if out, err = s.run(ctx, "display memory"); err != nil {
			return err
		}
		if h.MemPct, err = parseMemory(out); err != nil {
			return err
		}
		for _, p := range poePorts {
			if out, err = s.run(ctx, "display poe interface "+p); err != nil {
				return err
			}
			r, err := parsePoEInterface(out)
			if err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
			h.PoE[p] = r
		}
		return nil
	})
	if err != nil {
		return Health{}, err
	}
	return h, nil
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

// exchange sends one line and returns the output before the next prompt, and
// that prompt. A reply with an error marker is an error. The caller has
// already checked the line against the allowlist.
func (s *shell) exchange(ctx context.Context, line string) (out, prompt string, err error) {
	if err := s.send(line); err != nil {
		return "", "", err
	}
	out, last, err := s.expect(ctx, userPrompt, systemPrompt)
	if err != nil {
		return "", "", err
	}
	// the switch echoes what was typed: drop that first line
	if i := strings.IndexByte(out, '\n'); i >= 0 && strings.Contains(out[:i], line) {
		out = out[i+1:]
	}
	for _, l := range strings.Split(out, "\n") {
		// an error from the command line is assumed to be a line starting with
		// "%" or a "^" marking the position; not confirmed on a 1910
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "%") || l == "^" {
			return "", "", fmt.Errorf("hp1910 cli: the switch refused %q: %s", line, l)
		}
	}
	return out, last, nil
}
