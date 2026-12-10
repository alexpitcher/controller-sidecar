# What the CX 6300M can tell us, and what the emulated switch sends

Written 2026-12-06 from the HPE AOS-CX REST reference (v10.13 pages fetched that day) and the Mist OpenAPI (2610.1.0). "Sent" means it reaches the controller in the inform today. "Key" is the UniFi inform key: **verified** = seen in a real controller's data, **known** = widely used by UniFi (community clients of its API) but not seen by us, **unknown** = we do not know it and will not guess. `probe-shape` prints real key paths and types from the CX and Mist with no values; the test agent's the test-bed record asks for the unknown ones to be found in the controller itself.

## 1. Per port

| Data | CX source | Mist source | UniFi key | Sent? |
|---|---|---|---|---|
| link up/down, speed | `link_state`, `link_speed` | `up`, `speed` | `up`, `speed` verified | yes |
| admin enabled | `admin`, `user_config.admin` (not `admin_state`, which reads down for an unplugged port) | `disabled` | `enable` verified | yes |
| label | `description` | (port config) | `name` | **yes (new)**: the CX label, else "Port N" |
| duplex | `duplex` | `full_duplex` | `full_duplex` verified (stat/device) | **yes (new)** |
| autonegotiation | `autonegotiation` | - | `autoneg` known | **yes (new)** |
| bytes | `statistics.rx_bytes/tx_bytes` (verified on real firmware) | `rx_bytes`, `tx_bytes` | `rx_bytes`, `tx_bytes` verified | yes |
| packets, errors, drops | `statistics.*` names unverified | `rx_pkts`, `rx_errors`, ... | `rx_packets`, `rx_errors`, `rx_dropped` known | yes when present |
| throughput now | `rate_statistics` (keys undocumented) | `rx_bps`, `tx_bps` | `rx_bytes-r`, `tx_bytes-r` known | **no** |
| broadcast/multicast | - | `rx_bcast_pkts`, `rx_mcast_pkts`, ... | `rx_broadcast`, `rx_multicast` known | no |
| PoE state, draw | `poe_interface` (`status`, `measurements`) | `poe_on`, `power_draw`, `poe_disabled` | `poe_enable`, `poe_good`, `poe_power` verified | yes |
| PoE class, voltage, current, PD type | `poe_interface.pd_type`, `pd_information`, `measurements` | `poe_mode` (802.3af/at/bt), `poe_priority` | `poe_class`, `poe_voltage`, `poe_current` known | voltage and current yes; class from `aos-s` only (model field `PoE.Class`). The AOS-CX reader does not fill it, on purpose: the lab key list (docs/11b C4) names two candidates, `pd_information.port.power_classification`, of which no value was recorded, and `power_mgmt.port.pse_assigned_class`, seen as `Class6` on a switch whose default assigned class is 6 according to HPE's CLI reference ("power-over-ethernet assigned-class": the class the switch limits a port to), so it may be the switch's limit and not the device's class. One read of `poe_interface` for a port powering a device of known class settles which field to use |
| link aggregation | `lacp_current`, `lacp_status`, `bond_status`; Port `interfaces`/`lacp`; LAG ports `lagN` | (LAG as a port) | `aggregated_by`, `lacp` ... **unknown** | **no** (read into the model, not sent) |
| STP state/role | `stp_instances`, `mstp_force_shutdown` | `stp_state`, `stp_role` | `stp_state` known | **no** |
| loop protect | `loop_detected` | - | unknown | no |
| 802.1X / port access | `dot1x_status`, `port_access_status`, Port Access clients | `auth_state` | `dot1x_status` known | no |
| VLAN config (mode, native, trunks) | Port `vlan_mode`, `vlan_tag`, `vlan_trunks` | (port usage) | owned by the controller (see 4) | read, not sent |
| optics (SFP/DOM) | `pm_info`, `pm_monitor`, `pm_state`, `pmd_type` | `xcvr_model`, `xcvr_part_number`, `xcvr_serial` | `sfp_found`, `sfp_vendor`, `sfp_part`, `sfp_serial`, `sfp_temperature`, `sfp_rxpower`, `sfp_txpower`, `sfp_voltage`, `sfp_current` known | **no** |
| link flaps | `link_resets`, `link_errors` | `last_flapped` | unknown | no |
| LLDP neighbour | `lldp_neighbors` (+ CDP) | `neighbor_mac`, `neighbor_system_name`, `neighbor_port_desc` | `lldp_table` (shape unverified) | yes |
| learned MACs | VLAN `macs` | `mac_count`, `clients` | `mac_table` (shape unverified) | yes (access ports) |
| detected device category | - | `type` (ap, ble, gateway, ...) | unknown | no |

## 2. The device

| Data | CX source | Mist source | UniFi key | Sent? |
|---|---|---|---|---|
| hostname | `applied_hostname` | `name`, `hostname` | `hostname` | read; the emulated device keeps its lab name |
| uptime | `boot_time` | `uptime` | `uptime` | **yes (new)**, replaces the emulator's own |
| CPU, memory | `subsystems.*.resource_utilization` (keys undocumented) | `cpu_stat.usage`, `memory_stat.usage` (unit unstated) | `system-stats.cpu/mem` verified | **yes (new)** from Mist when configured; **the invented placeholders (cpu 1.5, fixed memory) are removed** |
| temperatures, fans, PSUs | `subsystems.*.temp_sensors`, `fans`, `power_supplies` | `module_stat.temperatures/fans/psus` | `general_temperature`, `fan_level`, `overheating` known | no |
| PoE budget | `subsystems.*.poe_power`, `power_consumed` | `module_stat.poe` | `total_max_power`, `poe_*` known | no |
| firmware, model, serial | `software_version`, `product_info` | `version`, `model`, `serial` | persona firmware, deliberately synthetic | not sent |
| stacking (VSF) | `vsf_members`, `vsf_status` | `vc_*` | unknown | no |
| global STP, LACP, loop-protect, mirror, sFlow | `stp_status`, `lacp_config`, `mirrors`, `sflows` | - | unknown | no |

## 3. Clients (the richest part)

| Data | CX | Mist |
|---|---|---|
| MAC to port and VLAN | VLAN `macs` | `stats/devices` `clients`, `wired_clients/search` |
| MAC to IP | VRF `neighbors` (ARP/ND) | `wired_clients/search` `ip` |
| hostname, DHCP vendor class, FQDN | **`device_fingerprinting_clients`** (`dhcp_options`, `http_headers` user agents, `lldp_info`, `cdp_info`, `port`, `vlans`) | `wired_clients/search` `dhcp_hostname`, `dhcp_fqdn`, `dhcp_vendor_class_identifier` |
| onboarding health (ARP, DNS, DHCP latency, DNS failures, L2/L3/L4 onboarding) | **`client_insights`** (per client and per VLAN) when the feature is enabled on the switch | - |
| authenticated sessions (802.1X, MAC auth, role, VLAN) | port-access clients, `port_access_cached_clients` | `auth_state`, `auth_method` |
| wireless | - | `stats/clients`: SNR, protocol, rates, retries, VLAN, SSID, band (wired to the AP) |

Read today by `clients`: MAC table, ARP, LLDP, Mist wired and wireless. **Not yet read: device fingerprinting, client insight, port-access sessions.** Next step is `probe-shape` on `system/device_fingerprinting_clients` and `system/client_insights` to see the real shape.

## 4. Configuration (per port, per VLAN)

A real UniFi switch **reports state**; its configuration (port profile, native and tagged networks, PoE mode, names, isolation) is **owned by the controller** and arrives as `port_overrides` and port profiles. Two consequences:

- Reading the CX's per-port configuration (done: `switch-config`, `acceptance` C7) lets us show it, but UniFi will not display a VLAN or profile for a port unless the **controller** holds one for that device.
- To make UniFi's port page show the CX's real VLAN and PoE configuration, the sidecar would have to **mirror CX configuration into the controller** for the emulated switch (name, native network by matching VLAN id, PoE mode), through the controller's API. That needs the lab's `OobPortNotSupported` rejection fixed first and is a controller write (to a device that is ours). Proposed as a separate decision; not built.

## 5. What was wrong, and what was missing

- The adopted payload sent **invented** `sys_stats` (CPU 1.5 %, fixed memory) and, for gateways, `system-stats`. They are removed whenever real telemetry is attached; real uptime, and CPU/memory from Mist, replace them. If the controller refuses a payload without them, the lab will show it and the fix is to send observed values only.
- Port names were always "Port N", the CX label was ignored; duplex was dropped on purpose and never restored; fixed.
- Link aggregation, STP, optics, throughput, PoE class, temperatures and the fingerprint and insight tables are **not sent**. The CX gives all of them; the missing piece for most is the UniFi key name, which the agent finds in the controller (the test-bed record).
