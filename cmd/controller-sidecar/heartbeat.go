package main

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/emu"
)

// heartbeat logs one status line every five minutes: the switch persona's state, what
// the controller has sent, and the running write counters per area. It is the line to
// grep when asking "is it doing anything, and did anything fail".
func heartbeat(ctx context.Context, e *emu.Emu, swMAC string, apOnly bool, iw *intentWorker, aw *apWorker) {
	label := "switch="
	if apOnly {
		label = "ap="
	}
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		var parts []string
		if st, ok := e.State(swMAC); ok {
			parts = append(parts, label+effectiveState(e, swMAC, st))
		}
		if c, ok := e.CommandCounts(swMAC); ok && len(c) > 0 {
			parts = append(parts, "controller="+fmtCounts(c))
		}
		if iw != nil {
			parts = append(parts, "switch-writes="+fmtCounts(iw.Counts()))
			if iw.vlan != nil {
				parts = append(parts, "vlan="+fmtCounts(iw.vlan.Counts()))
			}
			if iw.link != nil {
				parts = append(parts, "link="+fmtCounts(iw.link.Counts()))
			}
		}
		if aw != nil {
			parts = append(parts, "ap-writes="+fmtCounts(aw.Counts()))
		}
		log.Printf("heartbeat: %s", strings.Join(parts, " "))
	}
}

func fmtCounts[V int | int64](m map[string]V) string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	var b []string
	for _, k := range ks {
		if m[k] != 0 {
			b = append(b, fmt.Sprintf("%s:%d", k, m[k]))
		}
	}
	if len(b) == 0 {
		return "none"
	}
	return strings.Join(b, ",")
}
