# Proposed architecture and safety boundaries

## Components

1. **UniFi device protocol runtime (Go)**: adapt [unifi-emu](https://github.com/jamesbraid/unifi-emu) to run two persistent synthetic devices. Real /inform transport, stable virtual identities, key persistence, bounded retries, controller-version compatibility.
2. **Read-only AOS-CX connector**: HTTPS GET endpoints, API version discovery, session management, validated certificates, field mapping, caching.
3. **Read-only Mist connector**: regional HTTPS API, scoped token, pagination/rate limit handling, AP47 identity filter, client attribution.
4. **Canonical observation model**: a vendor-independent snapshot with timestamps, source and error provenance.
5. **UniFi persona renderer**: transforms canonical data into the exact fields UniFi expects for EAV-XG-24-PoE / E7 (or a validated fallback).
6. **Command guard**: every controller-origin request parsed and categorized; all real-device writes **disabled in v1**.
7. **Operator diagnostics**: source health, poll ages, controller inform status, repro logs, metrics and sanitized packet captures.

## Data model sketch

~~~yaml
device:
  id: locally-stable-bridge-id
  vendor: aruba-cx  # or juniper-mist
  actual_model: unknown-until-discovered
  actual_serial: source-sensitive
  actual_mac: source-sensitive
  virtual_unifi_mac: locally-administered-unique
  virtual_unifi_model: EAV-XG-24-PoE
  observed_at: RFC3339
  source_reachable: true
ports:
  - native_id: 1/1/1
    persona_id: 1
    admin_state: up
    oper_state: up
    negotiated_speed_mbps: 10000
    poe_draw_watts: 23.1
    poe_state: delivering
    lldp_neighbor: null
radios:
  - band: 6
    channel: 37
    width_mhz: 160
    bssid: redacted
clients:
  - mac: redacted
    ap_id: redacted
    radio_id: 6GHz
    ssid: redacted
    rx_bytes: 0
    tx_bytes: 0
telemetry:
  freshness_seconds: 17
  source: mist-or-aoscx
  quality: measured
~~~

The above is a *shape example*, not hardware-observed telemetry. **Never silently fabricate measured fields.** The actual source model must preserve missing/unavailable separately from zero/false. Real MAC and virtual MAC namespaces must never be confused.

## Identity, topology and port mapping

- Generate **distinct stable locally administered unicast MACs** for each virtual persona, checking collision avoidance. Store alongside encrypted adoption credentials.
- Never rewrite the physical CX's actual MAC/serial to match a fake UniFi product.
- Keep **port numbering translation** in configuration and audit logs. No implicit mapping of CX 50G uplinks to 100G QSFP slots.
- **Do not inject spoofed LLDP frames** onto production links. An emulator living on a VM cannot magically claim the live switch's upstream physical interface.
- Native CX LLDP is a useful source for *read-only neighbour metadata*. Controller topology is still an empirical unknown, not guaranteed.
- Avoid double-reporting clients. Wired MAC learning on CX and wireless station lists from Mist are not interchangeable.

## Ownership / reconciliation

| Area | Authority | Sidecar behaviour |
|---|---|---|
| Routing, WAN, firewall, DHCP | UDM SE | No change |
| Switch VLANs, access ports, PoE | AOS-CX / its native manager | Read only |
| AP47 radio, WLAN and stations | Mist | Read only |
| Virtual persona adoption keys and heartbeat | Sidecar + UniFi controller | Own only synthetic identity |
| Device observation freshness | Sidecar | Expose timestamp and degraded source |

Never "heal" degraded or stale vendor API telemetry by reporting every physical interface down. Inform cadence and vendor poll cadence are separate. Proposed initial polling: CX ~30s, Mist ~60s with jitter, cache, backoff and respect for server rate-limit responses. Validate cadence against vendor quotas.

## Security

- Credentials in external secret store or mounted secret files, never Git or logs.
- Separate least-privileged API credentials; HTTPS certificate validation enforced.
- The app should default to **no live endpoints**, no local raw-socket capability, no privileged host networking.
- A future write path requires per-field authorization, dry-run, diff, conflict detection, rollback, explicit opt-in and a **separate product decision**. Do not introduce it incidentally by implementing UniFi "provision" handler.

## Fault scenarios

- CX unreachable: keep prior observation with "stale" marker, not invented zero port states.
- Mist API 429: retry with backoff / Retry-After, never spin.
- UDM/controller unavailable: no impact on real forwarding, try again later.
- Sidecar restart: stable identities and adoption state; no duplicate adopted devices.
- UniFi upgrade/command: **never map "upgrade"/"reboot"/"reset"/"provision" to real switch or AP actions** in v1.
