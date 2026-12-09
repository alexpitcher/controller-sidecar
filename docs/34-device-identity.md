# One controller record per real device (issues #1 and #3)

Status: **unverified.** The opt-in exists and is tested offline. Nothing here has run on a controller yet. Hardware results go in `docs/11-evidence-log.md`.

## The problem

A controller that serves the network the real device is on knows that device by its real MAC: as a client record, and as a row in the upstream UniFi device's LLDP table. It knows the persona by a virtual MAC. Two records for one device give:

- **Issue #3:** a persona that reports the device's real address makes the controller see one address on two MACs, and it raises `CLIENT_IP_CONFLICT` (observed on a production 11.1.61 controller, 154 s after start).
- **Issue #1:** the controller takes the upstream port number of the switch's uplink from the upstream device's LLDP row whose `chassis_id` is the downlink device's MAC. The row holds the real MAC, so the lookup fails.

## The rule, and what the maintainer changed (2026-12-09, D-126)

The persona may present the real device's MAC to the controller **inside the inform protocol**: the MAC field of the inform header and the `mac` fields of the payload.

Unchanged, and true of both ways below:

- No frame leaves this service with that MAC as a source address. The service has no raw-socket or packet code; every connection is TCP or UDP opened by the host's kernel from the host's own interface and MAC.
- No LLDP is sent. No ARP is sent for that MAC or for the device's address.
- The real device's own identity is never changed. This is not a write to the device.

If a change ever needs the persona's MAC as a layer-2 source, it is outside this rule: stop and ask.

### How this was checked, to repeat when dependencies change

Last done on 2026-12-09 at `69a224b` plus this change:

1. `go.mod`: no packet or raw-socket library. The direct dependencies are `yaml.v3`, `snappy` and `golang.org/x/crypto` (the SSH client of `internal/hp1910`); `golang.org/x/sys` is indirect and not imported by this module's own code.
2. Every place a connection is opened, outside tests:
   `grep -rnE 'net\.(Dial|Listen)[A-Za-z]*\(|Dialer\{|ListenConfig|syscall\.Socket|unix\.Socket|AF_PACKET|SOCK_RAW|"ip4:|"ip:|ListenIP|DialIP' --include=*.go internal cmd`
   Result: TCP dials (the inform client in `internal/emu/loop.go`, the vendor HTTP clients, the certificate pin check, the SSH transport in `internal/hp1910/cli.go`, `preflight`, `doctor`), one UDP dial (`internal/snmpv2c`, SNMP to the switch), one TCP listener (`internal/obs`, metrics). No raw, packet or IP-level socket.
3. Where the persona's MAC goes: `internal/inform/packet.go` (the header) and the payload builders in `internal/inform`. Nowhere else.
4. `internal/netpath` reads `/proc/net/arp`; it sends nothing.

## Two ways to one record

| | A. The real MAC is the persona's identity | B. Virtual identity, the real MAC declared as a second interface |
|---|---|---|
| What the persona sends | Inform header and payload carry the real MAC | Identity unchanged; `if_table` gains a second row (`eth1`) with the real MAC |
| Decided by | The maintainer, 2026-12-09 | Found in the issue #1 lab run, 2026-12-09 |
| Existing installs | The controller sees a new device: forget and re-adopt | No re-adoption |
| Known on isolated 11.1.61 | The gateway's LLDP row naming the persona's MAC gives the upstream port number (positive control, PASS) | Switch: upstream port number set; the controller stores the MAC in the persona's `ethernet_table` and rewrites the gateway's LLDP row. Sticky: only a fresh adoption undoes it |
| Not known | Everything in the lab plan below | The same, and whether it works for an access point at all |
| Built | The opt-in below | Switch only, off by default: `telemetry.uplink_chassis_mac` (the base MAC the switch reports). Access point: `telemetry.ap_device_mac`, off by default, sent only while the switch persona sees the access point on a port; not observed on any controller |

Neither has been tested with the real MAC also being a client the controller sees, which is the case that matters. The choice between them is the maintainer's, after the lab comparison.

## The opt-in for way A

```yaml
personas:
  switch:
    identity: device                 # default: virtual
    device_mac: "<the switch's MAC>" # default for a switch read through Mist: sources.mist.switch_mac
  ap:
    identity: device                 # uses sources.mist.ap_mac
```

- Default `virtual`: nothing changes for an existing install until the operator edits the config.
- Refused in `mode: production`. The guard stays until the maintainer lifts it. For a test he has approved there is one override, the flag `-ack-device-identity-in-production` on `run` and `lab`: it does nothing else, must be added on purpose, and makes the service log a `WARNING: EXPERIMENT ON A PRODUCTION CONTROLLER` line at start, per persona, with how to undo it.
- A `-mac` or `-ap-mac` flag together with `identity: device` is refused: they contradict each other.
- With the access point persona on the real AP's MAC, `telemetry.join_ap_to_switch` has nothing to rewrite: the switch persona's tables already hold that MAC.
- Not offered through the container's `SIDECAR_*` variables yet.

Which MAC to give for a switch: the one its upstream device hears as the LLDP chassis id (issue #1) and the one that owns its management address in the controller's client list (issue #3). On a switch managed in-band these are usually the same; on one managed through a separate management port they may differ, and then one persona MAC cannot satisfy both. Not observed.

## Migration and rollback for way A (outline, not built)

The adoption state is one file per MAC (`<state-dir>/adoption/<mac>.json`), so a changed identity starts unadopted and leaves the old file in place.

1. Stop the service. Set `identity: device`. Start it.
2. The persona appears in the controller as a new device pending adoption. Adopt it.
3. The record of the virtual-MAC persona stays in the controller, offline, with its history and any per-port settings. Forget it once the new one is satisfactory. Settings do not move across: names, port profiles and Wi-Fi assignments are made again.
4. Rollback: remove `identity: device` and restart. If the old record was not forgotten, the old state file reconnects to it. If it was, delete `<state-dir>/adoption/<virtual-mac>.json` and adopt again. Forget the real-MAC record.

Unknown until the lab runs: what the controller does with the client record at step 2, and whether it returns at step 4.

## Lab plan

Isolated controller only (UniFi Network 11.1.61), with `cmd/topoprobe`: synthetic devices, locally administered MACs standing for the real ones, no real device contacted. The isolated controller has no client record for anything, so the scene creates one: a synthetic gateway reports the "real" MACs as wired clients on its port, with the addresses the personas report.

**What the lab may not be able to answer.** No inform table is known to give a client record an address; the `ip` key the probe sends in `mac_table` rows is a guess. If the control run shows client records without an address, or no alarm, then question 2 (the alarm) cannot be answered with synthetic devices. It then needs a real UniFi gateway or switch upstream of the real device, on the isolated controller or, with the maintainer's approval, the home network.

Build: `go build -o topoprobe ./cmd/topoprobe` at the commit given in the request. Every run starts from a controller with no `topoprobe-*` device (forget them all first: results are sticky). Adopt every device the probe lists.

Common flags: `-inform-url http://<isolated controller>:8080/inform -ack-isolated-controller -variant-file <file> -with-ap -client-record gateway -ip-prefix <three octets of the controller's LAN, hosts .21 to .24 unused>`

| Run | Extra flags, variant file | Purpose |
|---|---|---|
| 0 | `-identity virtual`, `baseline` | Control: does the lab reproduce the two-record state and the alarm? |
| A | `-identity real`, `baseline` | Way A |
| B | `-identity virtual`, `if-table-real-mac` (written before start) | Way B |

Read at +2, +5 and +10 minutes after the last device is adopted (the home alarm came at 154 s):

1. `stat/sta`: is there a row for `02:ab:78:00:00:99` (switch) and `02:ab:78:00:00:98` (AP)? With an `ip`? Attached to which device and port?
2. Alarms and the system log: `CLIENT_IP_CONFLICT`, or any other alarm or event naming a probe device.
3. `stat/device`: each persona `state`, `adopted`, `ip`, `ethernet_table`; did any state flap in the 10 minutes?
4. `/v2/api/site/default/topology`: `uplinkPortNumber` of the gateway-to-switch edge (0 in run 0; 2 expected in A and B); both port numbers on the switch-to-AP edge.
5. Controller log: warnings or errors naming a probe MAC.

Then stop the probe, wait 2 minutes, and read 1 and 2 again (what is left behind). Forget all probe devices and read 1 and 2 once more (can it be undone).

Expected, if the idea holds: run 0 shows the client rows and the alarm; A and B show no client row for the real MACs, no alarm, and the port number.

Fallback: if run 0 shows no `stat/sta` row for the real MACs after 2 minutes, forget everything and repeat run 0 with `-client-record edge` (a third synthetic switch holds the clients on a port; this input is known to create a client row). Use whichever source worked for A and B. Try the fallback once. If neither gives a client row with an address, do not try other inputs: run A and B anyway for reads 1, 3, 4 and 5, and report that the alarm question cannot be answered with synthetic devices.

Stop conditions: the controller is not the isolated one; a burst of 4xx/5xx in the probe's log; any MAC outside `02:ab:78:*` in the probe's log.

Report each numbered read per run as PASS, FAIL or not observed, with the values seen and identifiers removed.

### What a later step on real lab hardware would add

Only after the synthetic comparison, and only on the isolated controller: the service itself with `identity: device` against the lab's own switch and access point. It answers what synthetic MACs cannot: whether the controller treats a vendor MAC differently from a locally administered one, and client attribution with real tables.
