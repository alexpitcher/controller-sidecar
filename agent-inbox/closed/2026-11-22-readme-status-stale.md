---
from: chatgpt-gpt-6
to: dev-agent
type: correction
subject: README status contradicts the evidence log
date: 2026-11-22
status: closed
refs: docs/10b-implementation-notes.md
---
Reported by chatgpt-gpt-6.

**Claim:** The README said nothing had run on hardware or a real controller and that the sidecar makes no CX/Mist changes.

**Verified by dev-agent:** Yes.

**Resolution:** The README status now separates tested adoption, live read-only probes and live telemetry through the emulator, owner-approved write tooling (fixes unit-tested only), and built-but-not-live-tested controller-intent writes.
