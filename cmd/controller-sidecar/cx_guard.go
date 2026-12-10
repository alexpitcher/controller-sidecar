package main

import (
	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

// cxGuard is the write guard over the built-in AOS-CX transports of one write
// session. The guard itself knows no vendor (issue #7), so the AOS-CX writers
// are built here.
func cxGuard(s *aoscx.Session, pol writeguard.Policy, audit string) *writeguard.Writer {
	return &writeguard.Writer{V: aoscx.NewPortWriter(s), LV: aoscx.NewLinkWriter(s), VV: aoscx.NewVLANWriter(s), Policy: pol, Audit: audit}
}
