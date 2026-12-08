package emu

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/capture"
)

func TestRecorderKindsMatchCaptureDirections(t *testing.T) {
	if RecInform != capture.DirInform || RecReply != capture.DirReply || RecEvent != capture.DirEvent {
		t.Fatal("emu and capture must agree on exchange names")
	}
}

type spyRecorder struct {
	informs, replies, events [][]byte
}

func (s *spyRecorder) Record(mac, kind string, body []byte) {
	b := append([]byte(nil), body...)
	switch kind {
	case RecInform:
		s.informs = append(s.informs, b)
	case RecReply:
		s.replies = append(s.replies, b)
	case RecEvent:
		s.events = append(s.events, b)
	}
}

// A full adoption handshake against the controller stub, recorded by the REAL
// capture recorder: the resulting file must pass the share-check and contain
// none of the real values, yet still show the protocol exchange.
func TestHandshakeCaptureIsSafeToShare(t *testing.T) {
	var d *device
	fc := newFakeController(t, func() DeviceState { return d.State() })
	dir := filepath.Join(t.TempDir(), "cap")
	spec := eavSpec()
	san, _ := capture.NewSanitizer()
	rec, err := capture.NewRecorder(dir, san, map[string]string{spec.MAC: "switch"})
	if err != nil {
		t.Fatal(err)
	}
	e := New(fc.informURL(), WithInformInterval(15*time.Millisecond), WithRecorder(rec))
	if err := e.Add(spec); err != nil {
		t.Fatal(err)
	}
	d = e.devices[spec.MAC]
	fc.adoptCalled.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.Start(ctx)
	wctx, wc := context.WithTimeout(context.Background(), 3*time.Second)
	defer wc()
	if err := e.WaitState(wctx, spec.MAC, StateConnected); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	e.Stop()
	rec.Close()

	b, _ := os.ReadFile(rec.Path())
	text := string(b)
	for _, leak := range []string{spec.MAC, spec.IP, adoptKey} {
		if strings.Contains(text, leak) {
			t.Fatalf("the capture leaks %q:\n%s", leak, text)
		}
	}
	findings, n, err := capture.Check(dir)
	if err != nil || n != 1 || len(findings) != 0 {
		t.Fatalf("the capture must pass the share-check: %v %d %v", findings, n, err)
	}
	for _, want := range []string{`"dir":"device->controller"`, `"dir":"controller->device"`, `"cmd":"set-adopt"`, `"_type":"noop"`, `"port_table"`, `"model":"USWF001"`, `inform HTTP 200`, `"x_authkey":"<dropped>"`} {
		if !strings.Contains(text, want) {
			t.Errorf("capture should show %q", want)
		}
	}
	if strings.Count(text, `"device":"switch"`) < 5 {
		t.Error("devices are named by role")
	}
}

func TestRecorderSeesRawPayloadAndReply(t *testing.T) {
	var d *device
	fc := newFakeController(t, func() DeviceState { return d.State() })
	spy := &spyRecorder{}
	e := New(fc.informURL(), WithInformInterval(15*time.Millisecond), WithRecorder(spy))
	e.Add(eavSpec())
	d = e.devices[eavSpec().MAC]
	fc.adoptCalled.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.Start(ctx)
	wctx, wc := context.WithTimeout(context.Background(), 3*time.Second)
	defer wc()
	e.WaitState(wctx, eavSpec().MAC, StateConnected)
	e.Stop()
	if len(spy.informs) == 0 || len(spy.replies) == 0 || len(spy.events) == 0 {
		t.Fatalf("informs=%d replies=%d events=%d", len(spy.informs), len(spy.replies), len(spy.events))
	}
	// the hook receives the raw payload (the recorder is responsible for sanitizing)
	if !strings.Contains(string(spy.informs[len(spy.informs)-1]), `"x_authkey"`) {
		t.Error("the recorder interface gets the raw payload; sanitizing is the recorder's job")
	}
	// events are the already-redacted log lines: never the raw key
	for _, ev := range spy.events {
		if strings.Contains(string(ev), adoptKey) {
			t.Fatalf("an event carries the authkey: %s", ev)
		}
	}
}
