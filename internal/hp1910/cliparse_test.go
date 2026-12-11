package hp1910

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../testdata/hp1910/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The parsers accept the manufacturer's printed examples (testdata/PROVENANCE.md).
func TestParsersReadTheDocumentedExamples(t *testing.T) {
	cfg, err := parsePortConfig("GigabitEthernet1/0/1", fixture(t, "display-this.h3c-example.txt"))
	if err != nil || cfg.LinkType != "hybrid" || len(cfg.Lines) != 4 || cfg.InAggregation {
		t.Fatalf("%v %+v", err, cfg)
	}
	cfg, err = parsePortConfig("GigabitEthernet1/0/5", strings.ReplaceAll(fixture(t, "display-this.trunk.synthetic.txt"), "\n", "\r\n"))
	if err != nil || cfg.LinkType != "trunk" || cfg.TrunkPVID != 20 || !reflect.DeepEqual(cfg.TrunkPermit, []int{20, 3900, 3901, 3902}) || cfg.Speed != "auto 100" || cfg.Duplex != "" {
		t.Fatalf("%v %+v", err, cfg)
	}
	// nothing displayed: an access port on VLAN 1 with default speed
	cfg, err = parsePortConfig("Ethernet1/0/2", "#\ninterface Ethernet1/0/2\n#\nreturn\n")
	if err != nil || cfg.LinkType != "access" || cfg.AccessVLAN != 1 || cfg.Speed != "" {
		t.Fatalf("%v %+v", err, cfg)
	}
	if mem, err := parseMemory(fixture(t, "display-memory.h3c-example.txt")); err != nil || mem != 48 {
		t.Fatalf("%v %v", mem, err)
	}
	// the printed CPU example is of a two-member stack: refused, not averaged
	if _, err := parseCPUUsage(fixture(t, "display-cpu-usage.h3c-example.txt")); err == nil {
		t.Fatal("two slots must be refused")
	}
	one := strings.Join(strings.Split(fixture(t, "display-cpu-usage.h3c-example.txt"), "\n")[:4], "\n")
	if cpu, err := parseCPUUsage(one); err != nil || cpu != 6 {
		t.Fatalf("%v %v", cpu, err)
	}
	poe, err := parsePoEInterface(fixture(t, "display-poe-interface.h3c-example.txt"))
	if err != nil || !poe.Enabled || poe.Detection != "delivering-power" || poe.Watts != 11.592 || poe.Volts != 51.7 || poe.Amps != 0.244 {
		t.Fatalf("%v %+v", err, poe)
	}
}

// What two real Comware 7 switches printed on their consoles (HPE Networking
// CW 2050 and CW 2150, Version 7.1.070; testdata/PROVENANCE.md). The captures
// have an empty line after every line, as the console gave them.
func TestParsersReadRealComware7Output(t *testing.T) {
	if cpu, err := parseCPUUsage(fixture(t, "cw2050-display-cpu-usage.txt")); err != nil || cpu != 25 {
		t.Errorf("cpu: %v %v", cpu, err)
	}
	// the memory table ends its "Mem:" row with the free ratio: 43.9% and 51.7% free
	if mem, err := parseMemory(fixture(t, "cw2050-display-memory.txt")); err != nil || mem != 56.1 {
		t.Errorf("memory, CW 2050: %v %v", mem, err)
	}
	if mem, err := parseMemory(fixture(t, "cw2150-display-memory.txt")); err != nil || mem != 48.3 {
		t.Errorf("memory, CW 2150: %v %v", mem, err)
	}
	two := fixture(t, "cw2050-display-memory.txt")
	if _, err := parseMemory(two + strings.Replace(two, "Slot 1:", "Slot 2:", 1)); err == nil {
		t.Error("the memory of two slots must be refused, not averaged")
	}
	// a port powering an access point: other field names and capitals than the documented Comware 5 form
	poe, err := parsePoEInterface(fixture(t, "cw2050-display-poe-interface.txt"))
	if err != nil || !poe.Enabled || poe.Detection != "delivering-power" || poe.Watts != 3.6 || poe.Volts != 55.6 || poe.Amps != 0.066 {
		t.Errorf("poe: %v %+v", err, poe)
	}
	// a switch without PoE answers one line; that is not a reading
	if _, err := parsePoEInterface(fixture(t, "cw2150-display-poe-interface.txt")); err == nil {
		t.Error("\"PoE is disabled.\" was read as a port's PoE state")
	}
	// "display current-configuration interface <port>" prints the form "display this" is documented to
	cfg, err := parsePortConfig("GigabitEthernet1/0/1", fixture(t, "cw2050-display-current-configuration-interface.txt"))
	if err != nil || cfg.LinkType != "access" || cfg.AccessVLAN != 1 || !reflect.DeepEqual(cfg.Lines, []string{"poe enable"}) {
		t.Errorf("port configuration, CW 2050: %v %+v", err, cfg)
	}
	cfg, err = parsePortConfig("GigabitEthernet1/0/2", fixture(t, "cw2150-display-current-configuration-interface.txt"))
	if err != nil || cfg.LinkType != "access" || len(cfg.Lines) != 0 {
		t.Errorf("port configuration, CW 2150: %v %+v", err, cfg)
	}
}

// Anything that is not the documented shape is an error naming the command.
func TestParsersRefuseWhatTheyDoNotUnderstand(t *testing.T) {
	good := fixture(t, "display-this.trunk.synthetic.txt")
	for name, out := range map[string]string{
		"empty":              "",
		"no return":          strings.Replace(good, "return\n", "", 1),
		"another port":       strings.Replace(good, "1/0/5", "1/0/6", 1),
		"unindented line":    strings.Replace(good, " speed auto 100", "speed auto 100", 1),
		"paged":              strings.Replace(good, " port trunk pvid vlan 20\n", " port trunk pvid vlan 20\n  ---- More ----\n", 1),
		"unknown speed":      strings.Replace(good, "speed auto 100", "speed 2500", 1),
		"unknown link type":  strings.Replace(good, "link-type trunk", "link-type qinq", 1),
		"bad range":          strings.Replace(good, "3900 to 3902", "3902 to 3900", 1),
		"dangling to":        strings.Replace(good, "3900 to 3902", "3900 to", 1),
		"unknown trunk line": strings.Replace(good, " port trunk pvid vlan 20", " port trunk something 20", 1),
		"error text":         " % Unrecognized command found at '^' position.\n",
	} {
		if _, err := parsePortConfig("GigabitEthernet1/0/5", out); err == nil || !strings.Contains(err.Error(), "display this") {
			t.Errorf("%s: %v", name, err)
		}
	}
	poe := fixture(t, "display-poe-interface.h3c-example.txt")
	for name, out := range map[string]string{
		"no power":   strings.Replace(poe, "Port Current Power", "Port Something", 1),
		"other unit": strings.Replace(poe, "11592    mW", "11592    W", 1),
		"no state":   strings.Replace(poe, ": enabled", ": maybe", 1),
		"twice":      poe + poe,
		"negative":   strings.Replace(poe, "244 ", "-244", 1),
		"nothing":    "",
	} {
		if _, err := parsePoEInterface(out); err == nil || !strings.Contains(err.Error(), "display poe interface") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := parseMemory("Used Rate: 480%\n"); err == nil {
		t.Error("480% accepted")
	}
	if _, err := parseMemory("nothing\n"); err == nil || !strings.Contains(err.Error(), "display memory") {
		t.Errorf("%v", err)
	}
}

func TestAllowlistShapes(t *testing.T) {
	for _, ok := range [][2]string{
		{"user", "system-view"}, {"user", "display cpu-usage"}, {"user", "display memory"}, {"user", "display poe interface GigabitEthernet1/0/3"},
		{"system", "interface Ethernet1/0/24"}, {"system", "vlan 3900"}, {"system", "undo vlan 3900"},
		{"vlan", "name hpen-test 1"},
		{"interface", "display this"}, {"interface", "port link-type trunk"}, {"interface", "port link-type access"},
		{"interface", "port access vlan 3900"}, {"interface", "undo port access vlan"}, {"interface", "port trunk permit vlan 3900"},
		{"interface", "undo port trunk permit vlan 1"}, {"interface", "port trunk pvid vlan 20"}, {"interface", "undo port trunk pvid"},
		{"interface", "speed 100"}, {"interface", "speed auto 1000"}, {"interface", "undo speed"}, {"interface", "duplex half"}, {"interface", "undo duplex"},
	} {
		if err := checkLine(ok[0], ok[1]); err != nil {
			t.Errorf("%s %q refused: %v", ok[0], ok[1], err)
		}
	}
	for _, bad := range [][2]string{
		{"user", "save"}, {"user", "reboot"}, {"user", "display current-configuration"}, {"user", "display saved-configuration"},
		{"user", "display poe interface Vlan-interface1"}, {"user", "display this"}, {"user", "display cpu-usage | include x"},
		{"system", "vlan 1"}, {"system", "undo vlan 1"}, {"system", "vlan 4095"}, {"system", "vlan all"}, {"system", "undo vlan all"},
		{"system", "vlan 2 to 10"}, {"system", "interface Vlan-interface1"}, {"system", "interface Bridge-Aggregation1"}, {"system", "save"},
		{"system", "local-user x"}, {"system", "display this"}, {"system", "undo interface Ethernet1/0/1"},
		{"vlan", "name"}, {"vlan", "name a?"}, {"vlan", "name " + strings.Repeat("x", 33)}, {"vlan", "port Ethernet1/0/1"}, {"vlan", "description x"},
		{"interface", "port link-type hybrid"}, {"interface", "undo port link-type"}, {"interface", "port trunk permit vlan all"},
		{"interface", "port trunk permit vlan 2 to 5"}, {"interface", "port trunk permit vlan 2 3"}, {"interface", "port access vlan 0"},
		{"interface", "port access vlan 4095"}, {"interface", "port hybrid vlan 2 tagged"}, {"interface", "speed 2500"}, {"interface", "duplex auto"},
		{"interface", "speed auto 10 100"}, {"interface", "port link-aggregation group 1"}, {"interface", "undo port link-aggregation group"},
		{"interface", "save"}, {"interface", "quit"}, {"interface", "display current-configuration"}, {"interface", "display this | include x"},
		{"interface", "stp disable"}, {"interface", "undo port trunk permit vlan all"},
		{"other", "shutdown"},
	} {
		if err := checkLine(bad[0], bad[1]); err == nil {
			t.Errorf("%s %q allowed", bad[0], bad[1])
		}
	}
}
