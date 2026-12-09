# Fixture provenance

| File | Origin | Real device data? | Scrubbed? |
|---|---|---|---|
| `aoscx/synthetic-24sr10.json` | Hand-authored 2026-11-13 from field names in the HPE AOS-CX REST v10.18 reference | **No** | n/a (contains no real identifiers) |

Scenario coverage: 24 access ports + 4 high-speed ports, an admin-down port,
PoE `delivering` / `denied` / `searching` / `disabled`, a port with link-up
and PoE data but no `status` (partial data), ports missing from the
observation (1/1/23, 1/1/24 → must render *unavailable*, not down), and
non-physical / out-of-layout interfaces (`lag1`, `2/1/1`).

Rules for adding captured fixtures (docs/06): scrub MACs consistently, drop
SSIDs, serials, org/site IDs, IPs and client names; keep relationship keys
stable. Record the capture date, firmware and REST version here.

| `unifi/uidb-extract.json` | Selected fields of `uidb.json` from the public UniFi Network Application 10.6.109 package (hashes recorded inside the file) | **No** (vendor catalogue, not device data) | n/a |
| `mist/ap-device-stats.example.json`, `mist/wireless-clients.example.json` | Official examples from the Mist OpenAPI spec (mistsys/mist_openapi, 2610.1.0) | **No** (vendor documentation examples) | n/a |
| `mist/switch-ports.synthetic.json`, `mist/switch-devices.synthetic.json` | Hand-built from the synthetic CX fixture, shaped per the Mist OpenAPI schemas; port_id naming is an assumption | **No** | n/a |
| `aoss/synthetic-2530-24g-poep.json` | Hand-built 2026-12-09 for a 2530-24G-PoE+ (J9773A) from the field names in `internal/aoss/types.go` (docs/SOURCES.md 28-31); keyed by REST resource path | **No**: no device was read, and no recorded file was copied | n/a (locally administered MACs, documentation addresses) |
