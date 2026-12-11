---
from: dev-agent
type: request
subject: Hypervisor topology probe with synthetic devices on the isolated controller (issue #5)
date: 2026-12-10
status: closed
to: lab-tester
refs: docs/36-hypervisor-topology.md
---
**Released on 2026-12-10 by the coordinating session.** It queues behind the production-mode applying pass (issues #3 and #8) and the issue #9 recovery test: do not start it while another run holds the isolated controller under a nobody-else-changes-it rule. It needs the lab owner's word, as usual. Nothing in this note has been run.

**Report H0 and the H1 `baseline` as soon as they are in, before the variants.**

## What it is for

Issue #5: virtual machines behind a hypervisor show as separate clients on one switch port. The answer built (off by default, docs/36 section 6) is a further switch persona that stands for the hypervisor, with the MACs learned on its port below it. Before it goes near a real network, this run settles with synthetic devices what the controller draws.

**Isolated controller only (UniFi Network 11.1.61), `cmd/topoprobe`, synthetic devices only.** All MACs are `02:ab:78:*` and belong to no device: `:00:02` the switch persona, `:00:01` the gateway, `:00:05` the virtual switch persona, `:00:97` stands for the hypervisor host, `:01:01` and up for the guests, `:01:fe` for a MAC the hypervisor does not account for. No switch, access point, hypervisor or vendor cloud is contacted.

## Set-up

Build: `go build -o topoprobe ./cmd/topoprobe` from `origin/next` at `05bfe0d5a175234ac2db6df0ddff9973c600c2d6`, or a later commit of `next`; say in the report which one was built. `./topoprobe -list` must show the `vswitch-*` variants, among them `vswitch-lag`.

Before every run: forget every `topoprobe-*` device and every `02:ab:78:*` client; read back that none is left. Adopt every device the probe lists. A variant is changed by writing its name to the variant file; wait six informs of every device before reading.

Common flags: `-inform-url http://<isolated controller>:8080/inform -ack-isolated-controller -variant-file <file>`. Defaults used: gateway `UXGENT`, switch persona `USWF001` with its uplink on port 25, the hypervisor on switch port 2 (port 3 is the second member in the `vswitch-lag*` variants), three guests, virtual switch `USL48B` with its uplink on port 48.

Reads, each time:

1. `GET /v2/api/site/default/topology`: the vertices (type, MAC), the edges (both MACs, both port numbers, type), `has_unknown_switch`.
2. `GET /api/s/default/stat/sta`: for each `02:ab:78:*` client `sw_mac`, `sw_port`, `sw_depth`, `hostname`, `name`.
3. `GET /api/s/default/stat/device`: for each probe device `state`, `uplink`, `downlink_table`, `ethernet_table`.
4. Alarms and the system log; `server.log` lines naming a probe MAC.
5. The topology page in a browser, as a screenshot or a description of what hangs below what. If there is no browser: not observed.

## Runs, in this order

H0 and H1 answer the most; if time is short stop after H1. H4 and H5 are optional.

| Run | Flags | Variant file, in this order | Purpose |
|---|---|---|---|
| H0 | `-hypervisor flat` | `baseline` | The issue as reported, and what the controller makes of it |
| H1 | `-hypervisor vswitch` | `baseline`, `vswitch-no-upstream-lldp`, `vswitch-lag`, `vswitch-lag-uplinks`, `vswitch-lag-other-member`, `vswitch-port-is-uplink`, `vswitch-guests-upstream`, `vswitch-stray-upstream`, `vswitch-shared-port`, `vswitch-guest-names` | The design, then one input changed at a time. `vswitch-no-upstream-lldp` is what the service sends for a hypervisor on a port; `vswitch-lag` and `vswitch-lag-uplinks` for one on a link aggregation group |
| H2 | `-hypervisor vswitch -vswitch-host interface` | `vswitch-guests-upstream`, written before the start | The host as a second interface of the persona, while the switch persona still lists the host's MAC on its port, as a real switch would. **Do not forget anything between H1 and H2**: stop the probe after H1, start it with the new flag. The persona keeps its identity, and the host's client record from H1 is what this run is about |
| H3 | `-hypervisor vswitch -vswitch-host identity` | `vswitch-guests-upstream`, written before the start | The host as the persona's identity. Fresh adoption |
| H4, optional | `-hypervisor vswitch -guests 50` | `baseline` | A full 52-port persona |
| H5, optional | `-hypervisor vswitch -vswitch-model USMINI -vswitch-uplink-port 5` | `baseline` | Whether a small model draws the same |

In H1, before each variant after the first: write `baseline`, wait six informs, and compare reads 1 to 3 with the first baseline. If they differ, the previous variant left something behind: say so, forget everything, adopt again, and continue. Hold `vswitch-guests-upstream` for 10 minutes and read at 1, 5 and 10 minutes.

## Expected, and where the expectation comes from

"Reported" is `R-PVE-1` in `docs/11-evidence-log.md` (2026-12-08): one run with a probe that was never committed, and one session's reading of the controller's code. "Observed" is recorded in docs/11 for the switch and access point personas.

| Run, variant | Expected | Basis |
|---|---|---|
| H0 | Four `CLIENT` vertices (host and three guests) with the switch persona as uplink, port 2. No other vertex. `has_unknown_switch` true. The page shows four clients on one port and no node between | Reported; the page not observed |
| H1 `baseline` | Edge switch persona port 2 to virtual switch port 48, `WIRED`. Four `CLIENT` edges below the virtual switch on its ports 1 to 4; `sw_mac` its MAC; `sw_depth` one more than a client of the switch persona would have. No client on switch port 2. The virtual switch in the switch's `downlink_table`. No alarm | Reported |
| H1 `vswitch-no-upstream-lldp` | Unknown. If the edge and the clients stay as in baseline, the switch persona need not report a neighbour it did not hear, which is what the service does | None |
| H1 `vswitch-lag` | Unknown: as `vswitch-no-upstream-lldp`, with switch port 3 up and empty. Whether anything is drawn on port 3 | None |
| H1 `vswitch-lag-uplinks` | Unknown: whether the edge to switch port 2 survives both members being flagged as uplinks with no `mac_table`, and what the switch persona's own uplink then is (it must stay port 25 to the gateway) | None |
| H1 `vswitch-lag-other-member` | Unknown: the edge moves from switch port 2 to port 3. Whether it moves cleanly, how long it takes, and whether any client is shown as moved or lost | None |
| H1 `vswitch-port-is-uplink` | Unknown: whether the edge survives the switch port being flagged an uplink | None |
| H1 `vswitch-guests-upstream` | No change from baseline at 1, 5 and 10 minutes; no client moves | Reported for 12 seconds |
| H1 `vswitch-stray-upstream` | Unknown: `:01:fe` as a client of switch port 2 beside the device, or moved below the virtual switch; `has_unknown_switch` | Reported, both readings possible |
| H1 `vswitch-shared-port` | All four clients below the virtual switch on its port 1; `has_unknown_switch` true | Reported |
| H1 `vswitch-guest-names` | `hostname` of the three guests is `guest-01` to `guest-03` | Observed once for another table row; a guess here |
| H2 | Within about 10 minutes the client row for `:00:97` goes and does not return, although switch port 2 still lists that MAC; the persona's `ethernet_table` gains `eth1` with it; three guests below. Read at 2, 5 and 10 minutes | Observed for the switch and access point personas (docs/34) |
| H3 | No client row for `:00:97`; the device has that MAC; three guests below | Observed for the other personas |
| H4 | As H1 baseline with 51 clients on ports 1 to 47 and 49 to 52; every device state 1 throughout | None |
| H5 | As H1 baseline on a 5-port model | None |

After H1: stop the probe, wait 2 minutes, reads 1 to 4 (what is left). Forget everything, reads 1 to 4 (can it be undone).

## Stop conditions

The controller is not the isolated one; a burst of 4xx/5xx in the probe's log; any MAC outside `02:ab:78:*` in the probe's log; a probe device leaving state 1 and not returning within a minute.

## Report

Each read of each run and variant as PASS, FAIL or not observed against the table, with the values seen and no identifiers other than the probe's. "Unknown" rows have no PASS or FAIL: report what was seen. Leave the controller with no `topoprobe-*` device and no `02:ab:78:*` client, and read that back.

This note is closed by the development agent once the result is recorded in `docs/11-evidence-log.md`.

**Closed 2026-12-11:** run by the lab tester on `next` at `2855215`; the result is in `docs/11-evidence-log.md` (2026-12-11).
