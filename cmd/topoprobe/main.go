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
// All identifiers are locally administered or documentation values.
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
	gwIP    = "192.0.2.21"
	swIP    = "192.0.2.22"
)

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
	"if-table-real-mac": "the switch's if_table lists the real chassis MAC as a second interface",
	"gw-control":        "POSITIVE CONTROL, not available on a real network: the gateway's lldp_table names the persona's MAC; expect the port number",
}

type probe struct {
	file           string
	gwPort, swPort int
	gwPorts        int
	swPorts        int
	swPortName     string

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

func (p *probe) gateway(time.Time) inform.Telemetry {
	chassis := realMAC
	if p.variant("gateway") == "gw-control" {
		chassis = swMAC
	}
	// The identity keys go in Extra; the link state has to be in Ports, which
	// is the only place the overlay takes it from.
	ports := make([]map[string]any, 0, p.gwPorts)
	state := make([]map[string]any, 0, p.gwPorts)
	for i := 1; i <= p.gwPorts; i++ {
		ports = append(ports, map[string]any{
			"port_idx": i, "ifname": "eth" + strconv.Itoa(i-1), "name": "Port " + strconv.Itoa(i), "media": "GE",
		})
		state = append(state, map[string]any{"port_idx": i, "up": i == 1 || i == p.gwPort, "speed": 1000, "full_duplex": true})
	}
	return inform.Telemetry{System: health(), Ports: state, Extra: map[string]any{
		"port_table":     ports,
		"ethernet_table": []map[string]any{{"mac": gwMAC, "name": "eth0", "num_port": p.gwPorts}},
		"lldp_table": []map[string]any{{
			"chassis_id": chassis, "port_id": "1/1/" + strconv.Itoa(p.swPort), "chassis_name": "real-switch",
			"local_port_idx": p.gwPort, "local_port_name": "eth" + strconv.Itoa(p.gwPort-1), "is_wired": true,
		}},
	}}
}

func (p *probe) sw(time.Time) inform.Telemetry {
	v := p.variant("switch")
	row := map[string]any{
		"chassis_id": gwMAC, "port_id": gwIfMAC, "port_desc": "eth" + strconv.Itoa(p.gwPort-1),
		"chassis_name": "synthetic-gateway", "local_port_idx": p.swPort, "local_port_name": p.swPortName, "is_wired": true,
	}
	eth0 := map[string]any{"name": "eth0", "mac": swMAC, "ip": swIP, "up": true, "num_port": 1, "full_duplex": true, "speed": 1000, "max_speed": 1000}
	extra := map[string]any{"if_table": []map[string]any{eth0}}
	link := func() map[string]any {
		return map[string]any{
			"name": "eth0", "type": "wire", "up": true, "mac": swMAC, "ip": swIP, "num_port": 1,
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
			{"mac": swMAC, "name": "eth0", "num_port": 1},
			{"mac": realMAC, "name": "eth1", "num_port": 1},
		}
	case "if-table-real-mac":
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
		ports = append(ports, r)
	}
	return inform.Telemetry{
		System: health(),
		Ports:  ports,
		LLDP:   []map[string]any{row},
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
	p := &probe{file: *file, gwPort: *gwPort, swPort: *swPort, gwPorts: len(gw.Ports), swPorts: len(sw.Ports), swPortName: *swPortName}
	e := emu.New(*informURL, emu.WithInformInterval(*interval))
	if err := e.Add(
		emu.DeviceSpec{MAC: gwMAC, Model: *gwModel, IP: gwIP, Name: "topoprobe-gateway"},
		emu.DeviceSpec{MAC: swMAC, Model: *swModel, IP: swIP, Name: "topoprobe-switch"},
	); err != nil {
		return err
	}
	if err := e.SetTelemetry(gwMAC, provider(p.gateway)); err != nil {
		return err
	}
	if err := e.SetTelemetry(swMAC, provider(p.sw)); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("topoprobe: SYNTHETIC gateway %s (%s, port %d) and switch %s (%s, port %d) informing %s; adopt both, then write a variant name to %s",
		gwMAC, *gwModel, *gwPort, swMAC, *swModel, *swPort, *informURL, *file)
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
