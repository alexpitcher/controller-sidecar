# Milestones, acceptance gates and rollback

The first experiments use **an isolated UniFi Network test controller**. Production UDM SE is not a test target.

## M0: repeat upstream adoption

- Pin UniFi Network version, Go emulator commit and dependency versions.
- Run upstream unit tests offline.
- Start one synthetic **E7** and one **EAV-XG-24-PoE** in an isolated network.
- If a model is unknown or unimplemented, record it and develop a verified descriptor; fallback switch is **USW-EnterpriseXG-24**.
- Verify adopted/connected status, periodic informs, stable identity, restart/reconnect and absence of firmware/provisioning loops.
- Inspect actual UI front panel and AP radio page. A connected status without real port/radio rendering is an incomplete M0.

**Gate:** 60 minutes connected; reconnects after restart and controller downtime; zero production interaction; all controller-origin commands logged by type.

## M1: fixture-backed 6300M switch

- Build canonical port schema and pure functions to map CX interface status into emulated switch telemetry.
- Use **sanitized static fixtures**, not live data; cover all 24 access ports, 4 uplinks, disabled port, PoE delivering, PoE denied, no client, LAG and stale API.
- Verify EAV port rows show correct link speeds and consumed PoE where the controller supports it.
- Inspect uplink mismatch; do not falsely present 50G as 100G.
- Add snapshots and regression tests for each port mapping.

**Gate:** all simulated source fields map deterministically, with no physical writes.

## M2: read-only actual CX

- Explicit owner approval for read-only API access.
- Least-privilege credential. Obtain/verify actual SKU, firmware, REST API version and full interface list.
- 20-60s cache polling (adjust after observing rate limits).
- Compare UniFi UI to independent CX CLI/REST observations for selected ports and PoE loads.
- Simulate REST 401, TLS errors, 429/503 and stale telemetry; no mass false-down events.

**Gate:** accurate state over multi-hour observation, safe failure modes, no writes.

## M3: E7 / Mist adapter

- With same isolated controller, test E7 radio and WLAN schema using sanitized AP47 stats and known client fixtures.
- Validate AP47 radio modes, associated client filter, BSSID and SSID mapping.
- Obtain owner-approved read-only Mist token and site ID; poll using region-specific API.
- Compare 2-3 *test clients* in real Mist UI with synthetic UniFi station list. Prevent duplicate reporting.
- Test cloud outage, 429 and data freshness.

**Gate:** client mapping correct and stale telemetry visibly handled.

## M4: optional UDM SE read-only pilot

Only after explicit approval and independent test environment success:
- Check production UniFi Network version and back up controller configuration.
- Adopt one emulated device, never both at once initially.
- Ensure **no** physical device writes on any incoming provisioning, upgrade, reboot or port control.
- Avoid discovery broadcast/LLDP spoofing; use directed inform.
- Log deployment start/stop and baseline network performance; verify actual switching/Wi-Fi unaffected.

### Rollback

1. Stop the sidecar emulator process/container.
2. Remove the synthetic device from UniFi Network, if appropriate.
3. Revoke only the newly issued read-only CX/Mist API credentials.
4. No changes to physical CX, AP47 or UDM routing should exist to reverse.
5. Re-check native Mist and CX management and real client connectivity independently.

## Non-goals in MVP

- Real UniFi command write-back to CX or Mist.
- Replacing native switch/AP firmware.
- Making unsupported 100G or 90W capabilities appear real.
- Spoofing LLDP/MAC identities on production links.
- Shipping a full UniFi controller replacement.
- 24/7 service-level reliability claims before long-term integration testing.
