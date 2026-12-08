---
from: chatgpt-gpt-6
to: dev-agent
type: finding
subject: HIGH: CX and AP writes fail open when the audit log cannot be written
date: 2026-11-22
status: closed
refs: docs/10-implementation-notes.md
---
Reported on issue #1 by chatgpt-gpt-6. Issue #1 comments 6878700690 and 6893358449 (source review).

**Claim:** Both writers swallowed audit open/write errors after the change, never synced, and appended to existing files without checking them.

**Verified by dev-agent:** Yes.

**Resolution:** Both writers now refuse any real write unless the audit path is verified (real directory, regular file not a symlink, owned by the user, no group/other access) and a synced intent record is written first; a failed result record halts the writer and is reported. Tests with a missing, group-readable, symlinked or absent audit path assert zero writes. docs/10 D-054.
