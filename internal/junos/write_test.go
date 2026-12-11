package junos

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/junos/junostest"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

// The write path against junostest, a fake built from documentation: these
// tests prove the sequence and the allowlist, not a device's behaviour.

func writerFor(t *testing.T, f *junostest.Fake, ports ...string) *Writer {
	t.Helper()
	c, err := NewClient(Options{Address: f.Addr(), Username: junostest.WriteUser, Password: junostest.WritePassword, HostKeySHA256: f.HostKey(), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(context.Background()) })
	sc := &WriteScope{Ports: map[string]bool{}, VLANMin: connector.TestVLANMin, VLANMax: connector.TestVLANMax}
	for _, p := range ports {
		sc.Ports[p] = true
	}
	return &Writer{C: c, Scope: sc, PoE: true}
}

func TestWritersPassTheConnectorSuites(t *testing.T) {
	conformance.RunPortWriter(t, func(t *testing.T) (connector.PortWriter, string) {
		return writerFor(t, junostest.New(t), "ge-0/0/7"), "ge-0/0/7"
	})
	// an access port, a trunk, and a port with no switching configuration
	for name, prep := range map[string]func(*junostest.State){
		"access port": func(*junostest.State) {},
		"trunk": func(s *junostest.State) {
			s.Cfg.Ifaces["ge-0/0/7"] = &junostest.IfCfg{Mode: "trunk", Members: []string{"users", "voice"}, Native: 20}
		},
		"bare port": func(s *junostest.State) { delete(s.Cfg.Ifaces, "ge-0/0/7") },
	} {
		t.Run(name, func(t *testing.T) {
			conformance.RunVLANWriter(t, func(t *testing.T) (connector.VLANWriter, string, int, string) {
				f := junostest.New(t)
				f.Set(prep)
				return writerFor(t, f, "ge-0/0/7"), "ge-0/0/7", 3900, "hpen-conformance"
			})
		})
	}
}

func TestOneChangeIsOneConfirmedCommitReadBackInASecondSession(t *testing.T) {
	f := junostest.New(t)
	w := writerFor(t, f, "ge-0/0/7")
	ctx := context.Background()
	if _, err := w.ReadPortSetting(ctx, "ge-0/0/7", connector.SettingDescription); err != nil {
		t.Fatal(err)
	}
	before, sessions := len(f.Requests()), f.Sessions()
	if err := w.WritePortSetting(ctx, "ge-0/0/7", connector.SettingDescription, "printer, 2nd floor"); err != nil {
		t.Fatal(err)
	}
	if got := f.Loaded(); !reflect.DeepEqual(got, []string{`set interfaces ge-0/0/7 description "printer, 2nd floor"`}) {
		t.Fatalf("loaded %q", got)
	}
	if got := f.Commits(); !reflect.DeepEqual(got, []string{"confirmed", "commit"}) || f.Pending() {
		t.Fatalf("commits %v, pending %v", got, f.Pending())
	}
	// two more sessions: the one that holds the lock and the one that reads back
	if f.Sessions() != sessions+2 {
		t.Fatalf("%d sessions for one write", f.Sessions()-sessions)
	}
	want := []string{"get-configuration", // the port, before
		"lock-configuration", "get-configuration", "load-configuration", "get-configuration", "commit-configuration",
		"get-configuration", "close-session", // the second session's read-back
		"commit-configuration", "unlock-configuration", "close-session"}
	if got := f.Requests()[before:]; !reflect.DeepEqual(got, want) {
		t.Fatalf("requests\n got %v\nwant %v", got, want)
	}
	if d := f.Config().Ifaces["ge-0/0/7"].Description; d != "printer, 2nd floor" {
		t.Fatalf("description %q", d)
	}
	// a value already in place sends nothing
	n := len(f.Requests())
	if err := w.WritePortSetting(ctx, "ge-0/0/7", connector.SettingDescription, "printer, 2nd floor"); err != nil {
		t.Fatal(err)
	}
	for _, r := range f.Requests()[n:] {
		if r != "get-configuration" {
			t.Fatalf("a no-op sent %s", r)
		}
	}
}

func TestTheAllowlistAndTheScope(t *testing.T) {
	sc := &WriteScope{Ports: map[string]bool{"ge-0/0/7": true, "xe-0/1/2": true, "ae0": true, "me0": true}, VLANMin: 3900, VLANMax: 3999}
	sc.Forbid(map[string]bool{"xe-0/1/2": true})
	allowed := []string{
		`set interfaces ge-0/0/7 description "a b-c, (d)"`,
		"delete interfaces ge-0/0/7 description",
		"set interfaces ge-0/0/7 disable", "delete interfaces ge-0/0/7 disable",
		"set poe interface ge-0/0/7", "set poe interface ge-0/0/7 disable", "delete poe interface ge-0/0/7 disable",
		"set vlans hpen-3900 vlan-id 3900", `set vlans hpen-3999 description "hpen-test net"`, "delete vlans hpen-3950",
		"set interfaces ge-0/0/7 unit 0 family ethernet-switching interface-mode trunk",
		"delete interfaces ge-0/0/7 unit 0 family ethernet-switching interface-mode",
		"set interfaces ge-0/0/7 unit 0 family ethernet-switching vlan members 3900",
		"delete interfaces ge-0/0/7 unit 0 family ethernet-switching vlan members users",
		"delete interfaces ge-0/0/7 unit 0 family ethernet-switching", "delete interfaces ge-0/0/7 unit 0",
		"set interfaces ge-0/0/7 native-vlan-id 20", "delete interfaces ge-0/0/7 native-vlan-id",
	}
	for _, l := range allowed {
		if err := sc.checkLine(l); err != nil {
			t.Errorf("refused %q: %v", l, err)
		}
	}
	refused := []string{
		// not a port this scope lists, a forbidden one, and names that are no port at all
		"set interfaces ge-0/0/8 disable", "set interfaces xe-0/1/2 disable", "set interfaces ae0 disable", "set interfaces me0 disable",
		"set interfaces fxp0 disable", "set interfaces vme disable", "set interfaces irb disable", "set interfaces lo0 disable", "set interfaces em0 disable",
		"delete interfaces ge-0/0/7", "delete interfaces", "delete interfaces ge-0/0/7 unit 0 family inet", "set interfaces ge-0/0/7 unit 0 family inet address 192.0.2.1/24",
		"set interfaces ge-0/0/7 ether-options 802.3ad ae0", "set interfaces ge-0/0/7 unit 1 family ethernet-switching interface-mode trunk",
		"set interfaces ge-0/0/7 mtu 9000", "set interfaces ge-0/0/7 speed 100m", "deactivate interfaces ge-0/0/7", "set interfaces interface-range all member ge-0/0/7",
		"set interfaces ge-0/0/* disable", "set interfaces ge-0/0/7 unit 0 family ethernet-switching vlan members all;x", "set interfaces ge-0/0/7 unit 0 family ethernet-switching vlan members [ 1 2 ]",
		// a text cannot end its quotes, carry an escape or a second line
		`set interfaces ge-0/0/7 description "a" disable`, `set interfaces ge-0/0/7 description "a\"`, "set interfaces ge-0/0/7 description \"a\nset system root-authentication\"", `set interfaces ge-0/0/7 description ""`,
		// VLANs: outside the range, another name, an id that is not the name's
		"set vlans hpen-10 vlan-id 10", "set vlans hpen-1 vlan-id 1", "set vlans hpen-4000 vlan-id 4000", "set vlans users vlan-id 3900", "set vlans hpen-3900 vlan-id 3901",
		"delete vlans users", "delete vlans hpen-20", "delete vlans", "set vlans hpen-3900 l3-interface irb.3900",
		// everything else
		"set system login user x class super-user", "set system services ssh root-login allow", "delete system", "set routing-options static route 0.0.0.0/0 next-hop 192.0.2.1",
		"set protocols lldp disable", "set chassis aggregated-devices ethernet device-count 1", "set poe interface all disable", "delete poe", "delete poe interface ge-0/0/7",
		"set groups x interfaces ge-0/0/7 disable", "set apply-groups x", "request system reboot", "request system zeroize", "run request system reboot",
		"load override /var/tmp/x", "rollback 5", "commit", " set interfaces ge-0/0/7 disable", "set interfaces ge-0/0/7 disable ", "SET interfaces ge-0/0/7 disable", "",
	}
	for _, l := range refused {
		if err := sc.checkLine(l); !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("accepted %q (%v)", l, err)
		}
	}
	// Configure checks every line before it connects
	f := junostest.New(t)
	w := writerFor(t, f, "ge-0/0/7")
	err := w.C.Configure(context.Background(), w.Scope, "x", []string{"set interfaces ge-0/0/7 disable", "set system host-name x"}, nil)
	if !errors.Is(err, safety.ErrMutationBlocked) || f.Sessions() != 0 {
		t.Fatalf("got %v with %d session(s)", err, f.Sessions())
	}
}

func TestPortsOutsideTheScopeAndAggregateMembersAreNeverWritten(t *testing.T) {
	f := junostest.New(t)
	w := writerFor(t, f, "ge-0/0/7", "ge-0/0/22")
	ctx := context.Background()
	for _, port := range []string{"ge-0/0/8", "xe-0/1/0", "ae0", "me0", "fxp0", "irb", "vme"} {
		if err := w.WritePortSetting(ctx, port, connector.SettingAdmin, "down"); !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("%s: %v", port, err)
		}
		if err := w.ApplyPortVLAN(ctx, port, connector.PortVLANState{}, "access", 3900); !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("%s VLAN: %v", port, err)
		}
	}
	// listed, but a member of ae0: refused after reading its configuration
	if err := w.WritePortSetting(ctx, "ge-0/0/22", connector.SettingAdmin, "down"); !errors.Is(err, safety.ErrMutationBlocked) || !strings.Contains(err.Error(), "ae0") {
		t.Fatalf("aggregate member: %v", err)
	}
	if m, err := w.AggregateMembers(ctx); err != nil || !reflect.DeepEqual(m, map[string]bool{"ge-0/0/22": true, "ge-0/0/23": true}) {
		t.Fatalf("aggregate members %v %v", m, err)
	}
	if len(f.Loaded()) != 0 || len(f.Commits()) != 0 {
		t.Fatalf("something was loaded: %v", f.Loaded())
	}
	// VLANs outside the test range are neither created nor deleted
	for _, id := range []int{1, 20, 3899, 4000} {
		if err := w.CreateVLAN(ctx, id, "hpen-x"); !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("create %d: %v", id, err)
		}
		if err := w.DeleteVLAN(ctx, id); !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("delete %d: %v", id, err)
		}
	}
	// a VLAN in the range that this connector did not create is not deleted
	f.Set(func(s *junostest.State) { s.Cfg.VLANs["somebody-elses"] = 3950 })
	if err := w.DeleteVLAN(ctx, 3950); !errors.Is(err, safety.ErrMutationBlocked) {
		t.Fatalf("foreign VLAN: %v", err)
	}
	if n, ok, _ := w.ReadVLAN(ctx, 3950); !ok || n != "somebody-elses" {
		t.Fatalf("foreign VLAN reads %q %v", n, ok)
	}
}

func TestAReadOnlyLoginCannotWrite(t *testing.T) {
	f := junostest.New(t)
	c := clientFor(t, f) // the read-only login
	sc := &WriteScope{Ports: map[string]bool{"ge-0/0/7": true}, VLANMin: 3900, VLANMax: 3999}
	if err := c.Configure(context.Background(), sc, "x", []string{"set interfaces ge-0/0/7 disable"}, nil); !errors.Is(err, safety.ErrMutationBlocked) || f.Sessions() != 0 {
		t.Fatalf("a change without a read-back: %v", err)
	}
	err := c.Configure(context.Background(), sc, "x", []string{"set interfaces ge-0/0/7 disable"}, func(context.Context, configReader) error { return nil })
	if !errors.Is(err, connector.ErrNoWriteAccess) {
		t.Fatalf("got %v", err)
	}
	if len(f.Loaded()) != 0 {
		t.Fatal("something was loaded")
	}
}

func TestSomebodyElsesUncommittedChangeStopsTheWrite(t *testing.T) {
	f := junostest.New(t)
	f.Set(func(s *junostest.State) { s.Write.Dirty = true })
	w := writerFor(t, f, "ge-0/0/7")
	err := w.WritePortSetting(context.Background(), "ge-0/0/7", connector.SettingAdmin, "down")
	if !errors.Is(err, safety.ErrMutationBlocked) || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("got %v", err)
	}
	if len(f.Loaded()) != 0 || len(f.Commits()) != 0 {
		t.Fatalf("loaded %v, commits %v", f.Loaded(), f.Commits())
	}
	reqs := f.Requests()
	if reqs[len(reqs)-2] != "unlock-configuration" {
		t.Fatalf("the lock was not released: %v", reqs)
	}
}

func TestAChangeThatDoesNotReadBackIsRolledBack(t *testing.T) {
	f := junostest.New(t)
	// the device accepts the member statement and does not apply it, so the
	// commit changes something (the mode) but not what was asked
	f.Set(func(s *junostest.State) { s.Write.Ignore = "vlan members 3900" })
	w := writerFor(t, f, "ge-0/0/7")
	ctx := context.Background()
	if err := w.CreateVLAN(ctx, 3900, "hpen-a"); err != nil {
		t.Fatal(err)
	}
	before := f.Config()
	cur, err := w.ReadPortVLAN(ctx, "ge-0/0/7")
	if err != nil {
		t.Fatal(err)
	}
	err = w.ApplyPortVLAN(ctx, "ge-0/0/7", cur, "trunk-add", 3900)
	if !errors.Is(err, connector.ErrReadBackMismatch) || errors.Is(err, safety.ErrMutationBlocked) || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("got %v", err)
	}
	if got := f.Commits(); !reflect.DeepEqual(got[len(got)-2:], []string{"confirmed", "commit"}) || f.Pending() {
		t.Fatalf("commits %v pending %v", got, f.Pending())
	}
	if !reflect.DeepEqual(f.Config(), before) {
		t.Fatalf("the configuration is not what it was:\n%+v\n%+v", f.Config().Ifaces["ge-0/0/7"], before.Ifaces["ge-0/0/7"])
	}
}

func TestWhenTheDeviceCannotBeReachedAfterTheCommitItIsLeftToRollBack(t *testing.T) {
	f := junostest.New(t)
	f.Set(func(s *junostest.State) { s.Write.LoseManagement = true })
	w := writerFor(t, f, "ge-0/0/7")
	ctx := context.Background()
	before := f.Config()
	err := w.WritePortSetting(ctx, "ge-0/0/7", connector.SettingDescription, "cuts management")
	// the session that holds the lock is still there, so it rolls back at once
	if err == nil || errors.Is(err, safety.ErrMutationBlocked) || !strings.Contains(err.Error(), "could not be reached again") {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), junostest.WritePassword) {
		t.Fatal("the password is in the error")
	}
	if !reflect.DeepEqual(f.Config(), before) || f.Pending() {
		t.Fatalf("not rolled back: pending %v", f.Pending())
	}
}

func TestAnUnconfirmedCommitIsUndoneByTheDeviceItself(t *testing.T) {
	// what the design relies on when the connector dies between the confirmed
	// commit and its confirmation: shown on the fake, which models the deadline
	f := junostest.New(t)
	w := writerFor(t, f, "ge-0/0/7")
	ctx := context.Background()
	before := f.Config()
	s, err := w.C.dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, rpc := range []string{"<lock-configuration/>", `<load-configuration action="set" format="text"><configuration-set>set interfaces ge-0/0/7 description "x"</configuration-set></load-configuration>`,
		"<commit-configuration><confirmed/><confirm-timeout>2</confirm-timeout></commit-configuration>"} {
		if _, err := s.rpc(ctx, rpc); err != nil {
			t.Fatal(err)
		}
	}
	s.close() // the connector is gone
	if !f.Pending() || f.Config().Ifaces["ge-0/0/7"].Description != "x" {
		t.Fatal("the confirmed commit should be active and pending")
	}
	f.ExpireConfirm()
	if !reflect.DeepEqual(f.Config(), before) {
		t.Fatal("the deadline did not undo it")
	}
}

func TestARefusedCommitChangesNothing(t *testing.T) {
	f := junostest.New(t)
	f.Set(func(s *junostest.State) { s.Write.RefuseCommit = "commit failed: configuration check-out failed" })
	w := writerFor(t, f, "ge-0/0/7")
	before := f.Config()
	err := w.WritePortSetting(context.Background(), "ge-0/0/7", connector.SettingAdmin, "down")
	if !errors.Is(err, safety.ErrMutationBlocked) || !reflect.DeepEqual(f.Config(), before) {
		t.Fatalf("got %v", err)
	}
	// the device's own commit check is passed on: an undefined VLAN
	f.Set(func(s *junostest.State) { s.Write.RefuseCommit = "" })
	cur, err := w.ReadPortVLAN(context.Background(), "ge-0/0/7")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.ApplyPortVLAN(context.Background(), "ge-0/0/7", cur, "access", 3901); !errors.Is(err, safety.ErrMutationBlocked) || !strings.Contains(err.Error(), "not defined") {
		t.Fatalf("undefined VLAN: %v", err)
	}
	if !reflect.DeepEqual(f.Config(), before) {
		t.Fatal("the configuration changed")
	}
}

func TestPortVLANOnEachKindOfPort(t *testing.T) {
	ctx := context.Background()
	f := junostest.New(t)
	w := writerFor(t, f, "ge-0/0/7", "ge-0/0/8")
	f.Set(func(s *junostest.State) {
		s.Cfg.Ifaces["ge-0/0/7"].Disable, s.Cfg.Ifaces["ge-0/0/7"].Description = true, "kept"
	})
	for _, id := range []int{3900, 3901} {
		if err := w.CreateVLAN(ctx, id, "hpen-test"); err != nil {
			t.Fatal(err)
		}
	}
	// two VLANs asked for with the same name are two VLANs, each read back with it
	if n, ok, _ := w.ReadVLAN(ctx, 3901); !ok || n != "hpen-test" || f.Config().VLANs["hpen-3901"] != 3901 {
		t.Fatalf("VLAN 3901 reads %q %v: %v", n, ok, f.Config().VLANs)
	}
	read := func(port string) connector.PortVLANState {
		t.Helper()
		st, err := w.ReadPortVLAN(ctx, port)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	// an access port in "default" (1): trunk-add keeps it there, untagged
	orig := read("ge-0/0/7")
	if orig.Native != 1 || orig.Tagged != nil {
		t.Fatalf("before: %+v", orig)
	}
	if err := w.ApplyPortVLAN(ctx, "ge-0/0/7", orig, "trunk-add", 3900); err != nil {
		t.Fatal(err)
	}
	if st := read("ge-0/0/7"); st.Native != 1 || !reflect.DeepEqual(st.Tagged, []int{3900}) {
		t.Fatalf("after trunk-add: %+v", st)
	}
	c := f.Config().Ifaces["ge-0/0/7"]
	if c.Mode != "trunk" || c.Native != 1 || !reflect.DeepEqual(c.Members, []string{"default", "3900"}) {
		t.Fatalf("configuration %+v", c)
	}
	// access on what is now a trunk: the VLAN becomes the native one
	if err := w.ApplyPortVLAN(ctx, "ge-0/0/7", read("ge-0/0/7"), "access", 3901); err != nil {
		t.Fatal(err)
	}
	if st := read("ge-0/0/7"); st.Native != 3901 || !reflect.DeepEqual(st.Tagged, []int{1, 3900}) {
		t.Fatalf("after access on a trunk: %+v", st)
	}
	if users, _ := w.VLANUsers(ctx, 3901); !reflect.DeepEqual(users, []string{"ge-0/0/7"}) {
		t.Fatalf("users of 3901: %v", users)
	}
	// the exact statements come back, and nothing else on the port moved
	if err := w.RestorePortVLAN(ctx, "ge-0/0/7", orig.Saved); err != nil {
		t.Fatal(err)
	}
	if c := f.Config().Ifaces["ge-0/0/7"]; c.Mode != "access" || c.Native != 0 || !reflect.DeepEqual(c.Members, []string{"default"}) || !c.Disable || c.Description != "kept" {
		t.Fatalf("restored configuration %+v", c)
	}
	if !w.PortVLANRestored(read("ge-0/0/7"), orig.Saved) {
		t.Fatal("does not read as restored")
	}
	// access on an access port replaces its one member in one commit
	n := len(f.Commits())
	if err := w.ApplyPortVLAN(ctx, "ge-0/0/8", read("ge-0/0/8"), "access", 3900); err != nil {
		t.Fatal(err)
	}
	if c := f.Config().Ifaces["ge-0/0/8"]; c.Mode != "access" || !reflect.DeepEqual(c.Members, []string{"3900"}) || len(f.Commits()) != n+2 {
		t.Fatalf("configuration %+v after %d commits", c, len(f.Commits())-n)
	}
	// a VLAN in use is reported with its users, including an aggregate and a range
	f.Set(func(s *junostest.State) {
		s.Cfg.Ifaces["ae0"].Members = append(s.Cfg.Ifaces["ae0"].Members, "all")
		s.Cfg.Ifaces["xe-0/1/3"].Members = []string{"3890-3910"}
	})
	if users, _ := w.VLANUsers(ctx, 3900); !reflect.DeepEqual(users, []string{"ae0", "ge-0/0/8", "xe-0/1/3"}) {
		t.Fatalf("users of 3900: %v", users)
	}
}

func TestMemberFormsThisConnectorDoesNotModelAreNotWritten(t *testing.T) {
	ctx := context.Background()
	f := junostest.New(t)
	w := writerFor(t, f, "ge-0/0/7", "ge-0/0/8")
	f.Set(func(s *junostest.State) {
		s.Cfg.Ifaces["ge-0/0/7"] = &junostest.IfCfg{Mode: "trunk", Members: []string{"all"}}
		s.Cfg.Ifaces["ge-0/0/8"] = &junostest.IfCfg{Mode: "trunk", Members: []string{"10-20"}}
	})
	for _, p := range []string{"ge-0/0/7", "ge-0/0/8"} {
		if _, err := w.ReadPortVLAN(ctx, p); err == nil || !strings.Contains(err.Error(), "does not model") {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestPortSettingsEdges(t *testing.T) {
	ctx := context.Background()
	f := junostest.New(t)
	w := writerFor(t, f, "ge-0/0/7", "ge-0/0/6", "ge-0/0/8")
	// a description that could not be put back exactly is not replaced
	f.Set(func(s *junostest.State) { s.Cfg.Ifaces["ge-0/0/8"].Description = `he said "hello"` })
	if err := w.WritePortSetting(ctx, "ge-0/0/8", connector.SettingDescription, "new"); !errors.Is(err, safety.ErrMutationBlocked) {
		t.Fatalf("got %v", err)
	}
	for _, bad := range []string{`a"b`, `a\b`, "a\nb", strings.Repeat("x", 81), "caf\u00e9"} {
		if err := w.WritePortSetting(ctx, "ge-0/0/7", connector.SettingDescription, bad); !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("description %q: %v", bad, err)
		}
	}
	for _, c := range []struct {
		s connector.PortSetting
		v string
	}{{connector.SettingAdmin, "maybe"}, {connector.SettingPoE, "auto"}} {
		if err := w.WritePortSetting(ctx, "ge-0/0/7", c.s, c.v); !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("%s=%q: %v", c.s, c.v, err)
		}
	}
	if len(f.Loaded()) != 0 {
		t.Fatalf("loaded %v", f.Loaded())
	}
	// PoE: the port's own entry, else "all"
	if v, _ := w.ReadPortSetting(ctx, "ge-0/0/7", connector.SettingPoE); v != "on" {
		t.Errorf("PoE from all: %q", v)
	}
	if v, _ := w.ReadPortSetting(ctx, "ge-0/0/6", connector.SettingPoE); v != "off" {
		t.Errorf("PoE own entry: %q", v)
	}
	if err := w.WritePortSetting(ctx, "ge-0/0/6", connector.SettingPoE, "on"); err != nil {
		t.Fatal(err)
	}
	if got := f.Loaded(); !reflect.DeepEqual(got, []string{"delete poe interface ge-0/0/6 disable"}) {
		t.Fatalf("loaded %v", got)
	}
	// no "all" entry and none of its own: off, and on needs an entry
	f.Set(func(s *junostest.State) { delete(s.Cfg.PoE, "all") })
	if v, _ := w.ReadPortSetting(ctx, "ge-0/0/7", connector.SettingPoE); v != "off" {
		t.Errorf("PoE with no entry: %q", v)
	}
	if err := w.WritePortSetting(ctx, "ge-0/0/7", connector.SettingPoE, "on"); err != nil {
		t.Fatal(err)
	}
	if got := f.Loaded(); got[len(got)-1] != "set poe interface ge-0/0/7" {
		t.Fatalf("loaded %v", got)
	}
	// a switch without PoE: the setting is unsupported, not attempted
	w.PoE = false
	if _, err := w.ReadPortSetting(ctx, "ge-0/0/7", connector.SettingPoE); !errors.Is(err, connector.ErrUnsupported) {
		t.Fatalf("got %v", err)
	}
	if err := w.WritePortSetting(ctx, "ge-0/0/7", connector.SettingPoE, "off"); !errors.Is(err, connector.ErrUnsupported) {
		t.Fatalf("got %v", err)
	}
}

func TestTheOlderSoftwareStyleIsNotWritten(t *testing.T) {
	c, _ := parseXML([]byte(`<interface><name>ge-0/0/7</name><unit><name>0</name><family><ethernet-switching><port-mode>access</port-mode><vlan><members>users</members></vlan></ethernet-switching></family></unit></interface>`))
	cfg := ifaceOf(c)
	if !cfg.OldStyle {
		t.Fatal("port-mode not recognised")
	}
	if _, err := portState("ge-0/0/7", cfg, vlanTable{ids: map[string]int{"users": 20}}); err == nil || !strings.Contains(err.Error(), "older software style") {
		t.Fatalf("got %v", err)
	}
}

// The stored configuration of a trunk port as a vJunos-switch 24.4R2.23
// printed it ("show configuration interfaces ge-0/0/5 | display xml", lab,
// 2026-12-11): the form the writers parse.
func TestRecordedPortConfigurationIsParsed(t *testing.T) {
	b, err := os.ReadFile("../../testdata/junos/vjunos-switch-24.4R2/configuration.interface.ge-0-0-5.xml")
	if err != nil {
		t.Fatal(err)
	}
	reply, err := parseXML(b)
	if err != nil {
		t.Fatal(err)
	}
	c := ifaceOf(reply.first("configuration").at("interfaces", "interface"))
	if !c.Present || !c.Unit || !c.Family || c.Mode != "trunk" || c.Native != 20 || !reflect.DeepEqual(c.Members, []string{"users", "voice"}) || c.Bundle != "" || c.OldStyle {
		t.Fatalf("%+v", c)
	}
	st, err := portState("ge-0/0/5", c, vlanTable{ids: map[string]int{"users": 20, "voice": 30}})
	if err != nil || st.Native != 20 || !reflect.DeepEqual(st.Tagged, []int{30}) {
		t.Fatalf("%+v %v", st, err)
	}
}

// The write path's replies as a vJunos-switch 24.4R2.23 gave them in a
// hand-driven session (lab, 2026-12-11, testdata/junos): the comparison the
// write path depends on, a granted lock, an aggregate member, the VLAN table.
func TestRecordedWritePathReplies(t *testing.T) {
	read := func(name string) *node {
		t.Helper()
		b, err := os.ReadFile("../../testdata/junos/vjunos-switch-24.4R2/" + name)
		if err != nil {
			t.Fatal(err)
		}
		frame, _, _ := strings.Cut(string(b), frameEnd)
		n, err := parseXML([]byte(frame))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if diff, err := compareOf(read("netconf-compare-nothing-pending.xml")); err != nil || diff != "" {
		t.Fatalf("nothing pending: %q %v", diff, err)
	}
	if diff, err := compareOf(read("netconf-compare-load-pending.xml")); err != nil || !strings.Contains(diff, "[edit interfaces ge-0/0/7]") || !strings.Contains(diff, `+   description "by hand";`) {
		t.Fatalf("load pending: %q %v", diff, err)
	}
	// a reply of another form is never "no difference"
	other, _ := parseXML([]byte("<rpc-reply><ok/></rpc-reply>"))
	if _, err := compareOf(other); err == nil {
		t.Fatal("an unknown reply was taken for an empty comparison")
	}
	// a granted lock is an empty reply, with no <ok/>
	lock := read("netconf-lock-granted.xml")
	if err := replyError(lock, "lock-configuration"); err != nil || lock.Name != "rpc-reply" {
		t.Fatalf("lock: %v", err)
	}
	if c := ifaceOf(read("netconf-configuration.interface.ge-0-0-3.xml").first("configuration").at("interfaces", "interface")); c.Bundle != "ae0" || c.Family {
		t.Fatalf("aggregate member: %+v", c)
	}
	vl := read("netconf-configuration.vlans.xml").first("configuration")
	tab, err := readVLANs(context.Background(), func(context.Context, string) (*node, error) { return vl, nil })
	if err != nil || tab.ids["users"] != 20 || tab.ids["voice"] != 30 || tab.names[30] != "voice" {
		t.Fatalf("VLAN table %+v %v", tab, err)
	}
}

// Two statements reach the device as two lines. A vJunos-switch 24.4R2 read
// "set vlans hpen-3900 vlan-id 3900" and the statement after it as one line
// when the line break between them was sent as a character reference (lab,
// 2026-12-11, the write run's step 6): nothing is sent as one any more, and
// the fake refuses a request that holds one.
func TestStatementsAreSentAsLinesWithoutCharacterReferences(t *testing.T) {
	for in, want := range map[string]string{
		"a\nb":                    "a\nb",
		`description "x & y" <z>`: `description "x &amp; y" &lt;z&gt;`,
		"it's \"quoted\"\ttabbed": "it's \"quoted\"\ttabbed",
		"control\x00\x07 gone":    "control gone",
	} {
		if got := escape(in); got != want || strings.Contains(got, "&#") {
			t.Errorf("escape(%q) = %q, want %q", in, got, want)
		}
	}
	f := junostest.New(t)
	w := writerFor(t, f, "ge-0/0/7")
	if err := w.CreateVLAN(context.Background(), 3900, "hpen-test"); err != nil {
		t.Fatal(err)
	}
	if got := f.Loaded(); !reflect.DeepEqual(got, []string{"set vlans hpen-3900 vlan-id 3900", `set vlans hpen-3900 description "hpen-test"`}) {
		t.Fatalf("loaded %q", got)
	}
	// the fake itself: a request with a character reference is a syntax error
	s, err := w.C.dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	var re *RPCError
	if _, err := s.rpc(context.Background(), "<get-software-information>&#xA;</get-software-information>"); !errors.As(err, &re) {
		t.Fatalf("the fake took a character reference: %v", err)
	}
}

// A class without the permission for [edit vlans] (routing-control on a
// vJunos-switch 24.4R2): the refusal is the device's, says so, and nothing changed.
func TestALoginWithoutThePermissionForVLANs(t *testing.T) {
	f := junostest.New(t)
	f.Set(func(s *junostest.State) { s.Write.NoVLANPermission = true })
	w := writerFor(t, f, "ge-0/0/7")
	before := f.Config()
	err := w.CreateVLAN(context.Background(), 3900, "hpen-test")
	if !errors.Is(err, connector.ErrNoWriteAccess) || !strings.Contains(err.Error(), "permission denied for vlans") || strings.Contains(err.Error(), "read-only") {
		t.Fatalf("got %v", err)
	}
	if !reflect.DeepEqual(f.Config(), before) || len(f.Commits()) != 0 {
		t.Fatal("something changed")
	}
	// the port settings the class does have are still written
	if err := w.WritePortSetting(context.Background(), "ge-0/0/7", connector.SettingDescription, "still works"); err != nil {
		t.Fatal(err)
	}
}

func TestARefusalThatChangedNothingSaysSoInItsOwnWords(t *testing.T) {
	err := blocked("port %s is not in this connector's write scope", "ae0")
	if !errors.Is(err, safety.ErrMutationBlocked) || strings.Contains(err.Error(), "v1 is read-only") || !strings.HasPrefix(err.Error(), "junos: nothing was changed: ") {
		t.Fatalf("%v", err)
	}
}
