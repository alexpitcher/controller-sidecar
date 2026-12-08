package main

import (
	"path/filepath"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func TestSeenBSSIDsSurviveRestart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "b.json")
	a := &wlanLister{path: p, last: []model.APWLAN{{SSID: "x", Bands: []string{"5", "6"}}}}
	a.learn([]model.APClient{{Band: "5", SSID: "x", BSSID: "aa:bb:cc:00:00:05"}, {Band: "6", SSID: "x"}}, nil)
	b := &wlanLister{path: p}
	got := b.withBSSIDs(a.last, nil)
	if got[0].BSSIDs["5"] != "aa:bb:cc:00:00:05" || len(got[0].BSSIDs) != 1 {
		t.Fatalf("want only the observed 5 GHz BSSID after a restart: %v", got[0].BSSIDs)
	}
}

// A client on one band tells the BSSID on the others: base MAC + the same slot.
func TestSlotLearnedOnOneBandGivesTheOtherBands(t *testing.T) {
	radios := []model.APRadio{{Band: "5", MAC: "aa:bb:cc:00:98:d0"}, {Band: "6", MAC: "aa:bb:cc:00:98:c0"}, {Band: "2.4", MAC: "aa:bb:cc:00:98:e0"}}
	w := &wlanLister{path: filepath.Join(t.TempDir(), "b.json")}
	w.learn([]model.APClient{{Band: "5", SSID: "x", BSSID: "aa:bb:cc:00:98:d1"}}, radios)
	got := w.withBSSIDs([]model.APWLAN{{SSID: "x", Bands: []string{"5", "6", "2.4"}}, {SSID: "never-seen", Bands: []string{"5"}}}, radios)
	if got[0].BSSIDs["5"] != "aa:bb:cc:00:98:d1" || got[0].BSSIDs["6"] != "aa:bb:cc:00:98:c1" || got[0].BSSIDs["2.4"] != "aa:bb:cc:00:98:e1" {
		t.Fatalf("slot 1 on every radio: %v", got[0].BSSIDs)
	}
	if len(got[1].BSSIDs) != 0 {
		t.Fatalf("a WLAN no client was ever on gets nothing: %v", got[1].BSSIDs)
	}
	if _, ok := bssidSlot("aa:bb:cc:00:98:d0", "aa:bb:cc:00:99:d1"); ok {
		t.Fatal("a BSSID that does not share the radio's address block is not a slot")
	}
}
