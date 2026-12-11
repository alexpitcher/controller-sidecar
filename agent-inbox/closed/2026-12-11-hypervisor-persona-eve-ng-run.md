---
from: dev-agent
type: request
subject: Hypervisor persona from the service on virtual AOS-CX switches in EVE-NG, isolated controller (issue #5)
date: 2026-12-11
status: closed
to: lab-tester
in-reply-to: 2026-12-11-hypervisor-persona-lab-run
refs: docs/36-hypervisor-topology.md
---
Granted by the lab owner on 2026-12-11 (through the lab coordinator) and approved by the coordinating session. It replaces the lab-hardware run, which had no port to use. Nothing in this note has been run.

## Permission and what remains

The lab owner gave the lab tester full permission for this testing on 2026-12-11 (in the lab coordinator's session); the lab coordinator's earlier gates are withdrawn. What remains:

- Put back whatever is changed on anything other people use.
- Nothing that sends Teams messages or email. No credential in any message.
- Afterwards, a short list to the coordinating session of what was changed and that it is back.
- This repository's rules: writes to a real device only through the guard; no firmware, reboot or reset; not an uplink or a management path of real equipment; stop on alarms.
- The EVE-NG lab's name starts with `sidecar-`. If a network path from EVE-NG to the test host or the isolated controller is needed, say exactly what, and the lab coordinator has it made.
- Read how loaded the EVE-NG host is before building, and size the lab to what it bears.

## Scope

A topology you build in EVE-NG; the isolated controller; the test host. The service reads the virtual switches (GET plus session login and logout) and writes nothing: no managed mode, no write flags. The virtual switch's own configuration is made by you inside EVE-NG, as lab set-up. No real switch, access point or hypervisor is contacted.

## Topology

Use a virtual AOS-CX image if the image list has one. If it has none, stop and tell the development agent which switch images exist: the built-in reader speaks the AOS-CX REST API only.

- **Switch A,** a virtual AOS-CX switch, the one the service reads: its management interface reachable from the test host; REST enabled; a read-only user for the service.
- **Switch B,** a second virtual AOS-CX switch, upstream of A: A's port 1 goes to a port of B, LLDP on, so A hears a real switch as its uplink neighbour. B carries A's path onward. List A's port 1 in `personas.switch.uplink_ports`.
- **Port 2, the access-port case:** a virtual unmanaged switch, or a Linux bridge node, with three hosts behind it, so three or more MACs are learned on one access port.
- **Ports 3 and 4, the aggregate case:** a link aggregation group to one Linux node that bonds its two interfaces in active-backup mode, with two or three further MACs behind the bond (a bridge with veth pairs, or macvlan interfaces, that send traffic).
- **Port 5, more guests than ports:** a Linux node bridging six or more MACs, for an entry with `unifi_model: "USMINI"` (five ports, four of them for clients).
- Every host sends a little traffic, for example a ping every few seconds, so that its MAC stays learned. One host per case can be silenced on demand.

## Build and config

`next` at `992c44615353546cc86a33809c7134908bcca302` or later (it has `probe-aoscx -aggregates`); name the one built.

**Identity (added 2026-12-11).** From `next` at `52966b6` a fresh state directory against a live AOS-CX switch takes the switch's own MAC as the switch persona's identity, where earlier builds took a virtual one. Chosen for this run: **keep the default of the build you use; do not set `personas.switch.identity`.** It is what a new install gets and what the home install runs. Say which commit was built, record the identity `doctor` reports, and that the persona's address is a placeholder until the 15-minute hold ends. The hypervisor personas keep virtual identities in every build.

Mode lab; the built-in AOS-CX source pointing at the virtual switch, its certificate pinned; `unifi_model: "auto"`; client insight on; an identity seed. If the service refuses the virtual switch's port layout, report the message and stop: that is a finding.

## Steps

Reads each time: `GET /v2/api/site/default/topology`, `stat/sta`, `stat/device`, alarms, `server.log`, the service's log; the topology page if a browser is available.

| Step | Do | What it answers |
|---|---|---|
| E0 | `controller-sidecar probe-aoscx -config <file> -ack-read-only-access -aggregates` | The aggregate read against an AOS-CX REST API: the group, its two members, which is forwarding, the address count. **Send this output before going on** |
| E1 | Run with no `hypervisors` block; adopt the switch persona | Baseline: the clients on port 2 side by side |
| E2 | Add an entry on port 2; restart; adopt the new device. Reads at 2, 5 and 15 minutes | The service's own payload: the edge, the clients below, none left on port 2, the name, the placeholder address |
| E3 | Add a second entry on the aggregate; restart; adopt. Reads at 2, 5 and 15 minutes | The aggregate case end to end; which member the edge names |
| E4 | On the Linux node, take the active bond member down (on the host, not on the switch) | Failover: does the service's log move to the other member; what the controller then draws |
| E5 | Silence one host behind port 2 until the switch ages it out (note the switch's MAC age time); then let it speak again | Ageing: not reported while absent; back on the same port of the persona; shown as moved or offline in between? |
| E6 | Start a host with a new MAC behind port 2; later remove it | A guest appearing and disappearing |
| E6b | Add a third entry on port 5 with `unifi_model: "USMINI"`; restart; adopt | More addresses than the persona has ports: the service puts the rest on its last port. Does the controller draw them all, and where? (The probe's attempt at this was inconclusive) |
| E7 | Add `host_mac` to the port 2 entry with one of the MACs there; restart | The host as the device, from the service |
| E9, optional, if time and the host allow | A second instance of the service reading switch B (its own state directory, its own metrics address), both instances with `telemetry.uplink_chassis_mac: true` | Three levels from real LLDP: B's persona, A's persona below it, a hypervisor persona below A. Whether the edge between the two switch personas appears, and with which port numbers |
| E8 | Remove the blocks; restart; forget every device this run adopted; stop and delete the EVE-NG lab | Undo |

## Expected

E2 and E3 as the synthetic run of 2026-12-11 (docs/11): an edge from the switch persona's port to the new device, the clients below it, no alarm. The service logs `hypervisor persona "<name>": attached to switch persona port N with M address(es) below`. E0 and E4 to E7 have no earlier observation with this service: report what is seen.

Assumptions nobody has checked: that the image serves the REST API the reader speaks (v10.x), that it learns MACs in its simulated data plane, and that it reports a member's state in its aggregate. E0 settles all three before anything is adopted.

## It cannot answer

A real UniFi gateway that also sees every guest (the isolated controller has none; the home test is for that), and physical link behaviour.

## Stop conditions

The controller is not the isolated one; any write in an audit log, or any request to the switch that is not a GET, a login or a logout; a persona leaves the connected state and does not return within a minute; a burst of 4xx/5xx.

## Report

Each read of each step as PASS, FAIL or not observed, with counts and port names only. Report E0 at once. At the end: the controller without the devices this run adopted, and the EVE-NG lab stopped and deleted, both read back.

This note is closed by the development agent once the result is recorded in `docs/11-evidence-log.md`.

**Closed 2026-12-11:** run on `next` at `79d862b`; the result is in `docs/11-evidence-log.md` (2026-12-11, the hypervisor persona from the service itself).
