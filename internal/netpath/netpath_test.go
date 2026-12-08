package netpath

import "testing"

func TestParseRouteAndARP(t *testing.T) {
	route := "Iface\tDestination\tGateway\tFlags\n" +
		"eth0\t0000FEA9\t00000000\t0001\n" +
		"eth0\t00000000\t0100000A\t0003\n" // gateway 10.0.0.1 (little endian)
	iface, gw, err := ParseDefaultGateway(route)
	if err != nil || iface != "eth0" || gw != "10.0.0.1" {
		t.Fatal(iface, gw, err)
	}
	arp := "IP address       HW type     Flags       HW address            Mask     Device\n" +
		"10.0.0.1         0x1         0x2         02:AA:BB:CC:DD:01     *        eth0\n" +
		"10.0.0.7         0x1         0x2         02:aa:bb:cc:dd:07     *        eth1\n"
	if m, ok := ParseARP(arp, "eth0", "10.0.0.1"); !ok || m != "02:aa:bb:cc:dd:01" {
		t.Fatal(m, ok)
	}
	if _, ok := ParseARP(arp, "eth0", "10.0.0.7"); ok {
		t.Fatal("wrong interface must not match")
	}
	if _, _, err := ParseDefaultGateway("Iface\n"); err == nil {
		t.Fatal("no default route must be an error")
	}
}
