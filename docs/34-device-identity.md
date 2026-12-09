# One controller record per real device (issues #1 and #3)

Status: **partly observed, with synthetic devices only** (isolated 11.1.61, 2026-12-09, `docs/11-evidence-log.md`). Both ways below left the controller with one record and gave the upstream port number. Whether either prevents `CLIENT_IP_CONFLICT` is **not known**: the lab could not reproduce the alarm. Nothing has run with a real device or a vendor MAC.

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
| Synthetic lab run, 2026-12-09 | No client record for the MAC while another switch reported it; upstream port 2 | The same, for the switch and the access point; each persona's `ethernet_table` gains `eth1` |
| Not known | The alarm; a vendor MAC; a real device; a client with a live address | The same |
| Built | The opt-in below | Switch only, off by default: `telemetry.uplink_chassis_mac` (the base MAC the switch reports). Access point: `telemetry.ap_device_mac`, off by default, sent only while the switch persona sees the access point on a port; not observed on any controller |

On what the lab could measure, A and B are equal, and B needs no re-adoption. The alarm is the open question for both. The choice between them is the maintainer's.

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

## Lab plan (run on 2026-12-09; result in docs/11)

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

## Home-network test plan (draft: not sent to the home session; needs the coordinator's review)

The maintainer approved using his home network for this issue (relayed by the coordinating session, 2026-12-09; the home session may confirm with him). It is a production controller that raised a high-severity alarm earlier the same day, so each step changes one thing and has its own rollback.

**What the home network can answer and the lab could not:** whether, with the real MAC attached to the persona, a persona reporting the device's real address still raises `CLIENT_IP_CONFLICT`; and what a controller does with a client record it already holds, with a live address, for a vendor MAC.

**One problem to settle before step 1.** Every build from `next` makes the access point persona report the address Mist has (issue #2), which is exactly what raised the alarm, and there is no setting to turn that off. So a step that is meant to change only the switch would raise the access point's alarm again within minutes. Two ways round it; the plan below assumes the first:
- add a setting that keeps the access point persona on its configured address (a small change, to be built and merged before the test), or
- do the access point step first, accepting that it starts with the alarm's cause already active and relies on way B hiding the client record in time (the alarm came 154 s after start; how fast the controller attaches a declared MAC is not measured).

Known about the home install (docs/11, the issue #2 home run): a systemd unit running `lab` with a config file; the unit's command line gives documentation placeholder addresses for both personas; the kept binary is `0.2.0-alpha.1`; an Aruba CX 6300M and a Mist AP47 behind a UniFi gateway that is also the DHCP server.

Build for every step: `origin/next` at the commit named in the request, as `0.3.0-alpha.1+<short sha>`; the checksum recorded. Before step 0: copy the binary in use, the config file, the unit file and the whole state directory aside. These copies are the rollback.

Reads, the same at every step, at +2, +5 and +10 minutes after the service starts:
1. The controller's client list: is there a record for the real switch's MAC and for the real access point's MAC? With which address?
2. Alarms and the system log since the step began.
3. Each persona: `state`, `adopted`, `ip`, `ethernet_table`.
4. The gateway-to-switch edge's `uplinkPortNumber`, and the switch-to-access-point edge.
5. The service log and `/healthz`.

| Step | Change (one thing) | Expected | If not |
|---|---|---|---|
| 0 | None. Read 1 to 4 on the running service | Two client records (the real switch and the real access point), each with its address; `uplinkPortNumber` 0; note whether the earlier alarm is still listed | If there is no client record for a device, that device cannot show the alarm: say so and skip its address step |
| 1. B, switch | New build; `telemetry.uplink_chassis_mac: true`; access point held on its configured address; the switch's placeholder address unchanged | Service log has no line saying the base MAC could not be read; the switch persona's `ethernet_table` gains `eth1`; the real switch's client record goes; `uplinkPortNumber` becomes the gateway's port; no alarm | No `eth1`: the switch did not answer the assumed attribute; B cannot be tested for the switch, go to step 3. Client record stays: do **not** do step 2 for the switch |
| 2. B, switch, real address | The unit's `-device-ip` becomes the switch's real address | No alarm in 10 minutes. This is the answer for the switch | `CLIENT_IP_CONFLICT`: record it, restore the placeholder, continue with step 3 |
| 3. B, access point | `telemetry.ap_device_mac: true`; still the configured address | The access point persona's `ethernet_table` gains `eth1`; the real access point's client record goes; no alarm | Client record stays: do **not** do step 4 |
| 4. B, access point, real address | Remove the hold, so the persona reports Mist's address | No alarm in 10 minutes. This is the answer for the case that failed today | `CLIENT_IP_CONFLICT`: record it, put the hold back, stop B |
| 5. A, one persona | Only if B failed for that persona, and for one persona at a time. Turn that persona's B setting off; `personas.<role>.identity: device` (switch: `device_mac`, the MAC from step 0's client record); add `-ack-device-identity-in-production` if the config is `mode: production`; restart; adopt the new device in the controller. Do not forget the old record | A new device with the real MAC, adopted; its client record gone; then, with the real address, no alarm | Cannot be adopted, or an alarm: roll this step back |

Rollback:
- Steps 1 to 4: stop the service, restore the previous config and unit, start. To leave the test entirely: restore the kept binary too.
- Step 5: stop the service, restore config and unit, start: the untouched state file reconnects the persona to its old record under its virtual MAC. Then forget the real-MAC device in the controller. If the old record was lost, restore the copy of the state directory.

What rollback does not undo:
- **B is sticky.** With synthetic devices the controller kept a declared MAC on the persona, and the port number, after the setting was removed; only forgetting the persona and adopting it again cleared it. So after steps 1 to 4 the real MACs stay attached to the personas until each is forgotten and re-adopted, which loses that persona's settings in the controller. Whether the real device's client record comes back by itself after a rollback is not known.
- After step 5, whether the client record for the real MAC returns once the real-MAC device is forgotten is not known.
- Alarm and system-log entries stay in the controller.

Stop conditions, for the whole test: any alarm other than `CLIENT_IP_CONFLICT`; a persona leaving the connected state; a burst of 4xx/5xx; any write in the audit logs; any change to a device other than the two personas (the gateway and every other adopted device are read before and after). On `CLIENT_IP_CONFLICT`: record it, roll that step back, and go on only with the next variant as the table says.

Not part of this test: any write to the switch, the access point or Mist; any change to the controller other than adopting or forgetting the two personas.

