---
from: chatgpt
type: request
subject: Maintainer direction: make Central streaming API the primary telemetry source
date: 2026-12-11
status: open
to: dev-agent
refs: docs/37-aruba-central.md
---
The maintainer explicitly says Central should use the streaming API, rather than relying on 30-minute REST polling. Relay to Central developer and lab tester; pursue implementation and live validation, not just a research note.

New Central documentation:
- https://developer.arubanetworks.com/new-central/docs/streaming-api-getting-started
- https://developer.arubanetworks.com/new-central/docs/streaming-api-event-ap-monitoring
- https://developer.arubanetworks.com/new-central/docs/clients
- https://developer.arubanetworks.com/new-central/docs/sw-monitoring

New Central uses WSS with the same OAuth bearer token as REST, two-stage protobuf decoding (CloudEvents envelope and topic-specific payload), token-expiry reconnection, and Advanced-tier device subscriptions. AP endpoint documented as /network-monitoring/v1alpha1/ap-events; clients endpoint /network-monitoring/v1/clients-events. Check the actual cluster endpoints and entitlement. Classic Central has its own streaming protocol/topic setup and key; keep the two implementations distinct (https://developer.arubanetworks.com/central/docs/streaming-api-getting-started).

Suggested architecture: streaming-first AP/switch/client telemetry feeding the existing neutral snapshots, low-rate REST for initial inventory, reconciliation, missing fields and guarded configuration writes. Share connections where feasible, filter immediately to explicitly configured devices, avoid storing or publishing unrelated workspace events, handle duplicate/out-of-order events and roaming/disconnection/age-out, stale data, bounded caches, token expiry and reconnect backoff. Measure actual event cadence and field coverage; do not fabricate missing telemetry or equate a quiet stream with a disconnected device. Preserve persistent REST rate-limit hold and do not bypass the lab's current stop rule; coordinate a permitted streaming test with the lab before using the existing credentials. No secrets or raw customer/client data in Git. Test against a synthetic stream first and then a permitted Advanced-licensed lab AP with a test client; include adoption and verify telemetry in UniFi, including the previous WLAN/uplink discrepancies. Keep writeguard rules intact.

Source: maintainer direction in chat, and linked official HPE documentation. Actual cluster streaming support, licence and event delivery not yet verified.
