package writeguard

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
)

// The guard's policy, read-back and revert are vendor neutral: they work on any
// connector.PortWriter, not only AOS-CX.
func TestGuardWorksOnAnyPortWriter(t *testing.T) {
	f := conformance.NewFakePortWriter()
	w := &Writer{V: f, Policy: DefaultPolicy(), Audit: filepath.Join(t.TempDir(), "a.jsonl")}
	ctx := context.Background()

	r := w.Do(ctx, Op{Port: "1/1/5", Kind: KindDescription, Value: "via fake"}, false)
	if r.Err != nil || !r.Applied || !r.Verified {
		t.Fatalf("%+v", r)
	}
	if v, _ := f.ReadPortSetting(ctx, "1/1/5", connector.SettingDescription); v != "via fake" {
		t.Fatalf("not written: %q", v)
	}
	// policy still refuses what it must, before any vendor call
	if r := w.Do(ctx, Op{Port: "1/1/25", Kind: KindAdmin, Value: "down"}, false); r.Err == nil || r.Applied {
		t.Fatalf("an uplink write must be refused: %+v", r)
	}
	// a writer that ACKs but changes nothing is caught by the read-back
	w2 := &Writer{V: ignoring{f}, Policy: DefaultPolicy(), Audit: filepath.Join(t.TempDir(), "b.jsonl")}
	r = w2.Do(ctx, Op{Port: "1/1/6", Kind: KindDescription, Value: "ignored"}, false)
	if r.Err == nil || r.Verified {
		t.Fatalf("an ignored write was reported as verified: %+v", r)
	}
	if !r.RevertAttempted {
		t.Fatalf("no revert after a failed verification: %+v", r)
	}
}

// ignoring accepts every write and changes nothing.
type ignoring struct{ *conformance.FakePortWriter }

func (ignoring) WritePortSetting(context.Context, string, connector.PortSetting, string) error {
	return nil
}

// Link speed policy and revert are vendor neutral too: the guard drives any LinkWriter.
func TestGuardDrivesAnyLinkWriter(t *testing.T) {
	f := conformance.NewFakeLinkWriter()
	w := &Writer{LV: f, Policy: DefaultPolicy(), Audit: filepath.Join(t.TempDir(), "a.jsonl")}
	ctx := context.Background()
	r := w.DoLink(ctx, LinkOp{Port: "1/1/5", Speed: "1000", Duplex: "full"}, false)
	if r.Err != nil || !r.Applied || !r.Verified {
		t.Fatalf("%+v", r)
	}
	// the fake port can only be forced to 100/full: 1000/full is met by advertising
	// only 1000 with negotiation on, and the result and the audit record say so
	if a := lastAudit(t, w.Audit); !r.AdvertiseOnly || a["advertise_only"] != true || a["plan"] != "autoneg on advertising 1000" {
		t.Fatalf("the advertise-only form must be named: %+v, audit %v", r, a)
	}
	if r := w.DoLink(ctx, LinkOp{Port: "1/1/5", Speed: "2500", Duplex: "full"}, false); r.Err == nil || r.Applied {
		t.Fatalf("a speed the port does not report must be refused: %+v", r)
	}
	if r := w.DoLink(ctx, LinkOp{Port: "1/1/25", Speed: "100", Duplex: "full"}, false); r.Err == nil || r.Applied {
		t.Fatalf("an uplink must be refused: %+v", r)
	}
}

// VLAN policy, read-back and revert are vendor neutral too.
func TestGuardDrivesAnyVLANWriter(t *testing.T) {
	f := conformance.NewFakeVLANWriter()
	w := &Writer{VV: f, Policy: DefaultPolicy(), Audit: filepath.Join(t.TempDir(), "a.jsonl")}
	ctx := context.Background()
	if r := w.DoVLAN(ctx, VLANOp{Action: "create", ID: 3901, Name: "hpen-test"}, false); r.Err != nil || !r.Applied || !r.Verified {
		t.Fatalf("create: %+v", r)
	}
	r := w.DoPortVLAN(ctx, PortVLANOp{Port: "1/1/5", Mode: "access", VLAN: 3901}, false)
	if r.Err != nil || !r.Applied || !r.Verified {
		t.Fatalf("port: %+v", r)
	}
	// a create of a VLAN that is there is still refused to the caller, but the audit
	// trail records a VLAN that is present, not an error (issue #14)
	if e := w.DoVLAN(ctx, VLANOp{Action: "create", ID: 3901, Name: "hpen-other"}, true); e.Err == nil || e.Applied || !e.AlreadyPresent {
		t.Fatalf("an existing VLAN must not be touched: %+v", e)
	}
	if a := lastAudit(t, w.Audit); a["already_present"] != true || a["verified"] != true || a["error"] != nil || a["applied"] != false {
		t.Fatalf("an existing VLAN is not an error in the audit trail: %v", a)
	}
	if r := w.DoVLAN(ctx, VLANOp{Action: "delete", ID: 3901}, false); r.Err == nil || r.Applied {
		t.Fatalf("a VLAN a port still uses must not be deleted: %+v", r)
	}
	if a := lastAudit(t, w.Audit); a["error"] == nil || a["already_present"] != nil {
		t.Fatalf("a real refusal stays an error in the audit trail: %v", a)
	}
	// revert restores the saved state
	if rr := w.RevertPortVLAN(ctx, r); rr.Err != nil || !rr.Reverted {
		t.Fatalf("revert: %+v", rr)
	}
	if u, _ := f.VLANUsers(ctx, 3901); len(u) != 0 {
		t.Fatalf("still in use after revert: %v", u)
	}
	// outside the allowed range: refused before any vendor call
	if r := w.DoVLAN(ctx, VLANOp{Action: "create", ID: 10, Name: "hpen-x"}, false); r.Err == nil || r.Applied {
		t.Fatalf("out-of-range VLAN must be refused: %+v", r)
	}
}

// The LED guard (backup, audit, read-back, revert) is vendor neutral.
func TestGuardDrivesAnyLEDWriter(t *testing.T) {
	f := conformance.NewFakeLEDWriter()
	dir := t.TempDir()
	w := &APWriter{L: f, Audit: filepath.Join(dir, "a.jsonl"), Backup: filepath.Join(dir, "bk")}
	ctx := context.Background()
	r := w.Do(ctx, APOp{Kind: KindLED, Value: "off"}, false)
	if r.Err != nil || !r.Applied || !r.Verified || r.BackupFile == "" {
		t.Fatalf("%+v", r)
	}
	if on, _ := f.LiveLED(ctx); on {
		t.Fatal("the LED is still on")
	}
	rr := w.Revert(ctx, r)
	if rr.Err != nil || !rr.Reverted || !rr.OverrideLeft {
		t.Fatalf("revert (the fake, like Mist, leaves an equal override): %+v", rr)
	}
	if on, _ := f.LiveLED(ctx); !on {
		t.Fatal("not restored")
	}
	if r := w.Do(ctx, APOp{Kind: "brightness", Value: "10"}, false); r.Err == nil || r.Applied {
		t.Fatalf("a non-allowlisted kind must be refused: %+v", r)
	}
}

// The radio guard (allowlist, backup, audit, read-back, revert) is vendor neutral.
func TestGuardDrivesAnyRadioWriter(t *testing.T) {
	f := conformance.NewFakeRadioWriter("157")
	dir := t.TempDir()
	w := &RadioWriter{R: f, Audit: filepath.Join(dir, "a.jsonl"), Backup: filepath.Join(dir, "bk"), AcceptOverrideLeft: true}
	ctx := context.Background()
	r := w.Do(ctx, RadioOp{Band: "5", Setting: "channel", Value: "36"}, false)
	if r.Err != nil || !r.Applied || !r.Verified || !r.OthersUnchanged || r.BackupFile == "" {
		t.Fatalf("%+v", r)
	}
	if st, _ := f.ReadRadio(ctx, "5", "channel"); st.Value != "36" {
		t.Fatalf("not written: %q", st.Value)
	}
	if rr := w.Revert(ctx, r); rr.Err != nil || !rr.Reverted {
		t.Fatalf("revert: %+v", rr)
	}
	if st, _ := f.ReadRadio(ctx, "5", "channel"); st.Value != "157" {
		t.Fatalf("not restored: %q", st.Value)
	}
	if r := w.Do(ctx, RadioOp{Band: "5", Setting: "channel", Value: "999"}, false); r.Err == nil || r.Applied {
		t.Fatalf("an out-of-range channel must be refused: %+v", r)
	}
	// a writer that ACKs and changes nothing is caught by the read-back
	w2 := &RadioWriter{R: ignoringRadio{conformance.NewFakeRadioWriter("157")}, Audit: filepath.Join(dir, "b.jsonl"), Backup: filepath.Join(dir, "bk2")}
	if r := w2.Do(ctx, RadioOp{Band: "5", Setting: "channel", Value: "36"}, false); r.Err == nil || r.Verified {
		t.Fatalf("an ignored write was reported as verified: %+v", r)
	}
}

type ignoringRadio struct{ *conformance.FakeRadioWriter }

func (ignoringRadio) ApplyRadio(context.Context, connector.RadioState, string, string, string) error {
	return nil
}

// The Wi-Fi network guard (SSID scope, ownership, audit, read-back, revert) is vendor neutral.
func TestGuardDrivesAnyWLANWriter(t *testing.T) {
	f := conformance.NewFakeWLANWriter()
	dir := t.TempDir()
	w := &WLANWriter{T: f, APDeviceID: "ap-1", Audit: filepath.Join(dir, "a.jsonl")}
	ctx := context.Background()
	r := w.Do(ctx, WLANOp{Action: "create", SSID: "hpen-test-x", VLAN: 3901, Band: "24"}, false)
	if r.Err != nil || !r.Applied || !r.Verified || r.ID == "" {
		t.Fatalf("create: %+v", r)
	}
	// a create of a network that is there: refused to the caller, recorded as present
	if e := w.Do(ctx, WLANOp{Action: "create", SSID: "hpen-test-x", VLAN: 3901, Band: "24"}, true); e.Err == nil || e.Applied || !e.AlreadyPresent {
		t.Fatalf("an existing network must not be touched: %+v", e)
	}
	if a := lastAudit(t, w.Audit); a["already_present"] != true || a["verified"] != true || a["error"] != nil || a["applied"] != false {
		t.Fatalf("an existing network is not an error in the audit trail: %v", a)
	}
	// an edit is verified, and a revert restores the exact earlier value
	e := w.Do(ctx, WLANOp{Action: "set", SSID: "hpen-test-x", Key: "enabled", Value: "false"}, false)
	if e.Err != nil || !e.Verified {
		t.Fatalf("set: %+v", e)
	}
	if st, _ := f.ReadWLANSetting(ctx, r.ID, "enabled"); st.Value != "false" {
		t.Fatalf("not written: %q", st.Value)
	}
	if rv := w.Revert(ctx, e); rv.Err != nil || !rv.Reverted {
		t.Fatalf("revert: %+v", rv)
	}
	if st, _ := f.ReadWLANSetting(ctx, r.ID, "enabled"); st.Value != "true" {
		t.Fatalf("not restored: %q", st.Value)
	}
	// policy refuses before any vendor call
	if d := w.Do(ctx, WLANOp{Action: "set", SSID: "OfficeWiFi", Key: "enabled", Value: "false"}, false); d.Err == nil || d.Applied {
		t.Fatalf("a network outside the allowlist must be refused: %+v", d)
	}
	if a := lastAudit(t, w.Audit); a["error"] == nil || a["already_present"] != nil {
		t.Fatalf("a real refusal stays an error in the audit trail: %v", a)
	}
	if d := w.Do(ctx, WLANOp{Action: "set", SSID: "hpen-test-x", Key: "vlan_id", Value: "5000"}, false); d.Err == nil || d.Applied {
		t.Fatalf("an out-of-range VLAN must be refused: %+v", d)
	}
	if d := w.Do(ctx, WLANOp{Action: "delete", SSID: "hpen-test-x"}, false); d.Err != nil || !d.Verified {
		t.Fatalf("delete: %+v", d)
	}
}

// A Writer given no transport for a kind of change writes nothing: the guard
// builds no vendor transport of its own (issue #7).
func TestWriterWithoutATransportFailsClosed(t *testing.T) {
	ctx := context.Background()
	w := &Writer{Policy: DefaultPolicy(), Audit: filepath.Join(t.TempDir(), "a.jsonl")}
	if r := w.Do(ctx, Op{Port: "1/1/5", Kind: KindAdmin, Value: "down"}, false); !errors.Is(r.Err, ErrNoTransport) || r.Applied {
		t.Fatalf("port: %+v", r)
	}
	if r := w.DoVLAN(ctx, VLANOp{Action: "create", ID: 3901, Name: "hpen-x"}, false); !errors.Is(r.Err, ErrNoTransport) || r.Applied {
		t.Fatalf("vlan: %+v", r)
	}
}

// WithPort only adds a port. It used to return a policy without the Scope, so
// with cx-write's -allow-port the guard fell back to the default home scope and
// admitted a configured uplink inside 1/1/2-24 again (the transport still
// refused it). The guard now refuses it itself.
func TestWithPortKeepsThePolicysScope(t *testing.T) {
	admits := func(p Policy, port string) bool {
		return p.Validate(Op{Port: port, Kind: KindAdmin, Value: "down"}) == nil
	}
	base := HomePolicy([]string{"1/1/23"})
	pol := base.WithPort("1/1/1")
	if pol.Scope == nil || pol.Scope != base.Scope {
		t.Fatal("WithPort must carry the policy's Scope over")
	}
	for port, want := range map[string]bool{
		"1/1/1":  true,  // the port that was added
		"1/1/5":  true,  // an ordinary access port
		"1/1/23": false, // the configured uplink
		"1/1/25": false, // never writable
		"1/1/30": false, // not in the allowed set
	} {
		if got := admits(pol, port); got != want {
			t.Errorf("after WithPort(1/1/1) the guard admits %s: %v, want %v", port, got, want)
		}
	}
	// adding the uplink itself, or a never-writable port, does not open it
	if admits(base.WithPort("1/1/23"), "1/1/23") || admits(base.WithPort("1/1/25"), "1/1/25") {
		t.Error("a port the scope denies must stay refused even when it is the one added")
	}
	// the original policy is not changed by deriving from it
	if admits(base, "1/1/1") || len(base.Allowed) != 23 {
		t.Errorf("WithPort changed the policy it was called on: %d allowed ports", len(base.Allowed))
	}
	// a policy with no scope keeps working as before
	if d := DefaultPolicy().WithPort("1/1/1"); d.Scope != nil || !admits(d, "1/1/1") || admits(d, "1/1/25") {
		t.Error("DefaultPolicy().WithPort must admit the added port and still refuse 1/1/25")
	}
	// the VLAN range comes from the same scope before and after
	if pol.ValidateVLAN(VLANOp{Action: "delete", ID: 3901}) != nil || pol.ValidateVLAN(VLANOp{Action: "delete", ID: 10}) == nil {
		t.Error("the VLAN range must be unchanged by WithPort")
	}
}

// lastAudit returns the last record of an audit file.
func lastAudit(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &m); err != nil {
		t.Fatal(err)
	}
	return m
}
