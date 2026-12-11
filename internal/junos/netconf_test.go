package junos

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/junos/junostest"
)

func TestOptionsAreCheckedBeforeAnyContact(t *testing.T) {
	ok := Options{Address: "192.0.2.1", Username: "u", Password: "p", HostKeySHA256: "SHA256:abc"}
	c, err := NewClient(ok)
	if err != nil || c.o.Address != "192.0.2.1:830" {
		t.Fatalf("%v %+v", err, c)
	}
	for name, edit := range map[string]func(*Options){
		"no address":  func(o *Options) { o.Address = "" },
		"no user":     func(o *Options) { o.Username = " " },
		"no password": func(o *Options) { o.Password = "" },
		"no host key": func(o *Options) { o.HostKeySHA256 = "" },
		"md5 key":     func(o *Options) { o.HostKeySHA256 = "MD5:aa:bb" },
	} {
		o := ok
		edit(&o)
		if _, err := NewClient(o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestAnotherHostKeyEndsTheConnectionBeforeTheLogin(t *testing.T) {
	f := junostest.New(t)
	other := junostest.New(t)
	c, err := NewClient(Options{Address: f.Addr(), Username: junostest.User, Password: junostest.Password, HostKeySHA256: other.HostKey(), Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Get(context.Background(), "get-software-information")
	if err == nil || !strings.Contains(err.Error(), "not the pinned one") {
		t.Fatalf("got %v", err)
	}
	if f.Sessions() != 0 {
		t.Fatal("a session was opened with an unknown host")
	}
	if strings.Contains(err.Error(), junostest.Password) {
		t.Fatal("the password is in the error")
	}
}

func TestARefusedLoginIsAnAuthErrorWithoutThePassword(t *testing.T) {
	f := junostest.New(t)
	const wrong = "wrong-password-value"
	c, err := NewClient(Options{Address: f.Addr(), Username: junostest.User, Password: wrong, HostKeySHA256: f.HostKey(), Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Get(context.Background(), "get-software-information")
	if !errors.Is(err, connector.ErrAuth) {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), wrong) || strings.Contains(err.Error(), f.HostKey()) {
		t.Fatalf("a secret is in the error: %v", err)
	}
}

func TestTheReadPathSendsOnlyGetRequests(t *testing.T) {
	f := junostest.New(t)
	c := clientFor(t, f)
	ctx := context.Background()
	for _, name := range []string{"lock-configuration", "load-configuration", "commit-configuration", "edit-config", "request-reboot", "request-package-add", "request-system-zeroize",
		"get-configuration", "clear-interfaces-statistics", "open-configuration", "command", "get", "get-", "get-x/><request-reboot", "GET-interface-information", "file-delete", "kill-session", ""} {
		if _, err := c.Get(ctx, name); !errors.Is(err, errNotARead) {
			t.Errorf("%q: %v", name, err)
		}
	}
	if _, err := c.Get(ctx, "get-interface-information", Arg{Name: "x><request-reboot/", Value: ""}); !errors.Is(err, errNotARead) {
		t.Errorf("argument name: %v", err)
	}
	if n := len(f.Requests()); n != 0 {
		t.Fatalf("%d request(s) reached the device: %v", n, f.Requests())
	}
	// an argument's value cannot carry markup
	if _, err := c.Get(ctx, "get-lldp-interface-neighbors", Arg{Name: "interface-device", Value: "ge-0/0/0</interface-device><x/>"}); err != nil {
		t.Fatal(err)
	}
	if got := f.Requests(); len(got) != 1 || got[0] != "get-lldp-interface-neighbors" {
		t.Fatalf("requests %v", got)
	}
}

func TestOneSessionIsKeptAndReopenedWhenItBreaks(t *testing.T) {
	f := junostest.New(t)
	r := readerFor(t, f)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := r.Fetch(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if f.Sessions() != 1 || r.C.Sessions() != 1 {
		t.Fatalf("%d sessions for three polls", f.Sessions())
	}
	// the device ends the session between polls: the next poll opens another
	r.C.mu.Lock()
	r.C.s.client.Close()
	r.C.mu.Unlock()
	if _, err := r.Fetch(ctx); err != nil {
		t.Fatalf("after the session broke: %v", err)
	}
	if f.Sessions() != 2 {
		t.Fatalf("%d sessions", f.Sessions())
	}
	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.Requests(); got[len(got)-1] != "close-session" {
		t.Fatalf("the session was not closed politely: last request %q", got[len(got)-1])
	}
}

func TestADeviceRefusalIsAnRPCErrorAndTheSessionSurvives(t *testing.T) {
	f := junostest.New(t)
	f.Set(func(s *junostest.State) {
		s.Refuse["get-system-uptime-information"] = "permission denied\nfor  this   user"
	})
	c := clientFor(t, f)
	_, err := c.Get(context.Background(), "get-system-uptime-information")
	var re *RPCError
	if !errors.As(err, &re) || re.Message != "permission denied for this user" || re.RPC != "get-system-uptime-information" {
		t.Fatalf("got %v", err)
	}
	if _, err := c.Get(context.Background(), "get-software-information"); err != nil || f.Sessions() != 1 {
		t.Fatalf("after a refusal: %v, %d sessions", err, f.Sessions())
	}
}

func TestNothingAnswersIsAnErrorWithinTheTimeout(t *testing.T) {
	c, err := NewClient(Options{Address: "127.0.0.1:1", Username: "u", Password: "p", HostKeySHA256: "SHA256:x", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := c.Get(context.Background(), "get-software-information"); err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("got %v after %v", err, time.Since(start))
	}
}

func TestXMLTreeIgnoresNamespacesAndTrims(t *testing.T) {
	n, err := parseXML([]byte(`<rpc-reply xmlns="urn:x" xmlns:junos="http://j"><a xmlns="http://other"><b junos:seconds="42">
 padded value
</b><b>two</b><c><b>inner</b></c></a></rpc-reply>`))
	if err != nil {
		t.Fatal(err)
	}
	a := n.first("a")
	if a.text("b") != "padded value" || a.at("b").Attr["seconds"] != "42" || len(a.kids("b")) != 2 || len(n.find("b")) != 3 {
		t.Fatalf("%+v", a)
	}
	var none *node
	if none.text("x") != "" || none.first("x") != nil || none.find("x") != nil || none.has("x") || none.kids("x") != nil {
		t.Fatal("nil must be safe")
	}
	if _, err := parseXML([]byte("not xml <")); err == nil {
		t.Fatal("garbage parsed")
	}
}

// What a vJunos-switch 24.4R2.23 sent in a hand-driven NETCONF session in the
// lab on 2026-12-11 (testdata/junos), through the same code that reads a
// session.
func TestRecordedNETCONFMessages(t *testing.T) {
	read := func(name string) *node {
		t.Helper()
		b, err := os.ReadFile("../../testdata/junos/vjunos-switch-24.4R2/" + name)
		if err != nil {
			t.Fatal(err)
		}
		frame, _, _ := strings.Cut(string(b), frameEnd)
		n, err := parseXML([]byte(frame))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	// the hello comes after two XML comments and carries a session id
	if h := read("netconf-hello.xml"); h.Name != "hello" || h.text("session-id") == "" || len(h.at("capabilities").kids("capability")) != 15 {
		t.Fatalf("hello: %+v", h)
	}
	// the PoE request on a switch without PoE: a warning, which is no refusal
	if err := replyError(read("netconf-get-poe-interface-information.xml"), "get-poe-interface-information"); err != nil {
		t.Fatalf("a warning was taken for a refusal: %v", err)
	}
	var re *RPCError
	if err := replyError(read("netconf-unknown-request.xml"), "get-no-such-rpc"); !errors.As(err, &re) || re.Message != "syntax error" || re.Tag != "operation-failed" {
		t.Fatalf("unknown request: %v", err)
	}
	// a read-only login asking for the lock: the wording Configure looks for
	if err := replyError(read("netconf-lock-refused.xml"), "lock-configuration"); !errors.As(err, &re) || !strings.Contains(strings.ToLower(re.Message), "permission") {
		t.Fatalf("lock refused: %v", err)
	}
}

// A device has one host key per algorithm. Whichever one is pinned, the
// connection is made with that key and with no other.
func TestThePinnedHostKeyIsFoundUnderAnyAlgorithm(t *testing.T) {
	f := junostest.New(t)
	if f.HostKey() == f.ECDSAHostKey() {
		t.Fatal("the fake needs two host keys")
	}
	for name, pin := range map[string]string{"ed25519": f.HostKey(), "ecdsa": f.ECDSAHostKey()} {
		c, err := NewClient(Options{Address: f.Addr(), Username: junostest.User, Password: junostest.Password, HostKeySHA256: pin, Timeout: 5 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ { // the second time through the remembered algorithm
			if _, err := c.Get(context.Background(), "get-software-information"); err != nil {
				t.Fatalf("%s pinned: %v", name, err)
			}
			c.Close(context.Background())
		}
	}
	before := f.Sessions()
	other := junostest.New(t)
	c, _ := NewClient(Options{Address: f.Addr(), Username: junostest.User, Password: junostest.Password, HostKeySHA256: other.HostKey(), Timeout: 5 * time.Second})
	_, err := c.Get(context.Background(), "get-software-information")
	if !errors.Is(err, errHostKey) || !strings.Contains(err.Error(), "not the pinned one") || f.Sessions() != before {
		t.Fatalf("a key of no algorithm matches: %v (%d new sessions)", err, f.Sessions()-before)
	}
}
