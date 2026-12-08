package mist

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
	"github.com/alexpitcher/controller-sidecar/internal/connector/conformance"
	"github.com/alexpitcher/controller-sidecar/internal/model"
)

func TestAPReaderPassesTheConnectorSuite(t *testing.T) {
	ap := officialAP(t)
	clients := loadFixture[WirelessClient](t, "wireless-clients.example.json")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/sites/" + site + "/stats/devices":
			json.NewEncoder(w).Encode([]APStat{ap})
		case "/api/v1/sites/" + site + "/stats/clients":
			json.NewEncoder(w).Encode(clients)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	conformance.RunAP(t, func(t *testing.T) connector.APReader {
		c, err := NewClient(Options{BaseURL: srv.URL, Token: token, SiteID: site})
		if err != nil {
			t.Fatal(err)
		}
		return &APReader{Client: c, MAC: apMAC}
	})
}

func TestAPReaderRunsEnrichOnlyAfterAGoodRead(t *testing.T) {
	ap := officialAP(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/sites/" + site + "/stats/devices":
			json.NewEncoder(w).Encode([]APStat{ap})
		case "/api/v1/sites/" + site + "/stats/clients":
			json.NewEncoder(w).Encode([]WirelessClient{})
		}
	}))
	defer srv.Close()
	c, _ := NewClient(Options{BaseURL: srv.URL, Token: token, SiteID: site})
	n := 0
	r := &APReader{Client: c, MAC: apMAC, Enrich: func(_ context.Context, s *model.APSnapshot) { n++; s.Warnings = append(s.Warnings, "enriched") }}
	snap, err := r.Fetch(context.Background())
	if err != nil || n != 1 || len(snap.Warnings) != 1 {
		t.Fatalf("n=%d err=%v %v", n, err, snap.Warnings)
	}
	r.MAC = "000000000000"
	if _, err := r.Fetch(context.Background()); err == nil || n != 1 {
		t.Fatalf("enrich ran on a failed read: n=%d err=%v", n, err)
	}
}

func TestSwitchReaderPassesTheConnectorSuite(t *testing.T) {
	stats, ports := swStats(t), swPorts(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/sites/" + site + "/stats/devices":
			json.NewEncoder(w).Encode(stats)
		case "/api/v1/sites/" + site + "/stats/ports/search":
			json.NewEncoder(w).Encode(map[string]any{"results": ports})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	conformance.RunSwitch(t, func(t *testing.T) connector.SwitchReader {
		c, err := NewClient(Options{BaseURL: srv.URL, Token: token, SiteID: site})
		if err != nil {
			t.Fatal(err)
		}
		return &SwitchReader{Client: c, MAC: swMAC, Layout: layout()}
	})
}

func TestSwitchReaderNeverInventsALayout(t *testing.T) {
	r := &SwitchReader{MAC: swMAC}
	if _, err := r.Identify(context.Background()); err == nil {
		t.Fatal("Identify without a supplied layout must fail")
	}
}

func TestSwitchReaderReportsMistsModelAsTheSKU(t *testing.T) {
	stats, ports := swStats(t), swPorts(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/sites/"+site+"/stats/devices" {
			json.NewEncoder(w).Encode(stats)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"results": ports})
	}))
	defer srv.Close()
	c, _ := NewClient(Options{BaseURL: srv.URL, Token: token, SiteID: site})
	id, err := (&SwitchReader{Client: c, MAC: swMAC, Layout: layout()}).Identify(context.Background())
	if err != nil || id.SKU != "CX 6300M" {
		t.Fatalf("%+v %v", id, err)
	}
}
