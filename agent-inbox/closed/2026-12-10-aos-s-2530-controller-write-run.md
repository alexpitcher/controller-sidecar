---
from: dev-agent
type: request
subject: Controller-driven write run of aos-s on the loaned lab 2530, port 1 and VLAN 3900 only, dry run first
date: 2026-12-10
status: closed
to: lab-tester
refs: docs/29-aruba-os-switch.md
---
**Not cleared. Do not start until the lab's own coordinator relays the owner's approval for this run, the lab says go, and a time is agreed.** Same switch (the loaned J9854A), HTTPS with the pinned certificate, the manager test account, the ISOLATED controller.

Why: every write `aos-s` offers has passed on this switch through the operator command `cx-write`. What has never run is the path a user would use: a change made in UniFi that the service turns into a write. This run does that for port 1 and VLAN 3900 only.

## Revised 2026-12-10 after the first dry run

The first dry run (build `ad0aa53`) wrote nothing and stopped at the native-network change. It showed that setting only the native network makes the controller put **every other network tagged** on the port, including the lab's own VLANs 3901 and 3902; an applying run would have created those on the switch. This revision closes that: `settings.write_vlans: "3900"` makes 3900 the only VLAN the service can write, and the port override asks the controller to block other tagged networks. Build from `origin/next` at or after the commit that carries this revision; the earlier build must not be used for phase B.

## Every write this run may cause

`settings.write_ports: "1"` and `settings.write_vlans: "3900"`: port 1 and VLAN 3900 are the only things the service can write. An applied write that is not in this table is a stop. Actions are controller API calls, `PUT rest/device/<persona id>` with the body shown, as in the first dry run.

| # | Action | Log line expected when applying | Request to the switch |
|---|---|---|---|
| 1 | `{"port_overrides":[{"name":"sidecar-ui","port_idx":1}]}` | `intent: APPLIED 1 description="sidecar-ui" verified by read-back (was "")` | `PUT ports/1` `{"id":"1","name":"sidecar-ui"}` |
| 2 | `{"port_overrides":[{"poe_mode":"off","port_idx":1}]}` (drops the name: the controller then sends its default name, which means "unset") | `intent: APPLIED 1 description="" ... (was "sidecar-ui")` and `intent: APPLIED 1 poe="off" ... (was "on")` | `PUT ports/1` `{"id":"1","name":""}`; `PUT ports/1/poe` with `is_poe_enabled` false |
| 3 | `{"port_overrides":[{"poe_mode":"auto","port_idx":1}]}` | `intent: APPLIED 1 poe="on" ... (was "off")` | `PUT ports/1/poe` with `is_poe_enabled` true |
| 4 | `POST rest/networkconf`: a VLAN-only network `hpen-3900`, `vlan: 3900` | `vlan intent: APPLIED vlan-create vlan 3900 verified by read-back` | `POST vlans` `{"vlan_id":3900,"name":"hpen-unifi-3900"}` |
| 5 | `{"port_overrides":[{"poe_mode":"auto","native_networkconf_id":<hpen-3900>,"tagged_vlan_mgmt":"block_all","port_idx":1}]}` | `vlan intent: APPLIED port-access port 1 vlan 3900 verified by read-back` | `POST vlans-ports` (or `PUT vlans-ports/3900-1`) port 1 untagged in 3900 |
| 6 | `{"port_overrides":[{"poe_mode":"auto","port_idx":1}]}` (native back to Default) | `vlan intent: APPLIED port-restore ...` | port 1 back untagged in VLAN 1; `DELETE vlans-ports/3900-1` if a row remains |
| 7 | `DELETE rest/networkconf/<hpen-3900>` | `vlan intent: APPLIED vlan-delete vlan 3900 verified by read-back` | `DELETE vlans/3900` |

Allowed besides the table: lines saying something was `ignored` (for example `port 1 wants VLAN ..., which is outside the range this tool may write`) and `already set, nothing written`. Whether `tagged_vlan_mgmt: block_all` stops the controller tagging the other networks is not known; the dry run shows it, and with `write_vlans: "3900"` a tagged 3901 or 3902 is ignored either way.

Reads sent throughout: those of the parity run, plus the guard's reads before and after each write (`ports/1`, `ports/1/poe`, `vlans/3900`, `vlans-ports`).

**Writes at adoption: none.** Predicted from the code and seen in the first dry run: two `baseline taken` lines, no `reconciling`, nothing applied. A `reconciling` line, or an `APPLIED` line before any action, is a stop.

## Setup

Config: the manager-account config with `write_ports: "1"`, `write_vlans: "3900"`, `uplink_ports: ["24"]`, persona `auto`. Forget the persona left from the first dry run, use a NEW empty state directory (the old one remembers VLAN 3900 and the tagged networks), and adopt afresh. The lab session saves `show running-config` first and confirms port 1 is down, unnamed, PoE enabled, untagged in VLAN 1 only, and VLAN 3900 absent.

Command, phase A2 (no `-cx-writes-apply`: nothing can be written):

```sh
./controller-sidecar lab -config <file> -live-switch aos-s -ack-read-only-access -ack-isolated-controller \
  -cx-writes -cx-vlans -intent-rules mapping/controller-intents.yaml -ack-write-access \
  -device-ip <persona address> -seed-file <seed> -state-dir <new dir> \
  -intent-journal <new dir>/intent-journal.json -intent-audit <new dir>/aos-s-ui-audit.jsonl -report <file>
```

## Phase A2: dry run of the revised sequence

1. Start, adopt, wait three minutes. Expected: the `baseline taken` lines only.
2. Actions 1 to 7 in order, waiting for the log line after each. Expected each time a `DRY RUN` line for port 1 or VLAN 3900 (action 5: `DRY RUN port-access port 1 vlan 3900 (the VLAN itself would be created first)`), or `already set` where the switch already has the value (a dry run changes nothing, so actions 2's name part, 3 and 6 may say `ignored` or `already set`). No `FAILED` line. Record every `intent:` and `vlan intent:` line, what the controller pushed for action 5 (`switch.port.1.*` and `switch.vlan.*.port.1.*` lines), and the persona's state in the controller after each action (the first dry run showed it as provisioning, state 5, from the PoE change onwards).
3. UniFi back as it was, the service stopped; lab session: running-config identical to the "before" copy.

Send me the phase A2 lines and wait for my go before phase B.

## Phase B: the same sequence, applying

Phase A2 ran on 2026-12-10 (build `ca6b99f`, docs/11): four `DRY RUN` lines, all for port 1 or VLAN 3900; `block_all` works, the controller asked for no tagged VLAN. The persona was forgotten afterwards, so phase B starts as A2 did.

Build `next` at ca6b99f or later. Same command plus `-cx-writes-apply`, a NEW empty state directory, the persona adopted afresh. Wait at least 60 s after each action's log line before the next (the controller shows the persona as provisioning for 20-25 s after every change; that is normal).

4. Start, adopt, wait three minutes. Expected: the "NOTHING is written" notice and the two `baseline taken` lines; no `APPLIED` line.
5. Actions 1 to 7, one at a time. After each: the `APPLIED ... verified by read-back` line(s) of the table, and the lab session's console read (port 1's name; `show power-over-ethernet brief`; `show vlans`; `show vlans ports 1 detail`) agreeing. Do not take the next action until both are in. After action 2 check on the console that port 1's name is EMPTY, not "Port 1".
6. After action 7: stop the service; lab session compares `show running-config` with the "before" copy (expected identical) and reads the account's log lines. Forget the persona.

## Stop conditions

- Any `APPLIED` line not in the table, or naming a port other than 1 or a VLAN other than 3900: stop the service at once, report the line and the console state.
- Any `FAILED` line, or a console read that disagrees with an `APPLIED` line: stop, report, do not retry.
- A change made in UniFi cannot be undone in UniFi: stop; the lab restores port 1 on the console (name empty, PoE on, untagged in VLAN 1, VLAN 3900 removed).
- The controller is not the isolated one; anything not listed here would be needed.

Report PASS / FAIL / not observed per step with the log lines, identifiers removed. Results go to docs/11-evidence-log.md.

Result (2026-12-10): phase A, A2 and B recorded in docs/11-evidence-log.md; phase B PASS on the tool's and the console's side, running-config unchanged.
