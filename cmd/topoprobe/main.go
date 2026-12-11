// topoprobe: a LAB-ONLY probe for issue #1 (the topology shows "undefined" for
// the upstream port of the switch persona's uplink).
//
// It runs two SYNTHETIC devices against an ISOLATED test controller and contacts
// nothing else: a gateway and a switch persona whose uplink goes to it. The
// gateway's own lldp_table names a third MAC (standing for the real switch's
// chassis, which is what a real gateway hears on the wire), never the persona's,
// so the baseline reproduces the defect. Each variant then adds ONE input to the
// switch persona's inform; the tester reads the controller after each to see
// whether the gateway-to-switch edge gained the upstream port number.
//
// The variant is read from a file before every inform, so one run covers all of
// them without re-adopting:
//
//	topoprobe -inform-url http://127.0.0.1:8080/inform -ack-isolated-controller -variant-file /tmp/topoprobe-variant
//	echo uplink-object > /tmp/topoprobe-variant
//
// Since issue #3 it also sets the scene for the one-record question (docs/34):
// the controller holding two records for one real device (a client with the
// real MAC, a persona with a virtual one) is what raises CLIENT_IP_CONFLICT
// when the persona reports the device's address, and what leaves the upstream
// port number unset. Flags, fixed for a run because they change identities:
//
//	-identity real          the personas use the "real" MACs as their identity (way A);
//	                        with -identity virtual, the variant if-table-real-mac is way B
//	-with-ap                add an access point persona on the switch persona's port 1
//	-client-record gateway  the gateway reports the real MACs as wired clients on its
//	                        port, with the personas' addresses (edge: a third synthetic
//	                        switch does; both: both). The "ip" key in those rows is a
//	                        guess: no inform table is known to give a client an address.
//
// Since issue #5 it can also put a hypervisor on one of the switch persona's
// ports (docs/36), again fixed for a run:
//
//	-hypervisor flat        the host and its guests are wired clients of that port:
//	                        what the service reports today (the issue's "Actual")
//	-hypervisor vswitch     a further switch persona stands for the hypervisor's virtual
//	                        switch: it reports the guests, one per port, and names the
//	                        switch persona's port as its uplink. The vswitch-* variants
//	                        change one input of that scene each
//	-hypervisor-upstream    gateway: the hypervisor is on a port of the GATEWAY (the one
//	                        after -gateway-port), not of the switch persona. The virtual
//	                        switch names the gateway's port as its uplink, and the gateway
//	                        lists the host and the guests on that port, as a real one would
//	-vswitch-host           where the host's own MAC goes: a client of the virtual switch,
//	                        a second interface of it, or its identity
//
// All identifiers are locally administered or documentation values: the "real"
// MACs here stand for real ones and belong to no device.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/emu"
	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

const (
	gwMAC   = "02:ab:78:00:00:01" // the synthetic gateway
	swMAC   = "02:ab:78:00:00:02" // the switch persona (virtual identity)
	realMAC = "02:ab:78:00:00:99" // stands for the real switch's chassis MAC
	gwIfMAC = "02:ab:78:00:00:0b" // what the gateway advertises as its LLDP port id

	edgeMAC   = "02:ab:78:00:00:03" // -client-record edge: a synthetic switch that sees the real MACs as clients
	apMAC     = "02:ab:78:00:00:04" // -with-ap: the access point persona (virtual identity)
	realAPMAC = "02:ab:78:00:00:98" // stands for the real access point's MAC
	apPort    = 1                   // the switch persona port the access point is on

	vsMAC      = "02:ab:78:00:00:05" // -hypervisor vswitch: the virtual switch persona (virtual identity)
	hostMAC    = "02:ab:78:00:00:97" // stands for the hypervisor host's own MAC
	strayMAC   = "02:ab:78:00:01:fe" // stands for a MAC on the hypervisor's port that the hypervisor does not list
	guestMACs  = "02:ab:78:00:01:"   // the guests: 01, 02, ...
	maxGuests  = 63                  // with the host: the service's cap on one port's MAC table (render.MaxMACsPerPort)
	vsVariants = "vswitch-"          // variants that need -hypervisor vswitch
)

// The addresses the synthetic devices report; -ip-prefix replaces "192.0.2.".
var gwIP, swIP, edgeIP, apIP, vsIP = "192.0.2.21", "192.0.2.22", "192.0.2.23", "192.0.2.24", "192.0.2.25"

// setPrefix accepts the first three octets of a private or documentation /24.
func setPrefix(prefix string) error {
	ip := net.ParseIP(prefix + "21").To4()
	if ip == nil || !strings.HasSuffix(prefix, ".") || !(ip.IsPrivate() || prefix == "192.0.2.") {
		return fmt.Errorf("-ip-prefix %q must be the first three octets of a private /24, like \"10.0.0.\"", prefix)
	}
	gwIP, swIP, edgeIP, apIP, vsIP = prefix+"21", prefix+"22", prefix+"23", prefix+"24", prefix+"25"
	return nil
}

// variants: what each one adds. All but gw-control change only the switch
// persona's inform, which is all the service controls on a real network.
var variants = map[string]string{
	"baseline":                 "production-like: expect the edge with uplinkPortNumber 0",
	"lldp-port-id":             "the uplink lldp_table row carries port_id \"Port <n>\" (1c3f2f4, failed on the home bed)",
	"lldp-row-keys":            "the uplink lldp_table row also carries uplink_remote_port, remote_port_idx and port_idx = <n>",
	"uplink-object":            "the switch sends an uplink object with uplink_mac and uplink_remote_port (D-085 variant c)",
	"last-uplink":              "the switch sends a last_uplink object with uplink_mac and uplink_remote_port",
	"top-level":                "the switch sends top-level uplink_mac and uplink_remote_port",
	"ethernet-real-mac":        "the switch's ethernet_table lists the real chassis MAC as a second interface",
	"if-table-real-mac":        "the switch's if_table lists the real chassis MAC as a second interface (with -with-ap the access point's does the same); nothing with -identity real",
	"vswitch-guests-upstream":  "the switch persona's port lists the host and the guests beside the virtual switch, as the real switch learns them",
	"vswitch-stray-upstream":   "the switch persona's port lists, beside the virtual switch, one MAC the virtual switch does not report",
	"vswitch-no-upstream-lldp": "the switch persona sends no lldp_table row for the virtual switch: the edge rests on the virtual switch's own report",
	"vswitch-port-is-uplink":   "the switch persona flags the hypervisor's port as an uplink and sends no mac_table for it",
	"vswitch-shared-port":      "the virtual switch reports the host and every guest on one port",
	"vswitch-lag":              "the hypervisor is on a two-member aggregate (the hypervisor's port and the next): both members are up, the first holds the virtual switch, and the switch persona sends no lldp_table row for it (compare with vswitch-no-upstream-lldp)",
	"vswitch-lag-uplinks":      "as vswitch-lag, with both members flagged as uplinks and no mac_table on either: the edge rests on the virtual switch's own report alone",
	"vswitch-lag-other-member": "as vswitch-lag, with the edge moved to the second member: it holds the virtual switch, and the virtual switch names it",
	"vswitch-gw-host-lldp":     "with -hypervisor-upstream gateway: the gateway's lldp_table has a row for the hypervisor's port naming the HOST's MAC, as it would if the host sent LLDP",
	"vswitch-gw-control":       "with -hypervisor-upstream gateway, POSITIVE CONTROL, not available on a real network: the gateway's lldp_table row for that port names the virtual switch persona's MAC",
	"vswitch-guest-names":      "the virtual switch's rows for the guests carry a hostname (guest-01, ...); the key is a guess the controller kept once (docs/11, 2026-12-09)",
	"gw-control":               "POSITIVE CONTROL, not available on a real network: the gateway's lldp_table names the persona's MAC; expect the port number",
}

type probe struct {
	file           string
	gwPort, swPort int
	gwPorts        int
	swPorts        int
	swPortName     string

	realIdentity bool   // -identity real
	withAP       bool   // -with-ap
	clientRecord string // -client-record: "", gateway, edge, both

	hypervisor string // -hypervisor: "", flat, vswitch
	hvPort     int    // the switch persona port the hypervisor is on
	guests     int
	vsHost     string // -vswitch-host: client, interface, identity
	vsPorts    int
	vsUplink   int
	vsUplinkNm string
	hvOnGW     bool // -hypervisor-upstream gateway

	mu      sync.Mutex
	current string
	counts  map[string]int
}

// variant re-reads the file and counts informs per device since the last change.
func (p *probe) variant(dev string) string {
	v := "baseline"
	if b, err := os.ReadFile(p.file); err == nil {
		if s := strings.TrimSpace(string(b)); s != "" {
			v = s
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := variants[v]; !ok {
		if p.current != "invalid:"+v {
			log.Printf("variant %q is not known; sending baseline", v)
			p.current, p.counts = "invalid:"+v, map[string]int{}
		}
		return "baseline"
	}
	if v != p.current {
		p.current, p.counts = v, map[string]int{}
		log.Printf("VARIANT %s: %s", v, variants[v])
	}
	p.counts[dev]++
	log.Printf("%s inform %d with variant %s", dev, p.counts[dev], v)
	return v
}

type provider func(time.Time) inform.Telemetry

func (f provider) Telemetry(now time.Time) inform.Telemetry { return f(now) }

func health() *inform.SystemObs {
	cpu, mem := 5.0, 20.0
	return &inform.SystemObs{CPUPct: &cpu, MemPct: &mem}
}

// swID and apID are the personas' identities: virtual, or the real MACs.
func (p *probe) swID() string {
	if p.realIdentity {
		return realMAC
	}
	return swMAC
}

func (p *probe) apID() string {
	if p.realIdentity {
		return realAPMAC
	}
	return apMAC
}

func (p *probe) edgePort() int { return p.gwPort + 1 }

// hvGWPort is the gateway port the hypervisor is on with -hypervisor-upstream gateway.
func (p *probe) hvGWPort() int { return p.gwPort + 1 }

// setUpstream checks and takes -hypervisor-upstream.
func (p *probe) setUpstream(up string) error {
	switch up {
	case "switch":
		if p.hypervisor == "external" {
			return errors.New("-hypervisor external needs -hypervisor-upstream gateway")
		}
		return nil
	case "gateway":
	default:
		return fmt.Errorf("-hypervisor-upstream %q must be switch or gateway", up)
	}
	if p.hypervisor != "vswitch" && p.hypervisor != "external" {
		return errors.New("-hypervisor-upstream gateway needs -hypervisor vswitch or external")
	}
	if p.hvGWPort() > p.gwPorts || p.on("edge") {
		return fmt.Errorf("-hypervisor-upstream gateway uses gateway port %d: the gateway must have it, and -client-record edge or both uses the same port", p.hvGWPort())
	}
	p.hvOnGW = true
	return nil
}

// vsID is the virtual switch persona's identity: virtual, or the host's MAC.
func (p *probe) vsID() string {
	if p.vsHost == "identity" {
		return hostMAC
	}
	return vsMAC
}

func guestMAC(i int) string { return fmt.Sprintf("%s%02x", guestMACs, i) }

func client(mac string) map[string]any {
	return map[string]any{"mac": mac, "vlan": 1, "static": false}
}

// behindPort is what the real switch learns on the hypervisor's port: the
// host's own MAC and every guest's.
func (p *probe) behindPort() []map[string]any {
	rows := []map[string]any{client(hostMAC)}
	for i := 1; i <= p.guests; i++ {
		rows = append(rows, client(guestMAC(i)))
	}
	return rows
}

// setHypervisor checks and takes the hypervisor flags.
func (p *probe) setHypervisor(mode string, port, guests int, model, host string, uplink int, uplinkName string) error {
	switch mode {
	case "none":
		return nil
	case "external":
		// The hypervisor persona is another program's (the service under test,
		// personas.hypervisors with upstream_mac): only the gateway's side of
		// the scene is sent.
		if guests < 1 || guests > maxGuests {
			return fmt.Errorf("-guests %d must be 1 to %d", guests, maxGuests)
		}
		p.hypervisor, p.guests = mode, guests
		return nil
	case "flat", "vswitch":
	default:
		return fmt.Errorf("-hypervisor %q must be none, flat, vswitch or external", mode)
	}
	if port < 1 || port > p.swPorts || port == p.swPort || (p.withAP && port == apPort) {
		return fmt.Errorf("-hypervisor-port %d must be a port of the switch persona that is neither its uplink nor the access point's", port)
	}
	if mode == "vswitch" && (port+1 > p.swPorts || port+1 == p.swPort || (p.withAP && port+1 == apPort)) {
		return fmt.Errorf("-hypervisor-port %d: the next port is the second member in the vswitch-lag variants and must be free too", port)
	}
	if guests < 1 || guests > maxGuests {
		return fmt.Errorf("-guests %d must be 1 to %d", guests, maxGuests)
	}
	if mode == "vswitch" {
		vs, ok := emu.Profile(model)
		if !ok || vs.Type != "usw" {
			return fmt.Errorf("-vswitch-model %q is not a known switch model", model)
		}
		need := guests
		switch host {
		case "client":
			need++
		case "interface", "identity":
		default:
			return fmt.Errorf("-vswitch-host %q must be client, interface or identity", host)
		}
		if uplink < 1 || uplink > len(vs.Ports) || need > len(vs.Ports)-1 {
			return fmt.Errorf("%s has %d ports: the uplink must be one of them and the other %d must hold %d clients", model, len(vs.Ports), len(vs.Ports)-1, need)
		}
		if uplinkName == "" {
			uplinkName = "Port " + strconv.Itoa(uplink)
		}
		p.vsHost, p.vsPorts, p.vsUplink, p.vsUplinkNm = host, len(vs.Ports), uplink, uplinkName
	}
	p.hypervisor, p.hvPort, p.guests = mode, port, guests
	return nil
}

// hypervisorPort fills the switch persona's row for the hypervisor's port and
// returns the lldp_table row the switch persona adds for the virtual switch.
func (p *probe) hypervisorPort(v string, r map[string]any) map[string]any {
	r["up"], r["speed"], r["full_duplex"] = true, 1000, true
	if p.hypervisor == "flat" {
		r["mac_table"] = p.behindPort()
		return nil
	}
	if strings.HasPrefix(v, "vswitch-lag") {
		switch {
		case v == "vswitch-lag-uplinks":
			r["is_uplink"] = true
		case p.edgeMember(v) == p.hvPort:
			r["mac_table"] = []map[string]any{client(p.vsID())}
		default:
			r["mac_table"] = []map[string]any{}
		}
		return nil
	}
	// As for an access point persona (telemetry.join_ap_to_switch): the port
	// holds the downstream persona's MAC in place of what is behind it.
	list := []map[string]any{client(p.vsID())}
	switch v {
	case "vswitch-guests-upstream":
		for _, c := range p.behindPort() {
			if c["mac"] != p.vsID() {
				list = append(list, c)
			}
		}
	case "vswitch-stray-upstream":
		list = append(list, client(strayMAC))
	}
	if v == "vswitch-port-is-uplink" {
		r["is_uplink"] = true
	} else {
		r["mac_table"] = list
	}
	if v == "vswitch-no-upstream-lldp" {
		return nil
	}
	return map[string]any{
		"chassis_id": p.vsID(), "port_id": "Port " + strconv.Itoa(p.vsUplink), "chassis_name": "topoprobe-vswitch",
		"local_port_idx": p.hvPort, "local_port_name": "Port " + strconv.Itoa(p.hvPort), "is_wired": true,
	}
}

// edgeMember is the switch persona port the virtual switch names as its uplink.
func (p *probe) edgeMember(v string) int {
	if v == "vswitch-lag-other-member" {
		return p.hvPort + 1
	}
	return p.hvPort
}

// secondMember fills the row of the aggregate's second member port.
func (p *probe) secondMember(v string, r map[string]any) {
	r["up"], r["speed"], r["full_duplex"] = true, 1000, true
	switch v {
	case "vswitch-lag-uplinks":
		r["is_uplink"] = true
	case "vswitch-lag-other-member":
		r["mac_table"] = []map[string]any{client(p.vsID())}
	default:
		r["mac_table"] = []map[string]any{}
	}
}

// vswitch is the persona standing for the hypervisor's virtual switch. Its
// uplink is the switch persona's port, declared the way the access point
// persona declares its own (an if_table row and an lldp_table row). The host,
// unless it is the persona itself, and the guests are its wired clients.
func (p *probe) vswitch(time.Time) inform.Telemetry {
	v := p.variant("vswitch")
	edge, upstream, upstreamName := p.edgeMember(v), p.swID(), "topoprobe-switch"
	if p.hvOnGW {
		edge, upstream, upstreamName = p.hvGWPort(), gwMAC, "topoprobe-gateway"
	}
	var members []map[string]any
	if p.vsHost == "client" {
		members = append(members, client(hostMAC))
	}
	for i := 1; i <= p.guests; i++ {
		c := client(guestMAC(i))
		if v == "vswitch-guest-names" {
			c["hostname"] = fmt.Sprintf("guest-%02d", i)
		}
		members = append(members, c)
	}
	first := 1
	if p.vsUplink == 1 {
		first = 2
	}
	onPort := map[int][]map[string]any{}
	next := first
	for _, m := range members {
		if v == "vswitch-shared-port" {
			onPort[first] = append(onPort[first], m)
			continue
		}
		if next == p.vsUplink {
			next++
		}
		onPort[next] = []map[string]any{m}
		next++
	}
	ports := make([]map[string]any, 0, p.vsPorts)
	for i := 1; i <= p.vsPorts; i++ {
		up := i == p.vsUplink || onPort[i] != nil
		r := map[string]any{"port_idx": i, "is_uplink": i == p.vsUplink, "up": up}
		if up {
			r["speed"], r["full_duplex"] = 1000, true
		}
		if onPort[i] != nil {
			r["mac_table"] = onPort[i]
		}
		ports = append(ports, r)
	}
	nic := func(name, mac string) map[string]any {
		return map[string]any{"name": name, "mac": mac, "up": true, "num_port": 1, "full_duplex": true, "speed": 1000, "max_speed": 1000}
	}
	eth0 := nic("eth0", p.vsID())
	eth0["ip"] = vsIP
	ift := []map[string]any{eth0}
	if p.vsHost == "interface" {
		ift = append(ift, nic("eth1", hostMAC))
	}
	return inform.Telemetry{
		System: health(),
		Ports:  ports,
		LLDP: []map[string]any{{
			"chassis_id": upstream, "chassis_id_subtype": "mac", "port_id": "Port " + strconv.Itoa(edge),
			"chassis_name": upstreamName, "local_port_idx": p.vsUplink, "local_port_name": p.vsUplinkNm, "is_wired": true,
		}},
		Extra: map[string]any{"if_table": ift},
	}
}

// clients are the real devices as an upstream device sees them: wired clients
// with the addresses the personas report. "ip" and "hostname" are guesses.
func (p *probe) clients() []map[string]any {
	rows := []map[string]any{{"mac": realMAC, "vlan": 1, "static": false, "ip": swIP, "hostname": "real-switch"}}
	if p.withAP {
		rows = append(rows, map[string]any{"mac": realAPMAC, "vlan": 1, "static": false, "ip": apIP, "hostname": "real-ap"})
	}
	return rows
}

func (p *probe) on(source string) bool { return p.clientRecord == source || p.clientRecord == "both" }

func (p *probe) gateway(time.Time) inform.Telemetry {
	chassis := realMAC
	gv := p.variant("gateway")
	if gv == "gw-control" {
		chassis = swMAC
	}
	edge := p.on("edge")
	// The identity keys go in Extra; the link state has to be in Ports, which
	// is the only place the overlay takes it from.
	ports := make([]map[string]any, 0, p.gwPorts)
	state := make([]map[string]any, 0, p.gwPorts)
	for i := 1; i <= p.gwPorts; i++ {
		ports = append(ports, map[string]any{
			"port_idx": i, "ifname": "eth" + strconv.Itoa(i-1), "name": "Port " + strconv.Itoa(i), "media": "GE",
		})
		row := map[string]any{"port_idx": i, "up": i == 1 || i == p.gwPort || (edge && i == p.edgePort()) || (p.hvOnGW && i == p.hvGWPort()), "speed": 1000, "full_duplex": true}
		if p.hvOnGW && i == p.hvGWPort() {
			// what a real gateway learns on the hypervisor's port; a gateway's
			// mac_table was seen to create no client (docs/11, 2026-12-09)
			row["mac_table"] = p.behindPort()
		}
		if i == p.gwPort && p.on("gateway") {
			row["mac_table"] = p.clients()
		}
		state = append(state, row)
	}
	lldp := []map[string]any{{
		"chassis_id": chassis, "port_id": "1/1/" + strconv.Itoa(p.swPort), "chassis_name": "real-switch",
		"local_port_idx": p.gwPort, "local_port_name": "eth" + strconv.Itoa(p.gwPort-1), "is_wired": true,
	}}
	if heard := map[string]string{"vswitch-gw-host-lldp": hostMAC, "vswitch-gw-control": p.vsID()}[gv]; p.hvOnGW && heard != "" {
		lldp = append(lldp, map[string]any{
			"chassis_id": heard, "port_id": heard, "chassis_name": "topoprobe-hypervisor",
			"local_port_idx": p.hvGWPort(), "local_port_name": "eth" + strconv.Itoa(p.hvGWPort()-1), "is_wired": true,
		})
	}
	if edge {
		lldp = append(lldp, map[string]any{
			"chassis_id": edgeMAC, "port_id": "Port " + strconv.Itoa(p.swPort), "chassis_name": "topoprobe-edge",
			"local_port_idx": p.edgePort(), "local_port_name": "eth" + strconv.Itoa(p.edgePort()-1), "is_wired": true,
		})
	}
	return inform.Telemetry{System: health(), Ports: state, Extra: map[string]any{
		"port_table":     ports,
		"ethernet_table": []map[string]any{{"mac": gwMAC, "name": "eth0", "num_port": p.gwPorts}},
		"lldp_table":     lldp,
	}}
}

// edge is a third synthetic switch on the gateway's next port. Its port 2
// holds the real MACs as wired clients: the one input known to create a client
// record (a mac_table row on a non-uplink port of a switch).
func (p *probe) edge(time.Time) inform.Telemetry {
	p.variant("edge")
	ports := make([]map[string]any, 0, p.swPorts)
	for i := 1; i <= p.swPorts; i++ {
		r := map[string]any{"port_idx": i, "is_uplink": i == p.swPort, "up": i == p.swPort || i == 2}
		if i == p.swPort || i == 2 {
			r["speed"], r["full_duplex"] = 1000, true
		}
		if i == 2 {
			r["mac_table"] = p.clients()
		}
		ports = append(ports, r)
	}
	return inform.Telemetry{
		System: health(),
		Ports:  ports,
		LLDP: []map[string]any{{
			"chassis_id": gwMAC, "port_id": gwIfMAC, "port_desc": "eth" + strconv.Itoa(p.edgePort()-1),
			"chassis_name": "synthetic-gateway", "local_port_idx": p.swPort, "local_port_name": p.swPortName, "is_wired": true,
		}},
		Extra: map[string]any{"if_table": []map[string]any{{"name": "eth0", "mac": edgeMAC, "ip": edgeIP, "up": true, "num_port": 1, "full_duplex": true, "speed": 1000, "max_speed": 1000}}},
	}
}

// ap is the access point persona, wired to the switch persona's port 1 the way
// the service reports it (internal/bridge/ap.go): an if_table row and an
// lldp_table row naming the switch persona.
func (p *probe) ap(time.Time) inform.Telemetry {
	v := p.variant("ap")
	ift := []map[string]any{{"name": "eth0", "mac": p.apID(), "ip": apIP, "up": true, "num_port": 1, "full_duplex": true, "speed": 1000, "max_speed": 1000}}
	if v == "if-table-real-mac" && !p.realIdentity {
		ift = append(ift, map[string]any{"name": "eth1", "mac": realAPMAC, "up": true, "num_port": 1, "full_duplex": true, "speed": 1000, "max_speed": 1000})
	}
	return inform.Telemetry{System: health(), Extra: map[string]any{
		"if_table": ift,
		"lldp_table": []map[string]any{{
			"chassis_id": p.swID(), "chassis_id_subtype": "mac",
			"port_id": "Port " + strconv.Itoa(apPort), "local_port_idx": 1, "local_port_name": "eth0", "is_wired": true,
		}},
	}}
}

func (p *probe) sw(time.Time) inform.Telemetry {
	v := p.variant("switch")
	row := map[string]any{
		"chassis_id": gwMAC, "port_id": gwIfMAC, "port_desc": "eth" + strconv.Itoa(p.gwPort-1),
		"chassis_name": "synthetic-gateway", "local_port_idx": p.swPort, "local_port_name": p.swPortName, "is_wired": true,
	}
	id := p.swID()
	eth0 := map[string]any{"name": "eth0", "mac": id, "ip": swIP, "up": true, "num_port": 1, "full_duplex": true, "speed": 1000, "max_speed": 1000}
	extra := map[string]any{"if_table": []map[string]any{eth0}}
	link := func() map[string]any {
		return map[string]any{
			"name": "eth0", "type": "wire", "up": true, "mac": id, "ip": swIP, "num_port": 1,
			"speed": 1000, "max_speed": 1000, "full_duplex": true, "port_idx": p.swPort,
			"uplink_mac": gwMAC, "uplink_remote_port": p.gwPort,
		}
	}
	switch v {
	case "lldp-port-id":
		row["port_id"] = "Port " + strconv.Itoa(p.gwPort)
	case "lldp-row-keys":
		row["uplink_remote_port"], row["remote_port_idx"], row["port_idx"] = p.gwPort, p.gwPort, p.gwPort
	case "uplink-object":
		extra["uplink"] = link()
	case "last-uplink":
		extra["last_uplink"] = link()
	case "top-level":
		extra["uplink_mac"], extra["uplink_remote_port"] = gwMAC, p.gwPort
	case "ethernet-real-mac":
		extra["ethernet_table"] = []map[string]any{
			{"mac": id, "name": "eth0", "num_port": 1},
			{"mac": realMAC, "name": "eth1", "num_port": 1},
		}
	case "if-table-real-mac":
		if p.realIdentity {
			break // the identity already is that MAC
		}
		extra["if_table"] = []map[string]any{eth0, {"name": "eth1", "mac": realMAC, "up": true, "num_port": 1, "full_duplex": true, "speed": 1000, "max_speed": 1000}}
	}
	// Every port says whether it is an uplink, as the service's port map does:
	// the model profile's own default uplink (port 1) made the controller pick
	// that port and treat the gateway as a downlink (lab run of 6f22879).
	ports := make([]map[string]any, 0, p.swPorts)
	var hvRow map[string]any
	for i := 1; i <= p.swPorts; i++ {
		r := map[string]any{"port_idx": i, "is_uplink": i == p.swPort, "up": i == p.swPort}
		if i == p.swPort {
			r["speed"], r["full_duplex"] = 1000, true
		}
		if p.withAP && i == apPort {
			// As the service does (telemetry.join_ap_to_switch): the port holds
			// the access point PERSONA's MAC, whichever identity that is.
			r["up"], r["speed"], r["full_duplex"] = true, 1000, true
			r["mac_table"] = []map[string]any{{"mac": p.apID(), "vlan": 1, "static": false}}
		}
		if p.hypervisor != "" && i == p.hvPort && !p.hvOnGW {
			hvRow = p.hypervisorPort(v, r)
		}
		if p.hypervisor == "vswitch" && i == p.hvPort+1 && strings.HasPrefix(v, "vswitch-lag") && !p.hvOnGW {
			p.secondMember(v, r)
		}
		ports = append(ports, r)
	}
	lldp := []map[string]any{row}
	if hvRow != nil {
		lldp = append(lldp, hvRow)
	}
	if p.withAP {
		lldp = append(lldp, map[string]any{
			"chassis_id": p.apID(), "port_id": p.apID(), "chassis_name": "real-ap",
			"local_port_idx": apPort, "local_port_name": "Port " + strconv.Itoa(apPort), "is_wired": true,
		})
	}
	return inform.Telemetry{
		System: health(),
		Ports:  ports,
		LLDP:   lldp,
		Extra:  extra,
	}
}

// isolatedHost refuses anything but a loopback or private address: an isolated
// lab controller is on one, and a name could resolve anywhere.
func isolatedHost(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return fmt.Errorf("-inform-url %q is not a URL", raw)
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !(ip.IsLoopback() || ip.IsPrivate()) {
		return fmt.Errorf("-inform-url host %q must be a loopback or private IP address", u.Hostname())
	}
	return nil
}

func run(args []string) error {
	fs := flag.NewFlagSet("topoprobe", flag.ContinueOnError)
	informURL := fs.String("inform-url", "", "inform URL of the ISOLATED test controller, e.g. http://127.0.0.1:8080/inform")
	ack := fs.Bool("ack-isolated-controller", false, "confirm the controller is an isolated test controller")
	file := fs.String("variant-file", "", "file holding the variant name, re-read before every inform (missing or empty = baseline)")
	gwModel := fs.String("gateway-model", "UXGENT", "gateway model code; one with a udapi_version, or the controller drops its tables (lab run of 6f22879)")
	swModel := fs.String("switch-model", "USWF001", "switch model code")
	gwPort := fs.Int("gateway-port", 2, "gateway port the switch is on (the number the edge should gain)")
	swPort := fs.Int("switch-port", 25, "switch persona uplink port")
	swPortName := fs.String("switch-port-name", "QSFP28 1", "the controller's name for -switch-port (the lldp_table row is matched by it)")
	identity := fs.String("identity", "virtual", "the personas' identity: virtual, or real (the MACs the upstream devices see; way A of docs/34)")
	withAP := fs.Bool("with-ap", false, "add an access point persona on the switch persona's port 1")
	apModel := fs.String("ap-model", "UAPA697", "access point model code, with -with-ap")
	clientRecord := fs.String("client-record", "none", "who reports the real MACs as wired clients with the personas' addresses: none, gateway, edge (a third synthetic switch) or both")
	ipPrefix := fs.String("ip-prefix", "192.0.2.", "first three octets of the addresses the synthetic devices report (hosts .21 to .25); a /24 of the isolated controller's own network makes the client-record scene closer to a real one. Use addresses nothing else has")
	hvUpstream := fs.String("hypervisor-upstream", "switch", "what the hypervisor is plugged into, with -hypervisor vswitch: switch (the switch persona's -hypervisor-port) or gateway (the gateway's port after -gateway-port)")
	hypervisor := fs.String("hypervisor", "none", "a hypervisor on a port of the switch persona: none, flat (the host and its guests are clients of that port), vswitch (a further switch persona holds them) or external (with -hypervisor-upstream gateway: the persona is the service's own, started separately with upstream_mac; only the gateway lists the host and the guests on its port)")
	hvPort := fs.Int("hypervisor-port", 2, "the switch persona port the hypervisor is on; one the controller names \"Port <n>\"")
	guests := fs.Int("guests", 3, "how many guests the hypervisor has")
	vsModel := fs.String("vswitch-model", "USL48B", "model code of the virtual switch persona, with -hypervisor vswitch")
	vsUplink := fs.Int("vswitch-uplink-port", 48, "the virtual switch persona's uplink port")
	vsUplinkName := fs.String("vswitch-uplink-name", "", "the controller's name for -vswitch-uplink-port (default \"Port <n>\")")
	vsHost := fs.String("vswitch-host", "client", "where the host's own MAC goes, with -hypervisor vswitch: client (a client of the virtual switch), interface (a second if_table row of it) or identity (its identity)")
	interval := fs.Duration("interval", 5*time.Second, "inform interval")
	list := fs.Bool("list", false, "print the variants and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *list {
		names := make([]string, 0, len(variants))
		for n := range variants {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			fmt.Printf("%-24s %s\n", n, variants[n])
		}
		return nil
	}
	if !*ack {
		return errors.New("refusing to run without -ack-isolated-controller (AGENTS.md: experiments use an isolated controller)")
	}
	if err := isolatedHost(*informURL); err != nil {
		return err
	}
	if *file == "" {
		return errors.New("-variant-file is required")
	}
	if err := setPrefix(*ipPrefix); err != nil {
		return err
	}
	gw, ok := emu.Profile(*gwModel)
	if !ok {
		return fmt.Errorf("unknown gateway model %q", *gwModel)
	}
	sw, ok := emu.Profile(*swModel)
	if !ok {
		return fmt.Errorf("unknown switch model %q", *swModel)
	}
	if *gwPort < 1 || *gwPort > len(gw.Ports) || *swPort < 1 || *swPort > len(sw.Ports) {
		return fmt.Errorf("ports out of range: %s has %d, %s has %d", *gwModel, len(gw.Ports), *swModel, len(sw.Ports))
	}
	p := &probe{file: *file, gwPort: *gwPort, swPort: *swPort, gwPorts: len(gw.Ports), swPorts: len(sw.Ports), swPortName: *swPortName, withAP: *withAP}
	switch *identity {
	case "virtual":
	case "real":
		p.realIdentity = true
	default:
		return fmt.Errorf("-identity %q must be virtual or real", *identity)
	}
	switch *clientRecord {
	case "none":
	case "gateway", "edge", "both":
		p.clientRecord = *clientRecord
	default:
		return fmt.Errorf("-client-record %q must be none, gateway, edge or both", *clientRecord)
	}
	if p.on("edge") && p.edgePort() > p.gwPorts {
		return fmt.Errorf("-client-record %s needs gateway port %d, and %s has %d", *clientRecord, p.edgePort(), *gwModel, p.gwPorts)
	}
	if p.withAP && (*swPort == apPort || len(sw.Ports) < apPort) {
		return fmt.Errorf("-with-ap puts the access point on switch port %d, which must not be the uplink", apPort)
	}
	if err := p.setHypervisor(*hypervisor, *hvPort, *guests, *vsModel, *vsHost, *vsUplink, *vsUplinkName); err != nil {
		return err
	}
	if err := p.setUpstream(*hvUpstream); err != nil {
		return err
	}
	type dev struct {
		spec emu.DeviceSpec
		tel  provider
	}
	devs := []dev{
		{emu.DeviceSpec{MAC: gwMAC, Model: *gwModel, IP: gwIP, Name: "topoprobe-gateway"}, p.gateway},
		{emu.DeviceSpec{MAC: p.swID(), Model: *swModel, IP: swIP, Name: "topoprobe-switch"}, p.sw},
	}
	if p.withAP {
		if _, ok := emu.Profile(*apModel); !ok {
			return fmt.Errorf("unknown access point model %q", *apModel)
		}
		devs = append(devs, dev{emu.DeviceSpec{MAC: p.apID(), Model: *apModel, IP: apIP, Name: "topoprobe-ap"}, p.ap})
	}
	if p.on("edge") {
		devs = append(devs, dev{emu.DeviceSpec{MAC: edgeMAC, Model: *swModel, IP: edgeIP, Name: "topoprobe-edge"}, p.edge})
	}
	if p.hypervisor == "vswitch" {
		devs = append(devs, dev{emu.DeviceSpec{MAC: p.vsID(), Model: *vsModel, IP: vsIP, Name: "topoprobe-vswitch"}, p.vswitch})
	}
	e := emu.New(*informURL, emu.WithInformInterval(*interval))
	for _, d := range devs {
		if err := e.Add(d.spec); err != nil {
			return err
		}
		if err := e.SetTelemetry(d.spec.MAC, d.tel); err != nil {
			return err
		}
		log.Printf("topoprobe: SYNTHETIC %s %s (%s, %s)", d.spec.Name, d.spec.MAC, d.spec.Model, d.spec.IP)
	}
	log.Printf("topoprobe: identity %s, client record %s, hypervisor %s", *identity, *clientRecord, *hypervisor)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("topoprobe: gateway port %d, switch port %d, informing %s; adopt every device listed, then write a variant name to %s",
		*gwPort, *swPort, *informURL, *file)
	if err := e.Start(ctx); err != nil {
		return err
	}
	<-ctx.Done()
	e.Stop()
	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "topoprobe:", err)
		os.Exit(1)
	}
}
