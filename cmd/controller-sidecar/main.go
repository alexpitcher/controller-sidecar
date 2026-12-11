// Command controller-sidecar: offline tooling for the research phase.
//
// Subcommands other than "lab", "probe-aoscx", "probe-switch" and "probe-mist" perform NO
// network I/O and only read local files. "lab" informs the single controller
// named in a mode: lab config; the probes make read-only requests to the
// configured CX / Mist and refuse to run without -ack-read-only-access.
//
//	controller-sidecar validate-config <config.yaml>
//	controller-sidecar render-fixture <fixture.json> <portmap.yaml>
//	controller-sidecar check-command <controller-command>
//	controller-sidecar lab [flags]   (informs ONE isolated test controller; see lab.go)
//	controller-sidecar cx-write -config f -ack-write-access -port 1/1/5 -set admin=down [-apply] [-revert-after 30s]   (allowlisted CX port write; dry run unless -apply)
//	controller-sidecar wlan-write -config f -ack-write-access -ssid hpen-test-x -set enabled=false [-apply] [-revert-after 60s]   (the allowed SSID edits; -action create|delete for hpen-test-* SSIDs)
//	controller-sidecar ap-write -config f -ack-write-access -set led=off [-apply] [-revert-after 60s]   (allowlisted AP LED write via Mist; dry run unless -apply)
//	controller-sidecar probe-shape -config f -ack-read-only-access -cx system,system/interfaces/1%2F1%2F1 [-mist /stats/devices/<id>] [-aruba "show aps,show clients"]   (key paths and value TYPES only, no values)
//	controller-sidecar clients -config f -ack-read-only-access [-summary|-json]   (unified wired and wireless client view from the CX and Mist, GET only)
//	controller-sidecar run -config f -device-ip A [-ap-ip B] -ack-isolated-controller -ack-unadopted-model-code -ack-read-only-access   (the unattended service: sources and identity from the config, state under -state-dir)
//	controller-sidecar acceptance -config f -ack-read-only-access   (docs/13 legs B/C/D: read-only checks against the real CX and Mist)
//	controller-sidecar preflight -config f -ack-isolated-controller   (every pre-run check; one TCP connect, nothing sent)
//	controller-sidecar capture-check <dir>   (verify a lab capture is safe to share)
//	controller-sidecar inbox [-all] [-check]   (list/validate notes other agents left in agent-inbox/)
//	controller-sidecar scan-identifiers [-denylist f] [-history]   (fail on committed MACs/secrets)
//	controller-sidecar probe-aoscx|probe-mist -config <file> -ack-read-only-access   (one read-only look at the real device/cloud)
//	controller-sidecar probe-switch -config <file> -type <connector> -ack-read-only-access   (the same for a sources.devices switch)
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/catalog"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/render"
	"github.com/alexpitcher/controller-sidecar/internal/safety"
)

// version is set at release build time (make dist).
var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: controller-sidecar setup|doctor|healthcheck|bundle|validate-config|render-fixture|check-command|lab|preflight|acceptance|run|switch-config|probe-shape|clients|wlan-plan|cx-write|ap-write|wlan-write|capture-check|capture-commands|inbox|scan-identifiers|probe-aoscx|probe-mist|probe-switch|probe-ap ...")
	}
	switch args[0] {
	case "validate-config":
		if len(args) != 2 {
			return fmt.Errorf("usage: validate-config <config.yaml>")
		}
		c, err := config.Load(args[1])
		if err != nil {
			return err
		}
		if c.Production() {
			fmt.Println("config OK: PRODUCTION MODE (the maintainer's real controller; writes inside the write scope only)")
		} else {
			fmt.Println("config OK (no production target)")
		}
	case "render-fixture":
		if len(args) != 3 {
			return fmt.Errorf("usage: render-fixture <fixture.json> <portmap.yaml>")
		}
		b, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		var raw aoscx.RawObservation
		if err := json.Unmarshal(b, &raw); err != nil {
			return err
		}
		pm, err := render.LoadPortMap(args[2])
		if err != nil {
			return err
		}
		now := time.Now()
		n := aoscx.Normalize(raw, aoscx.Layout24SR10(), "fixture:"+args[1], "local file", now)
		res := render.Switch(n.Snapshot, pm, now, time.Minute)
		out := map[string]any{
			"persona": pm.Persona, "rows": res.Rows, "unmapped_real_ports": res.Unmapped,
			"dropped": res.Dropped, "stale": res.Stale, "out_of_layout_interfaces": n.Unmapped,
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	case "lab":
		return labMain(args[1:])
	case "run":
		return runMain(args[1:])
	case "switch-config":
		return switchConfigMain(args[1:], os.Stdout)
	case "probe-shape":
		return probeShapeMain(args[1:], os.Stdout)
	case "clients":
		return clientsMain(args[1:], os.Stdout)
	case "wlan-plan":
		return wlanPlanMain(args[1:], os.Stdout)
	case "cx-write":
		return cxWriteMain(args[1:], os.Stdout)
	case "ap-write":
		return apWriteMain(args[1:], os.Stdout)
	case "wlan-write":
		return wlanWriteMain(args[1:], os.Stdout)
	case "acceptance":
		return acceptanceMain(args[1:], os.Stdout)
	case "version", "-version", "--version":
		fmt.Println("controller-sidecar", version)
	case "setup":
		return setupMain(args[1:], os.Stdout)
	case "healthcheck":
		return healthcheckMain(args[1:])
	case "bundle":
		return bundleMain(args[1:], os.Stdout)
	case "support-matrix":
		fmt.Print(catalog.SupportMatrix())
	case "ap-uidb":
		if len(args) != 2 {
			return fmt.Errorf("usage: ap-uidb <uidb-uap.json>")
		}
		raw, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		out, err := emu.ReduceAPUIDB(raw)
		if err != nil {
			return err
		}
		fmt.Println(string(out))
	case "persona-facts":
		fmt.Print(emu.PersonaFactsTable())
	case "doctor":
		return doctorMain(args[1:], os.Stdout)
	case "preflight":
		return preflightMain(args[1:], os.Stdout)
	case "capture-commands":
		return captureCommandsMain(args[1:], os.Stdout)
	case "capture-check":
		return captureCheckMain(args[1:], os.Stdout)
	case "inbox":
		return inboxMain(args[1:], os.Stdout)
	case "scan-identifiers":
		return scanMain(args[1:], os.Stdout)
	case "probe-aoscx":
		return probeAOSCXMain(args[1:])
	case "probe-mist":
		return probeMistMain(args[1:])
	case "probe-switch":
		return probeSwitchMain(args[1:])
	case "probe-ap":
		return probeAPMain(args[1:])
	case "check-command":
		if len(args) != 2 {
			return fmt.Errorf("usage: check-command <name>")
		}
		d := safety.Classify(args[1])
		fmt.Printf("command=%q class=%s disposition=%s real_write=never\n", d.Command, d.Class, d.Disposition)
	case "help", "-h", "-help", "--help":
		return fmt.Errorf("usage: controller-sidecar setup|doctor|healthcheck|bundle|version|run ... (run `controller-sidecar <subcommand> -h` for its flags); start with setup")
	default:
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
	return nil
}
