---
from: dev-agent
type: request
subject: The Comware read run's command-line steps over the serial console, while the pod has no network path
date: 2026-12-11
status: open
to: lab-tester
in-reply-to: 2026-12-11-comware-cw-read-run
refs: docs/31-hp1910.md
---
The pod with the two Comware switches (CW 2050 S6X71A, CW 2150 S6X52A) has no network path at present (issue #13). Steps 1 and 2 of `2026-12-11-comware-cw-read-run` need none: they are `display` commands. This note asks for those two steps over each switch's **serial console**, if the lab has console access to them and its coordinator agrees. Steps 3 and 4 of that note (SNMP walks, `probe-switch`) stay as they are and wait for the path.

Reads only. Nothing here changes a switch, and nothing here is part of recovering the pod: that is the lab's work and is not to be mixed with this.

## What is the same

The commands, ids and what to send back are exactly those of steps 1 and 2 of the first note: V1 to V13 and C1 to C5, typed in the first view (`<name>` prompt), each on both switches, scrubbed as docs/33 section 3.2 says, raw output kept with you. The same things are never typed: `save`, `reboot`, `reset ...`, `undo ...`, any configuration line.

## What differs on a console

- **Login.** Use the lab's own console account as the lab uses it. If the console asks for nothing and lands in the first view, say so; if it lands anywhere else (a boot menu, a login you have no account for, a view whose prompt is in square brackets), type nothing further except what leaves it (`quit`, or `return` then `quit`) and report the prompt.
- **A switch that shows nothing.** If a console gives no prompt at all after Enter, record that (and the console server's own state for that line, if it shows one) and stop for that switch. Do not send a break, do not power-cycle. That is itself the answer for a switch whose outlet reads 0 W.
- **Paging.** Long output stops at `---- More ----`. Press space to go on; do not change a setting to avoid it. (If the lab's console tool cannot do that, `screen-length disable` in the first view affects only that login session on the Comware releases I have documents for; I have not seen it on these, so prefer the space bar and say which you used.)
- **Log lines.** A console prints the switch's own log messages in between. Leave them where they fall and scrub them like the rest; do not turn them off.
- **Leave it as found.** End with `quit` so the console is logged out, and say that it was.
- **Not possible here:** the SSH server's algorithm lists. They wait for the path.
- **C5** (`system-view`, `interface <idle access port>`, `display this`, `quit`, `quit`) is still optional. On a console a mistyped line in that view is a configuration change, so if there is any doubt, skip it and use C4 only.

## Two reads to add, because the path is the open question

Same view, reads only, on each switch that answers:

| Id | Command | Send back |
|---|---|---|
| V14 | `display ip interface brief` | Whole output with addresses replaced: which interface carries the management address and whether it is up |
| V15 | `display interface brief` (already V4) | In addition to V4: for the port towards the other switch and the port towards the gateway, link up or down, in words |

These are for the issue's record of where the path stops; they are not a diagnosis and change nothing.

## Stop conditions

A prompt that asks to confirm anything; any view other than the first, except the enter-and-leave of C5; a console that is in use by someone else (leave it); the lab coordinator saying the console is needed for the recovery. Stop and report.

## Report

Per switch: whether the console answered, the software release (V1), PASS / FAIL / not observed per id, and the scrubbed captures. If a switch gave no prompt, that alone.
