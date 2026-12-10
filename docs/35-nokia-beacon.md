# Nokia WiFi Beacon connector (`nokia-beacon`)

**Status: unverified. Built on 10 December 2026 from community descriptions and from the report of one read-only run on a real Beacon 3.1; never run by this project against a device.** The scrubbed captures of that run have not been received, so there is no fixture: the tests run against a fake device (`internal/nokia/nokiatest`) built from the key names in the report. The maintainer's decision of 10 December is to build on what is known and not wait for the captures. Background and sources: [28-nokia-beacon-exploration](28-nokia-beacon-exploration.md). The test a device owner can run: [32-nokia-beacon-test-pack](32-nokia-beacon-test-pack.md).

## What it is

`internal/nokia` reads one Nokia WiFi Beacon (Beacon 2, Beacon 3.1) through the web interface the device serves on its LAN, and returns a `model.APSnapshot`. It implements `connector.APReader` and is registered as `nokia-beacon`. It imports no other vendor package; certificate pinning comes from the neutral package `internal/tlspin`, added with it (issue #7).

The Wi-Fi 5 Beacon 3 (HA-030W-B) is not covered: nothing is known about its interface.

## What it sends

| Request | Purpose |
|---|---|
| `POST /login_web_app.cgi?nonce`, `POST /login_web_app.cgi` | The login. The only POSTs the transport admits (`nokia.SessionPOSTAllowed`). |
| `GET /device_status_web_app.cgi?getroot` | Model and serial number of the Beacon connected to. Read once. |
| `GET /device_home_network_status_web_app.cgi` | Every Beacon of the mesh with its radios, Wi-Fi networks, BSSIDs and clients. Every poll. |
| `GET /wlan_config_status_web_app.cgi`, `...?v=11ac` | Channel and channel width of the 2.4 GHz and 5 GHz radios of the Beacon connected to. Every poll. |
| `GET /dashboard_device_status_web_app.cgi` | Client names. Only with `include_names: "true"`. |
| `GET /login_web_app.cgi?out` | Logout, on close. |

Nothing else can leave the package: the client refuses any path not in that list, query string included, and the read-only transport refuses any other method.

## Three rules taken from the first real run

These were reported from a Beacon 3.1 on 9 December 2026 and are requirements of the reader, each with a test:

1. **`GET /device_home_nw_client_status_web_app.cgi` is never sent.** On the 3.1 it ended the session and logged the owner out of the web interface. The client table comes from the topology read instead.
2. **An answer is judged by its body and by a redirect, not by its status.** The device answers a dead or refused session with a redirect to `/`. The reader then logs in once and asks once more. A request that ends a fresh session too is left alone for 15 minutes, so a request that logs everyone out cannot be repeated on every poll.
3. **The Wi-Fi password never leaves the parser.** The wireless settings return it as readable text. They are decoded into types with no field for it; reply bytes are never logged, stored or put in an error. `TestPasswordsNeverLeaveTheParser` fails if the key or the value reaches a snapshot, an error or a log line. The identifier scan also refuses a committed file in which such a key has a real value.

## What the snapshot holds

| Field | Source | Notes |
|---|---|---|
| Model (for the persona) | `hw-model` of the reported Beacon; else `ModelName` | "Nokia WiFi Beacon 3.1" is as reported. The Beacon 2's string is an assumption. |
| Radios and their bands | `radios[].medium` | Only the two reported values are known: `wifi-24`, `wifi-5`. Any other is left out and named in Warnings. |
| Channel, width | Wireless settings: `Channel`, `X_ASB_COM_CurrentOperatingChannelBandwidth` | Only for the Beacon connected to. For another Beacon of the mesh, the channel if the topology gives one; width unavailable. |
| Wi-Fi networks, BSSID per band | `radios[].ssids[]` | |
| Clients: MAC, band, network, BSSID, signal, last seen | `ssids[].clients`, `sensing-data.rssi-dbm`, `seconds-since-seen` | A signal of zero or more is treated as no reading. |
| Client IP and name, the Beacon's name | `ip-address`; names from the known-devices read | Only with `include_names`. |
| Uptime, online | `uptime-sec`, `online` | |

**Unavailable, and why**

- **Transmit power.** The device returns 100 in three fields and its own web interface shows no power setting, so the unit is unknown.
- **Noise floor, utilisation, airtime per radio.** Only in a POST read of the client-status path. Sending it was allowed for the owner's test; the reader does not send it, and doing so would need a recorded change to the read-only transport.
- **Client byte counters and link rates.** Present in the topology (`stats.total-rx-bytes`, `data-rate-tx-kbps`), but whose direction they are is not known.
- **Per-radio traffic counters.** Reported in `statistics_status_web_app.cgi`; not read yet.

## The login

Two POSTs: the device hands out a nonce and a public key; the reader sends the credentials encrypted to that key. The password inside takes one of two forms:

| Form | What is sent | Standing |
|---|---|---|
| plain | The password itself | Reported to work on a retail Beacon 3.1 |
| hashed | Its SHA-256 crypt hash (`$5$`), salted with a value from the device's challenge | What two community clients send to one operator's Beacon 2. Never accepted by a device in front of this project. The hash itself is checked against the specification's test vector and against OpenSSL |

By default the reader sends the hashed form when the challenge carries a salt and the plain form otherwise. That rule is an assumption: the device's own web application chooses by operator. `password_form` overrides it. A refused login is never retried in the other form, because failed logins may lock the account.

## A mesh is several access points

The root reports every Beacon. The service presents one access point, so the reader reports one: the Beacon it is connected to (matched by serial number), or the one named by `ap_mac`. Whether a satellite Beacon serves this interface itself is not known.

## Configuration

```yaml
sources:
  devices:
    - type: nokia-beacon
      enabled: true
      base_url: "https://<the Beacon's LAN address>"
      username: "admin"
      credential_ref: "file:/run/secrets/nokia-beacon-password"
      pinned_cert_sha256: "<SHA-256 fingerprint of the Beacon's certificate>"
      settings:
        # ap_mac: "<another Beacon of the same mesh>"
        # include_names: "true"
        # password_form: "plain"   # or "hashed"; default: decided from the device's login challenge
```

A Beacon presents a self-signed certificate, so `pinned_cert_sha256` (or `ca_file`) is needed; TLS verification is never switched off. Persona pairing: Beacon 2 with U6-Lite, Beacon 3.1 with U6+ (`mapping/ap-mapping.csv`), both unverified.

## What to expect on a real network

- **The reader's login may log the owner out** of the web interface or the Nokia WiFi app. That was seen once. The reader then keeps one session; the session timer is reported as about 300 seconds, reset by activity, so a normal poll interval keeps it alive.
- **If the owner logs in,** the reader's session may end; it logs in again on the next poll.
- **The interface is undocumented** and can differ by firmware and by internet provider. The run this is built on was a retail unit in bridge mode.

## Not verified

Everything. In order of what would be learned first on a unit: that the login is accepted; that the four reads return the keys the reader expects at the nesting it expects; that the Beacon connected to is found by serial number; the Beacon 2's model string; whether a Beacon 2 behaves like the 3.1. End to end, a test runs the fake Beacon through the U6+ persona to the project's stand-in controller (`TestNokiaBeaconIsReportedThroughItsPersona`): it adopts and reports the fake's channels, network, BSSIDs and clients over one session. No run against a real Beacon or a real controller has been made. Tracked as V29 in [19-verification-debt](19-verification-debt.md).
