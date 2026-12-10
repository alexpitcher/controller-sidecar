package main

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/alexpitcher/controller-sidecar/internal/emu"
)

func newAdoptionBinding(e *emu.Emu, mac, stateDir, role string) *adoptionBinding {
	b := &adoptionBinding{id: func() string { return e.AdoptionID(mac) }}
	if stateDir != "" {
		b.path = filepath.Join(stateDir, "managed-adoption-"+role+".json")
	}
	return b
}

// adoptionBinding ties what managed mode remembers of the controller's
// configuration to ONE adoption of the persona (issue #3, docs/34).
//
// Managed mode writes the difference between what the controller wanted last
// and what it wants now. That memory is kept in the state directory and in the
// worker, and none of it was tied to the persona: a persona that is forgotten
// and adopted again, or adopted under another MAC, comes back with the
// controller's defaults, and the difference to the remembered state (overrides
// "removed", VLANs "changed", Wi-Fi networks "deleted") would be written to the
// real device although nobody asked for it.
//
// id identifies the current adoption without revealing its key (emu.AdoptionID).
// check reports whether work may proceed and whether the remembered state has to
// be discarded first, so the next configuration is taken as a new baseline.
type adoptionBinding struct {
	id     func() string // "" = the persona is not adopted
	path   string        // where the last adoption id is kept; "" = memory only
	bound  string
	loaded bool
}

// check returns ok=false while the persona is not adopted (nothing the
// controller sends then is acted on), and reset=true when this adoption is not
// the one the remembered state belongs to. A state directory that has no record
// yet (written by an older version) counts as another adoption: the service
// cannot tell, and taking a baseline writes nothing.
func (b *adoptionBinding) check() (ok, reset bool) {
	if b == nil || b.id == nil {
		return true, false
	}
	cur := b.id()
	if cur == "" {
		return false, false
	}
	if !b.loaded {
		b.loaded = true
		if raw, err := os.ReadFile(b.path); b.path != "" && err == nil {
			var f struct {
				Adoption string `json:"adoption"`
			}
			if json.Unmarshal(raw, &f) == nil {
				b.bound = f.Adoption
			}
		}
	}
	if b.bound == cur {
		return true, false
	}
	b.bound = cur
	if b.path != "" {
		if raw, err := json.Marshal(map[string]string{"adoption": cur}); err == nil {
			os.WriteFile(b.path, raw, 0o600)
		}
	}
	return true, true
}

const newAdoptionNotice = "managed mode: this %s persona's adoption is not the one the remembered controller state belongs to (it was forgotten and adopted again, its identity changed, or the state was written by an older version). What the controller holds now is taken as a new baseline and NOTHING is written for it; settings the controller no longer holds are NOT removed from the real device. Only changes made in UniFi from now on are applied"

// A lab-owned device mirrors the controller: a new baseline there is applied,
// not only recorded (seen in the lab, docs/11 2026-12-10: PoE turned on on a
// port because the re-adopted persona held the controller's default).
const newAdoptionNoticeLabOwned = "managed mode: this %s persona's adoption is not the one the remembered controller state belongs to (it was forgotten and adopted again, its identity changed, or the state was written by an older version). The remembered state is dropped, so nothing is removed from the real device. This device is LAB-OWNED and mirrors the controller: what the controller holds now, including its defaults for a newly adopted device, IS written to it next"
