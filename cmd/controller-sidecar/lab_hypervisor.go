package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/bridge"
	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/identity"
	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/obs"
	"github.com/alexpitcher/controller-sidecar/internal/render"
)

// A hypervisor persona (issue #5, docs/36): a third persona kind. It stands
// for a hypervisor on one port of the switch, so that the controller draws the
// MACs learned on that port below one device. It has no real device behind it:
// no source is read for it, and nothing the controller sends to it is acted on
// (muxSink drops it before any worker sees it).
type hvPlan struct {
	name    string
	role    string // "hypervisor-<n>": for metrics and captures, which hold no names
	mac     string // virtual, derived from the seed and the name
	modelID string
	ip      string // a documentation address; the persona has none of its own
	native  string // the switch's name for the port, or for the link aggregation group, it is on
	lldpRow bool   // personas.hypervisors[].synthetic_lldp_row
	hostMAC string // personas.hypervisors[].host_mac, canonical; "" = the host stays a client below
	lag     bool   // not a port of the persona: taken as an aggregate, resolved from what the switch reports
	ports   []bridge.HypervisorPort
	uplink  int
	// Below a real UniFi device's port instead of the switch persona's
	// (upstream_mac, upstream_port, guest_macs); upMAC "" otherwise.
	upMAC  string
	upPort int
	guests map[string]bool
}

// hypervisorUplink picks the persona port reported as its uplink: the last
// port of the same medium as the first, so a model's SFP cages stay unused.
func hypervisorUplink(p emu.ModelProfile) int {
	up := 0
	for _, port := range p.Ports {
		if port.Media == p.Ports[0].Media {
			up = port.PortIdx
		}
	}
	return up
}

const ackHypervisorPersona = "ack-hypervisor-persona-in-production"

// allowHypervisors refuses personas.hypervisors in mode production: it is an
// experiment (docs/36). The flag is for a test the maintainer approved; it
// does nothing else.
func allowHypervisors(cfg *config.Config, ack bool) error {
	if len(cfg.Personas.Hypervisors) == 0 || !cfg.Production() {
		return nil
	}
	for i, h := range cfg.Personas.Hypervisors {
		if h.SyntheticLLDPRow {
			// No override: whether a persona may report a neighbour its switch did
			// not hear to a production controller is the maintainer's decision.
			return fmt.Errorf("personas.hypervisors[%d].synthetic_lldp_row is refused in mode production: it is experimental and for isolated controllers only (docs/36-hypervisor-topology.md). For the port number, run an LLDP daemon on the host and set host_mac", i)
		}
	}
	if !ack {
		return fmt.Errorf("personas.hypervisors is refused in mode production: it is an experiment (docs/36-hypervisor-topology.md says what has been run, and where). For a test the maintainer approved, add -%s", ackHypervisorPersona)
	}
	log.Printf("WARNING: EXPERIMENT ON A PRODUCTION CONTROLLER (-%s): %d hypervisor persona(s) will ask to be adopted, and once adopted the clients on their switch ports are shown below them. They stand for no device and nothing is written for them. To undo: remove personas.hypervisors and the flag, restart, and forget those devices in the controller (docs/36)", ackHypervisorPersona, len(cfg.Personas.Hypervisors))
	return nil
}

// planHypervisors resolves personas.hypervisors against the switch persona.
// Every refusal is made here, before anything is contacted.
func planHypervisors(cfg *config.Config, seedFile string, pm *render.PortMap, taken map[string]string) ([]*hvPlan, error) {
	entries := cfg.Personas.Hypervisors
	if len(entries) == 0 {
		return nil, nil
	}
	if pm == nil {
		return nil, errors.New("personas.hypervisors needs a switch: a hypervisor persona hangs below a port of the switch persona")
	}
	if !cfg.Telemetry.Insights() {
		return nil, errors.New("personas.hypervisors needs the switch's MAC table: telemetry.client_insights must not be false")
	}
	if seedFile == "" {
		return nil, errors.New("personas.hypervisors needs -seed-file: each hypervisor persona's virtual MAC is derived from the seed and its name")
	}
	b, err := os.ReadFile(seedFile)
	if err != nil {
		return nil, err
	}
	seed := strings.TrimSpace(string(b))
	ips := map[string]bool{}
	var out []*hvPlan
	for i, h := range entries {
		at := fmt.Sprintf("personas.hypervisors[%d]", i)
		hp := &hvPlan{name: h.Name, role: fmt.Sprintf("hypervisor-%d", i+1), modelID: h.Model(), native: h.SwitchPort, lldpRow: h.SyntheticLLDPRow}
		found := h.BelowUpstream()
		if found {
			hp.native = ""
			hp.upMAC, _ = model.NormalizeMAC(h.UpstreamMAC)
			hp.upPort, hp.guests = h.UpstreamPort, map[string]bool{}
			if who, dup := taken[hp.upMAC]; dup {
				return nil, fmt.Errorf("%s.upstream_mac is the MAC of the %s persona: upstream_mac is for a real UniFi device; for a port of the switch persona use switch_port", at, who)
			}
			for _, g := range h.GuestMACs {
				m, _ := model.NormalizeMAC(g)
				if who, dup := taken[m]; dup {
					return nil, fmt.Errorf("%s.guest_macs lists the MAC of the %s persona", at, who)
				}
				hp.guests[m] = true
			}
		}
		for _, e := range pm.Ports {
			if e.Native != h.SwitchPort {
				continue
			}
			if e.Uplink {
				return nil, fmt.Errorf("%s.switch_port %q is an uplink of the switch persona: clients are not placed on uplinks, so nothing could be shown below the hypervisor (docs/36, known limit)", at, h.SwitchPort)
			}
			found = true
		}
		// A name that is no port of the persona is taken as a link aggregation
		// group. Whether the switch has one of that name is only known from
		// what it reports, so it is checked, and logged, while running.
		hp.lag = !found
		prof, ok := emu.Profile(hp.modelID)
		if !ok || prof.Type != "usw" || len(prof.Ports) < 2 {
			return nil, fmt.Errorf("%s.unifi_model %q is not a UniFi switch model this service knows", at, hp.modelID)
		}
		for _, p := range prof.Ports {
			if p.PoECaps != 0 {
				return nil, fmt.Errorf("%s.unifi_model %q has PoE ports; a hypervisor persona supplies no power, use a model without PoE such as %s", at, hp.modelID, config.DefaultHypervisorModel)
			}
			hp.ports = append(hp.ports, bridge.HypervisorPort{Idx: p.PortIdx, Name: p.Name})
		}
		hp.uplink = hypervisorUplink(prof)
		if hp.mac, err = identity.DeriveMAC(seed, "hypervisor/"+strings.ToLower(h.Name)); err != nil {
			return nil, err
		}
		if err := identity.ValidateVirtualMAC(hp.mac); err != nil {
			return nil, err
		}
		n, _ := model.NormalizeMAC(hp.mac)
		if who, dup := taken[n]; dup {
			return nil, fmt.Errorf("%s: its derived MAC is the %s persona's; change the name", at, who)
		}
		taken[n] = hp.role
		if h.HostMAC != "" {
			host, _ := model.NormalizeMAC(h.HostMAC)
			if who, dup := taken[host]; dup {
				return nil, fmt.Errorf("%s.host_mac is the MAC of the %s persona", at, who)
			}
			taken[host], hp.hostMAC = hp.role+" host", host
		}
		// Two devices reporting one address is what the controller alarms on.
		hw := parseIPv4(bridge.HeldAddress("hypervisor", hp.mac))
		if hw == nil {
			return nil, fmt.Errorf("%s: no placeholder address", at)
		}
		for ips[fmt.Sprint(hw)] {
			hw[3] = hw[3]%254 + 1
		}
		ips[fmt.Sprint(hw)] = true
		hp.ip = fmt.Sprintf("%d.%d.%d.%d", hw[0], hw[1], hw[2], hw[3])
		out = append(out, hp)
	}
	return out, nil
}

func parseIPv4(s string) []byte {
	var a, b, c, d byte
	if _, err := fmt.Sscanf(s, "%d.%d.%d.%d", &a, &b, &c, &d); err != nil {
		return nil
	}
	return []byte{a, b, c, d}
}

// attachHypervisors adds the personas to the emulator and returns the links
// the switch persona fills.
func attachHypervisors(e *emu.Emu, reg *obs.Registry, plans []*hvPlan, switchMAC, apMAC string, out io.Writer) ([]*bridge.Downlink, error) {
	sm, _ := model.NormalizeMAC(switchMAC)
	am, _ := model.NormalizeMAC(apMAC)
	var links []*bridge.Downlink
	for _, hp := range plans {
		hm, _ := model.NormalizeMAC(hp.mac)
		name := hp.name
		link := &bridge.Downlink{SwitchMAC: sm, MAC: hm, Native: hp.native, HostMAC: hp.hostMAC, APMAC: am, SyntheticLLDP: hp.lldpRow, UplinkPort: hp.uplink, UpstreamMAC: hp.upMAC, UpstreamPort: hp.upPort, Guests: hp.guests, OnChange: func(status string) {
			log.Printf("hypervisor persona %q: %s", name, status)
		}}
		if err := e.Add(emu.DeviceSpec{MAC: hp.mac, Model: hp.modelID, IP: hp.ip, Name: hp.name}); err != nil {
			return nil, err
		}
		tel := &bridge.Hypervisor{Link: link, Name: hp.name, IP: hp.ip, Ports: hp.ports, Uplink: hp.uplink}
		if err := e.SetTelemetry(hp.mac, tel); err != nil {
			return nil, err
		}
		registerDevice(reg, hp.role, e, hp.mac)
		if hp.lldpRow {
			fmt.Fprintf(out, "  hypervisor persona %q: synthetic_lldp_row is set. The switch persona reports this persona to the controller as an LLDP neighbour on its port, which the switch did not hear; it is a row inside the inform protocol only and no LLDP frame is sent\n", hp.name)
		}
		if hp.hostMAC != "" {
			fmt.Fprintf(out, "  hypervisor persona %q: host_mac is set. Once the switch lists that address there, the persona presents it to the controller as its second interface (inside the inform protocol only; no frame is sent with it), so the host is the device and not a client below it. The controller keeps it until the persona is forgotten\n", hp.name)
		}
		links = append(links, link)
		where := "switch port " + hp.native
		if hp.upMAC != "" {
			fmt.Fprintf(out, "  hypervisor persona %q -> inform model %s below port %d of the UniFi device named in upstream_mac: SYNTHETIC, it stands for no device. It names that device's MAC to the controller inside the inform protocol only. Of the %d listed address(es), those the switch has learned behind its own uplink are shown below it; nothing is read from the hypervisor or from that device, and nothing set on this device in UniFi has any effect\n", hp.name, hp.modelID, hp.upPort, len(hp.guests))
			continue
		}
		if hp.lag {
			where = hp.native + ", which is not a port of the switch persona and is taken as a link aggregation group (the log says whether the switch reports one of that name)"
		}
		fmt.Fprintf(out, "  hypervisor persona %q -> inform model %s on %s: SYNTHETIC, it stands for no device. What the switch learns there is shown below it; nothing is read from the hypervisor, and nothing set on this device in UniFi has any effect\n", hp.name, hp.modelID, where)
	}
	return links, nil
}

// passiveMACs are the personas whose controller commands are never acted on.
func passiveMACs(plans []*hvPlan) map[string]bool {
	if len(plans) == 0 {
		return nil
	}
	m := map[string]bool{}
	for _, hp := range plans {
		if n, ok := model.NormalizeMAC(hp.mac); ok {
			m[n] = true
		}
	}
	return m
}
