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
)

// The addresses the synthetic devices report; -ip-prefix replaces "192.0.2.".
var gwIP, swIP, edgeIP, apIP = "192.0.2.21", "192.0.2.22", "192.0.2.23", "192.0.2.24"

// setPrefix accepts the first three octets of a private or documentation /24.
func setPrefix(prefix string) error {
	ip := net.ParseIP(prefix + "21").To4()
	if ip == nil || !strings.HasSuffix(prefix, ".") || !(ip.IsPrivate() || prefix == "192.0.2.") {
		return fmt.Errorf("-ip-prefix %q must be the first three octets of a private /24, like \"10.0.0.\"", prefix)
	}
	gwIP, swIP, edgeIP, apIP = prefix+"21", prefix+"22", prefix+"23", prefix+"24"
	return nil
}

// variants: what each one adds. All but gw-control change only the switch
// persona's inform, which is all the service controls on a real network.
var variants = map[string]string{
	"baseline":          "production-like: expect the edge with uplinkPortNumber 0",
	"lldp-port-id":      "the uplink lldp_table row carries port_id \"Port <n>\" (1c3f2f4, failed on the home bed)",
	"lldp-row-keys":     "the uplink lldp_table row also carries uplink_remote_port, remote_port_idx and port_idx = <n>",
	"uplink-object":     "the switch sends an uplink object with uplink_mac and uplink_remote_port (D-085 variant c)",
	"last-uplink":       "the switch sends a last_uplink object with uplink_mac and uplink_remote_port",
	"top-level":         "the switch sends top-level uplink_mac and uplink_remote_port",
	"ethernet-real-mac": "the switch's ethernet_table lists the real chassis MAC as a second interface",
	"if-table-real-mac": "the switch's if_table lists the real chassis MAC as a second interface (with -with-ap the access point's does the same); nothing with -identity real",
	"gw-control":        "POSITIVE CONTROL, not available on a real network: the gateway's lldp_table names the persona's MAC; expect the port number",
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
	if p.variant("gateway") == "gw-control" {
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
		row := map[string]any{"port_idx": i, "up": i == 1 || i == p.gwPort || (edge && i == p.edgePort()), "speed": 1000, "full_duplex": true}
		if i == p.gwPort && p.on("gateway") {
			row["mac_table"] = p.clients()
		}
		state = append(state, row)
	}
	lldp := []map[string]any{{
		"chassis_id": chassis, "port_id": "1/1/" + strconv.Itoa(p.swPort), "chassis_name": "real-switch",
		"local_port_idx": p.gwPort, "local_port_name": "eth" + strconv.Itoa(p.gwPort-1), "is_wired": true,
	}}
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
		ports = append(ports, r)
	}
	lldp := []map[string]any{row}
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
	ipPrefix := fs.String("ip-prefix", "192.0.2.", "first three octets of the addresses the synthetic devices report (hosts .21 to .24); a /24 of the isolated controller's own network makes the client-record scene closer to a real one. Use addresses nothing else has")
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
			fmt.Printf("%-18s %s\n", n, variants[n])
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
	log.Printf("topoprobe: identity %s, client record %s", *identity, *clientRecord)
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
