# A hypervisor and its guests in the topology (issue #5)

Status: **research and a proposal; nothing is built except a lab scene in `cmd/topoprobe`.** The proposed design was seen working once with synthetic devices on an isolated controller (docs/11, 2026-12-08, `R-PVE-1`), with a probe that was never committed. It has not been seen with a real hypervisor, a real switch, a real UniFi gateway, or in the controller's web page. Decision D-124 (2026-12-08) made this a stretch goal; the maintainer has since asked for the open issues to be worked.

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

- **Reported** (`R-PVE-1` items 1 to 4, 2026-12-08): the Proxmox host there is on a two-member LACP LAG on two SFP28 cage ports, a trunk with seven VLANs. The service places no MAC learned behind a LAG on any persona port (`internal/aoscx/clients.go`), and the cage ports are flagged as uplinks, which get no `mac_table` (`internal/render/switch.go`). The 31 MACs were therefore attributed to the gateway's downlink port, not to the switch persona.
- The issue says the guests show as clients on one port of the switch persona on both networks. That differs from the report of two days earlier for the home network. I have not looked at either network; which is true today is open question 1.
- **Inference:** for the home network the design also needs a LAG's MACs attributed to the virtual switch persona although the LAG has no persona port, and an edge to a port flagged as an uplink (variant `vswitch-port-is-uplink`). One LAG has two member ports; the edge can name only one.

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

A sketch of the configuration, not built:

```yaml
personas:
  hypervisors:
    - name: "pve1"                # shown as the node's name
      switch_port: "7"            # the switch's own name for the port
      unifi_model: "USL48B"
      host_mac: ""                # optional; only for the interface choice
```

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

Needed from the maintainer, as decisions:

- Whether a persona for something that is not a box, with ports that are not ports, is acceptable in his controller.
- Whether the switch persona may report an `lldp_table` row for a neighbour its switch did not hear (inside the inform only), if the lab shows the edge needs it.
- Whether the hypervisor host counts as the persona's real device under D-126, which decides between the host as a client and the host as the node.
- For the second version: a read-only API token as above.

## 5. Open questions

1. Where the hypervisor's MACs are attributed today on each network (the issue and `R-PVE-1` differ for the home network), and whether the home hypervisor is still on a LAG. Read-only, but on production: it needs his approval or his answer.
2. Whether the edge needs the switch persona's `lldp_table` row (H1, `vswitch-no-upstream-lldp`).
3. What the web page shows: for the plain case, for the persona, and with `has_unknown_switch` true. Never observed in a browser.
4. Whether the deeper switch keeps its clients against a real UniFi gateway's claim, and for longer than 12 seconds. The synthetic gateway cannot answer the first part: its `mac_table` creates no client (**observed**).
5. What happens to a MAC on the hypervisor's port that the persona does not report (H1, `vswitch-stray-upstream`).
6. Whether the controller keeps a `hostname` sent in a `mac_table` row when it has its own name for the client. It kept one once, with no gateway (**observed**, 2026-12-09). This decides whether the second version can name guests at all.
7. What the persona does when the hypervisor is off or its port is down: informs with no clients, or stops informing so the controller shows it offline.
8. What the service reports when a hypervisor source fails: the last good list, marked stale, is the existing pattern (`internal/poller`); falling back to the flat list would move every client twice.
9. Guests on VLANs: the switch's MAC table gives a VLAN per entry and the row carries it; nothing more is assumed. One persona per bridge or one per host is undecided.

## 6. Lab request

The text below is written to be filed as a request in `agent-inbox/open/` once the maintainer agrees; it is not filed. Nothing in it was run.

---

**Isolated controller only (UniFi Network 11.1.61), `cmd/topoprobe`, synthetic devices only.** All MACs are `02:ab:78:*` and belong to no device: `:00:02` the switch persona, `:00:01` the gateway, `:00:05` the virtual switch persona, `:00:97` stands for the hypervisor host, `:01:01` and up for the guests, `:01:fe` for a MAC the hypervisor does not account for. No switch, access point, hypervisor or vendor cloud is contacted.

Build: `go build -o topoprobe ./cmd/topoprobe` at the commit given with the request. `./topoprobe -list` must show the `vswitch-*` variants.

Before every run: forget every `topoprobe-*` device and every `02:ab:78:*` client; read back that none is left. Adopt every device the probe lists. A variant is changed by writing its name to the variant file; wait six informs of every device before reading.

Common flags: `-inform-url http://<isolated controller>:8080/inform -ack-isolated-controller -variant-file <file>`. Defaults used: gateway `UXGENT`, switch persona `USWF001` with its uplink on port 25, the hypervisor on switch port 2, three guests, virtual switch `USL48B` with its uplink on port 48.

Reads, each time:

1. `GET /v2/api/site/default/topology`: the vertices (type, MAC), the edges (both MACs, both port numbers, type), `has_unknown_switch`.
2. `GET /api/s/default/stat/sta`: for each `02:ab:78:*` client `sw_mac`, `sw_port`, `sw_depth`, `hostname`, `name`.
3. `GET /api/s/default/stat/device`: for each probe device `state`, `uplink`, `downlink_table`, `ethernet_table`.
4. Alarms and the system log; `server.log` lines naming a probe MAC.
5. The topology page in a browser, as a screenshot or a description of what hangs below what. If there is no browser: not observed.

| Run | Flags | Variant file, in this order | Purpose |
|---|---|---|---|
| H0 | `-hypervisor flat` | `baseline` | The issue as reported, and what the controller makes of it |
| H1 | `-hypervisor vswitch` | `baseline`, `vswitch-guest-names`, `vswitch-no-upstream-lldp`, `vswitch-stray-upstream`, `vswitch-guests-upstream`, `vswitch-shared-port`, `vswitch-port-is-uplink` | Design (a), then one input changed at a time |
| H2 | `-hypervisor vswitch -vswitch-host interface` | `vswitch-guests-upstream`, written before the start | The host as a second interface of the persona, while the switch persona still lists the host's MAC on its port, as a real switch would. **Do not forget anything between H1 and H2**: stop the probe after H1, start it with the new flag. The persona keeps its identity, and the host's client record from H1 is what this run is about |
| H3 | `-hypervisor vswitch -vswitch-host identity` | `vswitch-guests-upstream`, written before the start | The host as the persona's identity. Fresh adoption |
| H4 | `-hypervisor vswitch -guests 50` | `baseline` | A full 52-port persona |
| H5, optional | `-hypervisor vswitch -vswitch-model USMINI -vswitch-uplink-port 5` | `baseline` | Whether a small model draws the same |

In H1, before each variant after the first: write `baseline`, wait six informs, and compare reads 1 to 3 with the first baseline. If they differ, the previous variant left something behind: say so, forget everything, adopt again, and continue. Hold `vswitch-guests-upstream` for 10 minutes and read at 1, 5 and 10 minutes.

Expected, and where the expectation comes from:

| Run, variant | Expected | Basis |
|---|---|---|
| H0 | Four `CLIENT` vertices (host and three guests) with the switch persona as uplink, port 2. No other vertex. `has_unknown_switch` true. The page shows four clients on one port and no node between | Reported; the page not observed |
| H1 `baseline` | Edge switch persona port 2 to virtual switch port 48, `WIRED`. Four `CLIENT` edges below the virtual switch on its ports 1 to 4; `sw_mac` its MAC; `sw_depth` one more than a client of the switch persona would have. No client on switch port 2. The virtual switch in the switch's `downlink_table`. No alarm | Reported (`R-PVE-1` item 9) |
| H1 `vswitch-guest-names` | `hostname` of the three guests is `guest-01` to `guest-03` | Observed once for another table row; a guess here |
| H1 `vswitch-no-upstream-lldp` | Unknown. If the edge stays, the switch persona need not report a neighbour it did not hear | None |
| H1 `vswitch-stray-upstream` | Unknown: `:01:fe` as a client of switch port 2 beside the device, or moved below the virtual switch; `has_unknown_switch` | Reported, both readings possible |
| H1 `vswitch-guests-upstream` | No change from baseline at 1, 5 and 10 minutes; no client moves | Reported for 12 seconds |
| H1 `vswitch-shared-port` | All four clients below the virtual switch on its port 1; `has_unknown_switch` true | Reported (`R-PVE-1` item 10) |
| H1 `vswitch-port-is-uplink` | Unknown: whether the edge survives the switch port being flagged an uplink | None |
| H2 | Within about 10 minutes the client row for `:00:97` goes and does not return, although switch port 2 still lists that MAC; the persona's `ethernet_table` gains `eth1` with it; three guests below. Read at 2, 5 and 10 minutes | Observed for switch and access point personas (docs/34) |
| H3 | No client row for `:00:97`; the device has that MAC; three guests below | Observed for the other personas |
| H4 | As H1 baseline with 51 clients on ports 1 to 47 and 49 to 52; every device state 1 throughout | None |
| H5 | As H1 baseline on a 5-port model | None |

After H1: stop the probe, wait 2 minutes, reads 1 to 4 (what is left). Forget everything, reads 1 to 4 (can it be undone).

Stop conditions: the controller is not the isolated one; a burst of 4xx/5xx in the probe's log; any MAC outside `02:ab:78:*` in the probe's log; a probe device leaving state 1 and not returning within a minute.

Report each read of each run and variant as PASS, FAIL or not observed against the table, with the values seen. "Unknown" rows have no PASS or FAIL: report what was seen.

---

**What the lab cannot answer:** a real UniFi gateway's competing claim (open question 4), real MAC tables with VLANs, and a real hypervisor. Those need the service itself, with the first version built, against lab hardware on the isolated controller.

## The addition to `cmd/topoprobe`

The probe could not put clients behind a downstream switch below the switch persona. It now can (flags fixed for a run, variants switchable without re-adopting; see `-list` and the comment at the top of `cmd/topoprobe/main.go`):

- `-hypervisor flat | vswitch`, `-hypervisor-port`, `-guests`
- `-vswitch-model`, `-vswitch-uplink-port`, `-vswitch-uplink-name`, `-vswitch-host client | interface | identity`
- variants `vswitch-guest-names`, `vswitch-no-upstream-lldp`, `vswitch-stray-upstream`, `vswitch-guests-upstream`, `vswitch-shared-port`, `vswitch-port-is-uplink`; each does nothing without `-hypervisor vswitch`

Tested offline only (`cmd/topoprobe/main_test.go`): what each scene and variant puts in the informs. Not run against any controller.

## Sources read for this document (2026-12-10)

Listed in `docs/SOURCES.md`, entries 51 to 56. None is a project-local test.
