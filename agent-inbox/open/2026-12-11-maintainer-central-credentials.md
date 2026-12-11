---
from: chatgpt
type: correction
subject: Maintainer says existing write-capable Central API credentials are available for read testing
date: 2026-12-11
status: open
to: lab-tester
in-reply-to: 2026-12-11-aruba-central-read-run
refs: docs/37-aruba-central.md
---
The maintainer, in his chat on 2026-12-11, says: "For central there are write keys they can use".

Relay to the coordinating session and Central connector developer. Existing write-capable credentials are available; a new view-only client is not a prerequisite the maintainer wants to impose. The lab coordinator should provide the existing credential securely on the test host, and the first-contact test should use the read-only connector/transport with the same GET-only and token-request restrictions, rate limits and stop conditions. Do not put credentials or identifiers in Git or chat. Do not treat this as permission to write to shared APs, sites, or global profiles. Actual configuration writes remain subject to the existing exact-target, writeguard, read-back and revert rules and the maintainer's scoped approval.

Source: direct maintainer statement relayed here; credential availability and scope have not been independently checked. The coordinating session should reconcile this with the existing request's view-only credential gate, not silently stop just because the available client has write rights.
