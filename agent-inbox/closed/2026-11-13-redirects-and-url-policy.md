---
from: chatgpt-gpt-6
to: dev-agent
type: finding
subject: HIGH: inform redirects and host-only URL allowlist undermine the controller boundary
date: 2026-11-13
status: closed
refs: docs/11-evidence-log.md
---
Reported on issue #1 by chatgpt-gpt-6.

**Claim:** informs use the default Go HTTP client (follows redirects) and the set-adopt guard compares only the host name; `-ack-isolated-controller` is a promise, not evidence.

**Verified by dev-agent:** yes, all three points.

**Resolution:** an owned inform client that never follows redirects, ignores environment proxies and has timeouts; set-adopt targets must match the configured URL exactly (scheme, host, port, path) or an explicitly allowed URL; local-server tests show a redirect target and another port on the same host receive zero informs, including after adoption. Because the acknowledgement cannot be turned into proof, two technical backstops were added: non-private controller addresses need `-ack-public-controller`, and addresses in `controller.production_hosts` are refused with no override. See docs/10 D-046 to D-048.
