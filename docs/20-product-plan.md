# Product plan: UniFi as the management plane

Owner direction (2026-12-07, AGENTS.md "Lab-owned devices"): devices are configured in UniFi; Mist and the CX are only the way the sidecar reaches the real hardware. A spare CX and a spare Mist AP in the work lab will be named lab-owned today, with full control. The production pair keeps the narrow allowlist.

## What "real product" means (acceptance)

1. **Read path (done, proven on real gear):** the controller shows the real switch and AP with real ports, optics, throughput, LLDP, MAC tables and clients.
2. **Write path from UniFi (managed mode):** a change made in the UniFi UI on an adopted persona is applied to the real device, verified by read-back, reverted on failure, audited, and the controller then shows the device's real new state. Nothing is applied that was not observed on the wire first.
3. **Operable:** one `run` service, config file, health/metrics, install doc (done), plus a documented recovery for every write.

## Managed mode

The controller pushes configuration as `setparam` with multiline `system_cfg` (docs/15, never `setstate`). The sidecar diffs consecutive `system_cfg` texts (internal/intent) and maps changed lines through rules to writer operations. Existing rule ops: port description, PoE, admin. Mapping for the lab-owned pair:

| UniFi `system_cfg` (observed in docs/15) | Real device operation | Status |
|---|---|---|
| `switch.port.N.name` | CX interface `description` | built, proven live on the production CX; shipped as `mapping/controller-intents.yaml` (observed keys only) |
| `switch.port.N.{autoneg,duplex,speed}` | CX `user_config` autoneg/speeds/duplex | BUILT (D-078, `-cx-links`, in `run -cx-managed`): forced 100/1000 only, restored via the saved `user_config`; fake-switch tested, awaiting live verification |
| `radio.N.channel` | Mist `radio_config` channel of the lab AP | BUILT (D-067), fake-Mist tested; txpower_mode and ieee_mode not mapped (value meanings not observed) |
| `wireless.N.{ssid,status,hide_ssid,security,parent}` (WLAN create/disable/hide) | Mist site WLAN create/enable/disable/hide on the lab AP | BUILT (D-067, D-070, D-073): open and plain WPA2-PSK WLANs with VLAN; open path live-verified on the AP47, PSK carriage awaiting live verification |
| `switch.vlan.N.*`, `switch.port.P.pvid`, `switch.vlan.N.port.P.mode` (11.1.61) | CX VLAN create/delete, `vlan_mode`/`vlan_tag`/`vlan_trunks` | BUILT (D-069, `-cx-vlans`), fake-writer tested, not yet run on real gear; PoE and port disable still await batch 2 captures |

## Build order (today)

1. Record scope and plan (this document, AGENTS.md). Done.
2. Test-bed capture experiments for the unobserved rows (networks/VLANs, port profiles, PoE and disable with advertised capability bits, AP SSID security and VLAN lines), on the test controller, scrubbed.
3. Lab-owned policy in code: identity pinned in local config, refuses any target that does not match, management path and credentials protected. Broad writers behind it.
4. AP managed mode: `radio.N.*` and `wireless.N.*` diffs to Mist radio_config and site WLAN writes on the lab AP, with read-back and the controller's `vap_table` showing the result.
5. Switch managed mode for the rows that become observable.
6. Re-run everything on the spare pair when the maintainer has wired it; then promote what held to the production pair under the narrow scope only if the maintainer says so.
