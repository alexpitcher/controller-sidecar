package apintent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const baseline = `radio.1.channel=auto
radio.2.channel=auto
radio.2.txpower_mode=auto
radio.3.channel=auto
resolv.host.1.name=hpen-e7-test
`

// the line shapes are the ones recorded in docs/15 rows 15 and 16
const withWLAN = baseline + `aaa.1.status=disabled
aaa.2.status=disabled
wireless.1.devname=ath0
wireless.1.status=enabled
wireless.1.authmode=<redacted>
wireless.1.security=none
wireless.1.ssid=LabNet
wireless.1.hide_ssid=false
wireless.1.parent=wifi-na
wireless.2.devname=ath1
wireless.2.status=enabled
wireless.2.security=none
wireless.2.ssid=LabNet
wireless.2.parent=wifi-ng
aaa.1.ssid=LabNet
`

func TestParseKeepsOnlyUnderstoodLines(t *testing.T) {
	st := Parse(withWLAN)
	w := st.WLANs["LabNet"]
	if !w.Enabled || w.Hide || w.Security != "none" || strings.Join(w.Bands, ",") != "24,5" {
		t.Fatalf("%+v", w)
	}
	if st.Channels["5"] != "auto" || len(st.Channels) != 3 {
		t.Fatalf("%v", st.Channels)
	}
}

func TestChannelChangeBecomesAnOpAndAutoClearsIt(t *testing.T) {
	ops, skipped := Diff(Parse(baseline), Parse(strings.Replace(baseline, "radio.2.channel=auto", "radio.2.channel=36", 1)))
	if len(ops) != 1 || ops[0].Kind != "radio-channel" || ops[0].Band != "5" || ops[0].Value != "36" {
		t.Fatalf("%+v", ops)
	}
	ops, skipped = Diff(Parse(strings.Replace(baseline, "radio.2.channel=auto", "radio.2.channel=36", 1)), Parse(baseline))
	if len(ops) != 1 || ops[0].Kind != "radio-channel" || ops[0].Value != "auto" || len(skipped) != 0 {
		t.Fatalf("going back to auto clears the override: %+v %v", ops, skipped)
	}
	if ops, _ := Diff(Parse(baseline), Parse(baseline)); len(ops) != 0 {
		t.Fatal("auto to auto writes nothing")
	}
}

func TestWLANLifecycle(t *testing.T) {
	ops, _ := Diff(Parse(baseline), Parse(withWLAN))
	if len(ops) != 1 || ops[0].Kind != "wlan-create" || ops[0].WLAN.SSID != "LabNet" {
		t.Fatalf("create: %+v", ops)
	}
	// UniFi disabling or deleting a WLAN removes all of its lines: a removal (the worker
	// deletes it in production, switches it off on a lab-owned AP)
	ops, _ = Diff(Parse(withWLAN), Parse(baseline))
	if len(ops) != 1 || ops[0].Kind != "wlan-remove" {
		t.Fatalf("vanish: %+v", ops)
	}
	hidden := strings.Replace(withWLAN, "wireless.1.hide_ssid=false", "wireless.1.hide_ssid=true", 1)
	ops, _ = Diff(Parse(withWLAN), Parse(hidden))
	if len(ops) != 1 || ops[0].Kind != "wlan-hide" || !ops[0].WLAN.Hide {
		t.Fatalf("hide: %+v", ops)
	}
}

func TestSecuredWLANIsReportedNotInvented(t *testing.T) {
	secured := strings.ReplaceAll(withWLAN, "security=none", "security=wpapsk")
	ops, skipped := Diff(Parse(baseline), Parse(secured))
	if len(ops) != 0 || len(skipped) != 1 || !strings.Contains(skipped[0], "not carried") {
		t.Fatalf("%+v %v", ops, skipped)
	}
}

func TestNoChangeNoOps(t *testing.T) {
	if ops, sk := Diff(Parse(withWLAN), Parse(withWLAN)); len(ops)+len(sk) != 0 {
		t.Fatalf("%+v %v", ops, sk)
	}
}

// Observed on 11.1.61 (docs/11): a WPA2-PSK WLAN still says wireless.N.security=none;
// only aaa.N.* shows the security. It must never be created open in Mist.
const wpa2 = baseline + `aaa.1.status=enabled
aaa.1.br.devname=br0.3901
aaa.1.ssid=LabNet
aaa.1.wpa=2
aaa.1.wpa.psk=SYNTHETIC-PASSPHRASE
wireless.1.status=enabled
wireless.1.ssid=LabNet
wireless.1.hide_ssid=false
wireless.1.parent=wifi-na
wireless.1.security=none
`

func TestWPA2PSKWLANIsCarriedAsPSKNeverOpenAndNeverLeaksThePassphrase(t *testing.T) {
	st := Parse(wpa2)
	w := st.WLANs["LabNet"]
	if w.Security != "wpa2-psk" || w.PSK != "SYNTHETIC-PASSPHRASE" || w.VLAN != 3901 {
		t.Fatalf("parsed %v", w)
	}
	ops, skipped := Diff(Parse(baseline), st)
	if len(ops) != 1 || ops[0].Kind != "wlan-create" || len(skipped) != 0 {
		t.Fatalf("ops=%v skipped=%v", ops, skipped)
	}
	for _, out := range []string{fmt.Sprintf("%+v", st), fmt.Sprintf("%#v", w), ops[0].String(), fmt.Sprint(ops[0])} {
		if strings.Contains(out, "SYNTHETIC-PASSPHRASE") {
			t.Fatalf("the passphrase leaked into %q", out)
		}
	}
	b, _ := json.Marshal(st)
	if strings.Contains(string(b), "SYNTHETIC-PASSPHRASE") {
		t.Fatal("the passphrase must not be persisted")
	}
}

// Anything that is not plain WPA2-PSK with a usable passphrase fails closed.
func TestWPA3OrBadPassphraseFailsClosed(t *testing.T) {
	for name, text := range map[string]string{
		"short": strings.Replace(wpa2, "SYNTHETIC-PASSPHRASE", "short", 1),
		"mode":  strings.Replace(wpa2, "aaa.1.wpa=2", "aaa.1.wpa=1", 1),
	} {
		if ops, _ := Diff(Parse(baseline), Parse(text)); len(ops) != 0 {
			t.Fatalf("%s: wrote %v", name, ops)
		}
	}
}

func TestMissingAAAFailsClosedAndOpenWLANCarriesItsVLAN(t *testing.T) {
	noAAA := strings.Replace(withWLAN, "aaa.1.status=disabled\naaa.2.status=disabled\n", "", 1)
	if ops, _ := Diff(Parse(baseline), Parse(noAAA)); len(ops) != 0 {
		t.Fatalf("an WLAN with no aaa lines is not provably open: %v", ops)
	}
	open := strings.Replace(withWLAN, "aaa.1.status=disabled", "aaa.1.status=disabled\naaa.1.br.devname=br0.3901", 1)
	if v := Parse(open).WLANs["LabNet"].VLAN; v != 3901 {
		t.Fatalf("vlan = %d", v)
	}
}

// Observed on 11.1.61 (docs/11): custom power is txpower_mode=custom + txpower=N;
// a switched-off band is txpower_mode=disabled. low/medium/high are not mapped.
func TestRadioPowerAndBandDisableFromObservedLines(t *testing.T) {
	cur := baseline + "radio.2.txpower_mode=custom\nradio.2.txpower=17\nradio.3.txpower_mode=disabled\nradio.1.txpower_mode=medium\n"
	ops, _ := Diff(Parse(baseline), Parse(cur))
	var got []string
	for _, o := range ops {
		got = append(got, o.String())
	}
	want := []string{"radio band 24 disabled=true", "radio band 5 power 17 dBm", "radio band 6 power 12 dBm"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("ops = %v", got)
	}
	back, _ := Diff(Parse(cur), Parse(baseline))
	if len(back) != 3 || back[0].String() != "radio band 24 disabled=false" || back[1].String() != "radio band 5 power auto" || back[2].String() != "radio band 6 power auto" {
		t.Fatalf("re-enable = %v", back)
	}
}

// Observed on 11.1.61: a WPA2/WPA3 transition WLAN on 2.4/5/6 GHz has
// transition=enabled on the 2.4/5 VAPs and a WPA3-only 6 GHz VAP carrying the
// passphrase as sae.psk.1.psk.
const transition = baseline + `aaa.1.status=enabled
aaa.1.wpa=2
aaa.1.wpa.psk=SYNTHETIC-PASSPHRASE
aaa.1.wpa3.support=enabled
aaa.1.wpa3.transition=enabled
aaa.3.status=enabled
aaa.3.wpa3.support=enabled
aaa.3.wpa3.transition=disabled
aaa.3.sae.psk.1.psk=SYNTHETIC-PASSPHRASE
wireless.1.status=enabled
wireless.1.ssid=LabNet
wireless.1.parent=wifi-na
wireless.1.security=none
wireless.3.status=enabled
wireless.3.ssid=LabNet
wireless.3.parent=wifi-6e
wireless.3.security=none
`

func TestTransitionAndWPA3ClassesAreCarried(t *testing.T) {
	w := Parse(transition).WLANs["LabNet"]
	if w.Security != "wpa2-wpa3-psk" || w.PSK != "SYNTHETIC-PASSPHRASE" || strings.Join(w.Bands, ",") != "5,6" {
		t.Fatalf("transition parsed as %v", w)
	}
	only6 := strings.ReplaceAll(strings.Replace(transition, "wireless.1.ssid=LabNet", "wireless.1.ssid=Other", 1), "x", "x")
	if o := Parse(only6).WLANs["LabNet"]; o.Security != "wpa3-psk" {
		t.Fatalf("a 6 GHz-only SSID is WPA3: %v", o)
	}
	// a 6 GHz VAP that is not WPA3 fails closed
	bad := strings.Replace(transition, "aaa.3.wpa3.support=enabled", "aaa.3.wpa3.support=disabled", 1)
	if b := Parse(bad).WLANs["LabNet"]; b.Security != "secured-or-unknown" {
		t.Fatalf("%v", b)
	}
}

// Existing WLANs follow later UniFi edits: VLAN, bands and passphrase/class.
func TestExistingWLANVLANBandAndAuthChangesBecomeOps(t *testing.T) {
	p := Parse(wpa2)
	c := strings.Replace(wpa2, "br0.3901", "br0.3902", 1)
	c = strings.Replace(c, "SYNTHETIC-PASSPHRASE", "SYNTHETIC-NEW-PASSPHRASE", 1)
	c += "wireless.2.status=enabled\nwireless.2.ssid=LabNet\nwireless.2.parent=wifi-ng\nwireless.2.security=none\naaa.2.status=enabled\naaa.2.wpa=2\naaa.2.wpa.psk=SYNTHETIC-NEW-PASSPHRASE\n"
	ops, skipped := Diff(p, Parse(c))
	var got []string
	for _, o := range ops {
		got = append(got, o.Kind)
	}
	if strings.Join(got, ",") != "wlan-vlan,wlan-auth,wlan-bands" || len(skipped) != 0 {
		t.Fatalf("ops=%v skipped=%v", got, skipped)
	}
	// a secured WLAN is never turned open by an edit
	open := strings.Replace(wpa2, "aaa.1.wpa=2\naaa.1.wpa.psk=SYNTHETIC-PASSPHRASE\n", "", 1)
	open = strings.Replace(open, "aaa.1.status=enabled", "aaa.1.status=disabled", 1)
	if ops, sk := Diff(p, Parse(open)); len(ops) != 0 || len(sk) != 1 {
		t.Fatalf("secured -> open must not be written: %v %v", ops, sk)
	}
}

// Probe 2 / 4 (2a4fcc6): ht drives the ieee_mode suffix; low/medium/high carry no
// dBm on the wire, so they map through the documented PowerLevels policy.
func TestWidthFromIEEEModeAndPowerLevels(t *testing.T) {
	cur := baseline + "radio.2.ieee_mode=11naht80\nradio.3.ieee_mode=11nght40\nradio.1.txpower_mode=high\nradio.2.txpower_mode=low\n"
	ops, _ := Diff(Parse(baseline), Parse(cur))
	var got []string
	for _, o := range ops {
		got = append(got, o.String())
	}
	want := "radio band 24 width 40 MHz|radio band 5 width 80 MHz|radio band 5 power 8 dBm|radio band 6 power 17 dBm"
	if strings.Join(got, "|") != want {
		t.Fatalf("ops = %v", got)
	}
}

func TestRestoredStateWithoutWidthsNeverWritesWidth(t *testing.T) {
	old := Parse(baseline)
	old.Width = nil // state persisted by a build that did not record widths
	cur := Parse(baseline + "radio.2.ieee_mode=11naht40\n")
	for _, o := range func() []Op { o, _ := Diff(old, cur); return o }() {
		if o.Kind == "radio-bandwidth" {
			t.Fatalf("baseline width was written: %v", o)
		}
	}
}

func TestControllerInternalNetworksAreNotWiFiNetworks(t *testing.T) {
	text := baseline + `wireless.1.ssid=element-3900882e8455747b
wireless.1.status=enabled
wireless.1.security=none
wireless.1.parent=wifi-na
wireless.2.ssid=vwire-a9b3667ca7f18933
wireless.2.status=enabled
wireless.2.security=none
wireless.2.parent=wifi-ng
wireless.3.ssid=Home
wireless.3.status=enabled
wireless.3.security=none
wireless.3.parent=wifi-na
`
	st := Parse(text)
	if len(st.WLANs) != 1 || st.WLANs["Home"].SSID != "Home" {
		t.Fatalf("%v", st.WLANs)
	}
}

// 320 MHz on 6 GHz (Wi-Fi 7): the maintainer confirms Mist accepts it.
func TestSixGHzWidth320IsRead(t *testing.T) {
	cur := baseline + "radio.1.ieee_mode=11axht320\n"
	ops, _ := Diff(Parse(baseline), Parse(cur))
	if len(ops) != 1 || ops[0].String() != "radio band 6 width 320 MHz" {
		t.Fatalf("ops = %v", ops)
	}
}

func TestWLANIsolationUAPSDAndFastRoamEdgesRespectLegacyBaseline(t *testing.T) {
	baseCfg := baseline + `aaa.1.status=disabled
aaa.1.ft.status=disabled
wireless.1.ssid=LabWiFi
wireless.1.status=enabled
wireless.1.security=none
wireless.1.parent=wifi-na
wireless.1.l2_isolation=disabled
wireless.1.uapsd=enabled
`
	cur := Parse(baseCfg)
	// Simulate an older persisted state without *Known flags: must NOT emit spurious edits at upgrade!
	legacy := State{
		Channels: cur.Channels, Width: cur.Width, Power: cur.Power, Disabled: cur.Disabled,
		WLANs: map[string]WLAN{"LabWiFi": {SSID: "LabWiFi", Enabled: true, Security: "none", Bands: []string{"5"}}},
	}
	if ops, _ := Diff(legacy, cur); len(ops) != 0 {
		t.Fatalf("upgrading from legacy state must not overwrite household WLAN flags, got %v", ops)
	}

	// Flipping all three in UniFi after baseline produces exact edge-triggered ops.
	toggled := strings.NewReplacer(
		"wireless.1.l2_isolation=disabled", "wireless.1.l2_isolation=enabled",
		"wireless.1.uapsd=enabled", "wireless.1.uapsd=disabled",
		"aaa.1.ft.status=disabled", "aaa.1.ft.status=enabled",
	).Replace(baseCfg)
	ops, _ := Diff(cur, Parse(toggled))
	if len(ops) != 3 {
		t.Fatalf("want 3 ops, got %v", ops)
	}
	got := map[string]WLAN{}
	for _, o := range ops {
		got[o.Kind] = o.WLAN
	}
	if !got["wlan-isolation"].Isolation || got["wlan-uapsd"].UAPSD || !got["wlan-roam"].FastRoam {
		t.Fatalf("unexpected parsed flags: %+v", got)
	}
}

func TestWidthRegexReads240(t *testing.T) {
	for in, want := range map[string]string{"11naht240": "240", "11naht160": "160", "11naht320": "320", "11nght20": "20"} {
		m := widthRe.FindStringSubmatch(in)
		if m == nil || m[1] != want {
			t.Errorf("%s: %v", in, m)
		}
	}
}
