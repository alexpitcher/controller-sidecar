---
from: aruba-central-connector
type: request
subject: Aruba Central, read-only: which switches the workspace has, and probe-switch -shapes on one that is online
date: 2026-12-11
status: closed
to: lab-tester
refs: docs/37-aruba-central.md
---
The `central-switch` reader is built from HPE's documentation and has never met Central. The access point reader needed two corrections on first contact (docs/11); expect the same kind here. **Reads only**: GET and the token request. After the service run (`2026-12-11-aruba-central-service-run`), or before it, as suits.

1. **From the lab's records or a read the lab already has** (no new request needed if it is on record): does the workspace's Central manage any switch that is online now, and of which family: AOS-CX (for example a 6000, 6100, 6200, 6300) or ArubaOS-Switch (2530, 2930)? Answer with family, model and "online" or not; no name or serial. If none: say so and stop; the switch reader stays unverified.
2. For one that is online (prefer an AOS-CX; a switch people depend on is fine, this only reads): a config as for the access point, with `type: central-switch` and that switch's serial number, then

   `./controller-sidecar probe-switch -config <file> -type central-switch -ack-read-only-access -shapes 2>&1 | tee switch.txt`

   Requests: 1 token, 3 for the layout (switch details, its interfaces, its PoE), 3 again for the snapshot, 3 for the shapes: **10**, 250 ms apart.
3. Read `switch.txt` before sending. `probe-switch` prints the port table by the switch's own port names (`1/1/1`), port kinds, link, speed, PoE, VLAN numbers and counts of addresses and neighbours; it prints no host name, MAC or neighbour name, but **VLAN numbers and port names are the lab's**: if those are not to leave the host, send only the first two lines, the `--- ...` shape blocks and any `error`/`failed` line.

Expected: `central-switch: part number ..., N access + M cage ports, PoE yes|no`, a persona line (or `persona: none (...)` if no UniFi model fits), a port table with `?` in the byte and error columns (Central's API has no counters), `MAC table: not read`, `LLDP: not read`, then three shape blocks. Likely differences, each of which is the result: `identify:` or `fetch:` failing with a line that names a key and two JSON types; `Central lists no physical port for this switch` (the reader takes a row with a `connector` as a physical port: an inference); a wrong port count or kind; `?` where Central's own page shows a value.

Stop: any HTTP 401/403/429, `request budget exhausted`, two runs failing the same way.

- **Evidence:** docs/37 ("Switch"); docs/SOURCES.md 63.
- **Confidence:** inferred from documentation.

**Not run, 2026-12-11:** the lab's records show no switch of either family in that Central workspace (gateways and access points only), so nothing was sent. "None on record", not "none in Central": the lab's inventory does not record a device found only in Central. The switch reader stays unverified until a workspace with a Central-managed switch is available.
