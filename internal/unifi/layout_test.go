package unifi

import (
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func count(l Layout, role string) (n int) {
	for _, p := range l.Ports {
		if p.Role == role {
			n++
		}
	}
	return
}

func TestEAVLayoutMatchesSpecAndControllerDB(t *testing.T) {
	l := Personas["EAV-XG-24-PoE"].Layout()
	d := loadDB(t)["EAV-XG-24-PoE"]
	if len(l.Ports) != d.Network.NumberOfPorts {
		t.Fatalf("layout has %d ports, controller DB says %d", len(l.Ports), d.Network.NumberOfPorts)
	}
	if count(l, "access") != 24 || count(l, "high-speed") != 4 || count(l, "management") != 1 {
		t.Fatalf("roles: %d access, %d high-speed, %d mgmt", count(l, "access"), count(l, "high-speed"), count(l, "management"))
	}
	// DB port groups: standard 1-24, sfp28 25-28
	if d.Network.Ports["standard"] != "1-24" || d.Network.Ports["sfp28"] != "25-28" {
		t.Fatalf("DB port groups changed: %v", d.Network.Ports)
	}
	for _, p := range l.Ports {
		switch {
		case p.Idx <= 24:
			if p.Role != "access" || p.Connector != "RJ45" || p.PoEMaxWatts != 90 || p.SpeedsMbps[len(p.SpeedsMbps)-1] != 10000 {
				t.Errorf("access port wrong: %+v", p)
			}
		case p.Idx <= 28:
			if p.Role != "high-speed" || p.Connector != "QSFP28" || p.PoEMaxWatts != 0 || p.SpeedsMbps[len(p.SpeedsMbps)-1] != 100000 {
				t.Errorf("high-speed port wrong: %+v", p)
			}
		default:
			if p.Idx != 29 || p.Role != "management" || p.PoEMaxWatts != 0 {
				t.Errorf("port 29 wrong: %+v", p)
			}
		}
	}
	if l.MinNetworkVersion != "" {
		t.Error("no source states an EAV min Network version; must stay empty")
	}
}

func TestE7LayoutMatchesSpecAndControllerDB(t *testing.T) {
	l := Personas["E7"].Layout()
	d := loadDB(t)["E7"]
	if l.MinNetworkVersion != "9.2.87" || d.MinAdopt["net"] != "9.2.87" {
		t.Errorf("min version: layout %q, DB %q", l.MinNetworkVersion, d.MinAdopt["net"])
	}
	if len(l.Ports) != d.Network.NumberOfPorts {
		t.Errorf("ports: layout %d, DB %d", len(l.Ports), d.Network.NumberOfPorts)
	}
	want := map[string]struct{ nss, width int }{"ng": {2, 40}, "na": {4, 320}, "6e": {4, 320}}
	if len(l.Radios) != 3 {
		t.Fatalf("radios = %d", len(l.Radios))
	}
	for _, r := range l.Radios {
		w := want[r.Radio]
		if r.NSS != w.nss || r.MaxWidthMHz != w.width {
			t.Errorf("%s: %+v", r.Radio, r)
		}
		db := d.Network.Radios[r.Radio]
		if r.AntennaGain != db.Gain || r.MaxTxPower != db.MaxPower {
			t.Errorf("%s: gain/power %d/%d != DB %d/%d", r.Radio, r.AntennaGain, r.MaxTxPower, db.Gain, db.MaxPower)
		}
	}
	// the documented AP47 mismatch must not be hidden: 2.4 GHz is 2x2 here
	if l.Radios[0].NSS != 2 {
		t.Error("E7 2.4 GHz is 2x2; never inflate to match AP47")
	}
	if !l.Ports[0].IsUplink {
		t.Errorf("ports: %+v", l.Ports)
	}
}

func TestFallbackSwitchMatchesControllerDB(t *testing.T) {
	d := loadDB(t)["USW-EnterpriseXG-24"]
	if d.Network.NumberOfPorts != 26 || d.Network.Model != "USXG24" {
		t.Fatalf("DB drifted: %+v", d.Network)
	}
}

func TestInformRadioTableUsesVerifiedUpstreamKeys(t *testing.T) {
	rows := Personas["E7"].Layout().InformRadioTable()
	keys := []string{"name", "radio", "ht", "min_txpower", "max_txpower", "nss", "radio_caps", "antenna_gain"}
	for _, r := range rows {
		if len(r) != len(keys) {
			t.Errorf("unexpected key set: %v", r)
		}
		for _, k := range keys {
			if _, ok := r[k]; !ok {
				t.Errorf("missing %q", k)
			}
		}
	}
	if rows[2]["radio"] != "6e" || rows[2]["ht"] != "320" {
		t.Errorf("6 GHz row: %v", rows[2])
	}
	if Personas["EAV-XG-24-PoE"].Layout().InformRadioTable() != nil {
		t.Error("a switch has no radio table")
	}
}

// The port-translation manifest may only target ports the persona has.
func TestEAVPortMapTargetsExistingPersonaPorts(t *testing.T) {
	b, err := os.ReadFile("../../mapping/cx6300m-24sr10-to-eav-xg-24-poe.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Ports []struct {
			Native string `yaml:"native"`
			Idx    int    `yaml:"idx"`
			Uplink bool   `yaml:"uplink"`
		} `yaml:"ports"`
	}
	if err := yaml.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	idx := map[int]PortDesc{}
	for _, p := range Personas["EAV-XG-24-PoE"].Layout().Ports {
		idx[p.Idx] = p
	}
	for _, e := range m.Ports {
		p, ok := idx[e.Idx]
		if !ok {
			t.Errorf("%s -> idx %d does not exist on the persona", e.Native, e.Idx)
			continue
		}
		if e.Uplink != (p.Role == "high-speed") {
			t.Errorf("%s -> idx %d uplink flag disagrees with persona role %s", e.Native, e.Idx, p.Role)
		}
	}
	if !strings.Contains(string(b), "uidb") {
		t.Error("mapping header must cite its numbering source")
	}
}
