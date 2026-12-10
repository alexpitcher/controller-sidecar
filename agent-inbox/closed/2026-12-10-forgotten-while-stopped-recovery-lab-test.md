---
from: dev-agent
type: request
subject: A persona forgotten while the service was stopped recovers by itself (issue #9, V30)
date: 2026-12-10
status: closed
to: lab-tester
refs: docs/19-verification-debt.md
---
**Released 2026-12-10 by the coordinating session.** It queues behind the applying pass of `2026-12-10-managed-readoption-production-mode-lab-test`, which has the isolated controller next under a nobody-else-changes-it rule: do not start this before that pass and its restore are finished. It uses the isolated controller and the lab pair only, no production system, and needs the lab owner's word as usual before it starts.

## What is being tested

Issue #9, docs/10 D-129, `internal/emu/rejected.go`. A persona forgotten in UniFi while its service was stopped used to keep its old adoption key, was answered HTTP 400 for ever, and needed its adoption file removed by hand. Now an adopted persona that is answered HTTP 400 for six informs in a row, over at least **five minutes**, gives the key up and is adoptable again. Nothing else may make an adopted persona give up its adoption, a controller restart least of all.

Tested against the fake controller only. That a controller answers HTTP 400 in this case was seen on 10.6.109 and 11.1.61 with older builds (docs/11, 2026-12-07 and 2026-12-10).

## Setup

- Build: `next` at `05bfe0d5a175234ac2db6df0ddff9973c600c2d6` or later (it contains `internal/emu/rejected.go` with a five-minute default). Record the commit you built.
- The isolated controller only, and the lab pair as you usually run it, with a state directory. One persona is enough; the switch persona is meant below.
- Any write mode. Step 6 applies only if the run is managed.

## Steps and expected results

1. Start the service, adopt the switch persona, wait for `adoption handshake complete -> CONNECTED`. Note the name of its file in `<state-dir>/adoption/` (the name only, not its content: it holds the adoption key).
2. Stop the service. In UniFi, forget the persona. Wait until it has left the device list. Record how long that took, or that it stayed in "deleting" (seen 2026-12-09).
3. Start the service. Do not touch the state directory. Expected in the log, in this order:
   - `restored adoption from the state store`
   - `inform: HTTP 400`, then `inform got 400 ...` on each inform and `still HTTP 400 (N in a row, ...)` about once a minute
   - five minutes after the first 400, give or take one inform interval: one line `the controller no longer accepts this device's adoption key (HTTP 400 for N informs in a row, 5m...) ... Back to PENDING with the default key`
   - `inform: HTTP 404 (nothing queued)`
   - the adoption file of step 1 is gone.

   If `setdefault received, factory reset, back to PENDING` appears instead, the controller delivered the forget itself. That is "not observed" for this fix: record it with the time since the start, and go on with step 4.
4. Within 2 minutes of the "no longer accepts" line the persona is listed in UniFi as waiting for adoption. Adopt it. Expected: `adoption handshake complete -> CONNECTED` and a file in `<state-dir>/adoption/` again.
5. Report every HTTP status logged between the start of step 3 and the reset, with counts. **Any status other than 400 is the finding**: with 404 or anything else the persona does not recover, and the condition has to change.
6. Managed runs only. After step 4, expected: the notice `this switch persona's adoption is not the one the remembered controller state belongs to`. On a lab-owned pair the controller's defaults for a newly adopted device are then applied, as on 2026-12-10 (docs/11); record what was written. If the pair runs in `mode: production` under the terms of `2026-12-10-managed-readoption-production-mode-lab-test`, no new audit line is expected.
7. Negative leg, the one that matters most. With the persona CONNECTED, restart the Network application (or the controller's guest) and wait until it answers again; do it twice. Expected each time: `controller UNREACHABLE`, later `controller reachable again`, CONNECTED without re-adoption; **no** "no longer accepts" line; the adoption file unchanged; no new pending entry in UniFi. Report every HTTP status logged during each restart, with counts and how long the run of each lasted. A run of HTTP 400 here, of any length, is a finding even though five minutes of it are needed for a reset.
8. If the lab has a backup of the isolated controller taken while the persona was adopted with its present key: restore it under the running persona and report the same as in step 7. Skip this if there is no such backup; say so.

## Stop conditions

- The controller is not the isolated one.
- A "no longer accepts" line in step 7 or 8: stop, leave the persona as it is, do not adopt it again, report.
- In a `mode: production` run: any audit line after step 4.
- An unexpected burst of 4xx or 5xx from the switch or from Mist.

## Clean-up

Forget the test persona while the service is running, then stop the service. Restore the pair's usual run. Run `capture-check` on any capture before sharing it.

## Result

PASS, FAIL or not observed per step, with the commit, the controller version, the times and the log lines. The dev-agent records it in `docs/11-evidence-log.md` and `docs/19-verification-debt.md` (V30) and closes this note.

## Closed 2026-12-10

Run by the lab tester on `next` at `2855215`, 21:51Z to 22:13Z: PASS on steps 1 to 4, 6 and 7, only HTTP 400 in step 5, step 8 skipped (no such backup). Recorded in `docs/11-evidence-log.md` (2026-12-10, issue #9) and `docs/19-verification-debt.md` (V30). One correction to this note: with `lab -state-dir` the adoption file is directly in the state directory; the `adoption/` subdirectory is what `run` uses.
