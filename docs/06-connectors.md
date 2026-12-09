# Vendor API connectors: proposed read-only contracts

> **Update 2026-11-13:** these contracts are now implemented and checked against the vendor docs; see [10, section 6](10b-implementation-notes.md) for what is verified and what is not. The CX is now on AOS-CX 10.18, so the `v10.18` URLs below apply. Mist docs moved to networkingdocs.hpe.com.

## AOS-CX 6300M

Official [AOS-CX REST reference](https://developer.arubanetworks.com/aoscx/reference/get_system-interfaces-interface-name) and [PoE endpoint](https://developer.arubanetworks.com/aoscx/reference/get_system-interfaces-interface-name-poe-interface).

| Resource | Example REST v10.18 GET | Purpose |
|---|---|---|
| Interfaces | `/rest/v10.18/system/interfaces` | Discover actual interface names, physical vs logical |
| One interface | `/rest/v10.18/system/interfaces/{Interface.name}` | Link, speed, counters and state |
| Per-port PoE | `/rest/v10.18/system/interfaces/{Interface.name}/poe_interface` | Power delivery/budget/draw, depending on firmware |
| LLDP neighbours | `/rest/v10.18/system/interfaces/{Interface.name}/lldp_neighbors` | Neighbour chassis/port information |

**Version 10.18 in these URLs is an example API version**, not a claim about the user's installed AOS-CX. Check supported REST version, configuration required to enable REST, authentication, roles, selectors and data schemas on the exact firmware before using it.

- Discover 24 physical 1/2.5/5/10G ports plus uplinks from the device, not only the model name.
- Distinguish admin down, oper down, unplugged and API unreachable.
- Store PoE allocated, negotiated, delivered and consumed watts separately.
- Normalize hardware interface IDs e.g. `1/1/1` and never assume numbering by array index.
- Include VSF member/stack context if enabled; do not accidentally treat one stacked switch as two synthetic devices.
- All write methods (PATCH, POST, PUT, DELETE) forbidden at the connector boundary in v1.

## Mist AP47

Official [Site Device Stats API](https://www.juniper.net/documentation/us/en/software/mist/api/http/api/sites/stats/devices/list-site-devices-stats/) and [AP47 hardware overview](https://www.juniper.net/documentation/us/en/hardware/ap47/topics/concept/ap47-overview.html).

| Resource | Example Mist API GET | Purpose |
|---|---|---|
| Site AP stats | `/api/v1/sites/{site_id}/stats/devices?type=ap` | AP47 health, uptime and radio stats |
| Site clients | `/api/v1/sites/{site_id}/stats/clients` | Associated client data, filter **to AP47** |
| WLAN definitions | `/api/v1/sites/{site_id}/wlans` | WLAN identities, mapping BSSID and SSID; validate response schema |

Mist's device stats reference documents `apiToken` or `csrfToken`, `limit`, `page` and HTTP **429**. API region and site/org IDs must be configured explicitly after discovery, not assumed.

- Require a read-scoped API token and validate the HTTPS host.
- Record poll and source update timestamps separately (cloud telemetry isn't instantaneous).
- Associate clients with AP47 ID/MAC and ideally radio/BSSID; site-wide client lists are *not* an AP's station list.
- AP47 has three serving radios and a fourth scanning radio; do not represent the scanning radio as a user-facing SSID.
- AP47 supports alternative 5/5/6 and 5/6/6 channel plans, not only 2.4/5/6. The E7 persona may not expose those accurately.
- Handle token expiry, pagination, 429 and partial data. No rapid per-client polling.
- No Mist PATCH/POST/DELETE, configuration templates, device restart or cloud upgrade in v1.

## Proposed field translations

| Source | Internal property | Desired UniFi field class | Validation needed |
|---|---|---|---|
| CX port link/speed | Port.status, Port.speed_mbps | switch port table | Target EAV inform schema |
| CX per-port PoE | Port.poe_actual_watts | PoE/status | Units and null semantics |
| CX LLDP | Port.neighbor | internal neighbour record | No guarantee UniFi topology follows |
| CX counters | Port.rx/tx_bytes | traffic counters | Counter rollovers and aggregation |
| Mist AP47 health | AP.status/uptime | AP heartbeat/status | Telemetry lag |
| Mist channels and BSSIDs | Radio/BSS | radio_table/vap_table | 2.4 GHz MIMO mismatch |
| Mist associated stations | Station[] | Wi-Fi client list | **Correct AP attribution** |
| Mist SSID/WLAN | WLAN[] | AP WLAN mapping | Configured vs active distinction |

**Fixture protocol:** capture a minimal sample with no secrets, scrub MACs consistently, remove actual SSIDs, serials, org/site IDs, IPs and client names. Keep sanitized relationship keys stable so tests can exercise topology and attribution.
