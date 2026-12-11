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
| `aruba/instant/*.json` | Hand-built 2026-12-09 as the Instant REST monitoring reply (`/rest/show-cmd`) around CLI text laid out like the examples in the Aruba Instant 8.x CLI Reference Guide (docs/SOURCES.md 33, 34); the documents wrap their examples, so the column spacing is an assumption | **No** (invented names, documentation addresses, locally administered MACs) | n/a |
| `aruba/aos8/*.json` | Hand-built 2026-12-09 in the `showcommand` JSON shape of the AOS 8 API pages, with the column names of the ArubaOS 8 CLI reference (docs/SOURCES.md 35 to 37); the envelope (title key, list, `_meta`, `_data`) was observed on a virtual Mobility Controller 8.13.3.2 on 2026-12-11 with no access points (docs/11), so `show-ap-active.empty.json` and `show-version.json` are in an observed shape; the row objects of the populated files are still an assumption, and their `_data` strings are placeholders | **No** | n/a |
| `hp1910/display-this.h3c-example.txt`, `hp1910/display-cpu-usage.h3c-example.txt`, `hp1910/display-memory.h3c-example.txt`, `hp1910/display-poe-interface.h3c-example.txt` | The example output printed in the H3C S5120-SI Switch Series command references, Release 1515 (Fundamentals: `display this`, `display cpu-usage`, `display memory`; Network Management and Monitoring: `display poe interface`), copied as printed. A related switch series from another vendor, not an HP 1910 | **No** (vendor documentation examples; not a capture) | n/a |
| `hp1910/display-this.trunk.synthetic.txt` | Hand-built in the form of the `display this` example, from the documented syntax of the trunk, speed and description commands. That a real switch prints a trunk this way (VLAN 1 left out when permitted, `undo port trunk permit vlan 1` when removed, ranges with `to`) is an assumption | **No** | n/a |
| (no file) the made-up V1910-24G in `internal/hp1910/hp1910test` (`NewV1910`) | Built in code 2026-12-10. Its shape (interface numbering and types, default descriptions, what a port without link answers, the VLAN map's index, the LLDP local port table) is modelled on one owner's scrubbed SNMP read of a real HPE V1910-24G (JE006A), received with a checksum per file; every value in it is made up. **That read is not in the repository and is not to be added** (maintainer, 2026-12-10); `HP1910_WALK_DIR` replays such a read locally | **No**: nothing was copied from the read | n/a |
