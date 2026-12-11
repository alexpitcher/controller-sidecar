package hp1910_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/hp1910"
	"github.com/alexpitcher/controller-sidecar/internal/hp1910/hp1910test"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

const testPort = "Ethernet1/0/5"

func cliOptions(c *hp1910test.FakeCLI) hp1910.CLIOptions {
	return hp1910.CLIOptions{Address: c.Addr(), Username: hp1910test.CLIUser, Password: hp1910test.CLIPassword, HostKeySHA256: c.HostKey(),
		UnlockCommand: hp1910test.UnlockCommand, UnlockPassword: hp1910test.UnlockPassword, Timeout: 3 * time.Second}
}

func newWriter(t *testing.T, number string, edit func(*hp1910.CLIOptions)) (*hp1910.PortWriter, *hp1910test.Fake, *hp1910test.FakeCLI) {
	t.Helper()
	f := hp1910test.New(t, number)
	f.AddPoE(true)
	c := f.StartCLI(t)
	o := cliOptions(c)
	if edit != nil {
		edit(&o)
	}
	cli, err := hp1910.NewCLI(o)
	if err != nil {
		t.Fatal(err)
	}
	return &hp1910.PortWriter{R: f.Reader(t), CLI: cli}, f, c
}

func TestPortWriterPassesTheConnectorSuite(t *testing.T) {
	// JG539A has PoE; JG538A does not, and the suite skips PoE for it
	for _, number := range []string{"JG539A", "JG538A"} {
		t.Run(number, func(t *testing.T) {
			conformance.RunPortWriter(t, func(t *testing.T) (connector.PortWriter, string) {
				w, _, _ := newWriter(t, number, nil)
				return w, testPort
			})
		})
	}
}

// One write is exactly this conversation and nothing else: in particular no
// save, and the connection is closed afterwards.
func TestAWriteSendsOnlyTheExpectedLines(t *testing.T) {
	w, f, c := newWriter(t, "JG539A", nil)
	if err := w.WritePortSetting(context.Background(), testPort, connector.SettingAdmin, "down"); err != nil {
		t.Fatal(err)
	}
	want := []string{hp1910test.UnlockCommand, "y", hp1910test.UnlockPassword, "system-view", "interface " + testPort, "shutdown"}
	if got := c.Lines(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("lines sent:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got, err := w.ReadPortSetting(context.Background(), testPort, connector.SettingAdmin); err != nil || got != "down" {
		t.Fatalf("read-back through SNMP: %q %v", got, err)
	}
	if f.NonReadPDUs() != 0 {
		t.Fatal("an SNMP write reached the switch")
	}
	// an empty description is "undo description", never a blank argument
	if err := w.WritePortSetting(context.Background(), testPort, connector.SettingDescription, ""); err != nil {
		t.Fatal(err)
	}
	if l := c.Lines(); l[len(l)-1] != "undo description" {
		t.Fatalf("last line %q", l[len(l)-1])
	}
}

func TestOnlyAllowlistedLinesCanBeSent(t *testing.T) {
	w, _, c := newWriter(t, "JG539A", nil)
	ctx := context.Background()
	for _, tc := range []struct {
		port, line string
	}{
		{testPort, "save"},
		{testPort, "reboot"},
		{testPort, "undo vlan 1"},
		{testPort, "port trunk permit vlan all"},
		{testPort, "port link-type hybrid"},
		{testPort, "display this"},
		{testPort, "quit"},
		{testPort, "description"},
		{testPort, "description  "},
		{testPort, "description what?"},
		{testPort, "description a\nreboot"},
		{testPort, "description " + strings.Repeat("x", 81)},
		{testPort, "shutdown\nsave"},
		{testPort, " shutdown"},
		{"Vlan-interface1", "shutdown"},
		{"Bridge-Aggregation1", "shutdown"},
		{"GigabitEthernet1/0/1\nreboot", "shutdown"},
		{"gigabitethernet 1/0/1", "shutdown"},
	} {
		err := w.CLI.Configure(ctx, tc.port, tc.line)
		if !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("port %q line %q: want it blocked, got %v", tc.port, tc.line, err)
		}
	}
	if c.Connections() != 0 {
		t.Fatalf("a refused line still opened %d connection(s)", c.Connections())
	}
	// the writer refuses what the transport would allow but the port forbids
	for _, tc := range []struct {
		port, value string
		s           connector.PortSetting
	}{
		{"GigabitEthernet1/0/25", "down", connector.SettingAdmin}, // an uplink
		{"Ethernet1/0/99", "down", connector.SettingAdmin},        // not a port of this switch
		{testPort, "sideways", connector.SettingAdmin},
		{testPort, "maybe", connector.SettingPoE},
	} {
		if err := w.WritePortSetting(ctx, tc.port, tc.s, tc.value); !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("%s %s=%q: want it blocked, got %v", tc.port, tc.s, tc.value, err)
		}
	}
	if c.Connections() != 0 || len(c.Lines()) != 0 {
		t.Fatalf("something was sent: %v", c.Lines())
	}
}

func TestNothingIsSentUnlessTheSwitchIsTheExpectedOneInTheExpectedView(t *testing.T) {
	ctx := context.Background()
	sent := func(c *hp1910test.FakeCLI, line string) bool {
		for _, l := range c.Lines() {
			if l == line {
				return true
			}
		}
		return false
	}
	// a host key other than the pinned one: no login, nothing sent
	w, _, c := newWriter(t, "JG539A", func(o *hp1910.CLIOptions) { o.HostKeySHA256 = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" })
	if err := w.WritePortSetting(ctx, testPort, connector.SettingAdmin, "down"); !errors.Is(err, safety.ErrMutationBlocked) || !strings.Contains(err.Error(), "host key") {
		t.Fatalf("want a host key refusal, got %v", err)
	}
	if c.Connections() != 0 || len(c.Lines()) != 0 {
		t.Fatal("the login went ahead with the wrong host key")
	}
	// a wrong unlock password: stops before system-view, and the error does not carry it
	w, _, c = newWriter(t, "JG539A", func(o *hp1910.CLIOptions) { o.UnlockPassword = "not-the-password" })
	err := w.WritePortSetting(ctx, testPort, connector.SettingAdmin, "down")
	if !errors.Is(err, safety.ErrMutationBlocked) || sent(c, "shutdown") || sent(c, "interface "+testPort) {
		t.Fatalf("a refused unlock must stop the write: %v, sent %v", err, c.Lines())
	}
	if strings.Contains(err.Error(), "not-the-password") || strings.Contains(err.Error(), hp1910test.UnlockCommand) {
		t.Fatalf("the error leaks the unlock exchange: %v", err)
	}
	// a switch without the hidden mode
	w, _, c = newWriter(t, "JG539A", nil)
	c.NoHiddenMode()
	if err := w.WritePortSetting(ctx, testPort, connector.SettingAdmin, "down"); !errors.Is(err, safety.ErrMutationBlocked) || sent(c, "system-view") {
		t.Fatalf("no hidden mode: %v, sent %v", err, c.Lines())
	}
	// the prompt does not show the port's interface view: the change is not sent
	w, f, c := newWriter(t, "JG539A", nil)
	c.StayInSystemView()
	if err := w.WritePortSetting(ctx, testPort, connector.SettingAdmin, "down"); !errors.Is(err, safety.ErrMutationBlocked) || sent(c, "shutdown") {
		t.Fatalf("wrong view: %v, sent %v", err, c.Lines())
	}
	if got, _ := w.ReadPortSetting(ctx, testPort, connector.SettingAdmin); got != "up" || f.NonReadPDUs() != 0 {
		t.Fatalf("the port changed: %q", got)
	}
	// PoE that cannot be read back is not written
	f2 := hp1910test.New(t, "JG539A")
	f2.AddPoE(false)
	c2 := f2.StartCLI(t)
	cli, _ := hp1910.NewCLI(cliOptions(c2))
	w2 := &hp1910.PortWriter{R: f2.Reader(t), CLI: cli}
	if err := w2.WritePortSetting(ctx, testPort, connector.SettingPoE, "off"); !errors.Is(err, connector.ErrUnsupported) || c2.Connections() != 0 {
		t.Fatalf("unreadable PoE: %v", err)
	}
}

func TestCLIOptionsAreAllRequired(t *testing.T) {
	good := hp1910.CLIOptions{Address: "192.0.2.20", Username: "u", Password: "p", HostKeySHA256: "SHA256:abc", UnlockCommand: "c", UnlockPassword: "p"}
	if _, err := hp1910.NewCLI(good); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*hp1910.CLIOptions){
		"no host key":        func(o *hp1910.CLIOptions) { o.HostKeySHA256 = "" },
		"md5 host key":       func(o *hp1910.CLIOptions) { o.HostKeySHA256 = "MD5:aa:bb" },
		"no unlock command":  func(o *hp1910.CLIOptions) { o.UnlockCommand = "" },
		"no unlock password": func(o *hp1910.CLIOptions) { o.UnlockPassword = "" },
		"two-line unlock":    func(o *hp1910.CLIOptions) { o.UnlockCommand = "a\nb" },
		"no login password":  func(o *hp1910.CLIOptions) { o.Password = "" },
		// the unlock command is the one line sent outside the allowlist
		"unlock is save":       func(o *hp1910.CLIOptions) { o.UnlockCommand = "save" },
		"unlock is reboot":     func(o *hp1910.CLIOptions) { o.UnlockCommand = "Reboot" },
		"unlock is initialize": func(o *hp1910.CLIOptions) { o.UnlockCommand = " initialize" },
		"unlock is upgrade":    func(o *hp1910.CLIOptions) { o.UnlockCommand = "upgrade server file" },
		"unlock is undo":       func(o *hp1910.CLIOptions) { o.UnlockCommand = "undo vlan 2" },
	} {
		o := good
		edit(&o)
		if _, err := hp1910.NewCLI(o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func newWriters(t *testing.T, number string) (*hp1910.Reader, *hp1910.CLI, *hp1910test.Fake, *hp1910test.FakeCLI) {
	t.Helper()
	w, f, c := newWriter(t, number, nil)
	return w.R, w.CLI, f, c
}

func TestLinkAndVLANWritersPassTheConnectorSuites(t *testing.T) {
	conformance.RunLinkWriter(t, func(t *testing.T) (connector.LinkWriter, string) {
		r, cli, _, _ := newWriters(t, "JE006A")
		return &hp1910.LinkWriter{R: r, CLI: cli}, "GigabitEthernet1/0/5"
	})
	conformance.RunVLANWriter(t, func(t *testing.T) (connector.VLANWriter, string, int, string) {
		r, cli, _, _ := newWriters(t, "JE006A")
		return &hp1910.VLANWriter{R: r, CLI: cli}, "GigabitEthernet1/0/5", 3900, "hpen-test"
	})
}

// Turning an access port on a VLAN other than 1 into a trunk keeps that VLAN
// as its untagged VLAN and does not leave VLAN 1 on the port; the restore
// brings back exactly the access port.
func TestTrunkAddKeepsTheUntaggedVLANAndRestoresExactly(t *testing.T) {
	ctx := context.Background()
	r, cli, _, c := newWriters(t, "JE006A")
	w := &hp1910.VLANWriter{R: r, CLI: cli}
	const port = "GigabitEthernet1/0/5"
	for _, id := range []int{3900, 3901} {
		if err := w.CreateVLAN(ctx, id, "hpen-test"); err != nil {
			t.Fatal(err)
		}
	}
	cur, err := w.ReadPortVLAN(ctx, port)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.ApplyPortVLAN(ctx, port, cur, "access", 3900); err != nil {
		t.Fatal(err)
	}
	orig, _ := w.ReadPortVLAN(ctx, port)
	if err := w.ApplyPortVLAN(ctx, port, orig, "trunk-add", 3901); err != nil {
		t.Fatal(err)
	}
	got, err := w.ReadPortVLAN(ctx, port)
	if err != nil || got.Native != 3900 || len(got.Tagged) != 1 || got.Tagged[0] != 3901 {
		t.Fatalf("%v %+v", err, got)
	}
	if users, _ := w.VLANUsers(ctx, 1); strings.Contains(strings.Join(users, ","), port+",") || users[len(users)-1] == port {
		t.Fatalf("VLAN 1 is still on the port: %v", users)
	}
	// a stale read is refused: the port is no longer what cur described
	if err := w.ApplyPortVLAN(ctx, port, cur, "access", 3901); !errors.Is(err, safety.ErrMutationBlocked) {
		t.Fatalf("stale state: %v", err)
	}
	if err := w.RestorePortVLAN(ctx, port, orig.Saved); err != nil {
		t.Fatal(err)
	}
	back, _ := w.ReadPortVLAN(ctx, port)
	if !w.PortVLANRestored(back, orig.Saved) || back.Native != 3900 || len(back.Tagged) != 0 {
		t.Fatalf("%+v", back)
	}
	for _, l := range c.Lines() {
		if l == "save" || strings.Contains(l, " all") || strings.Contains(l, " to ") {
			t.Fatalf("line %q was sent", l)
		}
	}
}

// A port whose stored configuration cannot be read or is of a kind that is
// never written gets no change at all.
func TestPortsThatAreNotWritableGetNoChange(t *testing.T) {
	ctx := context.Background()
	const port = "GigabitEthernet1/0/5"
	changes := func(c *hp1910test.FakeCLI) (n int) {
		for _, l := range c.Lines() {
			if strings.HasPrefix(l, "port ") || strings.HasPrefix(l, "undo ") || strings.HasPrefix(l, "speed") || strings.HasPrefix(l, "duplex") {
				n++
			}
		}
		return n
	}
	for name, prepare := range map[string]func(*hp1910test.FakeCLI){
		"aggregation member": func(c *hp1910test.FakeCLI) { c.JoinAggregation(port) },
		"hybrid":             func(c *hp1910test.FakeCLI) { c.MakeHybrid(port) },
		"unparseable":        func(c *hp1910test.FakeCLI) { c.Garble() },
	} {
		r, cli, _, c := newWriters(t, "JE006A")
		prepare(c)
		vw, lw := &hp1910.VLANWriter{R: r, CLI: cli}, &hp1910.LinkWriter{R: r, CLI: cli}
		if _, err := vw.ReadPortVLAN(ctx, port); !errors.Is(err, safety.ErrMutationBlocked) {
			t.Errorf("%s: ReadPortVLAN: %v", name, err)
		}
		if name != "hybrid" {
			if _, err := lw.ReadLink(ctx, port); !errors.Is(err, safety.ErrMutationBlocked) {
				t.Errorf("%s: ReadLink: %v", name, err)
			}
			if err := lw.WriteLink(ctx, port, connector.LinkSetting{Autoneg: "off", Speeds: "100", Duplex: "full"}); !errors.Is(err, safety.ErrMutationBlocked) {
				t.Errorf("%s: WriteLink: %v", name, err)
			}
		}
		if changes(c) != 0 {
			t.Errorf("%s: a change was sent: %v", name, c.Lines())
		}
	}
	// an uplink: refused before any login
	r, cli, _, c := newWriters(t, "JE006A")
	if _, err := (&hp1910.LinkWriter{R: r, CLI: cli}).ReadLink(ctx, "GigabitEthernet1/0/25"); !errors.Is(err, safety.ErrMutationBlocked) || c.Connections() != 0 {
		t.Fatalf("uplink: %v, %d connections", err, c.Connections())
	}
	// a forced gigabit link is never written
	if err := (&hp1910.LinkWriter{R: r, CLI: cli}).WriteLink(ctx, port, connector.LinkSetting{Autoneg: "off", Speeds: "1000", Duplex: "full"}); !errors.Is(err, safety.ErrMutationBlocked) {
		t.Fatalf("forced 1000: %v", err)
	}
}

// The reader works on SNMP alone; with the command line it adds CPU, memory
// and PoE power, and when the command line fails those stay unavailable.
func TestCommandLineReadsFillGapsAndFailClosed(t *testing.T) {
	ctx := context.Background()
	w, f, c := newWriter(t, "JG539A", nil)
	r := w.R
	snap, err := r.Fetch(ctx)
	if err != nil || snap.CPUPct.Known() || snap.Ports[0].PoE.DrawnWatts.Known() || c.Connections() != 0 {
		t.Fatalf("SNMP alone: %v", err)
	}
	r.CLI = w.CLI
	if snap, err = r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	cpu, _ := snap.CPUPct.Get()
	mem, _ := snap.MemPct.Get()
	watts, _ := snap.Ports[0].PoE.DrawnWatts.Get()
	volts, _ := snap.Ports[0].PoE.Volts.Get()
	if cpu != 6 || mem != 48 || watts != 11.592 || volts != 51.7 || snap.Ports[24].PoE != nil {
		t.Fatalf("cpu %v mem %v watts %v volts %v", cpu, mem, watts, volts)
	}
	for _, l := range c.Lines()[3:] {
		if !strings.HasPrefix(l, "display ") {
			t.Fatalf("a read sent %q", l)
		}
	}
	c.NoHiddenMode()
	if snap, err = r.Fetch(ctx); err != nil || snap.CPUPct.Known() || snap.Ports[0].PoE.DrawnWatts.Known() || len(snap.Ports) != 26 {
		t.Fatalf("a failed command line must leave the gaps and not fail the poll: %v", err)
	}
	if len(r.Partial()) == 0 || f.NonReadPDUs() != 0 {
		t.Fatal("no note about the failed command-line read")
	}
}

// Comware 7 needs no unlock: the login lands in the full command line. With
// NoUnlock nothing is sent to open it, the health reads understand that
// release's memory and PoE output, and a write goes through as before.
func TestComware7CommandLineNeedsNoUnlock(t *testing.T) {
	f := hp1910test.New(t, "S6X71A")
	f.AddPoE(true)
	c := f.StartCLI(t)
	c.Comware7()
	o := cliOptions(c)
	if _, err := hp1910.NewCLI(func() hp1910.CLIOptions { o2 := o; o2.NoUnlock = true; return o2 }()); err == nil {
		t.Fatal("an unlock command given together with NoUnlock was accepted")
	}
	o.UnlockCommand, o.UnlockPassword, o.NoUnlock = "", "", true
	cli, err := hp1910.NewCLI(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const port7 = "GigabitEthernet1/0/5"
	h, err := cli.Health(ctx, []string{port7})
	if err != nil {
		t.Fatal(err)
	}
	if h.CPUPct != 6 || h.MemPct != 48 || !h.PoE[port7].Enabled || h.PoE[port7].Detection != "delivering-power" || h.PoE[port7].Watts != 3.6 {
		t.Errorf("health: %+v", h)
	}
	w := &hp1910.PortWriter{R: f.Reader(t), CLI: cli}
	if err := w.WritePortSetting(ctx, port7, connector.SettingDescription, "hpen-test"); err != nil {
		t.Fatal(err)
	}
	for _, l := range c.Lines() {
		if l == hp1910test.UnlockCommand || l == hp1910test.UnlockPassword || l == "y" || l == "save" {
			t.Fatalf("line %q was sent to a command line that needs no unlock", l)
		}
	}
	// the same switch refuses a transport that still tries to unlock it
	old, _ := hp1910.NewCLI(cliOptions(c))
	if _, err := old.Health(ctx, nil); err == nil {
		t.Error("the unlock command was accepted by a Comware 7 command line")
	}
}
