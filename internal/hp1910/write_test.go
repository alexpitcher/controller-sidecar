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
		{testPort, "port access vlan 2"},
		{testPort, "speed 100"},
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
	} {
		o := good
		edit(&o)
		if _, err := hp1910.NewCLI(o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
