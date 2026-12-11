# Source index and evidence hierarchy

Research captured **13 November 2026**. Always check version drift and source updates before implementation. Links are to upstream repositories or manufacturer documentation; they are *not* project-local tests.

## UniFi protocol and emulators

1. [jamesbraid/unifi-emu](https://github.com/jamesbraid/unifi-emu): device-side UniFi emulator; MIT-licensed; upstream-reported adopted/connected simulations.
2. [jeffreykog/unifi-inform-protocol](https://github.com/jeffreykog/unifi-inform-protocol): TNBU framing, flags, adoption and crypto notes.
3. [Coll147/OpenUniFi](https://github.com/Coll147/OpenUniFi): OpenWrt protocol/UCI attempt.
4. [trueserve/openUF](https://github.com/trueserve/openUF): earlier experimental work.
5. [lucavb/open-unifi](https://github.com/lucavb/open-unifi): open *controller* project, not a device simulator.
6. [amd989/unifi-gateway](https://github.com/amd989/unifi-gateway): related gateway compatibility idea; functionality to verify.
7. [UniFi device adoption](https://help.ui.com/hc/en-us/articles/360012622613-UniFi-Device-Adoption): official supported adoption and ports.

## UniFi personas: manufacturer technical specs

8. [UniFi E7](https://techspecs.ui.com/unifi/wifi/e7): dual Ethernet, tri-band Wi-Fi 7, 2×2 2.4 GHz and 4×4 5/6 GHz; Network 9.2.87+.
9. [Enterprise Audio/Video XG 24 PoE](https://techspecs.ui.com/unifi/switching/eav-xg-24-poe): 24 × 10G PoE+++ and four 100G uplinks.
10. [EnterpriseXG 24](https://techspecs.ui.com/unifi/switching/usw-enterprisexg-24): 24 × 10G, two 25G, no PoE.
11. [Enterprise Campus 24S PoE](https://techspecs.ui.com/unifi/switching/ecs-24s-poe): 16 × 10G + 8 × 2.5G, PoE+++; mismatched access port speeds.

## HPE Aruba CX / Mist / AP47

12. [HPE CX 6300M port-type and SKU table](https://arubanetworking.hpe.com/techdocs/hpe-central/content/get-started-with-hpe-aruba-networking-central/aos-cx-6300m-switch-port-types.html): R8S89A match candidate.
13. [HPE CX 6300 QuickSpecs](https://www.hpe.com/int/en/collaterals/collateral.a00073540enw.html): port speeds, PoE, uplinks and software context.
14. [AOS-CX REST interface GET](https://developer.arubanetworks.com/aoscx/reference/get_system-interfaces-interface-name).
15. [AOS-CX REST PoE GET](https://developer.arubanetworks.com/aoscx/reference/get_system-interfaces-interface-name-poe-interface).
16. [AOS-CX REST LLDP GET](https://developer.arubanetworks.com/aoscx/reference/get_system-interfaces-interface-name-lldp-neighbors).
17. [Mist Site Device Stats API](https://www.juniper.net/documentation/us/en/software/mist/api/http/api/sites/stats/devices/list-site-devices-stats/).
18. [Mist REST API overview](https://www.juniper.net/documentation/us/en/software/mist/automation-integration/topics/concept/restful-api-overview.html).
19. [Juniper AP47 overview](https://www.juniper.net/documentation/us/en/hardware/ap47/topics/concept/ap47-overview.html).
20. [Mist September 2026 update](https://networkingdocs.hpe.com/documentation/us/en/software/mist/product-updates/2026/september-9th-2026-updates.html): CX6300 support, AOS-CX 10.18.1002 minimum, Basic-auth deprecation.

## Added 2026-11-13 (vendor API adapters)

21. [Mist OpenAPI specification](https://github.com/mistsys/mist_openapi): machine-readable, version 2610.1.0; the authority for Mist field names, auth, rate limit and hosts.
22. [Mist REST overview (HPE networkingdocs)](https://networkingdocs.hpe.com/documentation/us/en/software/mist/automation-integration/topics/concept/restful-api-overview.html): 5000 calls/hour; Basic auth and login credentials deprecated September 2026. **Note:** Mist docs moved from juniper.net to networkingdocs.hpe.com; the Juniper links above now 301 to it.
23. [AOS-CX REST introduction](https://developer.arubanetworks.com/aoscx/docs/introduction): login/logout, cookie + CSRF, session limits, access modes, administrators-group requirement.
24. [AOS-CX API methods](https://developer.arubanetworks.com/aoscx/docs/api-methods-features): `selector`, `depth`, URL escaping, wildcard example.
25. [AOS-CX docs index (llms.txt)](https://developer.arubanetworks.com/aoscx/llms.txt): endpoint catalogue.
26. UniFi Network Application 10.6.109 package (`https://dl.ui.com/unifi/10.6.109/unifi-native_sysvinit.deb`): contains `uidb.json`, the controller's device DB (model codes).
27. Ubiquiti firmware API (`https://fw-update.ubnt.com/api/firmware`): platform codes and checksums used to corroborate model codes.

## Added 2026-12-09 (ArubaOS-Switch, Aruba 2530)

28. [Aruba REST API Guide for ArubaOS-Switch 16.09](https://arubanetworking.hpe.com/techdocs/AOS-Switch/16.09/Aruba%20REST%20API%20Guide%20for%20ArubaOS-Switch%2016.09.pdf): applicable products (the whole 2530 series), `/rest/<version>`, login-sessions, session limit and idle timeout, operator restrictions. HPE's site refuses automated fetches; read from the Internet Archive copy of 2025-05-17 (sha256 `bd7daf1e...6befd96ef63e8`). The JSON schema it links to was not obtainable.
29. [aruba/arubaos-switch-api-python](https://github.com/aruba/arubaos-switch-api-python) at `9cf75cf` (Apache-2.0): Aruba's sample scripts for API v4; resource paths, status codes and the field names they read. Read, not copied.
30. [aruba/aos-switch-ansible-collection](https://github.com/aruba/aos-switch-ansible-collection) at `9903d54`: `system/status` and `firmware_version`.
31. [napalm-automation-community/napalm-arubaos-switch](https://github.com/napalm-automation-community/napalm-arubaos-switch) at `149ade6` (MIT): test data recorded from a 2930M on WC.16.10 through API v6. **Third party, different model**: used for response shapes only; no file copied.
32. [Aruba 2530 Switch Series data sheet](https://www.arubanetworks.com/assets/ds/DS_2530SwitchSeries.pdf): ports and PoE power per SKU. Read from the Internet Archive copy of 2022-10-25. The QuickSpecs (`hpe.com/psnow/doc/c04111414`) could not be fetched.

## Added 2026-12-09 (Aruba access points on ArubaOS 8)

The HPE documentation site refused automated fetches on that day; where a copy was read elsewhere, that is said. None of these is a project-local test.

33. *Aruba Instant 8.7.0.x REST API Guide* (`https://www.arubanetworks.com/techdocs/Aruba-Instant-8.x-Books/87/Aruba-Instant-8.7.0.0-REST-API-Guide.pdf`, read from the Internet Archive's copy): REST API from Instant 8.5.0.0, off until `allow-rest-api`; port 4343, conductor AP only in a cluster; `/rest/login`, `/rest/logout`, 15 minute inactivity timeout; the monitoring API `/rest/show-cmd`, its reply envelope, status codes and the list of supported show commands.
34. *Aruba Instant 8.x CLI Reference Guide* (Aruba Networks, PDF dated 2023-11-10, shipped with Instant 8.10; HPE's copy is `https://arubanetworking.hpe.com/techdocs/Aruba-Instant-8.x-Books/Aruba-Instant-8.x-CLI-Guide.pdf`, read from a mirror of the same file): the printed output of `show aps`, `show clients`, `show clients debug`, `show network`, `show stats ap`, `show stats client` and `show version`.
35. [AOS 8 API: getting started](https://developer.arubanetworks.com/aos8/docs/getting-started-aos8-restapi), [authentication](https://developer.arubanetworks.com/aos8/docs/login), [showcommand](https://developer.arubanetworks.com/aos8/docs/showcommand-api): port 4343, `/v1/api/login` and the `UIDARUBA` token, `/v1/api/logout`, 900 second default timeout, 64 session limit, `/v1/configuration/showcommand` and its JSON reply.
36. ArubaOS 8 CLI reference, [show ap active](https://www.arubanetworks.com/techdocs/CLI-Bank/Content/aos8/sh-ap-active.htm) and [show ap bss-table](https://www.arubanetworks.com/techdocs/CLI-Bank/Content/aos8/sh-ap-bss-table.htm) (Internet Archive copies): columns, the channel suffix legend (`+`/`-` 40 MHz, `E` 80 MHz, `S` 160 MHz), and the band column added in ArubaOS 8.9.
37. ArubaOS 8 CLI reference, [show ap association](https://www.arubanetworks.com/techdocs/CLI-Bank/Content/aos8/sh-ap-assoc.htm) (Internet Archive copy): columns, the `A` (associated) flag and the PHY legend (HT, VHT, HE).
38. *Aruba 310 Series Wireless Access Points Data Sheet* (HPE document a00059873enw, DS_AP310Series_SK_060120) and *Aruba 300 Series Access Points Data Sheet* (DS_AP300Series_092716), both read from reseller copies of the manufacturer's PDF: AP-315 is 802.11ac Wave 2, 2.4 GHz 2x2 and 5 GHz 4x4; AP-305 is 2.4 GHz 2x2 and 5 GHz 3x3; each has one 10/100/1000 Ethernet port and takes 802.3af/at power; part numbers.

## Added 2026-12-09 (HP 1910-24 connector, docs/31)

39. HPE OfficeConnect 1910 Switch Series QuickSpecs (JG536A to JG540A), read in full from a distributor's copy (`https://cdn.cs.1worldsync.com/d0/bb/d0bb2b75-a4a7-4bf4-b09d-496dfbd5c808.pdf`): ports, PoE power, management interfaces (web, limited CLI, SNMP v1/v2c/v3) and the MIB list.
40. HPE 1910 Switch Series QuickSpecs, HPE document c03824531: **excerpt only** (hpe.com did not answer on the day). 24 x 10/100/1000 RJ-45 plus 4 independent SFP ports on the 24-port Gigabit model. Superseded as the basis for those models by 43.
41. HP V1910 user guide, SNMP chapter, excerpt (`https://manualsdump.com/en/manuals/hp-v1910/293017/134`): read-only and read-write communities, MIB views, ACLs.
42. The MIB definitions the connector reads: RFC 2863, RFC 2665, RFC 2668, RFC 2737, RFC 1493, RFC 2674, RFC 3621, IEEE 802.1AB-2005 (LLDP-MIB); protocol: RFC 3416, RFC 1901. Standards say what an object means, not that a 1910 implements it.
43. `1900:1910.xlsx`, 2026-12-09: supplied by the maintainer; origin: HPE product comparison data; not fetched from a URL. Not committed. One column per model of the HP 1900/1905/1910 family: part number, LAN, dual-personality and SFP ports, PoE power, management. Basis for JE006A, JE007A and JE008A; agrees with 39 for JG538A and JG539A. Specification data, not device output.
44. HP 1910 user manual, table of contents (mirror: `https://www.easymanua.ls/hp/1910/manual`), search excerpt of the contents page only: the twelve documented "limited CLI" commands.
45. **Community sources, not manufacturer documentation:** `https://networkguy.de/enabling-advanced-cli-on-hp-v1910-switches/` and `https://support.auvik.com/hc/en-us/articles/212823646`, on the hidden mode command that opens the full command line of the 1910/1920. Cited in docs/31 only as such; the command and its password are handled as credentials and are not written in this repository.
46. H3C S5120-SI Switch Series command references, Release 1515, document version 6W100-20150906 (Fundamentals; Layer 2 - LAN Switching; Network Management and Monitoring), read as H3C's PDFs from h3c.com: command syntax for the 1910 write path. **H3C's documents for H3C's S5120-SI series on Comware 5: a different vendor's document for a related product. Assumed to apply to the 1910; never run on one.**
47. HP V1910 user guide, service management chapter, excerpts (`https://manualsdump.com/en/manuals/hp-v1910/293017/311`, `/312`): SSH is one of the services and is disabled by default.
48. HPE OfficeConnect 1820 Switch Series QuickSpecs (J9979A to J9984A), read in full from a reseller's copy of the HPE document: 1820-8G is 8 x 10/100/1000 RJ-45 with no SFP and no PoE; SNMP v1/v2c; management by web browser; no MIB list and no command line.

## Added 2026-12-09 (`aos-s` SNMP supplement, docs/29)

49. [RFC 3418](https://www.rfc-editor.org/rfc/rfc3418) (`sysUpTime`) and [RFC 3621](https://www.rfc-editor.org/rfc/rfc3621) (POWER-ETHERNET-MIB, `pethMainPsePower`: nominal PSE power in watts). Object identifiers from the RFCs' MIB modules; not fetched during this work.
50. HP's STATISTICS-MIB (`hpSwitchCpuStat`), NETSWITCH-MIB (`hpLocalMemTotalBytes`, `hpLocalMemFreeBytes`) and HP-ICF-OID (the `hpSwitch` branch), read from the copies in [librenms/librenms](https://github.com/librenms/librenms/tree/master/mibs/hp) at `6d027c5`: HP's own MIB files redistributed by a third party. HPE's MIB and trap matrix for the 2530 (techdocs, refuses automated fetches) was not read, so that a 2530 implements these objects is **unverified**.
51. The MIBs an HPE OfficeConnect 1820 supports, as an HPE employee quotes them from the switch's management and configuration guide (HPE document c04622710) in HPE's community forum, `https://community.networking.hpe.com/discussion/hpe-officeconnect-switch-1820-8g-j9979a-get-cpu-and-memory-utilization-from-snmp-1` (2018-09-12; the same list in `https://community.networking.hpe.com/discussion/mib-for-1820-series`): read-only access to BRIDGE-MIB, LLDP-MIB, EtherLike-MIB, IF-MIB, RFC1213-MIB, RMON-MIB (history) and, on PoE+ models only, the Power Ethernet MIB. The thread is about CPU and memory, which the list does not provide; posters read them from the web console instead. The guide itself was not read for this entry, only the quotation.
52. HPE Networking CW 2050 Switch Series QuickSpecs (HPE a50009250enw) and CW 2150 Switch Series QuickSpecs (HPE a50009251enw), **search excerpts only** (hpe.com did not answer on the day; a reseller's copy of the 2150 sheet for S6X52A agrees with the excerpt): the 2050 has 24 or 48 1 GbE access ports and four 1G/2.5G SFP uplinks, 802.3at PoE up to 410 W on the 48-port PoE model; the 2150 has four 1G/10G SFP+ uplinks on its 48-port models; management by web, CLI, SNMP and REST is named for the 2150. No MIB list was read. Per-model tables were not read: the port counts of S6X71A and S6X52A are taken from the series description and the product names.

## Added 2026-12-10 (hypervisor topology, docs/36)

None of these was called or run; they are documentation and registry data.

52. Proxmox VE API schema, as published with the documentation (`https://pve.proxmox.com/pve-docs/api-viewer/apidoc.js`): the GET endpoints for nodes, node networks, cluster resources and guest configurations, their reply fields and the permission each requires.
53. Proxmox VE Administration Guide, [User Management](https://pve.proxmox.com/pve-docs/chapter-pveum.html): privileges (`VM.Audit`, `Sys.Audit`), the built-in roles, API tokens with separated privileges (effective permissions are the intersection of the user's and the token's), the `pveum` examples. The token header form is also in the wiki's [Proxmox VE API](https://pve.proxmox.com/wiki/Proxmox_VE_API) page.
54. Proxmox VE manual pages [datacenter.cfg](https://pve.proxmox.com/pve-docs/datacenter.cfg.5.html) (`mac_prefix`, default `BC:24:11`), [qm.conf](https://pve.proxmox.com/pve-docs/qm.conf.5.html) and [pct.conf](https://pve.proxmox.com/pve-docs/pct.conf.5.html) (the `net[n]` line of a virtual machine and of a container), and the [Roadmap](https://pve.proxmox.com/wiki/Roadmap) entry for 8.1 (the registered prefix replaces random MACs as the default).
55. Wireshark's `manuf` file (`https://www.wireshark.org/download/automated/data/manuf`): registrants of the virtual-NIC MAC prefixes. **A third party's compilation of the IEEE registry**; the IEEE's own file (`standards-oui.ieee.org`) refused an automated fetch.
56. **Community, search excerpt only:** release notes of [gitkodak/unifi-map](https://github.com/gitkodak/unifi-map/releases), a third-party tool that marks switch ports shared by several clients as a probable unmanaged switch or virtualisation host. Cited in docs/36 only as agreeing with the controller not drawing such a node itself.
57. **Not found:** any Ubiquiti document on how the topology treats a port with several MACs or a third-party switch (web search, 2026-12-10). What the project knows about it is in docs/11 (`R-PVE-1`, one session's reading of the 11.1.61 controller's bytecode).
58. [Kane610/aiounifi](https://github.com/Kane610/aiounifi) at `874c1d8` (MIT): test fixtures recorded from real UniFi switches carry `"poe_class": "Class 2"`, `"Class 3"`, `"Class 4"` and `"Unknown"` in `port_table`. **Third party**: used for the form of that one value only; no file copied. Not seen from a real UniFi switch by this project.

## Added 2026-12-11 (HPE Aruba Networking Central, docs/37)

All read from HPE's developer site (`developer.arubanetworks.com`) on 2026-12-11 as the Markdown form of each page (the page address plus `.md`), which carries the page's OpenAPI definition. **Documentation only: no request was sent to any Central account.** HPE marks the new Central configuration API as alpha.

59. Classic Central guides: [OAuth APIs for Access Token](https://developer.arubanetworks.com/central/docs/api-oauth-access-token) (the API gateway hosts per cluster, the three-step login, `/oauth2/token`, the refresh request with its four query parameters, `expires_in` 7200, one new token per 30 minutes per client id), [Access Token Management](https://developer.arubanetworks.com/central/docs/access-token-management) (2 hour access tokens, 15 day refresh tokens, the refresh reply carries the next refresh token), [API Gateway](https://developer.arubanetworks.com/central/docs/api-gateway) and [Usage and Rate Limits](https://developer.arubanetworks.com/central/docs/usage-and-rate-limits) (5000 calls a day by default and the per-device formula, reset at midnight GMT, 7 calls a second, the `X-RateLimit-*` reply headers).
60. Classic Central API reference, monitoring (`https://developer.arubanetworks.com/central/reference/<operation>`): `apiexternal_controllerget_ap`, `..get_aps_v2`, `..get_bssids_v2`, `..get_wireless_clients`, `..get_wireless_client`, `..get_networks_v2`, `..get_wired_clients`, `..get_switch`, `..get_switch_ports`, `..get_cx_switch_ports`, `..get_cx_switch_poe_details_for_all_ports`, `..get_cx_switch_neighbors`, `..get_cx_switch_vlan`: paths, parameters, reply fields and HPE's example values. Several fields have no documented unit or sign (`tx_power`, `noise_floor`, `signal_db`, `speed`, the radio's integer `band`); docs/37 says how each is treated.
61. Classic Central API reference, configuration and actions: `apiap_settingsget_ap_settings_v2`, `apiap_settingsupdate_ap_settings_v2` (per-AP settings; the update body has `achannel`, `atxpower`, `gchannel`, `gtxpower`, the documented GET reply does not), `apifull_wlanget_wlan_list`, `apifull_wlancreate_wlan`, `apifull_wlandelete_wlan` (the path takes a group name, a swarm GUID or "serial number of 10x AP"), `apiap_clisget_ap_settings_clis`, `apiaction_commandsend_command_to_device` (reboot, `blink_led_on`, `blink_led_off`, `erase_configuration` and others). Read to say what is per device and what is group only; nothing of it is built.
62. New Central guides: [Getting Started with REST APIs](https://developer.arubanetworks.com/new-central/docs/getting-started-with-rest-apis) (the base URL per cluster, status codes, "10 APIs per second across Central account"), [Generating & Managing Access Token](https://developer.arubanetworks.com/new-central/docs/generating-and-managing-access-tokens) (personal API clients, the two token endpoints, `expires_in` 7199 and 899, no refresh, tokens are not interchangeable with Classic Central, the token has the user's role), [Making API Calls](https://developer.arubanetworks.com/new-central/docs/making-api-calls) (the list reply: `items`, `count`, `total`, `next`).
63. New Central API reference, monitoring (`https://developer.arubanetworks.com/new-central/reference/<operation>`): `getaccesspointdetailsv1`, `getaccesspointradiolistv1`, `getaccesspointwlanlistv1`, `getbssidsv1`, `getaccesspointportlistv1`, `listunifiedclients`, `getclientdetails`, `getdeviceinventoryv1`, `getswitchv1`, `listinterfacesv1`, `getswitchinterfacepoev1`, `listvlansv1`, `getneighbours`: paths (`/network-monitoring/v1/...`), filters, pagination, reply fields and example values.
64. New Central configuration guides: [Introduction to Configuration APIs](https://developer.arubanetworks.com/new-central/docs/introduction-to-configuration-apis) (alpha), [What are Local Profiles](https://developer.arubanetworks.com/new-central/docs/what-are-local-profiles) (the five local scopes, Device among them; `object_type`, `scope_id`, `persona`; a request without them makes a library profile), [Working with Local Profiles](https://developer.arubanetworks.com/new-central/docs/working-with-local-profiles) (an override replaces the inherited profile at that scope and below; deleting it reinstates the inherited one), [Working with Scope IDs](https://developer.arubanetworks.com/new-central/docs/how-to-get-scope-ids) (a device's scope id comes from the device inventory).
65. New Central configuration reference (`https://developer.arubanetworks.com/new-central-config/reference/<operation>`): `readradiosprofilebyid`, `createradiosprofilebyid`, `updateradiosprofilebyid`, `deleteradiosprofilebyid` (`/network-config/v1alpha1/radios/{name}`; `device[]` with `radio-type`, `channel-for-...` as `CHAN_<n>`, `power`), `readapsystemprofilebyid`, `createapsystemprofilebyid`, `updateapsystemprofilebyid` (`/network-config/v1alpha1/ap-system/{name}`; `led`), `readwlanssids`, `readwlanssidswlanssidbyid`, `createwlanssidswlanssidbyid`, `deletewlanssidswlanssidbyid` (`/network-config/v1alpha1/wlan-ssids/{ssid}`), and the query parameters `object-type`, `scope-id`, `device-function`, `view-type`, `effective`, `detailed`. **That these three profile kinds are accepted at device scope is not stated by HPE and is unverified.**
66. **Not fetched:** HPE's data sheets for the 630 and 610 series access points (HPE's site refuses automated reads). The radio and port figures in docs/37 and in the pairing rows for the AP-635 and AP-615 are the commonly published ones, from memory of those data sheets, and are to be checked against the AP itself (the Central AP details name its radios and ports).

## What the evidence supports

**Manufacturer docs:** physical port and radio layouts; existence of vendor GET APIs and minimum controller requirements where specified.  
**Upstream repo claims:** simulated adoptability and proposed OpenWrt translation; not equivalent to tests on the maintainer's environment.  
**Architecture hypothesis:** sidecar + vendor telemetry + UniFi inform could yield accurate UniFi UI and client view; no project-local end-to-end evidence yet.

**Research discipline:** when moving to implementation, pin exact upstream commits, use test fixtures and verify every external statement. Do not copy entire repositories without license and version reviews.
