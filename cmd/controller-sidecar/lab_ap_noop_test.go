package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

func TestAllUnchanged(t *testing.T) {
	if !allUnchanged("unchanged; unchanged") || !allUnchanged("unchanged") {
		t.Fatal("all-unchanged steps must be reported as nothing written")
	}
	if allUnchanged("unchanged; was true, verified=true") || allUnchanged("") {
		t.Fatal("any real write (or no result) must not be reported as nothing written")
	}
}

// Issue #14, through the real guards and the conformance fakes: a Wi-Fi network
// and a radio channel the access point already holds are "already in place" in
// a dry run too and are not counted; what is missing is counted the same in
// both modes, including by an applying start that follows a dry-run start.
func TestAPDryRunCountsOnlyWhatAnApplyingRunWouldWrite(t *testing.T) {
	const text = apBase + "radio.2.channel=44\n" + "aaa.1.status=disabled\nwireless.1.ssid=LabNet\nwireless.1.status=enabled\nwireless.1.security=none\nwireless.1.hide_ssid=false\nwireless.1.parent=wifi-na\n"
	ctx := context.Background()
	dir := t.TempDir()
	device := func(holds bool) *mistAP {
		wl, ch := conformance.NewFakeWLANWriter(), "36"
		if holds {
			ch = "44"
			id, _ := wl.CreateWLAN(ctx, connector.WLANSpec{SSID: "LabNet"})
			for k, v := range map[string]string{"vlan_enabled": "false", "bands": "5", "isolation": "false", "disable_uapsd": "false", "roam_mode": "NONE"} {
				wl.WriteWLANSetting(ctx, id, k, v)
			}
		}
		audit, backup := filepath.Join(t.TempDir(), "audit.jsonl"), filepath.Join(t.TempDir(), "backup")
		if err := os.Mkdir(backup, 0o700); err != nil {
			t.Fatal(err)
		}
		return &mistAP{
			radio: &writeguard.RadioWriter{R: conformance.NewFakeRadioWriter(ch), Audit: audit, Backup: backup, AcceptOverrideLeft: true},
			wlan:  &writeguard.WLANWriter{T: wl, APDeviceID: "ap-1", Audit: audit, Lab: true},
		}
	}
	start := func(ap *mistAP, apply bool, state string) (map[string]int, string) {
		var lines []string
		w := newAPWorker(ap, apply, state, func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) })
		w.reconcile = true
		w.handle(ctx, text)
		return w.Counts(), strings.Join(lines, "\n")
	}
	for _, apply := range []bool{false, true} {
		c, log := start(device(true), apply, "")
		if c["dry_run"] != 0 || c["applied"] != 0 || c["failed"] != 0 || c["ignored"] != 2 || strings.Count(log, "already in place, nothing written") != 2 {
			t.Fatalf("apply=%v, the access point holds everything: %v\n%s", apply, c, log)
		}
	}
	ap, state := device(false), filepath.Join(dir, "ap.json")
	dry, dlog := start(ap, false, state)
	app, alog := start(ap, true, state) // the next start, same state directory, writes enabled
	if dry["dry_run"] != 2 || app["applied"] != 2 || dry["failed"] != 0 || app["failed"] != 0 {
		t.Fatalf("the dry run must count what the applying start writes:\ndry %v\n%s\napply %v\n%s", dry, dlog, app, alog)
	}
}
