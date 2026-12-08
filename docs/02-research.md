# Research: existing implementations and verified platform capabilities

**Snapshot: 13 November 2026.** Distinguish **published upstream claim**, **official spec**, **hypothesis** and **tested in this project**. There is no project-local integration test yet.

## Upstream implementation comparison

| Project | Relevant behaviour | Confidence | How to use |
|---|---|---|---|
| [jamesbraid/unifi-emu](https://github.com/jamesbraid/unifi-emu) | Emulates real /inform and device adoption to connected for simulated switches/APs/gateways, Go | **Upstream demonstrated/claimed**, not reproduced locally | First protocol foundation and test harness |
| [Coll147/OpenUniFi](https://github.com/Coll147/OpenUniFi) | OpenWrt C daemon: UniFi protocol, UCI radio/SSID translation, station stats | Published implementation; end-to-end compatibility **unverified** | Future AP-local shim/reference |
| [trueserve/openUF](https://github.com/trueserve/openUF) | Early OpenWrt UniFi-protocol experiment | Limited/incomplete | Historical |
| [jeffreykog/unifi-inform-protocol](https://github.com/jeffreykog/unifi-inform-protocol) | Binary framing, encryption, discovery and adoption notes | Technical reverse engineering | Spec cross-check, not full firmware |
| [lucavb/open-unifi](https://github.com/lucavb/open-unifi) | *Replacement controller* for real UniFi devices | Different direction | Protocol corroboration |
| [amd989/unifi-gateway](https://github.com/amd989/unifi-gateway) | Adjacent non-UniFi gateway integration concept | Scope/version unverified | Research lead only |

### The key distinction

**Adoption and connected state are not the same as a functional manageable device.** The emulator must provide sufficient correct inform tables for the controller UI; the sidecar must map physical link/PoE/client data. Controller-issued commands need safe parsing and rejection/virtual-only behaviour.

The upstream Go simulator documents that database seeding alone leaves fake devices permanently disconnected; periodic **live informs** are necessary.

## Official UniFi specs

- [E7](https://techspecs.ui.com/unifi/wifi/e7): 802.11be/Wi-Fi 7, 6 GHz 4×4, 5 GHz 4×4, 2.4 GHz 2×2, 10GbE + 1GbE Ethernet, PoE++, UniFi Network **9.2.87+**.
- [EAV-XG-24-PoE](https://techspecs.ui.com/unifi/switching/eav-xg-24-poe): 24 × 10GbE RJ45 **PoE+++**, 4 × 100G QSFP28, management/console ports, Pro AV/PTP features; exact UniFi Network minimum and emulator support **to be verified**.
- [EnterpriseXG 24](https://techspecs.ui.com/unifi/switching/usw-enterprisexg-24): 24 × 10GbE RJ45, 2 × 25G SFP28, **no PoE**.
- [Enterprise Campus 24S PoE](https://techspecs.ui.com/unifi/switching/ecs-24s-poe): 16 × 10GbE and 8 × 2.5GbE, PoE+++, 4 × 25G and 2 × 100G uplinks. **Not an exact CX 24SR10 representation.**

## Official CX and Mist facts

- HPE [CX 6300M port type table](https://arubanetworking.hpe.com/techdocs/hpe-central/content/get-started-with-hpe-aruba-networking-central/aos-cx-6300m-switch-port-types.html) lists R8S89A as 24 ports 1/2.5/5/10G **Class 6 PoE** with 2×50G and 2×25G uplinks.
- [HPE CX 6300 QuickSpecs](https://www.hpe.com/int/en/collaterals/collateral.a00073540enw.html) provides SKU/hardware and maximum PoE figures. Actual PSU budget must be discovered from the device.
- HPE [AOS-CX REST GET interface](https://developer.arubanetworks.com/aoscx/reference/get_system-interfaces-interface-name) and [GET PoE](https://developer.arubanetworks.com/aoscx/reference/get_system-interfaces-interface-name-poe-interface) are documented. Firmware may expose a different REST version.
- [Juniper AP47 overview](https://www.juniper.net/documentation/us/en/hardware/ap47/topics/concept/ap47-overview.html): three Wi-Fi 7 data radios (up to 4×4 each), dedicated scanning radio, multi-mode tri-band operation, two Ethernet inputs and PoE redundancy; both links must be in same VLAN if simultaneously connected.
- [Mist API Site Device Stats](https://www.juniper.net/documentation/us/en/software/mist/api/http/api/sites/stats/devices/list-site-devices-stats/) documents site stats, API-token auth, pagination and rate-limit responses.
- [Mist September 2026 update](https://networkingdocs.hpe.com/documentation/us/en/software/mist/product-updates/2026/september-9th-2026-updates.html) adds CX6300M/F management on Mist with **AOS-CX 10.18.1002+**; it also deprecates Basic API authentication.

## What remains to prove

1. Does the target UniFi Network controller recognize **EAV-XG-24-PoE and E7** model identifiers in *device-generated* informs?
2. Can upstream unifi-emu actually emit the needed switch port, PoE and radio fields, or only simulate a default static model?
3. Does UniFi render a useful switch front panel with **24 10G ports** and real PoE values?
4. Can UniFi accept accurate Mist client attribution without leaking arbitrary site-wide clients?
5. Can topology be presented honestly without MAC or LLDP spoofing on the live LAN?
6. Can the emulator sustain firmware/provisioning commands **without forwarding mutations** to CX/Mist?
7. What is the minimum UniFi Network version for EAV and what is running on the UDM SE?

No code should claim these are settled.
