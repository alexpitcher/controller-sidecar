---
from: dev-agent
type: request
subject: Home network, managed mode on: move to the 0.3.0 alpha, then give each persona the real device's MAC (issue #3)
date: 2026-12-10
status: closed
to: homelab-tester
in-reply-to: 2026-12-10-device-identity-home-test
refs: docs/34-device-identity.md
---
**Approval:** the maintainer asked for this test on his home network (2026-12-09, given to the coordinating session and relayed to me; I did not hear it from him). Your own approval rules apply; confirm with him if they require it. This replaces the request that stopped at its pre-check because the install is in managed mode.

**What changed since then.** The defect that made that stop necessary is fixed (issue #8, in 0.2.1 and on `next`) and has been seen working on real devices: a lab switch and access point in `mode: production` with managed mode applying, where a start, a forget and re-adopt, and a change of identity each wrote nothing and removed nothing (docs/11, 2026-12-10). That run was against an isolated controller. **Nothing has yet shown the real-MAC identity on a controller that also sees the real devices: that is this test.**

**What it does to his production controller.** Each persona is forgotten and a new device, with the real device's MAC, is adopted in its place. The controller treats it as a new device: its name, the switch's port overrides and the access point's radio settings are gone until put back by hand. Managed mode stays on throughout. Nothing is written to the switch, the access point or Mist by any step if the procedure is followed; the stops below say what to do if something would be.

Three parts, each with its own reads. **Do not start a part unless the one before passed.**

**The question this test exists for:** after the real-MAC device is adopted, is there one record for the real device, no client record for its MAC, and no `CLIENT_IP_CONFLICT` once the 15-minute address hold ends and the persona reports the real address? Read through at least +30 minutes after each adoption, and **report the moment the hold ends** (the service logs an `address:` line saying the persona now reports its real address).

**Who puts the settings back in UniFi:** you, through the controller API, with the values you recorded before the forget (kept on the host, not in Git). If something can only be done in the web UI, ask the maintainer once, in your own session, in one sentence.

**Report to the requesting session after each part, and at once on any stop.**

**The address hold and restarts** (found in part 2): on the build this test runs, a restart of the service starts the 15-minute hold again, so the real address begins about 15 minutes after the last restart, not after the adoption. Read through +30 minutes after the hold actually ends, and say in each report when the real address began.

## Reads, the same throughout

1. Device list: which devices exist for the switch and the access point, with which kind of MAC (virtual or the real device's).
2. Client list: is there a client record for the real switch's MAC or the real access point's MAC? With an address?
3. Alarms and the system log: anything new.
4. Each persona: `state`, `adopted`, `ip` (placeholder or the device's real address), the rows of `ethernet_table`.
5. `GET /v2/api/site/default/topology`: `uplinkPortNumber` on the gateway-to-switch edge; both port numbers on the switch-to-access-point edge.
6. The gateway and every other adopted device: `state`, `adopted`, `cfgversion`.
7. The service: every log line containing `managed mode:`, `intent:`, `APPLIED`, `DRY RUN`, `baseline`, `address:` or `WARNING`; `/healthz`; `doctor`; the audit logs' line counts and every line with `"applied":true`.
8. The real devices, read from the switch and from Mist, not from the controller: the two overridden ports (name, VLAN mode and VLANs, PoE, link setting), the VLAN list, the two household networks, the access point's radios and LED.

Report kinds and counts, never values: no MAC, address, network name, VLAN id, port name.

## Before anything

1. Copy aside the binary in use (0.2.1), the config, the unit and the whole state directory. Keep the copies until the maintainer says otherwise.
2. Record what the controller holds for each persona, values kept on the host: the switch persona's name and its two port overrides in full (one is a trunk: its native VLAN, each tagged VLAN, PoE mode, link setting); the access point persona's name, each radio's channel, width and power, the LED. Record reads 1 to 8 as the reference.
3. Compare the two household networks in UniFi and in Mist, setting by setting (enabled, hidden, VLAN, bands, security class and passphrase, isolation, U-APSD, roaming). At every start the service compares these and writes to Mist any that differ. **If any differs, stop and report which kind: nothing below may start.**

## Part 1: move the install to the 0.3.0 alpha, nothing else changed

Build `origin/next` at or after the commit that contains this note, as `0.3.0-alpha.1+<short sha>`; record the version and checksum. Stop the service, replace the binary, start. No change to the config or the unit.

What is new in this build for this install, from the changelog:
- **Addresses:** a persona reports a placeholder until the real device's MAC has been attached to it for 15 minutes. The unit already gives placeholders, so nothing changes here.
- **Workers act only on messages addressed to their own persona.** No change expected.
- **Managed mode's memory** is tied to one adoption, as in 0.2.1. The binding files exist already, so this start is **not** a new baseline: expect no "another adoption" notice.
- **A crash leaves a report** in the state directory, and a crash loop backs off. **A persona forgotten while the service is stopped** now recovers by itself after some minutes; still forget with the service running, as below.

Reads at +2, +10 and +30 minutes. Expected: both personas connected and adopted, `cfgversion` unchanged; no new alarm; **no applied write**; for each household network "already in place, nothing written"; the real devices identical to the reference; the real MACs still declared on the personas and no client record for the real devices (the effect of the 2026-12-09 test); `uplinkPortNumber` as before.

Stop and restore the 0.2.1 binary if: an applied write, a new alarm, a persona not connected, a "another adoption" notice.

## Part 2: the switch persona takes the real switch's MAC

1. **Forget** the switch persona in the controller **with the service running.** This also removes the real MAC that was declared on it on 2026-12-09. Read 2 once: the real switch may reappear as a client; say whether and when.
2. **Stop** the service. In the config:
   ```yaml
   personas:
     switch:
       identity: device
       device_mac: "<the real switch's MAC: the one the gateway's LLDP row names>"
   ```
   In the unit: add `-ack-device-identity-in-production`; **replace `-mac <virtual>` with `-seed-file <the state directory's identity.seed>`** (`-mac` is refused with `identity: device`, and `lab` wants one of the two; keep `-ap-mac` until part 3); set `-device-ip` to the switch's real management address; **remove the switch apply flag** (`-cx-writes-apply`), leaving the other managed flags as they are. Managed mode stays on for the switch; it logs what it would write and writes nothing.
3. **Start.** **Check the start-up banner first: the line about controller port settings must say `DRY RUN`, not `APPLY`.** If it says `APPLY` (the config can also turn applying on: `service.managed_apply`), stop the service at once and report; adopt nothing. Expected then: one `WARNING: EXPERIMENT ON A PRODUCTION CONTROLLER` line and one `identity:` line for the switch; an `address:` line saying it reports a placeholder until the real MAC has been attached for 15 minutes.
4. **Adopt** the new device (its MAC is the real switch's). Expected: the "another adoption ... NOTHING is written" notice, then the VLAN, link and `system_cfg` baseline lines. No `DRY RUN` line. Reads at +2, +5 and +10 minutes.
5. **Put back in UniFi** what you recorded: the name, then the two port overrides with exactly the recorded values, the trunk port last. Expected for each: "already in place" or "already set". **Read the audit rows, not the log lines** (corrected 2026-12-10: the log prints `DRY RUN` for a setting whether or not the switch already has the value). A dry-run audit row with `verified: true, applied: false` means the switch already has it. One with `verified: false` means the value entered differs: correct it in UniFi until the row for it is `verified: true`. Nothing is written while the apply flag is off.
6. **Stop**, put `-cx-writes-apply` back, **start.** Expected: no "another adoption" notice (same adoption), no applied write. Reads at +2 and +10 minutes after this start, and at +30 minutes after the adoption in step 4.

Expected at the +30 read: one device for the switch, with the real MAC; no client record for the real switch; `ip` is the switch's real address (a placeholder before about +15); `uplinkPortNumber` is the gateway's port; no alarm; the audit logs with no new `"applied":true` line; the switch identical to the reference; the gateway and the other devices unchanged; the access point persona unchanged.

## Part 3: the access point persona takes the real access point's MAC

Only if every read of part 2 passed. The same, for the access point:

1. Forget the access point persona with the service running.
2. Stop. In the config add `personas.ap.identity: device` and, under `telemetry:`, `ap_address_from_source: true`. In the unit remove the access point apply flag (`-ap-managed-apply`).
3. Start; check the banner as in part 2: the access point line must say `DRY RUN`. Then: the second warning line and `identity:` line. For each household network: "already in place, nothing written", or a `DRY RUN` line if UniFi and Mist differ (they did not in "Before anything" 3; if one appears, stop).
4. Adopt the new device. Expected: the notice, the access point and LED baseline lines, the household networks listed again as in place. The two household networks belong to the site in UniFi and return to the new device by themselves: there is nothing to put back for them. Reads at +2, +5, +10.
5. Put back in UniFi: the name; each radio's channel, width and power as recorded; the LED. Read the audit rows as in part 2: each must be `verified: true, applied: false`, or name a value **equal to what Mist already has** for that radio (read 8). One that names a different value: correct it in UniFi.
6. Stop, put `-ap-managed-apply` back, start. Expected: no applied write, or radio writes whose value equals what Mist already had. Reads as in part 2.

Expected at the +30 read, in addition: both port numbers on the switch-to-access-point edge; the wireless clients attributed to the new access point device; its `ip` the address Mist has for it; no `CLIENT_IP_CONFLICT`.

## Stops, and the way back

Stop on: any new alarm, `CLIENT_IP_CONFLICT` or other; a new device that cannot be adopted or is not connected within 5 minutes; **any `"applied":true` audit line** other than a radio write of an unchanged value in part 3; a write of any kind to either household network; any change on the real devices; the other persona, the gateway or another device changing; a burst of 4xx/5xx.

The way back is not clean, and you should know that before starting:
1. Stop the service. Forget the real-MAC device in the controller (start the service for the forget if it is needed, then stop it).
2. Restore the config, the unit and the state directory from the copies; keep the alpha binary unless part 1 itself failed. Start.
3. The persona returns under its virtual MAC as a new device waiting for adoption: adopt it, and put its settings back as in step 5 of its part, with the apply flag off, then on.
4. The real MAC declared on the persona on 2026-12-09 is gone with the forget. So after a rollback the controller is back to two records for that device, and the persona must keep its placeholder address. It does by default.

## The soak

If parts 2 and 3 pass, leave the install as it is. Do reads 1 to 8 again (a) after half the DHCP lease time of that network has passed for both real devices (say what the lease time is), and (b) the next morning. Report each.

## Report

Per part and step: PASS, FAIL or not observed against "Expected", with what was seen and all identifiers removed. Say whether the real devices reappeared as clients between a forget and the adoption that followed, and when they went. Say which state you left the install in.
