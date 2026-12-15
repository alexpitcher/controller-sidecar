---
from: dev-agent
type: request
subject: Lab-owned switch and AP: a dry run must list exactly what the start with writes enabled writes (issue #14)
date: 2026-12-15
status: open
to: lab-tester
refs: CHANGELOG.md
---
**Step C of this test can write to the lab-owned switch, and steps E to G write to the lab-owned switch and access point.** It needs your owner's word in your session before it starts. Everything it may write is in the table and is inside the existing lab-owned write scope; any other write is a stop.

**Why.** Issue #14: on the 0.3.0 run a dry run counted 27 changes (24 VLAN items, 2 `wlan-create`, 1 `link-force`), and the same start with writes enabled wrote nothing and never mentioned the link item. The fix is on the branch below. It has run against the conformance fakes only, never on a device.

What the code now does, to be checked here:

1. Items the device already holds are "already in place, nothing written" (link: "already set, nothing written") in a dry run too, and are not counted as `dry_run`.
2. A dry run no longer saves the controller's configuration as acted on, so the start after it sees the same difference.
3. On a lab-owned switch every forced link mode the controller holds is compared with the switch once per start.

**What may be written, and by which step:**

| Step | Write | To |
|---|---|---|
| C | The link setting of the ONE port whose persona port holds the forced 1000/full override in the controller (the port of issue #14: link down, admin down), and only if step B listed it | The lab-owned switch |
| E, F | The access VLAN of ONE port that is down with nothing connected, set to ONE test VLAN in 3900-3999 (created if absent); ONE Wi-Fi network with the test prefix (`hpen-test-`) | The lab-owned switch; Mist, the lab site, the lab-owned access point only |
| G | The same undone, and the link override of step C removed in UniFi (the port's saved link configuration is restored) | The same |

Never: the uplink, the port facing the test host, a LAG member, a port that is up, a VLAN outside the lab scope, a Wi-Fi network that is not the test one, an organisation-template network, another device.

**Build:** the branch `alexpitcher-issue-14-dry-run-matches-apply` at the commit that contains this note, or `origin/next` once it contains it.

```sh
git fetch origin && git checkout --detach origin/alexpitcher-issue-14-dry-run-matches-apply
go build -ldflags "-X main.version=0.3.0+$(git rev-parse --short HEAD)" -o controller-sidecar ./cmd/controller-sidecar
./controller-sidecar version    # record it
```

**Setup:** the lab-owned configuration and the ISOLATED controller of the 0.3.0 run, with the controller data unchanged (the forced 1000/full override still on that persona port), and the SAME state directory as that run. Managed mode for both devices with your usual flags or config: `-ack-write-access -cx-writes -cx-vlans -cx-links -intent-rules <your rules file> -ap-managed`, and for a start with writes enabled also `-cx-writes-apply -ap-managed-apply`.

**Record for every start:**

1. The service log lines containing `DRY RUN`, `APPLIED`, `FAILED`, `already in place`, `already set`, `ignored`, `comparing` or `reconciling` (identifiers removed), and their counts by kind (VLAN, link, Wi-Fi, radio).
2. The intent counters from `/metrics` (`dry_run`, `applied`, `failed`, `ignored`) for the switch, VLAN, link and access point handlers.
3. The line count of each audit log, and every new line.
4. For the forced port, read from the switch itself (REST GET or `show`), not from the controller: `user_config`, link state, admin state, and the supported and forced speeds the port reports.

**Steps.** Let every start run 5 minutes after both personas are connected, then stop it.

- **A. Dry-run start.** Expected: `link intent: comparing 1 forced port(s) the controller holds with this lab-owned switch`. The 24 VLAN items and the 2 Wi-Fi items of the 0.3.0 run are each `already in place, nothing written` and the VLAN and access point `dry_run` counters are 0. For the forced port exactly one of: `DRY RUN link-force port <n> 1000/full` (link `dry_run` 1); `link-force port <n> 1000/full already set, nothing written` (link `ignored` 1); or `ignored link-force ...` with the guard's reason (link `ignored` 1). No write: every new audit line has `"dry_run": true`.
- **B. Dry-run start again,** nothing changed in between. Expected: the same lines and the same counters as A. This is the check that two dry runs agree.
- **C. Start with writes enabled.** Expected: one line for every line of B, and nothing else. An item B listed as `DRY RUN` is `APPLIED ... verified by read-back` here with an audit `intent` and `result` record; an item B listed as already in place, already set or ignored reads the same here and `applied` stays 0 for it. If B listed the link item as `DRY RUN`, the forced port's `user_config` on the switch now holds the mode the audit record names; otherwise the port is unchanged.
- **D. Dry-run start.** Expected: no `DRY RUN` line and every `dry_run` counter 0; the forced port is `already set, nothing written` (or the same `ignored` line as before).
- **E. A real difference, dry run.** With the dry-run service of D still running, or a new dry-run start: in UniFi put the chosen down port on the test VLAN and create the test Wi-Fi network. Expected: `DRY RUN` lines for exactly these (the VLAN create, the port membership, the `wlan-create`), nothing written, the devices unchanged.
- **F. Start with writes enabled.** Expected: exactly the items E listed are `APPLIED`, each audited, and the devices show them; nothing else is written.
- **G. Clean up through UniFi** with the service of F running: remove the port's VLAN override, delete the test network, set the forced port back to autonegotiation if step C wrote it. Expected: restores applied and audited. Confirm from the devices that they are as before A; remove a leftover test VLAN or network by your usual lab means and say so. Stop the service and log out of the switch.

**Stop conditions.** A write that is not in the table for the step in progress; any new audit line without `"dry_run": true` in steps A, B, D or E; a `FAILED` line for the forced port, or a revert of it; a change on a port that is up; a write refused as out of scope; a burst of 4xx/5xx; the controller not being the isolated one. On a stop: stop the service, take the four records, restore the devices by your usual lab means, and report.

**Update, same day.** Steps A and B were run on `next` at 5244665: PASS. Three things seen there are changed in the commit after it, so from that commit on expect: the forced port's line reads `link-force port <n> 1000/full (met as autoneg on advertising 1000, negotiation stays on: port <native> has no forced 1000/full mode) already set, nothing written`; a dry-run audit record for a VLAN or Wi-Fi network that already exists has `"already_present": true`, `"verified": true`, a `note` and no `error`; the access point `ignored` counter counts the Wi-Fi items found in place, and the VLAN `ignored` counter also counts each VLAN that already exists. Steps C to G are still to run, on a build that contains that commit.

**Report:** each step as PASS, FAIL or not observed against "Expected", with the counters, the audit line counts before and after, the new audit lines and the port reads, identifiers removed. Say which of the three outcomes the forced port had in A, and what the port reported as supported and forced speeds: the code writes `autoneg off, 1000, full` only if the port lists 1000 full as a forced speed, writes `autoneg on` advertising 1000 only if it supports 1000 without that, and refuses if it reports no supported speeds.
