# Nokia Beacon 2 and Beacon 3: could they be supported?

**Since this was written:** a first owner-run read of a real Beacon 3.1 was reported and a reader was built from it, still unverified: see [35-nokia-beacon](35-nokia-beacon.md). The findings of that run correct some statements below (the client table is in the topology read, and a GET of the client-status path ends the session).

**Status: paper study, 9 December 2026, revised the same day after reading the device's web-app code. Nothing here was tested.** No Nokia device was contacted, no connector was written, and neither test site has a unit (section 6). Every claim carries a label: **[M]** manufacturer documentation, **[C]** community source, **[A]** assumption. "Not found" means it was looked for and no source turned up. Sources are numbered in section 8.

## 1. Recommendation

| Model | Recommendation | Reason |
|---|---|---|
| **Beacon 2** | **Build, with stated gaps.** | Everything the reader contract needs has a named source in the device's local web interface: model, bands, channel, width, transmit power, Wi-Fi networks with BSSID, and clients with MAC, IP, hostname and signal in dBm. Reads are plain GET; login is two POSTs; logout is a GET. That fits the existing read-only transport with no new exception. |
| **Beacon 3.1** | **Build with the Beacon 2**, same reader. | Same web application family by endpoint name [C3]. Unconfirmed until read on a unit. |
| **Beacon 3** (HA-030W-B, Wi-Fi 5) | **Build if one check passes.** | Nothing describes its interface, but a ten-minute read-only check on a unit (section 5) says whether the Beacon 2 reader covers it. If it does, support is one mapping row. If not, it is a separate job. |

The evidence is community-level, not this project's: the interface is undocumented by Nokia, and the field names come from one person's scripts and from a copy of the device's own web-app code [C1]. So the reader would ship labelled **unverified** until a unit is read, exactly as the existing unverified mapping rows are.

**Stated gaps**

- **Unit of transmit power is unknown** (dBm or percent). Reported as unavailable until a unit shows which.
- **Radio statistics** (noise floor, airtime, per-radio byte counters) and **per-client byte counters**: no source. Unavailable.
- **The interface can differ by firmware and by internet provider**, and can change without notice.
- **One admin session at a time is possible** (seen on a different Nokia model). The reader should hold one session and poll gently.
- **Responses carry the Wi-Fi password.** The reader must drop it at the parse step.

**Path to building**

1. **Now, no hardware:** the login handshake and session handling, the tolerant JSON decoder, the secret-dropping parser, and the mapping from the described response to `model.APSnapshot`, tested with `conformance.RunAP` against a fake built from the described shape and marked as such. Pairing rows marked unverified.
2. **With a unit, one session:** run section 5, replace the fake's shape with a scrubbed capture, fix what differs, log the evidence.
3. **Then:** adopt on an isolated controller and record PASS, FAIL or not observed.

Step 1 is worth doing only if step 2 can happen, and **neither test site has a unit** (section 6). That is the one decision for the maintainer: **obtain a Beacon 2** (and say which product "Beacon 3" means: the Wi-Fi 5 HA-030W-B or the Wi-Fi 6 Beacon 3.1, section 2).

## 2. What the devices are

"Beacon 3" and "Beacon 3.1" are different hardware, not revisions. A third, "Beacon 3.2", appears in community repository names only and was not researched.

| | Beacon 2 | Beacon 3 (HA-030W-B) | Beacon 3.1 |
|---|---|---|---|
| Wi-Fi generation | Wi-Fi 6 (802.11ax), AX1800 [M1][M2] | Wi-Fi 5 (802.11ac) on 5 GHz; 802.11b/g/n on 2.4 GHz [M3] | Wi-Fi 6 (802.11ax), AX3000 [M4][M5] |
| Bands | 2.4 GHz + 5 GHz, concurrent [M1] | 2.4 GHz + 5 GHz, concurrent [M3] | 2.4 GHz + 5 GHz, concurrent [M4] |
| Spatial streams | 2x2 on 2.4 GHz, 2x2 on 5 GHz [M1][M2] | 3x3 on 2.4 GHz, 4x4 on 5 GHz [M3] | 2x2 on 2.4 GHz, 2x2 on 5 GHz [M4][M5] |
| Channel widths | Not stated in the datasheet | Not stated in the datasheet | 20/40 MHz on 2.4 GHz; 20/40/80/160 MHz on 5 GHz [M4] |
| 6 GHz | None [M1] | None [M3] | None [M4] |
| Ethernet | 2 x 1 GbE: one WAN, one LAN [M1][M2] | 4 x 1 GbE: one WAN, three LAN [M3] | 3 x 1 GbE: one WAN, two LAN [M4][M5] |
| Mesh | Wi-Fi EasyMesh certified [M1] | "Nokia intelligent mesh"; EasyMesh is not mentioned [M3] | Wi-Fi EasyMesh certified [M4] |
| Remote management named | TR-069; Corteca Home Controller [M1] | TR-069; Nokia WiFi Cloud Controller [M3] | TR-069 and TR-369 (USP); Corteca Home Controller, optional [M4] |
| Datasheet date | October 2023 [M1] | August 2020 [M3] | April 2025 [M4] |

Notes on the sources:

- The Beacon 3 datasheet [M3] is Nokia's own document (author field "Nokia", document code CID205016) but was retrieved from a reseller's copy, because Nokia's product page for the Beacon 3 now returns 404 while the Beacon 2 and 3.1 pages are live. Its content is manufacturer documentation; its hosting is not.
- All three can act as a router or as a bridged extender [M1][M3][M4]. Nokia states one network can have up to six units [M2][M5] (Beacon 2 and 3.1).
- Power is a 12 V DC adapter on all three; there is no PoE [M1][M3][M4].

## 3. Ways to read state without changing the device

What the sidecar needs from an access point, read-only: the model and bands; per radio the channel, width and power; the clients (MAC, band, signal, ideally hostname and IP); and the Wi-Fi networks.

### 3.1 Summary

| # | Interface | Beacon 2 | Beacon 3 | Documented by | Usable for a reader? |
|---|---|---|---|---|---|
| a | Local web GUI and the CGI endpoints behind it | Exists [M2][C1][C2] | Exists [M6]; endpoints not found | Nokia documents the GUI, not the endpoints. Endpoints: community (Beacon 2, 3.1), not found (Beacon 3) | Beacon 2: yes. Beacon 3: unknown until checked |
| b | Mobile-app CGI family and a local websocket | Unknown | Unknown | Community, on a different model only [C4] | Unknown |
| c | Nokia cloud (Nokia WiFi mobile app, Cloud Controller / Corteca Home Controller) | Exists [M1] | Exists [M3] | Nokia documents that it exists. No API documentation for end users found | No |
| d | TR-069 / TR-369 remote management | TR-069 [M1] | TR-069 [M3] | Nokia names the protocols; they are Broadband Forum standards | No: operator-side |
| e | EasyMesh / IEEE 1905.1 | Certified [M1] | Not mentioned [M3] | Nokia states compliance | No: requires joining the mesh |
| f | Shell access (SSH, telnet, serial console) | Not found | Not found | Community, for the 3.1 and 3.2 only, and only by modifying the device | No: excluded |
| g | SNMP | Not found | Not found | Not mentioned in any datasheet | No |

### 3.2 (a) The local web GUI

**What Nokia documents.** The web GUI is reached from the LAN with the user name `admin` and the password printed on the root device [M6][M7]. The help article names "Beacon 1 and Beacon 3" for this login [M6]; the Beacon 2 and 3.1 product pages say operators can give customers "a local web interface that can be customized (branding, stylesheets, control what the end user can see and configure)" [M2][M5]. Nokia publishes no description of the requests behind the GUI. **Everything below this line is community-documented.**

**Beacon 2.** Two independent projects script the GUI of a device they call "Nokia 3121 (Beacon 2)" [C1][C2]. *"3121" is the authors' name; that it is the product in datasheet [M1] is an assumption [A].* One was run on an internet-provider-managed unit [C1].

[C1] also publishes a de-minified copy of the web application the device serves to browsers. It shows which requests the GUI makes and which fields it reads. That is stronger than a script's guess, with one caveat from [C3]: the same code ships on several Nokia products, so a field in it is what the GUI expects, not proof that a given unit returns it. Rows below say which kind of evidence each is: **script** (the author read it from a live response) or **web-app code**.

| Needed | What the community sources report | Confidence |
|---|---|---|
| Model | `main_web_app.cgi` and `device_status_web_app.cgi?getroot`: `ModelName`, `SerialNumber`, `HardwareVersion`, `SoftwareVersion`, `UpTime` [C1] | Web-app code |
| Radio bands | The client-table endpoint `device_home_nw_client_status_web_app.cgi` returns access points, each with radios carrying a `medium` [C1] | A script reads it; values not shown, so whether `medium` cleanly gives "2.4"/"5" is unknown |
| Channel per radio | Same structure: `channel` per radio [C1] | As above |
| Channel width | `wlan_config_status_web_app.cgi` (2.4 GHz) and `?v=11ac` (5 GHz): `X_ASB_COM_OperatingChannelBandwidth`, compared with `"20MHz"`, `"40MHz"`, `"80MHz"`, `"160MHz"`; a second field `X_CT_COM_ChannelWidth` on some builds [C1] | Web-app code |
| Transmit power | Same endpoints: `TransmitPower` [C1] | Web-app code. **Unit not shown** |
| Channel, mode | Same endpoints: `Channel`, `AutoChannelEnable`, `Standard` [C1] | Web-app code |
| Wi-Fi networks | Same structure: `ssids` per radio, each with an `ssid` and a **`bssid`** [C1]; also `SSID`, `Enable` in the wireless config; guest network at `wlan_config_guest_status_web_app.cgi` [C1] | Script |
| Clients: MAC, band | Clients are listed under the network and radio they are on, keyed by MAC [C1] | As above |
| Clients: signal, rates | Under each client, `sensing-data` with `rssi-dbm`, `data-rate-tx-kbps`, `data-rate-rx-kbps`, `seconds-since-seen` [C1]. An earlier script in the same repository tried other names; the later monitoring script uses these | Script |
| Clients: IP | `ip-address` in the same entry [C1] | As above |
| Clients: hostname | A second endpoint, `dashboard_device_status_web_app.cgi`, lists `HostName`, `MACAddress`, `Active` [C1] | As above |
| Mesh | `mesh_status_web_app.cgi`, `device_home_network_status_web_app.cgi`, `dashboard_ntwtopo_status_web_app.cgi` [C1][C2] | Endpoints named only |
| Uptime, Ethernet ports | `device_status_web_app.cgi?getroot` (uptime); `diag_status_web_app.cgi` ("LAN ethernet status"); `statistics_status_web_app.cgi` ("LAN traffic counters") [C1] | Endpoints named only |

**Authentication (Beacon 2, community [C1][C2]).** The GUI's admin user name and password. Login is not a plain form: the client fetches a nonce and a public key, hashes the password, encrypts the login with AES and wraps the key with RSA, and receives a session id and a token. The token must accompany later requests. The two sources agree on the handshake; [C2] credits [C1], so they are not fully independent on this point.

**Reads are GET.** The device's own web application requests every status endpoint above with GET, the two login steps with POST, and logout with GET [C1]. [C3] lists the same on a Beacon 3.1. The Python clients in [C1] and [C2] send POST for reads; that is their choice, not a requirement the web application shows. To confirm on a unit.

**Beacon 3 (HA-030W-B).** Nokia confirms the GUI exists [M6]. **No source describing its endpoints was found.** A third-party copy of a setup guide [C6] gives a GUI address under a path that also appears in the Beacon 2's GUI [C1], which hints at the same web application family; that is an inference from one path string [A] and nothing should be built on it.

**Beacon 3.1.** One project maps the GUI of a single unit in bridge mode [C3]. It lists as readable: `main_web_app.cgi`, `capabilities_status_web_app.cgi`, `lan_status_web_app.cgi`, `wlan_config_status_web_app.cgi` (and a 5 GHz variant), `mesh_status_web_app.cgi`, `device_home_network_status_web_app.cgi`, `statistics_status_web_app.cgi`. The author deliberately recorded no response bodies, so no field is confirmed. From reading the GUI's JavaScript only, the per-client table can show MAC, network name, channel, connection time, Wi-Fi mode and RSSI [C3]; on the Beacon 2 the corresponding endpoint is reported absent [C1].

**Cautions that apply to this interface, all community-reported:**

- **Operator profiles hide and deny things.** What an admin session may read is decided per operator; the list the device publishes of permitted endpoints is "not a complete runtime ACL", and one radio-status endpoint returned 403 although listed [C3].
- **Shared code is not evidence.** The GUI bundle contains code for other Nokia products; an endpoint name in it does not mean the device implements it [C3]. On the Beacon 2 many listed endpoints returned empty bodies, some returned 404, and two closed the connection [C1].
- **One session at a time**, reported on a Beacon 19.1: logging in from a script logs the web GUI out and the reverse [C4]. Unknown on the Beacon 2 and 3.
- **Responses contain secrets.** The Beacon 2's wireless config carries the Wi-Fi password (`PreSharedKey`, which the web application decrypts in the browser) and RADIUS settings [C1]. On a Beacon 19.1, a Wi-Fi network list returned the password in clear text and a WAN list returned the internet-provider login [C4].
- **Malformed JSON.** The Beacon 2 is reported to emit JSON with stray leading commas that a strict parser rejects [C1].
- **Write and destructive endpoints sit beside the read ones** (reboot, factory reset, firmware upgrade, Wi-Fi settings) under the same session [C1][C3].

### 3.3 (b) Mobile-app CGI family and a local websocket

On a Nokia WiFi Beacon 19.1, one project documents a second, simpler login and endpoint family used by the mobile app, and a websocket on the LAN that streams every client with MAC, IP, hostname, interface (Ethernet, 2.4G, 5G, 6G), RSSI and link rates [C4]. This would cover the client list well. **It has been observed on that one model only; its author guesses it exists on related devices [C4]. Whether the Beacon 2 or 3 has it is unknown.** Starting the stream requires a POST that opens a session.

### 3.4 (c) Nokia cloud

The Beacon 3 "is managed by the Nokia WiFi Cloud Controller" [M3]; the Beacon 2 "is managed by the Nokia Corteca Home Controller" [M1]; for the Beacon 3.1 that is optional [M4]. These are consoles for the operator's help desk and network team [M1][M3]. Home users get the Nokia WiFi mobile app [M1][M3], which can also sign in locally with the admin credentials [M7].

**No published API for an end user or third party was found**, for either the controller or the mobile app's cloud. A community source shows a device reporting a Nokia cloud address in its login response [C4], which confirms a cloud channel exists and nothing about how to read from it. Not usable.

### 3.5 (d) TR-069 and TR-369

Both are remote-management protocols run by the internet provider's management server [M1][M3][M4]. The standard data model they carry could in principle describe radios, networks and clients; **what these devices actually populate was not found [A]**. To read through them the sidecar would have to be the device's management server, which means reconfiguring the device to point at it. That is a write to management settings and is out of bounds under this project's rules. Not usable.

### 3.6 (e) EasyMesh / IEEE 1905.1

The Beacon 2 and 3.1 are EasyMesh certified [M1][M4]. A mesh controller learns channels, networks and clients from its agents, so the data exists on the wire. Reading it would require the sidecar to take part in the mesh as a controller or agent, sending 1905.1 messages to the device. One community project does exactly this against a Beacon 2 by impersonating a mesh node [C2]. That is participation, not reading, and is in the same category as the project's ban on synthetic LLDP. Not usable.

### 3.7 (f) Shell access

Community repositories exist for obtaining a root shell on the Beacon 3.1 and 3.2 by patching flash or unlocking accounts [C5]. Nothing equivalent was found for the Beacon 2 or the Beacon 3. All of them modify the device. Excluded; listed only so that nobody rediscovers them and mistakes them for a read path.

## 4. Feasibility, what is missing, and the persona

### 4.1 Against the reader contract

| `APReader` needs | Beacon 2 via the web GUI | Beacon 3 |
|---|---|---|
| `Identify`: model string | Named field [C1] | Unknown |
| `Identify`: bands | Named field [C1] | Unknown |
| Radios: channel, width | Named fields [C1] | Unknown |
| Radios: transmit power | Named field, unit unknown [C1] | Unknown |
| Radios: noise, airtime, byte counters | No source: unavailable | Unknown |
| Clients: MAC, band, network | Named fields [C1] | Unknown |
| Clients: signal (dBm), link rates | Named fields [C1] | Unknown |
| Clients: hostname, IP | Named fields [C1] | Unknown |
| Clients: byte counters | No source: unavailable | Unknown |
| Wi-Fi networks, their bands and BSSIDs | Named fields [C1] | Unknown |

"Named field" means a community script reads it from a live response or the device's web-app code reads it. None of it has been seen by this project.

The BSSID matters: the model reports a Wi-Fi network on a band only when a BSSID is known for it (`APWLAN.BSSIDs` in `internal/model/ap.go`). The Nokia response is reported to carry one per network per radio [C1], which is better than Mist, where it is learned from clients.

### 4.2 What a reader would involve

1. **The read-only transport needs no new exception**, if reads are GET as the web application shows [C1]. `internal/safety` already admits session-login POSTs by exact path; the Nokia login is two such POSTs. Only if a unit refuses GET would a decision be needed.
2. **Secrets in responses.** The reader must discard password fields at the parse step, before logging or snapshotting, and fixtures must be scrubbed of them. This is new for an AP reader: the Mist reader never receives a Wi-Fi password.
3. **Login cryptography.** The handshake needs password hashing in the `$5$` SHA-256 crypt format [C1][C2], which is not in the Go standard library. It is a small, well-specified algorithm; implementing or importing it is a dependency decision.
4. **Licensing.** [C1] has no licence, so none of its code may be copied; it can be read as a description only. [C2], [C3] and [C4] are MIT.
5. **A mesh is several access points.** The service runs one AP. A Nokia root device reports every unit in the mesh [C1]. A reader would have to present one named unit, or the root only, and say so.
6. **Session contention.** If the one-session behaviour [C4] holds, polling every few seconds would make the web GUI unusable for its owner. The poll interval and re-login behaviour would need to be chosen with that in mind.
7. **The connector contract has only been implemented for a cloud API (Mist) on the AP side.** A LAN device with a session login would be the first of its kind and may show where the contract assumes a cloud.

### 4.3 Persona pairing

The pairing table (`mapping/ap-mapping.csv`) never pairs a device with a newer Wi-Fi generation or a radio it lacks, and by its existing convention prefers a persona that meets the real device's capacity, listing as shortfalls what the persona cannot show. Candidates below all exist in `internal/emu/model_profiles.json`. UniFi figures are from Ubiquiti's specification pages [M8].

| Real device | Candidate | Generation | Streams 2.4 / 5 | Ports | Assessment |
|---|---|---|---|---|---|
| Beacon 2 (Wi-Fi 6, 2/2, 2 ports) | **U6-Lite** (`UAL6`) | Wi-Fi 6 | 2 / 2, 5 GHz to 80 MHz | 1 | **Preferred.** Claims nothing the Beacon 2 is not documented to have. Shortfall: one port of two |
| | U6+ (`UAPL6`) | Wi-Fi 6 | 2 / 2, 5 GHz to 160 MHz | 1 | Fair on generation and streams. Advertises 160 MHz, which the Beacon 2 datasheet does not list |
| Beacon 3 (Wi-Fi 5, 3/4, 4 ports) | **UAP-AC-HD** (`U7HD`) | Wi-Fi 5 | 4 / 4 | 2 | **Preferred by the table's convention** (already used for the 4x4 Wi-Fi 5 Mist APs). Overstates 2.4 GHz by one stream. Shortfall: two ports of four |
| | UAP-AC-Pro (`U7PG2`) | Wi-Fi 5 | 3 / 3 | 2 | Never overstates. Understates 5 GHz by one stream. Shortfall: two ports of four |
| Beacon 3.1 (Wi-Fi 6, 2/2, 160 MHz, 3 ports) | **U6+** (`UAPL6`) | Wi-Fi 6 | 2 / 2, 5 GHz to 160 MHz | 1 | **Preferred.** Matches generation, streams and 160 MHz. Shortfall: one port of three |

No Wi-Fi 6E or Wi-Fi 7 persona is a fair pairing for any of them: none has a 6 GHz radio. Whether the WAN port should count as a port of the access point is a pairing decision; in bridge mode it is the uplink.

These are proposals. No row was added to the mapping table, because a row implies a reader exists.

## 5. What to test on a real unit

In order; stop at the first failure that removes the reason to continue. Everything is read-only except the login itself. Use a unit that is not serving anyone, on an isolated network, with the web GUI closed.

**Before touching it**

- [ ] Record the exact model name on the label, the hardware variant, the software version, and whether it is operator-managed or retail.
- [ ] Record whether it is the root of a mesh, an extender, or standalone, and whether it is in router or bridge mode.

**Access**

- [ ] The web GUI loads from the LAN, and over which scheme (HTTP or HTTPS).
- [ ] The admin login from the label works in a browser.
- [ ] The scripted login described in [C1] and [C2] succeeds. Record only success or failure and the response's field names, never the token.
- [ ] Log in from a script while the browser GUI is open: is either session ended? Repeat in the other order. (One-session question.)
- [ ] How long a session lasts when idle, and what an expired session returns.
- [ ] Logging out works and is a single request.

**Reads** (for each: the HTTP method that works, the status, and the response's key names with values removed)

- [ ] Confirm status endpoints answer to GET with the session cookie alone.
- [ ] Model string: which endpoint and key, and its exact value.
- [ ] Per radio: band, channel, width, and transmit power **with its unit**. Note which are absent.
- [ ] The band value's exact spellings for 2.4 GHz and 5 GHz.
- [ ] Wi-Fi networks: name, enabled state, which bands, and whether a **BSSID** appears anywhere (network list, client entry, mesh or topology).
- [ ] With one known wireless client connected: MAC, band, signal (name, unit, sign), IP, hostname, connection time, byte counters. Note which are absent.
- [ ] With a wired client connected: how it is distinguished from a wireless one.
- [ ] With a second mesh unit, if available: how clients are attributed to a unit.
- [ ] Which responses contain passwords or other secrets, by key name.
- [ ] Whether the JSON parses strictly, and if not, what is wrong with it.
- [ ] Poll the client endpoint every 10 seconds for 30 minutes: any errors, slow responses, GUI sluggishness, or a device log filling with logins?

**For the Beacon 3 specifically**

- [ ] Does `main_web_app.cgi` answer after login, and does `device_home_nw_client_status_web_app.cgi` return access points with radios? If both, the Beacon 2 reader should cover it; run the list above. If not, it is a separate reverse-engineering job.

**For the mobile-app family (section 3.3), only if the web GUI path falls short**

- [ ] Does the simpler login endpoint exist, and is the LAN websocket port open?

**Not to be done:** any request to an endpoint whose name suggests a setting, a diagnostic test, a reboot, a reset, an upgrade or a password; anything from section 3.7; pointing the device at a different management server.

Results belong in `docs/11-evidence-log.md` with the command and commit, as PASS, FAIL or not observed.

## 6. Hardware available

Both test sessions were asked what exists and nothing else (9 December 2026).

- Work lab: no Nokia device of any kind in the written inventory.
- Maintainer's home network: no Nokia Beacon 2 or Beacon 3.

So nothing in this report can be confirmed today, and the checklist in section 5 has no unit to run on.

## 7. What was looked for and not found

- Any Nokia-published description of a local API, for either model.
- Any source, of any kind, describing the Beacon 3 (HA-030W-B) web interface's requests.
- The unit of transmit power; radio statistics (noise, airtime, counters); per-client byte counters.
- A published API for the Nokia WiFi mobile app's cloud or for the operator controllers that an end user could use.
- SNMP on any Beacon.
- An existing integration (Home Assistant or similar) that names the Beacon 2 or Beacon 3 as tested. The one found names a Beacon 19.1 [C4].
- Which chipset the Beacon 2 and Beacon 3 use, from Nokia.

## 8. Sources

Retrieved 9 December 2026. Community repositories are pinned to the commit read. Community sources describe one person's device on one firmware and one operator profile; none is a test by this project.

**Manufacturer documentation**

- **[M1]** Nokia, "Nokia WiFi Beacon 2" data sheet, document code CID210103, October 2023. `https://onestore.nokia.com/asset/i/210103/`
- **[M2]** Nokia, WiFi Beacon 2 product page. `https://www.nokia.com/broadband-access/in-home-connectivity/home-wi-fi/wi-fi-beacon-2/`
- **[M3]** Nokia, "Nokia WiFi Beacon 3" data sheet (HA-030W-B), document code CID205016, August 2020. Retrieved from a reseller's copy: `https://www.gowifi.co.nz/specs/Nokia_WiFi_Beacon_3_Data_Sheet_EN[2].pdf`. Nokia's own Beacon 3 product page returned 404.
- **[M4]** Nokia, "Nokia WiFi Beacon 3.1" data sheet, document code CID213589, April 2025. `https://onestore.nokia.com/asset/i/213589/`
- **[M5]** Nokia, WiFi Beacon 3.1 product page. `https://www.nokia.com/broadband-access/in-home-connectivity/home-wi-fi/wi-fi-beacon-3-1/`
- **[M6]** Nokia WiFi Help Center, "Logging into the web GUI", updated October 2025. `https://wifi-helpcenter.nokia.com/hc/en-us/articles/360056530273-Logging-into-the-web-GUI`
- **[M7]** Nokia WiFi Help Center, "Sign in with admin credentials". `https://wifi-helpcenter.nokia.com/hc/en-us/articles/360046847814-Sign-in-with-admin-credentials` (read from a search excerpt, not the full page)
- **[M8]** Ubiquiti technical specifications: `https://techspecs.ui.com/unifi/wifi/u6-lite`, `.../u6-plus`, `.../uap-ac-hd`, `.../uap-ac-pro`.

**Community sources**

- **[C1]** `joewis/nokia-router-api`, commit `3de6f0f1071882a7a6692f0376ad0869e9f60864`. Python client for a "Nokia 3121 (Beacon 2)" on an operator-managed line, plus `webapp-js/`: a de-minified copy of the web application that device serves (Nokia's code, community-hosted, downloaded by the author on 6 September 2026). **No licence: read only, do not copy.**
- **[C2]** `Celestrail/beryl-1905-lab`, commit `ff8cae84c5340fd3cfec709db46d0be02be42269`. MIT. Lab notebook including Beacon 2 web-interface scripts and EasyMesh interoperation. Its login follows [C1].
- **[C3]** `KarlAvec1K/nokia-beacon-3.1-webui-toolkit`, commit `790b1bfb502463c8a3ef3b1761fa40b1bebc77f1`. MIT. One Beacon 3.1 in bridge mode; response bodies deliberately not recorded.
- **[C4]** `flip555/homeassistant-nokia-beacon`, commit `e8629a44db6ed9d4b06b671a47e50f335e7ce970`. MIT. Home Assistant integration tested on a Nokia WiFi Beacon 19.1 only; `docs/API.md` in that repository.
- **[C6]** manuals.plus, "Nokia Beacon 3 WiFi Mesh System Setup Guide" (third-party copy of a setup guide; read from a search excerpt, the page itself refused retrieval). `https://manuals.plus/m/79a20b0793a75b959dbc7fff42ce8bb4132b2174819aac87ea2d56670d61ea5f`
- **[C5]** `warber0x/NokiaBeacon3.1_Nand_Patcher` and `kvjothish84-art/nokia-beacon-3.2-unlock-guide`. Seen in a repository search by name and description only; not read, not pinned, and not to be used.
