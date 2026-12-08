package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestManagedPortsComeFromTheSavedVLANState(t *testing.T) {
	dir := t.TempDir()
	old := sessionLedgerDir
	sessionLedgerDir = dir
	defer func() { sessionLedgerDir = old }()
	if len(managedPortsFromState()) != 0 {
		t.Fatal("no state file means no managed ports")
	}
	os.WriteFile(filepath.Join(dir, "vlan-managed-state.json"), []byte(`{"prev":{},"first":{"1/1/18":{"op":{},"before":{}}}}`), 0o600)
	m := managedPortsFromState()
	if !m["1/1/18"] || m["1/1/1"] {
		t.Fatalf("%v", m)
	}
}
