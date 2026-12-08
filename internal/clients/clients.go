// Package clients joins every source of client information about the real
// network into one list, so the maintainer (and later the UniFi gateway) sees the
// same client the same way: the CX's MAC table (port and VLAN, authoritative
// for wired), the CX's IP neighbour table (MAC to IP), Mist's wired client
// search (DHCP hostname, vendor class, IP, VLAN), Mist's wireless client stats
// (AP, SSID, band, signal, rates) and LLDP neighbours (which learned MACs are
// infrastructure, not clients).
//
// The package is pure: callers do the I/O (all GET-only reads). It reports
// disagreements between sources instead of silently picking one.
package clients

import (
	"fmt"
	"sort"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/model"
)

// IPBinding is one IP-to-MAC binding from the switch's neighbour table.
type IPBinding struct{ IP, MAC string }

// WiredHint is what Mist knows about a wired client.
type WiredHint struct {
	MAC, IP, Port, Hostname, FQDN, VendorClass string
	VLAN                                       int
	HasVLAN                                    bool
}

// Inputs are the already-read sources. Any may be empty or unread.
type Inputs struct {
	Switch   model.SwitchSnapshot // MACs, Neighbors (MACsKnown / NeighborsKnown say if they were read)
	Uplinks  map[string]bool      // native port names that are uplinks or LAG members
	ARP      []IPBinding
	Wired    []WiredHint
	AP       model.APSnapshot
	APReadOK bool
}

// Client is one client as the sources, together, describe it.
type Client struct {
	MAC      string   `json:"mac"`
	Medium   string   `json:"medium"` // "wired", "wireless" or "infrastructure"
	IPs      []string `json:"ips,omitempty"`
	Hostname string   `json:"hostname,omitempty"`
	Vendor   string   `json:"dhcp_vendor_class,omitempty"`
	VLAN     int      `json:"vlan,omitempty"`
	Port     string   `json:"port,omitempty"` // CX port, wired and infrastructure
	Static   bool     `json:"static,omitempty"`
	Neighbor string   `json:"lldp_neighbor,omitempty"` // for infrastructure: the neighbour's advertised name
	// wireless
	SSID  string  `json:"ssid,omitempty"`
	Band  string  `json:"band,omitempty"`
	SNR   float64 `json:"snr_db,omitempty"`
	Proto string  `json:"proto,omitempty"`
	// Sources lists which sources contributed (cx-mac, cx-arp, mist-wired, mist-wireless, lldp).
	Sources []string `json:"sources"`
	// Notes are disagreements between sources about this client.
	Notes []string `json:"notes,omitempty"`
}

// Report is the join plus a summary that carries no identifiers.
type Report struct {
	Clients                         []Client
	Wired, Wireless, Infrastructure int
	PerVLAN                         map[int]int
	PerPort                         map[string]int
	Mismatches                      int
	Unread                          []string // sources that were not read: absence of a client from them means nothing
}

// Join merges the sources.
func Join(in Inputs) Report {
	byMAC := map[string]*Client{}
	get := func(mac string) *Client {
		c := byMAC[mac]
		if c == nil {
			c = &Client{MAC: mac}
			byMAC[mac] = c
		}
		return c
	}
	add := func(c *Client, src string) {
		for _, s := range c.Sources {
			if s == src {
				return
			}
		}
		c.Sources = append(c.Sources, src)
	}
	var rep Report
	rep.PerVLAN, rep.PerPort = map[int]int{}, map[string]int{}

	// LLDP: a MAC that is an LLDP chassis on a port is infrastructure.
	nbByPort := map[string]model.Neighbor{}
	if in.Switch.NeighborsKnown {
		for _, n := range in.Switch.Neighbors {
			nbByPort[n.Port] = n
			if m, ok := model.NormalizeMAC(n.ChassisID); ok {
				c := get(m)
				c.Medium, c.Port, c.Neighbor = "infrastructure", n.Port, firstNonEmpty(n.Name, n.Description)
				add(c, "lldp")
			}
		}
	} else {
		rep.Unread = append(rep.Unread, "cx-lldp")
	}

	// CX MAC table
	if in.Switch.MACsKnown {
		for _, m := range in.Switch.MACs {
			c := get(m.MAC)
			add(c, "cx-mac")
			if in.Uplinks[m.Port] {
				// learned behind an uplink or LAG: it is somewhere else on the
				// network, not attached to this switch's access ports
				if c.Medium == "" {
					c.Medium = "wired"
				}
				if c.Port == "" {
					c.Port = m.Port + " (behind uplink)"
				}
				if c.VLAN == 0 {
					c.VLAN = m.VLAN
				}
				continue
			}
			if c.Medium == "" {
				c.Medium = "wired"
			}
			c.Port, c.VLAN, c.Static = m.Port, m.VLAN, m.Static
		}
	} else {
		rep.Unread = append(rep.Unread, "cx-mac")
	}

	// CX ARP
	for _, a := range in.ARP {
		c := get(a.MAC)
		add(c, "cx-arp")
		addIP(c, a.IP)
	}

	// Mist wired clients
	for _, w := range in.Wired {
		m, ok := model.NormalizeMAC(w.MAC)
		if !ok {
			continue
		}
		c := get(m)
		add(c, "mist-wired")
		if w.IP != "" {
			if len(c.IPs) > 0 && !contains(c.IPs, w.IP) && contains(c.Sources, "cx-arp") {
				c.Notes = append(c.Notes, "IP differs: switch ARP says "+strings.Join(c.IPs, ",")+", Mist says "+w.IP)
			}
			addIP(c, w.IP)
		}
		c.Hostname = firstNonEmpty(c.Hostname, w.Hostname, w.FQDN)
		c.Vendor = firstNonEmpty(c.Vendor, w.VendorClass)
		if w.HasVLAN {
			if c.VLAN != 0 && c.VLAN != w.VLAN && contains(c.Sources, "cx-mac") {
				c.Notes = append(c.Notes, fmt.Sprintf("VLAN differs: switch says %d, Mist says %d", c.VLAN, w.VLAN))
			} else if c.VLAN == 0 {
				c.VLAN = w.VLAN
			}
		}
		if c.Medium == "" {
			c.Medium = "wired"
		}
		if w.Port != "" && c.Port != "" && !strings.HasPrefix(c.Port, w.Port) && !strings.Contains(c.Port, w.Port) && contains(c.Sources, "cx-mac") && !strings.Contains(c.Port, "uplink") {
			c.Notes = append(c.Notes, fmt.Sprintf("port differs: switch says %s, Mist says %s", c.Port, w.Port))
		}
	}

	// Mist wireless clients (the AP's)
	if in.APReadOK {
		for _, w := range in.AP.Clients {
			c := get(w.MAC)
			add(c, "mist-wireless")
			if c.Medium == "wired" && contains(c.Sources, "cx-mac") && !strings.Contains(c.Port, "uplink") && c.Port != "" {
				c.Notes = append(c.Notes, "seen as wireless by Mist and wired by the switch")
			}
			c.Medium = "wireless"
			c.SSID, c.Band, c.Proto = w.SSID, w.Band, w.Proto
			if v, ok := w.SNR.Get(); ok {
				c.SNR = v
			}
			if w.IP != "" {
				addIP(c, w.IP)
			}
			c.Hostname = firstNonEmpty(c.Hostname, w.Hostname)
			if v, ok := w.VLAN.Get(); ok && c.VLAN == 0 {
				c.VLAN = v
			}
		}
	} else {
		rep.Unread = append(rep.Unread, "mist-wireless")
	}

	for _, c := range byMAC {
		if c.Medium == "" {
			continue // only an ARP entry: an address with no known attachment
		}
		if len(c.Notes) > 0 {
			rep.Mismatches++
		}
		rep.Clients = append(rep.Clients, *c)
		switch c.Medium {
		case "wired":
			rep.Wired++
			if c.Port != "" && !strings.Contains(c.Port, "behind uplink") {
				rep.PerPort[c.Port]++
			}
		case "wireless":
			rep.Wireless++
		case "infrastructure":
			rep.Infrastructure++
		}
		if c.VLAN != 0 {
			rep.PerVLAN[c.VLAN]++
		}
	}
	sort.Slice(rep.Clients, func(i, j int) bool {
		a, b := rep.Clients[i], rep.Clients[j]
		if a.Medium != b.Medium {
			return a.Medium < b.Medium
		}
		return a.MAC < b.MAC
	})
	return rep
}

func addIP(c *Client, ip string) {
	if ip != "" && !contains(c.IPs, ip) {
		c.IPs = append(c.IPs, ip)
	}
}

func contains(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}
