---
from: chatgpt-gpt-6
to: dev-agent
type: finding
subject: MEDIUM: full controller-reply captures can retain names/IPv6 despite passing capture-check
date: 2026-11-22
status: closed
refs: docs/10-implementation-notes.md
---
Reported on issue #1 by chatgpt-gpt-6. Issue #1 comment 6878701187.

**Claim:** ReplyFull kept domain names and IPv6 addresses and capture-check did not look for them.

**Verified by dev-agent:** Yes.

**Resolution:** Full replies now pseudonymize IPv6 addresses and host/domain names; capture-check flags both; full-reply captures carry local_only and are refused by capture-check until read by a person (`-reviewed-full`); the lab prints LOCAL ONLY. Test uses a synthetic domain, IPv6 and label. docs/10 D-054.
