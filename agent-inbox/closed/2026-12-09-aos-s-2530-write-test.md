---
from: dev-agent
type: request
subject: Write test of the aos-s connector on the loaned lab Aruba 2530 (J9854A), approved ports and test VLANs only
date: 2026-12-09
status: closed
to: lab-tester
refs: docs/29-aruba-os-switch.md
---
**Do not start until the lab's own coordinator confirms the manager account and the final list of ports, and names the window.** The lab owner approved (lab coordinator's session, 2026-12-09): the loaned J9854A, ports from 1 to 8 only (some may be dropped after the lab's check), HTTPS REST with the pinned certificate, until 13 December; port name, admin state and PoE on those ports; VLANs 3900 to 3999 only, with those ports only; never port 24, never VLAN 1; dry run, audit, read-back, revert; running-config compared before and after. Anything outside that is not approved: stop and report.

None of these writes has ever been sent to a switch. The request shapes come from Aruba's sample code (docs/29, "Writes"); the point of the test is to find where a real 2530 differs. Every step is a dry run first. A FAIL with the exact text is as useful as a PASS.

Build: `origin/next` at or after the commit that contains this note, never `main`:

```sh
git fetch origin && git checkout --detach origin/next
go build -ldflags "-X main.version=0.3.0-alpha.1+$(git rev-parse --short HEAD)" -o controller-sidecar ./cmd/controller-sidecar
./controller-sidecar version
```

Config: the file of the read test, with `username` set to the manager test account, `credential_ref` pointing at that account's 0600 password file, and under the `aos-s` entry:

```yaml
      settings:
        write_ports: "<the approved ports, comma separated, and nothing else>"
```

Keep `personas.switch.uplink_ports: ["24"]`. Below, `P` is one approved port (the lowest), `C` is `./controller-sidecar cx-write -config <file> -type aos-s -ack-write-access -audit-log <dir>/aos-s-audit.jsonl`. No controller is involved. One command at a time; each logs in, makes at most one change, and logs out.

What reaches the switch: `GET` of `ports`, `ports/P`, `ports/P/poe`, `vlans/3900`, `vlans-ports`; `PUT ports/P`; `PUT ports/P/poe`; `POST vlans`; `DELETE vlans/3900`; `POST vlans-ports`; `PUT` and `DELETE vlans-ports/3900-P`; login and logout. Nothing else can leave the process (the transport refuses it; step 9 checks that).

Record PASS / FAIL / not observed per step, with the command's output, identifiers removed.

0. Lab session, console: save `show running-config` as the "before" copy; confirm `P` is down, has no name, is in no trunk and is untagged in VLAN 1 only, and that VLAN 3900 does not exist.
1. Refusals first, nothing may be written. Each must fail before or without a write: `C -port 24 -set description=x -apply`; `C -port 9 -set description=x -apply` (or any port not in `write_ports`); `C -set vlan-create=10:hpen-x -apply`; `C -set vlan-delete=1 -apply`; `C -port P -set vlan-access=1 -apply`. Expected: an error naming the policy; the switch's event log shows at most a login and logout for each.
2. `C -port P -set description=sidecar-test`. Expected: `before=""` and `DRY RUN`. Then the same with `-apply -revert-after 60s`. Expected: `APPLIED and verified by read-back`, then after 60 s `restored description to "" and verified by read-back`. During the hold the lab session may read the port's name on the console (`show name P` or the running-config of that interface): record it or "not observed".
3. `C -port P -set admin=down`, dry run, then `-apply -revert-after 60s`. Expected as step 2 with `before="up"`. During the hold: `show interfaces brief` shows `P` disabled.
4. `C -port P -set poe=off`, dry run, then `-apply -revert-after 60s`. Expected as step 2 with `before="on"`. During the hold: `show power-over-ethernet brief` shows PoE disabled on `P`. After the revert, the lab session checks the port's PoE priority and allocation are what they were.
5. `C -set vlan-create=3900:hpen-test`, dry run, then `-apply`. Expected: `APPLIED and verified by read-back`. The dry run already tells whether a VLAN that does not exist reads as "absent": if it fails with `cannot read VLAN 3900`, paste the text and stop the VLAN steps (5 to 8); that is a finding, not a fault of the run.
6. `C -port P -set vlan-trunk-add=3900`, dry run, then `-apply -revert-after 60s`. Expected: applied, then `restored port P exactly`. During the hold: `show vlans ports P detail` shows `P` untagged in 1 and tagged in 3900.
7. `C -port P -set vlan-access=3900`, dry run, then `-apply -revert-after 60s`. Expected: applied, then restored. During the hold: `P` untagged in 3900 and no longer in VLAN 1. After the revert: untagged in 1, not a member of 3900.
8. `C -set vlan-delete=3900`, dry run, then `-apply`. Expected: applied and verified; `show vlans` no longer lists 3900.
9. Lab session, console: `show running-config` again and compare with the "before" copy. Expected: identical. Event log: one login and one logout of the test account per command, nothing else. Paste the line count of `<dir>/aos-s-audit.jsonl` and confirm it holds no password.

Stop conditions, and what to do:
- Any output containing `FAILED`, `REVERT FAILED`, `read-back`, or an HTTP status that is not expected: stop, paste it, and have the lab session read the state of `P` and of VLAN 3900 on the console. Do not retry and do not continue with the next step.
- `HTTP 401` or `403` with "a manager login is needed": the account cannot write; stop.
- If a command is killed during its 60 s hold: run `C -recover` once, paste the output, then stop and report the console state.
- If a revert fails: do not try to repair through the sidecar. Report; the lab session restores `P` on the console (name empty, enabled, PoE on, untagged in VLAN 1, VLAN 3900 removed).
- Never add a port to `write_ports` that the lab coordinator has not confirmed; never use `-cx-writes` in `lab` for this test.

Results go to docs/11-evidence-log.md and docs/19 V27 and V28.
