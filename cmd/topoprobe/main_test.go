package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/inform"
)

func payload(t *testing.T, typ string, ports int, tel inform.Telemetry) map[string]any {
	t.Helper()
	d := inform.Descriptor{MAC: swMAC, Type: typ, Model: "X"}
	for i := 1; i <= ports; i++ {
		d.Ports = append(d.Ports, inform.Port{IfName: "eth", Name: "Port", PortIdx: i, Media: "GE"})
	}
	now := time.Unix(1700000000, 0)
	s := inform.NewSession(d, "http://127.0.0.1:8080/inform", now)
	s.Restore(inform.SessionState{Adopted: true, Key: "0123456789abcdef0123456789abcdef"})
	s.SetTelemetry(&tel)
	var m map[string]any
	if err := json.Unmarshal(s.BuildPayload(now), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// The baseline must reproduce the defect's precondition (the gateway hears a MAC
// that is not the persona's), and every variant must differ from it in the
// switch's inform only, except the positive control.
func TestVariantsChangeOnlyWhatTheySay(t *testing.T) {
	file := filepath.Join(t.TempDir(), "variant")
	p := &probe{file: file, gwPort: 2, swPort: 25, gwPorts: 4, swPorts: 28, swPortName: "QSFP28 1"}
	set := func(v string) {
		t.Helper()
		if err := writeFile(file, v); err != nil {
			t.Fatal(err)
		}
	}
	set("baseline")
	baseGW := payload(t, "uxg", 4, p.gateway(time.Time{}))
	baseSW := payload(t, "usw", 28, p.sw(time.Time{}))

	row := baseGW["lldp_table"].([]any)[0].(map[string]any)
	if row["chassis_id"] != realMAC || row["local_port_idx"] != float64(2) {
		t.Fatalf("the gateway must hear the real chassis MAC on its port: %v", row)
	}
	gp := baseGW["port_table"].([]any)[1].(map[string]any)
	if gp["up"] != true || gp["port_idx"] != float64(2) {
		t.Fatalf("the gateway's port to the switch must be reported up: %v", gp)
	}
	if u := baseSW["lldp_table"].([]any)[0].(map[string]any); u["chassis_id"] != gwMAC || u["local_port_idx"] != float64(25) {
		t.Fatalf("the switch must name the gateway on its uplink: %v", u)
	}
	for _, r := range baseSW["port_table"].([]any) {
		r := r.(map[string]any)
		if r["is_uplink"] != (r["port_idx"] == float64(25)) {
			t.Fatalf("only port 25 may be an uplink: %v", r)
		}
	}
	if _, has := baseSW["uplink"]; has {
		t.Fatal("the baseline switch sends no uplink object")
	}

	for name := range variants {
		if name == "baseline" || strings.HasPrefix(name, vsVariants) {
			continue // the vswitch variants are in TestHypervisorScenes
		}
		set(name)
		gw := payload(t, "uxg", 4, p.gateway(time.Time{}))
		sw := payload(t, "usw", 28, p.sw(time.Time{}))
		gwSame, swSame := reflect.DeepEqual(gw, baseGW), reflect.DeepEqual(sw, baseSW)
		if name == "gw-control" {
			if gwSame || !swSame {
				t.Errorf("%s must change the gateway only", name)
			}
			continue
		}
		if !gwSame || swSame {
			t.Errorf("%s must change the switch's inform and nothing on the gateway (gateway same %v, switch same %v)", name, gwSame, swSame)
		}
	}

	set("no-such-variant")
	if got := payload(t, "usw", 28, p.sw(time.Time{})); !reflect.DeepEqual(got, baseSW) {
		t.Error("an unknown variant must send the baseline")
	}
}

func TestRefusesAnythingButAnIsolatedAddress(t *testing.T) {
	for _, bad := range []string{"", "http://controller.example/inform", "http://203.0.113.5:8080/inform"} {
		if isolatedHost(bad) == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	for _, ok := range []string{"http://127.0.0.1:8080/inform", "http://10.0.0.5:8080/inform"} {
		if err := isolatedHost(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	if err := run([]string{"-inform-url", "http://127.0.0.1:8080/inform", "-variant-file", "x"}); err == nil {
		t.Error("must refuse without the ack")
	}
}

func writeFile(path, s string) error { return os.WriteFile(path, []byte(s+"\n"), 0o600) }

func portRow(t *testing.T, m map[string]any, idx int) map[string]any {
	t.Helper()
	for _, r := range m["port_table"].([]any) {
		if r := r.(map[string]any); r["port_idx"] == float64(idx) {
			return r
		}
	}
	t.Fatalf("no port %d", idx)
	return nil
}

func macs(rows any) []string {
	var out []string
	list, _ := rows.([]any)
	for _, r := range list {
		out = append(out, r.(map[string]any)["mac"].(string))
	}
	return out
}

// The one-record scenes (issue #3): what reaches the controller in each.
func TestOneRecordScenes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "variant")
	mk := func(real bool, rec string) *probe {
		return &probe{file: file, gwPort: 2, swPort: 25, gwPorts: 4, swPorts: 28, swPortName: "QSFP28 1", realIdentity: real, withAP: true, clientRecord: rec}
	}
	writeFile(file, "baseline")

	// The upstream devices report the real MACs as clients with the personas' addresses.
	p := mk(false, "both")
	gw := payload(t, "uxg", 4, p.gateway(time.Time{}))
	if got := macs(portRow(t, gw, 2)["mac_table"]); !reflect.DeepEqual(got, []string{realMAC, realAPMAC}) {
		t.Fatalf("gateway port 2 clients: %v", got)
	}
	if c := portRow(t, gw, 2)["mac_table"].([]any)[0].(map[string]any); c["ip"] != swIP {
		t.Fatalf("the client must carry the switch persona's address: %v", c)
	}
	if portRow(t, gw, 3)["up"] != true || len(gw["lldp_table"].([]any)) != 2 {
		t.Fatal("the gateway must show the edge switch on its next port")
	}
	edge := payload(t, "usw", 28, p.edge(time.Time{}))
	if got := macs(portRow(t, edge, 2)["mac_table"]); !reflect.DeepEqual(got, []string{realMAC, realAPMAC}) {
		t.Fatalf("edge port 2 clients: %v", got)
	}
	if _, has := portRow(t, edge, 25)["mac_table"]; has {
		t.Fatal("no clients on the edge's uplink")
	}
	if _, has := portRow(t, payload(t, "uxg", 4, mk(false, "").gateway(time.Time{})), 2)["mac_table"]; has {
		t.Fatal("without -client-record the gateway reports no client")
	}

	// Way B: virtual identities, the real MACs only as second interfaces.
	writeFile(file, "if-table-real-mac")
	sw := payload(t, "usw", 28, p.sw(time.Time{}))
	ap := payload(t, "uap", 1, p.ap(time.Time{}))
	if got := macs(sw["if_table"]); !reflect.DeepEqual(got, []string{swMAC, realMAC}) {
		t.Fatalf("switch if_table: %v", got)
	}
	if got := macs(ap["if_table"]); !reflect.DeepEqual(got, []string{apMAC, realAPMAC}) {
		t.Fatalf("ap if_table: %v", got)
	}
	if got := macs(portRow(t, sw, apPort)["mac_table"]); !reflect.DeepEqual(got, []string{apMAC}) {
		t.Fatalf("the switch lists the AP persona's MAC on its port: %v", got)
	}

	// Way A: the real MACs are the identities; the variant adds nothing.
	a := mk(true, "gateway")
	sw, ap = payload(t, "usw", 28, a.sw(time.Time{})), payload(t, "uap", 1, a.ap(time.Time{}))
	if got := macs(sw["if_table"]); !reflect.DeepEqual(got, []string{realMAC}) {
		t.Fatalf("switch if_table: %v", got)
	}
	if got := macs(ap["if_table"]); !reflect.DeepEqual(got, []string{realAPMAC}) {
		t.Fatalf("ap if_table: %v", got)
	}
	if got := macs(portRow(t, sw, apPort)["mac_table"]); !reflect.DeepEqual(got, []string{realAPMAC}) {
		t.Fatalf("switch port 1: %v", got)
	}
	if ap["lldp_table"].([]any)[0].(map[string]any)["chassis_id"] != realMAC {
		t.Fatal("the AP must name the switch persona's identity")
	}
}

func TestIPPrefix(t *testing.T) {
	defer setPrefix("192.0.2.")
	for _, bad := range []string{"203.0.113.", "10.0.0", "10.0.0.0/24", "8.8.8.", ""} {
		if setPrefix(bad) == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	if err := setPrefix("10.20.30."); err != nil || swIP != "10.20.30.22" || apIP != "10.20.30.24" {
		t.Fatalf("%v %s %s", err, swIP, apIP)
	}
}

func lldpFor(m map[string]any, chassis string) map[string]any {
	list, _ := m["lldp_table"].([]any)
	for _, r := range list {
		if r := r.(map[string]any); r["chassis_id"] == chassis {
			return r
		}
	}
	return nil
}

// The hypervisor scenes (issue #5): what reaches the controller in each.
func TestHypervisorScenes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "variant")
	mk := func(args ...string) *probe {
		t.Helper()
		p := &probe{file: file, gwPort: 2, swPort: 25, gwPorts: 4, swPorts: 28, swPortName: "QSFP28 1"}
		mode, host := "none", "client"
		if len(args) > 0 {
			mode = args[0]
		}
		if len(args) > 1 {
			host = args[1]
		}
		if err := p.setHypervisor(mode, 2, 3, "USL48B", host, 48, ""); err != nil {
			t.Fatal(err)
		}
		return p
	}
	sw := func(p *probe) map[string]any { return payload(t, "usw", 28, p.sw(time.Time{})) }
	vs := func(p *probe) map[string]any { return payload(t, "usw", 52, p.vswitch(time.Time{})) }
	behind := []string{hostMAC, guestMAC(1), guestMAC(2), guestMAC(3)}
	writeFile(file, "baseline")
	none := sw(mk())

	// Flat, the issue as reported: everything on the switch persona's port, no neighbour.
	flat := sw(mk("flat"))
	if got := macs(portRow(t, flat, 2)["mac_table"]); !reflect.DeepEqual(got, behind) {
		t.Fatalf("flat: port 2 clients %v", got)
	}
	if len(flat["lldp_table"].([]any)) != 1 {
		t.Fatal("flat: the switch must report no neighbour on the hypervisor's port")
	}

	// The virtual switch, host as a client: the port holds the persona only,
	// and the persona holds the host and the guests one per port.
	p := mk("vswitch")
	base := sw(p)
	if got := macs(portRow(t, base, 2)["mac_table"]); !reflect.DeepEqual(got, []string{vsMAC}) {
		t.Fatalf("vswitch: port 2 clients %v", got)
	}
	if r := lldpFor(base, vsMAC); r == nil || r["local_port_idx"] != float64(2) || r["port_id"] != "Port 48" {
		t.Fatalf("vswitch: the switch must name the virtual switch on port 2: %v", r)
	}
	v := vs(p)
	for i, mac := range behind {
		if got := macs(portRow(t, v, i+1)["mac_table"]); !reflect.DeepEqual(got, []string{mac}) {
			t.Fatalf("vswitch port %d: %v", i+1, got)
		}
	}
	up := portRow(t, v, 48)
	if _, has := up["mac_table"]; has || up["is_uplink"] != true || portRow(t, v, 1)["is_uplink"] != false {
		t.Fatalf("only port 48 is the virtual switch's uplink, with no clients: %v", up)
	}
	if r := lldpFor(v, swMAC); r == nil || r["port_id"] != "Port 2" || r["local_port_idx"] != float64(48) || r["local_port_name"] != "Port 48" {
		t.Fatalf("the virtual switch must name the switch persona's port 2 from its port 48: %v", r)
	}
	if got := macs(v["if_table"]); !reflect.DeepEqual(got, []string{vsMAC}) {
		t.Fatalf("if_table %v", got)
	}

	// Where the host's MAC goes.
	iface := vs(mk("vswitch", "interface"))
	if got := macs(iface["if_table"]); !reflect.DeepEqual(got, []string{vsMAC, hostMAC}) {
		t.Fatalf("interface: if_table %v", got)
	}
	if got := macs(portRow(t, iface, 1)["mac_table"]); !reflect.DeepEqual(got, []string{guestMAC(1)}) {
		t.Fatalf("interface: the host must not be a client: %v", got)
	}
	id := mk("vswitch", "identity")
	if got := macs(vs(id)["if_table"]); !reflect.DeepEqual(got, []string{hostMAC}) {
		t.Fatalf("identity: if_table %v", got)
	}
	if got := macs(portRow(t, sw(id), 2)["mac_table"]); !reflect.DeepEqual(got, []string{hostMAC}) {
		t.Fatalf("identity: port 2 clients %v", got)
	}

	// Each variant changes the one input it names, and nothing without the scene.
	checks := map[string]func(s, v map[string]any){
		"vswitch-guests-upstream": func(s, _ map[string]any) {
			if got := macs(portRow(t, s, 2)["mac_table"]); !reflect.DeepEqual(got, append([]string{vsMAC}, behind...)) {
				t.Errorf("port 2 clients %v", got)
			}
		},
		"vswitch-stray-upstream": func(s, _ map[string]any) {
			if got := macs(portRow(t, s, 2)["mac_table"]); !reflect.DeepEqual(got, []string{vsMAC, strayMAC}) {
				t.Errorf("port 2 clients %v", got)
			}
		},
		"vswitch-no-upstream-lldp": func(s, _ map[string]any) {
			if lldpFor(s, vsMAC) != nil {
				t.Error("the switch must not name the virtual switch")
			}
		},
		"vswitch-port-is-uplink": func(s, _ map[string]any) {
			r := portRow(t, s, 2)
			if _, has := r["mac_table"]; has || r["is_uplink"] != true || lldpFor(s, vsMAC) == nil {
				t.Errorf("port 2: %v", r)
			}
		},
		"vswitch-lag": func(s, v map[string]any) {
			a, b := portRow(t, s, 2), portRow(t, s, 3)
			if !reflect.DeepEqual(macs(a["mac_table"]), []string{vsMAC}) || b["up"] != true || len(macs(b["mac_table"])) != 0 || b["mac_table"] == nil {
				t.Errorf("members: %v %v", a, b)
			}
			if lldpFor(s, vsMAC) != nil || lldpFor(v, swMAC)["port_id"] != "Port 2" {
				t.Error("no neighbour on the switch; the virtual switch names the first member")
			}
		},
		"vswitch-lag-uplinks": func(s, v map[string]any) {
			for _, i := range []int{2, 3} {
				r := portRow(t, s, i)
				if _, has := r["mac_table"]; has || r["is_uplink"] != true || r["up"] != true {
					t.Errorf("member %d: %v", i, r)
				}
			}
			if lldpFor(s, vsMAC) != nil || lldpFor(v, swMAC)["port_id"] != "Port 2" {
				t.Error("the edge rests on the virtual switch's report alone")
			}
		},
		"vswitch-lag-other-member": func(s, v map[string]any) {
			a, b := portRow(t, s, 2), portRow(t, s, 3)
			if len(macs(a["mac_table"])) != 0 || !reflect.DeepEqual(macs(b["mac_table"]), []string{vsMAC}) || lldpFor(v, swMAC)["port_id"] != "Port 3" {
				t.Errorf("the edge must be on the second member: %v %v", a, b)
			}
		},
		"vswitch-guest-names": func(_, v map[string]any) {
			host := portRow(t, v, 1)["mac_table"].([]any)[0].(map[string]any)
			guest := portRow(t, v, 2)["mac_table"].([]any)[0].(map[string]any)
			if _, has := host["hostname"]; has || guest["hostname"] != "guest-01" {
				t.Errorf("only the guests are named: %v %v", host, guest)
			}
		},
		"vswitch-shared-port": func(_, v map[string]any) {
			if got := macs(portRow(t, v, 1)["mac_table"]); !reflect.DeepEqual(got, behind) {
				t.Errorf("virtual switch port 1 clients %v", got)
			}
			if _, has := portRow(t, v, 2)["mac_table"]; has {
				t.Error("no clients on the other ports")
			}
		},
	}
	for name := range variants {
		if !strings.HasPrefix(name, vsVariants) {
			continue
		}
		if strings.HasPrefix(name, "vswitch-gw-") {
			continue // TestHypervisorOnTheGateway
		}
		check, ok := checks[name]
		if !ok {
			t.Errorf("%s has no check", name)
			continue
		}
		writeFile(file, name)
		s, v2 := sw(p), vs(p)
		onlyVS := name == "vswitch-shared-port" || name == "vswitch-guest-names"
		both := name == "vswitch-lag-other-member" // the edge moves: both ends say so
		if !both && (reflect.DeepEqual(s, base) != onlyVS || reflect.DeepEqual(v2, v) == onlyVS) {
			t.Errorf("%s must change one device's inform only", name)
		}
		if both && (reflect.DeepEqual(s, base) || reflect.DeepEqual(v2, v)) {
			t.Errorf("%s must change both ends", name)
		}
		check(s, v2)
		if !reflect.DeepEqual(sw(mk()), none) || !reflect.DeepEqual(sw(mk("flat")), flat) {
			t.Errorf("%s must do nothing without -hypervisor vswitch", name)
		}
	}
}

func TestHypervisorFlagsRefused(t *testing.T) {
	for name, set := range map[string]func(p *probe) error{
		"mode":           func(p *probe) error { return p.setHypervisor("bridge", 2, 3, "USL48B", "client", 48, "") },
		"uplink port":    func(p *probe) error { return p.setHypervisor("flat", 25, 3, "USL48B", "client", 48, "") },
		"ap port":        func(p *probe) error { return p.setHypervisor("flat", apPort, 3, "USL48B", "client", 48, "") },
		"too many":       func(p *probe) error { return p.setHypervisor("flat", 2, 64, "USL48B", "client", 48, "") },
		"not a switch":   func(p *probe) error { return p.setHypervisor("vswitch", 2, 3, "UAPA697", "client", 48, "") },
		"does not fit":   func(p *probe) error { return p.setHypervisor("vswitch", 2, 4, "USMINI", "client", 5, "") },
		"uplink missing": func(p *probe) error { return p.setHypervisor("vswitch", 2, 3, "USMINI", "client", 6, "") },
		"host":           func(p *probe) error { return p.setHypervisor("vswitch", 2, 3, "USL48B", "spoof", 48, "") },
		"second member":  func(p *probe) error { return p.setHypervisor("vswitch", 24, 3, "USL48B", "client", 48, "") },
	} {
		p := &probe{swPort: 25, swPorts: 28, withAP: true}
		if set(p) == nil || p.hypervisor != "" {
			t.Errorf("%s must be refused", name)
		}
	}
	p := &probe{swPort: 25, swPorts: 28}
	if err := p.setHypervisor("vswitch", 2, 4, "USMINI", "interface", 5, ""); err != nil || p.vsPorts != 5 || p.vsUplinkNm != "Port 5" {
		t.Fatalf("four guests fit a five-port model when the host is not a client: %v %+v", err, p)
	}
}

// The hypervisor on a port of the gateway (the rr site's case, docs/36).
func TestHypervisorOnTheGateway(t *testing.T) {
	file := filepath.Join(t.TempDir(), "variant")
	mk := func(host string) *probe {
		p := &probe{file: file, gwPort: 2, swPort: 25, gwPorts: 4, swPorts: 28, swPortName: "QSFP28 1"}
		if err := p.setHypervisor("vswitch", 2, 3, "USL48B", host, 48, ""); err != nil {
			t.Fatal(err)
		}
		if err := p.setUpstream("gateway"); err != nil {
			t.Fatal(err)
		}
		return p
	}
	gw := func(p *probe) map[string]any { return payload(t, "uxg", 4, p.gateway(time.Time{})) }
	sw := func(p *probe) map[string]any { return payload(t, "usw", 28, p.sw(time.Time{})) }
	vs := func(p *probe) map[string]any { return payload(t, "usw", 52, p.vswitch(time.Time{})) }
	writeFile(file, "baseline")
	p := mk("client")

	// The virtual switch names the gateway's port 3; the switch persona is not involved.
	v := vs(p)
	if r := lldpFor(v, gwMAC); r == nil || r["port_id"] != "Port 3" || r["local_port_idx"] != float64(48) || lldpFor(v, swMAC) != nil {
		t.Fatalf("the virtual switch must name the gateway's port 3: %v", v["lldp_table"])
	}
	if got := macs(portRow(t, v, 1)["mac_table"]); !reflect.DeepEqual(got, []string{hostMAC}) {
		t.Fatalf("host and guests are still its clients: %v", got)
	}
	plain := &probe{file: file, gwPort: 2, swPort: 25, gwPorts: 4, swPorts: 28, swPortName: "QSFP28 1"}
	if !reflect.DeepEqual(sw(p), sw(plain)) {
		t.Fatal("the switch persona's inform must be the plain one")
	}
	// The gateway lists them on that port, as a real one would, and hears nobody there.
	g := gw(p)
	if got := macs(portRow(t, g, 3)["mac_table"]); !reflect.DeepEqual(got, []string{hostMAC, guestMAC(1), guestMAC(2), guestMAC(3)}) || portRow(t, g, 3)["up"] != true {
		t.Fatalf("gateway port 3: %v", portRow(t, g, 3))
	}
	if len(g["lldp_table"].([]any)) != 1 {
		t.Fatal("baseline: the gateway hears no neighbour on the hypervisor's port")
	}
	// The two variants change the gateway's lldp_table only.
	for name, chassis := range map[string]string{"vswitch-gw-host-lldp": hostMAC, "vswitch-gw-control": vsMAC} {
		writeFile(file, name)
		g2 := gw(p)
		if r := lldpFor(g2, chassis); r == nil || r["local_port_idx"] != float64(3) {
			t.Errorf("%s: the gateway must name %s on port 3: %v", name, chassis, g2["lldp_table"])
		}
		if !reflect.DeepEqual(vs(p), v) || !reflect.DeepEqual(sw(p), sw(plain)) {
			t.Errorf("%s must change the gateway only", name)
		}
		if !reflect.DeepEqual(gw(plain), payload(t, "uxg", 4, (&probe{file: file + ".none", gwPort: 2, swPort: 25, gwPorts: 4, swPorts: 28}).gateway(time.Time{}))) {
			t.Errorf("%s must do nothing without -hypervisor-upstream gateway", name)
		}
	}
	// With the host as an interface the control names the same persona.
	writeFile(file, "baseline")
	if got := macs(vs(mk("interface"))["if_table"]); !reflect.DeepEqual(got, []string{vsMAC, hostMAC}) {
		t.Fatalf("if_table: %v", got)
	}

	for name, q := range map[string]*probe{
		"not vswitch":  {gwPort: 2, gwPorts: 4, hypervisor: "flat"},
		"no such port": {gwPort: 4, gwPorts: 4, hypervisor: "vswitch"},
		"edge uses it": {gwPort: 2, gwPorts: 4, hypervisor: "vswitch", clientRecord: "edge"},
	} {
		if q.setUpstream("gateway") == nil || q.hvOnGW {
			t.Errorf("%s must be refused", name)
		}
	}
	// external: the service supplies the persona; the gateway's side is the
	// same and no persona of the probe's own is involved.
	writeFile(file, "vswitch-gw-host-lldp")
	x := &probe{file: file, gwPort: 2, swPort: 25, gwPorts: 4, swPorts: 28, swPortName: "QSFP28 1"}
	if err := x.setHypervisor("external", 0, 3, "", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	if x.setUpstream("switch") == nil {
		t.Error("external needs the gateway as upstream")
	}
	if err := x.setUpstream("gateway"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gw(x), gw(p)) || !reflect.DeepEqual(sw(x), sw(plain)) {
		t.Error("external: the gateway as with the probe's own persona, the switch persona plain")
	}
	if (&probe{}).setUpstream("router") == nil || (&probe{}).setUpstream("switch") != nil {
		t.Error("only switch and gateway")
	}
}
