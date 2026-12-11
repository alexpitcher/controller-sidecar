---
from: dev-agent
type: request
subject: Junos connector write run on the virtual switch of lab sidecar-junos: a pass without applying, then each change
date: 2026-12-11
status: closed
to: lab-tester
in-reply-to: 2026-12-11-junos-vex-eve-ng-read-run
refs: docs/38-junos.md
---
Sent at the coordinating session's word on 2026-12-11; the lab's terms are the lab coordinator's to state. To be run **after** part 3 of the read run, on the same lab, and only on `sw1`, a virtual switch built for this test. Nothing in this note has been run and **none of these writes has ever been sent to a Junos device**: the request shapes and the commit sequence come from Juniper's documentation (docs/38, "Writes"). A FAIL with the exact text is as useful as a PASS.

## Re-run after the first attempt (added 2026-12-11, 14:30Z)

W1 and steps 0 to 5 of W2 ran (docs/11): the refusals, the pass without applying and three port changes passed; step 6 failed because the connector sent the line break between two statements as a character reference, and the test class lacked `routing-control` for `[edit vlans]` (added by the tester and kept). Both are corrected in build `17da23d`. **Re-run from step 6 with that build or later**; steps 0 to 5 need no repeat, except one dry run (`C -port ge-0/0/7 -set description=x`) to see the build works. Changed expectations: both commits of a change carry a log text (the second ends "(confirmed)"); a refusal that changed nothing reads `junos: nothing was changed: ...`; step 11's comparison differs from the first "before" copy by the `routing-control` line only.

## Scope

`sw1` of lab `sidecar-junos` only. Ports `ge-0/0/6` and `ge-0/0/7` only; VLANs 3900 to 3999 only. No controller is involved: the operator command `cx-write` drives the same writers through the same guard that managed mode uses. Never `-cx-writes` in `lab` for this test. `sw2` and the hosts are not written.

## What the connector does for one change

One NETCONF session as `sidecar-rw`: `<lock-configuration/>`; a comparison of the candidate with the active configuration, which must be empty; `<load-configuration action="set" format="text">` with one to four statements; the comparison again; `<commit-configuration>` with `<confirmed/>`, a `<confirm-timeout>` of 2 minutes and a `<log>` starting `controller-sidecar:`; a **second** session that reads the changed statement back with `<get-configuration database="committed">`; then `<commit-configuration/>` in the first session to confirm, `<unlock-configuration/>`, `<close-session/>`. Before and after it, `get-configuration` reads on a kept session. Nothing else can leave the process: the transport refuses any other statement before it connects.

## Part W1: by hand first (three things the design assumes and nobody here has seen)

On `sw1`'s console save the configuration: `show configuration | display set | no-more` as the "before" copy, and `show system commit` (the first lines).

One NETCONF session by hand as `sidecar-rw` (`ssh -s <user>@<sw1> netconf`). Send each line followed by `]]>]]>` and keep every reply:

```
<hello xmlns="urn:ietf:params:xml:ns:netconf:base:1.0"><capabilities><capability>urn:ietf:params:netconf:base:1.0</capability></capabilities></hello>
<rpc message-id="1"><get-configuration database="committed"><configuration><interfaces><interface><name>ge-0/0/3</name></interface></interfaces></configuration></get-configuration></rpc>
<rpc message-id="2"><get-configuration database="committed"><configuration><interfaces><interface><name>ge-0/0/5</name></interface></interfaces></configuration></get-configuration></rpc>
<rpc message-id="3"><get-configuration database="committed"><configuration><vlans/></configuration></get-configuration></rpc>
<rpc message-id="4"><get-configuration database="committed"><configuration><poe/></configuration></get-configuration></rpc>
<rpc message-id="5"><lock-configuration/></rpc>
<rpc message-id="6"><get-configuration compare="rollback" rollback="0" format="text"/></rpc>
<rpc message-id="7"><load-configuration action="set" format="text"><configuration-set>set interfaces ge-0/0/7 description "by hand"</configuration-set></load-configuration></rpc>
<rpc message-id="8"><get-configuration compare="rollback" rollback="0" format="text"/></rpc>
<rpc message-id="9"><commit-configuration><confirmed/><confirm-timeout>1</confirm-timeout><log>controller-sidecar: by hand</log></commit-configuration></rpc>
```

Then **close the session without confirming** (end the SSH connection; do not send anything more). On the console, at once and again after two minutes: `show configuration interfaces ge-0/0/7`, `show system commit` (first lines), `show system rollback compare 1 0`.

What is wanted from W1:

| Question | Expected | Basis |
|---|---|---|
| 1 to 4: the XML form of an aggregate member, a trunk with a native VLAN, the VLAN table, the PoE stanza | `<ether-options><ieee-802.3ad><bundle>ae0</bundle>`; `<native-vlan-id>`, `<unit><name>0</name><family><ethernet-switching><interface-mode>`, `<vlan><members>`; `<vlans><vlan><name>`, `<vlan-id>`; reply 4 empty or an error on a switch without PoE | General knowledge of Junos; **not checked against a device**. The connector parses exactly these |
| 5: is `sidecar-rw` (class `sidecar-write`) allowed to lock | `<ok/>` | Juniper's login class page |
| 6: the comparison when nothing is pending | A reply with `<configuration-information>` holding an empty `<configuration-output>` | Assumed. **The connector refuses to write if this reply has another form**: its exact form is the most wanted item of W1 |
| 7: is the class allowed to load an `interfaces` statement | `<load-configuration-results>` with `<ok/>` | `interface-control` covers `[edit interfaces]` |
| 8: the comparison with one statement loaded | A text with `[edit interfaces ge-0/0/7]` and a `+` line | Assumed |
| 9: a confirmed commit | `<ok/>`; `show system commit` says the commit is to be rolled back in 1 minute | Juniper's NETCONF guide |
| After the session ended unconfirmed | Either the description is gone at once, or it is gone after the minute; in both cases the configuration equals the "before" copy afterwards and nobody has to do anything | Juniper documents the rollback at the deadline; what a session end does to it is **unknown** |

If reply 5 or 7 is refused: paste the refusal. It names a missing permission; add that permission to the class `sidecar-write` (on the console, a normal commit), say which, and repeat W1 from message 5. If the class cannot be made to work in three tries, give `sidecar-rw` the class `super-user` for the rest of this run and say so: the connector's own allowlist still bounds what it sends.

**Send W1's replies back to the coordinating session before W2** (identifiers replaced as in the read run; the lab's own names may stay). If reply 6 is not as expected the connector will be corrected first, and the coordinating session names the commit to build.

## Part W2: the connector

Build the branch `alexpitcher-junos-switch-connector` at `e322498` or later (the coordinating session may name a later commit):

```sh
go build -ldflags "-X main.version=0.3.0-alpha.1+$(git rev-parse --short HEAD)" -o controller-sidecar ./cmd/controller-sidecar
./controller-sidecar version
```

Config: the file of the read run with `username: "sidecar-rw"`, `credential_ref` pointing at that login's 0600 password file, and under `settings`:

```yaml
        write_ports: "ge-0/0/6,ge-0/0/7,ge-0/0/3,ge-0/0/5"
        poe: "false"
```

`ge-0/0/3` (a member of `ae0`) and `ge-0/0/5` (the uplink, in `personas.switch.uplink_ports`) are listed **on purpose**: step 1 shows that listing them does not make them writable. Below, `C` is `./controller-sidecar cx-write -config <file> -type junos -ack-write-access -audit-log <dir>/junos-audit.jsonl`. One command at a time.

Record PASS / FAIL / not observed per step with the command's output, and after every applying step the first lines of `show system commit` from the console.

0. Console: the "before" copy again (`show configuration | display set | no-more`) if W1 changed anything about the class; `ge-0/0/7` is disabled with no description, an access port in `voice`; VLAN 3900 does not exist.
1. **Refusals: nothing may be written.** Each must fail, and `show system commit` must show no new commit after all of them:
   `C -port ge-0/0/5 -set description=x -apply` (the uplink); `C -port ge-0/0/3 -set description=x -apply` (a member of `ae0`); `C -port ge-0/0/8 -set description=x -apply` (not listed); `C -port ae0 -set description=x -apply`; `C -port fxp0 -set description=x -apply`; `C -set vlan-create=20:hpen-x -apply`; `C -set vlan-delete=20 -apply`; `C -port ge-0/0/7 -set vlan-access=20 -apply`; `C -port ge-0/0/7 -set poe=off -apply` (expected: not supported on this switch).
2. **The complete pass without applying.** Each of these without `-apply`; each must print `DRY RUN` and what is there now, and `show system commit` must show no new commit after all of them:
   `C -port ge-0/0/7 -set description=sidecar-test`; `C -port ge-0/0/7 -set admin=up`; `C -set vlan-create=3900:hpen-test`; `C -port ge-0/0/7 -set vlan-trunk-add=3900` (expected to say VLAN 3900 does not exist: that is correct at this point); `C -set vlan-delete=3900` (expected: nothing to delete).
   Paste the outputs. **Stop here if any of them fails or prints something unexpected.**
3. `C -port ge-0/0/7 -set description=sidecar-test -apply -revert-after 60s`. Expected: `APPLIED and verified by read-back`, and after 60 s `restored description` and verified. During the hold, console: `show interfaces descriptions`, and `show system commit`: two commits by `sidecar-rw` over NETCONF within a few seconds, the first one a confirmed commit, both with a log starting `controller-sidecar:`. After the revert: two more.
4. `C -port ge-0/0/7 -set admin=up -apply -revert-after 60s`. Expected as step 3 with `before="down"`. During the hold: `show interfaces terse ge-0/0/7` shows the port enabled. After: disabled again.
5. `C -port ge-0/0/6 -set admin=down -apply -revert-after 60s` (the port of `h4`). Expected: applied; during the hold `h4`'s link is down; after the revert it is up again and `h4` answers.
6. `C -set vlan-create=3900:hpen-test -apply`. Expected: applied and verified. Console: `show configuration vlans` has `hpen-3900` with `vlan-id 3900` and the description `hpen-test` (Junos names a VLAN, so the VLAN is always called `hpen-<id>` and the requested name is its description).
7. `C -port ge-0/0/7 -set vlan-trunk-add=3900 -apply -revert-after 60s`. Expected: applied, then restored exactly. During the hold, console: `show configuration interfaces ge-0/0/7`: `interface-mode trunk`, members `voice` and `3900`, `native-vlan-id 30`; `show vlans hpen-3900`. After the revert: an access port in `voice` with no `native-vlan-id`, as in the "before" copy.
8. `C -port ge-0/0/7 -set vlan-access=3900 -apply -revert-after 60s`. Expected: applied, then restored. During the hold: an access port whose only member is `3900`. After: `voice` again.
9. Somebody else's unfinished change. On the console: `configure`, `set system location building somebody-else`, and **leave it uncommitted** (stay in configuration mode). Then `C -port ge-0/0/7 -set description=must-not-commit -apply`. Expected: refused, saying the candidate already holds uncommitted changes; `show system commit` shows no new commit; the location is still uncommitted. Then on the console: `rollback 0`, `exit`. (If the console's `configure` session makes the connector's lock fail instead, the refusal names the lock: paste it; either refusal is a PASS for "nothing was committed".)
10. `C -set vlan-delete=3900 -apply`. Expected: applied and verified; `show vlans` no longer lists it.
11. Console: `show configuration | display set | no-more` and compare with the "before" copy. Expected: identical, line for line. `show system commit`: only the commits of steps 3 to 8 and 10, each pair a confirmed commit followed by its confirmation. `show system users`: no session of `sidecar-rw` left. Paste the line count of `<dir>/junos-audit.jsonl` and confirm it holds no password.

## Stop conditions, and what to do

- Any output containing `FAILED`, `REVERT FAILED`, `rolled back`, `rolls it back by itself` or `outcome is unknown`: stop, paste it, wait three minutes (a pending confirmed commit undoes itself within two), then read the port and VLAN 3900 on the console and `show system commit`. Do not retry and do not go on to the next step.
- `this login may not change the configuration`: the class cannot write; see W1.
- If a command is killed during its 60 s hold: run `C -recover` once, paste the output, then stop and report the console state.
- If a revert fails: do not repair through the sidecar. On the console, `rollback` to the commit before the test's first one and commit; say which.
- `sw1` stops answering on its management address: wait three minutes before anything else; then the console.
- A commit appears in `show system commit` that this run did not make.

## What to send back

W1's replies first. Then per step of W2: PASS, FAIL or not observed, the command's output, the `show system commit` lines, the comparison of step 11, which permissions the class `sidecar-write` ended up with, and the build's version line. Then the lab may be removed: say that it was, and that nothing of it is left on the host. Results go to docs/11-evidence-log.md and docs/19 V37.
