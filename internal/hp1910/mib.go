// Package hp1910 reads an HP 1910-24 switch (HPE OfficeConnect 1910, Comware
// based, smart-managed) over SNMPv2c and returns the vendor-neutral snapshot.
//
// The 1910 has no REST API. Its documented management interfaces are a web
// GUI, a limited CLI and SNMP v1/v2c/v3; SNMP is the only one that is a
// machine interface, so the reader uses it, through a client that can only
// read (internal/snmpv2c).
//
// Only standard MIB objects are read, each named below with its RFC. The
// QuickSpecs list MIB-II, the Interfaces, Bridge, 802.1Q Bridge, Ethernet-like,
// MAU and Entity MIBs; they do not list LLDP-MIB or POWER-ETHERNET-MIB, so
// neighbours and PoE are read only if the agent answers and are otherwise left
// unavailable. Nothing here has been run against a real 1910: the tests use a
// fake agent built from the RFCs.
package hp1910

import "github.com/alexpitcher/controller-sidecar/internal/snmpv2c"

var (
	// SNMPv2-MIB (RFC 3418) system group.
	oidSysDescr  = snmpv2c.MustOID("1.3.6.1.2.1.1.1.0")
	oidSysUpTime = snmpv2c.MustOID("1.3.6.1.2.1.1.3.0")
	oidSysName   = snmpv2c.MustOID("1.3.6.1.2.1.1.5.0")

	// IF-MIB (RFC 2863) ifTable, indexed by ifIndex.
	oidIfDescr       = snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.2")
	oidIfType        = snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.3")
	oidIfSpeed       = snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.5")
	oidIfAdminStatus = snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.7")
	oidIfOperStatus  = snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.8")
	oidIfInOctets    = snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.10")
	oidIfInUcast     = snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.11")
	oidIfInDiscards  = snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.13")
	oidIfInErrors    = snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.14")
	oidIfOutOctets   = snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.16")
	oidIfOutUcast    = snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.17")
	oidIfOutDiscards = snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.19")
	oidIfOutErrors   = snmpv2c.MustOID("1.3.6.1.2.1.2.2.1.20")

	// IF-MIB ifXTable, indexed by ifIndex.
	oidIfName        = snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.1")
	oidIfInMcast     = snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.2")
	oidIfInBcast     = snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.3")
	oidIfOutMcast    = snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.4")
	oidIfOutBcast    = snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.5")
	oidIfHCInOctets  = snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.6")
	oidIfHCInUcast   = snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.7")
	oidIfHCInMcast   = snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.8")
	oidIfHCInBcast   = snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.9")
	oidIfHCOutOctets = snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.10")
	oidIfHCOutUcast  = snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.11")
	oidIfHCOutMcast  = snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.12")
	oidIfHCOutBcast  = snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.13")
	oidIfHighSpeed   = snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.15")
	oidIfAlias       = snmpv2c.MustOID("1.3.6.1.2.1.31.1.1.1.18")

	// EtherLike-MIB (RFC 2665) dot3StatsDuplexStatus, indexed by ifIndex:
	// unknown(1), halfDuplex(2), fullDuplex(3).
	oidDot3Duplex = snmpv2c.MustOID("1.3.6.1.2.1.10.7.2.1.19")

	// MAU-MIB (RFC 2668) ifMauAutoNegAdminStatus, indexed by ifIndex and
	// ifMauIndex: enabled(1), disabled(2).
	oidMauAutoNeg = snmpv2c.MustOID("1.3.6.1.2.1.26.5.1.1.1")

	// ENTITY-MIB (RFC 2737) entPhysicalDescr and entPhysicalModelName.
	oidEntDescr     = snmpv2c.MustOID("1.3.6.1.2.1.47.1.1.1.1.2")
	oidEntModelName = snmpv2c.MustOID("1.3.6.1.2.1.47.1.1.1.1.13")

	// BRIDGE-MIB (RFC 1493) dot1dBasePortIfIndex: bridge port number to ifIndex.
	oidBasePortIfIndex = snmpv2c.MustOID("1.3.6.1.2.1.17.1.4.1.2")

	// Q-BRIDGE-MIB (RFC 2674): forwarding database indexed by FDB id and MAC
	// address, the VLAN-to-FDB-id map (indexed by time mark and VLAN id), and
	// the port VLAN id indexed by bridge port.
	oidDot1qFdbPort   = snmpv2c.MustOID("1.3.6.1.2.1.17.7.1.2.2.1.2")
	oidDot1qFdbStatus = snmpv2c.MustOID("1.3.6.1.2.1.17.7.1.2.2.1.3")
	oidDot1qVlanFdbID = snmpv2c.MustOID("1.3.6.1.2.1.17.7.1.4.2.1.3")
	oidDot1qPvid      = snmpv2c.MustOID("1.3.6.1.2.1.17.7.1.4.5.1.1")

	// POWER-ETHERNET-MIB (RFC 3621): per-port rows indexed by group and port,
	// and the per-group power budget in watts.
	oidPethDetection = snmpv2c.MustOID("1.3.6.1.2.1.105.1.1.1.6")
	oidPethAdmin     = snmpv2c.MustOID("1.3.6.1.2.1.105.1.1.1.3")
	oidPethMainPower = snmpv2c.MustOID("1.3.6.1.2.1.105.1.3.1.1.2")

	// LLDP-MIB (IEEE 802.1AB-2005). Local ports are indexed by
	// lldpLocPortNum; remote rows by time mark, local port number and index.
	oidLldpLocPortIDSubtype = snmpv2c.MustOID("1.0.8802.1.1.2.1.3.7.1.2")
	oidLldpLocPortID        = snmpv2c.MustOID("1.0.8802.1.1.2.1.3.7.1.3")
	oidLldpLocPortDesc      = snmpv2c.MustOID("1.0.8802.1.1.2.1.3.7.1.4")
	oidLldpRemChassisSub    = snmpv2c.MustOID("1.0.8802.1.1.2.1.4.1.1.4")
	oidLldpRemChassisID     = snmpv2c.MustOID("1.0.8802.1.1.2.1.4.1.1.5")
	oidLldpRemPortSub       = snmpv2c.MustOID("1.0.8802.1.1.2.1.4.1.1.6")
	oidLldpRemPortID        = snmpv2c.MustOID("1.0.8802.1.1.2.1.4.1.1.7")
	oidLldpRemPortDesc      = snmpv2c.MustOID("1.0.8802.1.1.2.1.4.1.1.8")
	oidLldpRemSysName       = snmpv2c.MustOID("1.0.8802.1.1.2.1.4.1.1.9")
	oidLldpRemSysDesc       = snmpv2c.MustOID("1.0.8802.1.1.2.1.4.1.1.10")
	oidLldpRemCapSupported  = snmpv2c.MustOID("1.0.8802.1.1.2.1.4.1.1.11")
	oidLldpRemCapEnabled    = snmpv2c.MustOID("1.0.8802.1.1.2.1.4.1.1.12")
	oidLldpRemManAddrIf     = snmpv2c.MustOID("1.0.8802.1.1.2.1.4.2.1.3")
)

// ifTypeEthernet is IANAifType ethernetCsmacd(6): a physical Ethernet port.
const ifTypeEthernet = 6

// isEthernetType reports whether an IANAifType is a physical Ethernet port.
// IANA says ethernetCsmacd(6) is the one to use for every Ethernet-like
// interface and calls fastEther(62) and gigabitEthernet(117) obsolete, but the
// owner of a real 1910-24G reported its ports as type 117 and none as type 6,
// so all three are accepted. Type 62 has not been seen on any switch.
func isEthernetType(n int64) bool { return n == ifTypeEthernet || n == 62 || n == 117 }
