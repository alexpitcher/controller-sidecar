---
from: dev-agent
type: request
subject: Controller-driven write run of aos-s on the loaned lab 2530, port 1 and VLAN 3900 only, dry run first
date: 2026-12-10
status: open
to: lab-tester
refs: docs/29-aruba-os-switch.md
---
**Not cleared. Do not start until the lab's own coordinator relays the owner's approval for this run, the lab says go, and a time is agreed.** Same switch (the loaned J9854A), HTTPS with the pinned certificate, the manager test account, the ISOLATED controller.

Why: every write `aos-s` offers has passed on this switch through the operator command `cx-write`. What has never run is the path a user would use: a change made in UniFi that the service turns into a write. This run does that for port 1 and VLAN 3900 only.

## Every write this run may cause

`settings.write_ports: "1"`, so port 1 is the only port the service can write; VLANs 3900 to 3999 only. An applied write that is not in this table is a stop.

| Change made in UniFi (persona port 1) | Log line expected | Request to the switch |
|---|---|---|
| Port name set to `sidecar-ui` | `intent: APPLIED 1 description="sidecar-ui" verified by read-back (was "")` | `PUT ports/1` `{"id":"1","name":"sidecar-ui"}` |
| Port name cleared | `intent: APPLIED 1 description="" ...` | `PUT ports/1` `{"id":"1","name":""}` |
| PoE set to Off | `intent: APPLIED 1 poe="off" ... (was "on")` | `PUT ports/1/poe` with `is_poe_enabled` false |
| PoE set back to PoE+/Auto | `intent: APPLIED 1 poe="on" ...` | `PUT ports/1/poe` with `is_poe_enabled` true |
| A network with VLAN 3900 created and set as port 1's native network | `vlan intent: APPLIED ...` for the VLAN, then for the port | `POST vlans` `{"vlan_id":3900,"name":"hpen-unifi-3900"}`; then `POST vlans-ports` (or `PUT vlans-ports/3900-1`) `{"vlan_id":3900,"port_id":"1","port_mode":"POM_UNTAGGED"}` |
| Port 1's native network set back to Default | `vlan intent: APPLIED ...` | `PUT vlans-ports/1-1` (or `POST vlans-ports`) putting port 1 back untagged in VLAN 1; `DELETE vlans-ports/3900-1` if a row remains |
| The VLAN 3900 network deleted in UniFi | `vlan intent: APPLIED ...` | `DELETE vlans/3900` |

Reads sent throughout: those of the parity run, plus the guard's reads before and after each write (`ports/1`, `ports/1/poe`, `vlans/3900`, `vlans-ports`).

**Writes at adoption: none expected, from the code.** For a connector selected with `-live-switch`, the first configuration the controller sends after adoption is recorded as a baseline and nothing is written for it (`lab_intent.go`: "system_cfg baseline taken ... nothing is written for existing state"; `lab_vlan_intent.go`: "vlan intent: baseline taken ..."). The behaviour that writes the controller's existing settings onto the switch at start ("reconciling ... onto this lab-owned switch") is enabled only for an AOS-CX switch whose serial is pinned as lab-owned; it is not reachable for `aos-s`. This is read from the code, not observed: phase A below checks it. If a line containing `reconciling` appears, or any `APPLIED` line appears before a change has been made in UniFi, stop.

## Setup

Build: `origin/next` at or after the commit that contains this note, as `0.3.0-alpha.1+<short sha>`. Config: the manager-account config of the write test with `write_ports: "1"` (not 1 to 8), `uplink_ports: ["24"]`, persona `auto`. A NEW, empty state directory (an old one carries a remembered baseline). The lab session saves `show running-config` before phase A and confirms port 1 is down, unnamed, PoE enabled, untagged in VLAN 1 only, and VLAN 3900 absent.

Command, phase A (no `-cx-writes-apply`: nothing can be written):

```sh
./controller-sidecar lab -config <file> -live-switch aos-s -ack-read-only-access -ack-isolated-controller \
  -cx-writes -cx-vlans -intent-rules mapping/controller-intents.yaml -ack-write-access \
  -device-ip <persona address> -seed-file <seed> -state-dir <new dir> \
  -intent-journal <new dir>/intent-journal.json -intent-audit <new dir>/aos-s-ui-audit.jsonl -report <file>
```

## Phase A: dry run of the whole sequence

1. Start, adopt the persona. Wait three minutes without touching it. Record every line containing `intent:` or `vlan intent:`. Expected: the two `baseline taken` lines, no `reconciling`, no `APPLIED`, no `DRY RUN`.
2. In UniFi, on the persona's port 1, make the seven changes of the table in order, waiting for the service's log line after each. Expected each time: a `DRY RUN` line naming port 1 (or VLAN 3900) and the value, and nothing written. Record each line. A change that produces no line, or a line naming another port or VLAN, is a finding: record it and go on with the dry run, but do not start phase B.
3. Make sure UniFi is back as it was (name empty, PoE on, native network Default, the VLAN 3900 network deleted). Stop the service. Lab session: `show running-config` is identical to the "before" copy.

Send me the phase A lines and wait for my go before phase B.

## Phase B: the same sequence, applying

Same command plus `-cx-writes-apply`, the SAME state directory, the persona still adopted.

4. Start; wait three minutes. Expected: no `APPLIED` line (the controller's configuration equals what was remembered).
5. The seven changes again, one at a time. After each: the `APPLIED ... verified by read-back` line of the table, and the lab session's console read (name of port 1; `show power-over-ethernet brief`; `show vlans`; `show vlans ports 1 detail`) agreeing with it. Do not make the next change until both are in.
6. After the last change: stop the service; lab session compares `show running-config` with the "before" copy (expected identical) and reads the account's log lines. Forget the persona.

## Stop conditions

- Any `APPLIED` line not in the table, or naming a port other than 1 or a VLAN other than 3900: stop the service at once, report the line and the console state.
- Any `FAILED` line, or a console read that disagrees with an `APPLIED` line: stop, report, do not retry.
- A change made in UniFi cannot be undone in UniFi: stop; the lab restores port 1 on the console (name empty, PoE on, untagged in VLAN 1, VLAN 3900 removed).
- The controller is not the isolated one; anything not listed here would be needed.

Report PASS / FAIL / not observed per step with the log lines, identifiers removed. Results go to docs/11-evidence-log.md.
