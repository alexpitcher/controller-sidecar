package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

// RunPortWriter checks a connector.PortWriter against a fake device. newWriter
// returns the writer and a port the fake lets it change. The suite changes the
// port and always restores it.
func RunPortWriter(t *testing.T, newWriter func(t *testing.T) (w connector.PortWriter, port string)) {
	t.Helper()
	ctx := context.Background()

	t.Run("vendor name", func(t *testing.T) {
		w, _ := newWriter(t)
		if w.Vendor() == "" {
			t.Fatal("Vendor() must name the connector")
		}
	})

	for _, c := range []struct {
		s    connector.PortSetting
		a, b string
	}{
		{connector.SettingDescription, "conformance-1", "conformance-2"},
		{connector.SettingAdmin, "down", "up"},
		{connector.SettingPoE, "off", "on"},
	} {
		c := c
		t.Run("round trip "+string(c.s), func(t *testing.T) {
			w, port := newWriter(t)
			orig, err := w.ReadPortSetting(ctx, port, c.s)
			if errors.Is(err, connector.ErrUnsupported) {
				t.Skipf("%s not supported by this connector (allowed: managed mode is then unavailable for it)", c.s)
			}
			if err != nil {
				t.Fatalf("read before: %v", err)
			}
			defer w.WritePortSetting(ctx, port, c.s, orig) // always restore
			for _, v := range []string{c.a, c.b} {
				if err := w.WritePortSetting(ctx, port, c.s, v); err != nil {
					t.Fatalf("write %q: %v", v, err)
				}
				got, err := w.ReadPortSetting(ctx, port, c.s)
				if err != nil || got != v {
					t.Fatalf("after writing %q the read-back is %q (%v): a connector's read must show what its write did", v, got, err)
				}
			}
		})
	}

	t.Run("an unknown setting is refused, not ignored", func(t *testing.T) {
		w, port := newWriter(t)
		if err := w.WritePortSetting(ctx, port, "colour", "red"); err == nil {
			t.Fatal("an unknown setting was accepted")
		}
		if _, err := w.ReadPortSetting(ctx, port, "colour"); err == nil {
			t.Fatal("reading an unknown setting succeeded")
		}
	})
}

// FakePortWriter is the reference implementation.
type FakePortWriter struct {
	mu   sync.Mutex
	vals map[string]string
}

func NewFakePortWriter() *FakePortWriter {
	return &FakePortWriter{vals: map[string]string{"description": "", "admin": "up", "poe": "on"}}
}

func (*FakePortWriter) Vendor() string { return "fake" }

func (f *FakePortWriter) ReadPortSetting(_ context.Context, _ string, s connector.PortSetting) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.vals[string(s)]
	if !ok {
		return "", connector.ErrUnsupported
	}
	return v, nil
}

func (f *FakePortWriter) WritePortSetting(_ context.Context, _ string, s connector.PortSetting, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.vals[string(s)]; !ok {
		return connector.ErrUnsupported
	}
	f.vals[string(s)] = value
	return nil
}

var _ connector.PortWriter = (*FakePortWriter)(nil)

// RunLinkWriter checks a connector.LinkWriter against a fake device whose port
// reports at least one supported speed. The suite changes the link setting and
// always restores it.
func RunLinkWriter(t *testing.T, newWriter func(t *testing.T) (w connector.LinkWriter, port string)) {
	t.Helper()
	ctx := context.Background()

	t.Run("vendor name", func(t *testing.T) {
		w, _ := newWriter(t)
		if w.Vendor() == "" {
			t.Fatal("Vendor() must name the connector")
		}
	})

	t.Run("read reports what the port supports", func(t *testing.T) {
		w, port := newWriter(t)
		st, err := w.ReadLink(ctx, port)
		if err != nil {
			t.Fatal(err)
		}
		if len(st.Speeds) == 0 {
			t.Fatal("a port must report its supported speeds (the guard refuses to write blind)")
		}
		if len(st.Saved) == 0 {
			t.Fatal(`Saved must be "null" or the stored configuration, never empty`)
		}
	})

	t.Run("write, read back, restore", func(t *testing.T) {
		w, port := newWriter(t)
		before, err := w.ReadLink(ctx, port)
		if err != nil {
			t.Fatal(err)
		}
		var speed string
		for s := range before.Speeds {
			speed = s
			break
		}
		set := connector.LinkSetting{Autoneg: "on", Speeds: speed}
		if err := w.WriteLink(ctx, port, set); err != nil {
			t.Fatalf("write: %v", err)
		}
		after, err := w.ReadLink(ctx, port)
		if err != nil || !w.LinkMatches(after, set) {
			t.Fatalf("read-back %s does not match what was written (%v): a connector's read must show what its write did", after.Saved, err)
		}
		if err := w.RestoreLink(ctx, port, before.Saved); err != nil {
			t.Fatalf("restore: %v", err)
		}
		back, err := w.ReadLink(ctx, port)
		if err != nil || !w.LinkEquivalent(back.Saved, before.Saved) {
			t.Fatalf("after restore %s is not equivalent to the original %s (%v)", back.Saved, before.Saved, err)
		}
	})
}

// FakeLinkWriter is the reference implementation.
type FakeLinkWriter struct {
	mu    sync.Mutex
	saved json.RawMessage
}

func NewFakeLinkWriter() *FakeLinkWriter { return &FakeLinkWriter{saved: json.RawMessage("null")} }

func (*FakeLinkWriter) Vendor() string { return "fake" }

func (f *FakeLinkWriter) ReadLink(context.Context, string) (connector.LinkState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return connector.LinkState{Saved: f.saved, Speeds: map[string]bool{"100": true, "1000": true}, Forced: map[string]bool{"100-full": true}, Up: true, Mbps: 1000}, nil
}

func (f *FakeLinkWriter) WriteLink(_ context.Context, _ string, s connector.LinkSetting) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved, _ = json.Marshal(s)
	return nil
}

func (*FakeLinkWriter) LinkMatches(st connector.LinkState, s connector.LinkSetting) bool {
	var got connector.LinkSetting
	return json.Unmarshal(st.Saved, &got) == nil && got == s
}

func (f *FakeLinkWriter) RestoreLink(_ context.Context, _ string, saved json.RawMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved = saved
	return nil
}

func (*FakeLinkWriter) LinkEquivalent(a, b json.RawMessage) bool { return string(a) == string(b) }

var _ connector.LinkWriter = (*FakeLinkWriter)(nil)

// RunVLANWriter checks a connector.VLANWriter against a fake device. newWriter
// returns the writer, a port the fake lets it change, and a VLAN id and name
// the connector's transport accepts for creation. The suite leaves the device
// as it found it.
func RunVLANWriter(t *testing.T, newWriter func(t *testing.T) (w connector.VLANWriter, port string, id int, name string)) {
	t.Helper()
	ctx := context.Background()

	t.Run("vendor name", func(t *testing.T) {
		w, _, _, _ := newWriter(t)
		if w.Vendor() == "" {
			t.Fatal("Vendor() must name the connector")
		}
	})

	t.Run("create, read back, delete", func(t *testing.T) {
		w, _, id, name := newWriter(t)
		if _, ok, err := w.ReadVLAN(ctx, id); err != nil || ok {
			t.Fatalf("the suite needs a VLAN that does not exist yet: ok=%v err=%v", ok, err)
		}
		if err := w.CreateVLAN(ctx, id, name); err != nil {
			t.Fatalf("create: %v", err)
		}
		defer w.DeleteVLAN(ctx, id)
		if n, ok, err := w.ReadVLAN(ctx, id); err != nil || !ok || n != name {
			t.Fatalf("read-back after create: name=%q exists=%v err=%v", n, ok, err)
		}
		if err := w.DeleteVLAN(ctx, id); err != nil {
			t.Fatalf("delete: %v", err)
		}
		if _, ok, err := w.ReadVLAN(ctx, id); err != nil || ok {
			t.Fatalf("the VLAN still reads as present after delete: ok=%v err=%v", ok, err)
		}
	})

	t.Run("trunk-remove takes one VLAN out and leaves the others", func(t *testing.T) {
		w, port, id, name := newWriter(t)
		other := id + 1
		for _, v := range []int{id, other} {
			if err := w.CreateVLAN(ctx, v, name); err != nil {
				t.Fatalf("create: %v", err)
			}
			defer w.DeleteVLAN(ctx, v)
		}
		for _, v := range []int{id, other} {
			cur, err := w.ReadPortVLAN(ctx, port)
			if err != nil {
				t.Fatal(err)
			}
			if err := w.ApplyPortVLAN(ctx, port, cur, "trunk-add", v); err != nil {
				t.Fatalf("add %d: %v", v, err)
			}
		}
		cur, _ := w.ReadPortVLAN(ctx, port)
		if w.PlanPortVLAN(cur, "trunk-remove", id) {
			t.Fatal("removing a present member was planned as a no-op")
		}
		if err := w.ApplyPortVLAN(ctx, port, cur, "trunk-remove", id); err != nil {
			t.Fatalf("remove: %v", err)
		}
		got, _ := w.ReadPortVLAN(ctx, port)
		if !w.PortVLANApplied(got, "trunk-remove", id) {
			t.Fatalf("the VLAN is still a member: %+v", got)
		}
		if !w.PortVLANApplied(got, "trunk-add", other) {
			t.Fatalf("removing one VLAN took another off the port: %+v", got)
		}
		if !w.PlanPortVLAN(got, "trunk-remove", id) {
			t.Fatal("removing an absent member must plan as a no-op")
		}
	})

	for _, mode := range []string{"access", "trunk-add"} {
		mode := mode
		t.Run("port membership "+mode+" applies, reads back, restores", func(t *testing.T) {
			w, port, id, name := newWriter(t)
			if err := w.CreateVLAN(ctx, id, name); err != nil {
				t.Fatalf("create: %v", err)
			}
			defer w.DeleteVLAN(ctx, id)
			cur, err := w.ReadPortVLAN(ctx, port)
			if err != nil {
				t.Fatalf("read port: %v", err)
			}
			if w.PortVLANApplied(cur, mode, id) {
				t.Fatal("a port that does not use the VLAN must not read as applied")
			}
			if w.PlanPortVLAN(cur, mode, id) {
				t.Fatal("a change that is needed was planned as a no-op")
			}
			if err := w.ApplyPortVLAN(ctx, port, cur, mode, id); err != nil {
				t.Fatalf("apply: %v", err)
			}
			got, err := w.ReadPortVLAN(ctx, port)
			if err != nil || !w.PortVLANApplied(got, mode, id) {
				t.Fatalf("read-back does not show the change: %+v err=%v", got, err)
			}
			if users, err := w.VLANUsers(ctx, id); err != nil || len(users) != 1 || users[0] != port {
				t.Fatalf("VLANUsers = %v (%v), want just %s", users, err, port)
			}
			if !w.PlanPortVLAN(got, mode, id) {
				t.Fatal("a change already in place must plan as a no-op")
			}
			if err := w.RestorePortVLAN(ctx, port, cur.Saved); err != nil {
				t.Fatalf("restore: %v", err)
			}
			back, err := w.ReadPortVLAN(ctx, port)
			if err != nil || !w.PortVLANRestored(back, cur.Saved) {
				t.Fatalf("the restore does not read back as the original: %+v err=%v", back, err)
			}
		})
	}
}

// FakeVLANWriter is the reference implementation: one port, a VLAN table.
type FakeVLANWriter struct {
	mu     sync.Mutex
	vlans  map[int]string
	native int
	tagged []int
}

func NewFakeVLANWriter() *FakeVLANWriter {
	return &FakeVLANWriter{vlans: map[int]string{}, native: 1}
}

func (*FakeVLANWriter) Vendor() string { return "fake" }

func (f *FakeVLANWriter) ReadVLAN(_ context.Context, id int) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.vlans[id]
	return n, ok, nil
}

func (f *FakeVLANWriter) CreateVLAN(_ context.Context, id int, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vlans[id] = name
	return nil
}

func (f *FakeVLANWriter) DeleteVLAN(_ context.Context, id int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.vlans, id)
	return nil
}

func (f *FakeVLANWriter) VLANUsers(_ context.Context, id int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	use := f.native == id
	for _, t := range f.tagged {
		use = use || t == id
	}
	if use {
		return []string{"p1"}, nil
	}
	return nil, nil
}

func (f *FakeVLANWriter) ReadPortVLAN(_ context.Context, _ string) (connector.PortVLANState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	saved, _ := json.Marshal(map[string]any{"native": f.native, "tagged": f.tagged})
	return connector.PortVLANState{Native: f.native, Tagged: append([]int(nil), f.tagged...),
		Saved: map[string]json.RawMessage{"state": saved}}, nil
}

func (*FakeVLANWriter) PlanPortVLAN(cur connector.PortVLANState, mode string, id int) bool {
	return fakeApplied(cur, mode, id)
}

func fakeApplied(s connector.PortVLANState, mode string, id int) bool {
	if mode == "access" {
		return s.Native == id
	}
	in := false
	for _, t := range s.Tagged {
		if t == id {
			in = true
		}
	}
	if mode == "trunk-remove" {
		return !in
	}
	return in
}

func (f *FakeVLANWriter) ApplyPortVLAN(_ context.Context, _ string, _ connector.PortVLANState, mode string, id int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch mode {
	case "access":
		f.native = id
	case "trunk-remove":
		var keep []int
		for _, t := range f.tagged {
			if t != id {
				keep = append(keep, t)
			}
		}
		f.tagged = keep
	default:
		f.tagged = append(f.tagged, id)
	}
	return nil
}

func (*FakeVLANWriter) PortVLANApplied(got connector.PortVLANState, mode string, id int) bool {
	return fakeApplied(got, mode, id)
}

func (f *FakeVLANWriter) RestorePortVLAN(_ context.Context, _ string, saved map[string]json.RawMessage) error {
	var s struct {
		Native int   `json:"native"`
		Tagged []int `json:"tagged"`
	}
	if err := json.Unmarshal(saved["state"], &s); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.native, f.tagged = s.Native, s.Tagged
	return nil
}

func (f *FakeVLANWriter) PortVLANRestored(got connector.PortVLANState, saved map[string]json.RawMessage) bool {
	var s struct {
		Native int   `json:"native"`
		Tagged []int `json:"tagged"`
	}
	if json.Unmarshal(saved["state"], &s) != nil || got.Native != s.Native || len(got.Tagged) != len(s.Tagged) {
		return false
	}
	for i := range s.Tagged {
		if got.Tagged[i] != s.Tagged[i] {
			return false
		}
	}
	return true
}

var _ connector.VLANWriter = (*FakeVLANWriter)(nil)

// RunLEDWriter checks a connector.LEDWriter against a fake AP. The suite
// changes the LED and always restores it.
func RunLEDWriter(t *testing.T, newWriter func(t *testing.T) connector.LEDWriter) {
	t.Helper()
	ctx := context.Background()

	t.Run("vendor name", func(t *testing.T) {
		if newWriter(t).Vendor() == "" {
			t.Fatal("Vendor() must name the connector")
		}
	})

	t.Run("read describes the setting and says whether it can be undone", func(t *testing.T) {
		st, err := newWriter(t).ReadLED(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if st.Describe == "" || len(st.Snapshot) == 0 || !st.Undoable {
			t.Fatalf("the fake must give a describable, undoable, snapshotted state: %+v", st)
		}
	})

	for _, want := range []bool{false, true} {
		want := want
		t.Run("write and restore", func(t *testing.T) {
			w := newWriter(t)
			before, err := w.ReadLED(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := w.WriteLED(ctx, want); err != nil {
				t.Fatalf("write: %v", err)
			}
			after, err := w.ReadLED(ctx)
			if err != nil || after.On == nil || *after.On != want {
				t.Fatalf("read-back does not show enabled=%v: %+v err=%v", want, after, err)
			}
			if bad := w.OthersChanged(before, after); len(bad) != 0 {
				t.Fatalf("the write changed other settings: %v", bad)
			}
			if _, err := w.RestoreLED(ctx, before); err != nil {
				t.Fatalf("restore: %v", err)
			}
			back, err := w.ReadLED(ctx)
			if err != nil {
				t.Fatal(err)
			}
			// a connector that cannot remove its own override (overrideLeft) must
			// still leave the effective value as it was
			if before.On != nil && (back.On == nil || *back.On != *before.On) {
				t.Fatalf("after restore the LED is %v, was %v", back.On, before.On)
			}
		})
	}
}

// FakeLEDWriter is the reference implementation: inherits "on" until written,
// and (like Mist) cannot delete a setting once written.
type FakeLEDWriter struct {
	mu       sync.Mutex
	explicit *bool
	inherits bool
}

func NewFakeLEDWriter() *FakeLEDWriter { return &FakeLEDWriter{inherits: true} }

func (*FakeLEDWriter) Vendor() string { return "fake" }

func (f *FakeLEDWriter) ReadLED(context.Context) (connector.LEDState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := connector.LEDState{Undoable: true, Saved: map[string]json.RawMessage{}}
	eff := f.inherits
	if f.explicit != nil {
		st.Explicit, eff = true, *f.explicit
		v := *f.explicit
		st.On = &v
		st.Saved["led"], _ = json.Marshal(v)
		st.Describe = "device-level"
	} else {
		st.Describe = "inherited"
	}
	st.Saved["effective"], _ = json.Marshal(eff)
	st.Snapshot, _ = json.Marshal(map[string]any{"name": "fake-ap", "led": st.On})
	return st, nil
}

func (f *FakeLEDWriter) WriteLED(_ context.Context, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.explicit = &on
	return nil
}

func (*FakeLEDWriter) OthersChanged(_, _ connector.LEDState) []string { return nil }

func (*FakeLEDWriter) SameLED(a, b connector.LEDState) bool {
	return string(a.Saved["led"]) == string(b.Saved["led"])
}

func (f *FakeLEDWriter) RestoreLED(_ context.Context, before connector.LEDState) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var v bool
	if l, ok := before.Saved["led"]; ok {
		if err := json.Unmarshal(l, &v); err != nil {
			return false, err
		}
		f.explicit = &v
		return false, nil
	}
	if err := json.Unmarshal(before.Saved["effective"], &v); err != nil {
		return false, err
	}
	f.explicit = &v // cannot remove the setting: write the inherited value
	return true, nil
}

func (f *FakeLEDWriter) LiveLED(context.Context) (bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.explicit != nil {
		return *f.explicit, true
	}
	return f.inherits, true
}

var _ connector.LEDWriter = (*FakeLEDWriter)(nil)

// RunRadioWriter checks a connector.RadioWriter against a fake AP whose radio
// already carries its own value for setting on band. value is a different
// value the fake accepts. The suite changes the setting and restores it.
func RunRadioWriter(t *testing.T, newWriter func(t *testing.T) (w connector.RadioWriter, band, setting, value string)) {
	t.Helper()
	ctx := context.Background()

	t.Run("vendor name", func(t *testing.T) {
		w, _, _, _ := newWriter(t)
		if w.Vendor() == "" {
			t.Fatal("Vendor() must name the connector")
		}
	})

	t.Run("plan, apply, read back, restore", func(t *testing.T) {
		w, band, setting, value := newWriter(t)
		cur, err := w.ReadRadio(ctx, band, setting)
		if err != nil || !cur.HasValue || len(cur.Snapshot) == 0 {
			t.Fatalf("the fake must carry a value and a snapshot: %+v err=%v", cur, err)
		}
		if cur.Managed {
			t.Fatal("the fake must not be radio-managed")
		}
		already, creates, err := w.PlanRadio(cur, band, setting, value)
		if err != nil || already || creates {
			t.Fatalf("plan for a changed value: already=%v creates=%v err=%v", already, creates, err)
		}
		if already, _, _ := w.PlanRadio(cur, band, setting, cur.Value); !already {
			t.Fatal("the value already there must plan as already set")
		}
		if err := w.ApplyRadio(ctx, cur, band, setting, value); err != nil {
			t.Fatalf("apply: %v", err)
		}
		got, err := w.ReadRadio(ctx, band, setting)
		if err != nil || !got.HasValue || got.Value != value {
			t.Fatalf("read-back: %+v err=%v", got, err)
		}
		if !w.RadioApplied(got, cur, band, setting, value) {
			t.Fatal("RadioApplied must accept the exact change")
		}
		if bad := w.OthersChanged(cur, got); len(bad) != 0 {
			t.Fatalf("the write changed other settings: %v", bad)
		}
		if _, err := w.RestoreRadio(ctx, cur, band, setting); err != nil {
			t.Fatalf("restore: %v", err)
		}
		back, err := w.ReadRadio(ctx, band, setting)
		if err != nil || back.Value != cur.Value {
			t.Fatalf("after restore the value is %q, was %q (err=%v)", back.Value, cur.Value, err)
		}
	})
}

// FakeRadioWriter is the reference implementation: one band, one setting.
type FakeRadioWriter struct {
	mu  sync.Mutex
	val string
}

func NewFakeRadioWriter(initial string) *FakeRadioWriter { return &FakeRadioWriter{val: initial} }

func (*FakeRadioWriter) Vendor() string { return "fake" }

func (f *FakeRadioWriter) ReadRadio(context.Context, string, string) (connector.RadioState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	snap, _ := json.Marshal(map[string]any{"name": "fake-ap", "radio": f.val})
	return connector.RadioState{Explicit: true, HasValue: f.val != "", Value: f.val, Snapshot: snap,
		Saved: map[string]json.RawMessage{"v": json.RawMessage(strconvQuote(f.val))}}, nil
}

func strconvQuote(s string) string { b, _ := json.Marshal(s); return string(b) }

func (*FakeRadioWriter) PlanRadio(cur connector.RadioState, _, _, value string) (bool, bool, error) {
	return cur.HasValue && cur.Value == value, !cur.HasValue, nil
}

func (f *FakeRadioWriter) ApplyRadio(_ context.Context, _ connector.RadioState, _, _, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.val = value
	return nil
}

func (*FakeRadioWriter) RadioApplied(got, _ connector.RadioState, _, _, value string) bool {
	return got.HasValue && got.Value == value
}

func (*FakeRadioWriter) OthersChanged(_, _ connector.RadioState) []string { return nil }

func (f *FakeRadioWriter) RestoreRadio(_ context.Context, before connector.RadioState, _, _ string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.val = before.Value
	return false, nil
}

var _ connector.RadioWriter = (*FakeRadioWriter)(nil)

// RunWLANWriter checks a connector.WLANWriter against a fake. newWriter
// returns the writer and a spec the connector accepts for creation (it must
// carry a PSK and Security, so the auth path is exercised). The suite creates
// the network and deletes it again.
func RunWLANWriter(t *testing.T, newWriter func(t *testing.T) (w connector.WLANWriter, spec connector.WLANSpec)) {
	t.Helper()
	ctx := context.Background()

	t.Run("vendor name", func(t *testing.T) {
		w, _ := newWriter(t)
		if w.Vendor() == "" {
			t.Fatal("Vendor() must name the connector")
		}
	})

	t.Run("create, find, edit, restore, auth, delete", func(t *testing.T) {
		w, spec := newWriter(t)
		if _, ok, err := w.FindWLAN(ctx, spec.SSID); err != nil || ok {
			t.Fatalf("the suite needs an SSID that does not exist yet: ok=%v err=%v", ok, err)
		}
		id, err := w.CreateWLAN(ctx, spec)
		if err != nil || id == "" {
			t.Fatalf("create: id=%q err=%v", id, err)
		}
		defer w.DeleteWLAN(ctx, id)
		if s, err := w.WLANSSID(ctx, id); err != nil || s != spec.SSID {
			t.Fatalf("created network reads back as %q (%v)", s, err)
		}
		ref, ok, err := w.FindWLAN(ctx, spec.SSID)
		if err != nil || !ok || ref.ID != id {
			t.Fatalf("find after create: %+v ok=%v err=%v", ref, ok, err)
		}
		if ref.SiteKnown && !ref.ForSite {
			t.Fatal("a network the suite created at site level must not read as served by another layer")
		}

		// one boolean setting: change, read back, restore
		cur, err := w.ReadWLANSetting(ctx, id, "enabled")
		if err != nil || !cur.Present {
			t.Fatalf("a created network must report an explicit enabled: %+v err=%v", cur, err)
		}
		other := "false"
		if cur.Value == "false" {
			other = "true"
		}
		if w.WLANSettingIs(cur, "enabled", other) || !w.WLANSettingIs(cur, "enabled", cur.Value) {
			t.Fatal("WLANSettingIs does not match the value it just read")
		}
		if err := w.WriteWLANSetting(ctx, id, "enabled", other); err != nil {
			t.Fatalf("write: %v", err)
		}
		if ok, err := w.WLANSettingApplied(ctx, id, "enabled", other); err != nil || !ok {
			t.Fatalf("read-back does not show the change: ok=%v err=%v", ok, err)
		}
		if err := w.RestoreWLANSetting(ctx, id, "enabled", cur); err != nil {
			t.Fatalf("restore: %v", err)
		}
		if back, _ := w.ReadWLANSetting(ctx, id, "enabled"); back.Value != cur.Value {
			t.Fatalf("after restore enabled=%q, was %q", back.Value, cur.Value)
		}

		// the passphrase: change, read back, restore; never exposed as text
		auth, err := w.ReadWLANAuth(ctx, id)
		if err != nil || !auth.Present || auth.Value != "" {
			t.Fatalf("auth read: %+v err=%v (Value must stay empty: it holds the passphrase)", auth, err)
		}
		if !w.WLANAuthIs(auth, spec.Security, spec.PSK) {
			t.Fatal("the created network does not read as its own security and passphrase")
		}
		if err := w.WriteWLANAuth(ctx, id, spec.Security, spec.PSK+"-x"); err != nil {
			t.Fatalf("write auth: %v", err)
		}
		if ok, err := w.WLANAuthApplied(ctx, id, spec.Security, spec.PSK+"-x"); err != nil || !ok {
			t.Fatalf("auth read-back: ok=%v err=%v", ok, err)
		}
		if err := w.RestoreWLANAuth(ctx, id, auth); err != nil {
			t.Fatalf("auth restore: %v", err)
		}
		if ok, _ := w.WLANAuthApplied(ctx, id, spec.Security, spec.PSK); !ok {
			t.Fatal("after the auth restore the network does not carry its original passphrase")
		}

		if err := w.DeleteWLAN(ctx, id); err != nil {
			t.Fatalf("delete: %v", err)
		}
		if _, ok, err := w.FindWLAN(ctx, spec.SSID); err != nil || ok {
			t.Fatalf("still listed after delete: ok=%v err=%v", ok, err)
		}
	})

	t.Run("duplicates are reported, not picked", func(t *testing.T) {
		w, spec := newWriter(t)
		a, err := w.CreateWLAN(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		defer w.DeleteWLAN(ctx, a)
		b, err := w.CreateWLAN(ctx, spec)
		if err != nil {
			t.Skipf("this connector refuses a second network with the same SSID: %v", err)
		}
		defer w.DeleteWLAN(ctx, b)
		if _, _, err := w.FindWLAN(ctx, spec.SSID); err == nil {
			t.Fatal("two networks share the SSID and FindWLAN picked one")
		}
		if d, err := w.DuplicateSSIDs(ctx); err != nil || len(d) != 1 || d[0] != spec.SSID {
			t.Fatalf("DuplicateSSIDs = %v (%v)", d, err)
		}
	})
}

// FakeWLANWriter is the reference implementation.
type FakeWLANWriter struct {
	mu   sync.Mutex
	next int
	nets map[string]*fakeNet
}

type fakeNet struct {
	ssid, security, psk string
	set                 map[string]string
}

func NewFakeWLANWriter() *FakeWLANWriter { return &FakeWLANWriter{nets: map[string]*fakeNet{}} }

func (*FakeWLANWriter) Vendor() string { return "fake" }

func (f *FakeWLANWriter) FindWLAN(_ context.Context, ssid string) (connector.WLANRef, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var found []string
	for id, n := range f.nets {
		if n.ssid == ssid {
			found = append(found, id)
		}
	}
	switch len(found) {
	case 0:
		return connector.WLANRef{}, false, nil
	case 1:
		return connector.WLANRef{ID: found[0], ForSite: true, SiteKnown: true}, true, nil
	}
	return connector.WLANRef{}, false, errors.New("several networks share the SSID")
}

func (f *FakeWLANWriter) DuplicateSSIDs(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := map[string]int{}
	for _, n := range f.nets {
		c[n.ssid]++
	}
	var out []string
	for s, k := range c {
		if k > 1 {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *FakeWLANWriter) net(id string) (*fakeNet, error) {
	n, ok := f.nets[id]
	if !ok {
		return nil, errors.New("no such network")
	}
	return n, nil
}

func (f *FakeWLANWriter) ReadWLANSetting(_ context.Context, id, key string) (connector.WLANSettingState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, err := f.net(id)
	if err != nil {
		return connector.WLANSettingState{}, err
	}
	v, ok := n.set[key]
	return connector.WLANSettingState{Present: ok, Value: v, Saved: json.RawMessage(strconvQuote(v))}, nil
}

func (*FakeWLANWriter) WLANSettingIs(st connector.WLANSettingState, _, value string) bool {
	return st.Present && st.Value == value
}

func (f *FakeWLANWriter) WriteWLANSetting(_ context.Context, id, key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, err := f.net(id)
	if err != nil {
		return err
	}
	n.set[key] = value
	return nil
}

func (f *FakeWLANWriter) WLANSettingApplied(ctx context.Context, id, key, value string) (bool, error) {
	st, err := f.ReadWLANSetting(ctx, id, key)
	return err == nil && st.Present && st.Value == value, err
}

func (f *FakeWLANWriter) RestoreWLANSetting(ctx context.Context, id, key string, saved connector.WLANSettingState) error {
	return f.WriteWLANSetting(ctx, id, key, saved.Value)
}

func (f *FakeWLANWriter) ReadWLANAuth(_ context.Context, id string) (connector.WLANSettingState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, err := f.net(id)
	if err != nil {
		return connector.WLANSettingState{}, err
	}
	saved, _ := json.Marshal([2]string{n.security, n.psk})
	return connector.WLANSettingState{Present: n.psk != "", Saved: saved}, nil
}

func (*FakeWLANWriter) WLANAuthIs(st connector.WLANSettingState, security, psk string) bool {
	var s [2]string
	return json.Unmarshal(st.Saved, &s) == nil && s[0] == security && s[1] == psk
}

func (f *FakeWLANWriter) WriteWLANAuth(_ context.Context, id, security, psk string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, err := f.net(id)
	if err != nil {
		return err
	}
	n.security, n.psk = security, psk
	return nil
}

func (f *FakeWLANWriter) WLANAuthApplied(ctx context.Context, id, security, psk string) (bool, error) {
	st, err := f.ReadWLANAuth(ctx, id)
	return err == nil && f.WLANAuthIs(st, security, psk), err
}

func (f *FakeWLANWriter) RestoreWLANAuth(ctx context.Context, id string, saved connector.WLANSettingState) error {
	var s [2]string
	if err := json.Unmarshal(saved.Saved, &s); err != nil {
		return err
	}
	return f.WriteWLANAuth(ctx, id, s[0], s[1])
}

func (f *FakeWLANWriter) CreateWLAN(_ context.Context, spec connector.WLANSpec) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	id := "net-" + strconv.Itoa(f.next)
	f.nets[id] = &fakeNet{ssid: spec.SSID, security: spec.Security, psk: spec.PSK,
		set: map[string]string{"enabled": "true", "hide_ssid": strconv.FormatBool(spec.Hidden)}}
	return id, nil
}

func (f *FakeWLANWriter) WLANSSID(_ context.Context, id string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, err := f.net(id)
	if err != nil {
		return "", err
	}
	return n.ssid, nil
}

func (f *FakeWLANWriter) DeleteWLAN(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.nets, id)
	return nil
}

var _ connector.WLANWriter = (*FakeWLANWriter)(nil)
