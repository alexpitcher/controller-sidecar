// Package mapping carries the shipped port manifests and controller-intent
// rules inside the binary, so an install is one file.
package mapping

import (
	"embed"
	"os"
	"path/filepath"
)

//go:embed *.yaml
var files embed.FS

// PairingCSV is the researched table of real campus switches (by SKU) against
// the UniFi switch models that fit them, with the fit of uplinks, copper rates,
// PoE class and MACsec for each pair. internal/catalog reads it.
//
//go:embed campus-switch-mapping.csv
var PairingCSV []byte

// APCSV maps a real access point model (by vendor) to the UniFi persona it
// adopts as, with a verification status and where the evidence is. A new AP
// model is a row here plus a persona descriptor; no Go change for a persona
// that already exists. internal/catalog reads it.
//
//go:embed ap-mapping.csv
var APCSV []byte

// ControllerVersionsCSV lists the UniFi Network versions the sidecar has been
// run against, with a status (verified / known-bad) and the evidence. A version
// not listed is reported as unverified, never assumed to work.
//
//go:embed controller-versions.csv
var ControllerVersionsCSV []byte

// Extract writes the built-in mapping files into dir (created 0700), replacing
// older copies so an upgraded binary always runs its own rules.
func Extract(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	ents, err := files.ReadDir(".")
	if err != nil {
		return err
	}
	for _, e := range ents {
		b, err := files.ReadFile(e.Name())
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), b, 0o600); err != nil {
			return err
		}
	}
	return nil
}
