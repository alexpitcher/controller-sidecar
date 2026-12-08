package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// neighborLister reads the Wi-Fi networks the AP hears (Mist insights/rogues, one
// read-only request) at most every two minutes for the controller's RF Environment
// screen, keeping the last good list if a read fails. Shape seen on a real AP47
// (the test-bed record, 2026-12-07): ssid, bssid, channel and bandwidth as strings, ap_mac,
// avg_rssi, band "24"|"5"|"6", last_seen in milliseconds.
type neighborLister struct {
	mu   sync.Mutex
	at   time.Time
	last []model.APNeighbor
}

type mistRogue struct {
	SSID      string   `json:"ssid"`
	BSSID     string   `json:"bssid"`
	Channel   string   `json:"channel"`
	Bandwidth string   `json:"bandwidth"`
	APMAC     string   `json:"ap_mac"`
	AvgRSSI   *float64 `json:"avg_rssi"`
	Band      string   `json:"band"`
	LastSeen  *int64   `json:"last_seen"`
}

func (n *neighborLister) get(ctx context.Context, c *mist.Client, apMAC string) []model.APNeighbor {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.at.IsZero() && time.Since(n.at) < 2*time.Minute {
		return n.last
	}
	n.at = time.Now() // also after a failure: do not hammer
	raw, err := c.GetAny(ctx, "/insights/rogues", url.Values{"limit": {"100"}})
	if err != nil {
		return n.last
	}
	list, ok := decodeRogues(raw)
	if !ok {
		return n.last
	}
	n.last = parseRogues(list, apMAC)
	return n.last
}

func parseRogues(list []mistRogue, apMAC string) []model.APNeighbor {
	want, _ := model.NormalizeMAC(apMAC)
	var out []model.APNeighbor
	for _, r := range list {
		if m, ok := model.NormalizeMAC(r.APMAC); !ok || m != want {
			continue
		}
		band := map[string]string{"24": "2.4", "5": "5", "6": "6"}[r.Band]
		bssid, ok := model.NormalizeMAC(r.BSSID)
		ch, cerr := strconv.Atoi(r.Channel)
		if band == "" || !ok || cerr != nil || r.AvgRSSI == nil {
			continue
		}
		nb := model.APNeighbor{BSSID: bssid, SSID: r.SSID, Band: band, Channel: ch, RSSIDBm: int(*r.AvgRSSI)}
		if bw, err := strconv.Atoi(r.Bandwidth); err == nil {
			nb.WidthMHz = bw
		}
		if r.LastSeen != nil {
			nb.LastSeen = time.UnixMilli(*r.LastSeen)
		}
		out = append(out, nb)
	}
	return out
}

// decodeRogues accepts both shapes: Mist answers insights/rogues with an object
// {"start","end","limit","results":[...]} (seen live on the maintainer's AP47, the test-bed record,
// 2026-12-07; the first build expected a bare array and so always heard nothing).
func decodeRogues(raw []byte) ([]mistRogue, bool) {
	var env struct {
		Results []mistRogue `json:"results"`
	}
	if json.Unmarshal(raw, &env) == nil && env.Results != nil {
		return env.Results, true
	}
	var list []mistRogue
	if json.Unmarshal(raw, &list) == nil {
		return list, true
	}
	return nil, false
}

// spectrumReader reads the AP's per-channel view from its scanning radio
// (GET rrm/current/devices/{id}/band/{24|5|6}: channel, noise, util_score,
// util_score_other, util_score_non_wifi, other_ssid, other_rssi; scores 0..1). Three
// read-only requests at most every two minutes; the last good rows are kept.
type spectrumReader struct {
	mu   sync.Mutex
	at   time.Time
	last []model.APSpectrum
	okAt time.Time
	seen map[string]spectrumSeen // band|channel -> latest row; Mist omits channels per sweep
}

type spectrumSeen struct {
	row model.APSpectrum
	at  time.Time
}

// spectrumKeep is how long a channel Mist stopped returning stays in the table. Mist's
// rrm/current band endpoint leaves channels out of individual sweeps (the channel the AP
// serves on most often), and each omission removed that channel from the controller's
// spectrum table (lab evidence, the test-bed record, 2026-12-08).
const spectrumKeep = 30 * time.Minute

// merge folds one sweep into the remembered rows: fresh rows replace their channel,
// channels not seen for spectrumKeep drop out, and the result is ordered by band and channel.
func (s *spectrumReader) merge(now time.Time, sweep []model.APSpectrum) []model.APSpectrum {
	if s.seen == nil {
		s.seen = map[string]spectrumSeen{}
	}
	for _, r := range sweep {
		s.seen[fmt.Sprintf("%s|%d", r.Band, r.Channel)] = spectrumSeen{r, now}
	}
	var out []model.APSpectrum
	for k, v := range s.seen {
		if now.Sub(v.at) > spectrumKeep {
			delete(s.seen, k)
			continue
		}
		out = append(out, v.row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Band != out[j].Band {
			return out[i].Band < out[j].Band
		}
		return out[i].Channel < out[j].Channel
	})
	return out
}

type mistRRM struct {
	Channel     int      `json:"channel"`
	Noise       *float64 `json:"noise"`
	Util        *float64 `json:"util_score"`
	UtilOther   *float64 `json:"util_score_other"`
	UtilNonWiFi *float64 `json:"util_score_non_wifi"`
	OtherSSID   string   `json:"other_ssid"`
	OtherRSSI   *float64 `json:"other_rssi"`
}

func (s *spectrumReader) get(ctx context.Context, c *mist.Client, deviceID string) ([]model.APSpectrum, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if deviceID == "" || (!s.at.IsZero() && time.Since(s.at) < 2*time.Minute) {
		return s.last, s.okAt
	}
	s.at = time.Now()
	var out []model.APSpectrum
	okAny := false
	for _, b := range []struct{ path, band string }{{"24", "2.4"}, {"5", "5"}, {"6", "6"}} {
		raw, err := c.GetAny(ctx, "/rrm/current/devices/"+url.PathEscape(deviceID)+"/band/"+b.path, nil)
		if err != nil {
			continue
		}
		rows, ok := decodeRRM(raw)
		if !ok {
			continue
		}
		okAny = true
		out = append(out, parseRRM(rows, b.band)...)
	}
	if okAny {
		s.last, s.okAt = s.merge(time.Now(), out), time.Now()
	}
	return s.last, s.okAt
}

func decodeRRM(raw []byte) ([]mistRRM, bool) {
	var env struct {
		Results []mistRRM `json:"results"`
	}
	if json.Unmarshal(raw, &env) == nil && env.Results != nil {
		return env.Results, true
	}
	var list []mistRRM
	if json.Unmarshal(raw, &list) == nil {
		return list, true
	}
	return nil, false
}

func pct(v *float64) int {
	if v == nil {
		return 0
	}
	p := int(math.Round(*v * 100))
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

func parseRRM(rows []mistRRM, band string) []model.APSpectrum {
	var out []model.APSpectrum
	for _, r := range rows {
		if r.Channel <= 0 || r.Util == nil {
			continue
		}
		sp := model.APSpectrum{Band: band, Channel: r.Channel, UtilPct: pct(r.Util), OtherPct: pct(r.UtilOther), NonWiFiPct: pct(r.UtilNonWiFi), OtherSSID: r.OtherSSID}
		if r.Noise != nil {
			sp.NoiseDBm = int(*r.Noise)
		}
		if r.OtherRSSI != nil {
			v := int(*r.OtherRSSI)
			sp.OtherRSSI = &v
		}
		out = append(out, sp)
	}
	return out
}
