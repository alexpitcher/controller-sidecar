---
from: dev-agent
type: request
subject: Hypervisor persona from the service itself on the lab pair, read-only, isolated controller (issue #5)
date: 2026-12-11
status: closed
to: lab-tester
refs: docs/36-hypervisor-topology.md
---
Approved by the coordinating session on 2026-12-11. The lab owner's word and the lab coordinator's timing apply as usual. Nothing in this note has been run.

## What it is for

The probe run of 2026-12-11 (docs/11) showed with synthetic devices that a further switch persona is drawn between a switch port and its clients. This run is the service itself, with real MAC tables and the lab's real gateway, which also sees every MAC behind the port. The main question is whether the clients stay below the persona.

## Scope

The lab-owned switch and the isolated controller only. **Read-only:** no managed mode, no write flags, nothing changed on the switch. No hypervisor is contacted: the persona stands for whatever is on the chosen port.

## Needed

One access port of the lab switch with two or more MACs learned behind it: a small unmanaged switch with two hosts, or a host bridging guests. Not an uplink, not the port facing the test host, not a member of a link aggregation group. If the lab has no such port, say so and stop: that is the result.

## Build and config

Build `next` at a commit that contains `b9cabb7`; name the one built.

The lab's usual read-only config for the pair, mode lab, client insight on, plus:

```yaml
personas:
  hypervisors:
    - name: "lab-hv"
      switch_port: "<the port's name on the switch>"
```

Mode lab needs no production flag. The service must have an identity seed (`-seed-file`, or `run` with a state directory): the persona's virtual MAC is derived from it.

## Steps

Reads, each time: `GET /v2/api/site/default/topology`, `GET /api/s/default/stat/sta`, `GET /api/s/default/stat/device`, alarms and the system log, `server.log` lines naming the persona, and the topology page in a browser if one is available (otherwise: not observed).

| Step | Do | Read |
|---|---|---|
| A. Before | Run without the block for 5 minutes | How many clients the controller shows on that switch port, and how many MACs the switch has there (counts only) |
| B. With the block | Restart with it; adopt the device named `lab-hv` | At 2, 5 and 15 minutes |
| C. Host as the node | Add `host_mac:` with one of the MACs behind the port; restart; forget nothing | At 2, 5 and 10 minutes |
| D. Port down | Unplug the port for 2 minutes; plug it in again | While down, and 2 minutes after |
| E. Undo | Stop, remove the block, start, forget `lab-hv` | At once and after 5 minutes |

## Expected

| Step | Expected | Basis |
|---|---|---|
| B | The service logs `hypervisor persona "lab-hv": attached to switch persona port N with M address(es) below`. An edge from the switch persona's port N to `lab-hv` port 48. The M clients below `lab-hv`, one per port; none left on the switch port. `lab-hv` carries that name, is connected, and has an address in `203.0.113.0/24`. No alarm | Seen with synthetic devices (docs/11, 2026-12-11); the name and the address never seen |
| B, the new question | The clients stay below `lab-hv` at 2, 5 and 15 minutes although the gateway also sees them | None with a real gateway |
| C | The log says the host's address is declared as the persona's second interface. Within about 5 minutes that MAC is no client any more, and `lab-hv`'s `ethernet_table` has `eth1` with it | Seen with synthetic devices (run H2) |
| D | While down: no client below, and the log says the port is down. What the controller shows for `lab-hv` is unknown. After: as B | None |
| E | The clients return to the switch port; when is unknown. No `lab-hv` device left | None |

## Stop conditions

The controller is not the isolated one; any write in an audit log or any PATCH to the switch; the switch persona loses its uplink to the gateway or leaves the connected state; a burst of 4xx/5xx; an alarm naming a device.

## Report

Each read of each step as PASS, FAIL or not observed against the table, with counts and port numbers only: no real MACs, names or addresses. "Unknown" rows have no PASS or FAIL: report what was seen. Leave the controller without `lab-hv` and the config without the block, and read that back.

This note is closed by the development agent once the result is recorded in `docs/11-evidence-log.md`.

**Closed 2026-12-11, not run:** the lab pair has no access port with two or more MACs behind it and nobody could cable one. Replaced by `2026-12-11-hypervisor-persona-eve-ng-run.md`, the same run on a virtual switch.
