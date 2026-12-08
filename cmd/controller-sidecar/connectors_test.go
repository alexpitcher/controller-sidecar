package main

import (
	"context"
	"strings"
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/connector"
)

func TestBuiltInConnectorsAreRegisteredAndBuildFromSettings(t *testing.T) {
	ctx := context.Background()
	if got := strings.Join(connector.SwitchTypes(), ","); !strings.Contains(got, "aoscx") || !strings.Contains(got, "mist-switch") {
		t.Fatalf("switch connectors: %s", got)
	}
	if got := strings.Join(connector.APTypes(), ","); !strings.Contains(got, "mist-ap") {
		t.Fatalf("AP connectors: %s", got)
	}
	mistSet := connector.Settings{"base_url": "https://api.mist.com", "token": "t", "site_id": "s", "mac": "5c5b358e6fea"}
	if r, err := connector.NewAP(ctx, "mist-ap", mistSet); err != nil || r.Vendor() != "mist-ap" {
		t.Fatalf("%v", err)
	}
	if r, err := connector.NewSwitch(ctx, "mist-switch", mistSet); err != nil || r.Vendor() != "mist-switch" {
		t.Fatalf("%v", err)
	}
	if r, err := connector.NewSwitch(ctx, "aoscx", connector.Settings{"base_url": "https://192.0.2.10", "api_version": "v10.17", "username": "u", "password": "p", "pinned_cert_sha256": strings.Repeat("ab", 32)}); err != nil || r.Vendor() != "aoscx" {
		t.Fatalf("%v", err)
	}
	if _, err := connector.NewSwitch(ctx, "aoscx", connector.Settings{"base_url": "https://x"}); err == nil || !strings.Contains(err.Error(), "missing setting") {
		t.Fatalf("missing settings must be named: %v", err)
	}
}
