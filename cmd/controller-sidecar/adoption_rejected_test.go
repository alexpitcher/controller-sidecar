package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/inform"
	"github.com/alexpitcher/controller-sidecar/internal/statestore"
)

// Issues #9 and #8 together: a persona forgotten while the service was stopped
// gives up its key by itself (emu), and to managed mode the adoption that
// follows is a new one: nothing is acted on while it is unadopted, and what the
// controller sends afterwards is a new baseline.
func TestAPersonaForgottenWhileStoppedIsANewAdoptionToManagedMode(t *testing.T) {
	// A controller that accepts one key: a default-key inform is answered 404
	// until Adopt is clicked and then with set-adopt, an inform under the
	// current key with a noop, anything else with HTTP 400.
	var key atomic.Value
	var adopt atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		k := key.Load().(string)
		reply, with := `{"_type":"noop","interval":1}`, k
		pkt, err := inform.Decode(body, inform.DefaultKey)
		switch {
		case err == nil && !adopt.Load():
			http.NotFound(w, r)
			return
		case err == nil:
			reply, with = `{"_type":"cmd","cmd":"set-adopt","key":"`+k+`"}`, inform.DefaultKey
		default:
			if pkt, err = inform.Decode(body, k); err != nil {
				http.Error(w, "undecryptable", http.StatusBadRequest)
				return
			}
		}
		enc, _ := (&inform.Packet{MAC: pkt.MAC, Payload: []byte(reply)}).Encode(with)
		w.Write(enc)
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	store, err := statestore.NewFileStore(stateDir + "/adoption")
	if err != nil {
		t.Fatal(err)
	}
	const mac = "02:00:00:aa:00:09"
	start := func() (*emu.Emu, func()) {
		t.Helper()
		e := emu.New(srv.URL+"/inform", emu.WithInformInterval(10*time.Millisecond),
			emu.WithStateStore(store), emu.WithKeyRejectedReset(4, 30*time.Millisecond))
		if err := e.Add(emu.DeviceSpec{MAC: mac, Model: "USXG24", IP: "192.0.2.9"}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		if err := e.Start(ctx); err != nil {
			t.Fatal(err)
		}
		return e, func() { cancel(); e.Stop() }
	}
	wait := func(e *emu.Emu, want emu.DeviceState) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := e.WaitState(ctx, mac, want); err != nil {
			t.Fatalf("waiting for %v: %v", want, err)
		}
	}

	key.Store("aa03d5cfcc0d08eaf66e1cb798b07522")
	adopt.Store(true)
	e, stop := start()
	wait(e, emu.StateConnected)
	b := newAdoptionBinding(e, mac, stateDir, "switch")
	b.check()
	if ok, reset := b.check(); !ok || reset {
		t.Fatal("the first adoption is the one remembered")
	}
	stop()

	// forgotten while stopped: the controller no longer accepts the old key
	key.Store("00112233445566778899aabbccddeeff")
	adopt.Store(false)
	e, stop = start()
	defer stop()
	b = newAdoptionBinding(e, mac, stateDir, "switch")
	wait(e, emu.StatePending)
	if ok, _ := b.check(); ok {
		t.Fatal("back to unadopted: nothing the controller sends is acted on")
	}
	adopt.Store(true)
	wait(e, emu.StateConnected)
	if ok, reset := b.check(); !ok || !reset {
		t.Fatalf("the adoption after the recovery is a new one (new baseline, nothing written): ok=%v reset=%v", ok, reset)
	}
	if ok, reset := b.check(); !ok || reset {
		t.Fatal("and from then on it is the one remembered")
	}
}
