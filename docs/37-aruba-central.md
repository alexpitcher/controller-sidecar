# HPE Aruba Networking Central: research and the connector design

**Status: built from HPE's public developer documentation, and corrected once from a read-only first contact with new Central (2026-12-11, the lab tester; see "First contact"): the access point reader read one online and one offline AP, with no client on either. The client fields, the switch reader, Classic Central and every write are still documentation only. No write has been sent.** Every statement about a response is a statement about HPE's published API reference (the OpenAPI definitions on its developer site, read on 2026-12-11), not about what a Central account returns. Sources are entries 59 to 66 of [SOURCES.md](SOURCES.md). Where a statement is this project's inference rather than HPE's text, it says "inference" or "assumption".

Why: the maintainer asked for it on 2026-12-11 ("maybe we can build central integration too? plenty of sites and playground available for that"). Reads first; writes to one named access point were allowed by him the same day, inside the repository's write rules (see "Writes").

## There are two Centrals, with two APIs

HPE runs two generations of the product, and an account's API credentials work with one of them only (HPE: "Tokens for Central will not work with Classic Central, and vice versa").

| | Classic Central | (new) HPE Aruba Networking Central |
|---|---|---|
| HPE's name in the documentation | "Classic Central" | "Central", "New Central" |
| API host | The "API gateway" of the account's cluster, for example `https://eu-apigw.central.arubanetworks.com` | The cluster's API host, for example `https://de1.api.central.arubanetworks.com`; the UK cluster is `gb1.api.central.arubanetworks.com` |
| Credential | An API gateway application (client id, client secret) and a pair of tokens: an access token (2 hours) and a refresh token | A GreenLake "personal API client" (client id, client secret); no refresh token |
| Getting an access token | From the web interface, or the three-step OAuth flow for a user who does not sign in through SSO; afterwards `POST /oauth2/token` with `grant_type=refresh_token` | `POST https://sso.common.cloud.hpe.com/as/token.oauth2` with `grant_type=client_credentials` |
| Monitoring paths | `/monitoring/v1/...`, `/monitoring/v2/...` | `/network-monitoring/v1/...` (HPE's guides still show `v1alpha1` for some; the reference pages read for this document are `v1`) |
| Configuration paths | `/configuration/...` (groups, per-AP settings) | `/network-config/v1alpha1/...` (profiles at a scope; HPE marks these alpha) |
| Rate limit | A **daily quota per account** (5000 calls by default) and 7 calls a second | 10 calls a second for the whole account; no daily quota is documented |

The connector, `internal/central`, speaks both. The operator says which with `settings.api: classic` or `settings.api: new`; there is no default, because a credential for one is refused by the other and the connector must not try both with a secret.

**Which one a workspace uses has to be read from it.** (The lab reported on 2026-12-11, from its own read of its workspace and not seen by this project, that its cluster is a hybrid: both APIs answer for the same workspace, and the access points this work is aimed at are configured by new Central. HPE's host table lists that cluster as `internal.api.central.arubanetworks.com`.) The first step of the lab request is to find out, read-only, in the Central web interface: new Central shows an "API Gateway" tile whose "REST API" tab gives a base URL of the `*.api.central.arubanetworks.com` form; Classic Central has "Organization > Platform Integration > API Gateway" and a base URL of the `*apigw*.central.arubanetworks.com` form. An AP-635 that carries a "Central NAC" network suggests new Central (inference: Central NAC is a feature of the new product), but an account can have both.

## Authentication and tokens

### New Central (documented)

- A client id and client secret are created in the GreenLake workspace ("Manage Workspace > Personal API clients"), with the Central instance chosen as the service. HPE: "The token you generate will have the same rights and permissions as your user role for the Central app."
- The token request is `POST https://sso.common.cloud.hpe.com/as/token.oauth2`, form-encoded, `grant_type=client_credentials&client_id=...&client_secret=...`. The reply is `{"access_token": ..., "token_type": "Bearer", "expires_in": 7199}`.
- A credential scoped to the GreenLake platform instead uses `https://global.api.greenlake.hpe.com/authorization/v2/oauth2/<workspace id>/token` and its token lasts 15 minutes. The connector supports this with `settings.glp_workspace_id`.
- "There is no automatic token renewal or refresh mechanism": when the token nears its end the connector asks for a new one with the same client credentials. Nothing needs to be stored between runs.
- Requests carry `Authorization: Bearer <token>`.

### Classic Central (documented)

- Access tokens last 2 hours; refresh tokens last 15 days and are **single use**: a refresh returns a new access token and a new refresh token, and "refresh_token should be used for next token refresh". HPE also notes that a refresh token unused for 15 days is removed, and that a new token (as opposed to a refresh) can be made only once per 30 minutes per client id.
- The refresh request is `POST <api gateway>/oauth2/token?client_id=...&client_secret=...&grant_type=refresh_token&refresh_token=...`. HPE documents the four values as **query parameters**. That puts three secrets in a URL, so the connector never puts that URL in an error or a log (see "Secrets").
- The connector does not implement the three-step user login (`/oauth2/authorize/central/api/login` with a user's name and password): it would need a person's password, it does not work for SSO users, and HPE rate-limits it. The operator creates the token in the web interface ("API Gateway > My Apps & Tokens", "Download Token") and gives the connector the refresh token once.

### The rotated refresh token (Classic Central): design

Losing a rotated refresh token locks the service out until a person makes a new token, so:

1. The operator supplies the first refresh token in a file (`settings.refresh_token_ref: file:...`) and names a state file (`settings.token_state_file`, in the service's state directory).
2. On every refresh the new pair is **written to the state file before the new access token is used for anything**: to a temporary file in the same directory created with mode 0600, synced, renamed over the state file, and the directory synced. A crash before the rename leaves the old file whole; a crash after it leaves the new one.
3. The state file records a SHA-256 of the seed token it descends from. If the operator puts a different token in the seed file (a new token made by hand), the seed wins; otherwise the state file wins over the seed, because the seed has been used up.
4. One process has one token store per state file, behind a lock, so the AP reader and the switch reader of the same account never refresh at the same time. Before refreshing, the store re-reads the state file: if another process has already rotated the token, it takes that pair instead of spending a dead token.
5. If the state file cannot be written, the new pair is kept in memory (throwing it away would lose access at once), every poll logs that the token is not saved, without the token, and the health of the source stays as it is. A restart in that state needs a new token from the web interface. This is the one failure the design cannot remove: Central has already invalidated the old token when it answers.
6. The window that remains: the process dies between Central's reply and the rename. The same remedy applies.
7. A 401 on a monitoring call triggers one refresh and one retry, never a loop.

The state file holds secrets; it is 0600, lives in the 0700 state directory, and is not part of a support bundle (the bundle takes named files only, and the leak test covers a run of this connector).

## Rate limits, and the request budget

### Classic Central (documented)

- A daily quota per **account** (all applications and tokens together): 5000 calls by default, more for large accounts (30 calls per Foundation device, 90 per Advanced device, once that sum exceeds 5000). It resets at midnight GMT.
- 7 calls a second per account; HTTP 429 when exceeded.
- Every reply carries `X-RateLimit-Limit-Day`, `X-RateLimit-Remaining-Day`, `X-RateLimit-Limit-Second`, `X-RateLimit-Remaining-Second`.

The lab's workspace is shared, so the connector must leave most of the quota to other people:

- A client-side budget per UTC day, `settings.daily_budget`, default **1500**, refused above 5000. When it is used up, `Fetch` fails with a budget error until midnight GMT and the snapshot ages, as with the Mist connector's hourly budget.
- The connector also reads `X-RateLimit-Remaining-Day` from every reply. When the account has less than `settings.daily_reserve` calls left (default **500**), it stops, even if its own budget is not used up: the remaining calls belong to whoever else uses the account.
- Requests are spaced at least 250 ms apart (4 a second at most).
- The cost of one poll of an access point is 2 calls (AP details, wireless clients; one more per further 1000 clients), plus the BSSID list once every 10 minutes. One poll of a switch is 2 calls (details, ports), 3 for a CX switch (PoE), plus its LLDP neighbours once every 5 minutes. With `poll_seconds: 120` an AP costs about 1600 calls a day, which is over the default budget: **set `poll_seconds: 180` or more for Classic Central** (about 1100 a day). The service's default poll interval of some tens of seconds would exhaust any budget by mid-morning; the connector cannot see the poll interval (it belongs to the service), so this is the operator's to set; when the budget runs out the source is reported as failing with the reason, not as a device that is down.

### New Central (documented, and what was observed instead)

- HPE: "10 APIs per second across Central account", shared by every credential of the account; HTTP 429 when exceeded. No daily quota is documented.
- **FAIL against that, observed 2026-12-11 (docs/11):** the first service run read four paths of one access point (details, radios, BSSIDs, clients) every 60 seconds and was refused with HTTP 429 and `Retry-After` of 30 minutes after about sixteen polls (some 75 requests, under 5 a minute). The connector's first defaults (a 1200 an hour budget, a poll every 60 seconds) were built on the documented figure and were wrong.
- **Second-hand, from the lab (its own tools and records; not seen by this project):** no other tool using the same API client was refused during that half hour, so the limit fell on the paths the service read, not on the client as a whole; the lab reads the same access point monitoring paths once every 1800 seconds and the client list every 180 seconds without refusal, and saw the same kind of refusal once before. That the limit is per path is the lab's inference. **The threshold and its window are not known.**
- **Second-hand, from the lab after the second run:** HPE publishes no figure for this. The lab's own exporter was once refused in the same way, and the refusal carried the same headers a good reply carries (`X-RateLimit-Limit: 10`, `Remaining: 9`, `Reset: 1`) plus `Retry-After: 1800`: the refusal comes per path, after a path has been read at short intervals, and **no header shows it coming**. So the connector cannot back off before a refusal; it can only read rarely and stop when refused.
- **The lab's standing terms for its shared API client** (until a dedicated one exists; a lab rule, recorded here because the defaults are built to it): a build that honours `Retry-After`; an access point's paths no more often than once per 30 minutes; at most 20 requests an hour; on any 429 or 503 stop for the day and give the lab the reply's headers; a line to the lab before and after a run.
- **Defaults now, set to what is known to work rather than to what is documented:** a poll **every 30 minutes** when the device's entry sets no `poll_seconds`, and never more often than every five minutes. One poll of an access point is **3 requests** (AP details, radios, clients) and a fourth (the BSSID list) once an hour; one poll of a switch is 3 (details, interfaces, PoE). The connector's own budget, `settings.hourly_budget`, defaults to **20** an hour (the ceiling the lab set for its client); requests are 250 ms apart. A 60 minute run sends 9 to 13 requests: a token, the model, a first poll of 4, a poll of 3 at 30 minutes, and at most one more poll of 4. The service logs the interval and the cost of a poll at start, and the count at the first request made ten minutes or more after the last count.
- **What that means for what UniFi shows.** Radios, channels, networks and the client list are as old as the last poll: up to 30 minutes. A client that joins is not shown for up to 30 minutes and one that leaves is shown for as long. The persona stays connected between polls and its data is marked stale only when a poll is overdue. Everything is read at the one interval: a faster client list (the lab's own tool reads it every 180 seconds) would be 20 requests an hour by itself, the whole ceiling, so it is not built. Central is therefore a slow source; an access point that can be read directly is not.
- **A refusal is a hold, and the hold is global.** After HTTP 429, or 503 with `Retry-After`, nothing is sent by that client to any path until the time Central named has passed (`Retry-After` in seconds or as a date): not by either reader, not a token request, and not by a restarted service, because the hold is written to `central-hold.json` in the state directory (a time and a count; `settings.hold_file` for a command run without a state directory). The limit may be per path; holding only the refused path would be enough if that were known, and holding everything is the safe choice while it is not. With no `Retry-After` the wait is 15 minutes and doubles with each refusal in a row, to 4 hours. The log says once why and until when, and lists the refusal's reply headers (every name; a value unless the header could identify the account or the request); polls fail with the time left. The first service run did none of this: it asked again 57 seconds after being told 30 minutes. That was a defect.
- Rate-limit headers in ordinary replies are logged when they first appear, so a run can show what the limit is.
- **Use an API client of its own** where one can be had. The service says at start, and `doctor` warns, that a limit may be shared with whatever else uses the client.
- A writing client (the held write test) has a budget of 200 an hour, so that a write with its read-backs and its restore is not cut off half way; it obeys a hold like any other, which means a restore can be delayed by a refusal: one more reason the write test waits.

## Regional base URLs

Both lists are HPE's tables. The connector accepts `https` only, and only a host under `central.arubanetworks.com` or `central.arubanetworks.com.cn` (every documented host of both generations is under one of the two); a token is never sent anywhere else. Redirects are not followed.

Classic (API gateway): `app1-apigw` (US-1), `apigw-prod2` (US-2), `apigw-us-east-1`, `apigw-uswest4`, `apigw-uswest5`, `eu-apigw` (EU-1), `apigw-eucentral2`, `apigw-eucentral3`, `apigw-ca`, `api-ap` (APAC-1), `apigw-apaceast`, `apigw-apacsouth`, `apigw-uaenorth1`, each `.central.arubanetworks.com`, and `apigw.central.arubanetworks.com.cn`.

New: `de1` (EU-1), `de2`, `de3`, `gb1` (UK), `us1`, `us2`, `us4`, `us5`, `us6`, `ca1`, `in1`, `jp1`, `au1`, `ae1`, each `.api.central.arubanetworks.com`, and `cn1.api.central.arubanetworks.com.cn`.

## Pagination

- Classic: `limit` (default 100, maximum 1000) and `offset`; lists return `count` and, when `calculate_total=true` is sent, `total`. The connector asks for 1000 and reads on while a page is full, to a fixed ceiling of 10 pages.
- New: `limit` (maximum 1000) and a cursor, `next`, returned in the reply (`null` at the end); the switch lists use `offset` instead. Same ceiling.
- A list cut off by the ceiling adds a warning to the snapshot; it is not presented as complete.

## What the neutral model needs, and where it comes from

### Access point, new Central

| Model field | Endpoint and field | Notes |
|---|---|---|
| Model, name, address, connected, uptime, CPU, memory | `GET /network-monitoring/v1/aps/{serial}`: `model`, `deviceName`, `ipv4`, `status` (`ONLINE`/`OFFLINE`), `uptimeInMillis`, `apStats.cpuUtilization`, `apStats.memoryUtilization` | One call. `apStats` is documented as an object and was observed as a list of objects. |
| Radio band, channel, width, power, noise floor, utilisation, clients | `GET /network-monitoring/v1/aps/{serial}/radios`: `band` ("2.4 GHz"), `channel`, `bandwidth` ("20 MHz"), `power` (dBm), `noiseFloor`, `channelUtilization`, `txUtilization`, `rxUtilization`, `nonWifiInterference`, `clientCount`, `macAddress`, `status` | Numbers are documented as strings. A radio whose band is not one of the three is left out with a warning. |
| Wired ports | AP details, `ports[]`: `name`, `status`, `speed`, `duplex` | HPE documents the speed as text ("5 Gbps"); Central sent a bare number, read as Mb/s (see "First contact"). "Auto" duplex is unavailable, not full. |
| Wi-Fi networks and their bands | AP details, `wlans[]`: `wlanName`, `band` ("2.4 GHz, 5 GHz"), `status` | HPE describes `wlanName` as "SSID name". **Assumption:** it is the network name clients see, not only a profile name. |
| BSSIDs | `GET /network-monitoring/v1/bssids?filter=serialNumber eq '<serial>'`: `bssid`, `wlanName`, `radioMacAddress` | The band of a BSSID is the band of the radio with that MAC. |
| Clients | `GET /network-monitoring/v1/clients?serial-number=<serial>&filter=clientConnectionType eq 'Wireless'`: `macAddress`, `wlanName`, `bssid`, `wirelessBand`, `wirelessChannel`, `snr`, `vlanId`, `connectedAt`, `phyType`; `hostName`, `ipv4` only when the operator opts in | Only connected clients are listed (HPE: the default filter is `status eq 'Connected'`). |
| **Not available** | Client signal in dBm, client data rates, client byte and packet counters, radio byte counters | The documented client list has SNR but no RSSI, no rates and no counters. They stay unavailable; signal is not computed from SNR and noise floor. |

**UniFi shows a Wi-Fi network of the access point only if a network with exactly that name is configured on the UniFi controller.** The persona reports every network the access point broadcasts, but the controller drops a reported network (and its clients) whose name matches none of its own; the name is all that has to match. Measured on isolated controllers on 2026-12-06 and again on 2026-12-11 (docs/11). To see a network and its clients, create a network of the same name on the controller; in a read-only setup assign it to no real UniFi access point. In the service run of 2026-12-11 the controller showed no network for this reason, as far as can be told (it held no network of that name), and no wired link because an access point persona on its own sent no `if_table`; it now sends one (docs/11).

### Access point, Classic Central

| Model field | Endpoint and field | Notes |
|---|---|---|
| Model, name, address, connected, uptime, CPU, memory | `GET /monitoring/v1/aps/{serial}`: `model`, `name`, `ip_address`, `status` (`Up`/`Down`), `uptime` (seconds), `cpu_utilization`, `mem_total`, `mem_free` | Memory percent is computed from the two. |
| Radios | Same reply, `radios[]`: `index`, `macaddr`, `status`, `channel`, `tx_power`, `noise_floor`, `utilization`, `radio_name`, `radio_type`, `band` | `band` is an undocumented integer and is **not used**. The band is read from `radio_name` or `radio_type` when it names one ("RADIO 2.4 GHz", "5.0 Ghz", both from HPE's examples); a radio that names none is left out with a warning. `channel` is printed the ArubaOS way ("33e" in HPE's example); the width legend (`+`/`-` 40 MHz, `E` 80, `S` 160) is the ArubaOS 8 one and applying it here is an **assumption**. `tx_power` has no documented unit: it is taken as dBm only when it is between 0 and 40 (**assumption**). `noise_floor` is documented without a sign; a positive value is taken as that many dB below zero (**inference** from the RF summary's "noise floor in negative"). |
| Wired ports | `ethernets[]`: `name`, `operational_state`, `link_speed`, `duplex_mode` | |
| Networks and BSSIDs | `GET /monitoring/v2/bssids?serial=<serial>`: `aps[].radio_bssids[]` with `index` and `bssids[]` of `essid` and `macaddr` | A network's band is the band of the radio with that index. Read once every 10 minutes. |
| Clients | `GET /monitoring/v1/clients/wireless?serial=<serial>`: `macaddr`, `network` (the ESSID), `radio_mac`, `signal_db`, `snr`, `vlan`, `connection`; `name`, `ip_address` only when the operator opts in | Band and BSSID come from the radio and the BSSID list. `signal_db` is used as dBm only when negative (HPE's example is a positive number, with no unit). `speed` is one number with no direction and is not used as a rate; `usage` is a five-minute total, not a counter, and is not used. |
| **Not available** | Channel width when the channel carries no suffix, client rates and counters | |

### Switch

| Model field | New Central | Classic Central |
|---|---|---|
| Name, MAC, uptime, CPU, memory, PoE budget, connected | `GET /network-monitoring/v1/switches/{serial}`: `deviceName`, `macAddress`, `uptimeInMillis`, `status`, `switchTrends.cpuUtilization`, `.memoryUtilization`, `.poeAvailable` | `GET /monitoring/v1/switches/{serial}`: `name`, `macaddr`, `status`, `cpu_utilization`, `mem_total`, `mem_free`; `switch_type` chooses the CX or the ArubaOS-Switch paths. `uptime` has no documented unit for a switch and is not used |
| Ports: admin state, link, speed, duplex, description, VLAN mode, native and tagged VLANs, LAG | `.../switches/{serial}/interfaces`: `name`, `adminStatus`, `operStatus`, `speed` (Mb/s), `duplex`, `description`, `vlanMode`, `nativeVlan`, `allowedVlanIds`, `lag`, `connector` | `/monitoring/v1/cx_switches/{serial}/ports` or `/monitoring/v1/switches/{serial}/ports`: `port_number`, `admin_state`, `oper_state`, `speed`, `duplex_mode`, `vlan_mode`, `native_vlan` or `vlan`, `allowed_vlan`. `in_errors` and `out_errors` are not used: HPE does not say whether they are totals or counts over a period |
| The port layout | The same list: an interface with a `connector` is a physical port; `RJ45` is an access port, anything else an uplink cage. **Inference**: the reference does not say which rows are physical. | The same list: a row whose `type` is `Ethernet`-like and which is not `internal`; an uplink cage is a row whose `phy_type` or `sub_type` names SFP. **Inference.** |
| PoE power drawn | `.../switches/{serial}/interface-poe`: `powerDrawnInWatts` by interface | CX: `/monitoring/v1/cx_switches/{serial}/poe_details`: `power_drawn_in_watts`, `port_voltage_in_volts`, `amperage_drawn_in_milliamps`, `power_class`. ArubaOS-Switch: not read (the port's `power_consumption` has no documented unit). |
| LLDP neighbours | **Not reported**: the interface list names a neighbour and its port but no chassis id. | CX: `/monitoring/v1/cx_switches/{serial}/neighbors`: `chassis_id`, `port`, `remote_port`, `name`, `ip`. ArubaOS-Switch: not read. |
| **Not available** | Byte and packet counters (the documented port objects have usage rates and trends, no counters), the MAC table (Central lists wired clients, which is not the switch's table), link speeds a port supports | The same. |

A switch read through Central is therefore thinner than one read directly (AOS-CX REST, ArubaOS-Switch REST): no counters and no MAC table. The switch reader is built because the documented API supports the port list well; it is second-best to the direct connectors and the document says so.

## The AP-635

HPE's data sheet for the 630 series (not fetched on the day: HPE's site refuses automated reads; figures as commonly published): tri-band Wi-Fi 6E, 2x2 on each of 2.4, 5 and 6 GHz, two 100/1000/2500 Ethernet ports, 802.3at/bt power. The pairing rule (a persona is never a newer Wi-Fi generation than the real AP and never has a radio the AP lacks) leaves the UniFi **U6 Enterprise** (`U6ENT`: Wi-Fi 6E, tri-band, one 2.5G port): same generation, same three bands; it shows 4 streams on 5 and 6 GHz where the AP has 2 and one Ethernet port where the AP has two, both recorded as shortfalls in the row. The row is unverified until an AP-635 is adopted on an isolated controller.

## Secrets

- Client id, client secret, refresh token and access token come from `file:` references and from the token state file. None is ever placed in an error, a log line, a snapshot or a fixture.
- Transport errors are stripped of their URL before they are returned (the Classic refresh URL carries secrets; Go's `url.Error` prints the URL).
- A reply that cannot be parsed is reported by its HTTP status and length only, never quoted: a token reply is such a reply.
- `TestSecretsNeverLeaveTheClient` in `internal/central` runs reads, refreshes, failures and a rotated token and searches every error, snapshot and log line for each secret.

## Writes

**Built for new Central only, for one named access point, and unverified. No write request has been sent to Central, and none is planned until an access point that serves nobody is online** (the lab's two free access points have been down since 7 December). The maintainer allowed writes on 2026-12-11; the repository's rules still bound them (AGENTS.md "Write access"), and the lab owner's terms are: one named AP's radio settings and LED, put back afterwards; Wi-Fi networks only with the test prefix, created and removed by the project; never an existing network, never anything at group, site or global scope.

### How Central scopes configuration, and what that means

New Central (documented): configuration is made of **profiles** that sit either in a shared library or **locally at a scope**. The scopes are Global, Site Collection, Site, Device Group and **Device**. A local profile is created by adding three query parameters to the profile's request: `object-type=LOCAL`, `scope-id=<the scope's id>`, `device-function=<persona, for example CAMPUS_AP>`. HPE: "If the `object_type` parameter is missing in the API request, the profile will default to being created and stored at the Library Level", and a local profile at a scope applies to "all scopes that inherit from the scope".

So in new Central a per-device override exists and is expressed as a local profile whose `scope-id` is the **device's own scope id** (`scopeId` in `GET /network-monitoring/v1/device-inventory`). Everything the connector writes is such a profile, **under a name of its own** (`sidecar-...` for radio and system profiles, the test prefix for a network), created with `POST` and removed with `DELETE`: it never sends a request that could replace or delete a profile somebody else made. Its transport refuses, before sending, any write request that is not one of those two methods on one of the three profile kinds, that does not carry exactly `object-type=LOCAL`, the one device's scope id and `device-function=CAMPUS_AP` in its query, or whose profile name lacks the project's prefix: a request without the three parameters would create a library profile, and one with another scope id would reach other devices.

| Capability | New Central | Classic Central |
|---|---|---|
| LED | `ap-system` profile, field `led` (boolean), local at the device scope: `POST /network-config/v1alpha1/ap-system/{name}?object-type=LOCAL&scope-id=<device>&device-function=CAMPUS_AP`; removed with `DELETE` and the same query. **Built.** | The LED setting is part of the group (or swarm) configuration: **group only, refused.** The per-device `blink_led_on`/`blink_led_off` action exists but is an action, not a setting, and is not built. |
| Radio channel and power | `radios` profile, `device[]` entries of `radio-type` (`RADIO_2DOT4G`, `RADIO_5G`, `RADIO_6G`), `channel-for-...` (`CHAN_36`), `power`: a static channel and power, local at the device scope. **Built**: channel on 2.4 and 5 GHz, power on all three. A static 6 GHz channel is refused (Central's values for it carry a width, `CHAN_37_6GHZ_20MHz`). Disabling a radio is refused: it can raise an alert that reaches people. | `POST /configuration/v2/ap_settings/{serial}` has `achannel`, `atxpower`, `gchannel`, `gtxpower` per AP. Per device, but **not built** in this pass: the documented GET does not return those four fields, so a value could not be read back or restored. |
| Radio channel width | Only as `max-channel-bandwidth`/`min-channel-bandwidth` inside the radio profile's ARM settings, not as a static per-radio value: **refused** (`ErrUnsupported`). | Not in the per-AP settings: **group only, refused.** |
| Wi-Fi network | `wlan-ssids` profile (`essid`, `opmode`, `rf-band`, `vlan-...`, `forward-mode`, `enable`), local at the device scope. **Built** for networks whose name has the project's test prefix and which the service created. | `/configuration/full_wlan/{group or swarm guid or serial of a 10.x AP}/{name}`: documented as accepting an AP's serial number. **Not built.** |

What a Central write path refuses, and always will:

- Any existing Wi-Fi network: one the service did not create, or one without the test prefix. In Central these are the group-, site- or library-level networks, the Central NAC network on the lab's AP-635 included. The WLAN writer can only name a profile at the device's scope that carries the prefix; the guard (`internal/writeguard`) owns the ownership record.
- Any library (shared) profile and any profile at a scope other than the one device. A library profile is the equivalent of an organisation template.
- Firmware, reboot, factory reset, the device's group or site assignment, its uplink, anything on a switch.
- Anything that needs a setting which exists only at group level (Classic LED, channel width in both generations).

### How a write is made, and what guards it

- **Two client objects.** A reader's client has no write ability and cannot be given any: its transport admits GET and the one token request (`TestOnlyTheTokenRequestMayBePosted`). The writers are built on a second client that carries a `WriteScope`: one device's scope id and the name prefixes. That client's transport admits, besides the above, only `POST` and `DELETE` of `/network-config/v1alpha1/{radios|ap-system|wlan-ssids}/{name}` with exactly `object-type=LOCAL`, that `scope-id` and `device-function=CAMPUS_AP`, and a name with the project's prefix (`TestWritesOutsideTheScopeAreRefusedBeforeAnythingIsSent`).
- **Configuration alone cannot turn a reader into a writer.** The writers need `settings.write_serial`, equal to `settings.serial`. An entry for an access point that is only to be read does not have it, and `ap-write`/`wlan-write` refuse it before asking Central anything. The scope id is read from Central's inventory and must be the one row of an access point with that serial number.
- **A change is a `POST`; a change to a profile that exists is a `DELETE` then a `POST`; a restore is a `DELETE` (and a `POST` of the saved body when there was one).** No `PUT` or `PATCH` is ever sent, so nothing that exists under another name can be modified.
- The guard (`internal/writeguard`) does the rest as for every vendor: dry run, audit record before the write, backup, read-back, revert.

Commands (the same as for a Mist access point, with `-type central-ap`):

```sh
controller-sidecar ap-write   -config f -ack-write-access -type central-ap -set led=off            # dry run: prints PLAN lines
controller-sidecar ap-write   -config f -ack-write-access -type central-ap -set radio=5:channel=44
controller-sidecar wlan-write -config f -ack-write-access -type central-ap -ssid hpen-test-x -action create -vlan 3900 -band 5
# with -apply -revert-after 2m: writes, verifies by read-back, holds, puts back, prints "PUT BACK, read back: ..."
```

A dry run prints one `PLAN:` line per request it would send, for example:

```
PLAN: POST /network-config/v1alpha1/ap-system/sidecar-led?device-function=CAMPUS_AP&object-type=LOCAL&scope-id=<the device's scope id> | object: the access point's own (device-scope) ap-system profile "sidecar-led" | before: no device-scope LED profile of this project (the access point's LED is whatever it inherits) | after: {"led": false} | put back: DELETE the same path and query; read back that it is gone
```

### The write test, when a free access point is online (held; not sent to the lab)

Target: an access point that serves nobody and carries no network (the lab's AP-615 pair), never one that serves people. Before anything: someone reads, in the Central web interface, whether an alert on that site e-mails or messages anyone, and which; nothing below takes a radio down, reboots the AP or takes it offline, but a channel change above a threshold is an alert type the lab has enabled.

1. `probe-ap` of the target: it is online, its radios are up, it carries no network.
2. **A complete non-applying pass**: each of the three commands above without `-apply`. Expected: `DRY RUN`, the `PLAN:` lines, no request other than GET and the token request. The lines go to the lab coordinator with the AP's name, serial and site.
3. LED: `-set led=off -apply -revert-after 2m`. Write: `POST .../ap-system/sidecar-led` body `{"name":"sidecar-led","led":false}`. Put back: `DELETE` the same path and query. Expected: `APPLIED and verified by read-back`, the AP's LED goes dark within a few minutes (someone looks), then `PUT BACK, read back: ... now: no device-scope LED profile of this project`, and the LED comes back. Between the two, read the AP's effective configuration in the web interface: does it still have its time zone and other system settings (the open question of how a second profile combines with the inherited one).
4. Radio: `-set radio=24:power=9 -apply -revert-after 2m` (power first: it disconnects nobody on an AP with no clients). Write: `POST .../radios/sidecar-radio` body `{"name":"sidecar-radio","device":[{"radio-type":"RADIO_2DOT4G","power":"9"}]}`. Put back: `DELETE`. Then `-set radio=5:channel=44` the same way: body `{"name":"sidecar-radio","device":[{"radio-type":"RADIO_5G","channel-for-5GHz":"CHAN_44"}]}`. Expected: `probe-ap` during the hold shows the new power or channel; after the put-back the earlier one.
5. Network: `wlan-write ... -ssid hpen-test-central -action create -vlan 3900 -band 5 -apply -revert-after 2m`. Write: `POST .../wlan-ssids/hpen-test-central` with a hidden, open network on VLAN 3900, 5 GHz, bridge mode. Put back: `DELETE`. Expected: `probe-ap` during the hold shows one network; none after.
6. Afterwards: the audit logs, and one line that the AP's device scope holds no profile named `sidecar-...` or `hpen-test-...` (the web interface, or `probe-ap` plus the three dry runs showing "before: no ...").

Stop: any `FAILED`, any `REVERT FAILED` (then remove the named profile by hand in the web interface at the AP's own scope; the name is in the PLAN line), HTTP 400 on the first write (Central does not accept the profile at device scope: that is the finding, nothing changed), any alert raised, the AP going offline.

### AOS-10 access points

An access point on AOS-10 is managed only through Central: it has no local web interface or REST API of its own (the direct connectors in `internal/aruba` are for ArubaOS 8 and do not apply), so Central is the only place it can be read or changed. In Classic Central its configuration is its **group's** configuration, with a small set of per-AP settings on top (`/configuration/v2/ap_settings/{serial}`: name, address, zone, static channel and power, radio disable) and, for AOS-10, WLAN paths that accept the AP's serial number; in new Central it is the profiles its scopes give it, with the device scope last. A group-level write reaches every device of the group; the connector has none. If a group-level write were ever wanted (a group that holds only the test AP), the devices of the group would have to be listed from Central first and named in the plan; that is not built.

### What is not known about these writes (all of it unverified)

- Whether Central accepts each of these three profile kinds at **device** scope. HPE's guide names the Device scope and gives device examples ("uplink ports or SVIs"), not these profiles. If Central refuses, the write fails and nothing has changed.
- **How a local profile combines with what the device inherits.** HPE documents an *override* (a local profile saved over an inherited one of the same name "essentially replaces the existing profile at that scope level") and says deleting it reinstates the inherited one. The connector does not override: it adds a profile under its own name holding only the one static value (a `device[]` entry for one radio, or `led`). Whether Central then merges it with the inherited profile of another name, prefers it, or refuses two profiles of a kind at one scope is not documented. The lab test reads the device's effective configuration (`effective=true`) before, during and after to find out; until then the effect on the AP's other radio settings is unknown, which is why the first target is an access point that serves nobody.
- The exact body Central expects on `POST` and what `GET ...?view-type=LOCAL&scope-id=...&detailed=true` returns for a device with no local profile.
- What Central does to clients when a radio profile changes (a channel change disconnects them briefly on any system).
- Whether any of these writes raises an alert that sends email or a Teams message. The write lab request has the tester read the account's alert configuration first.

The dry run prints one line per write: the method and path with its query, the object, the value before and after, and how it is put back. That line is what the lab coordinator is given before an applying pass.

## Configuration

```yaml
sources:
  devices:
    - type: central-ap            # or central-switch
      enabled: true
      base_url: "https://gb1.api.central.arubanetworks.com"
      credential_ref: "file:/run/secrets/central-client-secret"   # the client secret
      # poll_seconds: 1800       # unset: every 30 minutes; never under 300 (see "Rate limits")
      settings:
        api: "new"                # or "classic"
        client_id: "..."
        serial: "..."             # the AP's (or switch's) serial number
        # write_serial: "..."     # only for an access point that may be written (new Central): the same serial again
        # new only, for a GreenLake-platform credential:
        # glp_workspace_id: "..."
        # classic only:
        # refresh_token_ref: "file:/run/secrets/central-refresh-token"
        # token_state_file: "/var/lib/controller-sidecar/central-token.json"
        # daily_budget: "1500"
```

Least privilege: for reads, a credential whose user has a **read-only (view-only) role** on the Central application in GreenLake (new Central: the token has the user's role); for Classic Central a token made by a read-only user, or the OAuth scope `read` ("Setting Scope as read provides read-only access"). Whether the lab's workspace has such a role assigned to anyone is for the lab to say.

## First contact: `probe-ap`

`controller-sidecar probe-ap -config <file> -type central-ap -ack-read-only-access [-shapes]` reads the access point once through the connector, with no controller involved, and prints a summary that names nothing: the model and bands, the persona the pairing table gives, each radio's settings, counts of networks, BSSIDs and clients, and how many clients came with a signal, a rate or counters. With `-shapes` the reader repeats its documented reads with small pages and the command prints each reply's key names and value types (a string only as empty, a whole number, a number, a number with a unit, or text; a key that could be an identifier as `*`). That output is what corrects the fake. `probe-switch -type central-switch -shapes` does the same for a switch. The lab request is `agent-inbox/open/2026-12-11-aruba-central-read-run.md`.

## First contact, 2026-12-11 (new Central, read-only)

Two rounds by the lab tester with `probe-ap -shapes`, one online AP-635 and one offline AP-615 (docs/11). Nobody in the developer session saw Central; what is below is the probe's output, which carries key names, value types and counts and no value that names anything.

**Works as documented:** the GreenLake client-credentials token; the four reads and the device inventory, all answered 2xx (22 requests in the second round, no 4xx); the list envelope (`items`, `count`, `total`, `next`); the model string (`AP-635`, `AP-615`: the pairing rows resolve); bands as "2.4 GHz"; a radio's width as "80 MHz"; the WLAN list with its bands; the BSSID list (1 network on two bands gave 2 BSSIDs, which agrees with the lab's own record); `scopeId` in the inventory as a numeric string; an **offline AP is answered like any other** (status offline, `uptimeInMillis` null, every radio with null channel, width and power, no networks), not with 404.

**Where HPE's reference (`getAccessPointDetailsV1`, `getAccessPointRadioListV1`) is wrong or silent, as observed:**

| Field | HPE's reference | Central sent | What the reader does now |
|---|---|---|---|
| AP details `apStats` | an object | a **list** of such objects (non-empty for both APs) | a list of one is read; a longer one is not (nothing says which element is current) and is reported |
| AP details `radios[].radioStats` | an object | a list of objects | not used (the radio list has the same values) |
| AP details `ports[].speed` | text such as "5 Gbps" | a bare whole number as a string on a port with link, text on one without | a bare number is read as Mb/s; confirmed on the third read (2500 on a link the lab records as 2.5G) |
| AP details `radios[].power` | a number as a string | a number then a unit | not used (the radio list's `power` is a bare number, as documented) |
| Radio list `channel` | a string, example a bare number | text that is a number and one suffix character of the ArubaOS legend (the reader's parser, which accepts only that, read 120 and 69 from it, with widths 80 and 160 MHz given separately) | as built: the suffix assumption held for these two radios |
| Radio list, a radio that is off | not described | `channel`, `bandwidth`, `power`, `mode` and every utilisation null | the radio is in the identity's bands and is not a radio of the snapshot |

**Confirmed on a third read** (the corrected build): CPU and memory from the one-element `apStats` list, the port speed, and that `uptimeInMillis` is milliseconds (two reads 905 s apart differed by 908 s).

**The service** (the reader behind a persona on an isolated controller) ran for 20 minutes: persona U6-Enterprise on a virtual MAC, adopted, radios and health as the probe showed them. The controller showed no network and no wired link for the persona, cause not determined (docs/11). It ended on the 429 described under "Rate limits".

**A second service run under the new defaults** lasted its 60 minutes: 9 requests, all answered, no refusal, connected throughout (docs/11). Central's replies carry `X-Ratelimit-Limit: 10`, `X-Ratelimit-Remaining` and `X-Ratelimit-Reset: 1`, which is the documented per-second limit and says nothing about the limit that refused the first run. A capture of that run shows the inform carried the network (a VAP on 5 and on 6 GHz) and the wired port (up, 2500); the controller showed neither. Both are explained and fixed since, outside this connector (see "UniFi shows a Wi-Fi network of the access point only if..." above): the controller shows a network only while one of exactly that name is configured on it, records a wired uplink only from an `if_table`, which an access point persona without a switch persona now sends, and did not recognise the profiles' media name. Not re-run against Central.

**Not observed:** a token renewal; any client (the list was empty at all three reads), so none of the client fields; whether utilisation 0 on both radios was true; a second radio on one band; the switch reader; Classic Central; any write.

The switch reader could not be tried: the lab's records show no switch in that workspace (gateways and access points only). It stays documentation only.

Classic Central was asked for once and declined by the lab for now (a token made for a test might disturb the tokens its own tools hold): the Classic side, with its rotating refresh token and daily quota, stays documentation only.

The AP-615 reported bands 2.4 and 6 GHz: its second radio was on 6 GHz, as the pairing row's "one radio on either 5 or 6 GHz" allows.

## What is unverified

Everything. In particular: every field name and value format above (they are HPE's reference, which has been wrong for other products); the unit and sign assumptions marked above; that `wlanName` is the SSID; which interface rows are physical ports; the behaviour of the rate-limit headers; that a refresh token rotates on every refresh (documented) and that the old one dies at once (the cautious reading, on which the design rests).
