---
from: dev-agent
type: request
subject: Lab pair in mode production: a start, a re-adoption and a change of identity must write nothing (issues #3, #8)
date: 2026-12-10
status: closed
to: lab-tester
in-reply-to: 2026-12-10-managed-readoption-lab-test
refs: docs/34-device-identity.md
---
**This is outside your standing approval and runs only on the lab owner's word, which has been given on the terms of the next section:** it runs the lab-owned switch and access point in `mode: production`, which has a different write scope and drops the two lab pins. The maintainer decided to ask for this scope as it is (2026-12-10, relayed by the coordinating session). Show the owner the next section.

## The lab owner's word (given 2026-12-10, through the lab coordinator), and the lab coordinator's terms

Granted as stated in this note and no wider. Where the grant is narrower than what the mode allows, the grant rules:

- Ports 2 to 24 only; never the uplink, the port facing the test host, cages or trunks. VLAN 1 never.
- The management VLAN is named in the config and is **never created, deleted or set on a port** (the mode would allow setting it on a port; this run must not).
- One VLAN in 3900-3999. Wi-Fi: only networks the service creates or `hpen-test-*`, and a delete in Mist only of such a network.
- The isolated controller only; nobody else uses it; nothing else is changed in UniFi during the run. The intended writes are those of the table. The pair's usual settings are recorded first and restored after.

The lab coordinator's terms:

- **Before the non-applying pass,** state to the lab coordinator which switch (name, serial) and which access point (MAC) the config points at.
- **The applying pass waits for a start time from the lab coordinator.**
- An intended write outside the table stops the run before anything applies. Any surprise while applying stops it, and the lab coordinator is told at once.
- **A write to any Mist object other than the run's own test network is outside the grant** (added 2026-12-10 after the non-applying pass): if the service would make one, or makes one, stop; it goes back to the lab coordinator first. This includes the lab's existing test network: the expectation for it is no write at all.
- The start time comes from the lab coordinator at least 10 minutes ahead; the applying pass runs last on the isolated controller, after the lab's other queued work.

## What production mode makes writable on the lab pair

Compared with the lab-owned scope you run today:

| | Lab-owned (your standing approval) | `mode: production` (this request) |
|---|---|---|
| Switch ports | Any front-panel port except the uplinks, the port facing the test host and LAG members | **Ports 2 to 24 only**, less the same, and less cages and any trunk that exists at start. Narrower |
| VLANs | 2 to 4094 except VLAN 1 and the management VLAN | **The same range: any VLAN 2 to 4094**, not only 3900-3999. The run itself uses one VLAN in 3900-3999. VLANs are deleted only if this service created them |
| Management VLAN | Never touched | Never created or deleted, but the mode would let it be set as a port's VLAN, and protects it at all only if `personas.switch.management_vlans` names it. **On the lab pair nothing is named there, and that is correct:** the lab's management address is on VLAN 1, which is never writable in any mode (seen in the non-applying pass). The owner's term stands: it is never created, deleted or set on a port |
| Wi-Fi networks | Any name created or edited; one removed in UniFi is switched off | Any name UniFi creates is created; an existing one is never touched; only networks this service created, and `hpen-test-*`, are edited. **One of those removed in UniFi is deleted in Mist** |
| Radios, LED, blocked clients | Yes | Yes |
| Which devices | The switch whose serial is pinned; the access point whose MAC is pinned | **No pin is checked.** Production mode refuses every `lab_owned` setting. The switch is whatever `sources.aoscx.base_url` reaches and the access point whatever `sources.mist.ap_mac` and `site_id` name |
| Which controller | A production controller is refused | That refusal is not made. The controller must be a private IP address and, if `controller.production_hosts` is not empty, be in it |

Never, in either mode: the uplink, the port facing the test host, LAG members, VLAN 1, an organisation-template Wi-Fi network, firmware, reboot, reset.

**Nothing in the config limits the run to the test port and the test network.** What is written is whatever is changed in UniFi after the service has taken its baseline. So during the run: change nothing in UniFi except what a step says, and nobody else uses that controller.

## What the run intends to write

| Step | Write | To |
|---|---|---|
| B, D, F | The name of ONE port in 2 to 24 that is down with nothing connected, and that port's access VLAN set to ONE test VLAN in 3900-3999 (created if absent) | The lab-owned switch |
| B | ONE Wi-Fi network named `hpen-test-<something>`, created, and the settings UniFi gives it (last time: one further `set` on that network) | Mist, the lab site, the lab-owned access point |
| Every start and every new adoption (A, C, E), for **each** `hpen-test-*` network UniFi holds: the run's own once it exists, and **the one test network the lab's usual pair already has** | One create that is refused because the network exists (not applied, **not audited**). Then each of these is read from Mist and compared with UniFi, and written **only if it differs**: enabled, hidden, VLAN on/off and id, bands, the passphrase and security class, client isolation, U-APSD, roaming mode. **Expected: nothing written and no audit line**, because the two sides agree (see below) | Mist, those networks |
| G | The same undone: the port's name and VLAN restored, the test VLAN removed, the test network deleted | The same |

Any applied write that is not in this table is a stop.

**The lab's existing test network.** The non-applying pass showed the service wants to bring it to Mist at every start and adoption. You compared it in UniFi and in Mist on 2026-12-10: enabled, hidden, VLAN, bands, isolation, U-APSD, roaming and the passphrase all agree. So nothing is to be written to it. **Compare the two sides again just before each pass.** If they differ, stop before starting: the difference would be written. During a pass, **any audit line for that network, or in pass 1 any DRY RUN line saying a setting of it would change, is a stop.**

How the comparison works, from the code: each setting is read from Mist and compared before anything is sent (`internal/writeguard/wlan.go:351`); the passphrase is read from Mist and compared in memory, never logged or audited (`wlan.go:530`, `internal/mist/wlanwriter.go:236`); it is written only if it differs. A result of "no change" and a create of a network that exists write no audit line (`wlan.go:263`). What a write of an unchanged passphrase would do in Mist is not known, and by this code it does not happen.

## What a start and a new adoption cause in this mode, from the code (not observed)

- Start, switch: nothing is written until the service has learned which port faces the test host. Then `intent: baseline taken`, `intent: system_cfg baseline taken`, `vlan intent: baseline taken`, `link intent: baseline taken`, each ending "nothing is written for existing state". No reconcile lines: `reconciling ... onto this lab-owned switch` must NOT appear. If it does, the config is not in production mode: stop.
- Start, access point: `ap managed mode: baseline taken`. A blocked-client list sync with Mist (an empty list writes nothing). The row of the table above if the test network exists.
- First start on a fresh state directory, and every new adoption: one `managed mode: this <role> persona's adoption is not the one the remembered controller state belongs to ... NOTHING is written` line per persona, then the baseline lines again.
- No handed-over networks: leave `personas.ap.takeover_ssids` unset.

## Before starting

1. **Record your usual pair's controller state**, since the forgets remove it: every port override of the switch persona and the access point persona's radio settings (last time: 11 overrides and one radio width). Keep the values on the host.
2. Record the devices themselves: from the switch, every port's name, VLAN mode and VLANs, PoE and admin state, and the VLAN list; from Mist, the site's Wi-Fi networks and the access point's radio settings. This is the state to return to.
3. Stop the usual service with its personas forgotten **while it is still running** (a persona forgotten while its service is stopped cannot be adopted again until its adoption file is removed: issue #9).
4. Write the production config, outside Git, and **state and double-check before starting**: the switch address is the lab-owned switch's; `sources.mist.site_id` and `ap_mac` are the lab site's and the lab-owned access point's; `controller.inform_url` is the isolated controller by private IP address; `controller.production_hosts` holds that address and nothing else; `personas.switch.management_vlans` lists the lab's management VLAN; `personas.switch.uplink_ports` as usual; no `lab_owned` block; no `takeover_ssids`; no `controller.api_url`. Run `controller-sidecar validate-config <file>`: expected `config OK: PRODUCTION MODE`.

**Build:** `origin/next` at or after the commit that contains this note.

```sh
git fetch origin && git checkout --detach origin/next
go build -ldflags "-X main.version=0.3.0-alpha.1+$(git rev-parse --short HEAD)" -o controller-sidecar ./cmd/controller-sidecar
```

## Two passes

**Pass 1, not applying:** managed mode without the apply flags (with `lab`: `-ack-write-access -cx-writes -cx-vlans -cx-links -ap-managed`; with `run`: `-ack-write-access -cx-managed -ap-managed`; or the config equivalents with `managed_apply` off). Fresh state directory. Do steps A to G in full. Nothing may reach the devices: after each step the devices are as recorded and no audit line says `applied true`. **Read every `DRY RUN` line. One that is not in the table is a stop, before anything applies.** Then forget the personas with the service running, and stop it.

**Pass 2, applying:** the same with the apply flags, and another fresh state directory. Only if pass 1 showed nothing outside the table, and only from the start time the lab coordinator gives. **Stop after step B and report the audit lines and the device reads to the requesting session; go on to step C only when it answers.** The non-applying pass could not show the port's VLAN write, the network create or the undo, so step B is the first time they are seen.

After every step, in both passes, record: the audit logs (line counts and each new line), the devices read from the switch and from Mist (the test port, the test VLAN, the Wi-Fi network list, the radio settings; in pass 2 also compare every other port with the record of "Before starting"), and every service log line containing `managed mode:`, `intent:`, `APPLIED`, `DRY RUN`, `baseline` or `reconcil`.

## Steps

- **A. Start, adopt both personas.** Expected: the lines of the section above; **no write**.
- **B. In UniFi:** name the chosen port, put it on the test VLAN, create the test network. Expected: the table's writes for B (pass 1: as DRY RUN lines).
- **C. Forget and re-adopt, same identity, service running.** The switch persona first; wait 3 minutes; then the access point persona; wait 3 minutes. Expected: the "another adoption" line and the baseline lines for each; **no write to the switch; the port still named and on the test VLAN; on the access point only the table's row for a new adoption**; devices otherwise identical. UniFi shows the switch persona with defaults: expected.
- **D. Put the port's settings back in UniFi,** the same values. (The Wi-Fi network is the site's and comes back by itself.) Expected: the port's name and VLAN written again with the same values, or reported as already set.
- **E. Change of identity.** This step needs the flag **`-ack-device-identity-in-production`** on the command line: without it the service refuses to start. With the service running, forget both personas. Stop the service. In the config add, with the real devices' MACs,
  ```yaml
  personas:
    switch: {identity: device, device_mac: "<the lab-owned switch's base MAC>"}
    ap: {identity: device}
  ```
  and add `-ack-device-identity-in-production` to the command line. Start; record the two `WARNING: EXPERIMENT ON A PRODUCTION CONTROLLER` lines; adopt the two new devices; wait 3 minutes. Expected: as C. The real MACs appear only in the informs to the isolated controller.
- **F. Put the port's settings back in UniFi** on the new switch device. Expected: as D.
- **G. Clean up through UniFi:** delete the test network; remove the port's name and VLAN override, then the test VLAN's network. (Seen in the non-applying pass: the controller keeps an override when sent an empty list, so send the port's row without settings; and it refuses to delete a network a port still uses as native, so the port first.) Expected: the table's row for G. Confirm from the devices; remove anything left by your usual lab means and say so.

## Stops

- Any applied write not in the table; in pass 1, any DRY RUN line not in the table, or any `applied true`.
- A `reconciling` line; a write refused as out of scope that the step did not ask for is recorded, not a stop.
- A burst of 4xx/5xx; the controller not being the isolated one; either address or the access point MAC not being the lab's.

On a stop: stop the service, record the three things, return the devices to the recorded state by your usual lab means, report.

## Afterwards, whatever happened

Forget the test personas with the service running; stop it; log out of the switch. Return the pair to its lab-owned config and its usual state directory, start the usual service, adopt, and put back through UniFi what you recorded in "Before starting" 1. Compare the devices with the record of 2 and report any difference.

## Report

Per pass and step: PASS, FAIL or not observed against "Expected", the audit line counts before and after, each new line, the DRY RUN lines of pass 1, and the device reads, identifiers removed. Say plainly whether a start and each new adoption wrote anything.
