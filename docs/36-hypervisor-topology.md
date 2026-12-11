# A hypervisor and its guests in the topology (issue #5)

Status: **built, off by default, refused in `mode: production` without its flag, and running on the maintainer's home network since 2026-12-11:** on a production controller with a real gateway, a Proxmox host on an aggregate of an AOS-CX switch is one device on a numbered port of the switch, under its own name, with its 30-odd guests below it and the host itself not among them; no alarm, no write (docs/11, 2026-12-11). Also run with the service on virtual AOS-CX switches against an isolated controller: an access port, an aggregate, ageing, more clients than ports. **Not seen: the controller's web page; a failover of the aggregate; the way back.** A hypervisor cabled to the UniFi gateway itself has a first variant too (section 8): run once against an isolated controller with a synthetic gateway (docs/11, 2026-12-11), **never against a real gateway, and not to be set up on the maintainer's second site by anyone except on his word.** The maintainer's decisions are D-130. The first sections are the research as it was written; "How to use it" below is the short path.

## How to use it

For a hypervisor (Proxmox, ESXi, Hyper-V, a Linux bridge) whose guests the switch learns on one port or one link aggregation group of a switch this service reads.

1. **Find the port.** The switch's own name for the port, or for the aggregate, the hypervisor is on: `controller-sidecar probe-aoscx` prints the names; for an aggregate, `probe-aoscx -config <file> -ack-read-only-access -aggregates` prints its members and how many addresses are learned on it. An aggregate works with an AOS-CX switch only.
2. **It must not be flagged as an uplink.** If `personas.switch.uplink_ports` is unset, the service may flag every cage port as an uplink. List the ports that really face your gateway there, so that the hypervisor's port is not among them. On an Aruba CX in managed mode, read the table in section 6 ("The home network is therefore not served…") first: that setting also changes when writes are admitted after a start.
3. **Add the entry:**

   ```yaml
   personas:
     hypervisors:
       - name: "pve1"                      # the name the device gets in UniFi
         switch_port: "lag2"               # or a port, e.g. "1/1/7"
         host_mac: "<the host's own MAC>"  # optional: the host is then the device, not a client beside its guests
   ```

   In `mode: production` also add `-ack-hypervisor-persona-in-production` to the `run` command (the end of `ExecStart` in the systemd unit, then `systemctl daemon-reload`; or the container's `command:`). A container configured only by `SIDECAR_*` variables needs a config file for this (docs/22).
4. **Restart and read the log.** It must say `hypervisor persona "pve1": attached to switch persona port N with M address(es) below`. If it says `not attached`, the line gives the reason; adopt nothing.
5. **Adopt the new device in UniFi.** It appears as a 48-port UniFi switch with a placeholder address.

**What you will see.** Within about five minutes the hypervisor's clients leave the port they were on (the gateway's or the switch's) and sit below the new device, one per port, with their names and addresses. With `host_mac`, the host's own client record goes after a few minutes and the device is the host. With a controller API key configured (`mode: production`), the device is renamed from its model name to the configured name within a minute; otherwise rename it once by hand. Guests that go quiet disappear after a few minutes and return in the same place.

**The port number on the switch's end** of the line reads 0 unless the switch hears LLDP from the host with `host_mac` as its chassis id. On Proxmox or Debian: `apt install lldpd`, then in `/etc/default/lldpd` set `DAEMON_ARGS="-C <interface>"`, where the interface is a physical one whose MAC is `host_mac`: for a bond its first member, not the bond itself (`lldpd` takes only physical interfaces there, and otherwise sends another card's MAC or the host name). Restart `lldpd`. On an aggregate the controller may show either member's port.

**What it does not do.** It reads nothing from the hypervisor and does not know guests from anything else on that port. Nothing set on the device in UniFi (port profiles, VLANs, restart) has any effect.

**A hypervisor cabled to the UniFi gateway itself** (or to another real UniFi device), not to the switch this service reads: seen with a synthetic gateway only, see "As built" in section 8. In place of `switch_port` the entry names that device and port and lists the hypervisor's MACs:

```yaml
personas:
  hypervisors:
    - name: "pve1"
      upstream_mac: "<the gateway's MAC>"   # used inside the management protocol only
      upstream_port: 4                      # the gateway's port number
      guest_macs: ["<guest 1>", "<guest 2>"]
      host_mac: "<the host's own MAC>"      # optional
```

**To undo.** Remove the entry and the flag, restart, and forget the device in UniFi. With `host_mac`, the controller keeps that MAC on the device until it is forgotten.

## What is seen, what is wanted

Seen: a hypervisor on one switch port, bridging its guests to that port. The switch learns the host's MAC and every guest's MAC on the port, the switch persona reports them in that port's `mac_table`, and the controller draws each as a wired client of the port, side by side.

Wanted (the maintainer): "show the hypervisor and then the vms below it". His hypervisors are Proxmox VE, on two networks: one with an Aruba CX switch persona, one with an HPE 1820-8G persona.

## How each statement here is sourced

Following `docs/SOURCES.md`, every claim below carries one of these:

| Label | Meaning |
|---|---|
| **Observed** | Seen by this project and recorded in `docs/11-evidence-log.md` with command and commit |
| **Reported** | In docs/11, from a test session, but not repeatable from the repository or not independently checked. This is the label of everything from `R-PVE-1`: its probe (`cmd/pveprobe`) was never committed, and its statements about the controller's code are one session's reading of disassembled bytecode |
| **Documented** | In the manufacturer's documentation, read on 2026-12-10 (list at the end) |
| **Community** | From third parties |
| **Inference** | Mine, from the above. Not seen |

## 1. What makes the controller draw clients below a node

**The only known case is an adopted UniFi device.**

- **Observed** (2026-12-07, isolated 11.1.61, and since then on the home controller): a device that reports its own wired interface (`if_table`) and an `lldp_table` row naming an adopted switch's MAC with `port_id` "Port N" gets an uplink to that port, and the topology gains a `WIRED` edge. This is how the access point persona hangs below the switch persona.
- **Observed** (2026-12-09): clients in a switch persona's per-port `mac_table` are attributed to that port. A `mac_table` on a gateway port creates no client.
- **Reported** (`R-PVE-1` items 6, 7, 9, 10): a second switch persona joined that way holds wired clients of its own, one level deeper (`sw_depth` 1). When two switches claim one client MAC, the deeper one keeps it; this held for 12 seconds with the upstream persona also listing the guests.
- **Reported** (`R-PVE-1` item 7): the controller's topology has three vertex types, `DEVICE`, `CLIENT` and `THREAD`. There is no type for an unmanaged or unknown intermediate. It computes one flag, `has_unknown_switch`, true when a device port has more than one wired LLDP neighbour, or more than one device or wired client on one port. What the web page does with the flag was **not observed**.

**Is a non-UniFi intermediate shown in any other way?** Nothing found.

- **Documented:** I found no Ubiquiti document describing how the topology treats a port with several MACs or a third-party switch. That is an absence in what I searched, not a statement by Ubiquiti.
- **Community** (search excerpt only, not read in full): the release notes of `gitkodak/unifi-map`, a third-party tool that draws a map from the controller's data, say that several clients on one switch port "usually means an unmanaged switch or a virtualisation host the controller cannot see", and the tool marks such ports itself. That a third party adds this agrees with the controller not doing it.
- **Inference:** an intermediate appears only if it is a `DEVICE` vertex, and the only way this project can make a `DEVICE` is an adopted persona. A client cannot be given children: nothing in the inform payload is known to attach one client to another, and the three vertex types leave no place for it.

Run H0 of the lab request settles what the controller and its web page show for the plain case.

## 2. Candidate designs

### (a) A persona for the hypervisor's virtual switch

A third persona, a UniFi switch model, adopted like the other two. It reports the guests as wired clients of its ports and names the physical switch persona's port as its uplink.

**What it would show.** Switch persona, port N: one device, named by the operator (for example the host's name). Below it: the guests. Whether the host itself appears as one of the clients below, or is the node, is the identity question further down.

**How the edge is made.** The same inputs as the access point persona, which are **observed** to work:

| Persona | Input | Purpose |
|---|---|---|
| Virtual switch | `if_table`: `eth0` with its MAC | The device's own wired interface |
| Virtual switch | `lldp_table`: `chassis_id` the switch persona's MAC, `port_id` "Port N", `local_port_idx` its uplink port | Its own uplink report. This is what made the edge for the access point |
| Virtual switch | `port_table`: every port states `is_uplink`; guest ports carry a one-row `mac_table` | The guests. Without `is_uplink` on every port the controller picks the model's default uplink (**observed**, 2026-12-09 run 1) |
| Switch persona | Port N `mac_table` holds the virtual switch persona's MAC in place of what is behind the port | As `telemetry.join_ap_to_switch` does for the access point: it removed the duplicate client (**observed**) |
| Switch persona | `lldp_table` row for port N naming the virtual switch | Fills the switch's `downlink_table` (**observed** for the access point). Whether the edge needs it is not known: variant `vswitch-no-upstream-lldp` |

The two `lldp_table` rows are not observations of LLDP: no frame was heard. They are the persona's statement of where it is attached, inside the inform protocol, derived from the switch's MAC table. Nothing is sent on the wire, so the rule against synthetic LLDP frames is untouched; but it is the first time the switch persona would report a neighbour its switch did not hear, and that is a decision for the maintainer (open question 2). If Proxmox runs an LLDP daemon the switch does hear the host, and the row is then real.

**Identity.** A virtual, locally administered MAC from `internal/identity`, like the other personas, presented only inside the inform protocol. Three choices for the host's own MAC, all three in the lab request:

| | Host's MAC is | Shows | Cost |
|---|---|---|---|
| `client` | a client of the virtual switch, beside the guests | Node (named after the host) with the host's management interface and the guests below | None new. The persona must report a placeholder address, never the host's: one address on two records is what raised `CLIENT_IP_CONFLICT` (**observed**, issue #3) |
| `interface` | a second `if_table` row of the persona (way B of docs/34) | The node is the hypervisor; only guests below. Closest to what was asked | The controller drops the host's client record and keeps the MAC on the persona until it is forgotten (**observed** for switch and access point: sticky). D-126 allows a persona to present "its real device's MAC"; whether a hypervisor host is this persona's real device is the maintainer's call |
| `identity` | the persona's identity (way A) | The same | The same question, and it is refused in `mode: production` today |

**Which UniFi model.** Switch models whose profile (`internal/emu/model_profiles.json`) lists no PoE port:

| Code | Name | Ports | Guests it holds one per port |
|---|---|---|---|
| `USMINI` | Switch Mini | 5 | 4 |
| `USL24B` | Switch 24 | 26 | 25 |
| `USL48B` | Switch 48 | 52 | 51 |
| `USWF064` | (56 ports) | 56 | 55 |

- **Reported** (`R-PVE-1` item 8): `USL48B` adopted on isolated 11.1.61 and held the guests, and has no out-of-band port; it is not in the project's measured adoption list (`internal/unifi/adoption.json`).
- **Reported**: more guests than ports is not a hard limit. Two clients on one port are both drawn, and `has_unknown_switch` becomes true.
- **Inference:** a PoE model would invite power warnings (the controller already logs `PORT_NOT_POE_CAPABLE` checks for personas), so a non-PoE model is right. A model cannot be changed without forgetting and re-adopting, so it should be chosen once, from configuration, with `USL48B` as the default; a host with more than 51 members shares ports.

**What it needs.**

- A third persona kind. Today the service runs one switch and one access point and refuses a second device of a kind.
- A rule for which MACs go below it (section 3).
- A join in the core, vendor-neutral, on `internal/model` types: the MACs the switch learned on the hypervisor's port move from that port's `mac_table` to the virtual switch persona. A MAC is shown only if the switch learned it on that port: nothing is invented.
- No write path. The persona has no real device: every controller command to it is acknowledged without effect.

**Risks.**

1. The persona is a device in the controller with ports, settings and a firmware version. Port profiles, VLANs or a restart set on it in UniFi do nothing. An operator may not expect that.
2. It is an invention in a way the other personas are not: they stand for a real box, this stands for a Linux bridge. Its ports are not the bridge's ports and its link speeds mean nothing.
3. Moving clients between devices in the controller changes each client's recorded switch and port. Removing the persona later needs it forgotten.
4. The join depends on the switch's MAC table. Where the service places no MACs on the hypervisor's port, there is nothing to move: see "The home network" below.
5. A real UniFi gateway upstream also sees every guest MAC. That the deeper switch keeps the client against the gateway's claim is **reported** from bytecode and 12 seconds of a synthetic run, never seen with a real gateway.
6. On the 1820-8G the persona is an 8-port model; nothing about that changes.

### (b) Lighter alternatives

| | What | Verdict |
|---|---|---|
| b1 | Do nothing in the inform; let the controller handle a port with many MACs | That is today's behaviour and the issue. Run H0 records exactly what it shows |
| b2 | Name the clients through the controller's API ("pve1 / vm-101") | No tree. A write to the controller; the only one the service makes today is a persona's own name |
| b3 | The same persona, but without a hypervisor API: the operator names the port, and every MAC the switch learned on it goes below the persona | This is design (a) with the simplest answer to section 3. It is the recommended first version |
| b4 | A device type other than a switch for the node | Not found. Wired clients below a node are **observed** only for switches |

There is no option that shows a node without a persona.

### The home network

**Reported** by the home tester's read-only look, relayed by the coordinating session on 2026-12-10 (counts and kinds only), and agreeing with `R-PVE-1` of 2026-12-08:

- The hypervisor host's MAC and all its guests' MACs are attributed to the gateway, on the gateway's port that faces the switch's uplink. None is attributed to the switch persona. The issue's "one port of the switch persona" describes the other site.
- The host is on a two-member link aggregation group on the switch's cage ports, one member active and one standby (an active-backup bond on the host). The switch reports every MAC learned there with the aggregate as its port. Two things kept them off the switch persona: the AOS-CX reader dropped a MAC whose port is not in the port layout, and the cage ports are flagged as uplinks, where no MAC table is placed.
- Size: 35 wired MACs in the controller for that host (the host's own, with a physical card's prefix, and 34 guests: 28 with the Proxmox prefix, 6 locally administered); 32 in the switch's table at that moment. Guests leave the switch's table before the controller forgets them.
- The host sends no LLDP: no neighbour on either member or on the aggregate.

What follows for the design, all built in the first version (section 6): an entry can name an aggregate; the reader reports what was learned on an aggregate without attributing it to a port; the edge names one member port; a MAC that leaves the switch's table and returns keeps its place. 34 guests and the host fit a 52-port model one per port.

## 3. Learning which MACs are the hypervisor and its guests

The switch reports only "these MACs are on this port".

| Source | Gives | Reliability |
|---|---|---|
| **LLDP from the hypervisor** | The host's name and MAC and the port, through the LLDP neighbours the service already reads | Proxmox VE does not run an LLDP daemon by default; `lldpd` is an optional package (**community**, from memory, not checked for this document). It says nothing about the guests |
| **MAC vendor prefixes** | A hint that a MAC is a virtual NIC | Weak. See below |
| **The hypervisor's API** | The guests, their names, their NIC MACs, the bridge and VLAN of each | Exact for the guests, as far as documented. A new kind of source, with a credential |
| **Operator configuration** | The port, and a name for the node | Exact, by definition. Works for any hypervisor |

**Vendor prefixes.** Registered prefixes (IEEE registry as mirrored in Wireshark's `manuf` file; the IEEE's own download refused an automated fetch):

| Prefix | Registrant | Used by |
|---|---|---|
| `BC:24:11` | Proxmox Server Solutions GmbH | Proxmox VE guests by default from 8.1 (**documented**) |
| `00:50:56`, `00:0C:29`, `00:05:69`, `00:1C:14` | VMware, Inc. | VMware guests |
| `00:15:5D` | Microsoft Corporation | Hyper-V guests |
| `00:16:3E` | Xensource, Inc. | Xen guests |
| `08:00:27` | PCS Systemtechnik GmbH | VirtualBox guests |

`52:54:00`, the usual prefix of QEMU/KVM and libvirt guests, is not a registered prefix (it has the locally-administered bit); that it is their convention is from memory.

Why it is only a hint, for Proxmox in particular:

- **Documented:** the prefix is the datacenter option `mac_prefix` and can be anything. Before 8.1 Proxmox assigned random MACs, and a guest keeps the MAC it was created with.
- A guest's MAC can be set by hand, and often is when a machine is migrated from hardware or another hypervisor.
- The host's own MAC is its network card's, so a prefix never identifies the host.
- Containers inside a guest, and nested hypervisors, add MACs with other prefixes behind the same port.

Use: a diagnostic ("port 7 holds 12 MACs, 9 with virtual-NIC prefixes: probably a hypervisor"). Not a rule for what the controller is told.

### Recommendation for a first version: operator configuration (b3)

The operator names the switch port and gives the node a name. Every MAC the switch learned on that port is reported below the virtual switch persona; the port itself holds the persona.

Why:

- It needs no credential and no new connector, and it is the same for Proxmox, ESXi, Hyper-V and a plain Linux bridge. The issue is not specific to Proxmox.
- Every MAC shown was read from the switch. Nothing is inferred.
- It is the whole of the topology change. If the controller does not draw it well, nothing else was built.
- It does not need to know which MAC is the host: with the host as a client it is simply one of the entries; the operator may name the host's MAC in the configuration to try the `interface` choice.

What it cannot do: tell a guest from anything else behind the port, name the guests, or find the port by itself.

This is what was built: section 6.

### Second version: a read-only Proxmox VE source

Adds: guest names, only real guests below the node, the port found from where the guests' MACs were learned, one node per bridge.

It would be a new connector kind beside `SwitchReader` and `APReader`: a `HypervisorReader` returning an `internal/model` snapshot (host name; bridges with their member interfaces; guests with name, state and, per NIC, MAC, bridge and VLAN tag). The same reader rules apply: GET only, `Optional` for what cannot be read, an error and no snapshot on failure.

**Endpoints** (**documented**: the API schema published with the Proxmox VE documentation, read 2026-12-10; none was called). All are GET under `https://<host>:8006/api2/json`:

| Endpoint | Gives | Permission in the schema |
|---|---|---|
| `/version` | Reachability and version | Any authenticated user |
| `/nodes` | The nodes of the cluster | Any authenticated user |
| `/nodes/{node}/network` | Interfaces with `type`, `bridge_ports`, `bridge_vlan_aware`, bond `slaves` | Any authenticated user. One interface (`/network/{iface}`) needs `Sys.Audit` on `/nodes/{node}` |
| `/cluster/resources?type=vm` | Every guest: `vmid`, `node`, `type` (qemu or lxc), `name`, `status`, `template` | Any authenticated user; the reply holds only what the caller may audit |
| `/nodes/{node}/qemu/{vmid}/config` | `net[n]`: `<model>=<MAC>,bridge=<bridge>[,tag=<vlan>][,link_down=1]` | `VM.Audit` on `/vms/{vmid}` |
| `/nodes/{node}/lxc/{vmid}/config` | `net[n]`: `name=<if>,bridge=<bridge>,hwaddr=<MAC>[,tag=<vlan>]` | `VM.Audit` on `/vms/{vmid}` |

Not needed: the guest agent's interface list (`.../agent/network-get-interfaces`, which needs a guest-agent privilege) and anything under `/access` or `/storage`.

Not in the schema: a hardware address in the `/nodes/{node}/network` reply. So the API gives the guests' MACs but, as far as documented, not the host's. The host is then the MAC on the port that is no guest's, or the one the operator names. **Not observed against a real host.**

**Least privilege** (**documented**: privileges, roles and tokens in the user management chapter):

- One privilege: `VM.Audit` ("view VM config"), on `/vms`. The built-in `PVEAuditor` role is read-only but wider than needed.
- A dedicated user in the `pve` realm with no password login in use, and an API token with privilege separation, which is the default for a new token. A separated token's permissions are the intersection of the user's and the token's, so both get the role:

```sh
pveum role add SidecarRead -privs "VM.Audit"
pveum user add sidecar@pve
pveum user token add sidecar@pve topology -privsep 1
pveum acl modify /vms -user sidecar@pve -role SidecarRead
pveum acl modify /vms -token 'sidecar@pve!topology' -role SidecarRead
```

- The token is sent as the header `Authorization: PVEAPIToken=sidecar@pve!topology=<secret>`. The secret is shown once; it belongs in a `file:` credential reference like the others.
- The host's certificate is self-signed by default: pinned by fingerprint through `internal/tlspin`. The transport is held to GET by `internal/safety`.
- A `VM.Audit` reply is the guest's whole configuration, not only its NICs. The reader keeps the `net` lines and discards the rest, and never logs a reply.

These commands are from the documentation and have **not been run**.

**Other hypervisors** (from memory, not checked for this document; each would be its own connector):

- vCenter and ESXi: the vSphere API lists each virtual machine's network adapters with MAC and port group; the built-in Read-only role suffices.
- libvirt: a read-only connection lists each domain's interfaces with MAC and bridge. It is a socket or SSH, not HTTP, which the GET allowlist does not cover.

## 4. Recommendation

1. **It is possible only as a persona.** The controller draws clients below a device and below nothing else.
2. **Run the lab request first.** It repeats the unrepeatable `R-PVE-1` run from the repository and settles the points the design rests on. It needs nothing from the maintainer.
3. **First version: design (a) with operator configuration (b3)**, the host as a client, off by default. No credential.
4. **Second version: the Proxmox VE reader**, if the first is worth keeping.

Decisions received (the maintainer, through the coordinating session, 2026-12-10; D-130):

- Lab-test the design, then build the first version. No Proxmox source for now.
- The persona is named after the hypervisor and stands for it, with a virtual identity. Whether the host's own MAC is declared on it as a second interface, or stays one client below it, is for lab runs H2 and H3 to decide. The first version leaves it a client.
- The switch persona reports an `lldp_table` row for a neighbour its switch did not hear only if the lab shows the edge needs it, and then as an opt-in documented as synthetic, inside the inform only; never a frame on the wire. The first version sends no such row.

## 5. Open questions

1. Answered for the home network on 2026-12-10 (above). Still open there: why the cage ports the hypervisor is on are flagged as uplinks, and whether the edge appears to a port flagged so (`vswitch-lag-uplinks`).
2. Whether the edge needs the switch persona's `lldp_table` row (H1, `vswitch-no-upstream-lldp`).
3. What the web page shows: for the plain case, for the persona, and with `has_unknown_switch` true. Never observed in a browser.
4. Whether the deeper switch keeps its clients against a real UniFi gateway's claim, and for longer than 12 seconds. The synthetic gateway cannot answer the first part: its `mac_table` creates no client (**observed**).
5. What happens to a MAC on the hypervisor's port that the persona does not report (H1, `vswitch-stray-upstream`).
6. Whether the controller keeps a `hostname` sent in a `mac_table` row when it has its own name for the client. It kept one once, with no gateway (**observed**, 2026-12-09). This decides whether the second version can name guests at all.
7. What the persona does when the hypervisor is off or its port is down. Built: it keeps informing, with no uplink and no client. What the controller then shows is not observed; the alternative is to stop informing so the controller shows it offline.
10. Which member of an aggregate carries the traffic is not visible to the switch for a static aggregate. Built: the edge names the lowest-numbered member that is up and stays there while it is up. What the controller shows when the edge later moves is `vswitch-lag-other-member`.
11. Whether a client that leaves the switch's table for a few minutes and returns is shown by the controller as offline, or as having moved, in between.
8. What the service reports when a hypervisor source fails: the last good list, marked stale, is the existing pattern (`internal/poller`); falling back to the flat list would move every client twice.
9. Guests on VLANs: the switch's MAC table gives a VLAN per entry and the row carries it; nothing more is assumed. One persona per bridge or one per host is undecided.

## 6. The first version, as built

Off by default. Nothing changes for an install whose configuration has no `personas.hypervisors`.

```yaml
personas:
  hypervisors:                  # at most 8
    - name: "pve1"              # shown as the device's name; the persona's virtual MAC is derived from it
      switch_port: "1/1/7"      # the switch's own name for the port, or for the link aggregation group ("lag1")
      unifi_model: "USL48B"     # optional; a UniFi switch model without PoE
      host_mac: ""              # optional; the host's own MAC: the host is then the device, not a client below it
      synthetic_lldp_row: false # optional, experimental, isolated controllers only; see "The port number on the switch's end"
```

Each entry adds a third kind of persona beside the switch and the access point. It stands for the hypervisor and has no device of its own.

**What it reports** (`internal/bridge/hypervisor.go`):

- Each MAC the switch has learned on the named port or aggregate, on one port of the persona, with the VLAN the switch gives. A MAC learned in several VLANs (a host on a trunk) is one client, with the lowest. Nothing is read from the hypervisor and no MAC is inferred, so the host's own MAC is one of the clients below the node.
- Its uplink: an `if_table` row with its own MAC and an `lldp_table` row naming the switch persona's MAC and "Port N", from its last port of the first port's medium (port 48 of `USL48B`). These are sent only while the switch has learned at least one MAC there on a port that is up.
- Every port states `is_uplink`. Ports with a client are up with the speed and duplex observed on the switch's port, which is the link they share; a virtual interface has none of its own.
- **On an aggregate the speed is the aggregate's, not one member's** (the maintainer's report on issue #5, 2026-12-11: a host on two 25G links was shown with 25G, the rate of the one member the edge names). The speed is the sum over the member links the switch reports as forwarding; the persona's `eth0` also carries `max_speed`, the sum over every member link that has link. So two forwarding 25G links are 50G of 50G, and an active-backup pair is 25G of 50G: the standby link's capacity is not presented as available. If the switch does not say which members forward, or a member's speed was not read, the named member's rate is all that is reported. The log line says which case holds. The switch persona's own ports always keep their own negotiated rates.
- **What the controller does with it** (home, 11.1.61, docs/11, 2026-12-11): it shows the speed everywhere (the device's uplink, its ports, each guest's rate, the topology line) and **has no place for the installed capacity**: the uplink's maximum speed is taken from the persona model's port (1G) and the reported `max_speed` is stored nowhere. So an active-backup pair of 25G links is shown as 25G, which is what it carries, and that 50G is installed can be read only in the service's log (`1 of 2 member link(s) with link are forwarding: 25000 of 50000 Mbit/s`). On that network the host's bond is active-backup and the switch therefore blocks the second member; a real 50G needs LACP on the host's bond, which is the operator's change. Both members forwarding has not been seen on a real switch.
- No health, no uptime, and a documentation address (203.0.113.0/24) as its own: it never reports a real address.
- When the switch's data is stale or its tables were not read: nothing but the port numbers. Unknown is not reported as down.

**The host as the node (`host_mac`).** Without it the host's own MAC is one of the clients below the persona, beside its guests. With it:

- that MAC is never reported as a client;
- once the switch has listed it on the named port or aggregate, the persona declares it as its second interface (`eth1` in `if_table`, with no address), the way the switch and access point personas declare their real device's MAC (docs/34, way B). The controller then drops its client record for the host: seen in the lab with synthetic devices after 2 min 25 s (docs/11, 2026-12-11), and for the switch and access point personas on the home controller;
- it is declared only after the switch has listed it there, so a mistyped address is never attached to the persona, and it stays declared while the persona is attached even when the switch forgets a quiet host;
- the persona's identity stays virtual and its address a placeholder. The MAC is presented inside the inform protocol only: no frame, ARP or LLDP is sent with it (D-126; the maintainer asked for the hypervisor as the node, 2026-12-11).

The controller keeps a declared interface until the persona is forgotten. Removing `host_mac` later does not bring the host's client record back by itself.

**The port number on the switch's end.** The controller draws the edge from the hypervisor persona's own report, but it numbers the switch's end only from the switch persona's LLDP table: a row there must name a MAC of the hypervisor persona. Without one the edge reads "port 0" (seen with the service on a virtual switch, docs/11, 2026-12-11). Two ways to a number:

- **The host really sends LLDP, with `host_mac` as its chassis id, and `host_mac` is set.** The switch then hears the host, the switch persona reports that neighbour as it reports any other, and the controller matches it to the persona through the declared MAC. Nothing is invented. Seen with synthetic devices for a gateway upstream; not yet with the service.
  **The chassis id matters.** On the home network a stock `lldpd` on the Proxmox host was heard by the switch on both member ports, and the edge still read port 0 (docs/11, 2026-12-11): on a host with several network cards `lldpd` sends the MAC of its lowest-numbered physical card as chassis id, there an unused onboard card, not the MAC of the bond the host is attached by, which is what the switch learns and what `host_mac` holds. The controller matches the neighbour to the persona by that MAC only. Telling `lldpd` to take its chassis id from a physical interface that has that MAC (`DAEMON_ARGS="-C <interface>"` in `/etc/default/lldpd` on Debian and Proxmox) makes the two the same. For a bond that is its first member: with the bond itself named, `lldpd` fell back to a host-name chassis id. With that set, the edge on the home network read (27, 48) within two minutes (docs/11, 2026-12-11); the controller took the standby member's port, since both members hear the host. The service's log says so when it sees a neighbour there whose chassis id is not `host_mac`.

  *Open proposal, not built, the maintainer's to decide (D-126):* the persona could also declare the chassis MAC the switch hears on the hypervisor's port as one of its interfaces, so that a stock `lldpd` works without tuning the host. For: nothing to configure on the hypervisor, and the MAC is one the switch really heard there. Against: it puts a real MAC on the persona that the operator did not name, taken from whatever sends LLDP on that port, which need not be the hypervisor (a switch or a phone between them would be declared too), and the controller keeps a declared MAC until the persona is forgotten.

- **`synthetic_lldp_row: true`** on the entry, off by default. **Experimental, for isolated controllers only, and refused in `mode: production`:** whether it may be used on a production controller is the maintainer's decision, which is pending. The switch persona then reports the hypervisor persona as a neighbour on the port it is attached to, although the switch heard nothing. The row exists only inside the inform protocol to the controller; no LLDP frame is ever sent. It is sent only while the persona is attached. This is the one place where a persona reports a neighbour that was not heard, which is why it is an explicit choice (D-130).

**The name.** The persona sends its configured name as its hostname; the controller shows the model's default name until the device is renamed. In `mode: production` with a controller API key, the service's existing rename (docs/21) now also sets the configured name on a hypervisor persona that still has a default name. It knows the controller's default name for `USL48B` ("USW-48-G2") and `USMINI` ("USW Flex Mini"), seen on 11.1.61; 0.3.0-alpha.2 did not, took the default for a name somebody had set, and left it. A later version looks at such a device once more at its next start, and renamed it on the home network (docs/11, 2026-12-11). For another model, or without an API key, rename it once by hand in UniFi.

**What changes on the switch persona** (`internal/bridge/switch.go`): the named port's `mac_table` holds the hypervisor persona's MAC in place of the MACs that moved, as it does for the access point persona. No `lldp_table` row is added unless `synthetic_lldp_row` is set: by default the switch persona still reports only neighbours its switch heard.

**A port and an aggregate.**

| | A port of the switch persona | A link aggregation group |
|---|---|---|
| Where the MACs come from | The switch's MAC table, entries on that port | `Aggregates` of the neutral model: entries learned on the aggregate, which are in no port's table |
| Checked at start | The port exists and is not an uplink of the switch persona | Nothing: a name that is no port is taken as an aggregate, and the log says while running whether the switch reports one of that name |
| The edge names | That port | One member that is up and not flagged as an uplink. Where the switch says which members are forwarding (AOS-CX: a member's `bond_status.state` is "up", "blocked" for a standby one; read from the interface list already fetched), one of those; otherwise any with link. Among the candidates the one already named is kept, else the lowest-numbered. In the lab the controller did not move an edge it already had when another member was named |
| The switch persona's row | Holds the hypervisor persona only | The named member holds the hypervisor persona, beside anything learned on the member itself (which the controller then also draws below the persona: lab, 2026-12-11). A member flagged as an uplink is never named: with every member flagged, the persona shows nothing and the log says why |

Never name the port or aggregate that faces the gateway: everything learned behind it would be shown below the persona. A port flagged as an uplink is refused at start, and a member flagged as an uplink is never named: in the lab an edge to an uplink-flagged port took the switch persona's own uplink away from the gateway, once with damage that only a fresh adoption cleared.

**The home network is therefore not served as it is configured today:** its hypervisor is on an aggregate whose members are flagged as uplinks. Its `personas.switch.uplink_ports` is unset, so the automatic pairing flags all four cage ports; one is the real uplink, one is shut, two are the aggregate's members (the home tester's read of the config, 2026-12-11). Listing only the real uplink in `uplink_ports` unflags the other three. What that one setting changes, read from the code at `13a2173` and **not observed**:

| Area | Today (unset) | With only the real uplink listed | Where |
|---|---|---|---|
| `is_uplink` in the inform | All four cage ports | The listed port only | `cmd/controller-sidecar/lab.go:331`, `internal/render/switch.go:69` |
| MAC table on the three unflagged ports | None sent | Sent: what the switch learned on the port itself, which for an aggregate's members is nothing. MACs learned on the aggregate stay in `Aggregates` and land on no member | `internal/render/switch.go:293`, `internal/aoscx/clients.go` |
| The hypervisor persona's edge | Refused: every member is flagged | Made, to the lowest member that is up | `internal/bridge/hypervisor.go` |
| Writes to those ports from UniFi | Dropped by the worker as "an uplink" | No longer dropped by the worker; **still refused** by three checks that do not look at the flag: the never-write list of the four cage ports, the writable range (ports 1 to 24), and the transport's own allowlist | Worker: `lab_intent.go:152`. Refusals: `internal/connector/homescope.go:25` and `:27`, `internal/writeguard/writeguard.go:73`, `internal/aoscx/write.go:96`, `:169` |
| Members of an aggregate, whatever their number | In the never-write set | The same: added from the switch's own configuration at every pass | `cmd/controller-sidecar/aoscx_builtin.go:175`, `:186` |
| **When writes are admitted (production)** | Held from each start until the switch's MAC table shows which port faces this host or its gateway | **Admitted from the start**: a configured uplink counts as "the way out is known", at start and at every later pass | `aoscx_builtin.go:132` to `:134`, `:202`; the gate is `internal/aoscx/write.go:115` and `lab.go:543` |
| Adoption binding, address gate, identity | | Not involved: none reads the flag or the setting | |

So it is not only the edge and the placement: **the hold on writes at start goes away.** On this switch the ports that hold protects are the cage ports, which stay refused by number, so no port becomes writable that was not. But it is a change on the write path, and the maintainer's to decide. A refused write to one of those ports would also now be logged as refused by the guard, not skipped by the worker.

**Guests that come and go** (the switch forgets a quiet guest, the controller keeps it longer):

- Presence is never invented. A MAC the switch no longer lists is not reported; the controller's own ageing decides how long it stays visible.
- A MAC keeps its port of the persona for 24 hours after the switch last listed it. When it returns it is on the same port, so it does not look like a client that moved, and no other MAC is given that port meanwhile unless every port is held. Then the port of the MAC absent longest is reused.
- With more MACs than ports, the rest share the persona's last port. None is dropped.
- The assignment is kept in memory. After a restart it starts again in MAC order, so clients may change ports of the persona once.

**The neutral model** (`internal/model`, additive): `SwitchSnapshot.Aggregates` (name, member ports, MACs learned on the aggregate) and `AggregateMACsKnown`. A MAC learned on an aggregate is never in `MACs` and never attributed to a physical port; everything that consumed `MACs` is unchanged.

| Reader | MACs learned on an aggregate, before | Now | What it would need |
|---|---|---|---|
| `aoscx` | Dropped: the port is not in the layout | Reported in `Aggregates`, with the members read from the interface list the reader already fetches. No new request | Done. Offline tests only; the shapes are those of the existing reads |
| `aos-s` | Counted and left out, with a note ("trunk groups") | Unchanged | Put the rows it leaves out into `Aggregates`; the members are the ports whose `trunk_group` names it, which it already reads |
| `hp1910` | Skipped: the forwarding entry's bridge port is not a front-panel port | Unchanged | Map the bridge port to the aggregate's interface and read which ports belong to it; which object gives the membership on a 1910 or 1820 is not known |
| Mist (switch) | The reader reports no MAC table at all | Unchanged | A MAC table first |

So an aggregate works with an AOS-CX switch only. On the others the persona logs that the switch reports no aggregate of that name and shows nothing.

**The controller's side.** The persona is adopted like the others and keeps its adoption state per MAC. Whatever the controller sends it, port settings included, is acknowledged and dropped before any worker sees it (`muxSink` in `cmd/controller-sidecar`): the switch worker does not look at which device a setting was sent to, so without this a port setting made on the hypervisor persona would have been written to the real switch. Covered by a test. There is no write path for this persona and none can be configured.

The workers no longer rely on that router. Each is told the MAC of its own persona and itself ignores a message addressed to any other device, to an unknown MAC or to none; a worker that was not told its MAC accepts nothing. Tested for both workers, with the same setting addressed to the right persona as the control (`TestSwitchWorkerActsOnlyOnTheSwitchPersona`, `TestAPWorkerActsOnlyOnTheAPPersona`).

| Worker | Accepted before | Accepted now |
|---|---|---|
| Switch (`intentWorker`): `setstate`, `system_cfg`, `power-cycle` | Whatever the router passed on, without looking at the device: every `setstate` of every persona (the access point's included), and every `system_cfg` and command not addressed to the access point persona | Only messages addressed to the switch persona's MAC |
| Access point (`apWorker`): `system_cfg`, `setparam`, the client and locate commands | What the router passed on; the router compared the MAC, the worker did not | Only messages addressed to the access point persona's MAC |

One effect on existing installs: a `setstate` the controller sends to the access point persona used to be queued for the switch worker, which ignored it for having no port overrides. It is now not queued at all.

**Mode production: refused, with one override.** `personas.hypervisors` in `mode: production` stops the service at start until the lab run has been made and the maintainer lifts the guard. For a test he has approved there is one flag, `-ack-hypervisor-persona-in-production`, on `run` and `lab`. It does nothing else, and with it the service logs a `WARNING: EXPERIMENT ON A PRODUCTION CONTROLLER` line at start that says how to undo it. What an operator of a production-mode install adds to try it:

1. In the config file, the `personas.hypervisors` block above. It is not offered through the container's `SIDECAR_*` variables: a container configured by environment needs a config file instead (docs/22, "A config file instead of the environment").
2. The flag on the `run` command: at the end of `ExecStart` in the systemd unit (then `systemctl daemon-reload` and restart), or as the container's command (`command: ["run", "-ack-hypervisor-persona-in-production", ...]` with the flags it already has).
3. In UniFi, adopt the new device that appears with the hypervisor's name. Nothing changes in the topology until it is adopted.

To undo: remove the block and the flag, restart, and forget that device in UniFi. The clients then return to where the controller places them without it; how long that takes is not observed.

**Never on the access point's port.** While the switch persona shows the access point persona on the named port, the hypervisor persona does not attach and the log says why: the access point persona names that port as its own uplink. It cannot be refused at start, because where the access point is plugged in is learned while running.

**Refused at start:** a port listed in `personas.switch.uplink_ports`, no switch, `telemetry.client_insights: false`, no identity seed, a port that is an uplink, a model that is not a switch or has PoE ports, a name or port used twice.

**Unverified: everything about a controller.** Tested against the fake controller only (`cmd/controller-sidecar/lab_hypervisor_test.go`, `internal/bridge/hypervisor_test.go`): what the personas send. Not observed on any controller:

- `synthetic_lldp_row` and the rename of a hypervisor persona: built after the run that showed the need, tested against the fake controller only;
- that clients stay below the persona against a real gateway's claim;
- the persona's name (it sends the configured name as its hostname), its documentation address, and `USL48B` with this service's payload;
- the VLAN of the switch persona's row for the hypervisor persona, which is the lowest VLAN learned there because the row needs one;
- the AOS-CX aggregate read on a real switch, and `bond_status`, whose shape is the home tester's report from a real switch (2026-12-11) with no sample in the repository;
- `host_mac` in the service: the lab saw the shape with `cmd/topoprobe` only;
- anything in the web page.

## 7. The lab run and what it changed

Run on 2026-12-10 and 11 by the lab tester on an isolated UniFi Network 11.1.61 with `cmd/topoprobe` (`next` at `2855215`), synthetic devices only; the full table is in `docs/11-evidence-log.md` (2026-12-11), the request in `agent-inbox/closed/2026-12-10-hypervisor-topology-probe.md`. The web page was not observed.

| Question | Answer from the lab | Consequence |
|---|---|---|
| Does a port with several MACs get a node by itself (question 1)? | No: four clients on the port, nothing between | A persona is needed |
| Does the design draw? | Yes: edge from the switch port to the persona, clients below it, no client left on the switch port, no alarm | The first version's approach stands |
| Does the edge need an `lldp_table` row on the switch persona? | No | The service sends none, and no opt-in for a synthetic row is needed |
| A hypervisor on an aggregate, members not flagged | Draws like a port | Built as is |
| An edge to a port flagged as an uplink | The switch persona loses its own uplink to the gateway; once with lasting damage | **Changed after the run:** an uplink-flagged member is never named. The home network needs its flags looked at first |
| The edge moves to another member | The controller keeps the port it had | Staying on a member while it is up is right; after a move the controller may show the old port |
| A MAC listed on the switch port beside the persona | Drawn below the persona, and it stays | What the switch persona leaves on that port ends up below the persona anyway |
| The guests also listed upstream, 10 minutes | Nothing moves | As reported before, now for 10 minutes; still with a synthetic gateway only |
| The host's MAC as a second interface of the persona, or as its identity | Its client record goes; the persona is the hypervisor | A `host_mac` option is possible. Not built: it is the maintainer's decision |
| A hostname in a `mac_table` row | Kept by the controller | A later hypervisor source could name guests; unknown with a real gateway that names clients itself |
| More MACs on one port of the persona | The controller kept the ports it had learned (run after a normal baseline) | Sharing the last port is not confirmed |
| `sw_depth` one more below the persona | No: 1 everywhere | Unexplained; the edges are right |

Open after the run: why the host's MAC had no topology edge in the 50-guest and 5-port runs, which followed the run where it had been a device.

The runs were:

| Run | What it settles |
|---|---|
| H0, `-hypervisor flat` | The issue as reported, and what the controller and its web page make of a port with several MACs (question 1) |
| H1, `-hypervisor vswitch`, baseline then the variants | Design (a). `vswitch-no-upstream-lldp` is what the first version sends; the others change one input each, the three `vswitch-lag*` ones for a hypervisor on an aggregate |
| H2, H3, `-vswitch-host interface` and `identity` | Whether the host's own MAC can be the node instead of a client below it |
| H4, H5, optional | A full 52-port persona; a 5-port model |

**What the lab cannot answer:** a real UniFi gateway's competing claim (open question 4), real MAC tables with VLANs and ageing, and a real hypervisor. Those need the service itself against lab hardware on the isolated controller.

## 8. A hypervisor on a real UniFi device's port (a first variant is built; run against a synthetic gateway only)

**Why it matters.** Neither of the maintainer's networks has its hypervisor where the first version attaches (read-only looks by the two site testers, 2026-12-11, counts only):

| Site | Where the hypervisor is | What the service's switch sees | First version |
|---|---|---|---|
| Home | On an aggregate of two cage ports of the switch | Its MACs, on the aggregate | Not attached: the members are flagged as uplinks. A configuration question (section 6) |
| The other site | On a port of the real UniFi gateway, not on the 1820 | Its MACs behind the 1820's uplink (16 MACs there, 8 of them looking like guests); the controller attributes all 11 guest-looking wired clients to the gateway's port | Cannot attach: the port is no persona's |

So the second case needs a hypervisor persona whose upstream is a real UniFi device.

### Can the persona hang below a real device's port?

Probably, with one known gap. All **inference** unless marked.

- The persona would report what it reports today, with the upstream being the gateway: an `if_table` row and an `lldp_table` row naming the gateway's MAC and "Port N". This is what the switch persona already does for its own uplink to the real gateway, and that edge is drawn on both production controllers (**observed**).
- **The upstream port number will probably be missing.** For a gateway upstream, the controller takes the port from the gateway's own LLDP row naming the downlink device (**observed**, issue #1: a `port_id` of "Port N" in the downlink's row did not set it for a gateway, although it does for a switch upstream). The gateway hears no LLDP from the hypervisor, so the edge would be drawn to "port undefined", as the switch persona's was before issue #1 was fixed.
- Two things might supply the number, both untested: the host sends LLDP (an `lldpd` on Proxmox) and its MAC is declared on the persona with `host_mac`, so the gateway's row names a MAC of the persona, which is what fixed issue #1; or the controller derives it from the gateway holding the host's MAC as a client on that port once that MAC is the persona's.
- **Will the clients move below the persona?** For a persona below a switch persona, yes: on the home network the real gateway gave up 34 clients to the hypervisor persona within five minutes and did not take them back in an hour (**observed**, docs/11, 2026-12-11). For a persona directly below the gateway's own port it has not been tried: there the gateway is the persona's upstream, not two levels above it.
- The rule is unchanged: the gateway's MAC appears only inside the inform protocol, as it already does in the switch persona's uplink row. No frame is sent.

### Where the guest list would come from

No switch the service reads has the guests on an access port, so "everything learned on the named port" has nothing to work with.

| | Source | What it gives | Cost and risk |
|---|---|---|---|
| a | The MACs the service's switch learns behind its uplink, kept if they match a list or a prefix the operator gives | Presence is still an observation: a MAC is reported only while the switch has it in its table. Needs no credential and no new reader: those entries are already in the snapshot and are only left out of the uplink's row | Which MACs belong to the hypervisor is the operator's statement, not something read. A prefix (section 3) takes every guest of every hypervisor with that prefix, misses guests with other MACs (6 of 34 at home are locally administered) and cannot work for two hosts. A list has to be kept up by hand. A switch on another VLAN or behind a router sees none of them |
| b | The hypervisor's API (the read-only Proxmox source of section 3) | The exact guests, their names and which bridge they are on; nothing to keep up by hand | A credential and a new kind of source. Presence would come from the hypervisor (a guest is running), not from the network. Declined for now (D-130) |
| c | The controller's own client list for that gateway port | Exactly what the controller already attributes there, with no list and no hypervisor credential | The service would have to read the controller (it can today only for optional extras, with an API key). **It feeds on itself:** once the persona has taken the clients they are no longer attributed to the gateway's port, so the source empties unless the service also treats "attributed to my persona" as present, and then it never learns that a guest is gone except from the controller's own ageing, which its reports keep refreshing. Anything else on that port (an unmanaged switch) is taken too |

**Assessment.** (b) is the only source that is right by construction; it is what the maintainer declined for now. (a) with an explicit list is the smallest honest step: every MAC shown is one the switch really has, and the list is the operator saying "these are that host's". (a) with a prefix is a convenience on top of it for a site with one hypervisor. (c) should not be built as the source of presence, because of the loop; reading the controller once to propose a list for the operator to confirm would be a safer use.

When this was written nothing was designed in detail, and it was to wait for two answers: whether clients stay below a persona against a real gateway, and what the probe below shows. Both came the same day; "As built" follows.

### As built (2026-12-11): source (a) with an explicit list

Decided by the coordinating session under the maintainer's delegation, after the home network showed that a real gateway gives up its clients to a persona two levels below it. **Status: run once against an isolated controller with a synthetic gateway and a replayed switch (runs S1 to S4, docs/11, 2026-12-11): the edge is drawn, the listed MACs the switch has are clients below the persona, a listed MAC it does not have and an unlisted one it has are not, and with `host_mac` and the host's LLDP at the gateway the edge gains the gateway's port number, which then stays. No real gateway has seen it. It is not to be set up on the maintainer's second site, which is production and outside what he handed over, by anyone except on his word.**

An entry gives `upstream_mac`, `upstream_port` and `guest_macs` in place of `switch_port` (the two forms exclude each other; `host_mac` is allowed, `synthetic_lldp_row` is not). Then:

- **The edge.** The persona's own `lldp_table` row names `upstream_mac` and "Port `upstream_port`", as the switch persona's uplink row names the gateway. That MAC appears nowhere else and in no frame. A persona's MAC is refused as `upstream_mac`. **This row is the operator's configuration, not anything heard:** no device the service reads has that neighbour, and the service cannot check that the hypervisor is on that port or that the MAC is the gateway's. It is the same kind of statement as the row by which every hypervisor persona names the switch persona's port (section 6), with one difference: there the service itself saw the MACs on that port, here it has only the operator's word for the port. Whether that is acceptable on a production controller is the maintainer's question, beside `synthetic_lldp_row`.
- **The clients.** Of the listed MACs, those the switch currently has in its MAC table on a port flagged as its uplink (or on an aggregate with such a member). A listed MAC the switch has on an access port stays where it is; one the switch does not have is not shown; a MAC that is not listed is never taken. So the list says whose a MAC is, and the switch says whether it is there. The 24-hour place-keeping of section 6 applies.
- **`host_mac`** is declared as the persona's second interface once the switch lists it behind its uplink.
- **The switch persona** reports exactly what it did before: uplink ports carry no MAC table, and nothing is added to its rows.
- **Not attached** (no edge, nothing below) while none of the listed MACs is behind the uplink, or the switch persona has no uplink port; the log says which. The link's speed is not reported: nothing the service reads has seen that port.
- **Refusals:** the same production flag as every hypervisor persona; at most 512 MACs; an address listed twice, in one entry or two; two entries on one upstream port.

Limits, all from the design above: the list is kept by hand and a new guest is not shown until it is added; the switch must be in the same layer-2 network as the guests, or it never learns them; with the switch's uplink on the same gateway, "behind the uplink" is everything not on the switch, so a listed MAC that has moved elsewhere in the network is still shown below the persona. The port number on the gateway's end needs the gateway to hear the host's LLDP with `host_mac` as chassis id (the probe result below); without it the edge is drawn without a number.

Not known: whether a real gateway lets go of clients it has on its own port for a persona directly below that port. On the home network the persona was two levels down. The lab run of the service's own persona below a synthetic gateway (S1 to S4) could not answer this either.

### What the lab showed with synthetic devices (docs/11, 2026-12-11)

- The edge to a gateway's port is drawn and the guests are attributed to the persona.
- There is no upstream port number by default, as expected.
- The number appears when two things are true together: the gateway hears the host's LLDP on that port, and the host's MAC is declared on the persona (`host_mac`). Either alone does nothing. So for a hypervisor on a gateway port, an LLDP daemon on the host and `host_mac` would give a complete edge.
- Not shown: a real gateway, which attributes the guests to its own port.

### The probe scene

`cmd/topoprobe` has the scene: `-hypervisor vswitch -hypervisor-upstream gateway` puts the virtual switch persona below the synthetic gateway's port after `-gateway-port`. The gateway lists the host and the guests on that port, as a real one would. Variants: `vswitch-gw-host-lldp` (the gateway hears the host's LLDP on that port) and `vswitch-gw-control` (a positive control that cannot exist on a real network: the gateway's row names the persona itself).

`-hypervisor external -hypervisor-upstream gateway` sends the gateway's side only (the port with the host and the guests, and the host's LLDP with `vswitch-gw-host-lldp`), for a run where the persona is the service's own.

It cannot answer the competition with a real gateway.

## The addition to `cmd/topoprobe`

The probe could not put clients behind a downstream switch below the switch persona. It now can (flags fixed for a run, variants switchable without re-adopting; see `-list` and the comment at the top of `cmd/topoprobe/main.go`):

- `-hypervisor flat | vswitch`, `-hypervisor-port`, `-guests`
- `-vswitch-model`, `-vswitch-uplink-port`, `-vswitch-uplink-name`, `-vswitch-host client | interface | identity`
- variants `vswitch-guest-names`, `vswitch-no-upstream-lldp`, `vswitch-stray-upstream`, `vswitch-guests-upstream`, `vswitch-shared-port`, `vswitch-port-is-uplink`, and for a hypervisor on an aggregate `vswitch-lag`, `vswitch-lag-uplinks`, `vswitch-lag-other-member` (the second member is the port after `-hypervisor-port`); each does nothing without `-hypervisor vswitch`
- `-hypervisor-upstream gateway` with the variants `vswitch-gw-host-lldp` and `vswitch-gw-control` (section 8)

Tested offline only (`cmd/topoprobe/main_test.go`): what each scene and variant puts in the informs. Not run against any controller.

## Sources read for this document (2026-12-10)

Listed in `docs/SOURCES.md`, entries 52 to 57. None is a project-local test.
