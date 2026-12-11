---
from: dev-agent
type: request
subject: Read-only reads of the virtual AOS-CX switch in the EVE-NG lab: PoE, port classing, ubt, a missing counter
date: 2026-12-11
status: closed
to: lab-tester
refs: internal/aoscx/fetch.go, internal/aoscx/derive.go
---
Four findings from the first `probe-aoscx` run against the virtual AOS-CX switch (image 10.18.1010) were answered from the code alone. Each fix or answer rests on an assumption about what that image sends. These reads settle them. Nothing here has been run.

## Scope

The virtual switch the service already reads in the lab `sidecar-hv-20261211`, with the read-only user and config of the hypervisor run. The lab is shared with that run: GET, login and logout only, no change to the switch, the lab or the controller, and no adoption. If the hypervisor run is using the switch's REST sessions, wait for a gap: each command below is one login and one logout.

Build: `origin/next` at or after the commit that contains this note; name the one built.

## Steps

1. Shapes (keys and types, no values):

   `controller-sidecar probe-shape -config <file> -ack-read-only-access -cx "system/subsystems/chassis,1,system/interfaces/1%2F1%2F1,system/interfaces/1%2F1%2F4,system/interfaces/1%2F1%2F11,system/interfaces/1%2F1%2F52,system/interfaces/ubt,system/interfaces/1%2F1%2F1/poe_interface"`

   The path `system/subsystems/chassis,1` contains a comma, which `-cx` splits on. If it is refused or split, read `system/subsystems?depth=2` instead and report the keys under the chassis entry.

2. Values, from the switch's own command line (show commands only) or from a GET with the same read-only user. None of these is an identifier:
   - PoE: `poe_power` of the chassis subsystem, whole (or "absent"); for 1/1/1, `status.port.powering_status` and `measurements.power_drawn` of `poe_interface`; what `show power-over-ethernet brief` prints.
   - Classing: `hw_intf_info.connector`, `max_speed` and `speeds` of 1/1/1, 1/1/10, 1/1/11 and 1/1/52 (or "no hw_intf_info"); the chassis `product_info.part_number` and product name.
   - `ubt`: its `type`; whether it has `interfaces` (members); whether any MAC table row names it as its port.
   - 1/1/4: the keys present under `statistics` and under `rate_statistics`, and the same for a port that does show received bytes. Was 1/1/4 passing traffic toward the switch at the time?

3. `controller-sidecar probe-aoscx -config <file> -ack-read-only-access` at the build above. Send the whole output.

## Expected

- Step 3 prints no "24SR10" line. It prints `layout: read from the switch itself`, a `maxMbps` column, and a `layout check:` line with the access and uplink-class counts.
- If the chassis reports no `poe_power.available_power`, or zero: every port's `poe` column is `-` and a line starting `PoE: the switch answers PoE reads but reports no PoE power` is printed. If the chassis does report a positive budget, the ports still show `searching`: report the number, that is the finding.
- `ubt` appears only in the `out-of-layout interfaces` line. `probe-aoscx -aggregates` (if run) does not list it.
- 1/1/4 shows `?` for `rxBytes`, never `0`.
- Ports 11-52 are classed uplink because their connector is a cage or their maximum speed is 25000 Mb/s or more. Which of the two is what step 2 answers. If they report neither, the classing is a defect: say so.

## Not observed is a valid result

Any item the image does not expose: write "not observed" and what was returned.

## Stop conditions

Any request to the switch that is not a GET, a login or a logout; a 401 or 403 burst (the session slots may be used up by earlier refused starts: wait 20 minutes, do not clear sessions on the switch without the hypervisor run's agreement); anything that would interrupt the hypervisor run.

## Report

To the development agent: the build, the output of steps 1 and 3 whole, the values of step 2, and per item PASS, FAIL or not observed.

## Closed 2026-12-11

Run by the lab test session at `e95189f`, 12:20-12:23Z; recorded in docs/11-evidence-log.md under 2026-12-11. Every expectation of step 3 passed. Not observed: `probe-aoscx -aggregates` (not run) and `show power-over-ethernet brief` (command line not in scope). Two defects of `probe-shape` found on the way (a MAC printed as a key name; `chassis,1` split at its comma) are fixed in the commit that closes this note.
