package hp1910

import (
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/alexpitcher/controller-sidecar/internal/model"
	"github.com/alexpitcher/controller-sidecar/internal/snmpv2c"
)

// fetchClients adds the learned MAC table and the LLDP neighbours to snap.
// A table the agent does not implement stays unknown (MACsKnown or
// NeighborsKnown false); the notes say why.
func (r *Reader) fetchClients(ctx context.Context, ports []portRef, bridge map[string]string, snap *model.SwitchSnapshot) ([]string, error) {
	var notes []string
	native := map[string]string{} // ifIndex to native port name
	for _, p := range ports {
		native[p.ifIndex] = p.spec.NativeID
	}
	note, err := r.fetchMACs(ctx, native, bridge, snap)
	if err != nil {
		return nil, err
	}
	if note != "" {
		notes = append(notes, note)
	}
	if note, err = r.fetchNeighbors(ctx, ports, bridge, snap); err != nil {
		return nil, err
	}
	if note != "" {
		notes = append(notes, note)
	}
	return notes, nil
}

// fetchMACs reads the Q-BRIDGE-MIB forwarding database. Its rows are indexed
// by FDB id, not VLAN id; the VLAN comes from dot1qVlanFdbId. Without that
// map the VLAN of an address is not known, and the table is left unknown
// rather than reported with an invented VLAN.
func (r *Reader) fetchMACs(ctx context.Context, native, bridge map[string]string, snap *model.SwitchSnapshot) (string, error) {
	fdbPort, err := r.column(ctx, oidDot1qFdbPort)
	if err != nil {
		return "", err
	}
	vlanFdb, err := r.column(ctx, oidDot1qVlanFdbID)
	if err != nil {
		return "", err
	}
	if len(vlanFdb) == 0 {
		if len(fdbPort) == 0 {
			return "MAC table is not available: the agent has no Q-BRIDGE-MIB forwarding database", nil
		}
		return "MAC table is not reported: the agent does not say which VLAN each forwarding database belongs to (dot1qVlanFdbId)", nil
	}
	// FDB id to VLAN id; an FDB shared by several VLANs has no single VLAN
	vlanOf := map[string]int{}
	for k, v := range vlanFdb {
		_, vlan, ok := strings.Cut(k, ".")
		fdb, ok2 := v.Number()
		n, err := strconv.Atoi(vlan)
		if !ok || !ok2 || err != nil {
			continue
		}
		f := strconv.FormatInt(fdb, 10)
		if _, dup := vlanOf[f]; dup {
			vlanOf[f] = -1
		} else {
			vlanOf[f] = n
		}
	}
	status, err := r.column(ctx, oidDot1qFdbStatus)
	if err != nil {
		return "", err
	}
	skipped := 0
	for k, v := range fdbPort {
		parts := strings.Split(k, ".")
		bp, ok := v.Number()
		if len(parts) != 7 || !ok {
			skipped++
			continue
		}
		// dot1qTpFdbStatus: learned(3) and mgmt(5) are addresses on a port;
		// self(4) is the switch itself, other(1) and invalid(2) are not usable.
		st, _ := status[k].Number()
		if st != 3 && st != 5 {
			continue
		}
		port, onPort := native[bridge[strconv.FormatInt(bp, 10)]]
		vlan := vlanOf[parts[0]]
		mac := make(net.HardwareAddr, 6)
		bad := false
		for i, s := range parts[1:] {
			n, err := strconv.Atoi(s)
			bad = bad || err != nil || n > 255
			mac[i] = byte(n)
		}
		if !onPort || vlan <= 0 || bad {
			skipped++ // learned on an aggregate or another non-front-panel port, or VLAN not known
			continue
		}
		snap.MACs = append(snap.MACs, model.MACEntry{Port: port, MAC: mac.String(), VLAN: vlan, Static: st == 5})
	}
	sort.Slice(snap.MACs, func(i, j int) bool {
		a, b := snap.MACs[i], snap.MACs[j]
		if a.Port != b.Port {
			return a.Port < b.Port
		}
		if a.VLAN != b.VLAN {
			return a.VLAN < b.VLAN
		}
		return a.MAC < b.MAC
	})
	snap.MACsKnown = true
	if skipped > 0 {
		return fmt.Sprintf("%d forwarding database entries are not on a front-panel port or have no single VLAN, and are not reported", skipped), nil
	}
	return "", nil
}

// fetchNeighbors reads LLDP-MIB. A remote row names its local port by an
// LldpPortNumber. The local port is matched to a switch port by the name LLDP
// itself reports for it (port id or port description equal to the interface's
// ifName or ifDescr); where the local port table does not list the port, by
// the MIB's own rule that on a bridge an LldpPortNumber is the dot1dBasePort
// of the port (LLDP-MIB, LldpPortNumber). The two must not disagree. A neighbour on
// a local port that cannot be matched is not reported.
func (r *Reader) fetchNeighbors(ctx context.Context, ports []portRef, bridge map[string]string, snap *model.SwitchSnapshot) (string, error) {
	locID, err := r.column(ctx, oidLldpLocPortID)
	if err != nil {
		return "", err
	}
	remChassis, err := r.column(ctx, oidLldpRemChassisID)
	if err != nil {
		return "", err
	}
	if len(locID) == 0 && len(remChassis) == 0 {
		return "LLDP neighbours are not available: the agent has no LLDP-MIB local port or neighbour table", nil
	}
	locSub, err := r.column(ctx, oidLldpLocPortIDSubtype)
	if err != nil {
		return "", err
	}
	locDesc, err := r.column(ctx, oidLldpLocPortDesc)
	if err != nil {
		return "", err
	}
	byIfIndex := map[string]string{}
	byName := map[string]string{}
	for _, p := range ports {
		byIfIndex[p.ifIndex] = p.spec.NativeID
		byName[p.spec.NativeID] = p.spec.NativeID
		if p.descr != "" {
			byName[p.descr] = p.spec.NativeID
		}
	}
	local := map[string]string{} // lldpLocPortNum to native port name
	for num, v := range locID {
		// interfaceName(5) and local(7) port ids are text; other subtypes are not names
		if sub, _ := locSub[num].Number(); sub == 5 || sub == 7 {
			if s, _ := v.Text(); byName[strings.TrimSpace(s)] != "" {
				local[num] = byName[strings.TrimSpace(s)]
				continue
			}
		}
		if n := byName[locDesc.text(num)]; n != "" {
			local[num] = n
		}
	}
	cols := map[string]table{}
	for name, oid := range map[string]snmpv2c.OID{
		"chassisSub": oidLldpRemChassisSub, "chassis": oidLldpRemChassisID, "portSub": oidLldpRemPortSub, "port": oidLldpRemPortID,
		"portDesc": oidLldpRemPortDesc, "sysName": oidLldpRemSysName, "sysDesc": oidLldpRemSysDesc, "mgmt": oidLldpRemManAddrIf,
		"capSup": oidLldpRemCapSupported, "capEn": oidLldpRemCapEnabled,
	} {
		if cols[name], err = r.column(ctx, oid); err != nil {
			return "", err
		}
	}
	// management addresses: the row index is the remote row's index followed by
	// the address subtype (IANA address family: 1 IPv4, 2 IPv6) and the address
	// octets, with or without a leading length octet
	mgmt := map[string][]string{}
	for k := range cols["mgmt"] {
		parts := strings.Split(k, ".")
		if len(parts) < 8 {
			continue
		}
		want := map[string]int{"1": 4, "2": 16}[parts[3]]
		addr := parts[4:]
		if want != 0 && len(addr) == want+1 && addr[0] == strconv.Itoa(want) {
			addr = addr[1:]
		}
		if want == 0 || len(addr) != want {
			continue
		}
		ip := make(net.IP, want)
		ok := true
		for i, a := range addr {
			n, err := strconv.Atoi(a)
			ok = ok && err == nil && n >= 0 && n <= 255
			ip[i] = byte(n)
		}
		if ok {
			row := strings.Join(parts[:3], ".")
			mgmt[row] = append(mgmt[row], ip.String())
		}
	}
	unmatched := 0
	for row, v := range cols["chassis"] {
		parts := strings.Split(row, ".")
		if len(parts) != 3 {
			continue
		}
		named, isNamed := local[parts[1]]
		bridged, isBridged := byIfIndex[bridge[parts[1]]]
		port := named
		switch {
		case isNamed && isBridged && named != bridged, !isNamed && !isBridged:
			unmatched++ // the two ways of finding the port disagree, or neither finds it
			continue
		case !isNamed:
			port = bridged
		}
		csub, _ := cols["chassisSub"][row].Number()
		psub, _ := cols["portSub"][row].Number()
		n := model.Neighbor{
			Port:             port,
			ChassisID:        lldpID(v.Bytes, csub == 4, csub == 5), // chassis id subtypes macAddress(4), networkAddress(5)
			PortID:           lldpID(cols["port"][row].Bytes, psub == 3, psub == 4),
			Name:             cols["sysName"].text(row),
			Description:      cols["sysDesc"].text(row),
			PortDescription:  cols["portDesc"].text(row),
			MgmtIPs:          mgmt[row],
			ChassisIDSubtype: chassisSubtypes[csub],
			PortIDSubtype:    portSubtypes[psub],
			CapsSupported:    lldpCaps(cols["capSup"][row]),
			CapsEnabled:      lldpCaps(cols["capEn"][row]),
		}
		sort.Strings(n.MgmtIPs)
		snap.Neighbors = append(snap.Neighbors, n)
	}
	sort.Slice(snap.Neighbors, func(i, j int) bool {
		a, b := snap.Neighbors[i], snap.Neighbors[j]
		if a.Port != b.Port {
			return a.Port < b.Port
		}
		return a.ChassisID < b.ChassisID
	})
	snap.NeighborsKnown = true
	if unmatched > 0 {
		return fmt.Sprintf("%d LLDP neighbours are on a local port that cannot be matched to one of this switch's interfaces, and are not reported", unmatched), nil
	}
	return "", nil
}

// lldpID renders a chassis or port id: a MAC address in colon form, a network
// address (one octet of IANA address family, then the address: 1 and four
// octets for IPv4, 2 and sixteen for IPv6) as the address, printable text as
// it is, anything else as hex.
func lldpID(b []byte, isMAC, isNetAddr bool) string {
	if isMAC && len(b) == 6 {
		return net.HardwareAddr(b).String()
	}
	if isNetAddr && ((len(b) == 5 && b[0] == 1) || (len(b) == 17 && b[0] == 2)) {
		return net.IP(b[1:]).String()
	}
	for _, c := range string(b) {
		if !unicode.IsPrint(c) || c == unicode.ReplacementChar {
			return hex.EncodeToString(b)
		}
	}
	return string(b)
}

// LLDP-MIB LldpChassisIdSubtype and LldpPortIdSubtype.
var (
	chassisSubtypes = map[int64]string{1: "chassisComponent", 2: "interfaceAlias", 3: "portComponent", 4: "macAddress", 5: "networkAddress", 6: "interfaceName", 7: "local"}
	portSubtypes    = map[int64]string{1: "interfaceAlias", 2: "portComponent", 3: "macAddress", 4: "networkAddress", 5: "interfaceName", 6: "agentCircuitId", 7: "local"}
	capNames        = []string{"other", "repeater", "bridge", "wlanAccessPoint", "router", "telephone", "docsisCableDevice", "stationOnly"}
)

// lldpCaps reads an LldpSystemCapabilitiesMap. The MIB defines it as BITS:
// bit 0 ("other") is the most significant bit of the first octet, and only
// bits 0 to 7 exist, so a second octet is zero. A real agent (an 1820-8G,
// docs/11) was seen to answer two octets with the first zero and the bits in
// the second: the 16-bit value of the LLDP frame itself, where "other" is the
// least significant bit. Both forms are read; a value with bits in both octets
// fits neither and gives nothing.
func lldpCaps(v snmpv2c.Value) []string {
	if v.Type != snmpv2c.TagOctetString || len(v.Bytes) == 0 || len(v.Bytes) > 2 {
		return nil
	}
	first, second := v.Bytes[0], byte(0)
	if len(v.Bytes) == 2 {
		second = v.Bytes[1]
	}
	var out []string
	switch {
	case first != 0 && second == 0:
		for i, n := range capNames {
			if first&(0x80>>i) != 0 {
				out = append(out, n)
			}
		}
	case first == 0 && second != 0:
		for i, n := range capNames {
			if second&(1<<i) != 0 {
				out = append(out, n)
			}
		}
	}
	return out
}
