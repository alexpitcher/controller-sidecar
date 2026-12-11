// Package junos reads (and, behind the write guard, changes) a Junos switch
// directly, over NETCONF on SSH (docs/38).
//
// Built from Juniper's documentation, Juniper's YANG modules and Python
// library, and other people's recordings (docs/SOURCES.md 67 to 76).
package junos

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// Options configure the NETCONF transport.
type Options struct {
	// Address is host or host:port (port 830, the NETCONF port, when omitted).
	Address            string
	Username, Password string
	// HostKeySHA256 is the device's SSH host key fingerprint in the form
	// ssh-keygen -lf prints ("SHA256:..."). A different key ends the
	// connection before the password is sent.
	HostKeySHA256 string
	// Timeout bounds the connection and each wait for a reply (30s when zero).
	Timeout time.Duration
}

// Client is one device's NETCONF transport. Its read path (Get) can send only
// operational get-* requests; configuration requests exist only inside
// Configure (write.go), which checks every statement first.
type Client struct {
	o Options

	mu sync.Mutex
	s  *session // the read session, kept between polls
	// keyAlgos are the host key algorithms the pinned key was found under
	// (nil: the library's own order, or not yet known).
	keyAlgos []string
	// sessions counts the sessions opened, for tests and logs.
	sessions int
}

const (
	frameEnd      = "]]>]]>"
	maxReplyBytes = 64 << 20
	defaultPort   = "830"
	helloMessage  = `<?xml version="1.0" encoding="UTF-8"?><hello xmlns="urn:ietf:params:xml:ns:netconf:base:1.0"><capabilities><capability>urn:ietf:params:netconf:base:1.0</capability></capabilities></hello>`
)

// NewClient checks the options; nothing is contacted until the first request.
func NewClient(o Options) (*Client, error) {
	var missing []string
	for _, kv := range [][2]string{{"address", o.Address}, {"username", o.Username}, {"password", o.Password}, {"host key fingerprint (host_key_sha256)", o.HostKeySHA256}} {
		if strings.TrimSpace(kv[1]) == "" {
			missing = append(missing, kv[0])
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("junos: missing %s", strings.Join(missing, ", "))
	}
	if !strings.HasPrefix(o.HostKeySHA256, "SHA256:") {
		return nil, errors.New(`junos: the host key fingerprint must be in the "SHA256:..." form ssh-keygen -lf prints`)
	}
	if _, _, err := net.SplitHostPort(o.Address); err != nil {
		o.Address = net.JoinHostPort(o.Address, defaultPort)
	}
	if o.Timeout <= 0 {
		o.Timeout = 30 * time.Second
	}
	return &Client{o: o}, nil
}

// RPCError is the device's own refusal of a request (<rpc-error>).
type RPCError struct {
	RPC      string
	Severity string
	Tag      string
	Message  string
}

func (e *RPCError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = e.Tag
	}
	if msg == "" {
		msg = "no message"
	}
	return fmt.Sprintf("junos: the device refused %s: %s", e.RPC, msg)
}

// authError matches connector.ErrAuth.
type authError struct{ err error }

func (e *authError) Error() string        { return "junos: the device refused the login: " + e.err.Error() }
func (e *authError) Unwrap() error        { return e.err }
func (e *authError) Is(target error) bool { return target == connector.ErrAuth }

// session is one NETCONF session on one SSH connection.
type session struct {
	client  *ssh.Client
	sess    *ssh.Session
	in      io.WriteCloser
	frames  chan []byte
	readErr error // set before frames is closed
	id      string
	msg     int
	timeout time.Duration
	dead    bool
}

// errHostKey: the device proved a host key that is not the pinned one.
var errHostKey = errors.New("junos: host key mismatch")

// hostKeyError carries the fingerprint the device offered (a public value),
// so that the operator can compare it with the device's own.
type hostKeyError struct{ got string }

func (e *hostKeyError) Error() string {
	return "junos: the device's SSH host key is " + e.got + ", not the pinned one: refusing to connect"
}
func (e *hostKeyError) Is(target error) bool { return target == errHostKey }

// hostKeyFamilies are tried in turn when the key the device offers first is
// not the pinned one: a device has one host key per algorithm and offers the
// one the client asks for first, so the pinned fingerprint may be another
// algorithm's (seen in the lab: an ED25519 fingerprint was pinned and the
// ECDSA key was offered). Whatever the algorithm, the connection goes on only
// when the device proves the key with the pinned fingerprint, and the
// password is sent only after that.
var hostKeyFamilies = [][]string{
	{ssh.KeyAlgoED25519},
	{ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521},
	{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA},
}

func (c *Client) dial(ctx context.Context) (*session, error) {
	c.mu.Lock()
	algos := c.keyAlgos
	c.mu.Unlock()
	s, err := c.dialWith(ctx, algos)
	if !errors.Is(err, errHostKey) {
		return s, err
	}
	first := err
	for _, fam := range hostKeyFamilies {
		s, err := c.dialWith(ctx, fam)
		if err == nil {
			c.mu.Lock()
			c.keyAlgos = fam
			c.mu.Unlock()
			return s, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// another mismatch, or the device has no key of this algorithm: try
		// the next. Anything else (a refused login, a broken connection) is
		// the answer: the pinned key was found.
		if !errors.Is(err, errHostKey) && !strings.Contains(err.Error(), "no common algorithm") {
			return nil, err
		}
	}
	return nil, first
}

func (c *Client) dialWith(ctx context.Context, algos []string) (*session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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
				return &hostKeyError{got: got}
			}
			return nil
		},
		HostKeyAlgorithms: algos,
		Timeout:           c.o.Timeout,
	}
	d := net.Dialer{Timeout: c.o.Timeout}
	conn, err := d.DialContext(ctx, "tcp", c.o.Address)
	if err != nil {
		return nil, fmt.Errorf("junos: %w", err)
	}
	_ = conn.SetDeadline(time.Now().Add(c.o.Timeout))
	cc, chans, reqs, err := ssh.NewClientConn(conn, c.o.Address, cfg)
	if err != nil {
		conn.Close()
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, &authError{err: errors.New("ssh: no authentication method was accepted")}
		}
		var hk *hostKeyError
		if errors.As(err, &hk) {
			return nil, hk
		}
		return nil, fmt.Errorf("junos: ssh: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	client := ssh.NewClient(cc, chans, reqs)
	sess, err := client.NewSession()
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("junos: ssh session: %w", err)
	}
	stdout, err1 := sess.StdoutPipe()
	stdin, err2 := sess.StdinPipe()
	if err := errors.Join(err1, err2); err != nil {
		client.Close()
		return nil, fmt.Errorf("junos: ssh pipes: %w", err)
	}
	if err := sess.RequestSubsystem("netconf"); err != nil {
		client.Close()
		return nil, fmt.Errorf("junos: the device did not open the netconf subsystem (is \"system services netconf ssh\" configured?): %w", err)
	}
	s := &session{client: client, sess: sess, in: stdin, frames: make(chan []byte, 4), timeout: c.o.Timeout}
	go s.read(stdout)
	c.mu.Lock()
	c.sessions++
	c.mu.Unlock()
	// The client's hello does not wait for the device's.
	if _, err := io.WriteString(stdin, helloMessage+frameEnd+"\n"); err != nil {
		s.close()
		return nil, fmt.Errorf("junos: hello: %w", err)
	}
	frame, err := s.next(ctx)
	if err != nil {
		s.close()
		return nil, fmt.Errorf("junos: waiting for the device's hello: %w", err)
	}
	hello, err := parseXML(frame)
	if err != nil || hello.Name != "hello" {
		s.close()
		return nil, errors.New("junos: the device's first message is not a NETCONF hello")
	}
	s.id = hello.text("session-id")
	return s, nil
}

// read splits the device's output into messages at the NETCONF 1.0 marker.
func (s *session) read(r io.Reader) {
	defer close(s.frames)
	var buf []byte
	chunk := make([]byte, 32<<10)
	for {
		n, err := r.Read(chunk)
		buf = append(buf, chunk[:n]...)
		for {
			i := bytes.Index(buf, []byte(frameEnd))
			if i < 0 {
				break
			}
			frame := append([]byte(nil), buf[:i]...)
			buf = buf[i+len(frameEnd):]
			s.frames <- frame
		}
		if len(buf) > maxReplyBytes {
			s.readErr = errors.New("junos: a reply is larger than this connector reads")
			return
		}
		if err != nil {
			s.readErr = errors.New("junos: the device closed the session")
			return
		}
	}
}

func (s *session) next(ctx context.Context) ([]byte, error) {
	t := time.NewTimer(s.timeout)
	defer t.Stop()
	select {
	case f, ok := <-s.frames:
		if !ok {
			s.dead = true
			if s.readErr != nil {
				return nil, s.readErr
			}
			return nil, errors.New("junos: the device closed the session")
		}
		return f, nil
	case <-t.C:
		s.dead = true
		return nil, errors.New("junos: timed out waiting for the device")
	case <-ctx.Done():
		s.dead = true
		return nil, ctx.Err()
	}
}

func (s *session) close() {
	s.dead = true
	s.client.Close()
}

// rpcName is the element name of a request body ("" when it has none).
var rpcNameRE = regexp.MustCompile(`^<([a-z][a-z0-9-]*)[\s/>]`)

func rpcName(body string) string {
	if m := rpcNameRE.FindStringSubmatch(body); m != nil {
		return m[1]
	}
	return ""
}

// rpc sends one request and returns the <rpc-reply> element. An <rpc-error>
// whose severity is not "warning" is returned as *RPCError; the session stays
// usable. Any other error leaves the session dead.
func (s *session) rpc(ctx context.Context, body string) (*node, error) {
	if s.dead {
		return nil, errors.New("junos: the session is closed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.msg++
	id := strconv.Itoa(s.msg)
	if _, err := io.WriteString(s.in, `<rpc message-id="`+id+`">`+body+`</rpc>`+frameEnd+"\n"); err != nil {
		s.dead = true
		return nil, fmt.Errorf("junos: send: %w", err)
	}
	frame, err := s.next(ctx)
	if err != nil {
		return nil, err
	}
	reply, err := parseXML(frame)
	if err != nil {
		s.dead = true
		return nil, err
	}
	if reply.Name != "rpc-reply" {
		s.dead = true
		return nil, fmt.Errorf("junos: the device answered with <%s>, not <rpc-reply>", reply.Name)
	}
	if err := replyError(reply, rpcName(body)); err != nil {
		return nil, err
	}
	return reply, nil
}

// replyError is the device's refusal in a reply, if it holds one. A warning
// is not a refusal: a vJunos-switch answers the PoE request with a warning
// ("subsystem not running - not needed by configuration") and no data.
func replyError(reply *node, rpc string) error {
	for _, e := range reply.find("rpc-error") {
		sev := e.text("error-severity")
		if sev == "warning" {
			continue
		}
		return &RPCError{RPC: rpc, Severity: sev, Tag: e.text("error-tag"), Message: oneLine(e.text("error-message"))}
	}
	return nil
}

// oneLine keeps a device message to one bounded line.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// end closes the NETCONF session politely, then the connection.
func (s *session) end(ctx context.Context) {
	if !s.dead {
		c, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, _ = s.rpc(c, "<close-session/>")
		cancel()
	}
	s.close()
}

// Arg is one argument of an operational request: <Name>Value</Name>, or the
// empty element <Name/> when Value is "".
type Arg struct{ Name, Value string }

var (
	getRPC  = regexp.MustCompile(`^get-[a-z0-9]+(-[a-z0-9]+)*$`)
	argName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// errNotARead is returned before anything is sent.
var errNotARead = errors.New("junos: only get-* requests can be sent on the read path")

// Get sends one operational request and returns its reply. The request's name
// must start with "get-": that is the read-only guard, checked here so that no
// caller can send a configuration or "request" RPC through it. A broken
// session is reopened once.
func (c *Client) Get(ctx context.Context, name string, args ...Arg) (*node, error) {
	if !getRPC.MatchString(name) || name == "get-configuration" {
		return nil, fmt.Errorf("%w: %q", errNotARead, name)
	}
	var b strings.Builder
	b.WriteString("<" + name)
	if len(args) == 0 {
		b.WriteString("/>")
	} else {
		b.WriteString(">")
		for _, a := range args {
			if !argName.MatchString(a.Name) {
				return nil, fmt.Errorf("%w: argument %q", errNotARead, a.Name)
			}
			if a.Value == "" {
				b.WriteString("<" + a.Name + "/>")
			} else {
				b.WriteString("<" + a.Name + ">" + escape(a.Value) + "</" + a.Name + ">")
			}
		}
		b.WriteString("</" + name + ">")
	}
	return c.do(ctx, b.String())
}

// do sends one request on the kept session, reopening it once when a session
// left open since the last poll turns out to be closed.
func (c *Client) do(ctx context.Context, body string) (*node, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for attempt := 0; ; attempt++ {
		reused := c.s != nil && !c.s.dead
		if !reused {
			if c.s != nil {
				c.s.close()
				c.s = nil
			}
			c.mu.Unlock()
			s, err := c.dial(ctx)
			c.mu.Lock()
			if err != nil {
				return nil, err
			}
			c.s = s
		}
		reply, err := c.s.rpc(ctx, body)
		var re *RPCError
		if err == nil || errors.As(err, &re) || ctx.Err() != nil || !reused || attempt > 0 {
			if err != nil && !errors.As(err, &re) {
				c.s.close()
				c.s = nil
			}
			return reply, err
		}
		c.s.close()
		c.s = nil
	}
}

// Sessions is how many NETCONF sessions this client has opened.
func (c *Client) Sessions() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessions
}

// Close ends the read session. It is safe to call twice.
func (c *Client) Close(ctx context.Context) error {
	c.mu.Lock()
	s := c.s
	c.s = nil
	c.mu.Unlock()
	if s != nil {
		s.end(ctx)
	}
	return nil
}
