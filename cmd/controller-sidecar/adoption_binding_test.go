package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/linkintent"
	"github.com/alexpitcher/controller-sidecar/internal/vlanintent"
)

func TestAdoptionBinding(t *testing.T) {
	id := ""
	path := filepath.Join(t.TempDir(), "b.json")
	mk := func() *adoptionBinding { return &adoptionBinding{id: func() string { return id }, path: path} }
	b := mk()
	if ok, _ := b.check(); ok {
		t.Fatal("a persona that is not adopted: nothing is acted on")
	}
	id = "first"
	if ok, reset := b.check(); !ok || !reset {
		t.Fatal("no record of an adoption yet: whatever is remembered is not trusted")
	}
	if ok, reset := b.check(); !ok || reset {
		t.Fatal("the same adoption: the remembered state stands")
	}
	if ok, reset := mk().check(); !ok || reset {
		t.Fatal("the same adoption after a restart: the remembered state stands")
	}
	id = "second"
	if ok, reset := mk().check(); !ok || !reset {
		t.Fatal("another adoption found at start: reset")
	}
	id = "third"
	if ok, reset := b.check(); !ok || !reset {
		t.Fatal("another adoption while running: reset")
	}
	if ok, reset := (*adoptionBinding)(nil).check(); !ok || reset {
		t.Fatal("no binding: as before")
	}
}

// Issue #3: a switch persona that comes back from a forget and re-adopt (or
// under another MAC) holds none of its port overrides. That is not the operator
// removing them, and nothing may be written to the real switch for it.
func TestSwitchWorkerWritesNothingForANewAdoption(t *testing.T) {
	sw := newWriteSwitch(t)
	sw.desc["1/1/5"] = "original"
	iw, ls := newWorker(t, sw, true)
	iw.vlan = newVLANHandler(nil, iw.pm, true, ls.f)
	iw.link = newLinkHandler(nil, iw.pm, true, ls.f)
	id := "adoption-1"
	iw.binding = &adoptionBinding{id: func() string { return id }}
	ctx := context.Background()
	step := func(body []byte) {
		t.Helper()
		if !iw.sameAdoption() {
			t.Fatal("adopted: must proceed")
		}
		iw.handle(ctx, body)
	}
	step(setstate())
	step(setstate(map[string]any{"port_idx": 5.0, "name": "Desk", "poe_mode": "off"}))
	if sw.desc["1/1/5"] != "Desk" || !sw.poeOff["1/1/5"] {
		t.Fatalf("the operator's change is applied:\n%s", ls.text())
	}
	n := sw.patches()
	iw.vlan.prev, iw.link.prev = &vlanintent.State{Seen: true}, linkintent.State{}

	id = "adoption-2" // forgotten and adopted again: the controller holds defaults
	step(setstate())
	if sw.patches() != n || sw.desc["1/1/5"] != "Desk" || !sw.poeOff["1/1/5"] {
		t.Fatalf("the re-adoption alone wrote to the switch: %d patches, %q\n%s", sw.patches()-n, sw.desc["1/1/5"], ls.text())
	}
	if !strings.Contains(ls.text(), "NOTHING is written") || iw.vlan.prev != nil || iw.link.prev != nil {
		t.Fatalf("every remembered state is dropped, and said so:\n%s", ls.text())
	}
	// from the new baseline on, changes are applied again
	step(setstate(map[string]any{"port_idx": 5.0, "name": "Desk 2"}))
	if sw.desc["1/1/5"] != "Desk 2" {
		t.Fatalf("a change after the new baseline is applied:\n%s", ls.text())
	}

	id = ""
	if iw.sameAdoption() {
		t.Fatal("not adopted: controller messages are not acted on")
	}
}

// The same for the access point: its remembered Wi-Fi networks and radio
// settings survive in the state directory, and a re-adopted persona that does
// not list a network must not switch it off or delete it.
func TestAPWorkerWritesNothingForANewAdoption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "st.json")
	bind := filepath.Join(t.TempDir(), "bind.json")
	id := "adoption-1"
	f := &fakeAP{}
	mk := func() *apWorker {
		w := newAPWorker(f, true, path, nil)
		w.binding = &adoptionBinding{id: func() string { return id }, path: bind}
		return w
	}
	ctx := context.Background()
	step := func(w *apWorker, text string) {
		t.Helper()
		if !w.sameAdoption() {
			t.Fatal("adopted: must proceed")
		}
		w.handle(ctx, text)
	}
	w := mk()
	step(w, apWLAN)
	step(w, strings.Replace(apWLAN, "radio.2.channel=auto", "radio.2.channel=44", 1))
	if len(f.calls) != 1 || f.calls[0] != "radio 5 44" {
		t.Fatalf("%v", f.calls)
	}

	// a restart under the same adoption still applies what changed while down
	// (and re-ensures the network exists, as every start does)
	step(mk(), apWLAN)
	if got := strings.Join(f.calls[1:], "|"); !strings.Contains(got, "radio 5 auto") {
		t.Fatalf("%v", f.calls)
	}
	n := len(f.calls)

	// a new adoption found at start: no network, default radios
	id = "adoption-2"
	step(mk(), apBase)
	if len(f.calls) != n {
		t.Fatalf("the re-adoption alone wrote to the access point: %v", f.calls[n:])
	}

	// and one that happens while the service runs
	w = mk()
	step(w, apWLAN) // the operator adds the network: applied
	if len(f.calls) != n+1 || !strings.HasPrefix(f.calls[n], "create LabNet") {
		t.Fatalf("%v", f.calls[n:])
	}
	id = "adoption-3"
	step(w, apBase)
	if len(f.calls) != n+1 {
		t.Fatalf("the re-adoption alone wrote to the access point: %v", f.calls[n+1:])
	}
	step(w, apWLAN)
	if len(f.calls) != n+2 || !strings.HasPrefix(f.calls[n+1], "create LabNet") {
		t.Fatalf("a change after the new baseline is applied: %v", f.calls[n:])
	}
}
