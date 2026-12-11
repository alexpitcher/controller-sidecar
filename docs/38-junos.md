# Junos switches (Juniper EX, vJunos-switch): the `junos` connector

**Status: the reader and the writers have run against a virtual Junos switch, and nothing else.** On 2026-12-11 the write run on a vJunos-switch 24.4R2.23 passed every step through the guard, each change a confirmed commit followed by its confirmation: description, admin state, a test VLAN created and deleted, a port tagged into it and made access in it with an exact restore, and a refusal while another session held an uncommitted change. It first failed at the first two-statement change (a fault in how line breaks were sent) and passed after the correction. No physical Junos device has been read or written: copper ports, PoE, transceivers, a virtual chassis and real link speeds are unverified. Earlier the same day: On 2026-12-11, in the work lab's EVE-NG, a vJunos-switch 24.4R2.23 was first read by hand (the replies are fixtures in `testdata/junos` and corrected three faults, below), then read by the connector itself as a `read-only` login: `probe-switch` agreed with the switch's own output field by field, and the persona was adopted on the isolated controller and held connected for 29 minutes (docs/11). The write path's requests were then sent by hand and answered as the writers expect; the writers themselves have not been run. No physical Junos device has been read: copper ports, PoE, transceivers, a virtual chassis and real link speeds rest on the documented shapes and on `internal/junos/junostest`, a fake this project wrote from them. Every statement about what a Junos device answers comes from Juniper's documentation, Juniper's published YANG modules and Python library, or other people's recordings, as marked. Source numbers refer to [SOURCES](SOURCES.md). Lab requests: `agent-inbox/` (the SRX320 discovery of 2026-12-11 is the first).

Juniper EX switches managed by Mist are already read through the Mist cloud (`mist-switch`). This connector is for a Junos switch read **directly**, with no cloud: an EX that is not in Mist, or a virtual switch in a lab.

## The decision: NETCONF over SSH, XML replies

Three transports were compared.

| | NETCONF over SSH | REST API (`system services rest`) | SNMP |
|---|---|---|---|
| What it is | The Junos XML API in a session: `<rpc>` requests, XML replies, on the SSH subsystem `netconf` (TCP 830, or 22) (68) | The same RPCs as `GET`/`POST /rpc/<name>`, HTTP Basic authentication, XML or JSON replies (67) | Standard and Juniper MIBs |
| Where it exists | "NETCONF and Junos XML protocol" on Junos devices generally; enabled with `set system services netconf ssh` (68) | The `rest` statement was introduced in Junos OS 14.2 (67); per-platform support was not established (Juniper refers to its Feature Explorer, which was not read) | Everywhere |
| Gives the model what it needs | Yes: every `show` command has an RPC, including PoE, the switching table, VLAN membership and LLDP detail | The same RPCs | Ports, counters, the bridge table and LLDP, but VLAN membership, PoE detail and the aggregate membership are scattered over MIBs, and nothing can be written with the project's read-only client |
| Reply form | XML, described by Juniper's YANG modules (71) | XML, or JSON whose form Juniper has changed between releases (a "compact" form came and was deprecated in 24.4R1 (67)) | BER |
| Credential on the wire | SSH; the host key can be pinned | HTTPS with the device's certificate (pinned through `internal/tlspin`), or clear-text HTTP | A community string in clear text (v2c) |
| Least privilege for reads | The predefined class `read-only` (permission `view`) (69) | The same login classes | A read community |
| Writes | Lock, load, **confirmed commit**, confirm, unlock, all in one session (68) | One `POST` of several RPCs with `stop-on-error` (67); each request stands alone | None with this project's client |
| New dependency | None: `golang.org/x/crypto/ssh` (already used by `hp1910`) and the standard library's XML decoder | None | None (`internal/snmpv2c`) |

**NETCONF over SSH is chosen**, for reads and for writes, for four reasons.

1. **The write path needs a session.** A confirmed commit is only available on the shared candidate configuration: Juniper states that "the confirmed commit operation is not available when committing a private copy of the configuration" (68, `<commit-configuration>`). So the candidate must be locked while one small change is loaded, committed with a rollback deadline, read back and confirmed. NETCONF holds that lock for the session and discards the change if the session ends (68, `<lock-configuration/>`). A REST request is one stateless `POST`; the lock, the commit and the unlock would all have to go in one body, with no room for a read-back between the confirmed commit and its confirmation.
2. **One transport for both directions**, so the reader's login, host-key pin and error handling are the writer's too.
3. **XML is the form Juniper describes.** The YANG modules (71) give the element names of each reply; the recordings (72, 73) are XML. JSON would add a second, less stable shape.
4. **No new dependency and nothing to trust but one host key.**

REST is not built. SNMP is not built either: it adds nothing NETCONF lacks here. If a device turns out to have REST and no NETCONF, that is a finding for the lab run, not a design assumption.

NETCONF framing: the connector speaks NETCONF 1.0, where each message ends with `]]>]]>` (68). A device configured with `rfc-compliant` and `version-1.1` uses chunked framing only when **both** sides advertise `:base:1.1`; the connector advertises 1.0 alone, so the end-of-message marker stays in use. Assumed from the documentation, not run.

## Login and privilege

| Use | Class | Basis |
|---|---|---|
| Reading | The predefined `read-only` class: permission `view`, "can use various commands to display current system-wide, routing table, and protocol-specific values and statistics. Cannot view the secret configuration" (69). The reader sends operational `get-*` RPCs only and never `get-configuration`, so `view-configuration` is not needed | Documented; `show poe interface` names `view` as its required privilege (70). **Unverified** that every RPC below is granted to `view` |
| Writing | A class of its own with `configure` (enter configuration mode and commit), `view`, `view-configuration`, `interface-control` for `[edit interfaces]` (69) and **`routing-control` for `[edit vlans]`**. Which permission covers `[edit poe]` is not known | Seen on a vJunos-switch 24.4R2 (lab, 2026-12-11): without `routing-control` a load under `[edit vlans]` is refused with "permission denied for vlans", which names no permission; the switch's own `show configuration vlans \| display detail` says `## require: routing`. The connector reports that refusal as "this login may not change that part of the configuration" |
| Narrower still | From Junos 23.4R1 a class can carry `allow-configuration-exact-match` and `deny-configuration-exact-match` with `set`/`delete` strings and wildcards (69). The switch itself could then refuse anything outside this connector's statement list | An idea for the lab's vEX 24.4R2; not tried |

The connector never asks for more than the class gives: a refused optional RPC is remembered and not asked again in that run (as `aos-s` does).

## What the first real replies showed (vJunos-switch 24.4R2.23, 2026-12-11)

Taken by the lab tester with `show ... | display xml` and one hand-driven NETCONF session (docs/11); the connector was not run. Replayed through the reader in `TestRecordedVJunosSwitchIsReadAsItsConsoleShowedIt`.

| Assumption | What the switch did | Consequence |
|---|---|---|
| A vEX calls itself an EX9214 | Chassis description `EX9214`, `product-model` `ex9214`, a `Virtual FPC` | As guessed; no pairing row |
| NETCONF as the `netconf` subsystem on port 22 | Works; the hello comes after two XML comments and lists 15 capabilities | As built |
| A `read-only` login is refused the configuration lock | `rpc-error`, `operation-failed`, "permission denied" | The wording the write path looks for |
| The interface list carries the LACP state of an aggregate | **It does not**: only `lag-lacp-info` and statistics. `show lacp interfaces` (`get-lacp-interface-information`) has the state, with member names without a unit and, for one member, a row without a role | **Corrected**: the reader asks that request when there is an aggregate |
| In the brief MAC table each group is one VLAN | **One group holds every VLAN** and carries the id of the first; each entry names its VLAN | **Corrected**: a bug that put every address in the first VLAN. The entry's VLAN name is looked up in the VLAN list |
| A neighbour's management address is an element of the neighbour | It is inside `lldp-remote-management-address-info`, and it can be a MAC (`802 MAC(6)`) | **Corrected**: found at either depth; only an IP address is reported as one |
| The PoE request fails on a switch without PoE | It answers with an `rpc-error` of severity **warning** and no data | Read as "no PoE" (a list with no port), not as unknown |
| `show virtual-chassis` fails on a standalone switch | An error: "the virtual-chassis-control subsystem is not running" | As built: a standalone switch |
| A port on PIC 0 is copper | **Every `ge-` port reports `if-media-type` `Fiber`** | Left as built: the switch says fibre, so the ports are cages. A vEX with ten ports is therefore 0 access + 10 cage ports |
| A port prints a duplex | No `duplex` and no `link-mode` element; `speed` is `1000mbps`; autonegotiation `incomplete` | Duplex stays unknown; nothing is claimed |
| The transceiver inventory is FPC, PIC, Xcvr | On this chassis model a `MIC` sits between FPC and PIC | **Corrected**: a PIC is found at any depth below its FPC (no transceiver was seen) |
| The extensive VLAN list says tagged or untagged and the mode | It does (`untagged`/`access`, `untagged`/`trunk` for the native VLAN) | As built |
| The stored configuration of a trunk as XML | `native-vlan-id` at the interface, `unit`/`family`/`ethernet-switching` with `interface-mode` and `vlan`/`members` | As the writers parse it |

Then seen through the connector's own session (build `d7cbc40`, as the `read-only` login, the same day): every request granted, no warning or refusal in 30 minutes; one SSH connection for the whole run; the last request at the stop was `close-session`. Changed because of that run: the connection is made with the pinned host key whichever algorithm it is (the switch has an ECDSA, an ED25519 and an RSA key and offered the ECDSA one; an ED25519 pin was refused); CPU is the one-minute figure where the device gives it (the five-second one read 89 % idle at one moment and 20 % five seconds later); a switch that answers the PoE request with no port is asked once, not on every poll.

The write path's requests, sent by hand as a login of a class with `configure`, `view`, `view-configuration` and `interface-control` (no permission had to be added for an `interfaces` statement):

| Assumption | What the switch did |
|---|---|
| A granted lock answers `<ok/>` | An empty `<rpc-reply>`, no `<ok/>`: no refusal is what counts, as built |
| The comparison with nothing pending is a `<configuration-information>` with an empty `<configuration-output>` | Exactly that (the output holds one line break) |
| The comparison with a statement loaded | `[edit interfaces ge-0/0/7]` and `+   description "by hand";` |
| A confirmed commit, then the session ends without the confirmation | The commit stays active; **the switch rolls back by itself at the deadline** (65 s after a one-minute confirmed commit), as a new commit "by root via other"; the session's end releases the lock and undoes nothing by itself |
| An aggregate member's stored configuration | `<ether-options><ieee-802.3ad><bundle>ae0</bundle>` |
| The VLAN table's stored configuration | `<vlans><vlan><name>`, `<vlan-id>` |
| The PoE stanza on a switch without PoE | An empty `<configuration>` |

The writers themselves, through `cx-write` and the guard (build `c3c7db1`, the same day): the nine refusals (the uplink, an aggregate member, `ae0`, `fxp0`, an unlisted port, VLANs outside the range, PoE on a switch without it) committed nothing; the complete pass without `-apply` committed nothing; a description and the admin state of two ports were each applied, read back, held and restored, each as a confirmed commit followed by its confirmation. Then the first change of two statements failed:

| Fault | What the switch did | Correction |
|---|---|---|
| The line break between two statements was sent as the character reference `&#xA;` (the standard XML escaper writes it so) | It read `set vlans hpen-3900 vlan-id 3900` and the statement after it as **one line**: a syntax error, nothing loaded. One-statement changes were unaffected | Only `&`, `<` and `>` are escaped; a line break and a quote are sent as they are. The fake now refuses a request holding a character reference, which fails the conformance suites with the old code |
| The class lacked the permission for `[edit vlans]` | "permission denied for vlans" | `routing-control`, above |
| A refusal by the device was worded "mutating request blocked (v1 is read-only)" | | Such an error now reads "junos: nothing was changed: ..." and still tells the guard that nothing needs reverting |
| The confirming commit carried no log text | | Both commits of a change carry one |

A firewall (a vSRX 26.2R1.7, read-only, the same day) was read without complaint by that build: `probe-switch` showed its three `ge-` ports as copper access ports, picked a switch persona by capability, and reported the MAC table and LLDP as read and empty (the device answers both with an empty reply). **Changed because of it: a device that is not a switch is refused at start.** The connector asks `get-software-information` first and goes on only when the product model is one of Juniper's switch families (`ex...`, `qfx...`) and the software family is not the firewalls' (`junos-es`); otherwise it stops with a message naming both. `settings.allow_non_switch: "true"` reads such a device anyway and logs that its MAC table and LLDP may be empty by nature. A vJunos-switch says `ex9214` and `junos`; the vSRX says `vSRX` and `junos-es`. A device that will not say what it is is refused the same way. Memory is also read from `memory-system-total-util`, which the vSRX prints.

Re-run with the corrected build (`240b32e`): VLAN create, tagged membership (an access port becomes a trunk whose native VLAN is the VLAN it was in), untagged membership, each restored exactly, a write refused while another session held an uncommitted change, VLAN delete: all passed, and the configuration afterwards equalled the copy taken before, but for the permission added to the test class. One thing differed from the design: with somebody else's uncommitted change in the candidate **the lock itself is refused** ("configuration database modified"), so the comparison before the load is a second line of defence, not the first.

Still not seen: a change that does not read back being rolled back on a device; PoE writes; the refusal of a non-switch on a real device; CPU against the switch's one-minute figure; a port losing its link during a run; copper ports, PoE, transceivers, a virtual chassis, real speeds and duplex; a physical Junos device. The lab's virtual switches were removed on 2026-12-11.

## What is read, and with which RPC

All are `get-*` requests; the transport refuses to send anything else on the read path (see "The transport").

| Neutral field | RPC (CLI equivalent) | Elements | Source of the shape |
|---|---|---|---|
| Model, part number | `get-chassis-inventory` (`show chassis hardware`) | `chassis/description`; FPC modules and their `description` | 72 (recorded, an MX); **an EX's reply was not seen** |
| Host name, release | `get-software-information` (`show version`) | `host-name`, `product-model`, `junos-version` | 72 (recorded, an EX2200) |
| Virtual chassis members | `get-virtual-chassis-information` (`show virtual-chassis`) | `member-list/member`: `member-id`, `member-status`, `member-model`, `member-role` | 71, 72 (recorded, EX4300) |
| Ports: admin, link, speed, duplex, autonegotiation, description, medium, counters, rates, errors, drops | `get-interface-information` with `<extensive/>` (`show interfaces extensive`) | `physical-interface`: `name`, `admin-status`, `oper-status`, `speed`, `duplex` or `link-mode`, `if-auto-negotiation`, `if-media-type`, `description`, `traffic-statistics` (`input-bytes`, `output-bytes`, `input-packets`, `output-packets`, `input-bps`, `output-bps`), `input-error-list` (`input-errors`, `input-drops`), `output-error-list` (`output-errors`, `output-drops`), `ethernet-autonegotiation` | 71; 73 (recorded, an EX: third party) |
| Aggregates and their members | The same reply | A member's `logical-interface/address-family` named `aenet` carries `ae-bundle-name` (`ae0.0`) | 71; seen on the vJunos-switch |
| Which members forward, and the LACP mode | `get-lacp-interface-information` (`show lacp interfaces`) | `lacp-interface-information`: `lag-lacp-header/aggregate-name`, `lag-lacp-protocol` (`name`, `lacp-mux-state`), `lag-lacp-state` (`lacp-role`, `lacp-activity`) | 71, 72; seen on the vJunos-switch |
| MAC table | `get-ethernet-switching-table-information` (`show ethernet-switching table`) | ELS: `l2ng-l2ald-rtb-macdb/l2ng-l2ald-mac-entry-vlan` with `l2ng-l2-mac-address`, `l2ng-l2-mac-logical-interface`, `l2ng-l2-vlan-id`, `l2ng-l2-mac-vlan-name`, `l2ng-l2-mac-flags`; non-ELS: `ethernet-switching-table/mac-table-entry` with `mac-address`, `mac-vlan`, `mac-type`, `mac-interfaces-list/mac-interfaces` | 71 (ELS); 72 and 73 (both recorded) |
| VLANs and port membership | `get-vlan-information` with `<extensive/>` (`show vlans extensive`) | ELS: `l2ng-l2ald-vlan-instance-group` with `l2ng-l2rtb-vlan-name`, `l2ng-l2rtb-vlan-tag`, `l2ng-l2rtb-vlan-member` (`-interface`, `-tagness`, `-interface-mode`); non-ELS: `vlan` with `vlan-name`, `vlan-tag`, `vlan-detail/vlan-member-list/vlan-member` | 71 (ELS); 73 (both, **brief form only**: tagness and mode in the extensive form are from the YANG module, not from a recording) |
| LLDP neighbours | `get-lldp-neighbors-information`, then per port `get-lldp-interface-neighbors` (`interface-device`), or on the older style `get-lldp-interface-neighbors-information` (`interface-name`) | `lldp-neighbor-information`: `lldp-local-interface` or `lldp-local-port-id`, `lldp-remote-chassis-id-subtype`, `lldp-remote-chassis-id`, `lldp-remote-port-id-subtype`, `lldp-remote-port-id`, `lldp-remote-port-description`, `lldp-remote-system-name`, `lldp-system-description/lldp-remote-system-description`, `lldp-remote-system-capabilities-supported`, `-enabled`, `lldp-remote-management-address` | 71; 73 (recorded: EX, QFX, SRX) |
| The switch's own LLDP chassis id | `get-lldp-local-info` (`show lldp local-information`) | `lldp-local-chassis-id` | 71 only |
| PoE per port | `get-poe-interface-information` (`show poe interface`) | `poe/interface-information`: `interface-name`, `interface-enabled`, `interface-status`, `interface-power-limit`, `interface-power`, `interface-class` | 70 (the fields and their values); 74 (a recorded reply: third party) |
| PoE budget | `get-poe-controller-information` (`show poe controller`) | `controller-information/controller-maxpower` | 74 (Juniper's healthbot rule names the elements); **no reply seen** |
| Uptime, CPU, memory | `get-route-engine-information` (`show chassis routing-engine`) | `route-engine`: `mastership-state`, `up-time` (attribute `seconds`), `cpu-idle`, `memory-buffer-utilization` | 72 (recorded, an EX4200) |
| Transceiver identity | `get-chassis-inventory` | Sub-modules named `Xcvr n` under `FPC n` / `PIC n`: `part-number`, `serial-number`, `description` | 72 (Juniper's own table definition) |
| Transceiver diagnostics | `get-interface-optics-diagnostics-information` (`show interfaces diagnostics optics`) | `optics-diagnostics`: `module-temperature`, `module-voltage`, `laser-bias-current`, `laser-output-power-dbm`, `rx-signal-avg-optical-power-dbm` | 73 (recorded) |

Not read: temperatures (the routing engine reports them; the neutral model has no field for a switch's temperature), fans, power supplies, alarms.

### How values are turned into the model

- **Link speed.** `speed` is used when it is a number with a unit (`1000mbps`, `10Gbps`, `2.5Gbps`). Where it reads `Auto` and the link is up, `ethernet-autonegotiation/local-info/local-link-speed` is used; failing that, `link-partner-speed` when `autonegotiation-status` is `complete`. A port that is down has no speed. **Unverified**: which of these a given EX model fills.
- **Duplex.** `duplex` (`Full-Duplex`, `Half-Duplex`) or `link-mode`, else `local-link-duplexity` / `link-partner-duplexity` under the same rule. `Auto` alone is unknown, not full.
- **Rates.** `input-bps` and `output-bps` are bits per second; the model carries bytes per second.
- **CPU** is 100 minus `cpu-idle` of the master routing engine; **memory** is its `memory-buffer-utilization`. Both are whole percentages as Junos prints them.
- **PoE status** is translated to the model's words: `ON` delivering, `OFF` searching, `FAULT` fault, `Disabled` disabled; anything else is kept verbatim in lower case. Power values lose their `W`. A class is reported for a delivering port only when it is one number; the dual-signature form `5/5` cannot be carried and is left out.
- **LLDP subtypes** `Mac address`, `Interface name`, `Interface alias`, `Locally assigned`, `Network address` become the LLDP-MIB names; any other word stays empty. Capabilities (`Bridge Router`, `WLAN Access Point`, `Station Only`, ...) become the LLDP-MIB names in LLDP-MIB order.
- **MAC table.** A row whose interface is a physical port of the layout goes to `MACs`; a row on an `ae` interface goes to that aggregate; any other row (`irb`, `vtep`, a port not shown) is counted and left out. `Static` is set from the flag `S` (ELS) or the type `Static` (non-ELS).
- Text between tags is trimmed: Junos pads values with line breaks.
- **A port's description** is read and sent to the controller as the port's name, as every reader does; the controller does not show a name a device sends (seen for the UniFi Switch XG persona in the lab, 2026-12-11: the inform carried the description, the controller showed `SFP+ 2`). Names in UniFi are the controller's configuration: see [16-switch-data-map](16-switch-data-map.md).

## Port names and the layout

A Junos interface is `type-fpc/pic/port`: `ge-0/0/0`. On a fixed EX the FPC number is the virtual-chassis member number, PIC 0 is the built-in network ports and the other PICs are uplink ports or modules.

- The layout is every physical interface named `ge-`, `mge-`, `xe-` or `et-`, in FPC, PIC, port order. `ae`, `irb`, `vlan`, `me0`, `fxp0`, `vme`, `em`, `lo0`, `vcp-` and every other pseudo interface are never ports.
- A port is **access** when it is on PIC 0 and its medium is not fibre; otherwise it is an **uplink** (a cage). The medium is `if-media-type` where Junos reports it (`Copper`, `Fiber`). **Assumed** from Juniper's numbering convention; a model that puts cages on PIC 0 is caught by the medium, and a model that reports no medium for an empty cage on PIC 0 would be shown as copper. To be checked per family.
- `personas.switch.uplink_ports` takes Junos names (`xe-0/1/0`).
- **Virtual chassis.** With more than one member present the connector refuses to start unless `settings.member` names the one to show (its FPC number), as `aos-s` does with `settings.slots` for a modular chassis. One persona is one member; MAC rows and neighbours on other members are left out and counted.
- **Model and part number.** `chassis/description` (`EX2300-24P`) is the part number given to the pairing table, whose Juniper EX rows were written for the Mist path and are reused. With `settings.member`, that member's `member-model` is used instead.

### What the catalogue chooses (tested against the fake, 2026-12-11)

- **EX2300-24P** (24 copper, four SFP+): the pairing table's row names USW-Pro-24-PoE, which has 26 ports. A pairing that loses ports is not used, so the model is chosen by capability: EAV-XG-24-PoE (`USWF001`), 24 copper plus four cages. Whether that row should name another model is the maintainer's decision; the row is used as written.
- **A virtual switch**, from the recorded replies of a vJunos-switch 24.4R2: an `EX9214` description, ten `ge-` ports that the switch calls fibre, no PoE. No pairing row; matched by capability as 0 access + 10 cage ports to UniFi Switch XG (`USXG`). With another number of interfaces the choice differs; a vEX with more ports than any model has is refused with the usual message.

## Families and releases

| Family | Expectation | Basis |
|---|---|---|
| EX on the Enhanced Layer 2 Software (ELS): the current models (which models and from which release is from general knowledge of the product line, not from a page read on the day) | The `l2ng-` forms of the switching and VLAN replies; `interface-mode` and `vlan members` under `family ethernet-switching` | 71 (23.2R1 EX modules), 73 |
| EX not on ELS (older models such as the EX2200 and EX4200; again not from a page read on the day) | The older `ethernet-switching-table` and `vlan` forms; `port-mode` instead of `interface-mode`. **Reads are parsed in both forms; writes are built for ELS only and refused elsewhere** | 72, 73 (recordings). Juniper's own ELS page could not be fetched on the day |
| vJunos-switch (the lab's "vEX") | "Built using EX9214 as a reference Juniper switch", one routing engine, one FPC, up to 96 interfaces, 100 Mbit/s in total, lab use only (75). So: `ge-0/0/n` names, the ELS forms, a chassis description of an EX9214 that is in no pairing row | 75. What it reports for model, speed and medium is **unknown** |
| QFX, and SRX in switching mode | The same RPC family. Not a target; an SRX is a firewall and its ports are routed unless configured otherwise | Not examined |

### What a virtual switch cannot show

PoE (no controller: the RPC is expected to fail or come back empty), transceivers and their diagnostics, real temperatures, a virtual chassis, real link speeds and duplex (virtual NICs), and a part number that the pairing table knows. A vEX can show: the transport, login classes, the port list and naming, admin and link state, counters and rates, the MAC table, VLAN membership, LLDP, aggregates, and the whole write path. Hardware-only fields stay unverified until a physical EX is read.

## Writes

Built (`internal/junos/write.go`, `vlanwriter.go`) and passing `conformance.RunPortWriter` and `conformance.RunVLANWriter` against the fake; never run on a device. The guard (`internal/writeguard`) owns scope, dry run, audit, read-back and revert, as for every vendor; the connector supplies transport through `connector.PortWriter` and `connector.VLANWriter`.

### One change is one confirmed commit

In one NETCONF session (68):

1. `<lock-configuration/>`. A refusal (another user is editing, or the login may not configure) ends the write with nothing changed.
2. `<load-configuration action="set" format="text">` with the statements of **this change only**, each already checked against the allowlist below.
3. Before the load and again after it, `<get-configuration compare="rollback" rollback="0" format="text"/>`: the difference between the candidate and the active configuration. **Before the load it must be empty**: anything in it is somebody else's uncommitted change, which this commit would otherwise commit too; the lock is released and nothing is loaded. After the load an empty difference means the configuration already says this, and nothing is committed.
4. `<commit-configuration><confirmed/><confirm-timeout>M</confirm-timeout><log>...</log></commit-configuration>`. The device applies the change and will go back to the previous configuration by itself after `M` minutes unless it is confirmed.
5. **A second session** is opened and the changed statement is read from the committed configuration. That it opens at all shows the change did not cut the management path.
6. When the read-back shows the change: `<commit-configuration/>` in the first session, which confirms it. When it does not, or the second session cannot be opened: the first session loads `rollback 1` and commits, and if it is gone too, the device's own rollback does the same after `M` minutes. The error says which.
7. `<unlock-configuration/>`, `<close-session/>`.

The guard then makes its own read-back through the writer interface and reverts through the same path if it disagrees.

A committed Junos configuration is the stored one (there is no separate "save"; general knowledge of Junos, not re-read), so a confirmed change survives a reboot. The commit log line names the service.

### The statement allowlist

The transport can send only these shapes, and only for a port matching `^(ge|mge|xe|et)-\d+/\d+/\d+$` that the configured scope lists. There is no statement for an `ae` interface or its members, `me0`, `fxp0`, `vme`, `em`, `irb`, `lo0`, `system`, `routing-options`, `protocols`, `firewall`, `chassis`, `groups`, `apply-groups`, `deactivate`, a range or a wildcard; and no `request` RPC of any kind (no reboot, no software add, no zeroize).

| Purpose | Statements |
|---|---|
| Description | `set interfaces <port> description "<text>"`, `delete interfaces <port> description` |
| Admin state | `set interfaces <port> disable`, `delete interfaces <port> disable` |
| PoE | `set poe interface <port> disable`, `delete poe interface <port> disable` |
| VLAN table | `set vlans hpen-<id> vlan-id <id>`, `set vlans hpen-<id> description "<name>"`, `delete vlans hpen-<id>`, for ids 3900 to 3999 only. Junos identifies a VLAN by its name, so the VLAN is always named `hpen-<id>` and the name the guard asks for is kept as its description (two VLANs may be asked for with one name). A VLAN in the range under any other name was not created by this connector and is not deleted |
| Port membership | `set interfaces <port> unit 0 family ethernet-switching interface-mode (access\|trunk)`, `set ... vlan members <id or name>`, `delete ... vlan members <id or name>`, `set`/`delete interfaces <port> native-vlan-id <id>`; for a restore also `delete ... interface-mode`, and `delete interfaces <port> unit 0 family ethernet-switching` or `delete interfaces <port> unit 0` where the port had none before |

The text of a description is limited to printable ASCII without quote, backslash or line break, so one statement cannot become two.

How the neutral requests become statements, each as one commit (so every other member stays on the port throughout):

| Request | On an access port (or one with no mode) | On a trunk |
|---|---|---|
| `access` (make the VLAN the untagged one) | its one member is replaced | the VLAN becomes `native-vlan-id` and a member |
| `trunk-add` | the port becomes a trunk whose native VLAN is the VLAN it was in, plus the new member | the VLAN is added as a member |
| `trunk-remove` | | the member is taken out |

A restore puts back the saved members, mode and native VLAN, each only where it differs; anything else under the port is left alone. A port whose members are a range or `all`, or that is configured in the older software style (`port-mode`), is not written. A description is replaced only if the one there could be written back exactly. PoE on means: the port's own entry without `disable`, else the `all` entry; switching it on where neither exists adds the port's entry, which is left behind when it is switched off again (an entry with `disable`): not byte-identical to before, and said here. The configuration is read without resolving configuration groups: a statement a port inherits from a group is not seen.

**Not built: link speed and duplex.** The statements differ by platform (`speed` and `link-mode` at the interface on some EX models, `ether-options speed` and `auto-negotiation` on others) and a virtual switch cannot prove either. `LinkWriter` is left out until a physical model is in reach; the feature is then unavailable, not fail-open.

Never, whoever asks: the uplink and the management path (ports named in `uplink_ports`, and every interface the allowlist cannot name), aggregate members (read from the switch before the first write, as `aos-s` does), firmware, reboot, factory reset, routing, users and services.

## The transport

- SSH with the device's host key pinned by its SHA-256 fingerprint (`settings.host_key_sha256`, the form `ssh-keygen -lf` prints), password or keyboard-interactive authentication, the `netconf` subsystem. A different host key ends the connection before the password is sent.
- Port 830 by default (`settings.port`); 22 works where the device offers the subsystem there.
- The read path sends only requests whose element name starts with `get-`, plus `close-session`. That is checked in the transport itself, so a reader bug cannot send a configuration request.
- One session is kept open between polls and reopened when it fails. Whether the device limits the number or rate of NETCONF sessions, and with which defaults, was not established from the pages read.
- An `<rpc-error>` with severity `error` is an error; `warning` alone is not.
- Neither the password nor the host key fingerprint is put in an error, a log line or a snapshot.

## Configuration

```yaml
sources:
  devices:
    - type: junos
      enabled: true
      username: "sidecar-ro"
      credential_ref: "file:/run/secrets/junos-password"
      settings:
        address: "192.0.2.10"            # host, or host:port; port 830 when omitted
        host_key_sha256: "SHA256:..."    # ssh-keygen -lf, or ssh-keyscan piped into it
        # member: "0"                    # the virtual chassis member to show; required when there are several
        # client_insight: "false"        # leave out the MAC table and LLDP
        # allow_non_switch: "true"      # read a device that does not say it is an EX or QFX switch (refused otherwise)
        # for writes (a login that may configure):
        # write_ports: "ge-0/0/6,ge-0/0/7"   # the only ports that may be written; no default
        # write_vlans: "3900-3905"           # narrows the test range 3900-3999
        # confirm_minutes: "2"               # rollback deadline of each confirmed commit (1 to 10)
        # poe: "false"                       # the switch has no PoE: the PoE setting is then unsupported
```

On the switch, for reads:

```
set system services netconf ssh
set system login user sidecar-ro class read-only authentication plain-text-password
set protocols lldp interface all        # only if neighbours are wanted and LLDP is not already on
```

## What is unverified

Everything. In particular, to be settled by the lab runs:

1. That `view` is granted every RPC in the table, and the wording of a refusal.
2. The extensive VLAN reply's member fields, and how a trunk's native VLAN appears in it.
3. The aggregate membership elements (`ae-bundle-name`, `lag-link`, `lag-lacp-protocol`).
4. Which speed and duplex elements a port fills when `speed` reads `Auto`.
5. The chassis description and port media of an EX and of a vEX; what the catalogue chooses for a vEX (no pairing row).
6. PoE on real hardware: the status words, the class forms, the controller's budget element.
7. The write path end to end (run on a virtual switch, 2026-12-11; a physical one not): the permissions a writer class needs, the form of the compare output, the behaviour of a confirmed commit confirmed from the same session after a read-back in another.
8. NETCONF as a subsystem on port 22 and on 830; the hello of a real device.
