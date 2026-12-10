package main

// The built-in Mist path (sources.mist), in one place. `lab` and `run` hold
// the shared Mist client only as an opaque handle and get neutral connector
// readers and model types from the functions here, so the files that run the
// service name no vendor (issue #7). What is not here yet: the built-in path
// is still built from sources.mist by these functions, not looked up in the
// connector registry as "mist-ap" / "mist-switch".

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/secret"
)

// mistSource is the shared read-only Mist client behind the built-in switch
// and access point sources: one client, so one request budget. Outside this
// file and the Mist-only commands it is passed around, never called.
type mistSource = mist.Client

func newMistClient(cfg *config.Config) (*mist.Client, error) {
	s := cfg.Sources.Mist
	if !s.Enabled {
		return nil, errors.New("sources.mist.enabled is false")
	}
	tok, err := secret.Read(s.CredentialRef)
	if err != nil {
		return nil, err
	}
	return mist.NewClient(mist.Options{BaseURL: s.BaseURL, Token: tok, SiteID: s.SiteID})
}

// mistAPModels returns the model of every access point Mist lists under apMAC
// that reports one (normally one), for the persona choice.
func mistAPModels(ctx context.Context, c *mistSource, apMAC string) ([]string, error) {
	stats, err := c.GetAPStats(ctx)
	if err != nil {
		return nil, err
	}
	want, _ := model.NormalizeMAC(apMAC)
	var out []string
	for _, st := range stats {
		if m, _ := model.NormalizeMAC(st.MAC); m == want && st.Model != nil {
			out = append(out, *st.Model)
		}
	}
	return out, nil
}

// mistAPReader is the live reader of the built-in access point, with the
// extras Mist offers (WLAN list, neighbours, spectrum, attempts). bssidState
// is where the BSSIDs seen are kept across restarts ("" keeps none).
func mistAPReader(c *mistSource, apMAC string, names bool, bssidState string) connector.APReader {
	return &mist.APReader{
		Client: c, MAC: apMAC, Names: names, Source: "mist-live",
		Enrich: mist.NewEnricher(c, apMAC, bssidState).Enrich,
	}
}

// mistSwitchReader is the live reader of a switch as Mist sees it. Mist
// reports no port layout, so the caller supplies it.
func mistSwitchReader(c *mistSource, mac string, layout []model.PortSpec) connector.SwitchReader {
	return &mist.SwitchReader{Client: c, MAC: mac, Layout: layout, Source: "mist-switch-live"}
}

// mistBudget is the requests made in the rolling last hour and Mist's
// documented per-token limit.
func mistBudget(c *mistSource) (used, limit int) {
	return c.RequestsLastHour(), mist.MistHourlyLimit
}

// replayAPMAC is the MAC the official Mist client example references; fixture
// replay re-keys the AP and its clients onto it so the two payloads describe
// one AP.
const replayAPMAC = "5c5b358e6fea"

func readMistFile[T any](dir, name string) ([]T, error) {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	var f struct {
		Data []T `json:"data"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return f.Data, nil
}

// loadMistReplay replays the vendor's example payloads as a live observation:
// the AP and clients are re-keyed to replayAPMAC and the client timestamps are
// refreshed on every call, because a static file has no real age. Synthetic by
// construction; the startup banner says so.
// replayAPModel returns the first AP's model in a Mist fixture, "" if it has none.
func replayAPModel(dir string) (string, error) {
	aps, err := readMistFile[mist.APStat](dir, "ap-device-stats.example.json")
	if err != nil {
		return "", err
	}
	if len(aps) == 0 || aps[0].Model == nil {
		return "", nil
	}
	return *aps[0].Model, nil
}

func loadMistReplay(dir string, names bool) (func() model.APSnapshot, error) {
	aps, err := readMistFile[mist.APStat](dir, "ap-device-stats.example.json")
	if err != nil {
		return nil, err
	}
	clients, err := readMistFile[mist.WirelessClient](dir, "wireless-clients.example.json")
	if err != nil {
		return nil, err
	}
	if len(aps) == 0 {
		return nil, errors.New("mist fixture has no AP")
	}
	aps[0].MAC = replayAPMAC
	return func() model.APSnapshot {
		now := time.Now()
		ls := float64(now.Unix())
		cs := make([]mist.WirelessClient, len(clients))
		copy(cs, clients)
		for i := range cs {
			cs[i].APMAC, cs[i].LastSeen = replayAPMAC, &ls
		}
		snap, err := mist.NormalizeAP(aps[:1], cs, replayAPMAC, "mist-replay", now, mist.NormalizeOptions{IncludeNames: names, MaxClientAge: 10 * time.Minute})
		if err != nil {
			return model.APSnapshot{Source: "mist-replay", Health: model.SourceUnreachable}
		}
		snap.Provenance = "official Mist example payloads replayed as live"
		snap.IP = "" // the example's address is not this AP's: -ap-ip is reported
		return snap
	}, nil
}
