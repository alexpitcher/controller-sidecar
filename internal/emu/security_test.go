package emu

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

const dummyKey = "deadbeefdeadbeefdeadbeefdeadbeef" // a synthetic authkey: must never reach a log

// ---- findings 1: the adoption key must never reach logs ----

func TestMgmtCfgAuthkeyNeverLogged(t *testing.T) {
	buf := captureLog(t)
	d, err := newDevice(eavSpec(), "http://10.0.0.5:8080/inform")
	if err != nil {
		t.Fatal(err)
	}
	mgmt := "mgmt.authkey=" + dummyKey + "\\nauthkey=" + dummyKey + "\\ncfgversion=abc123\\nuse_aes_gcm=true\\nusername=admin\\npassword=hunter22\\nstray line"
	d.applyResponse([]byte(`{"_type":"setparam","mgmt_cfg":"` + mgmt + `"}`))

	out := buf.String()
	if strings.Contains(out, dummyKey) || strings.Contains(out, "hunter22") {
		t.Fatalf("a credential from mgmt_cfg reached the log:\n%s", out)
	}
	for _, want := range []string{"cfgversion=abc123", "use_aes_gcm=true", "authkey=<redacted>", "password=<redacted>", "malformed"} {
		if !strings.Contains(out, want) {
			t.Errorf("log should summarize safely, missing %q:\n%s", want, out)
		}
	}
	// the dedup memory must not hold the raw text either
	d.mu.Lock()
	last := d.lastMgmt
	d.mu.Unlock()
	if strings.Contains(last, dummyKey) {
		t.Fatalf("the raw key is retained in lastMgmt: %q", last)
	}
	// the key still works: redaction is for logs only
	if !d.session.Adopted() || d.session.AuthKey() != dummyKey {
		t.Fatal("the authkey must still be adopted from mgmt_cfg")
	}
}

func TestErrorBodiesAreRedactedBoundedAndSanitized(t *testing.T) {
	buf := captureLog(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, `{"error":"bad","authkey":"`+dummyKey+`","token":"abcdef123456"}`+"\x1b[2J "+strings.Repeat("x", 5000))
	}))
	defer srv.Close()
	d, _ := newDevice(eavSpec(), srv.URL+"/inform")
	d.informOnce(context.Background())
	out := buf.String()
	if strings.Contains(out, dummyKey) || strings.Contains(out, "abcdef123456") {
		t.Fatalf("a credential from a response body reached the log:\n%s", out)
	}
	if strings.Contains(out, "\x1b") {
		t.Error("control characters must be stripped from logged controller text")
	}
	if len(out) > 600 {
		t.Errorf("controller text must be bounded, log line is %d bytes", len(out))
	}
	if !strings.Contains(out, "truncated") || !strings.Contains(out, "<redacted>") {
		t.Errorf("expected truncation and redaction markers:\n%s", out)
	}
}

func TestRedactHelpers(t *testing.T) {
	if got := redactMgmtCfg("cfgversion=1\nfoo=bar"); got != "cfgversion=1 foo=<redacted>" {
		t.Errorf("%q", got)
	}
	for _, in := range []string{`{"key":"abc"}`, "Authorization: Token=zzzz", dummyKey, "password: p4ss"} {
		if out := sanitizeLog(in, 100); strings.Contains(out, "abc\"") || strings.Contains(out, "zzzz") || strings.Contains(out, dummyKey) || strings.Contains(out, "p4ss") {
			t.Errorf("sanitizeLog(%q) = %q", in, out)
		}
	}
	if sanitizeLog("plain text", 100) != "plain text" {
		t.Error("harmless text must pass unchanged")
	}
}

// ---- finding 2: redirects and other listeners must receive nothing ----

type counter struct {
	srv  *httptest.Server
	hits atomic.Int64
}

func newCounter(t *testing.T, h http.HandlerFunc) *counter {
	t.Helper()
	c := &counter{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.hits.Add(1)
		if h != nil {
			h(w, r)
		}
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func TestRedirectsAreNeverFollowed(t *testing.T) {
	for _, code := range []int{301, 302, 303, 307, 308} {
		target := newCounter(t, nil) // must stay at zero
		ctl := newCounter(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.srv.URL+"/inform", code)
		})
		buf := captureLog(t)
		d, _ := newDevice(eavSpec(), ctl.srv.URL+"/inform")
		d.informOnce(context.Background())
		if target.hits.Load() != 0 {
			t.Fatalf("HTTP %d: the redirect target received %d inform(s)", code, target.hits.Load())
		}
		if ctl.hits.Load() != 1 {
			t.Errorf("HTTP %d: controller hit %d times", code, ctl.hits.Load())
		}
		if !strings.Contains(buf.String(), "REDIRECT REFUSED") {
			t.Errorf("HTTP %d: refusal not logged:\n%s", code, buf.String())
		}
		if strings.Contains(buf.String(), target.srv.URL) {
			t.Errorf("the redirect target must not be logged")
		}
	}
}

// After adoption the controller tries to move the device to another listener
// on the SAME host (different port): the other listener gets zero informs.
func TestOtherPortTargetReceivesZeroInformsAfterAdoption(t *testing.T) {
	other := newCounter(t, nil)
	var ctl *counter
	ctl = newCounter(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		pkt, err := inform.Decode(body, inform.DefaultKey)
		key, reply := adoptKey, `{"_type":"noop"}`
		if err == nil { // default key: adopt, pointing at the other listener
			key = inform.DefaultKey
			reply = `{"_type":"cmd","cmd":"set-adopt","key":"` + adoptKey + `","uri":"` + other.srv.URL + `/inform"}`
		} else if pkt, err = inform.Decode(body, adoptKey); err != nil {
			http.Error(w, "bad", 400)
			return
		}
		enc, _ := (&inform.Packet{MAC: pkt.MAC, Payload: []byte(reply)}).Encode(key)
		w.Write(enc)
	})
	e := New(ctl.srv.URL+"/inform", WithInformInterval(15*time.Millisecond))
	if err := e.Add(eavSpec()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := e.Start(ctx); err != nil {
		t.Fatal(err)
	}
	wctx, wc := context.WithTimeout(context.Background(), 3*time.Second)
	defer wc()
	if err := e.WaitState(wctx, eavSpec().MAC, StateConnected); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // several more informs after adoption
	e.Stop()
	if n := other.hits.Load(); n != 0 {
		t.Fatalf("another listener on the same host received %d inform(s): a controller-issued URL change must be exact", n)
	}
	if ctl.hits.Load() < 5 {
		t.Errorf("the device must keep informing the configured controller (%d hits)", ctl.hits.Load())
	}
}

func TestInformClientHasNoRedirectsNoProxyAndTimeouts(t *testing.T) {
	if informClient.CheckRedirect == nil {
		t.Fatal("the inform client must refuse redirects")
	}
	if err := informClient.CheckRedirect(nil, nil); err != http.ErrUseLastResponse {
		t.Fatalf("CheckRedirect must return http.ErrUseLastResponse, got %v", err)
	}
	tr, ok := informClient.Transport.(*http.Transport)
	if !ok || tr.Proxy != nil {
		t.Fatal("environment proxies must be ignored for informs")
	}
	if informClient.Timeout <= 0 || tr.ResponseHeaderTimeout <= 0 || tr.TLSHandshakeTimeout <= 0 {
		t.Fatal("timeouts must be set")
	}
}
