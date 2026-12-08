package conformance

import (
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func TestFakeSwitchPassesTheSuite(t *testing.T) {
	RunSwitch(t, func(t *testing.T) connector.SwitchReader { return NewFakeSwitch(4) })
}

// The suite must reject readers that break the contract, or passing it means nothing.
func TestTheChecksRejectBrokenReaders(t *testing.T) {
	good := connector.Identity{Layout: []model.PortSpec{{NativeID: "1/1/1"}, {NativeID: "1/1/2"}}}
	now := time.Now()
	snap := func(mut func(*model.SwitchSnapshot)) model.SwitchSnapshot {
		s := model.SwitchSnapshot{Source: "x", ObservedAt: now, Health: model.SourceOK, Ports: []model.Port{{NativeID: "1/1/1"}, {NativeID: "1/1/2"}}}
		mut(&s)
		return s
	}
	lo, hi := now.Add(-time.Second), now.Add(time.Second)
	if err := CheckSnapshot(snap(func(*model.SwitchSnapshot) {}), good, lo, hi); err != nil {
		t.Fatalf("a correct snapshot was rejected: %v", err)
	}
	for name, mut := range map[string]func(*model.SwitchSnapshot){
		"unhealthy":      func(s *model.SwitchSnapshot) { s.Health = model.SourceUnreachable },
		"stale":          func(s *model.SwitchSnapshot) { s.ObservedAt = now.Add(-time.Hour) },
		"no source":      func(s *model.SwitchSnapshot) { s.Source = "" },
		"missing a port": func(s *model.SwitchSnapshot) { s.Ports = s.Ports[:1] },
		"wrong order":    func(s *model.SwitchSnapshot) { s.Ports[0], s.Ports[1] = s.Ports[1], s.Ports[0] },
		"unnamed port":   func(s *model.SwitchSnapshot) { s.Ports[0].NativeID = "" },
	} {
		if err := CheckSnapshot(snap(mut), good, lo, hi); err == nil {
			t.Errorf("%s: a broken snapshot was accepted", name)
		}
	}
	for name, id := range map[string]connector.Identity{
		"empty":     {},
		"duplicate": {Layout: []model.PortSpec{{NativeID: "1/1/1"}, {NativeID: "1/1/1"}}},
		"unnamed":   {Layout: []model.PortSpec{{NativeID: ""}}},
	} {
		if err := CheckIdentity(id); err == nil {
			t.Errorf("%s: a broken identity was accepted", name)
		}
	}
}

func TestFakeAPPassesTheSuite(t *testing.T) {
	RunAP(t, func(t *testing.T) connector.APReader { return NewFakeAP("AP47") })
}

func TestAPChecksRejectBrokenReaders(t *testing.T) {
	now := time.Now()
	lo, hi := now.Add(-time.Second), now.Add(time.Second)
	good := func(mut func(*model.APSnapshot)) model.APSnapshot {
		s := model.APSnapshot{Source: "x", ObservedAt: now, Health: model.SourceOK, Radios: []model.APRadio{{Band: "2.4"}, {Band: "5"}}}
		mut(&s)
		return s
	}
	if err := CheckAPSnapshot(good(func(*model.APSnapshot) {}), lo, hi); err != nil {
		t.Fatalf("a correct snapshot was rejected: %v", err)
	}
	for name, mut := range map[string]func(*model.APSnapshot){
		"unhealthy":      func(s *model.APSnapshot) { s.Health = model.SourceUnreachable },
		"stale":          func(s *model.APSnapshot) { s.ObservedAt = now.Add(-time.Hour) },
		"no source":      func(s *model.APSnapshot) { s.Source = "" },
		"bad band":       func(s *model.APSnapshot) { s.Radios[0].Band = "5ghz" },
		"duplicate band": func(s *model.APSnapshot) { s.Radios[1].Band = "2.4" },
		"bare-hex client": func(s *model.APSnapshot) {
			s.Clients = []model.APClient{{MAC: "AABBCCDDEEFF"}}
		},
	} {
		if err := CheckAPSnapshot(good(mut), lo, hi); err == nil {
			t.Errorf("%s: a broken snapshot was accepted", name)
		}
	}
	if CheckAPIdentity(connector.APIdentity{}) == nil || CheckAPIdentity(connector.APIdentity{Model: "x", Bands: []string{"7"}}) == nil {
		t.Error("broken identities were accepted")
	}
}

func TestFakePortWriterPassesTheSuite(t *testing.T) {
	RunPortWriter(t, func(t *testing.T) (connector.PortWriter, string) { return NewFakePortWriter(), "1" })
}

func TestFakeLinkWriterPassesTheSuite(t *testing.T) {
	RunLinkWriter(t, func(t *testing.T) (connector.LinkWriter, string) { return NewFakeLinkWriter(), "1" })
}

func TestFakeVLANWriterPassesTheSuite(t *testing.T) {
	RunVLANWriter(t, func(t *testing.T) (connector.VLANWriter, string, int, string) {
		return NewFakeVLANWriter(), "p1", 3901, "hpen-conf"
	})
}

func TestFakeLEDWriterPassesTheSuite(t *testing.T) {
	RunLEDWriter(t, func(t *testing.T) connector.LEDWriter { return NewFakeLEDWriter() })
}

func TestFakeRadioWriterPassesTheSuite(t *testing.T) {
	RunRadioWriter(t, func(t *testing.T) (connector.RadioWriter, string, string, string) {
		return NewFakeRadioWriter("157"), "5", "channel", "36"
	})
}

func TestFakeWLANWriterPassesTheSuite(t *testing.T) {
	RunWLANWriter(t, func(t *testing.T) (connector.WLANWriter, connector.WLANSpec) {
		return NewFakeWLANWriter(), connector.WLANSpec{SSID: "conf-net", Bands: []string{"24"}, Hidden: true,
			Security: "wpa2-psk", PSK: "conformance-pass", APID: "ap-1"}
	})
}
