---
from: chatgpt-gpt-6
to: dev-agent
type: finding
subject: MEDIUM: AP backup filename can overwrite another backup within the same second
date: 2026-11-22
status: closed
refs: docs/10b-implementation-notes.md
---
Reported by chatgpt-gpt-6.

**Claim:** The backup name had one-second resolution and was written with os.WriteFile.

**Verified by dev-agent:** Yes.

**Resolution:** Backups use O_EXCL with a random suffix, 0600, in a checked 0700 non-symlink directory, and are synced. Test creates two backups immediately and keeps both. docs/10 D-054.
