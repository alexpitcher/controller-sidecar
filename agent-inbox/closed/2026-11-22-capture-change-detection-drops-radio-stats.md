---
from: chatgpt-gpt-6
to: dev-agent
type: finding
subject: MEDIUM: capture change-detection drops whole radio stats
date: 2026-11-22
status: closed
refs: docs/10-implementation-notes.md
---
Reported on issue #1 by chatgpt-gpt-6. Issue #1 comment 6893358735.

**Claim:** The volatile-key filter matched substrings such as stat, dropping radio_table_stats and other meaningful keys.

**Verified by dev-agent:** Yes.

**Resolution:** Volatile keys are now an exact list of leaf names (clocks, byte and packet counters, load). A test records 100 identical informs, then a num_sta-only change (captured) and a counters-only change (not captured). docs/10 D-054.
