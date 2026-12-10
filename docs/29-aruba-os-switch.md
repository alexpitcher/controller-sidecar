# ArubaOS-Switch (Aruba 2530): the `aos-s` connector

## What has been run on real hardware

One switch, in a lab, on one firmware. Everything else in this document comes from documentation and from tests against a fake switch written by this project. Evidence: [11-evidence-log](11-evidence-log.md); open items: [19-verification-debt](19-verification-debt.md) V15 to V18, V27, V28.

| Model | Status |
|---|---|
| Aruba 2530-24G-PoE+-2SFP+ (J9854A), YA.16.11.0032 | **Run** in a lab, 2026-12-09 and 2026-12-10. Read: port layout, link, speed, duplex, PoE status, counters, MAC table, LLDP, host name, all agreeing with the switch's console; adopted on an isolated UniFi Network 11.1.61 controller as USW Pro 24 PoE and held connected for 45 minutes. Written with the operator command `cx-write`, port 1 only: port name, admin state, PoE on and off, a test VLAN created and deleted, the port tagged and untagged in it, each confirmed on the console and reverted. Written from the controller too, 2026-12-10: with the persona adopted and managed, changes made in UniFi (port name, PoE off and on, a test network, the port's native network) were written to port 1 and VLAN 3900 and undone again from UniFi. |
| The same switch, 2026-12-10 | The SNMP source read uptime, CPU, memory and PoE budget, consistent with the console. Changes made in UniFi were run without applying only: name and PoE produce the expected dry-run lines; the VLAN step was stopped and revised (docs/11). |
| The same switch, not yet run | Changes made in UniFi applied to the switch; the SNMP values in the controller's record; VLAN membership shown to the controller. |
| The same switch, could not be shown | A port delivering PoE to a device, a wired client on an access port, a transceiver, a trunk group, half duplex: the unit had none. |
| Aruba 2530-24G (J9776A), 2530-24G-PoE+ (J9773A) | **Not run.** A pairing row from HPE's data sheet exists for each. The same connector and firmware family as the J9854A, so they are expected to behave alike, and nobody has seen it. |
| Other 2530 models (J9772A, J9774A, J9775A, J9777A to J9783A, J9853A, J9855A, J9856A, JL070A) | **Not run.** Some have pairing rows from the maintainer's table; none was written for this connector. |
| Aruba 5406R zl2 (J9850A) and other 5400R zl2 chassis | **Run on one lab J9850A (KB.16.11.0015), read-only, 2026-12-10: probes of the whole chassis and of each card, and two cards adopted one at a time on an isolated controller** (the 10GBASE-T PoE+ card J9995A as USW-Pro-XG-8-PoE for 20 minutes, the SFP+ card J9993A as USW Aggregation for 10 minutes). Layout, port state, PoE, the cards' own part numbers, the MAC table, LLDP, a transceiver and the SNMP values were read and agree with the console; the CPU figure did not and is not reported for a chassis. The third card (J9990A) was probed, not adopted. A whole chassis cannot be one persona; one line card at a time can. No write of any kind was run on a chassis. See "Modular chassis" and docs/11. |
| 5400 zl (K firmware), 2540, 2920, 2930F, 2930M, 3810 | **Not run.** HPE's REST guide lists all but the 5400 zl. No pairing rows were written for this connector. |
| Stacks | Not supported: refused at start. |

Needs on the switch, found on the lab unit: the REST interface up over HTTPS; and, for writes and for reading VLAN membership, the service's address must not be limited to operator level by an `ip authorized-managers` entry.

The Aruba 2530 runs ArubaOS-Switch (AOS-S, formerly ProVision), a different operating system from AOS-CX with a different REST API. `internal/aoss` reads it and returns the same vendor-neutral snapshot as the other switch connectors, so the persona, the port panel and the client view work the same way.

## What was established, and from what

Source numbers refer to [SOURCES](SOURCES.md).

| Fact | Source | Confidence |
|---|---|---|
| The 2530 series (J9773A, J9776A, J9853A, J9854A and the rest) has the REST API on 16.x firmware | 28, HPE REST API guide 16.09, "Applicable products" | Documented by HPE |
| `/rest/<version>/` on the web-management port; REST is on by default but answers only while web management is enabled | 28 | Documented by HPE |
| Login `POST login-sessions` with `userName`/`password`, reply `cookie: sessionId=...`; logout `DELETE login-sessions`; five sessions at most; idle timeout 600 s by default | 28 | Documented by HPE |
| An operator login may only GET; from 16.08 the VLAN and SNMP-community GETs are manager only | 28 | Documented by HPE |
| Resource names `ports`, `port-statistics`, `mac-table`, `lldp/remote-device`, `ports/<id>/poe/stats`, `system/status` and the field names Aruba's samples read | 29, 30, Aruba's sample code for API v4 | Published by Aruba, not a schema |
| `system/status/switch` (port hardware, PoE support, part number) and the remaining field names | 31, a third party's recording of a 2930M on WC.16.10, API v6 | A different model; shape only |
| 2530-24G and 2530-24G-PoE+ have 24 gigabit RJ-45 ports and four gigabit SFP ports; the PoE+ model has 195 W | 32, HPE data sheet | Documented by HPE |

Not found: HPE's JSON schema for the API (the guide links to a download portal that no longer answers). That is why field names rest on sample code and a recording rather than on a schema.

SNMP and the CLI over SSH were not chosen: the REST API is documented for this series, needs no new dependency, and its login and GET-only reads fit the existing read-only transport guard.

## What it reads

| Shown in UniFi | Resource | Notes |
|---|---|---|
| Port layout, PoE capability, part number | `system/status/switch` | `PT_RJ45` is an access port, any other type a cage. A stack is refused. |
| Admin state, link, description, trunk group | `ports` | A port the switch does not list is unknown, never down. |
| Speed, byte, packet and error counters, transmit drops, throughput | `port-statistics` | Speed only while the link is up. Throughput arrives in bit/s and is stored as byte/s. |
| Duplex | `system/status/switch` `oper_mode` | Only a `_FDX` or `_HDX` suffix is read. |
| PoE status per port | `system/status/switch` `poe_status` | `POES_X` becomes `x`. |
| PoE power and voltage | `ports/<id>/poe/stats` | Read only for ports that are not searching or disabled. |
| Chassis MAC | `system/status` | |
| VLAN membership | `vlans-ports` | Manager login only; refused once for other accounts and then not asked again. |
| Transceiver serial, type, DOM | `transceivers`, `transceivers/<serial>`, `.../diagnostics` | Not run: no source shows the list on a switch without transceivers. |
| Host name | `system/status` | |
| MAC table | `mac-table` | Rows learned on a trunk group are left out. |
| LLDP neighbours | `lldp/remote-device` | |

Not available from these resources, so reported as unknown: uptime, CPU, memory use, PoE budget, receive drops, allocated PoE power and current, SFP vendor.

## Parity with the AOS-CX path

Target (maintainer, 2026-12-09): everything the persona shows for an AOS-CX switch should work for a 2530. The last column says what was seen on the two loaned lab units, the J9854A (2530) and the 5406R zl2 (docs/11). "Source" numbers are in [SOURCES](SOURCES.md).

| Data (model field, inform keys) | AOS-CX | `aos-s` | Seen on lab hardware (J9854A, 5406R zl2; docs/11, 2026-12-09 and 2026-12-10) |
|---|---|---|---|
| Port layout, kind, capable speeds | yes | yes (`system/status/switch`); cage speeds not reported; for a 10GBASE-T port (`sub_type` "10GbE-T") only the maximum, 10G, is known, so the controller is offered the persona model's own speeds for it | layout and kind yes, on both units; capable speeds not compared |
| Admin, link, speed, duplex | yes | yes | yes on both units, 10G full duplex on the 5406R included; half duplex not observed |
| Autonegotiation | yes | only `PCM_AUTO` is read as "on"; other modes unknown: none of the cited sources (28-31) lists the other `config_mode` values, so none is read as "off" | `autoneg` true in the controller for a linked 2530 port; not compared with the console |
| Description (port name) | yes | yes | yes: a name written from UniFi and by `cx-write` was read back and seen on the console (2530) |
| Byte, packet, error counters | yes | yes | bytes and errors yes (2530, against the console) |
| Dropped packets | rx and tx | tx only: `port-statistics` has no rx drop field (29, 31) | not compared |
| Throughput (`rx_bytes-r`, `tx_bytes-r`) | yes | yes, from the switch's own `throughput_*_bps` | present and non-zero in the controller; not compared with the console |
| PoE status | yes | yes | yes: searching (2530), delivering (5406R B1), both as the console |
| PoE drawn power, voltage | yes | yes, for ports that are not searching or disabled (one request per such port) | yes on the 5406R: 6.8-6.9 W and 54 V in the controller, console 6.7-6.8 W and 54.7 V |
| PoE class | yes, from `pd_information.port.power_classification` (not yet run with it) | yes: `power_class` of `poe/stats` for a port that is delivering, sent as `poe_class` "Class N" (58) | the switch gave class 4 for the AP on the 5406R; the value in the controller **not run** |
| PoE current, allocated power | yes | no: `poe/stats` as documented has neither (29); `allocated_power_in_watts` of `ports/<id>/poe` is a configured limit, not a measurement | n/a |
| PoE budget | yes | not in REST; with the SNMP supplement: `pethMainPsePower` (49) | yes in the controller: 195 W (2530), 873 W (5406R, the whole chassis), as the console |
| MAC table, client attribution | yes | yes; no static flag in the API | yes on the 5406R: the AP on B1 appears as one wired client of the persona on that port; on the 2530 the table was read, no client on an access port |
| LLDP neighbours, `mgmt_ips`, `chassis_id_subtype`, capabilities | yes | yes (new: subtypes, capabilities) | rows with chassis id, subtype, port id, name and management addresses in the controller (2530, 5406R), neighbour and port agree with the console; capabilities not compared |
| VLAN mode, native and tagged VLANs | yes | from `vlans-ports`; needs a manager login (28), otherwise unknown. Not sent to the controller on either path | the resource answers a manager session (used by the write path on the 2530); the reader's VLAN fields in a snapshot **not compared**; an operator session is refused (HTTP 400) |
| LAG membership | yes | yes (`trunk_group`); LACP mode from `lacp_status` | yes without link: Trk1 on C23 and C24 of the 5406R, as the console; LACP mode and a trunk carrying traffic **not observed** |
| SFP identity and DOM | vendor, part, serial, DOM | new: serial, DOM, and the switch's `type` as the part; no vendor field is documented (29) | identity yes on the 5406R: `sfp_found`, part "SFP+DA1" and a serial for a direct-attach cable; DOM **needs an optical transceiver** |
| Host name | yes | yes | yes |
| Chassis MAC (uplink `if_table`) | yes | new: `system/status` `base_ethernet_address` | read on both units ("chassis MAC: read"); not compared with the console |
| Uptime | yes | not in REST; with the SNMP supplement: `sysUpTime` (49) | yes in the controller on both units, in step with the console |
| CPU, memory | yes | not in REST; with the SNMP supplement: `hpSwitchCpuStat`, `hpLocalMem*Bytes` (50) | memory yes on both units. CPU: on the 2530 a momentary figure that matches the console when read alone, 0-1 % in the controller in 22 of 25 informs with one unexplained 30 % episode; not reported for a chassis |
| Temperature, fans | not in the model for either path | `sys_temp`, `sys_fan_status` exist (31) but have nowhere to go | n/a |
| Serial, firmware | not sent for either path | read but unused | n/a |
| Uplink port | detected or configured | configured (`uplink_ports`); the controller also derived it from LLDP | yes: configured on the 2530; on the 5406R card A flagged with an LLDP-sourced uplink object |
| `telemetry.uplink_chassis_mac` | config | same config | not run |
| Topology edge | yes | same render | a wired edge from the persona to the AP on the 5406R; an edge to a UniFi neighbour **needs one** |

Rows marked "no" stay unknown in the persona; nothing is invented. PoE current and allocated power per port exist in HP's PoE MIB, but tying its port index to the REST port names is an assumption nobody has checked, so they are not read.

## Uptime, CPU, memory and PoE budget over SNMP (optional)

**Status: read on one real switch** (the lab J9854A, 2026-12-10, docs/11): all four values answered and are consistent with the console (uptime, PoE budget 195 W, memory about 44 % used, CPU varying between polls). Not yet seen in the controller's record; not run on any other model. The REST API has no field for these, so they are read over SNMPv2c when, and only when, the entry names a community file:

```yaml
      settings:
        snmp_community_ref: "file:/run/secrets/aos-s-snmp-community"
        # snmp_address: "<host>"      # default: the host of base_url, port 161
```

Read only: the client can send GET and GETBULK and nothing else. The community is read from the file, never logged. The switch must already have an SNMP read community that the service's host may use; this project does not configure it. An object the switch does not answer leaves its value unknown and is logged once. SNMPv2c is not encrypted: the community crosses the network in clear text.

| Value | Object | Defined in |
|---|---|---|
| Uptime | `sysUpTime.0` | RFC 3418 |
| CPU | `hpSwitchCpuStat.0` (percent) | HP STATISTICS-MIB |
| Memory | used = total - free over the rows of `hpLocalMemTotalBytes` and `hpLocalMemFreeBytes` | HP NETSWITCH-MIB |
| PoE budget | sum of `pethMainPsePower` (watts) | RFC 3621 |

**What the CPU figure is.** The MIB says only "The CPU utilization in percent(%)". A lab check on 2026-12-10 (docs/11) read the object alone, with nothing of this project running, against the console. On the 2530 (J9854A) it is the momentary figure `show system` shows as CPU Util: 0-1 % when quiet, 30-44 % during this connector's own sign-in and REST requests, back to 0 within 10 s. So the reader reads the SNMP values first in each poll, before its REST requests, and the figure is kept for fixed switches; it is a momentary sample, not the one-minute average, and a `probe-switch` figure (taken right after sign-in) reads high. On the 5406R zl2 the object read 30 % once and 9 % once with nothing running while every console window read 1-2 %: it does not match the switch's own figure, so **a modular chassis reports no CPU** (uptime, memory and PoE budget are still reported). HP's MIB files in the cited copy hold no averaged CPU object for these switches. Not yet observed: the figure in a running service after the change of order.

## Modular chassis (5400 zl, 5400R zl2)

**Status: prepared offline from the shape of `system/status/switch`; no chassis has been read.**

- Ports of every line card are read in the order the switch lists them, by the switch's own names (`A1`, `B24`); empty slots contribute nothing. `uplink_ports` and `write_ports` take those names.
- One service shows one persona. The largest UniFi switch models have about 52 ports, so a chassis reporting more than that is refused at start with a message saying so; nothing is truncated silently.
- A chassis that has no pairing row and more cages (or more copper ports) than any one UniFi model is refused as well, even when its port count fits (issue #6): for example 28 copper ports and 12 cages, which the nearest model, Enterprise 48 PoE, could only show with cages drawn as copper PoE ports. The message names those ports and points to `settings.slots`. `personas.switch.allow_medium_mismatch: true` accepts such a persona, with a note at start that those ports' types, speeds and PoE on the controller are not the real ones. Tested on a fake of that shape, not on a chassis.
- `settings.slots: "A"` (or `"A,B"`) shows only the line cards in those slots, by the letters port names start with. With exactly one card shown, the persona is chosen from that card's own part number, which is how the pairing table's "5400R zl2 (one access line card)" rows are meant. Ports of the other cards are not shown at all: their clients, neighbours and uplinks are invisible to the persona, and an uplink that sits on another card cannot be flagged.
- Cannot be presented: the whole of a chassis larger than one UniFi model; management modules, redundant power supplies and fans (the model has no place for them); a stack.
- The out-of-band management port is not a switch port: it is listed apart from the line cards (`oobm_ports`) and is never read into the layout, so it cannot be shown or chosen as an uplink; neighbours and addresses seen on it are left out (tested on a fake).
- Answered for a 5406R zl2 on KB.16.11 by the probe of 2026-12-10 (see the lab unit below): port names, no management port among the blades, each blade its own part number, API v4 served. Still unknown for other chassis: whether port names really are slot letter plus number in `system/status/switch` and equal to the ids of `ports`; whether a management module or internal ports appear among the blades; whether each blade reports its own `product_number`; which REST versions K and KB firmware serve. HPE's REST guide (28) lists the 5400R zl2 (J9821A, J9822A, J9850A, J9851A and others) but **not** the older 5400 zl (K firmware): for that chassis, that the REST API exists at all is unverified.

## Configuration

```yaml
personas:
  switch:
    unifi_model: "auto"
    uplink_ports: ["25"]          # the 2530 names its ports 1..28
sources:
  devices:
    - type: aos-s
      enabled: true
      base_url: "https://<switch>"
      api_version: "v4"           # the version Aruba's samples target; see below
      username: "<login>"
      credential_ref: "file:/run/secrets/aos-s-password"
      pinned_cert_sha256: "<fingerprint of the switch's certificate>"
      settings:
        client_insight: "true"    # "false" leaves out the MAC table and LLDP neighbours
```

Run with `lab -live-switch aos-s` or `run`.

- **Version.** Never defaulted. Which versions firmware YA/YB.16.11 serves has not been observed.
- **Login.** Any account: `username` plus the password file. Omit both only for a switch with no user configured. An operator login is enough for everything read here, according to the guide; not observed. If the switch refuses a GET for that account (401 or 403 even after a new login), the error names the path and the status. A refused required resource (`system/status/switch`, `ports`, `port-statistics`) fails the poll; a refused optional one (`system/status`, `ports/<id>/poe/stats`, `mac-table`, `lldp/remote-device`) is logged once and its data stays unknown. The old session is closed before each new login, so a refusal never uses up the switch's five sessions.
- **Transport.** HTTPS. Certificate checking is never disabled: either `ca_file`, or `pinned_cert_sha256`, which trusts exactly the one certificate with that SHA-256 fingerprint (the same pin as AOS-CX, docs/10 D-045). Get the fingerprint from the host that will run the service, then have someone with console access confirm it is the switch's own certificate before using it:

  ```sh
  openssl s_client -connect <switch>:443 </dev/null 2>/dev/null | openssl x509 -noout -fingerprint -sha256
  ```

  Not observed on a 2530: that YA/YB.16.x offers TLS 1.2 (the minimum this client accepts), and which key exchange it offers. Go's TLS client no longer offers RSA key exchange by default; if the switch has nothing else, the handshake fails before any credential is sent, and that is a finding to report, not something to work around by hand. Plain HTTP is the switch's factory default and sends the password in clear text; it is refused unless `settings.allow_http: "true"` is set, which is for an isolated lab only.
  On KB.16.11 (a lab 5406R) the CLI shows only a SHA-1 fingerprint (`show crypto pki local-certificate local-cert-web`): confirm the served certificate by its SHA-1 (`-fingerprint -sha1` on the same command), then pin its SHA-256.
- **Aruba Central.** A switch that Aruba Central manages puts its REST server in read-only mode and refuses sign-in: HTTP 405, "REST server is in read only mode since device is managed by Aruba Central" (reported by the lab for a 5406R zl2 on KB.16.11, API v4 and v7; not seen by this project's client). This connector cannot read such a switch as it stands; Central's support mode for the switch, or removing it from Central, is the way out. The connector's sign-in error says so. The same unit, while still in its management system and until it was removed from it and reloaded, answered every request, `/rest/version` included, with HTTP 401 "Configure the manager credentials and login session to access the switch." (reported by the lab, not seen by this project's client); a sign-in refused with that text is explained the same way rather than as a wrong password.
- **Authorized managers.** If the switch has an `ip authorized-managers ... access operator` entry that covers the service's address, every session from that address is held to operator level whatever the account: writes and manager-only reads (`vlans-ports`) are answered HTTP 400 with an HTML page saying "Access is unauthorized.", while the login and ordinary reads work (seen on a 2530, YA.16.11, 2026-12-09/10, docs/11). The entry has to say `access manager` for those.
- **Sessions in managed mode.** A `lab` or `run` with writes on holds two REST sessions on the switch, one for the reader and one for the writers (seen 2026-12-10); the switch allows five.
- **Sessions.** The service logs `aos-s: logged in` and `aos-s: logged out`. On YA.16.11 the switch has no command that lists REST sessions (`show rest-interface session` prints nothing); its event log records each login and logout of the account, and a session that ends on the idle timeout leaves no line (seen 2026-12-09, docs/11).
- **On the switch.** `show rest-interface` must report `REST Operational Status : Up`. Nothing is configured on the switch by this project.

## First contact with a switch

`probe-switch` reads the switch once through the connector, with no controller involved, and prints the part number, the port counts, the persona that would be chosen and one line per port: state, PoE, counters, trunk group and LACP, what was read of a transceiver (its part, and the words "serial" and "DOM" when those were read), and the VLAN membership ("?" when it was not read, which is the case for an operator login). It prints no client address, neighbour name, host name or serial number.

```sh
controller-sidecar probe-switch -config <file> -type aos-s -ack-read-only-access
```

## Models

| SKU | Model | Persona from the pairing table | Hardware run |
|---|---|---|---|
| J9773A | 2530-24G-PoE+ | USW-Pro-HD-24-PoE (`USWED72`) | none |
| J9776A | 2530-24G | USW-Pro-HD-24 (`USWED73`; the name for that code is inferred) | none |
| J9854A | 2530-24G-PoE+-2SFP+ | USW-Pro-24-PoE (`US24PRO`). Row built from a search-index excerpt of HPE's QuickSpecs (24 PoE+ ports, 195 W) and the product name (two SFP+); the document itself could not be fetched | 2026-12-09, lab, read-only: read, compared with the CLI, and adopted for 45 min. That run used the row's earlier code `USLP24P` (UniFi Switch XP 24 POE, same port layout; issue #4), and a second run adopted it as `US24PRO` for 20 min (the controller names it "USW Pro 24 PoE"). The unit confirmed 24 PoE ports + 2 cages and a 195 W budget (console) |
| any other AOS-S switch | | chosen by port count and PoE, as for any switch without a row | none |

The persona's copper ports are multi-gigabit; the speed shown is what the real port negotiated.

## Writes

**Status: run once on one real switch** (the lab J9854A, port 1, 2026-12-10, docs/11) with the operator command `cx-write -type aos-s`: port name, admin state, PoE, VLAN create and delete, tagged and untagged membership each applied, read back and reverted. **And once from the controller** (the same switch and port, 2026-12-10, docs/11): with the persona adopted on an isolated controller and `lab -cx-writes -cx-vlans -cx-writes-apply`, a port name, PoE off and on, a network for VLAN 3900, the port's native network set to it and set back, and the network's removal, each made in UniFi through its API, were each written to the switch, read back and logged; removing the name in UniFi left the switch's name empty. Adoption itself wrote nothing. Not run: admin state and tagged membership from the controller, any other model or firmware, a change made in the UniFi web interface rather than its API.

The connector offers two of the three switch write capabilities, behind `internal/writeguard` like every other write (dry run first, audit record, read-back, revert):

| Capability | Requests (Aruba's sample code and Ansible module, SOURCES 29 and 30) | Suite |
|---|---|---|
| Port name, admin state | `PUT ports/<id>` with `{"id","name"}` or `{"id","is_port_enabled"}` | `conformance.RunPortWriter` |
| PoE on or off | `PUT ports/<id>/poe`: the port's own PoE settings sent back with `is_poe_enabled` changed | `conformance.RunPortWriter` |
| VLAN create and delete, port membership | `POST vlans`, `DELETE vlans/<id>`, `POST vlans-ports`, `PUT` and `DELETE vlans-ports/<vlan>-<port>` with `POM_UNTAGGED` or `POM_TAGGED_STATIC` | `conformance.RunVLANWriter` |
| Speed, duplex | none: no documented request shape was found | not offered; `-cx-links` is refused for this connector |

Seen on the lab unit: a VLAN that does not exist reads as absent; untagging a port in a new VLAN and restoring it returns it to its original VLAN; the PoE request must not carry `allocated_power_in_watts` unless the port allocates by value. Writes need a manager login; HPE's guide also restricts reading the VLAN resources to a manager.

Scope. The guard's policy is the usual one; the connector adds:

- `settings.write_ports`: a comma list of the ports that may be written. There is no default, and writers are not built without it.
- Never written, even if listed: the ports in `personas.switch.uplink_ports`, members of a trunk group, and trunk groups themselves.
- VLANs 3900 to 3999 only; VLAN 1 never. `settings.write_vlans` ("3900" or "3900-3905") narrows that further and cannot widen it. A port can be put back on a VLAN outside that range only if it was read as a member of it (the revert).
- **Treat every write as persistent.** The connector never asks the switch to save its configuration (it sends no save request, and its transport would refuse one). Yet during the controller-driven run on the lab J9854A (YA.16.11) the switch logged "Startup configuration changed by SNMP" once per action, seven times, and the lab reads that as the switch saving its startup configuration for each REST change. The same line was logged for the applied writes of the two earlier operator-command tests and not for a test whose writes were all refused (docs/11). Whether the startup configuration really changed was not checked (the run ended with the switch as it began). So assume a change written through this connector survives a reboot, including one left behind by a run that stopped halfway; a revert is a second write, not a discarded draft.
- The write session's transport enforces the same list by itself: any other method, path, port, VLAN or body field is refused before it is sent. Firmware, reboot, the CLI resource, users, routing and spanning tree have no request shape in the code at all.

```yaml
      settings:
        write_ports: "5,6,7"
```

From the controller: `lab -live-switch aos-s -cx-writes [-cx-vlans] -ack-write-access` (a dry run unless `-cx-writes-apply`). One change by hand, with no controller: `cx-write -config <file> -type aos-s -port <port> -set <kind>=<value> -ack-write-access` (a dry run unless `-apply`; `-revert-after` restores the previous value).

### The lab 5406R zl2 (J9850A, KB.16.11): described by the lab, then probed read-only on 2026-12-10

What the switch itself answered (docs/11, 2026-12-10): port names are slot letter plus number and equal the ids of `ports`; no management port appears among the blades; each blade reports its own `product_number` and `slot_id`, and an empty slot is a blade with only `slot_id`; `is_poe_supported` is **absent at the top level and given per blade**; ports carry `poe_status`; an up 10G port reports `oper_mode` `OM_10_GIG_FD`; the 10GBASE-T card's ports have `sub_type` `10GbE-T` and `is_smartrate: true` (their rates are not parsed, so their capable speed is unknown to the reader). The rest of this section was written before the probe and its persona choices were confirmed by it.

Cards: A = J9993A, B = J9995A, C = J9990A; 40 ports. What each card is comes from the pairing table's rows, which cite HPE's documents: J9993A eight 1/10G SFP+ cages; J9995A eight 10G RJ-45 PoE+ ports (the table calls the card "8-port Smart Rate v3 zl2"; the lab unit's `show modules` calls it "8-port 10GBASE-T PoE+"; HPE's page for it could not be fetched during this work, so which lower rates it negotiates is not stated here); J9990A twenty gigabit PoE+ copper ports and four 1/10G SFP+ cages. That makes 28 copper ports and 12 cages.

- **Whole chassis: no honest persona exists.** No UniFi model in the controller database has both 28 copper ports and 12 cages. The chassis part number has no pairing row, and none is proposed. Capability matching picks the Enterprise 48 PoE (`US648P`, 48 copper + 4 cages) and puts eight SFP+ cages on copper PoE slots; it says so in its notes, but the panel would show cages as copper ports. Not recommended.
- **One card at a time (`settings.slots`) is honest**, using rows the table already has:

| `slots` | Card | Persona | What it shows on this unit | What it hides |
|---|---|---|---|---|
| `B` | J9995A | USW-Pro-XG-8-PoE (`USWED76`: 8 PoE copper + 2 SFP+; the controller calls it "USW Pro XG 8 PoE") | the AP on B1: link, speed, PoE delivery, its address and LLDP row | the uplink (A8), so `uplink_ports` must be empty and no uplink is flagged |
| `A` | J9993A | USW-Aggregation (`USL8A`: 8 SFP+) | the uplink A8 and its LLDP neighbour | everything else |
| `C` | J9990A | USW-Pro-HD-24-PoE (`USWED72`: 24 PoE copper + 4 SFP+, name unconfirmed) | twenty copper ports and four cages, all down; the lab's trunk Trk1 (LACP, both members down) on cages C23 and C24 | the AP and the uplink |

Seen when cards B and A were adopted (docs/11, 2026-12-10), and to expect of a single card:

- The persona has the UniFi model's ports, not the card's: card B's persona shows ten ports, its eight plus the model's two SFP+ cages, which carry no state.
- A card that does not hold the switch's uplink has no uplink in the controller, so it sits in the topology with nothing upstream. Card A, which holds it, shows the uplink with its LLDP source.
- The PoE budget is the whole chassis's (873 W here), not the card's share (443 W for card B on the console), which this connector cannot read. It is shown only when the card has PoE ports.
- No CPU figure (see the SNMP section). PoE class was not reported in that run; it is read since (not yet run on a switch).

The persona's copper ports are multi-gigabit in all three; the speed shown is what the real port negotiated. If the blades do not report their own part numbers, a single card is matched by port count and PoE instead of by its row.

