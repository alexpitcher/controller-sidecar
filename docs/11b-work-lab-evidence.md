# Work-lab pair: evidence log

Kept separate from `docs/11-evidence-log.md` so the two lab testers' branches do not collide on merge. Rule as there: only what was run and observed. Requests, discussion and the development agent's replies for this pair are on the lab-pair record. No identifiers: addresses, MACs, serials and Mist ids are in the lab tester's local notes only.

**The rig.** A disposable guest running UniFi Network `11.1.61` inside UniFi OS Server `5.1.42` (inform on loopback, discovery blocked, auto-upgrade off). The lab-owned spare switch is a CX 6300M **24SR5** (JL660A), AOS-CX `FL.10.17.1030`, REST `v10.17`, factory reset on the maintainer's instruction, uplink on copper port `1/1/24`. The lab-owned spare AP is a Mist **AP45** in a Mist site of its own, on switch port `1/1/1`. Personas: `USWF001` and `UAPA697`.

Earlier entries for this rig (controller build, first adoption, locating the pair) are in `docs/11-evidence-log.md` under 2026-12-07, merged as `513f59c`.

## 2026-12-07, 12:35Z-13:20Z: first live day on the pair

### Build `6b3ae4e` and `ac84afa`: reads, first writes, findings (posted on the lab-pair record as W1-W8 and three comments)

| # | Item | Status | Observed |
|---|---|---|---|
| W2 | Read-only against REST `v10.17` | **PASS** | `probe-aoscx`: 28 ports in layout. `acceptance`: 10 passed, 1 failed (`C1`). |
| W3 | Layout | **FAIL** | `C1`: 26 ports report `max_speed` 5000 where the 24SR10 manifest expects 10000. Interfaces: `1/1/1-24` `RJ45`, speeds `100,1000,2500,5000`; `1/1/25-28` `SFP56`, speeds `1000,10000,25000,50000`. PoE: `Class6` assigned on the powered port, chassis `available_power: 370`. |
| W4 | Live pair through the personas | **PASS** | Controller shows port 1 at 5000 with PoE draw and port 24 at 1000; AP radios and wired speed follow Mist. |
| W4b | Personas joined in the controller | **FAIL** | The real AP appears as an unknown wired client on switch port 1; the AP persona's `uplink`, `last_uplink` and `uplink_table` are empty. |
| W4c | PoE mode offered | **OBSERVED** | Ports 1-24 report `poe_caps: 7`, `media: GE`; the maintainer sees only PoE+ selectable. |
| W6 | VLAN from UniFi to the switch | **PASS** (test range) | `APPLIED vlan-create vlan 3902 verified by read-back`, `APPLIED port-access port 6 vlan 3902 verified by read-back`; independent `switch-config`: `1/1/6 access/3902`, others `access/1`. |
| W7 | VLAN present before start | **FAIL** | VLAN 3901 was baseline and never created; `port-trunk-add port 6 vlan 3901: VLAN 3901 does not exist`. Not re-run on the newer build. |
| D-078 | Forced speed/duplex, port 5 | **PASS** (tool read-back), restore independently read | `APPLIED link-force port 5 1000/full`, `100/full`, `APPLIED link-restore port 5`, each `verified by read-back`; `user_config` key list after restore equals the baseline. A port already forced at start is baseline and not written. |
| S1 | REST session limit | **FAIL** (tool) and operator error | `lab` does not log out on `SIGTERM`. Three runs stopped that way left sessions open: 14 REST logins, 8 logouts, 11 `maximum session limit is reached` (limit 6 per user); new logins got `HTTP 401`. After `https-server session close all` the running sidecar missed one poll (`HTTP 503`) and recovered unaided. |

### Build `673ab50`: the development agent's list (D-076, D-077, D-079) and the unhide retest

| # | Item | Status | Observed |
|---|---|---|---|
| D-079 | Persona versions and update badge | **PASS** | `stat/device`: `USWF001` `version: 7.6.11.17272`, `UAPA697` `version: 8.8.14.20179`; both `upgradable: false`, `upgrade_to_firmware` absent, `state: 1`. |
| D-077 | Upgrade command with no update on offer | **NOT SENT** | `POST cmd/devmgr {"cmd":"upgrade"}` for each persona returned `rc: ok`; the controller sent neither persona anything (no `upgrade` in the log or capture); versions, `state: 1` and uptime unchanged. Earlier today, on the old versions with controller auto-upgrade on, it did send the switch persona `upgrade` (`class=lifecycle disposition=ack-virtual`, `upgrade to 7.6.11.17272 applied (emulated reboot)`, stayed `CONNECTED`). The real switch and AP were not contacted by either. |
| D-076a | WPA2/WPA3 transition WLAN (`hpen-test-psk23`, 2.4+5+6 GHz, VLAN 3902) | **PASS** | Controller emitted `aaa.3.wpa3.support=enabled`, `aaa.3.wpa3.transition=enabled`, `aaa.3.pmf.mode=1`, `aaa.3.br.devname=br0.3902`. Log: `APPLIED wlan-create ssid="hpen-test-psk23" bands=[24 5 6] hide=false (was , verified=true)`. Mist: `auth.type: psk`, `pairwise: ["wpa2-ccmp","wpa3"]`, `bands: ["24","5","6"]`, `vlan_id: 3902`, passphrase present. |
| D-076b | WPA3-only WLAN (`hpen-test-psk3`, 5+6 GHz, VLAN 3902) | **PASS** | Controller emitted `aaa.N.wpa3.support=enabled`, `wpa3.transition=disabled`, `pmf.mode=2` (N = 4 and 7, one per band). Log: `APPLIED wlan-create ssid="hpen-test-psk3" bands=[5 6] hide=false (was , verified=true)`. Mist: `pairwise: ["wpa3"]`, `bands: ["5","6"]`, `vlan_id: 3902`, passphrase present. First attempt was refused by the controller, not the sidecar: `api.err.TooManyWirelessNetwork` (`wlan_count: 5, max_wlan: 4` on 5 GHz). |
| D-076c | Power levels, 5 GHz (`radio.2.txpower_mode`) | **PASS** | `auto -> low`: `APPLIED radio band 5 power 8 dBm`; `-> medium`: `12 dBm`; `-> high`: `17 dBm`; `-> custom` with `radio.2.txpower: auto -> 10`: `10 dBm`; `-> auto`: `power auto (was 10)`. Each `verified=true`; Mist `radio_config.band_5.power` read 8, 12, 17, 10, then `null`; live `radio_stat.band_5.power` followed (8, 12, 10 seen; it lags a poll). |
| D-076d | Channel back to auto | **PASS** | `radio.2.channel: 44 -> auto`: `APPLIED radio band 5 channel auto (was 44, verified=true)`; Mist `radio_config.band_5.channel: null`. |
| D-076e | Width 80 MHz on 5 GHz | **NOT OBSERVED** | `radio_table` `na` `ht` set to `"80"` (string) and to `80` (number, which the controller stored): the controller sent no `setparam` with a changed `radio.2.ieee_mode`, so nothing was mapped. Mist `band_5.bandwidth` stayed 40. |
| D-076f | Width written at start-up | **OBSERVED, check intent** | On the first `system_cfg` after start (the baseline) the log has `APPLIED radio band 5 width 40 MHz (was (none), verified=true)` and the same for band 6, and Mist `radio_config` gained `bandwidth` 20 / 40 / 40 on all three bands, although nothing had been changed in UniFi. They remain after `auto`. |
| W5 retest | Re-enable plus unhide in one edit | **FAIL** (still, on `673ab50`) | Clean sequence on `hpen-test-psk23`: `hide only` -> `APPLIED wlan-hide ... hide=true (was false)`, Mist `hide_ssid: true`. `disable only` -> `APPLIED wlan-disable`, Mist `enabled: false`. `enable + unhide in one edit` -> `APPLIED wlan-create ssid="hpen-test-psk23" ... hide=false (was false, verified=true)`, Mist **`enabled: true, hide_ssid: true`**. The controller did send `hide_ssid=false`; the sidecar's "was false" shows it compared against its own record, not Mist's value, and the verification passed while Mist disagreed. |
| W9 | Deleting a baseline WLAN that was never in Mist | **OBSERVED** | Two WLANs present in the controller before start were deleted there: `FAILED wlan-disable ssid="hpen-test-open1" ...: no WLAN named "hpen-test-open1" at this site` (and `open2`). Harmless, but it is logged as a failure. |
| W10 | Clean stop | **PASS** | `SIGINT` to `lab`: one logout line, run report written, new REST logins accepted afterwards. |

### Build `98de514`: re-run of the fixes (D-080, D-081, D-082)

| # | Item | Status | Observed |
|---|---|---|---|
| W5 | Re-enable + unhide in one edit (D-081) | **PASS** | Same three steps on `hpen-test-psk23`. `hide only`: `APPLIED wlan-hide ... hide=true`, Mist `hide_ssid: true`. `disable only`: `APPLIED wlan-disable`, Mist `enabled: false`. `enable + unhide`: `APPLIED wlan-create ssid="hpen-test-psk23" bands=[24 5 6] hide=false (was false, verified=true; was true, verified=true; was true, verified=true; was 3902, verified=true; was ["24","5","6"], verified=true; ...)`, Mist **`enabled: true, hide_ssid: false`**, `vlan_id: 3902`, `pairwise: ["wpa2-ccmp","wpa3"]`, bands and passphrase unchanged. |
| D-076e | 80 MHz on 5 GHz, channel fixed at 44 | **PASS** (resolved by D-082) | Capture lines: `radio.2.channel: auto -> 44`, `radio.2.ieee_mode: 11naht80 -> 11naht40`, then `radio.2.ieee_mode: 11naht40 -> 11naht80`. Log: `APPLIED radio band 5 width 40 MHz (was 80, verified=true)`, `APPLIED radio band 5 width 80 MHz (was 40, verified=true)`. Mist `radio_config.band_5: {"bandwidth": 80, "channel": 44}`. On `673ab50` the controller sent no `ieee_mode` change for the same edit. |
| D-076f | No width write at start-up, **clean** AP state (`ap-managed-state.json` removed) | **PASS** | First `system_cfg`: `baseline taken (3 WLAN(s), 2 radio channel(s)); only later changes are applied`; no `APPLIED` line; Mist `radio_config` unchanged. |
| D-076f | No width write at start-up, **old** state | **PASS** for widths | No width line on the first `system_cfg` after two restarts from the persisted state. |
| W11 | Passphrase WLANs rewritten after every restart | **FAIL** (new) | On the first `system_cfg` after each restart from persisted state, with no WLAN edited in UniFi: `APPLIED wlan-auth ssid="hpen-test-psk23" ... (was (auth redacted), verified=true)` and the same for `hpen-test-psk3`. Seen at 14:38:44Z and again at 14:46:01Z (two separate starts). Mist `auth.type`, `pairwise` and passphrase presence were the same before and after, so it looks like a rewrite of an unchanged value, presumably because the passphrase is (rightly) not in the state file and so always reads as changed. The open WLAN is not rewritten. |
| W12 | A change that lands in the baseline is never applied | **OBSERVED** (same shape as W7) | From clean state I set 5 GHz power to custom 9 in UniFi before the first `system_cfg`; it became part of the baseline, Mist `power` stayed `null`, and UniFi then shows 9 dBm while the AP is on auto. Setting it back logged `APPLIED radio band 5 power auto (already set)`. |
| D-080 | `unifi_model: auto`, no `-map` | **PASS** for `lab`; **acceptance still FAIL** | `lab`: `persona chosen from the hardware: EAV-XG-24-PoE (24 access + 4 high-speed ports mapped onto EAV-XG-24-PoE)`; adoption restored, both `CONNECTED`, 29 `port_table` rows, port 1 at 5000 and port 24 at 1000; **no** `layout warning` line in the run. But `probe-aoscx` and `acceptance` with the same config still print `layout warning: 26 port(s) report a different maximum speed than expected ... layout expects 10000` and `C1` FAIL (10 passed, 1 failed), so those two commands have not picked up the hardware-derived layout. AP persona left as `E7` explicitly (AP45 refused under auto, as you said). |

### Build `25bca24`: lab-owned switch pin, uplink refusal, existing VLANs (D-084), 15:00Z-15:10Z

The pin was written into the local config by the lab tester from the serial the switch itself reports, on the maintainer having named this switch as the lab-owned spare.

| # | Item | Status | Observed |
|---|---|---|---|
| P1 | Wrong serial in `lab_owned.cx_serial` | **PASS** | `error: this switch's serial does not match lab_owned.cx_serial: refusing to write (wrong switch)`; the process exits before informing. |
| P2 | Correct serial (read from `system/subsystems/chassis,1` `product_info.serial_number` on REST `v10.17`; the path works) | **PASS** | `write scope: LAB-OWNED switch (serial matched the pin): any front-panel port except the configured uplinks, any VLAN except VLAN 1 and the management VLAN(s)`. |
| P3 | Reconcile of VLANs the controller already had (W7) | **PASS**, one gap | Controller held VLANs 26, 3901, 3902 and port 6 native 3902 before start. First `system_cfg`: `APPLIED vlan-create vlan 26 verified by read-back`, `APPLIED port-trunk-add port 6 vlan 26 verified by read-back`. Independent read: switch VLANs `1, 26, 3901, 3902`. **Gap:** `1/1/6` reads `native-untagged`, `vlan_tag 3902`, `vlan_trunks [26]`: VLAN 3901 is not tagged on port 6 although the controller tags every other network there (port 7, set afterwards, got both). 3901 on port 6 is the write that failed on the old build (W7), so it may be remembered as done in `vlan-managed-state.json`. |
| P4 | The maintainer's VLAN 26 on a port, from UniFi | **PASS** | Port 7 native set to the VLAN 26 network: `APPLIED port-access port 7 vlan 26`, `APPLIED port-trunk-add port 7 vlan 3901`, `... vlan 3902`, each `verified by read-back`. Independent read: `1/1/7` `native-untagged`, `vlan_tag 26`, `vlan_trunks [3901, 3902]`. Uplink `1/1/24` and the AP's port `1/1/1` unchanged (`vlan_mode`, `vlan_tag` null, no trunks). |
| P5 | Uplink refused (`personas.switch.uplink_ports: ["1/1/24"]`), through `cx-write` | **PASS at the transport, not at the writer** | `cx-write -port 1/1/24 -set description=... -apply`: `FAILED: aoscx: PATCH: safety: mutating request blocked (v1 is read-only): PATCH .../system/interfaces/1/1/24; AND the revert to "" FAILED: ...`; the port's description is still null. But the **dry run** on the same port says `DRY RUN: would set description to "hpen-uplink-test". Nothing was written. Add -apply to write.`, so the policy check does not refuse the uplink; only the transport does, with a message about "v1 is read-only" and a failed revert of a write that never happened. |
| P6 | `cx-write` with the pin | **OBSERVED** | With the same pinned config, `cx-write -port 1/1/24 -set vlan-access=26` and `-set vlan-delete=1` answer `denied by policy: VLAN ... is outside what this switch may use (3900-3999)`: the operator tool keeps the home scope and ignores the pin. Fine if intended; say so in its help. |

### Build `aadf1a7` (D-085 to D-088), first pass, 15:26Z-15:32Z

| # | Your item | Status | Observed on the 24SR5 / AP45 |
|---|---|---|---|
| A1 | Serial key path | **PASS** | `system/subsystems/chassis,1` `product_info.serial_number` returns the serial on REST `v10.17` (also has `part_number`, `product_name`, `base_mac_address`). Pin matched: `write scope: LAB-OWNED switch (serial matched the pin)`. |
| A2 | Uplink learned with `uplink_ports: []` | **PASS for the uplink, FAIL for what else it catches** | 1 s after start: `the port facing this host is known; never written: 1/1/24 1/1/25 1/1/26 1/1/27 1/1/28 1/1/6 1/1/7`. `1/1/24` is right. **`1/1/6` and `1/1/7` are not uplinks**: they are the two access ports the sidecar itself gave tagged VLANs from UniFi an hour ago ("ports already configured as trunks"). They are now refused for good: `FAILED port-access port 7 vlan 26: ... port 1/1/7 is an uplink or a LAG member and is never writable` (7 such lines), so the maintainer's VLAN ports can no longer be changed from UniFi and the P3 fix cannot run. All four empty SFP56 cages are also frozen, so the maintainer cannot configure a 50G port either. Also: port 24 now reports `is_uplink: false` to the controller (it was `true` when configured). |
| A3 | P3 (3901 on port 6) | **BLOCKED by A2** | `1/1/6` still `vlan_trunks [26]`. |
| A4 | Reconcile, VLAN already on the switch | **FAIL** | `FAILED vlan-create vlan 3902: VLAN 3902 already exists (name "hpen-unifi-3902"): refusing to touch it`. You said "already exists" is success; it is logged as a failure (the VLAN was created by the sidecar itself). |
| A5 | `acceptance` C1 under `auto` | **PASS** | `11 passed, 0 failed`. Wording only: `C1 layout matches the 24SR10 shape` on a 24SR5. |
| A6 | P5 uplink refused in the policy | **PASS** | Dry run and `-apply` both: `denied by policy: port 1/1/24 is an uplink or a LAG member and is never writable`; no revert line. |
| A7 | D-088 `speed_caps` from the switch | **PASS** | `stat/device`: ports 1-24 `speed_caps: 1048808`, 25-28 `1089824`, 29 `1048623`: the same values my experiment found, now from the product build. `media` still `GE` / `SFP28`. |
| A8 | D-088 `poe_caps` | **PARTLY** | Ports 1-24 now `poe_caps: 3` (AF + AT): passive 24 V is gone, but so is anything above PoE+. This switch assigns `Class6` / `pd_type: Type3`; **`35`** (adds `8023BT_TYPE3`) is the value the maintainer saw draw the PoE++ icon. Your 15 / 31 / 63 / 127 list is answered by the bit table: 8 and 16 are the passthrough bits, 32 is BT Type 3, 64 is BT Type 4; shown by eye: 7 one plus, 35 two, 99 three. |
| A9 | D-088 forced 2.5G / 5G | **FAIL** | Port 2 (down), UniFi forced 2500 then 5000: `link intent: FAILED link-force port 2 2500/full: aoscx: PATCH: safety: mutating request blocked (v1 is read-only): PATCH .../system/interfaces/1/1/2` (same for 5000). Switch `user_config` unchanged. Back to auto: `ignored: no saved pre-change state`. The transport predicate does not allow the new body. See also my 15:24Z comment: `autoneg: off` drops a live link on this switch; `autoneg: on` with one advertised speed works. |
| A10 | Topology join (a) | **NOT JOINED** | Switch `lldp_table` row for port 1 now carries the AP persona's MAC (was the real one). But `stat/sta` still lists the **real AP MAC** as a wired client on `sw_port: 1`, last seen 2 minutes before the read, and both personas' `uplink` are empty, `last_uplink: null`, `uplink_table: []`. So the `mac_table` half is either not substituted or the client record is not ageing out; I will re-read after 10 minutes and look at the informed `mac_table` in the capture before calling it. |
| A11 | PoE draw | still `poe_power: 12.263662` (float); posted after your build, not a regression. |

### Build `aadf1a7`, second pass (topology re-read, W11, W12, `U6-Enterprise`), 15:32Z-15:40Z

| # | Your item | Status | Observed |
|---|---|---|---|
| B1 | Topology join (a), re-read after 5 min | **NOT JOINED** | The substitution works: the informed `port_table[1].mac_table` holds one (persona) MAC, the switch's `lldp_table` row for port 1 carries the persona MAC, and the real AP MAC has aged out of `stat/sta`. But both personas still have empty `uplink`, `last_uplink: null`, `uplink_table: []`. So (a) removes the phantom client and does not draw the link. Variant (b), an `uplink` object from the AP persona, is the next thing to try; say which fields and I will capture, or I can find them by experiment as I did for `speed_caps`. |
| B2 | W11, two restarts | **NO `wlan-auth` LINE, weakly exercised** | Neither restart logged any managed-mode line; but the controller also sent no `setparam` within 55 s of either (force-provision with an unchanged config sends none), so the old trigger did not occur. I will count it properly on the next restart that receives a `system_cfg`. |
| B3 | W12 with `lab_owned.ap_reconcile_baseline: true`, clean AP state | **PASS** | UniFi set to 5 GHz channel 36 and custom 13 dBm before start. Log: `reconciling what the controller already had (3 WLAN(s), 2 radio channel(s)) onto the lab-owned AP`, `APPLIED radio band 5 channel 36 (was 44)`, `APPLIED radio band 5 power 13 dBm (was null)`, then `wlan-create` for all three WLANs, each `verified=true`. Mist `radio_config.band_5: {"bandwidth": 80, "channel": 36, "power": 13}`; widths untouched. It also corrected `hpen-test-open3`, which had been left hidden in Mist by the old bug. |
| B4 | AP45 as `U6-Enterprise` under `auto` | **PASS** (adoption) | `AP persona chosen from the hardware: U6-Enterprise`, `inform model U6ENT`. I forgot the `UAPA697` record and cleared the AP's adoption state; `U6ENT` appeared pending, `cmd/devmgr adopt` -> `adoption handshake complete -> CONNECTED`, `state: 1`. `version: 6.8.2.15592`, `upgradable: false`, no `upgrade_to_firmware`. |
| B5 | `radio.N` to band map for `U6ENT` on `11.1.61` | **OBSERVED: your default is reversed** | First `system_cfg` (534 lines): `radio.1.phyname=wifi-6e` (`devname ath0`, `ieee_mode 11naht80`), `radio.2.phyname=wifi-na` (`ath1`, `11naht40`), `radio.3.phyname=wifi-ng` (`ath2`, `11nght20`). So **1 = 6 GHz, 2 = 5 GHz, 3 = 2.4 GHz**; the built default (1 = 2.4, 2 = 5, 3 = 6) would send 2.4 GHz settings to the 6 GHz radio and the reverse. I have made no radio change under this persona and will not until the map is right or I set `personas.ap.radio_bands: {1: "6", 2: "5", 3: "24"}`. Suggest deriving it from `radio.N.phyname` instead of a table: that line is in every `system_cfg`. Note `radio.1` (6 GHz) has no `channel` line at all when on auto. |
| B6 | WLAN lines and WPA3 with `radio_caps: 0` on `U6ENT` | **OBSERVED** | Transition WLAN (2.4+5+6): three VAPs, `wireless.1` parent `wifi-6e`, `.2` `wifi-na`, `.3` `wifi-ng`, all `aaa.N.br.devname=br0.3902`, `pairwise CCMP`, `pmf.mode=1`; **`aaa.1.wpa3.support=enabled`, `wpa3.transition=disabled` on the 6 GHz VAP only**; no `wpa3.*` lines on the 5 and 2.4 GHz VAPs. Open WLAN (2.4+5): `wireless.5` (`wifi-na`), `.6` (`wifi-ng`), `br0`, `pmf.mode=0`. **The WPA3-only WLAN (5+6) is not emitted at all** (baseline counted 2 WLANs of 3). So yes: `radio_caps` must be non-zero for WPA3 on 2.4/5 GHz and for a WPA3-only WLAN, as on `UAPA697`; I have not yet found the value by experiment (`50479108` / `65` is what worked there). `wireless.N.security` reads `none` on every VAP including the PSK ones, so security must be read from `aaa.N.*`. |

### Build `2bc652a` (D-089): link writer on a live port, PoE fields, power-cycle capture, 15:44Z-15:52Z

| # | Your ask | Status | Observed |
|---|---|---|---|
| C1 | Forced speeds through the service, **live** copper link (port 1, the AP45; there is no spare port with a peer) | **PASS** | UniFi force 1000 full: `APPLIED link-force port 1 1000/full verified by read-back`; switch `user_config {autoneg: on, speeds: "1000"}`, link **up 1000**. Force 2500: `APPLIED ... 2500/full`; `{autoneg: on, speeds: "2500"}`, link **up 2500**. Force 100 full: `FAILED link-force port 1 100/full: verification failed: port 1/1/1 had link before and did not come back up at 100 Mb/s within 30s with autoneg off 100 full; reverted`; switch back at `{autoneg: on, speeds: "2500"}`, link up 2500 (the AP does not link at forced 100, so the revert is the right outcome). Back to auto: `APPLIED link-restore port 1 verified by read-back`; no speed keys, link **up 5000**. AP answered ping afterwards. Not run: 10000 on a cage port (all four are empty, and frozen by A2). |
| C2 | `poe_power` rendering | **PASS** (API) | `port_table[1].poe_power: "12.26"` (`str`), `poe_voltage: "54.99"` (`str`). Owner to confirm by eye. |
| C3 | `poe_current` | **ANSWER** | The switch's numbers do agree; I quoted readings from two different moments. One read now: `measurements.power_drawn 12.263662`, `voltage 54.994`, `current 0.223` (12.26 / 54.99 = 0.223, amperes). The unit real UniFi gear uses for `poe_current` is not in our ground truth (only its type, `str`); agent 1 can read a value off the production gateway. |
| C4 | PoE capability keys on the 24SR5 | **ANSWER** | Full `poe_interface` key list for a powered port: `config.{admin_disable, allocate_by_method, cfg_power_pairs, pd_class_override, pre_standard_detect, priority}`, `effective_allocate_by_method`, `effective_priority`, `measurements.{average_power, current, peak_power, power_drawn, voltage}`, `pd_information.port.power_classification`, `pd_signature`, `pd_type`, `poe_cycle_timeout`, `poe_port_power_consumed_average`, `port_access_allocate_by_method`, `port_access_priority`, `power_down.state`, `power_mgmt.port.{cutoff_power, pse_allocated_power, pse_assigned_class, reserved_power}`, `pre_std_device_status`, `rpd_status`, `self_test_status`, `status.{pair-a,pair-b,port}.powering_status`. **There is no per-port "supported class" or "max power" field**; you are right that `Class6`/`Type3` describe the attached device. An idle port has only `config`, zero `measurements` and `powering_status: searching`. The port's own limit is in the product string (`... Class 6 PoE ...`, `system/subsystems/chassis,1` `product_info.product_description`) and `cfg_power_pairs: alt-a-and-alt-b` (4-pair, i.e. 802.3bt) on every copper port. `personas.switch.poe_caps: 35` set here: all 24 copper ports report `35`. |
| C5 | Power Cycle | **CAPTURED** | `POST cmd/devmgr {"cmd":"power-cycle","mac":<switch>,"port_idx":5}` -> `rc: ok`. Controller to device: `{"_type":"cmd","cmd":"power-cycle","port":5,"datetime":<ms>,"time":<ms>,"device_id":<id>,"_id":<id>,"server_time_in_utc":"<ms>"}`. Sidecar: `controller command "power-cycle" class=unknown disposition=reject`, `ignoring cmd "power-cycle"`; stayed `CONNECTED`. Note the key is `port` (persona index), not `port_idx`. |
| C6 | `media` strings | **SET, needs the maintainer's eyes** | Via `port_overrides`, stored by the controller as sent: port 2 `2.5GbE`, 3 `5GbE`, 4 `10GbE`, 25 `SFP+`, 26 `SFP56`, 27 `QSFP28`, 28 `SFP28` (default). I have asked the maintainer which port icons differ. |
| C7 | `radio_bands` override for `U6ENT` | **FAIL** | With `personas.ap.radio_bands: {1: "6", 2: "5", 3: "24"}` (the order `11.1.61` uses): `ap render warning: AP radio on 2.4 GHz has no persona radio; not reported` and the same for 5 and 6 GHz, so the AP's radios stop being reported. Tell me the value format it expects (I used your example's strings), or derive the map from `radio.N.phyname`. `radio_caps: 50479108` / `radio_caps2: 65` are accepted and stored on all three radios; WPA3 lines not re-captured yet. |
| A2 | (still open) | **still FAIL on `2bc652a`** | `never written: 1/1/24 1/1/25 1/1/26 1/1/27 1/1/28 1/1/6 1/1/7`. |
| — | `make scan` | **still FAIL** | `internal/netpath/netpath.go:54` on `2bc652a`. |

### Build `b5ea1a8` (D-090), 15:55Z-16:02Z

| # | Item | Status | Observed |
|---|---|---|---|
| E1 | A2: protected ports on the lab-owned switch | **PASS** | `the port facing this host is known; never written: 1/1/24` only. |
| E2 | A3 / P3: port 6 tagged VLANs | **PASS** | `reconciling 3 VLAN(s) and 2 port(s) the controller already had onto this lab-owned switch`; `APPLIED port-trunk-add port 6 vlan 3901 verified by read-back`. Independent read: `1/1/6` `vlan_tag 3902`, `vlan_trunks [26, 3901]`. |
| E3 | A4: VLAN already on the switch | **PASS** | `vlan-create vlan 26: VLAN already on the switch, nothing to do` (also 3901, 3902). |
| E4 | Same idea, port membership | **FAIL** (cosmetic) | `FAILED port-trunk-add port 6 vlan 26: VLAN 26 is already a trunk member of 1/1/6` (and two on port 7): already-true membership is logged as a failure where the VLAN case now says "nothing to do". |
| E5 | The reconcile ran only after a later change | **OBSERVED** | Force-provision with an unchanged config sends the switch no `setparam`, so nothing was reconciled for 90 s after start; it ran when I renamed a port. On a restart with nothing changed in UniFi the reconcile never happens. |
| E6 | Port name present at first `system_cfg` | **FAIL** (W12 shape, switch side) | The rename I used as the nudge (`switch.port.9.name`) arrived in that first `system_cfg`: `intent: system_cfg baseline taken (53 matching line(s)); nothing is written for existing state`; switch `1/1/9` `description` still null. VLANs are reconciled on a lab-owned switch; names, PoE and link settings are not. |
| E7 | A8: PoE++ automatic | **PASS** | `PoE: the switch's PSE is 4-pair (802.3bt): ports report PoE++ (poe_caps 35)` with no config; all 24 copper ports `35`; owner's panel shows the two-plus icon on every port. |
| E8 | Forced speed on an SFP56 cage port (empty) | **PASS** | UniFi force 10000 on port 26: `APPLIED link-force port 26 10000/full verified by read-back`, switch `{autoneg: on, speeds: "10000"}`; auto: `APPLIED link-restore port 26`, defaults. No optic, so link behaviour not shown. |
| E9 | B5: `U6ENT` radio map from `phyname` | **NOT WORKING for telemetry** | With no `radio_bands` in the config: `ap render warning: AP radio on 2.4 GHz has no persona radio; not reported` (and 5, 6 GHz), once, before the first `system_cfg`. Ten minutes later the persona's `radio_table_stats` are still `channel: null, state: INIT` on all three radios while Mist reports them live (2.4 ch 1, 5 ch 36, 6 ch 5). On `UAPA697` these followed Mist. So under `U6ENT` the AP's real radio state does not reach the controller. Managed-mode writes did map bands (`radio band 6 width 80 MHz`, `band 24 width 20 MHz`). |
| E10 | B6: WPA3 on `U6ENT` with `radio_caps` 50479108 / 65 | **PASS** | The WPA3-only WLAN is now emitted and created: `APPLIED wlan-create ssid="hpen-test-psk3" bands=[5 6] ...`. |
| E11 | Start-up writes after the persona change | **OBSERVED** | First `system_cfg` on this build: `APPLIED radio band 6 width 80 MHz (was 40, verified=true)` (the `U6ENT` profile's 6 GHz default is 80, `UAPA697`'s was 40) and `APPLIED wlan-auth ssid="hpen-test-psk23" ... (was (auth redacted))`. Neither was changed in UniFi; both follow from the persona and `radio_caps` change, so probably legitimate, but they are writes at start-up. W11 itself still not cleanly exercised. |
| E12 | `make scan` | **PASS** | clean, 264 files. |

### Build `868473e` (D-091), 16:11Z-16:16Z

| # | Item | Status | Observed |
|---|---|---|---|
| F1 | E6: names and PoE the controller already held, applied at first `system_cfg` | **PASS** | Set in UniFi while the sidecar was stopped: port 9 name, port 10 PoE off. At start: `intent: reconciling 53 setting(s) the controller already had onto this lab-owned switch`. Independent read: `1/1/9` `description: "hpen-pre-start"`; `1/1/10` `poe_interface.config.admin_disable: true`. |
| F2 | Reconcile noise | **OBSERVED** | The same pass logs, for each of 24 ports, `intent: ignored: port 1/1/N: setting removed but this tool never changed it, nothing to restore` and `intent: APPLIED 1/1/N poe="on" verified by read-back (was "on")`: 30 `APPLIED` and 28 `ignored` lines for two real changes. An unchanged value is reported as applied. |
| F3 | E4: trunk already holding the VLAN | **PASS** | No `FAILED` lines; the port memberships log as `APPLIED ... verified by read-back`. |
| F4 | E5: does a restart get a `system_cfg`? | **ANSWER (partly)** | When the controller's config changed while the sidecar was down, the first reply after start was `setparam` with a new `cfgversion` (`3980...` against the persona's stored `f478...`), and the reconcile ran within 3 s. So a differing `cfgversion` does make the controller re-send. On a restart with nothing changed the persona reports the controller's current `cfgversion` and nothing is sent (seen on `b5ea1a8`). Reporting a deliberately stale `cfgversion` on the first inform after start is therefore worth trying; I can test it with my experiment hook if you want it proven first. |
| F5 | C5: Power Cycle, end to end on the AP's port | **PASS** | UniFi `power-cycle` on port 1 (a real powered device): `intent: APPLIED power-cycle port 1 (1/1/1): poe off verified by read-back` at 16:12:46, `... poe on verified by read-back` at 16:12:49. Switch `poe_interface`: before `delivering 12.3 W`; +5 s `admin_disable: true, status: disabled, 0 W`; +10 s `admin_disable: false, delivering`; then 6.4 W rising as the AP boots. The AP answered ping again about 2 minutes later. |
| F6 | E9: `U6ENT` radios | **PASS in what is sent; my earlier reading was wrong** | No render warnings. The inform's `radio_table` now carries `wifi-ng` ch 1 / 17 dBm, `wifi-na` ch 36 / 13, `wifi-6e` ch 5 / 16, matching Mist live (1, 36, 5). `radio_table_stats` carries the same with `cu_total`. **Correction:** the controller's `stat/device` `radio_table_stats` shows `channel: null, state: INIT` for this persona, and it showed exactly that for `UAPA697` at 12:03Z too, so that field was never evidence of a regression; I should have compared the inform, as now. |
| F7 | VAPs | **OBSERVED** | The AP persona's inform has `vap_table: []` although three WLANs are live on the AP in Mist and two bands are up. That may be why the controller leaves the radio stats at `INIT`. Not investigated further. |
| F8 | E11: persona-keyed AP state | **PASS** | No width or `wlan-auth` line at this start. |

### Build `56d5edc` (D-092, D-093), 16:28Z-16:34Z

| # | Item | Status | Observed |
|---|---|---|---|
| G1 | F4: restart with nothing changed in UniFi | **PASS** | First reply to each persona after start is `setparam` (`mgmt_cfg ... cfgversion=<the controller's current one>`); `restored adoption from the state store`, `adoption handshake complete -> CONNECTED` in the same second; no `PENDING`/`ADOPTING`, no flap. The reconcile ran within 2 s of start. |
| G2 | F2: noise | **PASS for names/PoE, not for VLAN membership** | `intent: 1/1/N poe="on" already set, nothing written` (24 lines) and `1/1/9 description="hpen-pre-start" already set, nothing written`; no "removed but never changed" lines. But the VLAN pass still logs `APPLIED port-access port 6 vlan 3902 verified by read-back` and five more for memberships that were already true, i.e. six PATCHes to the switch on every restart. The AP pass likewise logs `APPLIED wlan-create ssid="hpen-test-open3" ...` for a WLAN already in that state. |
| G3 | D-093: VAPs with no clients | **PASS** | Controller `vap_table`: 7 rows (`ng` x2, `na` x3, `6e` x2: each enabled WLAN on each of its bands), all `up: true, state: RUN`; `radio_table_stats`: `ng` ch 1 `RUN` 17 dBm, `na` ch 36 `RUN` 13, `6e` ch 5 `RUN` 16, matching Mist. Owner to confirm the notice is gone and the 6 GHz row is there. |
| G4 | Pairing table | **PASS** | `persona chosen from the hardware: EAV-XG-24-PoE (from the pairing table: CX 6300M JL660A -> EAV-XG-24-PoE (access: Meets access profile with differences; uplinks: No native peak-rate match); 24 copper + 4 cage ...`. |
| G5 | Part numbers, verbatim, **24SR5** | **ANSWER** | `part_number: "JL660A"`, `base_part_number: "JL660A"`, `product_name: "6300M 24SR5 CL6 PoE 4SFP56 Swch"`, `product_description: "6300M 24-port HPE Smart Rate 1/2.5/5GbE Class 6 PoE and 4-port SFP56 Switch"`. The `JL659A` report for the production 24SR10 was not mine (it is agent 1's, on #3); **the maintainer confirms `JL659A` is a 48-port model**, so that reading needs to be redone on the home switch. |
| G6 | Mist BSSIDs with no clients | **ANSWER** | `GET /sites/{site}/stats/devices?type=ap`: each `radio_stat.band_24 / band_5 / band_6` has a `mac` key (the radio's base MAC), populated once the radio is up (it was null while the radios were disabled). Other keys there: `bandwidth, channel, noise_floor, num_clients, num_wlans, power, rx_bytes, rx_pkts, tx_bytes, tx_pkts, usage, util_*`. There is no per-WLAN BSSID in that object or in the site WLAN objects (only `id`); per-WLAN BSSIDs are normally the radio MAC plus an index, which I have not verified on this AP. |
| G7 | "5 GHz, 40 MHz" and "Ch. Auto" in the panel | **EXPLAINED** | What the inform sends for 5 GHz now: `radio_table` `{"name":"wifi-na","radio":"na","channel":36,"ht":"80","is_11ac":true,"nss":2,"radio_caps":50479108,"radio_caps2":65,"tx_power":13,...}`; `radio_table_stats` `{"channel":36,"tx_power":13,"cu_total":12,"noise":-90,"num_sta":0}`. The controller's own `radio_table` for that radio reads `"channel":"auto","ht":"40"`: that is its **configuration**, and the panel header prints the configured values. The real radio is at 80 MHz because the width in Mist was written earlier and UniFi's configured width was later left at 40; nothing has re-sent it. So this is controller config against device state, not a rendering fault. |
| G8 | `WiFi 4` / `WiFi 5` labels | **NOT EXPLAINED** | Nothing in the two rows above obviously carries a generation. I will find it by experiment (candidates: `is_11ax`, `is_11be`, `has_ht160`-style flags in `radio_table`). |

### Builds `5dc8f45`, `867dbca`, `e368cb3`, `c1bd0ad` (D-094 to D-098), 16:44Z-17:40Z

Full tables with the log lines are in the the lab-pair record comments of 2026-12-07 between 16:53Z and 17:40Z; this is the index.

| Build | Item | Status | Short result |
|---|---|---|---|
| `5dc8f45` | Restart resync, VAPs per WLAN, power cycle, forced speed | PASS | Reconcile 2 s after start; link down 55 s on power cycle; 1000/full forced and restored. |
| `5dc8f45` | Restart noise | PARTLY | 6 no-op VLAN writes and a `FAILED` for the protected uplink at every start. |
| `5dc8f45` | Link after restore | finding | Came back at 2.5G instead of 5G in 2 of 4 restores; negotiation, not config. Pin-then-unpin is not a reliable cure. |
| `867dbca` | No invented BSSIDs | as designed | With no client, `vap_table` empty and all radios `INIT` again. |
| `867dbca` | Restart with a change made while down | PASS | Port name applied 2 s after start. |
| `867dbca` | SIGKILL mid VLAN change, link force, WLAN create | PASS | Each completed or left as asked after restart; no duplicates. |
| `867dbca` | SIGKILL leaves REST sessions | FAIL | Third kill: `aoscx: login: HTTP 401`, service exits. |
| `867dbca` | Runbook on a clean box | FAIL | No source for the binary; setup wording contradicts the runbook; inputs not listed. |
| `e368cb3` | Refusal counted as failure | PASS | Now `ignored`. |
| `e368cb3` | Trunk ports after restart | FAIL | Left `vlan_mode: access` with a trunk list (native rewritten, trunk-add skipped). |
| `e368cb3` | Changes made on the switch / in Mist behind the sidecar | FAIL while running | Not noticed until restart; a WLAN deleted in Mist is not restored even then. A setting the tool did not own was left alone (PASS). |
| `e368cb3` | Home production mode on the lab pair: scope | mixed | Port 1, cage, uplink refused with one line each. VLAN outside range: no line, partial write. First change after start swallowed as baseline. Baseline issued a delete for an out-of-range VLAN (guard refused). |
| `c1bd0ad` | 401 message and retry | PARTLY | Clear message, retries, recovers once sessions are closed; repeated kills still leave devices offline; one process holds more than one session. |
| `c1bd0ad` | Trunk port whose native VLAN changes | FAIL | Still ends as an access port. |
| `c1bd0ad` | `bundle` | PASS for leaks | No identifier found; several useful things missing; doctor contradicts itself outside systemd. |
| `c1bd0ad` | 60-minute soak | running | Started 17:33:46Z. |
| all | Per-WLAN BSSID rule on the lab AP | NOT OBSERVED | No wireless client on the lab AP; Mist exposes only the radio base MACs (6 GHz base, 5 GHz +0x10, 2.4 GHz +0x20). |

### Builds `4a10005`, `0d723aa`, rc2 (`96a78a3`), 2026-12-07 18:33Z to 2026-12-08 08:27Z

Full tables with the log lines are in the the lab-pair record comments of those times; this is the index. The lab was unreachable from the test machine from 19:13Z to 07:38Z.

| Build | Item | Status | Short result |
|---|---|---|---|
| `4a10005` | Production mode on the lab pair: non-test SSID, same-name SSID, test SSID | PASS | Refused with one line each; the pre-existing network untouched; test SSID created and removed. |
| `4a10005` | Topology edge AP to switch; `poe_current` unit | PASS | One WIRED edge on port 1; 235 mA matches the switch's 0.235 A. |
| `4a10005` | Drift line | PASS | One DRIFT line 4 min after a change made on the switch; repaired at next start. |
| `0d723aa` | Ten force-1000-then-auto cycles on the AP port | informational | Landed at 5G ten times. |
| `0d723aa` | Soak, 12 h 46 min | PASS | No growth, no failures, no disconnects. |
| rc2 | Takeover: wait while the template serves the name; name not listed refused | PASS | One waiting line; nothing created. First start with no saved state takes a baseline and does nothing until the network is toggled. |
| rc2 | Takeover: site copy after detach | PASS | 19 s; VLAN, bands, hidden, security and passphrase match UniFi; one AP. |
| rc2 | Takeover: edit passphrase, bands, VLAN, hidden | PASS | Applied and read back; AP stayed connected, no restart. Client outage not observed (no client). |
| rc2 | Takeover: pause, delete | works | Both delete the site network in Mist; unpause creates a new object. |
| rc2 | Takeover: SIGKILL while waiting and at the create | PASS | No duplicate, no orphan, ownership kept. |
| rc2 | Takeover: network missing in UniFi at start | FAIL | The live Mist network is deleted one second after start. |
| rc2 | Rollback order | PASS | Right order leaves one network; wrong order broadcasts the name twice and nothing is logged. |
| rc2 | Failed Mist write (read-only token) | PARTLY | Logged and audited; never retried; revert text says to restore something that was never changed. |
| rc2 | Fresh install from the runbook | FAIL | Setup cannot log in to a switch whose newest REST version is v10.17 (`HTTP 404`); four setup questions not in the runbook. |
| rc2 | Controller API key: missing file / wrong pin / wrong key | FAIL / PASS / PASS | A missing key file ends the whole service. |
| rc2 | Repeated out-of-range VLAN lines | not reproduced | Logged only on change since the fix. |
| rc2 | AP persona fields for a non-E7 model | finding | No `is_11ax` on a Wi-Fi 6E persona; `nss` and `wifi_caps` are constants. |
| rc2 | Connectivity events, VAPs, client outage | BLOCKED | No wireless client on the lab AP. |

### Builds `cd940b3`, `973d700`, 2026-12-08 08:36Z to 08:55Z

| Build | Item | Status | Short result |
|---|---|---|---|
| `cd940b3` | Takeover at a fresh first start | PASS | Waits without a pause/unpause; site copy 34 s after the detach. |
| `cd940b3` | Wi-Fi 6 flags on a U6-Enterprise persona | PASS in the data | `is_11ax` on all three radios; card text not seen. |
| `cd940b3` | Missing controller API key file | PASS | Service carries on; `doctor` reports it. |
| `973d700` | Takeover network missing in UniFi at start | PASS | Not removed; removed only when deleted while running. |
| `cd940b3` | Container install (rootless Podman engine, Compose v2.40.3 and v5.8.1) | mixed | Builds and runs read-only with no capabilities; port learning right; without BuildKit the image cannot start; setup echoes the password; `healthy` not reached (never adopted); nothing verified on a Docker daemon. |
| `d3739da` | Read-only Mist token: `doctor` note, failure text, recovery | PASS | Role reported as read; no misleading revert text; network created once the token can write. |
| `d3739da` | Bounded retry of a failed create | NOT EXERCISED | A refused token is not retried by design; no other failure could be produced. |
| `d3739da` | Same SSID served twice | PASS | One DRIFT line within the 5-minute tick; cleared line after the template was detached. |
| `7d15ac3` | Container re-test (rootless Podman engine) | mostly PASS | Service tightens its own state dir; typed password hidden on a TTY; the doc's rootless Podman ownership line is wrong. |

### Refactor steps (docs/23) and sweeps, 2026-12-08 09:47Z to 11:07Z

Full tables are in the the lab-pair record comments of those times; this is the index. `regress.py` is a 12-check pass on the lab pair (restart, port name, PoE, trunk, trunk removed, forced speed, uplink refused, port restored, WLAN create/hide/delete, power cycle, SIGKILL then start, controller view).

| Build | Item | Status | Short result |
|---|---|---|---|
| `d3300ac` | Regression baseline | PASS | 12 of 12. |
| `d3300ac` | Connector conformance suite against the real switch, REST v10.17 | PASS | All 6 subtests; 28 ports, SKU read, PoE known. |
| `943627f` | Regression pass (AP poll through the reader) | PASS | 12 of 12, same values. |
| `943627f` | Controller version endpoint on 11.1.61 | confirmed | `stat/sysinfo` returns the version (read through the local API, not the product's key path). |
| `b8a85b7` | Regression pass (port writer, AP caps as data) | PASS | 12 of 12. |
| `b8a85b7` | `setup` on a switch whose newest REST is v10.17 | PASS | Detects v10.17, writes a working config; `doctor` clean. |
| `755d38d` | Regression pass (write contract slices 1 to 3) | PASS | 12 of 12; switch snapshot before/after: 0 differences. |
| `755d38d` | VLAN create, port membership, delete from UniFi | PARTLY | Create and membership work; deleting a network that trunk ports carried fails and leaves the VLAN on the switch. Same on the previous build. |
| `943627f` | Switch pairing-table sweep, 26 synthetic personas | PASS with findings | All 21 codes adopt with every port shown; three rows fall back because the paired model is too small; two codes unreachable with the table's own counts; spill puts ports out of order. |
| `b8a85b7` | AP pairing-table sweep | BLOCKED in the product | A synthetic AP never consults the table; only E7 and U6-Enterprise ran. Continued with a local experiment build. |
| `7e2cd17`, `a0997a5` | Regression passes (all write paths behind interfaces; registry source selection) | PASS | 12 of 12 each; switch snapshot unchanged. |
| `bc26e20` | LED, radio, WLAN auth edit, VLAN create/tag/revert/delete by operator command | PASS | Each applied, verified and restored; LED refused on an AP with no LED setting, by design. |
| `a0997a5` | Network deleted in UniFi is removed from trunk ports and the switch | PASS | VLAN gone; end state equals start. Each trunk port is restored and rebuilt to do it. |
| REST v10.17 | Removing one tagged VLAN from a port | finding | `DELETE` on the element is 404, `PATCH` merges, `PUT` of the writable object replaces. |
| `b8a85b7`, `a0997a5` | Clean install on a real host from the docs (systemd; Docker Engine 29 + Compose 2.40) | PASS to the end | Both install and run; not healthy until the devices are adopted. |
| `89483cc` | Switch sweep re-run (5 rows) | PASS | "Do not auto-map copper" honoured; spilled ports ascending; 2 of 185 rows still not ascending offline. |
| `bc26e20` | AP pairing-table sweep, 9 synthetic personas | PASS with findings | All code cells adopt; derived layouts lack generation flags, send 2 streams, one Ethernet port, and an extra 6 GHz radio on two 2.4/5 rows. |
| `89483cc` + local experiment | Channel width above 80 MHz | finding | The controller clamps to 80 unless the radio row has `has_ht160: true`; with it 6 GHz 160 reaches the AP. No key found for 320. |
| `89483cc` + local experiment | Synthetic E7 persona, widths above 80 MHz | finding | `has_ht160` gives 160 on 5 and 6 GHz; `has_eht320` is the key kept for 320 and the controller then pushes `11naht320` on 6 GHz. `has_ht240`, `has_ht320` are not kept. |
| `dd6175f` | Regression pass | PASS | 12 of 12. |
| `dd6175f` | U6ENT persona offers 160 on 6 GHz | PASS | 6 GHz row has `has_ht160`; 160 reaches the AP45, 320 stays 160, 5 GHz 160 stays 80; restored. Other row keys unchanged. |
| `dd6175f` | Network delete with a tagged test VLAN: other VLANs never absent | **FAIL** | Single-PUT path not taken; ports are still restored and rebuilt. Polled at 64 ms: other tagged VLANs absent for 0.14 s to 0.53 s. End state equals start. |
| 11.1.61 | Every AP entry of the controller's device database | data | `testdata/unifi/uidb-uap.json` (75 entries) with `uidb-uap-extract.py`. |
| `5be0b85` | Regression pass | PASS | 12 of 12. |
| `5be0b85` | AP quick wins from UniFi on the AP45: client isolation, U-APSD, fast roaming, status LED, locate, block and unblock | PASS with findings | Each reached Mist and read back; block rule and tag created for this AP only and removed when empty; an existing site rule untouched. LED "default" writes nothing. Reconnect not exercisable without a client. |
| `0b8ca7f` | Network delete with a tagged test VLAN: other VLANs never absent | PASS | `port-trunk-remove` on each of 7 ports, no restore; polled at 62 ms, the other tagged VLANs and the native VLAN present in all 775 reads. End state equals start. |
| `0b8ca7f` | Regression pass; reworded WLAN and locate log lines | PASS | 12 of 12; lines name the changed field. |
| `4aa5f76` | Regression pass | PASS | 12 of 12; two further no-change restarts write nothing. |
| `4aa5f76` + local build (one config check off) | The 11 AP codes built from the database alone, synthetic personas | 8 adopt, 3 not listed | `p2N`, `U7Ev2`, `U7O` get HTTP 404 and never appear (run twice). The unmodified build cannot select these codes: config accepts only E7 or U6-Enterprise by name and no table row maps to them. |
| `4aa5f76` | AP pairing sweep, same 9 rows | PASS | All connect; generation flags and port counts now from the database (U6ENTIW and UAIW6 5 ports, U7HD 5 GHz 4 streams). The 6 GHz radio on a 2.4/5-only row remains. |
| `f5e8ee9` | Regression pass | PASS | 12 of 12. |
| `f5e8ee9` + AP table change (owner, 13:50Z) | 13 AP rows re-paired so the UniFi model is never a newer Wi-Fi generation and has no 6 GHz radio the AP lacks; new pairings adopted as synthetic personas | PASS | AP21 UAP-AC-Pro, AP24/AP34/AP45/AP45E/AP64 U6-Enterprise, AP32/AP32E/AP33 U6-Pro, AP43/AP43E U6-LR, AP63/AP63E U6-Mesh-Pro. Six sample rows connect, no 6 GHz radio or newer generation shown. |
| `d561445` + local build (one config check off) | Wall candidates `U7PIW`, `UAPA6BA`, `UAPA6A5` for AP17 and AP-723H, plus `UAPA6B3`, `UAPA69E`; synthetic personas | all 8 adopt | Wi-Fi 7 flag kept on every radio; streams and ports as expected. Widths clamped to 80: these personas send no width keys. UI card not observed. |
