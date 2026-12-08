# Controller commands observed (filled from captures; see docs/14)

**Observed 2026-12-06 on isolated UniFi Network Application `10.6.109` (`atag_10.6.109_36013`)** first on **`1f2fe22`** (`1f2fe22a14b5b16dae0148fd7779672cddd3aa77`) and re-verified on **`fdca163`** (`fdca1639b2b0fd498e87692f0b87c93f4c11f895`) with fixtures and `-capture-full-replies`.

> **Headline findings vs `docs/10` D-053 & D-055:**
> 1. **Config transport is `_type: "setparam"` + `system_cfg` (never `setstate`):** Across `1f2fe22`, `fdca163` `-exp-switch-feature-caps 536870912` (`2a`), and `fdca163` `-exp-switch-feature-caps 536870912 -exp-udapi-version 2.0.0` (`2b`), UniFi Network `10.6.109` **never sent `_type: "setstate"`**. Every configuration push arrived as `_type: "setparam"` with `cfgversion`, `mgmt_cfg`, and multiline `system_cfg` text.
> 2. **OOB capability fix (`-exp-switch-feature-caps 536870912` alone suffices):** On `1f2fe22`, all `PUT /api/s/default/rest/device/{id}` calls on `USWF001` failed with `HTTP 400 api.err.OobPortNotSupported`. On `fdca163`, passing `-exp-switch-feature-caps 536870912` **alone** (without `-exp-udapi-version` and without re-adoption) immediately populated `stat/device.switch_caps = {"feature_caps": 536870912, "vlan_caps": 7}`, unblocked `PUT .../rest/device/{id}` (`HTTP 200`), and added 7 `switch.oob.*` lines (`131 -> 138` baseline lines).
> 3. **Remaining capability gaps for switch PoE & port-disable lines:** Even with `PUT` returning `HTTP 200` on `fdca163`, `poe_mode: "off"`/`"auto"` emitted **no PoE lines** in `system_cfg` (`USWF001` reports `hw_caps: 0`, lacking `UNIFI_HW_CAP_802_3AF/AT`), and `forward: "disabled"` / `active: false` without a `portconf` emitted `noop` only (`switch.vlan.status=disabled`).

Controller version: **`10.6.109` (`atag_10.6.109_36013`)**  
Inform interval (assigned by `setparam`): **`12 s`–`13 s` (`USWF001` switch), `10 s`–`13 s` (`UAPA697` AP)**

| # | Persona | UI / controller action | Commit observed | Reply `_type` / `cmd` | Carries / verbatim `system_cfg` delta | Next-inform / UI change | Would map to | Status |
|---|---|---|---|---|---|---|---|---|
| 1 | switch | rename device (`name: "hpen-eav-test"`) | `1f2fe22`: `400 OobPortNotSupported`; **`fdca163` (`2b`)**: `200` | `_type: "setparam"` | `system_cfg` `138 -> 139` (`+ resolv.host.1.name=hpen-eav-test`) | Next inform echoes `cfgversion`; `stat/device.name` updated | none | **OBSERVED (`fdca163`)** |
| 2 | switch | port name (`port_idx: 5, name: "HPEN-2A-TEST"`) | `1f2fe22`: `400`; **`fdca163` (`2a`, `2b`)**: `200` | `_type: "setparam"` | `system_cfg` `138 -> 138` (`- switch.port.5.name=Port 5` / `+ switch.port.5.name=HPEN-2A-TEST`) | Next inform echoes `cfgversion`; `stat/device.port_table[4].name` updated | CX `description` (`PATCH`) via `switch.port.<idx>.name` | **OBSERVED (`fdca163`)** |
| 3 | switch | port profile / override | `1f2fe22` & `fdca163` | `rest/portconf` is `[]` on standalone `10.6.109` without a UniFi gateway | — | None | none until gateway-backed `portconf` tested | **NOT OFFERED** (standalone lab) |
| 4 | switch | PoE off/auto (`port_idx: 2, poe_mode: "off"` then `"auto"`) | `1f2fe22`: `400`; **`fdca163` (`2b`)**: `200` | `"off"`: `_type: "setparam"` (0 `# switch` PoE lines added); `"auto"`: `noop` only | `system_cfg` `138 -> 138` (**no `poe` or `switch.port.2.*` PoE key emitted** while `hw_caps: 0`) | `stat/device.port_overrides` stores `poe_mode`, but `system_cfg` carries no PoE line | CX `poe_interface` `config.admin_disable` **blocked until `hw_caps` PoE bits emit `system_cfg` key** | **OBSERVED (`fdca163`: `PUT 200`, 0 PoE `system_cfg` lines)** |
| 5 | switch | disable / enable port (`port_idx: 5, forward: "disabled"` and `active: false`) | `1f2fe22`: `400`; **`fdca163` (`2b`)**: `200` | `noop` only | **No `setparam` and 0 `system_cfg` lines changed** (`switch.vlan.status=disabled`, `rest/portconf` empty) | `stat/device.port_table[4]` stayed `enable: true, forward: "all"` | CX `admin` `down`/`up` **blocked until disable `system_cfg` key observed** | **NOT OBSERVED on wire (`fdca163`: `PUT 200`, `noop` only)** |
| 6 | switch | speed / duplex (`port_idx: 5, autoneg: false, speed: 1000, full_duplex: true`) | `1f2fe22`: `400`; **`fdca163` (`2b`)**: `200` | `_type: "setparam"` | `system_cfg` `138 -> 142` (`+ switch.port.5.{autoneg=disabled, duplex=enabled, speed=1000, ld_mode=disabled}`) | Next inform echoes `cfgversion` | none (not allowlisted) | **OBSERVED (`fdca163`)** |
| 7 | switch | isolation / STP (`isolation: true, stp_port_mode: false`, bundled with #6) | `1f2fe22`: `400`; **`fdca163` (`2b`)**: `200` | `_type: "setparam"` (from #6) | **0 isolation/STP lines emitted** (`switch_caps.feature_caps` had OOB bit only) | None for isolation/STP | none (not allowlisted) | **NOT OBSERVED in `system_cfg` (`fdca163`)** |
| 8 | switch | LAG (`port_idx: 10, op_mode: "aggregate", aggregate_num_ports: 2`) | **`fdca163` (`2b`)**: `HTTP 400` | `noop` only (controller rejected `PUT`) | — | None | none (never on 1/1/25-28) | **NOT OFFERED / REJECTED (`400`, cap bit unset)** |
| 9 | switch | mirror (`port_idx: 12, op_mode: "mirror", mirror_port_idx: 13`) | **`fdca163` (`2b`)**: `HTTP 400` | `noop` only (controller rejected `PUT`) | — | None | none | **NOT OFFERED / REJECTED (`400`, cap bit unset)** |
| 10 | switch | device settings (`jumboframe_enabled: true, flowctrl_enabled: true`) | **`fdca163` (`2b`)**: `HTTP 400` | `noop` only (controller rejected `PUT`) | — | None | none | **NOT OFFERED / REJECTED (`400`, cap bit unset)** |
| 11 | both | locate on / off (`cmd/devmgr` `set-locate` / `unset-locate`) | `1f2fe22` & **`fdca163`** | `_type: "cmd"`, `cmd: "set-locate"` / `"unset-locate"` | `_id, _type, cmd, datetime, device_id, server_time_in_utc, time` | On `fdca163`, both classified `lifecycle` / `ack-virtual` | none (virtual) | **OBSERVED (`1f2fe22` & `fdca163`)** |
| 12 | switch | `force-provision` & `restart` (`cmd/devmgr`) | `1f2fe22` & **`fdca163`** | Provision: `_type: "setparam"`; Restart: **`_type: "reboot"`** (`reboot_type: "soft"`) + `_type: "cmd", cmd: "mesh-halt"` to AP + `_type: "setparam"` | `setparam`: 131 lines (`1f2fe22`) / 138 lines (`fdca163` with OOB cap); `reboot`: top-level `_type` | On `fdca163`, `_type: "reboot"` triggers `reboot requested (emulated reboot)` and `mesh-halt` is `ack-virtual` | none (stays virtual) | **OBSERVED (`1f2fe22` & `fdca163`)** |
| 13 | both | forget / re-adopt | Historical M0 (`2026-11-13`) | `_type: "cmd", cmd: "set-adopt"` | Not re-run here because `2a` updated `switch_caps` without re-adoption | — | none | **NOT OBSERVED in this run** (historical M0) |
| 14 | AP | rename (`name: "hpen-e7-test"`) | `1f2fe22` & **`fdca163` (`2b`)** | `_type: "setparam"` | `system_cfg` `185 -> 186` (`+ resolv.host.1.name=hpen-e7-test`) | Next inform echoes `cfgversion`; `stat/device.name` updated | none | **OBSERVED (`1f2fe22` & `fdca163`)** |
| 15 | AP | radio channel / width / power (`wifi-na` `channel: 36, ht: "80", tx_power_mode: "medium"`) | `1f2fe22` & **`fdca163` (`2b`)** | `_type: "setparam"` | `system_cfg` `185 -> 185` (`-2 / +2`: `radio.2.channel=auto->36`, `radio.2.txpower_mode=auto->medium`; `radio.2.ieee_mode=11naht40` unchanged while `radio_caps: 0`) | Next inform echoes `cfgversion`; `radio_table` keeps Mist fixture observation | Deferred (D-053 / Mist `radio_config` notes) | **OBSERVED (`1f2fe22` & `fdca163`)** |
| 16 | AP | throwaway WLAN create -> disable -> delete (`rest/wlanconf`) | `1f2fe22` & **`fdca163` (`2b`)** | Create: `_type: "setparam"` (`185 -> 314`); Disable: `_type: "setparam"` (`314 -> 185`); Delete (after disable): `noop` | `system_cfg` `-1 / +130` lines (`radio.2/3`, `aaa.1/2.*`, `wireless.1/2.*`, `bridge.1.*`, `netconf.3/4.*`, `ebtables.*`) | When `wlanconf` SSID matches Mist fixture `essid`, **`stat/sta` (`count: 1`) and `vap_table` (`count: 1`) appear** | Deferred (not allowlisted) | **OBSERVED (`1f2fe22` & `fdca163`)** |
| 17 | AP | locate on/off & virtual restart (`cmd/devmgr`) | `1f2fe22` & **`fdca163`** | Locate: `_type: "cmd"`; Restart: **`_type: "reboot"`** (`reboot_type: "soft"`) + `_type: "setparam"` | Same keys as rows 11–12 | Virtual reboot & `ack-virtual` verified on `fdca163` | none (virtual) | **OBSERVED (`1f2fe22` & `fdca163`)** |

## Verbatim `system_cfg` diffs from `fdca163` captures (`capture-check -reviewed-full` = 0 findings)

Local capture files on isolated lab guest: `capture-20261206T221444Z.jsonl` (`run-2a`, `-exp-switch-feature-caps 536870912`) and `capture-20261206T221528Z.jsonl` (`run-2b`, `-exp-switch-feature-caps 536870912 -exp-udapi-version 2.0.0`). Both passed `controller-sidecar capture-check -reviewed-full` with `0` findings.

### Baseline `# switch` section on `fdca163` with `-exp-switch-feature-caps 536870912` (`138` total `system_cfg` lines vs `131` without OOB bit)

Enabling bit `536870912` (`UNIFI_SWITCH_CAP_OOB_PORT`) adds the 7 `switch.oob.*` lines at the bottom of `# switch`:

```ini
# switch
switch.power_source.status=disabled
switch.managementvlan=1
switch.wevent.idp=enabled
switch.wevent.mcip=10.254.33.130
switch.wevent.key=<redacted>
switch.jumboframes=disabled
switch.mtu=9216
switch.vlan.1.id=1
switch.vlan.1.mode=untagged
switch.vlan.1.status=enabled
switch.routing_enabled=false
switch.port.1.name=Port 1
switch.port.1.opmode=switch
...
switch.port.24.name=Port 24
switch.port.24.opmode=switch
switch.port.25.name=QSFP28 1
switch.port.25.opmode=switch
...
switch.port.28.name=QSFP28 4
switch.port.28.opmode=switch
switch.port.29.name=MGMT
switch.port.29.opmode=switch
# <comment>
switch.oob.enabled=enabled
switch.oob.dhcp_enabled=enabled
switch.oob.ip=10.254.52.173
switch.oob.mask=10.254.52.173
switch.oob.speed=1000
switch.oob.autoneg=enabled
switch.oob.ipv6.enabled=disabled
```

### Row 1 (`fdca163`): Switch rename (`138 -> 139` lines, then `139 -> 138` on restore)

```diff
+ resolv.host.1.name=hpen-eav-test
```

Restore:

```diff
- resolv.host.1.name=hpen-eav-test
```

### Row 2 (`fdca163` `2a` & `2b`): Switch port 5 description (`138 -> 138` lines, `-1 / +1`)

Set `port_overrides: [{"port_idx": 5, "name": "HPEN-2A-TEST"}]`:

```diff
- switch.port.5.name=Port 5
+ switch.port.5.name=HPEN-2A-TEST
```

Restore `port_overrides: []`:

```diff
- switch.port.5.name=HPEN-2A-TEST
+ switch.port.5.name=Port 5
```

### Rows 4 & 5 (`fdca163` `2b`): Switch PoE `off`/`auto` (port 2) and `forward: "disabled"` / `active: false` (port 5)

- **Row 4a (`port_idx: 2, poe_mode: "off", setting_preference: "manual"`):** `PUT` returned `HTTP 200 {"rc": "ok"}`, controller sent `_type: "setparam"`, line count **`138 -> 138` with `0` PoE lines added** (`switch.port.2.name=Port 2` and `switch.port.2.opmode=switch` remained the only `switch.port.2.*` lines).
- **Row 4b (`port_idx: 2, poe_mode: "auto", setting_preference: "manual"`):** `PUT` returned `HTTP 200`, replies `["noop", "noop"]`.
- **Row 5 (`port_idx: 5, forward: "disabled"` and `active: false`):** `PUT` returned `HTTP 200`, replies `["noop", "noop"]`, `force-provision` stayed `138` lines with `0` changes, and `stat/device.port_table[4]` remained `enable: true, forward: "all"`.

### Rows 6 & 7 (`fdca163` `2b`): Switch port 5 manual speed/duplex + isolation/STP (`138 -> 142` lines, `-0 / +4`)

Set `port_overrides: [{"port_idx": 5, "setting_preference": "manual", "autoneg": false, "speed": 1000, "full_duplex": true, "isolation": true, "stp_port_mode": false}]`:

```diff
+ switch.port.5.autoneg=disabled
+ switch.port.5.duplex=enabled
+ switch.port.5.speed=1000
+ switch.port.5.ld_mode=disabled
```

(`isolation: true` and `stp_port_mode: false` produced no lines with `switch_caps.feature_caps = 536870912`.)

### Row 14 (`fdca163` `2b`): AP rename (`185 -> 186` lines, then `186 -> 185` on restore)

```diff
+ resolv.host.1.name=hpen-e7-test
```

### Row 15 (`fdca163` `2b`): AP `wifi-na` radio settings (`185 -> 185` lines, `-2 / +2`)

Set `wifi-na` (`radio.2` in `system_cfg`; note `radio.1` is `wifi-6e`, `radio.2` is `wifi-na`, `radio.3` is `wifi-ng`) to `channel: 36, ht: "80", tx_power_mode: "medium"`:

```diff
- radio.2.txpower_mode=auto
- radio.2.channel=auto
+ radio.2.txpower_mode=medium
+ radio.2.channel=36
```

(`radio.2.ieee_mode=11naht40` did not change to `80` because `UAPA697` has `radio_caps: 0` in `model_profiles.json`.)

### Row 16 (`fdca163` `2b`): AP throwaway WLAN create & disable (`185 -> 314` lines on create, `314 -> 185` on disable)

Create open WLAN on `2g` + `5g` (`-1 / +130` lines; SSID replaced with `<TEST_SSID>`):

```diff
- ebtables.status=disabled
+ radio.2.devname=ath0
+ radio.2.status=enabled
+ radio.3.devname=ath1
+ radio.3.status=enabled
+ aaa.1.pmf.status=disabled
+ aaa.1.pmf.mode=0
+ aaa.1.ft.status=disabled
+ aaa.1.country_beacon=disabled
+ aaa.1.11k.status=disabled
+ aaa.1.br.devname=br0
+ aaa.1.devname=ath0
+ aaa.1.driver=madwifi
+ aaa.1.ssid=<TEST_SSID>
+ aaa.1.status=disabled
+ aaa.1.id=2
+ aaa.1.verbose=2
+ aaa.1.p2p=disabled
+ aaa.1.p2p_cross_connect=disabled
+ aaa.1.proxy_arp=disabled
+ aaa.1.is_guest=false
+ aaa.1.tdls_prohibit=disabled
+ aaa.1.bss_transition=enabled
+ aaa.1.radius.macacl.status=disabled
+ aaa.1.hide_ssid=false
+ wireless.1.mode=master
+ wireless.1.devname=ath0
+ wireless.1.id=2
+ wireless.1.status=enabled
+ wireless.1.authmode=<redacted>
+ wireless.1.l2_isolation=disabled
+ wireless.1.is_guest=false
+ wireless.1.security=none
+ wireless.1.addmtikie=disabled
+ wireless.1.ssid=<TEST_SSID>
+ wireless.1.hide_ssid=false
+ wireless.1.mac_acl.status=enabled
+ wireless.1.mac_acl.policy=deny
+ wireless.1.wmm=enabled
+ wireless.1.uapsd=disabled
+ wireless.1.parent=wifi-na
+ wireless.1.puren=0
+ wireless.1.pureg=1
+ wireless.1.usage=user
+ wireless.1.wds=disabled
+ wireless.1.mcast.enhance=0
+ wireless.1.multicast.inspect=false
+ wireless.1.autowds=disabled
+ wireless.1.vport=disabled
+ wireless.1.vwire=disabled
+ wireless.1.schedule_enabled=disabled
+ wireless.1.no2ghz_oui=disabled
+ wireless.1.element_adopt=disabled
+ wireless.1.mcastrate=auto
+ wireless.1.dtim_period=3
+ aaa.1.iapp_key=<redacted>
+ aaa.2.br.devname=br0
+ aaa.2.devname=ath1
+ aaa.2.ssid=<TEST_SSID>
+ wireless.2.devname=ath1
+ wireless.2.status=enabled
+ wireless.2.authmode=<redacted>
+ wireless.2.security=none
+ wireless.2.ssid=<TEST_SSID>
+ wireless.2.parent=wifi-ng
+ aaa.2.iapp_key=<redacted>
+ bridge.1.port.2.devname=ath0
+ bridge.1.port.3.devname=ath1
+ netconf.3.status=enabled
+ netconf.3.devname=ath0
+ netconf.3.ip=10.254.120.126
+ netconf.3.autoip.status=disabled
+ netconf.3.promisc=enabled
+ netconf.3.up=enabled
+ netconf.4.status=enabled
+ netconf.4.devname=ath1
+ netconf.4.ip=10.254.120.126
+ netconf.4.autoip.status=disabled
+ netconf.4.promisc=enabled
+ netconf.4.up=enabled
+ ebtables.status=enabled
+ ebtables.add_vlan.status=disabled
+ ebtables.1.cmd=-t nat -A PREROUTING --in-interface ath0 -d BGA -j DROP
+ ebtables.2.cmd=-t nat -A POSTROUTING --out-interface ath0 -d BGA -j DROP
+ ebtables.3.cmd=-t nat -A PREROUTING --in-interface ath1 -d BGA -j DROP
+ ebtables.4.cmd=-t nat -A POSTROUTING --out-interface ath1 -d BGA -j DROP
```

(`aaa.2.*` and `wireless.2.*` carry the 2.4 GHz `ath1` counterpart of `aaa.1.*` / `wireless.1.*`, plus `minrate_data=1000`, `beacon_rate=1000`, `mgmt_rate=1000`, `minrate_cck_rates.status=true`. Disabling the WLAN removed all 130 lines and restored `ebtables.status=disabled` `314 -> 185`; deleting the disabled WLAN afterwards sent `noop` only.)

## Historical `1f2fe22` Observations (Retained for Provenance)


All captures below come from local capture `capture-20261206T210531Z.jsonl` on the isolated `10.6.109` lab guest (kept local; `capture-check -reviewed-full` flagged 7 lines where 32-hex device keys inside `system_cfg` multiline strings were not stripped by `Sanitizer.ReplyFull`, and `Sanitizer.freeTextFull` rewrote dotted `system_cfg` keys matching `hostRE` into `host-<hex>.invalid`). Credentials, keys, and identifiers are redacted below.

### Rows 1–7 (`USWF001` switch device/port edits on `1f2fe22`): `HTTP 400 api.err.OobPortNotSupported`

- **Times (UTC):** `2026-12-06T21:05:43Z` (`S1` port 5 name), `21:06:31Z` (`S2a` port 2 `poe_mode: "off"`), `21:06:51Z` (`S2b` port 2 `poe_mode: "auto"`), `21:07:37Z` (`S3a` port 5 `forward: "disabled"`), `21:08:23Z` (`S4a` port 5 `speed: 1000, autoneg: false, isolation: true`), `21:09:16Z` (`S5a` switch `name`).
- **Controller API response:** `HTTP 400` `{"meta": {"rc": "error", "msg": "api.err.OobPortNotSupported"}, "data": []}`.
- **Observed controller -> switch replies over >= 2 inform intervals (24 s) each:** `["noop", "noop"]` only (`cfgversion` stayed `47efface39a30147`).
- **Root cause verified in MongoDB + `capability_bits.json`:** `USWF001` has 29 ports (`ports 1–24` standard, `25–28` SFP28, `29` MGMT). On adoption, `10.6.109` sets `port_table[28].oob = true` and `oob_port_config: [{"enabled": true}]` on the `device` document, while the emulated `USWF001` profile sends `switch_caps: {"vlan_caps": 7}` without `UNIFI_SWITCH_CAP_OOB_PORT` (`536870912`). Every subsequent `PUT /api/s/default/rest/device/{id}` fails controller validation until that capability mismatch is resolved.

### Row 11 & Row 17a (`USWF001` & `UAPA697` locate on / off)

- **Times (UTC):** Switch `2026-12-06T21:10:00Z` (`set-locate`), `21:10:22Z` (`unset-locate`); AP `21:14:20Z` (`set-locate`), `21:14:40Z` (`unset-locate`).
- **Sanitized reply bodies:**
  ```json
  {
    "_id": "<id>",
    "_type": "cmd",
    "cmd": "set-locate",
    "datetime": "2026-12-06T21:10:00Z",
    "device_id": "<device_id>",
    "server_time_in_utc": "1796591411536",
    "time": 1796591400908
  }
  ```
  ```json
  {
    "_id": "<id>",
    "_type": "cmd",
    "cmd": "unset-locate",
    "datetime": "2026-12-06T21:10:22Z",
    "device_id": "<device_id>",
    "server_time_in_utc": "1796591435553",
    "time": 1796591422941
  }
  ```
- **Emulator handling:** `set-locate` classified `lifecycle` (`ack-virtual`), `unset-locate` classified `unknown` (`reject`); `inform.Session.Apply` logs `ignoring cmd` for both; next inform unchanged.

### Row 12 & Row 17b (`USWF001` `force-provision`, `USWF001` & `UAPA697` `restart`)

- **Switch `force-provision` (`2026-12-06T21:10:48Z`):**
  ```json
  {
    "_type": "setparam",
    "blocked_sta": "",
    "cfgversion": "877ff23d9c198240",
    "mgmt_cfg": "capability=notif,fastapply-bg,notif-assoc-stat\ncfgversion=877ff23d9c198240\nled_enabled=true\nmgmt_url=https://10.254.24.171:8443/manage/site/default\nreport_crash=true\nselfrun_guest_mode=pass\nstun_url=stun://10.254.24.171:3478/\nuse_aes_gcm=true",
    "server_time_in_utc": "1796591459670",
    "system_cfg": "# unifi ... (131 lines: # unifi, # system, # users, # vlan, # bridge, # netconf, # dhcpc, # route, # resolv, # switch [switch.power_source.status=disabled, switch.routing_enabled=false, Port 1..24, QSFP28 1..4, MGMT], # sshd, # ntpclient, # misc)"
  }
  ```
  Next inform updated `cfgversion` to `877ff23d9c198240`.
- **Switch `restart` (`2026-12-06T21:11:11Z`) and AP `restart` (`2026-12-06T21:15:00Z`):**
  - When restarting the switch, controller first sent `{"_type": "cmd", "cmd": "mesh-halt", "timeout": 600, ...}` to the AP, then sent to the switch:
    ```json
    {
      "_id": "<id>",
      "_type": "reboot",
      "datetime": "2026-12-06T21:11:11Z",
      "device_id": "<device_id>",
      "reboot_type": "soft",
      "server_time_in_utc": "1796591480710",
      "time": 1796591471124
    }
    ```
    followed on the next inform by `{"_type": "setparam", "blocked_sta": "", "interval": 12, "server_time_in_utc": "..."}` (`interval: 13` for the AP).
  - **Mismatch found:** `emu/commands.go` classifies `_type: "reboot"` as `lifecycle`/`ack-virtual`, but `inform/session.go` only handles `"reboot"` inside `_type: "cmd"`, so `Session.Apply` emits `EffectUnknownType` (`ignoring unknown response _type "reboot"`) and does not reset virtual `bootTime`/uptime.

### Row 14 (`UAPA697` AP rename + restore)

- **Times (UTC):** `2026-12-06T21:13:30Z` (set `name: "hpen-e7-test"`), `21:13:56Z` (restore).
- **Reply:** `_type: "setparam"` (`cfgversion: "dcf23e90b6b43d06"` -> `"6740cf2a79302a3c"`, `system_cfg` 186 lines; exactly 1 line changed carrying the device hostname `hpen-e7-test` -> `E7`). Next inform echoed new `cfgversion`.

### Row 15 (`UAPA697` AP radio change + restore)

- **Times (UTC):** `2026-12-06T21:11:31Z` (`wifi-na` set `channel: 36, ht: "80", tx_power_mode: "medium"`), `21:11:46Z` (restore `channel: "auto", ht: "40"`).
- **Reply:** `_type: "setparam"` (`cfgversion: "53707beb83adb05d"` -> `"29fe6ee0078927d0"`, `system_cfg` 185 lines; channel line changed `auto` -> `36` -> `auto`).
- **Next-inform / UI effect:** `cfgversion` updated on next inform; `radio_table` in inform continues to report the Mist fixture's observed state (`channel: 36, ht: "40", tx_power: 17`), while controller `stat/device.radio_table` reflects the configured `radio_table` document. Note: `PUT .../rest/device/{id}` with a `radio_table` entry omitting `tx_power_mode` merges rather than clearing `tx_power_mode` in MongoDB.

### Row 16 (`UAPA697` throwaway WLAN create -> disable -> delete)

- **Times (UTC):** Create `2026-12-06T21:12:12Z` (`POST /api/s/default/rest/wlanconf`, open test SSID on `2g`+`5g`), Disable `21:12:41Z` (`PUT` `enabled: false`), Delete `21:13:08Z` (`DELETE`).
- **Replies:**
  - **Create:** `_type: "setparam"` (`cfgversion: "4d0bd829a739e890"`, `system_cfg` grew from **185 to 314 lines** (+129 lines adding `ath0`/`ath1`, `aaa.1.*`, `wireless.1.*` blocks for the new SSID on `wifi-ng` and `wifi-na`).
  - **Disable:** `_type: "setparam"` (`cfgversion: "bf03de4eed0c9ee0"`, `system_cfg` returned from **314 to 185 lines**).
  - **Delete (while already disabled):** `["noop", "noop"]` (effective AP `system_cfg` unchanged since disabling already removed the active VAP lines).
- **Restoration verified:** `wlanconf` count restored to `0`.

