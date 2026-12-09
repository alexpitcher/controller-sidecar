# Nokia Beacon read-only test pack

**For:** an AI assistant acting for the owner of a Nokia WiFi Beacon 2, Beacon 3 (HA-030W-B) or Beacon 3.1, on the owner's own home network. You do not need to know anything else about the project that wrote this.

**Status of everything below: community-sourced and unverified.** Nokia does not document these requests. Every request shape here comes from other people's notes about their own devices (sources S1 to S4, section 10) and has never been run by the authors of this pack. Expect differences; recording them is the point.

**Revised 9 December 2026 after the first run on a real Beacon 3.1** (reported by the owner's assistant; captures not yet recorded by this project). What that run changed is marked "first run" below. In short: `GET` R7 ended the session on the 3.1, the client table is in R9, and R18 must be judged by its body, not its status.

## 1. Purpose

This pack reads, without changing anything, what a Nokia Beacon reports about itself through its local web interface: model, radios, Wi-Fi networks and connected clients. The scrubbed results will be used to write and test a read-only reader for an open-source tool (controller-sidecar) that shows non-UniFi network devices in a UniFi Network controller; they become test fixtures and a record of what each model supports.

Run the pack once per device model. If the home has several Beacons in one mesh, run it against the root unit (the one connected to the internet line).

## 2. Safety: read this before sending anything

**The owner's internet service runs through this device. If anything is unclear or unexpected, stop and tell the owner.** A stopped test with a note is a good result.

### 2.1 What may be sent

Only these, only to the Beacon's own LAN address, only with the exact path and query string written in this pack:

1. `GET` requests to the paths in the allowlist (section 5.1).
2. Two `POST` requests that make up the login (step 3). They are the only form submissions allowed.
3. One `GET` that logs out (step 12).

### 2.2 What must never be sent

- Any `POST`, `PUT`, `PATCH` or `DELETE` other than the two login requests. In particular, **do not** copy the community clients' habit of reading with `POST` (section 5.2). If a `GET` does not work, record that and move on.
- Any path not in the allowlist, and **any change to a query string**. This is not a formality: on this interface `lan_status_web_app.cgi?lan` reads, and the same path with `?del` deletes [S1].
- Anything that changes a setting, renames a device, starts a diagnostic or speed test, runs "optimize network", reboots, resets, upgrades firmware, changes a password, or adds or removes a mesh unit.
- Nothing to the internet about this device, and no request to any Nokia cloud address the device mentions.
- No guessing of endpoints, no crawling of the web interface's JavaScript for more, no brute force, no account other than the owner's own admin login.

### 2.3 Limits

- One request at a time, at least 2 seconds apart, 20-second timeout, at most one retry of a failed `GET`.
- **At most 2 failed logins in total.** Whether the device locks out after failures is unknown. After the second failure, stop.
- At most 4 successful logins in the whole run (steps 3, 10 and, if needed, one re-login).
- Do not run while the owner or anyone else is using the web interface or the Nokia WiFi mobile app to change something.

### 2.4 Known side effects, to tell the owner first

- **Logging in may log the owner out** of the web interface or the mobile app, and their logging in may end your session. One community source reports a single admin session at a time on a related model [S4]. Step 10 tests this deliberately.
- The device may record the logins in its log.
- Nothing else is expected to change. If Wi-Fi drops, the internet drops, the device's light changes, or responses become slow or erratic: stop, do not log in again, and tell the owner.

### 2.5 Stop conditions

Stop immediately and report if:

- the device is not one of the three models, or is not the owner's;
- a response suggests a setting changed, or a page asks to confirm a change, a password change or a firmware update;
- the login asks for a new password (some devices force a password change at first login: do not do it);
- you see repeated `403`, `5xx`, connection resets, or redirects to the login page on requests that worked a moment ago;
- you are about to send something not listed in section 2.1.

## 3. Privacy and scrubbing

The responses contain the Wi-Fi password, MAC addresses, device and client names, LAN addresses, the public IP address, serial numbers, and possibly the internet provider's account or line identifiers.

### 3.1 Two rules with no exceptions

1. **The Wi-Fi password and the admin password must never appear in anything sent back**, in any form: plain, encoded, hashed, encrypted, or as a length. Not in captures, not in logs, not in the results file, not in a chat message.
2. **Raw responses stay on the owner's machine.** Save them in a folder named `raw/`, never send it, and remind the owner to delete it when done. Only the `scrubbed/` folder and the results file go back.

Also never send back: session ids, tokens, nonces, keys, or cookies. Never print them to a transcript either; if your tooling echoes request bodies or responses, turn that off for the login.

### 3.2 Replacement rules

Apply to every value in every response and header, wherever it appears (including inside longer strings and inside key names: some responses use a MAC address as a JSON key). Use the same replacement for the same original value across all files, so relationships survive. Keep the JSON structure, key order, value types and number of array entries unchanged.

| What | How to recognise it | Replace with | Keep |
|---|---|---|---|
| Wi-Fi password, any password or key | Any key whose name contains `PreSharedKey`, `psk`, `KeyPassphrase`, `WEPKey`, `password`, `Password`, `passwd`, `pwd`, `Secret`, `radiusPassword`, `SAEPassphrase`; and any value equal to the Wi-Fi or admin password | `"<REDACTED>"` | Nothing. No length, no first characters |
| Session material | Keys `sid`, `lsid`, `token`, `csrf_token`, `nonce`, `randomKey`, `salt`, `pubkey`; `Cookie` and `Set-Cookie` values | `"<REDACTED>"` | For `Set-Cookie`, keep the cookie **names** and attributes (`Path`, `HttpOnly`, `Secure`, `Max-Age`) |
| MAC address | Six hex pairs with `:` or `-`, or 12 bare hex digits in a field that holds a MAC | `02:00:00:00:00:NN`, numbered from `01` in order of first appearance | The original separator style and letter case. Same MAC, same number |
| Private IPv4 address | `10.x`, `172.16-31.x`, `192.168.x` | `192.168.0.NN`, numbered in order of first appearance | The device's own LAN address may be written as `<DEVICE>` |
| Public IPv4 address | Any other IPv4 address | `203.0.113.NN` | Subnet masks (`255.255.255.0`) and `0.0.0.0` are left as they are |
| IPv6 address | Any | `2001:db8::NN` | Whether it was link-local: use `fe80::NN` for those |
| Wi-Fi network name | `SSID`, `ssid` and similar | `SSID_N` | Same name, same number: a network on two bands must keep one name. Note separately whether a guest network exists |
| Client and device names | `HostName`, `hostname`, `FriendlyName`, `name`, `alias` and similar for clients and for the Beacons | `host-N` for clients, `beacon-N` for Beacons | Whether it was empty |
| Serial number | `SerialNumber`, `gwsnum`, `devGwSnum`, `serial` and similar | `SERIAL_N` | State the length and whether it was letters, digits or both, once, in the results file |
| Internet provider account | PPPoE or WAN `Username`, account numbers, line or circuit ids, TR-069 / ACS URLs and their user names | `"<REDACTED>"` | Nothing |
| Any URL or host name that is not a Nokia domain | In any value | `"<REDACTED-HOST>"` | Nokia cloud host names (ending `nokia.com`) may stay |
| Free-text logs | Any response that is a log or free text | Do not send. Record only "present, N bytes" | - |

**Do not scrub these**, they are what is being measured: model and product names, hardware and software version strings, chipset names, channel numbers, channel widths, transmit power values, signal values, data rates, band labels, standards (`ax`, `ac`), counters, booleans, timestamps and uptimes, and the operator id code (`g_opId`, a short code such as four letters). If the owner would rather not reveal their internet provider, replace the operator id with `OPID_1` and say so.

### 3.3 Check before sending

Search the `scrubbed/` folder and the results file for each of: the admin password, the Wi-Fi password, each real Wi-Fi network name, the MAC address printed on the device label (with and without separators, both letter cases), and the home's public IP address. Every search must return nothing. Record in the results file that this check was done. If you cannot scrub a file with confidence, do not send it: send its key listing instead (section 6).

## 4. What you need

- A computer on the Beacon's network, wired if possible.
- From the owner: the admin user name (normally `admin`) and password, printed on a sticker on the root Beacon [M1]. Take them from the owner at run time; do not write them to a file.
- Any HTTP client that can keep cookies and skip certificate verification (the device uses a self-signed certificate), and a way to do AES-128-CBC, RSA PKCS#1 v1.5 encryption and base64. Python with `requests` and `cryptography` is what the community sources use.
- The device's address. Nokia's help page gives `192.168.18.1` and the name `www.webgui.nokiawifi.com` [M1]; the owner's may differ. Written below as `<DEVICE>`.

## 5. Requests

### 5.1 Allowlist

Exact paths, exact query strings. `B2`, `B3`, `B3.1` say where a community source has seen the path work; "?" means unknown. Every row is unverified.

| Id | Method and path | Login needed | Seen on | What it is expected to return | Source |
|---|---|---|---|---|---|
| R0 | `GET /` | No | - | The web interface's start page | - |
| R1 | `GET /main_web_app.cgi` | No (the web app reads it before login) | B2, B3.1 | Product and operator information | S1, S3 |
| R2 | `GET /capabilities_status_web_app.cgi` | Yes | B2, B3.1 | Feature flags and a list of endpoints the session may use | S1, S3 |
| R3 | `GET /device_status_web_app.cgi?getroot` | Yes | B2 | Model, hardware and software version, chipset, uptime | S1 |
| R4 | `GET /wlan_config_status_web_app.cgi` | Yes | B2, B3.1 | 2.4 GHz radio and network settings | S1, S3 |
| R5 | `GET /wlan_config_status_web_app.cgi?v=11ac` | Yes | B2, B3.1 | 5 GHz radio and network settings | S1, S3 |
| R6 | `GET /wlan_config_guest_status_web_app.cgi` | Yes | B2, B3.1 | Guest network settings | S1, S3 |
| R7 | `GET /device_home_nw_client_status_web_app.cgi` | Yes | B2. **First run: on a B3.1 this `GET` ended the session** (`302` to `/`, session cookie expired). Send it last (step 7) | Every Beacon, its radios, networks and clients | S1 |
| R8 | `GET /dashboard_device_status_web_app.cgi` | Yes | B2 | Known devices with names | S1 |
| R9 | `GET /device_home_network_status_web_app.cgi` | Yes | B2, B3.1 | Mesh units and topology. **First run: on a B3.1 this carries the whole client table** | S1, S3 |
| R10 | `GET /mesh_status_web_app.cgi` | Yes | B2, B3.1 | Mesh status | S1, S3 |
| R11 | `GET /dashboard_ntwtopo_status_web_app.cgi` | Yes | B2 | Network topology | S1 |
| R12 | `GET /whw_beacon_mode_app_status_web_app.cgi?getWorkMode` | Yes | B3.1 | Router or bridge mode | S3 |
| R13 | `GET /lan_status_web_app.cgi?lan` | Yes | B3.1 | LAN status | S1, S3 |
| R14 | `GET /lan_status_web_app.cgi?wlan` | Yes | B3.1 | Wireless status | S1, S3 |
| R15 | `GET /statistics_status_web_app.cgi` | Yes | B2, B3.1 | Traffic counters | S1, S3 |
| R16 | `GET /diag_status_web_app.cgi` | Yes | B2 | Ethernet port status | S1 |
| R17 | `GET /sta_info_web_app.cgi` | Yes | Reported `404` on B2; exists in B3.1's web app | Per-client wireless table | S1, S3 |
| R18 | `GET /check_expire_web_app.cgi` | Yes | B2, B3.1 | Whether the session is still valid. **First run: always `200`; read `expired` and `expire` (seconds left) in the body** | S1 |
| OUT | `GET /login_web_app.cgi?out` | Yes | B2 | Logs out | S1 |

Login requests (the only `POST`s): `POST /login_web_app.cgi?nonce` and `POST /login_web_app.cgi` (step 3).

### 5.2 Headers and method

- Send `GET`s with the session cookie and nothing else special: `Cookie: sid=<sid>` (plus any other cookie the login set). No request body.
- The device's own web application reads these with `GET` [S1]. The community Python clients instead send `POST` with a body of `csrf_token=<token>` [S1][S2]. **This pack uses `GET` only.** If `GET` returns a redirect or an error where a community client would have succeeded, that is a finding: record it and do not switch to `POST`.
- **A session can end without an error status.** First run: a refused request came back as `302` with `Location: /` and a `Set-Cookie` that expires the session cookie. Treat that as "session ended": record it, do not repeat the request that caused it, and do not carry on sending requests with the dead cookie. One fresh login is allowed within the limit in section 2.3.
- Responses are expected to be JSON, sometimes malformed: a stray comma after `[` or `{`, or before `]` or `}` [S1]. Save the body exactly as received in `raw/`. If it does not parse, record that, then parse a repaired copy.

## 6. What to record for every request

Save three things per request, named with the step and id, for example `04-R1`:

1. **`scrubbed/04-R1.meta.txt`**: method, path with query, HTTP status, time taken, and these response headers if present: `Content-Type`, `Content-Length`, `Location`, `Server`, `Cache-Control`, `WWW-Authenticate`, and `Set-Cookie` (names and attributes only). Whether the body parsed as strict JSON.
2. **`scrubbed/04-R1.body.json`**: the body after scrubbing (section 3.2).
3. **`scrubbed/04-R1.keys.txt`**: every key path in the body with the type of its value and no values, for example `aps[].radios[].channel : number`. Where a key is itself a MAC address, write `<MAC>`. This file alone is useful, so produce it even when the body cannot be sent.

## 7. Steps

Each step says what to send, what a good answer looks like, and which open question it closes. Mark each PASS, FAIL or NOT OBSERVED in the results template (section 9). NOT OBSERVED means the step could not be run or gave no evidence either way; it is a valid result.

### Step 1. Identify the device, from outside

No request. From the owner and the label on the unit, record:

- the exact model name and any product code (for example `HA-030W-B`);
- whether it was supplied by an internet provider or bought separately;
- how many Beacons are in the home and which one is the root;
- whether it is the router (the internet line plugs into it) or sits behind another router (bridge mode), if the owner knows.

**Stop** if the model is not a Beacon 2, Beacon 3 or Beacon 3.1.

### Step 2. Does the interface match? (no login)

*Shapes unverified; S1, S3.*

1. `R0`: `GET https://<DEVICE>/` without verifying the certificate. If the connection fails, try `http://<DEVICE>/`. Record which scheme worked, the status, any `Location`, and from the page only: its `<title>` and the paths of the scripts it loads. Do not fetch the scripts.
2. `R1`: `GET /main_web_app.cgi` with no cookie.

**Good answer:** `R0` leads to a page under `/web_whw/`; `R1` returns `200` and JSON. Record `R1` as in section 6. Look in it for, and note in the results: a model or product name, an operator id (`g_opId`), a bridge-mode flag (`IS_AP_BRIDGE_MODE`), and anything naming the firmware version.

**Decision:**

- `R1` is `200` with JSON: the interface matches. Continue.
- `R1` is `404`, or `R0` shows a different kind of page (expected to be possible on the **Beacon 3 HA-030W-B**, whose interface nobody has described): **do not log in and do not explore.** Record what `R0` showed and finish with step 13. This answer is valuable.
- `R1` is a redirect to the start page or a `401`/`403`: it needs a login on this unit. Record that and continue to step 3.

*Closes:* whether the Beacon 3 and 3.1 use the same interface as the Beacon 2; the model string; the operator id.

### Step 3. Log in

*Shapes unverified; S1 (web-app code and client), S2, S4. This is the least certain step.*

Tell the owner you are about to log in (section 2.4). Do not print any value from this step.

**3a. Request a nonce.**

```
POST /login_web_app.cgi?nonce
Content-Type: application/x-www-form-urlencoded

userName=<admin user name>
```

**Good answer:** `200`, JSON with `nonce`, `randomKey`, `pubkey` (a PEM public key), and possibly `salt` and `iterations`. Record only the **key names** and, for each, whether it was empty. If `nonce` or `pubkey` is missing, stop: the login is different on this unit.

**3b. Build the login.** Definitions:

- `esc(s)`: in a base64 string, replace `+` with `-`, `/` with `_`, `=` with `.`. Nothing else.
- `K`, `V`: 16 random bytes each. `K64`, `V64`: their standard base64.
- `R`, the password field, has two known forms:
  - **Form A (default):** the admin password, percent-encoded as JavaScript's `encodeURIComponent` does.
  - **Form B:** the SHA-256 crypt hash of the admin password with the `salt` from 3a (the `$5$<salt>$<hash>` format, as produced by `openssl passwd -5 -salt <salt>`), percent-encoded.
  - Use **Form B only if** step 2 showed the operator id `BSGS`. Otherwise Form A. The web-app code chooses this way [S1]; the two community clients, both on that operator, always use Form B [S1][S2]; a related model on another operator uses Form A [S4].
- Plain text `P`, one line, in this order:

```
userhash=<user>&RandomKeyhash=<randomKey>&response=<R>&nonce=<esc(nonce)>&enckey=<esc(K64)>&enciv=<esc(V64)>&nohash=1&hPassword=undefined
```

- `ct` = `esc(base64(AES-128-CBC encrypt of P with key K, iv V, PKCS#7 padding))`
- `ck` = `esc(base64(RSA encrypt, PKCS#1 v1.5, with pubkey, of the text "<K64> <V64>"))` (one space between them)

**3c. Send it.**

```
POST /login_web_app.cgi
Content-Type: application/x-www-form-urlencoded

encrypted=1&ct=<ct>&ck=<ck>
```

**Good answer:** status `200` or `299` (a related model answers `299` [S4]) and JSON containing `sid` and `token`, with `result` equal to `0` if present. Record the status, the **key names** of the response, and the `Set-Cookie` names. If the response did not set a `sid` cookie, set one yourself: `Cookie: sid=<sid>`.

**If it fails:** record the status and the key names and any numeric `result` or `reason` code. You may try the other form of `R` **once**, with a fresh nonce from 3a. After two failures in total, stop (section 2.3).

**If the response says the password must be changed, or anything other than a session:** stop.

*Closes:* whether the login handshake is as described on each model; which password form each operator needs.

**Fallback if the scripted login cannot be made to work.** The owner logs in to the web interface in a normal browser, then, in the same browser, opens each allowlisted `GET` address from section 5.1 by typing it into the address bar, and saves what is shown. That sends exactly the same `GET`s. Record that the fallback was used; steps 10 and 11 then become NOT OBSERVED.

### Step 4. Confirm reads work with GET

`R2`: `GET /capabilities_status_web_app.cgi`.

**Good answer:** `200` and JSON. Record as in section 6. If it contains a list named `authorizedcgi`, record for each allowlist path R3 to R18 whether it appears in that list (yes or no). Continue either way: one source found the list incomplete [S3].

**If** this returns a redirect to the start page, `401` or `403`: `GET` reads are not accepted with the cookie alone on this unit. Record it, do **not** try `POST`, go to step 12 and log out.

*Closes:* whether reads are plain `GET` (the main reason the project believes no exception to its read-only rules is needed).

### Step 5. Device identity

`R3`: `GET /device_status_web_app.cgi?getroot`.

**Good answer:** JSON with fields such as `ModelName`, `HardwareVersion`, `SoftwareVersion`, `SerialNumber`, `UpTime`, and a chipset field. Record as in section 6. In the results file, write the model string, hardware version and software version exactly as returned.

*Closes:* the exact model string for each of the three products; firmware version tested.

### Step 6. Radios and Wi-Fi networks

`R4`, `R5`, `R6`, in that order.

**Good answer:** for each band, a list of network entries with fields such as `SSID`, `Enable`, `Channel`, `AutoChannelEnable`, `Standard`, `TransmitPower`, `X_ASB_COM_OperatingChannelBandwidth` or `X_CT_COM_ChannelWidth`, and a password under `psks[].PreSharedKey`. **These responses contain the Wi-Fi password: scrub before anything else.**

In the results file, answer for each band:

1. **Transmit power:** the exact value of `TransmitPower` and of any other power-like field, and its JSON type. Then ask the owner to open the Wi-Fi settings page of the web interface or the mobile app **without changing or saving anything** and read out how transmit power is shown there: the label, the current choice, and the list of choices (for example "100%", "High", "20 dBm"). Record both. This pair is what tells us the unit.
2. **Channel width:** which field holds it, its exact value (for example `"80MHz"`), and whether the other field is present.
3. **Channel:** the value, and whether automatic channel is on.
4. **Password field:** present or absent, and whether it looked like readable text or like an encoded blob. Nothing else about it.
5. Whether one response lists several networks per band, and how a disabled network differs from an enabled one.
6. Is there anything that looks like a **BSSID** in these responses? Give the key path.

*Closes:* the unit of transmit power; the channel width field; whether the password is sent in clear.

### Step 7. Clients, radios and BSSIDs

Ask the owner to make sure at least one phone or laptop is on Wi-Fi and, if convenient, one device is on a cable. Then `R9`, then `R8`. **Do not send `R7` yet:** on a Beacon 3.1 it ended the session (first run). Send `R7` as the very last read of the whole run, after step 8 and after steps 10 and 11, immediately before logging out, and record what it does. The questions below are to be answered from whichever of `R9` and `R7` carries the client table.

**Good answer for `R9` or `R7`** *(shape from one person's scripts, S1; first run: seen in `R9` on a B3.1, with `medium` values `wifi-24` and `wifi-5`, and each Beacon keyed by its MAC address written as a decimal little-endian integer, which must be scrubbed like any MAC)*: an `aps` list; each entry keyed by a Beacon; each with `radios`; each radio with `medium` and `channel` and a list `ssids`; each of those with `ssid`, `bssid` and `clients`; each client keyed by its MAC with `ip-address`, `state`, and a `sensing-data` object holding `rssi-dbm`, `data-rate-tx-kbps`, `data-rate-rx-kbps`, `seconds-since-seen`. Wired clients possibly under `ethernet-clients`.

**Good answer for `R8`:** a `device_cfg` list with `HostName`, `MACAddress`, `Active`.

In the results file, answer:

1. The exact values of the band field (`medium` or whatever holds it) for 2.4 GHz and for 5 GHz.
2. **BSSID:** is there one for every network on every radio? Give the key path. Before scrubbing, compare each BSSID with the MAC on the device label and say only how they relate: "same", "differs in the last pair only", "differs in the first pair only", or "unrelated".
3. **Client signal:** the key path, the value's type, an example value, and whether it is negative (dBm) or not. Ask the owner how far the test phone is from the Beacon (same room, next room, far).
4. Which of these exist per client: IP address, name, connection time, data rates, byte or packet counters, Wi-Fi standard, channel. Give key paths.
5. How a wired client differs from a wireless one.
6. With more than one Beacon: is each client listed under the Beacon it is connected to? How is the root marked?
7. Is the per-radio channel in `R7` the same as in step 6?
8. Does `R8` list devices that are not currently connected, and how are they marked?

Then repeat the request that carried the client table twice more, 30 seconds apart. Do not save these bodies; record only whether the set of keys was the same each time and how long each took.

*Closes:* BSSID per network per radio; client signal and its unit; band labels; what client detail exists.

### Step 8. Mesh, mode and ports

`R10`, `R11`, `R12`, `R13`, `R14`, `R15`, `R16`, `R17`, in that order, 2 seconds apart (`R9` was read in step 7).

**Good answer:** `200` and JSON for most. Some are expected to return an empty body, `403` or `404` on some models (for example `R17` on a Beacon 2). Record each as in section 6; an empty or refused answer is a result, not a failure of the pack.

In the results file, note only: the work mode from `R12`; whether `R15` or `R16` names the Ethernet ports and their link speed; whether `R17` returned a client table and, if so, its column names; and any field anywhere that looks like noise level, channel utilisation or airtime.

If two requests in a row are refused or time out, skip the rest of this step.

*Closes:* radio and port statistics; differences between the three models.

### Step 9. Model differences

No request. From the captures, fill in the comparison table in the results template: for each of R1 to R17, the status and whether the body was substantive, empty or refused. If you have run the pack on more than one model, put them side by side.

*Closes:* "anything that differs between Beacon 2, 3 and 3.1".

### Step 10. Does a second login end the first?

Tell the owner first: this may log them out of the web interface and the app.

**Judge every `R18` answer by its body, not its status:** first run, `R18` returned `200` whether or not the session was valid, with `expired` and `expire` (seconds left) in the body. Record both each time.

1. Keep the session from step 3 (call it A). Send `R18` with A: expect a body saying it has not expired.
2. Log in again exactly as in step 3, with a **separate** cookie store, to get session B.
3. Send `R18` with B, then `R18` with A.
4. Log B out with `OUT`, using B's cookie.
5. Send `R18` with A once more.

Record the status and, for JSON answers, the key names and any numeric result code at each point. **Good answer:** any clear outcome. A answering `200` at point 3 means two sessions can coexist; a redirect or an error means the second login ended the first.

If A was ended, log in once more (this is the permitted re-login) only if step 11 is going to be run; otherwise go to step 13.

If the owner is willing, also ask them to open the web interface in a browser and log in while A is alive, then send `R18` with A, and ask whether their browser was logged out when you logged in earlier. Record their answer in words.

*Closes:* whether a second admin session logs the first out.

### Step 11. How long does a session last? (optional)

Only if the owner agrees to the wait, and with nobody using the web interface meanwhile. With a live session and no other requests in between:

1. Send `R18`. Record `expire` from the body (first run: about 300 seconds, reset by activity).
2. Wait 2 minutes. Send `R18`. Record `expired` and `expire`.
3. Wait until just past the remaining time. Send `R18`. Record `expired` and `expire`.

If the body has no such fields, fall back to waiting 10 minutes, then 35 minutes, sending `R18` after each and recording everything it returns.

Also record what an expired session returns (status, `Location`, key names): that is how a reader will know to log in again. If step 6 or step 4's capability response contained a field that looks like a logout timer (for example `Local_Auto_Logout` with `Enable` and `Timeout`), record its values.

Note that `R18` itself may extend the session; say so in the results if the session never expires.

*Closes:* session lifetime; what an expired session looks like.

### Step 12. Log out

`OUT`: `GET /login_web_app.cgi?out` with the session cookie, for every session still alive.

**Good answer:** `200` or a redirect to the start page. Then send `R18` once with the old cookie and record that it is refused. Discard the session id and token.

### Step 13. Finish

1. Run the check in section 3.3.
2. Fill in the results template.
3. Ask the owner to confirm Wi-Fi and internet are working and that they can log in to the web interface or app as before.
4. Remind the owner to delete the `raw/` folder.
5. Send back `results.md` and the `scrubbed/` folder, nothing else.

## 8. Open questions and where each is answered

| # | Question | Step |
|---|---|---|
| Q1 | Do the Beacon 3 (HA-030W-B) and Beacon 3.1 use the same local interface as the Beacon 2? | 2, 9 |
| Q2 | Exact model string, hardware and software version, operator id for each product | 2, 5 |
| Q3 | Does the described login work, and which password form does each operator need? | 3 |
| Q4 | Are reads accepted as plain `GET` with the session cookie? | 4 |
| Q5 | What is the unit of transmit power? | 6 |
| Q6 | Which field gives channel width, and with what values? | 6 |
| Q7 | Is there a BSSID for every network on every radio, and how does it relate to the device's MAC? | 7 |
| Q8 | Client signal: field, unit, sign | 7 |
| Q9 | Band labels; how clients are attributed to a Beacon in a mesh; wired versus wireless | 7 |
| Q10 | Is the Wi-Fi password returned, and readable? | 6 |
| Q11 | Are there radio or port statistics (noise, utilisation, counters, link speed)? | 8 |
| Q12 | Does a second admin session log the first out? | 10 |
| Q13 | Session lifetime, and what an expired session returns | 11 |
| Q14 | Is the JSON strictly valid? | every step |
| Q15 | What differs between the three models? | 9 |

## 9. Results template

Copy this into `results.md`, fill it in, and return it with the `scrubbed/` folder.

```markdown
# Nokia Beacon read-only test: results

## Device
- Model on the label:
- Product code on the label (if any):
- Supplied by an internet provider or bought separately:
- Number of Beacons in the home / which was tested:
- Router or bridge mode (if known):
- Model string returned by the device (step 5):
- Hardware version returned:
- Software version returned:
- Operator id (g_opId), or OPID_1 if withheld:
- Serial number shape (length; letters, digits or both):
- Scheme that worked (https or http):
- Date and local time of the run:
- Test pack version (commit or date of the document):

## Safety and privacy confirmations
- Only requests in section 2.1 were sent: yes / no (if no, list every other request)
- Number of login attempts: successful __ / failed __
- Scrub check of section 3.3 done, all searches empty: yes / no
- raw/ folder kept local and the owner reminded to delete it: yes / no
- Owner confirmed Wi-Fi, internet and their own login work afterwards: yes / no
- Anything unexpected during the run:

## Steps
| Step | Result (PASS / FAIL / NOT OBSERVED) | Notes |
|---|---|---|
| 1 Identify | | |
| 2 Interface match | | |
| 3 Login | | Password form that worked: A / B / neither / fallback used |
| 4 GET reads | | |
| 5 Identity | | |
| 6 Radios and networks | | |
| 7 Clients and BSSIDs | | |
| 8 Mesh, mode, ports | | |
| 9 Model differences | | |
| 10 Second session | | |
| 11 Session lifetime | | |
| 12 Logout | | |
| 13 Finish | | |

## Answers
- Q1 Same interface as described: 
- Q3 Login: nonce response key names; login response status and key names:
- Q4 Reads accepted as GET: 
- Q5 Transmit power: field / value and type per band / how the web interface or app shows it (label, current choice, list of choices):
- Q6 Channel width: field / values seen per band / other field present:
- Q7 BSSID: key path / one per network per radio: yes / no / relation to label MAC:
- Q8 Client signal: key path / type / example / negative: yes / no / distance of test client:
- Q9 Band labels for 2.4 and 5 GHz / mesh attribution / wired versus wireless:
- Q10 Wi-Fi password field: present / absent; readable text / encoded blob:
- Q11 Statistics found (key paths):
- Q12 Second session: status of session A after B logged in / after B logged out / what the owner saw:
- Q13 Session after 10 min / after 45 min / what an expired session returns:
- Q14 Requests whose body was not strict JSON, and what was wrong:

## Endpoint table
| Id | Status | Body: substantive / empty / refused / not JSON | In authorizedcgi: yes / no / no list | Time (s) |
|---|---|---|---|---|
| R0 | | | - | |
| R1 | | | | |
| R2 | | | | |
| R3 | | | | |
| R4 | | | | |
| R5 | | | | |
| R6 | | | | |
| R7 | | | | |
| R8 | | | | |
| R9 | | | | |
| R10 | | | | |
| R11 | | | | |
| R12 | | | | |
| R13 | | | | |
| R14 | | | | |
| R15 | | | | |
| R16 | | | | |
| R17 | | | | |
| R18 | | | | |
| OUT | | | - | |

## Files returned
- scrubbed/NN-Rn.meta.txt, .body.json, .keys.txt for each request (list any body withheld and why)

## Differences from the test pack
Anything that did not behave as the pack described: wrong path, different field names, different login, extra steps the device demanded.
```

## 10. Sources

None of these is a test by the authors of this pack. Each describes one person's device on one firmware and one internet provider.

- **[M1]** Nokia WiFi Help Center, "Logging into the web GUI" and "Sign in with admin credentials" (manufacturer documentation): the web interface exists, its address, and the admin login printed on the device. Nokia publishes nothing about the requests behind it.
- **[S1]** `joewis/nokia-router-api` on GitHub, commit `3de6f0f1071882a7a6692f0376ad0869e9f60864`. A Python client for a device the author calls "Nokia 3121 (Beacon 2)", and a copy of the web application that device serves. Source of the login, the endpoint paths, the `GET` methods and most field names.
- **[S2]** `Celestrail/beryl-1905-lab` on GitHub, commit `ff8cae84c5340fd3cfec709db46d0be02be42269`. A second Beacon 2 client; its login follows S1.
- **[S3]** `KarlAvec1K/nokia-beacon-3.1-webui-toolkit` on GitHub, commit `790b1bfb502463c8a3ef3b1761fa40b1bebc77f1`. Endpoint map of one Beacon 3.1 in bridge mode; no response bodies recorded.
- **[S4]** `flip555/homeassistant-nokia-beacon` on GitHub, commit `e8629a44db6ed9d4b06b671a47e50f335e7ce970`. A related model (Beacon 19.1): login details, the `299` status, one-session behaviour, passwords in responses.

Background and the reasoning behind these tests: [28-nokia-beacon-exploration](28-nokia-beacon-exploration.md).
