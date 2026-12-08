// Package netpath finds, from this host's own network state, the MAC addresses
// that sit on the way between this host and the rest of the network: its own
// interface and its default gateway. The switch has learned those MACs on the
// port that faces us and everything beyond, which is the one port that must
// never be written (cutting it cuts the very connection used to read back and
// undo a change).
package netpath

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
)

// Path is the local end of the way out.
type Path struct {
	Iface      string
	OwnMAC     string // this host's MAC on the interface towards the gateway
	GatewayIP  string
	GatewayMAC string // empty if the ARP entry could not be read
}

// ParseDefaultGateway reads /proc/net/route text and returns the default
// route's interface and gateway IP.
func ParseDefaultGateway(route string) (iface, gw string, err error) {
	sc := bufio.NewScanner(strings.NewReader(route))
	sc.Scan() // header
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 3 || f[1] != "00000000" {
			continue
		}
		var v uint32
		if _, err := fmt.Sscanf(f[2], "%x", &v); err != nil {
			continue
		}
		ip := make(net.IP, 4)
		binary.LittleEndian.PutUint32(ip, v)
		return f[0], ip.String(), nil
	}
	return "", "", errors.New("netpath: no default route")
}

// ParseARP reads /proc/net/arp text and returns the MAC for ip on iface.
func ParseARP(arp, iface, ip string) (string, bool) {
	sc := bufio.NewScanner(strings.NewReader(arp))
	sc.Scan()
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) >= 6 && f[0] == ip && f[5] == iface && strings.Trim(f[3], "0:") != "" {
			return strings.ToLower(f[3]), true
		}
	}
	return "", false
}

// Local reads this host's path out. It reads only /proc and the interface list.
func Local() (Path, error) {
	rb, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return Path{}, err
	}
	iface, gw, err := ParseDefaultGateway(string(rb))
	if err != nil {
		return Path{}, err
	}
	p := Path{Iface: iface, GatewayIP: gw}
	if ni, err := net.InterfaceByName(iface); err == nil {
		p.OwnMAC = strings.ToLower(ni.HardwareAddr.String())
	}
	if ab, err := os.ReadFile("/proc/net/arp"); err == nil {
		p.GatewayMAC, _ = ParseARP(string(ab), iface, gw)
	}
	return p, nil
}
