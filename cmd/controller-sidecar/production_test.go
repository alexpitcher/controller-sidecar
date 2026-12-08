package main

import (
	"testing"

	"github.com/alexpitcher/controller-sidecar/internal/unifi"
	"github.com/alexpitcher/controller-sidecar/internal/unifictl"
)

func TestProductionNeedsAPrivateIP(t *testing.T) {
	prod := []string{"10.0.0.60"}
	if err := checkProduction("http://10.0.0.60:8080/inform", prod); err != nil {
		t.Fatal(err)
	}
	for name, u := range map[string]string{
		"not named": "http://10.0.0.61:8080/inform",
		"public":    "http://8.8.8.8:8080/inform",
		"host name": "http://controller.example:8080/inform",
	} {
		list := prod
		if name == "public" {
			list = []string{"8.8.8.8"}
		}
		if err := checkProduction(u, list); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}

func TestProductionHostsListIsOptional(t *testing.T) {
	if err := checkProduction("http://10.0.0.60:8080/inform", nil); err != nil {
		t.Fatal(err)
	}
}

func TestRenameTargetsKnowTheControllersDefaultNames(t *testing.T) {
	plan := &labPlan{mac: "aa:bb:cc:00:00:01", modelID: "USWF001", persona: unifi.Personas["EAV-XG-24-PoE"]}
	plan.ap = &apPlan{mac: "aa:bb:cc:00:00:02", modelID: "UAPA697", persona: unifi.Personas["E7"]}
	ts := renameTargets(plan, nil, nil)
	if len(ts) != 2 {
		t.Fatalf("targets: %v", ts)
	}
	has := func(tg unifictl.Target, n string) bool {
		for _, d := range tg.DefaultNames {
			if d == n {
				return true
			}
		}
		return false
	}
	if ts[0].WantName() != "" || !has(ts[0], "hpen-lab") || !has(ts[1], "hpen-lab-ap") {
		t.Fatal("no live source: no name; placeholders count as default")
	}
	if !has(ts[0], "EAV XG 24 PoE") || !has(ts[1], "E7") {
		t.Fatalf("default names: %v / %v", ts[0].DefaultNames, ts[1].DefaultNames)
	}
}
