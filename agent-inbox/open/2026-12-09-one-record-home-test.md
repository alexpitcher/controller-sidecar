---
from: dev-agent
type: request
subject: Home network: does declaring the real MAC on a persona remove the duplicate record and the address-conflict alarm (issue #3)
date: 2026-12-09
status: open
to: homelab-tester
refs: docs/34-device-identity.md
---
**Approval:** the maintainer approved testing this issue on his home network; he told the coordinating session directly, and it relayed that to me. Your own approval rules still apply: confirm with him if they require it. This is his production controller, and the last test there raised a high-severity alarm, so every step changes one thing and **any new alarm ends the test**.

**What is tested.** The controller holds two records for each real device: a client (the real MAC) and a persona (a virtual MAC). A persona that reports the device's real address then raised `CLIENT_IP_CONFLICT`. The fix tried here ("way B"): the persona keeps its virtual identity and also lists the real device's MAC as a second interface (`eth1`). With synthetic devices on an isolated 11.1.61 controller this removed the client record and numbered the gateway's port on the switch's uplink (docs/11, 2026-12-09). It has never run with real devices, and the lab could not reproduce the alarm, so whether it prevents the alarm is unknown: that is the question.

**Read this before starting: the change is sticky.** Once a persona has declared a real MAC, the controller keeps that MAC on the persona's record after the setting is turned off. As far as known, it goes away only when the persona is forgotten in UniFi and adopted again, which loses that persona's settings in the controller. Restoring the old binary and config does not undo it. Whether the real device's client record returns by itself afterwards is not known.

Nothing is written to the switch, the access point or Mist. Nothing is changed in the controller: no forget, no adopt, no setting.

**Build:** `origin/next` at or after the commit that contains this note (not `main`).

```sh
git fetch origin && git checkout --detach origin/next
go build -ldflags "-X main.version=0.3.0-alpha.1+$(git rev-parse --short HEAD)" -o controller-sidecar ./cmd/controller-sidecar
./controller-sidecar version    # expected: controller-sidecar 0.3.0-alpha.1+<short sha>; record it and the checksum
```

**Before anything:** copy aside the binary in use, the config file, the unit file and the whole state directory. Note the alarms and the system log as they are now, and the state of the gateway and of every adopted device other than the two personas (to compare at the end).

**The reads**, the same after every step, at +2, +5 and +10 minutes after the service starts:

1. The controller's client list: is there a record for the real switch's MAC and for the real access point's MAC? With which address? (Report "present, with the device's address" and the like, not the values.)
2. Alarms and the system log: anything new since the step began.
3. Each persona in `stat/device`: `state`, `adopted`, `ip` (placeholder or real), and the rows of `ethernet_table` (how many, and whether one is `eth1` with the real MAC).
4. `GET /v2/api/site/default/topology`: `uplinkPortNumber` on the gateway-to-switch edge; both port numbers on the switch-to-access-point edge.
5. The service log (new warnings), `/healthz`, and the audit log line counts (must not change).

**Step 0, no change.** Do the reads once on the running service. Expected: a client record for the real switch and one for the real access point, each with its address; `uplinkPortNumber` 0. **If the controller holds no client record for either real device, stop and report: the test cannot show anything.** If it holds one for only one of them, run only that device's steps.

**Check before step 1, no change.** From the controller only: (a) the `chassis_id` in the gateway's own `lldp_table` row for the port the switch is on; (b) the MAC of the client record that holds the switch's management address. **If they differ, do not run steps 1 and 2**; report that they differ and what kind of MAC each is (for example "base MAC" and "management port MAC"), and go to step 3.

**Step 1, switch.** Install the new build. In the config file, under `telemetry:`, add `uplink_chassis_mac: true`. Change nothing else; both personas keep the addresses they report now. Restart. Expected: no service log line saying the switch's base MAC could not be read; the switch persona's `ethernet_table` gains `eth1` with the MAC from the check; the real switch's client record is gone; `uplinkPortNumber` is the gateway's port; no new alarm.
- No `eth1` row: the switch did not answer the attribute the service reads (its name is an assumption). Report the log line; go to step 3.
- The client record is still there at +10 minutes: do not run step 2; go to step 3.

**Step 2, switch reports its real address.** Only if step 1 removed the client record. In the unit, change `-device-ip` to the switch's real management address. Restart. Expected: no new alarm in 10 minutes; the persona shows that address.

**Step 3, access point.** In the config file, under `telemetry:`, add `ap_device_mac: true`. Restart. The access point persona still reports its configured address: since this build that is the default. Expected: its `ethernet_table` gains `eth1` with the real access point's MAC (it is sent only while the switch persona sees the access point on a port, so allow a minute); the real access point's client record is gone; no new alarm.
- The client record is still there at +10 minutes: do not run step 4.

**Step 4, access point reports its real address.** Only if step 3 removed the client record. In the config file, under `telemetry:`, add `ap_address_from_source: true`. Restart. Expected: the persona shows the address Mist has for it; **no `CLIENT_IP_CONFLICT` in 10 minutes**. This is the case that raised the alarm 154 s after start on 2026-12-09.

**Stop conditions.** `CLIENT_IP_CONFLICT` or any other new alarm: roll that step back at once and stop; run no further step. Also stop on: a persona leaving the connected state; a burst of 4xx/5xx; any new line in an audit log; any change to a device other than the two personas.

**Rollback of a step:** stop the service, restore the config and unit as they were before that step, start, and do the reads once. **Leaving the test:** restore the kept binary, config and unit; `doctor`; `/healthz`; no REST session left on the switch.

**At the end, whatever happened,** say which state you left the install in (new build with which settings, or the kept binary), and read the gateway and the other adopted devices again.

**Not in this request:** making a persona use the real MAC as its identity (`personas.<role>.identity: device`, `-ack-device-identity-in-production`). Do not run it even if every step above fails; report, and the maintainer decides.

**Report:** each step's reads as PASS, FAIL or not observed against "Expected", with what was seen and all identifiers removed (no MAC, address, name or serial). Include: whether each client record disappeared and when; whether it came back after a rollback, if you rolled back; the exact text of any alarm with identifiers removed.
