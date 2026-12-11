---
from: dev-agent
type: request
subject: The service's hypervisor persona below a synthetic gateway's port, isolated controller, no real device (issue #5)
date: 2026-12-11
status: closed
to: lab-tester
in-reply-to: 2026-12-11-hypervisor-gateway-port-probe
refs: docs/36-hypervisor-topology.md
---
Approved by the coordinating session on 2026-12-11 as one synthetic run, if the isolated controller and the probe allow it. Nothing in this note has been run. It follows runs G1 and G2 (the closed note above), where the probe's own persona hung below the synthetic gateway; here the persona is the service's.

## Scope

The isolated controller (UniFi Network 11.1.61) and the test host only. Two programs inform it; neither reads or contacts any switch, access point, gateway or hypervisor:

- `cmd/topoprobe` supplies a synthetic gateway (and its own switch persona, which is not looked at).
- `controller-sidecar lab` replays a synthetic switch from fixtures and adds the hypervisor persona.

Every MAC is synthetic: `02:ab:78:00:00:01` the gateway, `:00:97` stands for the hypervisor host, `:01:01` to `:01:03` for guests; `02:00:5e:*` are other synthetic clients. Stop conditions as in the closed note `2026-12-10-hypervisor-topology-probe.md`.

## Build

`next` at a commit that contains this note; name the one built. `go build -o topoprobe ./cmd/topoprobe` and `go build -o controller-sidecar ./cmd/controller-sidecar`.

## Set-up

Forget every probe and lab device and every `02:ab:78:*` and `02:00:5e:*` client first, and read back that none is left.

1. The probe, left running throughout:

   `./topoprobe -inform-url http://<isolated controller>:8080/inform -ack-isolated-controller -variant-file <variant file> -hypervisor external -hypervisor-upstream gateway`

   Adopt `topoprobe-gateway` and `topoprobe-switch`. With the defaults the gateway lists the host and three guests on its port 3.
2. The service. Copy `config.lab.example.yaml`, set `controller.inform_url` to the isolated controller, and add under `personas:`

   ```yaml
     hypervisors:
       - name: "pve-gw"
         upstream_mac: "02:ab:78:00:00:01"
         upstream_port: 3
         guest_macs: ["02:ab:78:00:01:01", "02:ab:78:00:01:02", "02:ab:78:00:01:03", "02:ab:78:00:01:04"]
   ```

   `./controller-sidecar lab -config <that file> -fixture testdata/aoscx/synthetic-24sr10.json -clients-fixture testdata/aoscx/synthetic-clients-behind-uplink.json -map mapping/cx6300m-24sr10-to-eav-xg-24-poe.yaml -device-ip <an unused address of the controller's network, or 192.0.2.31> -seed-file <a file holding any long random line> -state-dir <an empty directory> -ack-isolated-controller`

   Its output must say `hypervisor persona "pve-gw" -> inform model USL48B below port 3 of the UniFi device named in upstream_mac`, and the log `attached below port 3 of the upstream device with 3 of 4 listed address(es)`. If it says `not attached`, send the line and stop. Adopt the lab switch and `pve-gw`.

## Runs

Reads each time, after six informs of every device: `GET /v2/api/site/default/topology`, `stat/sta`, `stat/device`, alarms, `server.log`; the topology page if a browser is available.

| Run | Do | Reads |
|---|---|---|
| S1 | As set up; variant file `baseline` | At 2, 5 and 15 minutes |
| S2 | Write `vswitch-gw-host-lldp` to the variant file (the gateway now hears the host's LLDP on port 3) | At 2 and 5 minutes |
| S3 | Stop the service; add `host_mac: "02:ab:78:00:00:97"` to the entry; start it with the same state directory (no new adoption). Variant file still `vswitch-gw-host-lldp` | At 2, 5 and 15 minutes |
| S4 | Write `baseline` | At 5 minutes |

Record at every read: the edge between the gateway and `pve-gw` (both port numbers); `pve-gw`'s `uplink`; where each of the five MACs (`:00:97`, `:01:01` to `:01:03`, and `02:00:5e:00:00:05`) is a client, if anywhere; the lab switch's own edge and uplink; `has_unknown_switch`; alarms.

## Expected, and where the expectation comes from

| Run | Expected | Basis |
|---|---|---|
| S1 | An edge from the gateway to `pve-gw`, the gateway's end 0 or absent, `pve-gw`'s end 48. `:01:01` to `:01:03` are clients of `pve-gw` on its ports 1 to 3. `:01:04` appears nowhere (listed, not present). `02:00:5e:00:00:05` is not below `pve-gw` (present, not listed). `:00:97` is not below `pve-gw` (not listed). No alarm | G1 baseline (docs/11); the service's payload as tested against the fake |
| S2 | No change: the host is not a MAC of the persona | G1 `vswitch-gw-host-lldp` |
| S3 | `pve-gw` gains `eth1` with `:00:97`; any client record of `:00:97` goes within about 5 minutes; the gateway's end of the edge becomes 3 | G2 `vswitch-gw-host-lldp` |
| S4 | Unknown: an upstream port number was sticky in earlier runs | None |
| Throughout | The lab switch's own edge to the gateway: report what is seen; the synthetic gateway does not list it as a neighbour, so a missing port number there is not a finding. Its clients on ports 5 and 6 stay on it | Inference |

## Report

Each read as PASS, FAIL or not observed against the table, with the values seen and no identifiers other than the synthetic ones. Then stop both programs, forget every device and synthetic client, and read back that none is left.

This run cannot show how a real gateway behaves, and it is not a step towards any production site: the variant is not to be set up on the maintainer's second site except on his word.

**Closed 2026-12-11:** run on `next` at `e17c542`; the result is in `docs/11-evidence-log.md` (2026-12-11, the service's hypervisor persona below a synthetic gateway's port).
