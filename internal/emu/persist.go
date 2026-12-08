package emu

// controller-sidecar addition: adoption persistence hook.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

// StateStore persists a device's session state keyed by MAC. Implementations
// must treat the state as secret (it holds the adoption authkey).
type StateStore interface {
	Load(mac string) (inform.SessionState, bool, error)
	Save(mac string, s inform.SessionState) error
	Delete(mac string) error
}

// WithStateStore makes every added device restore its adoption on Add and save
// it whenever it changes.
func WithStateStore(s StateStore) Option { return func(e *Emu) { e.store = s } }

// restoreState loads and applies persisted state. An unreadable state is an
// error (fail closed): carrying on as "pending" would create a duplicate
// device in the controller.
func (d *device) restoreState(store StateStore) error {
	st, ok, err := store.Load(d.spec.MAC)
	if err != nil {
		return fmt.Errorf("emu: state for %s unusable: %w", d.spec.MAC, err)
	}
	d.store = store
	if !ok {
		return nil
	}
	d.session.Restore(st)
	if d.session.Adopted() {
		// Informing on the adopted key from the first packet; the first reply
		// completes the handshake, exactly as after a fresh set-adopt.
		d.state = StateAdopting
		log.Printf("%s: restored adoption from the state store (informing with the adopted key; no re-adoption needed)", d.spec.MAC)
	}
	// Remember what is on disk so an unchanged state is not rewritten.
	if b, err := json.Marshal(d.session.State()); err == nil {
		d.lastSaved = b
	}
	return nil
}

// persist saves the session state if it changed since the last save. Called
// after every controller reply, outside d.mu. Failures are logged (without the
// state) and never stop the device: a failed save only means a restart would
// re-adopt.
func (d *device) persist() {
	if d.store == nil {
		return
	}
	d.saveMu.Lock()
	defer d.saveMu.Unlock()
	d.mu.Lock()
	st := d.session.State()
	d.mu.Unlock()
	b, err := json.Marshal(st)
	if err != nil || bytes.Equal(b, d.lastSaved) {
		return
	}
	if st.Adopted {
		err = d.store.Save(d.spec.MAC, st)
	} else {
		err = d.store.Delete(d.spec.MAC) // factory reset: pending again
	}
	if err != nil {
		log.Printf("%s: could not persist adoption state: %v", d.spec.MAC, err)
		return
	}
	d.lastSaved = b
}
