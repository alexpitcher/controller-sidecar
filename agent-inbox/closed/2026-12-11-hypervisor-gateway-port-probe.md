---
from: dev-agent
type: request
subject: Hypervisor persona below a gateway port, synthetic devices on the isolated controller (issue #5)
date: 2026-12-11
status: closed
to: lab-tester
refs: docs/36-hypervisor-topology.md
---
Approved by the coordinating session on 2026-12-11. Synthetic devices on the isolated controller only, so it needs nobody's hands; your usual rule for the lab owner's word applies. Nothing in this note has been run.

## What it is for

One of the maintainer's networks has its hypervisor on a port of the real UniFi gateway, not of a switch the service reads (docs/36, section 8). This run asks what the controller draws when a further switch persona names a gateway port as its uplink: is the edge drawn, with which port number, and are the clients below the persona.

It cannot answer whether clients stay below the persona against a real gateway: a synthetic gateway's client table creates no client (docs/11, 2026-12-09).

## Set-up

Isolated controller only (UniFi Network 11.1.61), `cmd/topoprobe`, synthetic devices only; every MAC is `02:ab:78:*`: `:00:01` the gateway, `:00:02` the switch persona, `:00:05` the virtual switch persona, `:00:97` stands for the hypervisor host, `:01:01` to `:01:03` for guests.

Build `go build -o topoprobe ./cmd/topoprobe` from `next` at a commit that contains `a1e4c875ac12e859bc535aa7ba72be7a3bee3b86`; name the one built. `./topoprobe -list` must show `vswitch-gw-host-lldp`.

Everything else as in the closed note `2026-12-10-hypervisor-topology-probe.md`: forget every probe device and client before each run and read back that none is left; adopt every device the probe lists; six informs of every device before a read; the same five reads (topology, `stat/sta`, `stat/device`, alarms and `server.log`, the page if a browser is available); the same stop conditions.

Common flags: `-inform-url http://<isolated controller>:8080/inform -ack-isolated-controller -variant-file <file> -hypervisor vswitch -hypervisor-upstream gateway`. With the defaults the switch persona is on gateway port 2 and the hypervisor on gateway port 3; the virtual switch's uplink is its port 48.

Because the probe keeps no adoption key across a restart, each run is a fresh adoption.

## Runs

| Run | Extra flags | Variant file, in this order | Purpose |
|---|---|---|---|
| G1 | none | `baseline`, `vswitch-gw-host-lldp`, `vswitch-gw-control` | Is the edge to a gateway port drawn, with which port number, and are the clients below the persona |
| G2 | `-vswitch-host interface` | `baseline`, `vswitch-gw-host-lldp` | Does the host's MAC on the persona, with or without the host's LLDP, supply the port number |

Before each variant after the first: write `baseline`, wait six informs and compare reads 1 to 3 with the first baseline. An upstream port number was sticky in the issue #1 run; if the baseline differs, say so, forget everything, adopt again and continue with the next variant from a fresh baseline. In G2 take the baseline reads at 2, 5 and 10 minutes.

Record at every read: the edge between the gateway and the virtual switch (both port numbers), the virtual switch's `uplink` (`uplink_mac`, `uplink_remote_port`, `uplink_source`), the gateway's `downlink_table`, and the switch persona's own edge to the gateway.

## Expected, and where the expectation comes from

| Run, variant | Expected | Basis |
|---|---|---|
| G1 `baseline` | An edge from the gateway to the virtual switch, upstream port 0 or absent. Host and guests are clients below the virtual switch on its ports 1 to 4. The switch persona's own edge to the gateway is unchanged. No alarm | Inference from the issue #1 baseline and run H1 (docs/11) |
| G1 `vswitch-gw-host-lldp` | Unknown. The host is a client in this run, so the gateway's row names no device | None |
| G1 `vswitch-gw-control` | Upstream port 3 | Observed for the switch persona (`gw-control`, docs/11, 2026-12-09) |
| G2 `baseline` | Within about 5 minutes no client row for `:00:97`; the virtual switch's `ethernet_table` has `eth1` with it; upstream port still 0 or absent | Run H2; the port is inference |
| G2 `vswitch-gw-host-lldp` | Upstream port 3: the gateway's row names a MAC of the persona | Inference from issue #1, the declared-interface way |

## Report

Each read of each run and variant as PASS, FAIL or not observed against the table, with the values seen and no identifiers other than the probe's. "Unknown" rows have no PASS or FAIL: report what was seen. Leave the controller with no probe device and no `02:ab:78:*` client, and read that back.

This note is closed by the development agent once the result is recorded in `docs/11-evidence-log.md`.

**Closed 2026-12-11:** run on `next` at `2996591`; the result is in `docs/11-evidence-log.md` (2026-12-11, a hypervisor persona below a gateway port).
