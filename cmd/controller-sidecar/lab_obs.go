package main

// Metrics and health for `lab` (see internal/obs). Everything here reads
// cached state: no vendor I/O happens on a scrape. Label values are roles
// ("switch", "ap"), sources ("aoscx", "mist") and command names, never MACs,
// SSIDs, client data or URLs.

import (
	"fmt"
	"strconv"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/aoscx"
	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/mist"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/obs"
	"github.com/alexpitcher/controller-sidecar/internal/poller"
)

func g(name, help string, v float64, kv ...string) obs.Sample {
	return obs.Sample{Name: name, Help: help, Type: "gauge", Labels: labels(kv), Value: v}
}
func c(name, help string, v float64, kv ...string) obs.Sample {
	return obs.Sample{Name: name, Help: help, Type: "counter", Labels: labels(kv), Value: v}
}
func labels(kv []string) map[string]string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

// effectiveState is the adoption state, except that a device whose informs the
// controller is not answering validly is UNREACHABLE (a pending device's 404 is a valid answer). Adoption state
// alone stays CONNECTED through a controller outage (found in the first M0 run).
func effectiveState(e *emu.Emu, mac string, st emu.DeviceState) string {
	if r, ok := e.Reachability(mac); ok && r.Unreachable {
		return "UNREACHABLE"
	}
	return st.String()
}

// stateLine is the periodic "state=" log line. It uses the effective state, so
// it does not go on saying CONNECTED while the controller is not answering.
func stateLine(e *emu.Emu, mac string) string {
	st, _ := e.State(mac)
	counts, _ := e.CommandCounts(mac)
	return fmt.Sprintf("state=%s controller replies=%v", effectiveState(e, mac, st), counts)
}

// registerDevice exposes adoption state (one-hot) and controller reply counts.
func registerDevice(reg *obs.Registry, role string, e *emu.Emu, mac string) {
	states := []string{"PENDING", "ADOPTING", "CONNECTED", "UNREACHABLE"}
	reg.AddCollector(func() []obs.Sample {
		st, _ := e.State(mac)
		cur := effectiveState(e, mac, st)
		var out []obs.Sample
		for _, s := range states {
			v := 0.0
			if s == cur {
				v = 1
			}
			out = append(out, g("sidecar_device_state", "Adoption state, or UNREACHABLE when the controller stopped answering informs (1 = current).", v, "device", role, "state", s))
		}
		if r, ok := e.Reachability(mac); ok {
			out = append(out, g("sidecar_inform_consecutive_failures", "Informs in a row the controller did not answer validly.", float64(r.ConsecutiveFailures), "device", role))
		}
		counts, _ := e.CommandCounts(mac)
		for cmd, n := range counts {
			out = append(out, c("sidecar_controller_replies_total", "Controller replies received, by command name.", float64(n), "device", role, "command", cmd))
		}
		return out
	})
	reg.AddHealth(func() []obs.Check {
		cur, _ := e.State(mac)
		eff := effectiveState(e, mac, cur)
		return []obs.Check{{Name: "device_" + role, Healthy: eff == emu.StateConnected.String(), Detail: "state " + eff}}
	})
}

// registerSource exposes a poller's health and its snapshot's age.
func registerSource(reg *obs.Registry, name string, status func() poller.Status, observedAt func() (time.Time, bool), maxAge time.Duration) {
	reg.AddCollector(func() []obs.Sample {
		st := status()
		out := []obs.Sample{
			c("sidecar_poll_successes_total", "Successful vendor polls.", float64(st.Successes), "source", name),
			c("sidecar_poll_failures_total", "Failed vendor polls.", float64(st.Failures), "source", name),
			g("sidecar_poll_consecutive_failures", "Failed polls in a row.", float64(st.ConsecutiveFailures), "source", name),
			g("sidecar_poll_next_delay_seconds", "Delay before the next poll attempt (grows with backoff).", st.NextDelay.Seconds(), "source", name),
		}
		if !st.LastSuccess.IsZero() {
			out = append(out, g("sidecar_poll_last_success_age_seconds", "Seconds since the last successful poll.", time.Since(st.LastSuccess).Seconds(), "source", name))
		}
		if at, ok := observedAt(); ok && !at.IsZero() {
			age := time.Since(at)
			stale := 0.0
			if age > maxAge {
				stale = 1
			}
			out = append(out,
				g("sidecar_snapshot_age_seconds", "Age of the newest observation.", age.Seconds(), "source", name),
				g("sidecar_snapshot_stale", "1 when the observation is older than the max age and state is reported as unknown.", stale, "source", name))
		}
		return out
	})
	reg.AddHealth(func() []obs.Check {
		at, ok := observedAt()
		if !ok || at.IsZero() {
			return []obs.Check{{Name: "source_" + name, Healthy: false, Detail: "no observation yet"}}
		}
		age := time.Since(at)
		return []obs.Check{{Name: "source_" + name, Healthy: age <= maxAge, Detail: "newest observation " + age.Round(time.Second).String() + " old"}}
	})
}

// registerSwitchView summarizes the newest switch observation.
func registerSwitchView(reg *obs.Registry, latest func() (model.SwitchSnapshot, bool), sess *aoscx.Session, layoutWarnings func() int) {
	reg.AddCollector(func() []obs.Sample {
		var out []obs.Sample
		if sess != nil {
			out = append(out, c("sidecar_aoscx_logins_total", "AOS-CX session logins performed (each is one of the switch's 6 session slots).", float64(sess.Logins())))
		}
		if layoutWarnings != nil {
			out = append(out, g("sidecar_aoscx_layout_warnings", "Findings from layout discovery on the last poll.", float64(layoutWarnings())))
		}
		snap, ok := latest()
		if !ok {
			return out
		}
		up, down, unknown := 0, 0, 0
		drawn := 0.0
		for _, p := range snap.Ports {
			if v, k := p.LinkUp.Get(); !k {
				unknown++
			} else if v {
				up++
			} else {
				down++
			}
			if p.PoE != nil {
				if w, k := p.PoE.DrawnWatts.Get(); k {
					drawn += w
				}
			}
		}
		return append(out,
			g("sidecar_switch_ports", "Switch ports by observed link state.", float64(up), "state", "up"),
			g("sidecar_switch_ports", "Switch ports by observed link state.", float64(down), "state", "down"),
			g("sidecar_switch_ports", "Switch ports by observed link state.", float64(unknown), "state", "unknown"),
			g("sidecar_switch_poe_drawn_watts", "Sum of PoE power drawn on ports that reported it.", drawn))
	})
}

// registerAPView summarizes the newest AP observation and the Mist budget.
func registerAPView(reg *obs.Registry, latest func() (model.APSnapshot, bool), client *mist.Client) {
	reg.AddCollector(func() []obs.Sample {
		var out []obs.Sample
		if client != nil {
			out = append(out,
				g("sidecar_mist_requests_last_hour", "Mist API requests made in the rolling last hour.", float64(client.RequestsLastHour())),
				g("sidecar_mist_requests_limit_per_hour", "Mist's documented per-token limit.", mist.MistHourlyLimit))
		}
		snap, ok := latest()
		if !ok {
			return out
		}
		out = append(out,
			g("sidecar_ap_radios", "Radios observed on the AP.", float64(len(snap.Radios))),
			g("sidecar_ap_clients", "Wireless clients attributed to the AP.", float64(len(snap.Clients))),
			g("sidecar_ap_render_warnings", "Representation warnings on the newest AP observation.", float64(len(snap.Warnings))))
		if v, k := snap.Connected.Get(); k {
			val := 0.0
			if v {
				val = 1
			}
			out = append(out, g("sidecar_ap_connected", "Mist's view of the AP (1 = connected).", val))
		}
		return out
	})
}

// registerIntent exposes what the controller-intent worker did with port
// settings the controller pushed. Fixed result words only.
func registerIntent(reg *obs.Registry, iw *intentWorker) {
	reg.AddCollector(func() []obs.Sample {
		var out []obs.Sample
		counts := iw.Counts()
		for _, r := range intentResults {
			out = append(out, c("sidecar_intent_changes_total", "Controller port-setting changes seen by the intent worker, by outcome.", float64(counts[r]), "result", r))
		}
		return out
	})
}

// registerAPManaged exposes what the AP managed-mode worker did with the
// controller's AP configuration. Fixed result words only.
func registerAPManaged(reg *obs.Registry, aw *apWorker) {
	reg.AddCollector(func() []obs.Sample {
		var out []obs.Sample
		counts := aw.Counts()
		for _, r := range []string{"applied", "dry_run", "failed", "ignored"} {
			out = append(out, c("sidecar_ap_managed_changes_total", "Controller AP-configuration changes seen by the managed-mode worker, by outcome.", float64(counts[r]), "result", r))
		}
		return out
	})
}

func registerVLANManaged(reg *obs.Registry, h *vlanHandler) {
	reg.AddCollector(func() []obs.Sample {
		var out []obs.Sample
		counts := h.Counts()
		for _, r := range []string{"applied", "dry_run", "failed", "ignored"} {
			out = append(out, c("sidecar_vlan_managed_changes_total", "Controller VLAN and port-membership changes seen by the managed-mode worker, by outcome.", float64(counts[r]), "result", r))
		}
		return out
	})
}

func registerLinkManaged(reg *obs.Registry, h *linkHandler) {
	reg.AddCollector(func() []obs.Sample {
		var out []obs.Sample
		counts := h.Counts()
		for _, r := range []string{"applied", "dry_run", "failed", "ignored"} {
			out = append(out, c("sidecar_link_managed_changes_total", "Controller forced speed/duplex changes seen by the managed-mode worker, by outcome.", float64(counts[r]), "result", r))
		}
		return out
	})
}

// registerClientCounts exposes how much client insight the last switch read
// carried. Counts only: no MAC, name or address ever becomes a label.
func registerClientCounts(reg *obs.Registry, latest func() (model.SwitchSnapshot, bool)) {
	reg.AddCollector(func() []obs.Sample {
		snap, ok := latest()
		if !ok {
			return nil
		}
		b := func(v bool) float64 {
			if v {
				return 1
			}
			return 0
		}
		return []obs.Sample{
			g("sidecar_switch_mac_table_read", "1 when the switch's MAC table was read completely on the last poll.", b(snap.MACsKnown)),
			g("sidecar_switch_learned_macs", "MAC addresses learned on layout ports in the last complete read.", float64(len(snap.MACs))),
			g("sidecar_switch_lldp_read", "1 when the LLDP neighbour tables were read completely on the last poll.", b(snap.NeighborsKnown)),
			g("sidecar_switch_lldp_neighbours", "LLDP neighbours in the last complete read.", float64(len(snap.Neighbors))),
		}
	})
}

// addressMetric says where the address a persona reports to the controller comes
// from and whether it is in a documentation range, so `doctor` judges what the running
// service uses and not only what the config file says. The address itself is not a
// label: no identifier appears in metrics.
const addressMetric = "sidecar_persona_address"

// status is bridge.AddressGate.Status: when it is not "real" the persona reports
// a placeholder on purpose (issue #3), origin is "held" and the label release
// says whether the real address will follow ("pending") or not ("never").
func registerAddress(reg *obs.Registry, role string, address func() (string, bool), status func() string) {
	reg.AddCollector(func() []obs.Sample {
		const help = "Where the IPv4 address the persona reports to the controller comes from (origin: source, configured, or held: a placeholder until the real address is safe to report) and whether it is in a range reserved for documentation."
		if st := status(); st != "real" {
			return []obs.Sample{g(addressMetric, help, 1, "device", role, "origin", "held", "documentation", "true", "release", st)}
		}
		ip, fromSource := address()
		if ip == "" {
			return nil
		}
		origin := "configured"
		if fromSource {
			origin = "source"
		}
		return []obs.Sample{g(addressMetric, help, 1,
			"device", role, "origin", origin, "documentation", strconv.FormatBool(config.IsDocumentationIP(ip)))}
	})
}
