// Package hp1910test is a fake HP 1910-24 for tests.
package hp1910test

import (
	"fmt"
	"testing"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/hp1910"
	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c"
	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c/snmptest"
)

// Fake is a fake 1910 behind a fake SNMP agent. It is built from the RFCs that
// define each object, not from a capture of a real switch: the interface
// names, the ifIndex numbering and the strings that carry the product number
// are assumptions, and every address in it is synthetic.
type Fake struct {
	*snmptest.Agent
	product hp1910.Product
	// ifIndex of port i (0-based) is base+i, so nothing can pass by treating a
	// position as an interface number.
	base int
	// ifxByName is the ifIndex of each front-panel port by its interface name.
	ifxByName map[string]int
}

// Community is the read community the fake accepts.
const Community = "test-read"

const ifTypeEthernet = 6

func (f *Fake) ifx(i int) int { return f.base + i }

// New builds a healthy switch of the given product number: every access
// port up at its top speed except the second (link down) and third (admin
// down); uplinks down except the first.
func New(t testing.TB, number string) *Fake {
	t.Helper()
	p, ok := hp1910.LookupProduct(number)
	if !ok {
		t.Fatalf("no product %s", number)
	}
	f := &Fake{Agent: snmptest.New(t, Community), product: p, base: 11, ifxByName: map[string]int{}}
	a := f.Agent
	a.Str("1.3.6.1.2.1.1.1.0", "fake Comware switch")
	a.Ticks("1.3.6.1.2.1.1.3.0", 123456)
	a.Str("1.3.6.1.2.1.1.5.0", "lab-1910")
	a.Str("1.3.6.1.2.1.47.1.1.1.1.2.1", p.Name)
	a.Str("1.3.6.1.2.1.47.1.1.1.1.13.1", p.Name+" "+p.Number)
	n := p.Access + p.Uplinks
	for i := 0; i < n; i++ {
		x := f.ifx(i)
		name, speed := fmt.Sprintf("Ethernet1/0/%d", i+1), p.AccessSpeeds[len(p.AccessSpeeds)-1]
		if i >= p.Access {
			speed = p.UplinkSpeeds[len(p.UplinkSpeeds)-1]
		}
		if speed == 1000 {
			name = fmt.Sprintf("GigabitEthernet1/0/%d", i+1)
		}
		f.ifxByName[name] = x
		admin, oper := int64(1), int64(1)
		switch {
		case i == 1:
			oper = 2
		case i == 2:
			admin, oper = 2, 2
		case i > p.Access:
			oper = 2
		}
		a.Str(fmt.Sprintf("1.3.6.1.2.1.2.2.1.2.%d", x), name)
		a.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.3.%d", x), ifTypeEthernet)
		a.Gauge(fmt.Sprintf("1.3.6.1.2.1.2.2.1.5.%d", x), uint64(speed)*1_000_000)
		a.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.7.%d", x), admin)
		a.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.8.%d", x), oper)
		a.Counter32(fmt.Sprintf("1.3.6.1.2.1.2.2.1.10.%d", x), uint64(1000+i))
		a.Counter32(fmt.Sprintf("1.3.6.1.2.1.2.2.1.11.%d", x), 10)
		a.Counter32(fmt.Sprintf("1.3.6.1.2.1.2.2.1.13.%d", x), 3)
		a.Counter32(fmt.Sprintf("1.3.6.1.2.1.2.2.1.14.%d", x), 4)
		a.Counter32(fmt.Sprintf("1.3.6.1.2.1.2.2.1.16.%d", x), uint64(2000+i))
		a.Counter32(fmt.Sprintf("1.3.6.1.2.1.2.2.1.17.%d", x), 20)
		a.Counter32(fmt.Sprintf("1.3.6.1.2.1.2.2.1.19.%d", x), 5)
		a.Counter32(fmt.Sprintf("1.3.6.1.2.1.2.2.1.20.%d", x), 6)
		a.Str(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.1.%d", x), name)
		a.Counter32(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.2.%d", x), 1)
		a.Counter32(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.3.%d", x), 2)
		a.Counter32(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.4.%d", x), 3)
		a.Counter32(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.5.%d", x), 4)
		a.Counter64(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.6.%d", x), uint64(5_000_000_000+i))
		a.Counter64(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.10.%d", x), uint64(6_000_000_000+i))
		a.Gauge(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.15.%d", x), uint64(speed))
		a.Str(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.18.%d", x), "")
		a.Int(fmt.Sprintf("1.3.6.1.2.1.10.7.2.1.19.%d", x), 3)
		a.Int(fmt.Sprintf("1.3.6.1.2.1.26.5.1.1.1.%d.1", x), 1)
		// bridge port numbers are 1-based positions, deliberately not the ifIndex
		a.Int(fmt.Sprintf("1.3.6.1.2.1.17.1.4.1.2.%d", i+1), int64(x))
		a.Gauge(fmt.Sprintf("1.3.6.1.2.1.17.7.1.4.5.1.1.%d", i+1), 1)
	}
	// interfaces that are not front-panel ports
	for x, typ := range map[int]int64{200: 136, 201: 1, 202: 161} {
		a.Str(fmt.Sprintf("1.3.6.1.2.1.2.2.1.2.%d", x), fmt.Sprintf("virtual%d", x))
		a.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.3.%d", x), typ)
		a.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.8.%d", x), 1)
		a.Str(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.1.%d", x), fmt.Sprintf("virtual%d", x))
	}
	return f
}

// AddPoE gives the fake a POWER-ETHERNET-MIB whose port numbers are the
// ifIndexes (byIfIndex) or 1-based positions.
func (f *Fake) AddPoE(byIfIndex bool) {
	f.Gauge("1.3.6.1.2.1.105.1.3.1.1.2.1", 180)
	for i := 0; i < f.product.Access; i++ {
		n := i + 1
		if byIfIndex {
			n = f.ifx(i)
		}
		det := int64(2) // searching
		if i == 0 {
			det = 3 // delivering
		}
		f.Int(fmt.Sprintf("1.3.6.1.2.1.105.1.1.1.3.1.%d", n), 1)
		f.Int(fmt.Sprintf("1.3.6.1.2.1.105.1.1.1.6.1.%d", n), det)
	}
}

// AddClients gives the fake a forwarding database and one LLDP neighbour.
func (f *Fake) AddClients() {
	// VLAN 1 and VLAN 20 each have their own FDB; the ids differ from the VLAN ids
	f.Gauge("1.3.6.1.2.1.17.7.1.4.2.1.3.0.1", 101)
	f.Gauge("1.3.6.1.2.1.17.7.1.4.2.1.3.0.20", 120)
	fdb := func(fdbID, last, bridgePort int, status int64) {
		idx := fmt.Sprintf("%d.2.0.0.0.0.%d", fdbID, last)
		f.Int("1.3.6.1.2.1.17.7.1.2.2.1.2."+idx, int64(bridgePort))
		f.Int("1.3.6.1.2.1.17.7.1.2.2.1.3."+idx, status)
	}
	fdb(101, 1, 1, 3)  // learned on port 1, VLAN 1
	fdb(120, 2, 4, 5)  // static on port 4, VLAN 20
	fdb(101, 3, 0, 4)  // the switch itself
	fdb(101, 4, 99, 3) // learned on an aggregate
	// LLDP local port numbers are their own numbering; port 1 is named by its ifName
	f.Int("1.0.8802.1.1.2.1.3.7.1.2.501", 5)
	f.Str("1.0.8802.1.1.2.1.3.7.1.3.501", "Ethernet1/0/1")
	f.Int("1.0.8802.1.1.2.1.3.7.1.2.777", 7)
	f.Str("1.0.8802.1.1.2.1.3.7.1.3.777", "not-an-interface")
	// built from a third-party report of a real 1910-24G (docs/11): the local
	// port table lists only some ports, yet neighbours are seen on others. This
	// neighbour is on local port 4, which only the bridge port table explains.
	for _, row := range []string{"0.501.1", "0.777.1", "0.4.1"} {
		f.Int("1.0.8802.1.1.2.1.4.1.1.4."+row, 4)
		f.Bytes("1.0.8802.1.1.2.1.4.1.1.5."+row, []byte{2, 0, 0, 0, 0, 0xaa})
		f.Int("1.0.8802.1.1.2.1.4.1.1.6."+row, 5)
		f.Str("1.0.8802.1.1.2.1.4.1.1.7."+row, "eth0")
		f.Str("1.0.8802.1.1.2.1.4.1.1.8."+row, "uplink")
		f.Str("1.0.8802.1.1.2.1.4.1.1.9."+row, "neighbour")
		f.Str("1.0.8802.1.1.2.1.4.1.1.10."+row, "a test device")
	}
	f.Int("1.0.8802.1.1.2.1.4.2.1.3.0.501.1.1.4.192.0.2.9", 2)
	// the neighbour on local port 4: bridge and router capable, bridge enabled,
	// an IPv4 and an IPv6 management address (documentation ranges)
	f.Bytes("1.0.8802.1.1.2.1.4.1.1.11.0.4.1", []byte{0x28, 0})
	f.Bytes("1.0.8802.1.1.2.1.4.1.1.12.0.4.1", []byte{0x20, 0})
	// the neighbour on local port 501 answers in the form a real 1820-8G was
	// seen to use: first octet zero, bits in the second (bridge and router)
	f.Bytes("1.0.8802.1.1.2.1.4.1.1.11.0.501.1", []byte{0, 0x14})
	f.Bytes("1.0.8802.1.1.2.1.4.1.1.12.0.501.1", []byte{0x14, 0x14})
	f.Int("1.0.8802.1.1.2.1.4.2.1.3.0.4.1.1.4.192.0.2.10", 2)
	f.Int("1.0.8802.1.1.2.1.4.2.1.3.0.4.1.2.16.32.1.13.184.0.0.0.0.0.0.0.0.0.0.0.5", 2)
}

// Reader is a reader of the fake with short timeouts.
func (f *Fake) Reader(t testing.TB) *hp1910.Reader {
	t.Helper()
	c, err := snmpv2c.Dial(snmpv2c.Options{Address: f.Addr(), Community: Community, Timeout: time.Second, Retries: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &hp1910.Reader{C: c}
}

// New1820 is a fake shaped like the real 1820-8G (J9979A) as a tester observed
// it on 2026-12-09 (docs/11): no ENTITY-MIB, the product number only in
// sysDescr, ports named "1" to "8" at ifIndex 1 to 8, a CPU interface and four
// trunks that are not typed as Ethernet, and no duplex object. The values are
// made up; only the shape is from the device.
func New1820(t testing.TB) *Fake {
	t.Helper()
	p, _ := hp1910.LookupProduct("J9979A")
	f := &Fake{Agent: snmptest.New(t, Community), product: p, base: 1, ifxByName: map[string]int{}}
	a := f.Agent
	a.Str("1.3.6.1.2.1.1.1.0", "HPE OfficeConnect Switch 1820 8G J9979A, PT.00.00, Linux 0.0.0, U-Boot 0.0.0")
	a.Ticks("1.3.6.1.2.1.1.3.0", 123456)
	a.Str("1.3.6.1.2.1.1.5.0", "lab-1820")
	row := func(x int, name, descr string, typ, oper int64, mbps uint64) {
		a.Str(fmt.Sprintf("1.3.6.1.2.1.2.2.1.2.%d", x), descr)
		a.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.3.%d", x), typ)
		a.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.7.%d", x), 1)
		a.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.8.%d", x), oper)
		a.Gauge(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.15.%d", x), mbps)
		a.Counter64(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.6.%d", x), uint64(4_000_000_000_000+x))
		a.Counter64(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.10.%d", x), uint64(x))
		a.Counter32(fmt.Sprintf("1.3.6.1.2.1.2.2.1.14.%d", x), 0)
		a.Str(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.1.%d", x), name)
		a.Str(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.18.%d", x), "")
	}
	for i := 1; i <= 8; i++ {
		oper, mbps := int64(1), uint64(1000)
		if i > 4 {
			oper, mbps = 2, 0
		}
		row(i, fmt.Sprint(i), fmt.Sprintf("%d Gigabit - Level", i), ifTypeEthernet, oper, mbps)
		f.ifxByName[fmt.Sprint(i)] = i
		a.Int(fmt.Sprintf("1.3.6.1.2.1.17.1.4.1.2.%d", i), int64(i))
	}
	row(53, "CPU", "CPU Interface", 1, 1, 0)
	for i := 1; i <= 4; i++ {
		row(53+i, fmt.Sprintf("TRK%d", i), fmt.Sprintf("TRK%d", i), 161, 2, 0)
	}
	return f
}

// NewV1910 is a fake shaped like a real HPE V1910-24G (JE006A, software 5.20
// Release 1519P06) as its owner's SNMP walk of 2026-12-09 showed it.
// The shape is the switch's; every value is made up. What differs from New:
//   - the 28 ports are ifIndex 1 to 28 and typed gigabitEthernet(117), with
//     NULL0 (type 1) and Vlan-interface1 (type 136) after them;
//   - the bridge port number of a port equals its ifIndex;
//   - the product number stands alone in entPhysicalModelName, on two rows;
//   - an unlabelled port's ifAlias is "<name> Interface";
//   - a port without link answers ifHighSpeed 0, ifSpeed 1000000000 and
//     duplex unknown(1);
//   - dot1qVlanFdbId rows carry a non-zero time mark, and the FDB id equals
//     the VLAN id;
//   - the LLDP local port table lists only ports with link, numbered by
//     bridge port, some with a MAC address as their port id;
//   - the POWER-ETHERNET-MIB does not exist.
//
// Ports 20, 22 (100 Mbit/s) and 24 have link; port 14 is in VLAN 10.
func NewV1910(t testing.TB) *Fake {
	t.Helper()
	p, _ := hp1910.LookupProduct("JE006A")
	f := &Fake{Agent: snmptest.New(t, Community), product: p, base: 1, ifxByName: map[string]int{}}
	a := f.Agent
	a.Str("1.3.6.1.2.1.1.1.0", "HPE V1910-24G Switch Software Version 5.20, Release 1519P06\r\nCopyright(c) 2010-2018 Hewlett Packard Enterprise Development, L.P.")
	a.Ticks("1.3.6.1.2.1.1.3.0", 8640000)
	a.Str("1.3.6.1.2.1.1.5.0", "switch-1")
	a.Str("1.3.6.1.2.1.47.1.1.1.1.2.1", "HPE V1910-24G Switch Software Version Release 1519P06")
	a.Str("1.3.6.1.2.1.47.1.1.1.1.13.1", "JE006A")
	a.Str("1.3.6.1.2.1.47.1.1.1.1.2.2", "CONTAINER LEVEL1")
	a.Str("1.3.6.1.2.1.47.1.1.1.1.13.2", "")
	a.Str("1.3.6.1.2.1.47.1.1.1.1.2.8", "MODULE LEVEL1")
	a.Str("1.3.6.1.2.1.47.1.1.1.1.13.8", "JE006A")
	link := map[int]uint64{20: 1000, 22: 100, 24: 1000} // ifIndex to Mbit/s
	row := func(x int, name string, typ int64, up bool) {
		oper := int64(2)
		if up {
			oper = 1
		}
		a.Str(fmt.Sprintf("1.3.6.1.2.1.2.2.1.2.%d", x), name)
		a.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.3.%d", x), typ)
		a.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.7.%d", x), 1)
		a.Int(fmt.Sprintf("1.3.6.1.2.1.2.2.1.8.%d", x), oper)
		a.Str(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.1.%d", x), name)
		a.Str(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.18.%d", x), name+" Interface")
	}
	for x := 1; x <= 28; x++ {
		name := fmt.Sprintf("GigabitEthernet1/0/%d", x)
		f.ifxByName[name] = x
		speed, up := link[x]
		row(x, name, 117, up)
		var in, out uint64
		duplex := int64(1)
		if up {
			in, out, duplex = 5_000_000_000+uint64(x), 6_000_000_000+uint64(x), 3
		}
		a.Gauge(fmt.Sprintf("1.3.6.1.2.1.2.2.1.5.%d", x), map[bool]uint64{true: speed * 1_000_000, false: 1_000_000_000}[up])
		a.Gauge(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.15.%d", x), speed) // 0 without link
		a.Counter32(fmt.Sprintf("1.3.6.1.2.1.2.2.1.10.%d", x), in&0xffffffff)
		a.Counter32(fmt.Sprintf("1.3.6.1.2.1.2.2.1.14.%d", x), 0)
		a.Counter64(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.6.%d", x), in)
		a.Counter64(fmt.Sprintf("1.3.6.1.2.1.31.1.1.1.10.%d", x), out)
		a.Int(fmt.Sprintf("1.3.6.1.2.1.10.7.2.1.19.%d", x), duplex)
		a.Int(fmt.Sprintf("1.3.6.1.2.1.26.5.1.1.1.%d.1", x), 1)
		a.Int(fmt.Sprintf("1.3.6.1.2.1.17.1.4.1.2.%d", x), int64(x))
		pvid := uint64(1)
		if x == 14 {
			pvid = 10
		}
		a.Gauge(fmt.Sprintf("1.3.6.1.2.1.17.7.1.4.5.1.1.%d", x), pvid)
	}
	row(29, "NULL0", 1, true)
	row(30, "Vlan-interface1", 136, true)
	// the VLAN to FDB id map, with the time marks a real agent puts in the index
	for mark, vlan := range map[int]uint64{1010: 1, 1027: 10, 1028: 20} {
		a.Gauge(fmt.Sprintf("1.3.6.1.2.1.17.7.1.4.2.1.3.%d.%d", mark, vlan), vlan)
	}
	// learned addresses: one behind port 22, two behind port 24 (one of them in VLAN 20)
	for _, e := range []struct{ fdb, mac, port int }{{1, 1, 22}, {1, 2, 24}, {20, 3, 24}} {
		a.Int(fmt.Sprintf("1.3.6.1.2.1.17.7.1.2.2.1.2.%d.2.0.0.0.0.%d", e.fdb, e.mac), int64(e.port))
		a.Int(fmt.Sprintf("1.3.6.1.2.1.17.7.1.2.2.1.3.%d.2.0.0.0.0.%d", e.fdb, e.mac), 3)
	}
	// LLDP local ports: only those with link; 20 and 24 give a MAC address as
	// their port id (subtype 3), 22 its interface name (subtype 5)
	for x := range link {
		name := fmt.Sprintf("GigabitEthernet1/0/%d", x)
		if x == 22 {
			a.Int(fmt.Sprintf("1.0.8802.1.1.2.1.3.7.1.2.%d", x), 5)
			a.Str(fmt.Sprintf("1.0.8802.1.1.2.1.3.7.1.3.%d", x), name)
		} else {
			a.Int(fmt.Sprintf("1.0.8802.1.1.2.1.3.7.1.2.%d", x), 3)
			a.Bytes(fmt.Sprintf("1.0.8802.1.1.2.1.3.7.1.3.%d", x), []byte{2, 0, 0, 0, 0, byte(x)})
		}
		a.Str(fmt.Sprintf("1.0.8802.1.1.2.1.3.7.1.4.%d", x), name+" Interface")
	}
	// Three neighbours, in the forms the owner's walk showed: rows indexed by a
	// large time mark that differs per row, the local port number (equal to the
	// bridge port) and an index; two neighbours on one port. On port 20 the
	// chassis id is a network address (address family 1, then four octets), the
	// port id a local string, with one IPv4 management address whose index has
	// a length before the address, and capabilities in a single octet. On port
	// 24 one chassis id is a MAC address and one a local string, both with a
	// MAC address as port id and a capability octet of zero.
	rem := func(row string, csub int64, chassis []byte, psub int64, port []byte, name string, caps byte) {
		a.Int("1.0.8802.1.1.2.1.4.1.1.4."+row, csub)
		a.Bytes("1.0.8802.1.1.2.1.4.1.1.5."+row, chassis)
		a.Int("1.0.8802.1.1.2.1.4.1.1.6."+row, psub)
		a.Bytes("1.0.8802.1.1.2.1.4.1.1.7."+row, port)
		a.Str("1.0.8802.1.1.2.1.4.1.1.8."+row, "a port")
		a.Str("1.0.8802.1.1.2.1.4.1.1.9."+row, name)
		a.Str("1.0.8802.1.1.2.1.4.1.1.10."+row, "a device")
		a.Bytes("1.0.8802.1.1.2.1.4.1.1.11."+row, []byte{caps})
		a.Bytes("1.0.8802.1.1.2.1.4.1.1.12."+row, []byte{caps})
	}
	rem("700000001.20.1", 5, []byte{1, 192, 0, 2, 9}, 7, []byte("port-a"), "neighbour-1", 0x24)
	rem("700000002.24.1", 4, []byte{2, 0, 0, 0, 0, 0x41}, 3, []byte{2, 0, 0, 0, 0, 0x42}, "neighbour-2", 0)
	rem("700000003.24.2", 7, []byte("local-id"), 3, []byte{2, 0, 0, 0, 0, 0x43}, "neighbour-2", 0)
	a.Int("1.0.8802.1.1.2.1.4.2.1.3.700000001.20.1.1.4.192.0.2.9", 1)
	return f
}
