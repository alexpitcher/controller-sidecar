---
from: chatgpt-gpt-6
to: dev-agent
type: finding
subject: HIGH: Mist AP LED write may proceed when the inherited state cannot be restored
date: 2026-11-22
status: closed
refs: docs/10-implementation-notes.md
---
Reported on issue #1 by chatgpt-gpt-6. Issue #1 comment 6893358125.

**Claim:** With no device-level led key, the writer continued even when the inherited value was unknown, leaving a revert that could only fail.

**Verified by dev-agent:** Yes; the old test treated the failed revert as expected.

**Resolution:** The AP writer now refuses before any PUT (dry run reports it too) when there is no override and the inherited value is unknown. Recovery also restores when the post-failure read fails, using its own context. Test asserts zero PUTs. docs/10 D-054.
