package emu

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

type spySink struct {
	mu     sync.Mutex
	bodies []string
}

func (s *spySink) Setstate(mac string, body []byte) {
	s.mu.Lock()
	s.bodies = append(s.bodies, string(body))
	s.mu.Unlock()
}
func (s *spySink) n() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.bodies) }

// Only setstate reaches the sink, and the device keeps what the controller
// provisioned (so a baseline can be read back).
func TestSetstateSinkAndProvisionedConfig(t *testing.T) {
	var replies = []string{`{"_type":"noop","interval":1}`, `{"_type":"setstate","cfgversion":"a1","port_overrides":[{"port_idx":5,"name":"Desk"}]}`, `{"_type":"noop","interval":1}`}
	var i int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reply := replies[i%len(replies)]
		if i < len(replies) {
			i++
		} else {
			reply = replies[2]
		}
		mu.Unlock()
		// pending device: default key
		in, _ := io.ReadAll(r.Body)
		pkt, err := inform.Decode(in, inform.DefaultKey)
		if err != nil {
			http.Error(w, "", 400)
			return
		}
		enc, _ := (&inform.Packet{MAC: pkt.MAC, Payload: []byte(reply)}).Encode(inform.DefaultKey)
		w.Write(enc)
	}))
	defer srv.Close()
	sink := &spySink{}
	spec := eavSpec()
	e := New(srv.URL+"/inform", WithInformInterval(10*time.Millisecond), WithSetstateSink(sink))
	if err := e.Add(spec); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.Start(ctx)
	defer e.Stop()
	deadline := time.Now().Add(3 * time.Second)
	for sink.n() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if sink.n() != 1 {
		t.Fatalf("exactly the one setstate must reach the sink, got %d: %v", sink.n(), sink.bodies)
	}
	if got := e.ProvisionedConfig(spec.MAC)["port_overrides"]; string(got) == "" {
		t.Fatalf("the device must hold the provisioned port_overrides: %q", got)
	}
}

type cfgSpy struct {
	spySink
	cfgs []string
}

func (c *cfgSpy) SystemCfg(mac, text string) {
	c.mu.Lock()
	c.cfgs = append(c.cfgs, text)
	c.mu.Unlock()
}

// Real controllers send configuration as setparam + system_cfg: a sink that
// implements SystemCfgSink gets the text; one that does not never sees it.
func TestSystemCfgReachesOnlySinksThatAskForIt(t *testing.T) {
	deliver := func(sink SetstateSink) {
		d := mustDevice(t, eavSpec())
		d.sink = sink
		d.deliverSetstate([]byte(`{"_type":"setparam","cfgversion":"1","system_cfg":"a=1\nb=2"}`))
		d.deliverSetstate([]byte(`{"_type":"setparam","cfgversion":"2","mgmt_cfg":"x=1"}`)) // no system_cfg
	}
	spy := &cfgSpy{}
	deliver(spy)
	if len(spy.cfgs) != 1 || spy.cfgs[0] != "a=1\nb=2" {
		t.Fatalf("%v", spy.cfgs)
	}
	plain := &spySink{}
	deliver(plain)
	if plain.n() != 0 {
		t.Fatal("a plain sink must not receive setparam text")
	}
}
