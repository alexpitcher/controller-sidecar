package mist

import (
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func TestParseRoguesKeepsOnlyThisAPsCompleteRows(t *testing.T) {
	rssi := -79.0
	ms := int64(1796655871000)
	rows := []mistRogue{
		{SSID: "Near", BSSID: "aabbccddee01", Channel: "11", Bandwidth: "20", APMAC: "02aabbccdd01", AvgRSSI: &rssi, Band: "24", LastSeen: &ms},
		{SSID: "OtherAP", BSSID: "aabbccddee02", Channel: "36", APMAC: "02aabbccdd99", AvgRSSI: &rssi, Band: "5"},  // another AP
		{SSID: "NoSignal", BSSID: "aabbccddee03", Channel: "36", APMAC: "02aabbccdd01", Band: "5"},                 // no signal
		{SSID: "BadBand", BSSID: "aabbccddee04", Channel: "36", APMAC: "02aabbccdd01", AvgRSSI: &rssi, Band: "60"}, // unknown band
	}
	got := parseRogues(rows, "02aabbccdd01")
	if len(got) != 1 || got[0].SSID != "Near" || got[0].Band != "2.4" || got[0].Channel != 11 || got[0].WidthMHz != 20 || got[0].RSSIDBm != -79 || got[0].BSSID != "aa:bb:cc:dd:ee:01" {
		t.Fatalf("%+v", got)
	}
	var _ model.APNeighbor = got[0]
}

func TestRoguesEnvelopeAndBareArrayBothDecode(t *testing.T) {
	obj := []byte(`{"start":1,"end":2,"limit":100,"results":[{"ssid":"x","bssid":"aa:bb:cc:00:00:01","channel":"36","ap_mac":"aabbcc000002","avg_rssi":-60,"band":"5"}]}`)
	if l, ok := decodeRogues(obj); !ok || len(l) != 1 {
		t.Fatalf("envelope: %v %v", l, ok)
	}
	if l, ok := decodeRogues([]byte(`[{"ssid":"y"}]`)); !ok || len(l) != 1 {
		t.Fatalf("bare array: %v %v", l, ok)
	}
	if _, ok := decodeRogues([]byte(`"nope"`)); ok {
		t.Fatal("garbage must not decode")
	}
}

func TestRRMRowsBecomeSpectrumPercentages(t *testing.T) {
	raw := []byte(`{"results":[{"channel":9,"noise":-92,"util_score":0.7476,"util_score_other":0.5223,"util_score_non_wifi":0.2253,"other_ssid":"n","other_rssi":-37},{"channel":1,"noise":-94,"util_score":0.3755}]}`)
	rows, ok := decodeRRM(raw)
	if !ok {
		t.Fatal("decode")
	}
	sp := parseRRM(rows, "2.4")
	if len(sp) != 2 || sp[0].UtilPct != 75 || sp[0].OtherPct != 52 || sp[0].OtherRSSI == nil || *sp[0].OtherRSSI != -37 || sp[1].NoiseDBm != -94 {
		t.Fatalf("%+v", sp)
	}
}

func TestSpectrumKeepsAChannelMistLeavesOutOfOneSweep(t *testing.T) {
	var s spectrumReader
	t0 := time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC)
	row := func(ch int) model.APSpectrum { return model.APSpectrum{Band: "2.4", Channel: ch, UtilPct: ch} }
	s.merge(t0, []model.APSpectrum{row(1), row(5), row(6), row(9), row(11), row(13)})
	got := s.merge(t0.Add(26*time.Minute), []model.APSpectrum{row(5), row(11)}) // Mist leaves four out
	if len(got) != 6 || got[0].Channel != 1 {
		t.Fatalf("a channel missing from one sweep must stay: %v", got)
	}
	got = s.merge(t0.Add(26*time.Minute+spectrumKeep), []model.APSpectrum{row(5), row(11)})
	if len(got) != 2 {
		t.Fatalf("channels not seen for %v must drop out: %v", spectrumKeep, got)
	}
}
