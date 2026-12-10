package main

// What every source needs before a real device or cloud is contacted. The
// vendor clients themselves are built in aoscx_builtin.go and mist_builtin.go.

import (
	"fmt"

	"github.com/alexpitcher/controller-sidecar/internal/config"
)

const ackReadOnlyAccess = "ack-read-only-access"
const ackWriteAccess = "ack-write-access"

func needAck(ok bool) error {
	if !ok {
		return fmt.Errorf("refusing to contact a real device/cloud without -%s: confirm the maintainer approved this exact read-only test (AGENTS.md)", ackReadOnlyAccess)
	}
	return nil
}

// useDeviceLayout is set by the commands that load a config whose switch persona
// is automatic: their layout comes from the switch itself, not from the 24SR10
// expectation. A named persona keeps the fixed expectation.
var useDeviceLayout bool

func noteLayoutSource(cfg *config.Config) {
	useDeviceLayout = config.IsAuto(cfg.Personas.Switch.UnifiModel)
}
