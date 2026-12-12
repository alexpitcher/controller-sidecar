# Aruba access points on ArubaOS 8: Instant mode and controller-managed

**Status: built from manufacturer documentation, tested against fixtures made from that documentation. No real access point has been read.** The controller reader's sign-in, logout and reply envelope were run on 2026-12-11 against a virtual Mobility Controller 8.13.3.2 that had no access points (docs/11): those work as built; everything about radios, networks and clients is still unobserved. The Instant reader has not met a device. Deferred by the maintainer on 2026-12-09 and reopened by him on 2026-12-11 for the lab's Aruba access points, read-only. One test on a lab AP-305 stopped at sign-in on 2026-12-09, before the connector sent anything (docs/11); no other hardware test has run.

An Aruba AP that runs ArubaOS 8 works in one of two ways, and each has its own read interface, so each has its own connector in `internal/aruba`:

| Mode | What is read | Connector type | Read through |
|---|---|---|---|
| Instant (the AP runs itself, alone or in a cluster) | The AP, or the cluster's conductor AP | `aruba-instant` | The Instant REST API's monitoring call, which runs CLI show commands and returns their text |
| Controller-managed ("campus") | The ArubaOS 8 mobility controller that manages the AP | `aruba-aos8` | The controller API's `showcommand`, which runs CLI show commands and returns JSON |

Both are read-only: GET requests plus the session login (and logout) the API requires. Writes from UniFi to these access points are not built (see "Writes" below); `managed_ap` is refused for them.

Models in the pairing table (`mapping/ap-mapping.csv`): **AP-315** and **AP-305**, both shown as a UniFi **UAP-nanoHD**, and **AP-503H**, shown as a **U6-Lite**. The connectors themselves are not model-specific: any AP type the device reports is looked up in the table, and a type without a row is refused.

## Instant mode (`aruba-instant`)

Source: *Aruba Instant 8.7.0.x REST API Guide*; output formats from the *Aruba Instant 8.x CLI Reference Guide* (docs/SOURCES.md 33, 34).

- The REST API exists from **Instant 8.5.0.0**. It is **off by default**: `allow-rest-api` must be configured on the AP (a change to the AP that the operator makes; the sidecar never does).
- It listens on HTTPS port 4343 of a standalone AP or, in a cluster, of the **conductor AP only** (a member answers "REST API service is available only on the master Instant AP").
- Login is `POST /rest/login` with a JSON user and password and returns a session id; the session lapses after 15 minutes without a call. Logout is `POST /rest/logout`. These two are the only non-GET requests the client can send.
- Monitoring is `GET /rest/show-cmd?iap_ip_addr=<AP>&cmd=<show command>&sid=<session>`. The guide lists the show commands it accepts.

| Read | From | Notes |
|---|---|---|
| Model | `show aps`, column `Type` (`315(indoor)`) | Becomes `AP-315` for the pairing table. |
| Radio channel, width, transmit power, utilisation, noise floor | `show aps`, columns `radioN Channel`, `radioN Power (dBm)`, `radioN Utilization (%)`, `radioN Noise Floor (dBm)` | Width is the channel's suffix (`+`/`-` 40 MHz, `E` 80, `S` 160): that legend is from the ArubaOS 8 reference, and applying it to Instant is an assumption. |
| Which band a radio is on | `show stats ap <ip>`: `2.4 GHz Channel:<ch>` and `5.0 GHz Channel:<ch>` | `show aps` prints no band. A radio whose channel this command does not name is left out with a warning, not guessed. |
| CPU | `show stats ap <ip>`, newest row of the Usage table | Memory is reported in free megabytes, not percent, so it is left unavailable. |
| Uptime | `show version` (`AP uptime is ...`) | |
| Clients (MAC, network, channel, 802.11 type, signal) | `show clients`, rows whose `Access Point` is this AP | Signal is in dB (the guide labels the same figure `Signal (dB)` under `show stats client`), so it is reported as signal-to-noise and the dBm signal is unavailable. Names and addresses only with `telemetry.include_real_client_names`. |
| Client BSSID | `show client debug` (REST guide's spelling) or `show clients debug` (CLI reference's) | Whichever the AP accepts. Neither: a warning and no BSSIDs. |
| Wi-Fi networks and their bands | `show network`: enabled, active, in this AP's zone | A network is shown as broadcast on a band only once a client has been seen on it there (its BSSID is not otherwise reported), as with Mist. |

Not read: per-client traffic counters, retries and rates; per-radio traffic counters; neighbouring networks; wired port state.

## Controller-managed (`aruba-aos8`)

Source: the AOS 8 API pages on developer.arubanetworks.com; output formats from the ArubaOS 8 CLI reference (docs/SOURCES.md 35 to 37).

- The API is HTTPS on port 4343 of a Mobility Conductor, a managed device or a standalone controller.
- Login posts the user and password to `/v1/api/login` and returns a token that every later call carries; it lapses after the controller's session timeout (900 seconds by default). **A controller allows 64 sessions in total** (CLI, WebUI and API together), so the client logs out at stop. Login is the only non-GET request the client can send; logout uses GET.
- `GET /v1/configuration/showcommand?command=<show command>` returns the command's table as JSON. Every command the reader sends names the one AP (`ap-name`), so no other AP's rows are requested.

| Read | From | Notes |
|---|---|---|
| Model, uptime | `show ap active ap-name <n>`: `AP Type`, `Uptime`. An AP the controller knows but does not list as active (joining, upgrading, down) is read from its row of `show ap database` instead (`AP Type`, `Status`, `Flags`; observed 2026-12-11): the model is known, the AP is reported as not connected, with no radios | |
| Radios: band, channel, width, EIRP, clients | `show ap bss-table ap-name <n>`: `band/ht-mode/bandwidth` (ArubaOS 8.9 and later) or `phy` (earlier), `ch/EIRP/max-EIRP`, `cur-cl` | A radio that broadcasts no network has no row and is not reported. Power is EIRP (it includes antenna gain). |
| Wi-Fi networks, bands and BSSIDs | the same table: `ess`, `bss` | All BSSIDs are known at once. |
| Clients (MAC, BSSID, network, VLAN, 802.11 type, time associated) | `show ap association ap-name <n>`, rows flagged `A` (associated) | No signal figure is in this command, so client signal is unavailable. |

Not read: noise floor, utilisation, CPU and memory, client signal and traffic, client names and addresses, neighbouring networks, wired port state.

## Configuration

One `sources.devices` entry. The password is the first line of the file `credential_ref` names. An AP or controller with its factory certificate cannot be verified by name: pin it with `pinned_cert_sha256`, or give a `ca_file`. Verification is never switched off.

```yaml
sources:
  devices:
    - type: aruba-instant
      enabled: true
      base_url: "https://192.0.2.10:4343"   # the AP, or the cluster's conductor AP
      username: "monitor"
      credential_ref: "file:/run/secrets/aruba-password"
      pinned_cert_sha256: "AA:BB:...64 hex characters..."
      settings:
        ap_ip: "192.0.2.10"                  # the AP to report, as "show aps" lists it
```

```yaml
sources:
  devices:
    - type: aruba-aos8
      enabled: true
      base_url: "https://192.0.2.20:4343"   # the mobility controller
      username: "monitor"
      credential_ref: "file:/run/secrets/aruba-password"
      pinned_cert_sha256: "AA:BB:...64 hex characters..."
      settings:
        ap_name: "lab-ap-315"                # the AP's name on the controller
```

Leave `personas.ap.unifi_model` unset (or `auto`): the persona is chosen from the model the device reports. `run` starts the AP on its own when no switch is configured; `lab` takes `-with-ap -live-ap aruba-instant` (or `aruba-aos8`) beside a switch source. The poll interval is the entry's own `poll_seconds` when set (floor 10), otherwise `polling.mist_seconds`. The persona reports a placeholder address to UniFi, not the AP's (issue #3, docs/34).

A read-only account is enough for the controller reader: on a Mobility Controller 8.13.3.2 an account made with `mgmt-user <name> read-only` signed in to the API and ran the show commands (docs/11, 2026-12-11). Use one. Whether a read-only account can use the Instant REST API is not established: the documents show administrator logins.

## What UniFi shows

**UniFi shows a Wi-Fi network of the access point only if a network with exactly that name is configured on the UniFi controller.** The persona reports every network the access point broadcasts, but the controller drops a reported network (and its clients) whose name matches none of its own; the name is all that has to match. Measured on isolated controllers on 2026-12-06 and again on 2026-12-11 (docs/11). To see a network and its clients, create a network of the same name on the controller; in a read-only setup assign it to no real UniFi access point.

The wired port: neither Aruba reader reads the access point's Ethernet port, so the persona reports no wired link for it.

For any access point persona, whatever the source: **what the controller keeps of the persona's `port_table` row depends on the UniFi model, not on what is sent.** On an isolated 11.1.61 controller (docs/11, 2026-12-11, two runs) the same row, sent with `up`, `speed` and `full_duplex`, was stored for a U6-Enterprise (`U6ENT`) persona with only `media`, `poe_caps`, `port_idx` and `speed_caps` in the classic `stat/device` view, in every step and also for a long-running persona of that model, while for a U7-Pro-XG-Wall (`UAPA6BA`) persona the stored row also carried `up`, `speed` and `full_duplex`. The newer `/v2/api/site/default/device` view showed the port up with its speed for U6-Enterprise in every step. So a U6-Enterprise port row without link fields in `stat/device` is how the controller stores that model; the link is in the `uplink` (present once the persona sends its `if_table`) and in the newer view. A `port_table` with no row at all was not seen in those runs.

## Why UAP-nanoHD

Both APs are 802.11ac Wave 2 with a 2.4 GHz and a 5 GHz radio and one 1G Ethernet port (Aruba 310 Series and 300 Series data sheets, docs/SOURCES.md 38). A persona is never a newer Wi-Fi generation and never has a radio the AP lacks.

| | 2.4 GHz streams | 5 GHz streams | Ethernet |
|---|---|---|---|
| AP-315 | 2 | 4 | 1 x 1G |
| AP-305 | 2 | 3 | 1 x 1G |
| UAP-nanoHD | 2 | 4 | 1 x 1G |

The AP-315 matches on every row. The AP-305 has one 5 GHz stream fewer than the persona; UAP-AC-Pro (3 and 3 streams, two ports) was the alternative and overstates the 2.4 GHz radio and the port count instead.

The AP-503H (added 2026-12-11 on a lab record that proved out of date: the lab's units run AOS 10, so nothing in the lab can exercise this row) is Wi-Fi 6 with 2 streams on each band and three 1G Ethernet ports (Aruba 500H Series data sheet, docs/SOURCES.md, with the 310 and 300 Series sheets). Its persona is U6-Lite: Wi-Fi 6, 2 and 2 streams, one port. The two local ports are not shown. How an Instant AP prints this model's type (`503H` is assumed) is not observed; the row's aliases cover `503H` and `AP-503H`.

## Writes: not built, and why

Writes from UniFi to these access points were asked for after the read path. None is implemented. The write path's rules (AGENTS.md) need every write read back and revertible, and scoped to the one AP; for each capability, either the platform cannot scope it, or the documentation does not say how the stored value reads back, and a transport built on a guessed read-back cannot be verified or reverted. Nothing below was tried on a device.

| Capability | Instant | Controller-managed |
|---|---|---|
| LED (`LEDWriter`) | **No per-AP call.** The REST API has no LED call; the CLI's `led-off` is a configuration-mode command, and configuration is shared by the cluster. Not implementable for one AP from what is documented. | Not sourced; see "controller" below. |
| Radio channel and power (`RadioWriter`) | A per-AP call exists: `POST /rest/channel` sets a static channel and power for one AP (`iap_ip_addr`), both together. **Missing:** how the stored pair reads back (one configuration example in the CLI reference shows `a-channel 0 0` / `g-channel 0 0` under `per-ap-settings`, which suggests `0 0` is "not set", but that is not stated); whether the call accepts `0` to return a radio to automatic assignment; whether power `0` means 0 dBm or "not set". Without those, a change cannot be read back or undone. | see "controller" below |
| Radio enable/disable | `POST /rest/radio-state`, per AP. **Missing:** where a disabled radio reads back. | see "controller" below |
| Channel width | Set by the cluster's ARM configuration, not per AP. Not implementable for one AP. | see "controller" below |
| Wi-Fi networks (`WLANWriter`) | `POST /rest/ssid` creates, changes and deletes a network, and `show network <name>` reads most settings back. Two blockers: the network is **cluster configuration** (every AP of the cluster broadcasts it; one AP only when the cluster is one AP, or by also changing the AP's zone, which changes which existing zoned networks it broadcasts); and **nothing documents reading the passphrase back** (the `show network <name>` example has an empty `Passphrase` field, and running-configuration examples carry a transformed `wpa-passphrase`), so a passphrase change could not be verified and a previous passphrase could not be restored. | see "controller" below |

**Controller.** On an ArubaOS 8 controller everything an AP does comes from profiles in the controller's configuration hierarchy, assigned to an AP group or overridden for one AP by name. Three things stop a write from being scoped to the one AP: (1) a change is made at a configuration node and takes effect with `write_memory`, which the API documentation says deploys the pending changes of that node, so it would also commit whatever another administrator has pending there; (2) the per-AP override objects and their JSON are in the controller's own API reference, which was not reachable, so their shapes would be guesses; (3) the node is shared with every other AP and controller under it. No write to a controller is implemented.

What would unblock the Instant radio writer, read-only, on a lab-owned AP in Instant mode: step A0's `show running-config` shape before and after the lab owner sets and clears a static channel by hand on the AP's own CLI. That shows how the stored pair reads and what "cleared" looks like. The service's managed mode (`-ap-managed`) is also still wired to the Mist AP only (docs/25) and would need generalising.

## What is not verified

**Verified on hardware, controller-managed mode only (2026-12-11/12, docs/11, issue #12):** an AP-305 on a virtual Mobility Controller 8.13.3.2, read with a read-only account, and the UAP-nanoHD persona on an isolated UniFi Network 11.1.61. Seen: the AP while down, while up and inactive, and with one 5 GHz network; UniFi showed the radio's channel and power and the network as the controller's CLI had them. Not seen: a client (the association table stayed empty), a 2.4 GHz radio, two networks, and any AP-315.

Everything about Instant mode is unverified. In particular:

1. The exact text an Instant AP returns (column positions, blank cells, trailer lines). The parser cuts columns at the dashed ruler under the header, as the printed examples are laid out; the documents wrap long lines, so real spacing has not been seen.
2. Whether `show stats ap` names each radio's channel in the same form `show aps` prints it. If it does not, radios are left out with a warning.
3. Which spelling of the client debug command an Instant AP accepts, and that its `BSSID` column is the client's BSSID.
4. ~~That the controller's rows are one object per AP or BSS keyed by column name.~~ Observed 2026-12-12 for `show ap database`, `show ap active` and `show ap bss-table`: one object per row keyed by column name, with the documented column names; an unused radio's cell is `null`. A row of `show ap association` is still unobserved. The envelope itself was observed on a Mobility Controller 8.13.3.2 with no access points (docs/11, 2026-12-11): the table's title with a list, `_meta`, and a `_data` key the documentation does not show; an empty table is an empty list; a command naming an AP that does not exist answers an empty table, not an error.
5. That the AP type is printed as the bare number on both systems. Observed on the controller for an AP-305 (`305`); not for an AP-315, and not on Instant.
6. ~~That a controller adopts the UAP-nanoHD persona.~~ Adopted on UniFi Network 11.1.61 for the AP-305 (2026-12-11).
7. Behaviour against a real session timeout or the controller's session limit. (Observed on the controller: the session timeout is 900 seconds as documented, and a wrong password is HTTP 401. Whether a logged-out API session can be seen on the controller at all is not established.)

## Hardware checklist

A second request, `agent-inbox/closed/2026-12-11-aruba-aos8-vmc-read-test.md`, tested the controller reader against a virtual Mobility Controller with no access points and passed (docs/11, 2026-12-11). A request prepared for when the lab can do it, `agent-inbox/open/2026-12-11-aruba-aos8-spare-ap-populated-read.md`, joins one spare lab AP that the lab coordinator names to such a controller for populated tables; provisioning the AP and putting it back are the lab's own acts, not the project's. HPE's AOS-8 "Access Point Platforms" table lists AP-304/305 and AP-314/315 up to 8.13.3.x (docs/SOURCES.md), so an 8.13 controller should take either. Two things to know before doing that again: the factory image starts zero-touch provisioning by itself and tries to reach Aruba Activate, so keep its network port disconnected until the first-boot dialog (`full-setup`, role `standalone`) is finished; and the address the dialog sets is on VLAN 1, port GE0/0/0, which is where 4343 answers. A fresh controller of that release has an AP licence limit of zero and no evaluation allowance of its own; and an account saved with `write memory` was lost when the node was stopped ten seconds later, so wait and check `show mgmt-user` after a restart (docs/11, 2026-12-11).

The request for an Instant-mode AP the lab names, with the changes the AP may need first, is `agent-inbox/open/2026-12-09-aruba-instant-ap305-read-test.md` (first written for one AP-305, rewritten on 2026-12-11; not started). HPE's Instant user guide and REST API guide say a factory-default Instant AP signs in as `admin` with its serial number as the password (Instant 8.5 and later), may ask for a country code, and has the REST API off. On the lab's AP-305 on 2026-12-09 the serial number and the older default were both refused, for a reason never found (docs/11); the rest is not observed. A model without a row in `mapping/ap-mapping.csv` is refused at start: add its row from its data sheet before the run.

Read-only. Stop conditions: the UniFi controller is not the isolated one; any write-shaped request in the device's own log; a burst of 4xx or 5xx; an identifier about to reach Git.

Build from the integration branch, not main, and record the version in the report:

```sh
git fetch origin && git checkout origin/next
go build -ldflags "-X main.version=0.3.0-alpha.1+$(git rev-parse --short HEAD)" -o controller-sidecar ./cmd/controller-sidecar
./controller-sidecar version        # expected: controller-sidecar 0.3.0-alpha.1+<short sha>
```

Before starting, the operator records (identifiers removed): model, mode, software version, and for Instant whether `allow-rest-api` was already on.

| # | Step | Expected | Result |
|---|---|---|---|
| A0 | `controller-sidecar probe-shape -config <cfg> -ack-read-only-access -aruba "<commands>"`: for Instant `show aps,show stats ap,show clients,show client debug,show clients debug,show network,show version,show running-config`; for a controller `show ap active ap-name <n>,show ap bss-table ap-name <n>,show ap association ap-name <n>` (also allowed: `show ap database`, `show ap radio-summary`, `show version`) | Prints table titles, column names, row counts and configuration keywords, never a value, so the output can be pasted whole. It settles items 1 to 5 of "What is not verified" and the questions under "Writes" | not run |
| A1 | `controller-sidecar run -config <cfg> -state-dir <new dir> -ap-ip 192.0.2.50 -metrics-addr off -ack-isolated-controller -ack-read-only-access` with the entry above and no switch source (`lab` needs a switch; an access point on its own is `run`) | Start-up logs `AP persona chosen from the hardware (<type> reports AP-<model>, bands [...])` and names UAP-nanoHD | not run |
| A2 | Adopt the new device in the isolated controller | It adopts and stays connected; the log shows no poll failure | not run |
| A3 | Compare the controller's radios with the AP's own CLI (`show aps` / `show ap bss-table`) | Same channel and width per band | not run |
| A4 | Associate one test client to a test network on each band | The client appears under the persona on the right band and network within two polls; its network shows as broadcast | not run |
| A5 | Read the log for `ap render warning` and `poll failed` lines | None, or the exact text | not run |
| A6 | Stop the service; on the device list sessions | No session of the sidecar's user remains | not run |

Report each row as PASS, FAIL (exact error text, no secrets) or not observed, with the commit and the model, mode and version tested. A result on one model or mode is evidence for that model and mode only.
