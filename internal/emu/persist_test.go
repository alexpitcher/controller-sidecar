package emu

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

// memStore is an in-memory StateStore that records how it was used.
type memStore struct {
	mu      sync.Mutex
	m       map[string]inform.SessionState
	saves   int
	deletes int
	loadErr error
	saveErr error
}

func newMem() *memStore { return &memStore{m: map[string]inform.SessionState{}} }

func (s *memStore) Load(mac string) (inform.SessionState, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadErr != nil {
		return inform.SessionState{}, false, s.loadErr
	}
	v, ok := s.m[mac]
	return v, ok, nil
}
func (s *memStore) Save(mac string, st inform.SessionState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveErr != nil {
		return s.saveErr
	}
	s.saves++
	s.m[mac] = st
	return nil
}
func (s *memStore) Delete(mac string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deletes++
	delete(s.m, mac)
	return nil
}
func (s *memStore) get(mac string) (inform.SessionState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[mac]
	return v, ok
}

func connect(t *testing.T, fc *fakeController, store StateStore) *Emu {
	t.Helper()
	e := New(fc.informURL(), WithInformInterval(15*time.Millisecond), WithStateStore(store))
	if err := e.Add(eavSpec()); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestAdoptionIsPersistedAndSurvivesRestartWithoutReAdopting(t *testing.T) {
	store := newMem()
	mac := eavSpec().MAC

	// first life: adopt
	var d1 *device
	fc1 := newFakeController(t, func() DeviceState { return d1.State() })
	e1 := connect(t, fc1, store)
	d1 = e1.devices[mac]
	fc1.adoptCalled.Store(true)
	ctx1, cancel1 := context.WithCancel(context.Background())
	if err := e1.Start(ctx1); err != nil {
		t.Fatal(err)
	}
	wctx, wc := context.WithTimeout(context.Background(), 3*time.Second)
	if err := e1.WaitState(wctx, mac, StateConnected); err != nil {
		t.Fatal(err)
	}
	wc()
	cancel1()
	e1.Stop()

	st, ok := store.get(mac)
	if !ok || !st.Adopted || st.Key != adoptKey {
		t.Fatalf("adoption must be persisted with the adopted key: %+v ok=%v", st, ok)
	}
	if store.saves != 1 {
		t.Errorf("an unchanged state must not be rewritten every inform: %d saves", store.saves)
	}

	// restart: a brand new process image, same identity, same store, a
	// controller that has never seen this process
	fc2 := newFakeController(t, nil)
	fc2.adoptCalled.Store(true)
	e2 := connect(t, fc2, store)
	if got, _ := e2.State(mac); got != StateAdopting {
		t.Fatalf("a restored adopted device starts ADOPTING (informing on the adopted key), got %v", got)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	if err := e2.Start(ctx2); err != nil {
		t.Fatal(err)
	}
	wctx, wc = context.WithTimeout(context.Background(), 3*time.Second)
	defer wc()
	if err := e2.WaitState(wctx, mac, StateConnected); err != nil {
		t.Fatal(err)
	}
	if fc2.sawDefault.Load() {
		t.Fatal("after a restart the controller must NEVER see a default-key inform: that would be a duplicate device")
	}
	if !fc2.sawAdopted.Load() {
		t.Fatal("the restored device must inform with the adopted key")
	}
	e2.Stop()
}

func TestFactoryResetDeletesPersistedState(t *testing.T) {
	store := newMem()
	e := New("http://10.0.0.5:8080/inform", WithStateStore(store))
	if err := e.Add(eavSpec()); err != nil {
		t.Fatal(err)
	}
	d := e.devices[eavSpec().MAC]
	d.applyResponse([]byte(`{"_type":"cmd","cmd":"set-adopt","key":"00112233445566778899aabbccddeeff","uri":"http://10.0.0.5:8080/inform"}`))
	if _, ok := store.get(eavSpec().MAC); !ok {
		t.Fatal("set-adopt must be persisted")
	}
	d.applyResponse([]byte(`{"_type":"cmd","cmd":"setdefault"}`))
	if _, ok := store.get(eavSpec().MAC); ok || store.deletes != 1 {
		t.Fatalf("a controller factory reset must delete the state (deletes=%d)", store.deletes)
	}
	// and a restart now comes back pending
	e2 := New("http://10.0.0.5:8080/inform", WithStateStore(store))
	e2.Add(eavSpec())
	if got, _ := e2.State(eavSpec().MAC); got != StatePending {
		t.Fatalf("state after reset+restart = %v", got)
	}
}

func TestChangedConfigIsPersisted(t *testing.T) {
	store := newMem()
	e := New("http://10.0.0.5:8080/inform", WithStateStore(store))
	e.Add(eavSpec())
	d := e.devices[eavSpec().MAC]
	d.applyResponse([]byte(`{"_type":"cmd","cmd":"set-adopt","key":"00112233445566778899aabbccddeeff"}`))
	d.applyResponse([]byte(`{"_type":"setparam","mgmt_cfg":"cfgversion=zzz\nuse_aes_gcm=true"}`))
	st, _ := store.get(eavSpec().MAC)
	if st.Cfgversion != "zzz" || !st.UseAESGCM {
		t.Fatalf("cfgversion and GCM negotiation must persist: %+v", st)
	}
	d.applyResponse([]byte(`{"_type":"noop"}`))
	if store.saves != 2 {
		t.Errorf("noop changes nothing: saves=%d, want 2", store.saves)
	}
}

func TestCorruptStateFailsClosed(t *testing.T) {
	store := newMem()
	store.loadErr = errors.New("statestore: corrupt")
	e := New("http://10.0.0.5:8080/inform", WithStateStore(store))
	if err := e.Add(eavSpec()); err == nil {
		t.Fatal("an unreadable state file must fail Add, not silently become a fresh (duplicate) device")
	}
}

func TestSavedURLIsNeverAppliedSoConfigWins(t *testing.T) {
	store := newMem()
	store.m[eavSpec().MAC] = inform.SessionState{Key: "00112233445566778899aabbccddeeff", Adopted: true, InformURL: "http://192.0.2.99:8080/inform"}
	e := New("http://10.0.0.5:8080/inform", WithStateStore(store))
	if err := e.Add(eavSpec()); err != nil {
		t.Fatal(err)
	}
	d := e.devices[eavSpec().MAC]
	if got := d.session.InformURL(); got != "http://10.0.0.5:8080/inform" {
		t.Fatalf("the configured controller must win over a saved URL (stale or tampered): %s", got)
	}
	if !d.session.Adopted() {
		t.Fatal("adoption itself is still restored")
	}
}

func TestSaveFailureNeverStopsTheDevice(t *testing.T) {
	store := newMem()
	store.saveErr = errors.New("disk full")
	buf := captureLog(t)
	e := New("http://10.0.0.5:8080/inform", WithStateStore(store))
	e.Add(eavSpec())
	d := e.devices[eavSpec().MAC]
	d.applyResponse([]byte(`{"_type":"cmd","cmd":"set-adopt","key":"00112233445566778899aabbccddeeff"}`))
	if !d.session.Adopted() {
		t.Fatal("the device must carry on adopted")
	}
	out := buf.String()
	if !containsAll(out, "could not persist", "disk full") {
		t.Errorf("failure must be logged: %s", out)
	}
	if containsAll(out, "00112233445566778899aabbccddeeff") {
		t.Error("the authkey must never be logged")
	}
	// the next change retries the save
	store.saveErr = nil
	d.applyResponse([]byte(`{"_type":"setparam","mgmt_cfg":"cfgversion=q"}`))
	if _, ok := store.get(eavSpec().MAC); !ok {
		t.Fatal("a later change must retry persisting")
	}
}

func containsAll(s string, subs ...string) bool {
	for _, x := range subs {
		if !contains(s, x) {
			return false
		}
	}
	return true
}
func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}
func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
