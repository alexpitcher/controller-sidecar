# Aruba Central streaming: research, design and what is built

**Status: on Central (2026-12-11, below) the access point streams have been listened to once and the service has run once for 60 minutes with streaming on, on an access point with no client. Seen: the connection, statistics events, CPU, memory and airtime reaching UniFi between REST reads. Not seen: any state event, any client event for the access point, a reconnect, a token renewal, a refusal, anything about switches. Off by default. Built for the access point reader and the switch reader from HPE's public documentation (read on 2026-12-11) and tested against a synthetic stream; apart from what the listening run showed, everything here is unverified. It is off unless `settings.stream: "true"` is set.** Sources are entries 77 to 79 of [SOURCES.md](SOURCES.md). The REST side is [docs/37](37-aruba-central.md).

Why: the maintainer's direction of 2026-12-11 (`agent-inbox/open/2026-12-11-maintainer-central-streaming.md`): Central's streaming API is to be the primary source of telemetry, not REST polling. The REST runs showed why (docs/11): Central refuses a path that is read at short intervals, so REST can be read only about every 30 minutes, and its client list has no counters, rates or signal.

## What HPE documents (new Central)

- **Transport.** A WebSocket over TLS to the account's API host: `wss://<host>/network-monitoring/v1alpha1/ap-events` (access points), `wss://<host>/network-monitoring/v1/clients-events` (clients), `wss://<host>/network-monitoring/v1/switch-events` (switches). The connection management guide gives another base, `/network-services/v1alpha1/<endpoint>`, for the audit trail; the three monitoring pages each give the path above. **Which paths a cluster serves is to be found out.**
- **Authentication.** The same OAuth access token as REST, in the `Authorization: Bearer` header of the upgrade request. No separate key (that is Classic Central). The token lasts 2 hours; "When a token expires, the WebSocket connection will be closed"; the client gets a new token and connects again.
- **Entitlement.** "Streaming APIs are available only for devices with an Advance Tier Central Subscription." No configuration in the web interface is needed.
- **Filtering.** `?event-types=<type>,<type>` at connect; an unknown type is answered 400. There is **no documented filter by device or site**: a connection carries the whole account's events of those types, and the connector must discard everything that is not its configured device at once.
- **Subscriber id, and why it matters.** Each connection has a subscriber id. Connections that share one get the events **shared out between them at random** ("Load Balance Mode"), and with no `Subscriber-Id` header a default id is used. Streams "are managed by Central Customer ID, not individual client credentials". So a connection without its own id would **take a random share of the events of any other tool streaming on the account's default id, and lose the rest of its own.** A unique `Subscriber-Id` (a UUIDv4) gives "Mirror Mode": every event, independently. The connector must always send its own, generated once and kept in the state directory.
- **Reconnection.** The client's job. After an unexpected disconnect Central queues events for **15 minutes** and sends them on reconnect; after that they are lost.
- **Encoding.** Every message is a CloudEvent in protobuf (`cloudevents.v1.CloudEvent`: `id`, `source`, `specversion`, `type`, `time`, and the data as `binary_data`, `text_data` or `proto_data`, a `google.protobuf.Any`). The data is a second protobuf message, per event. Clients and switches wrap theirs in one message with a `oneof` (`StreamClientMessage`, `StreamSwitchMessage`); the access point page defines no wrapper, so the CloudEvent `type` says which message the data is. **Which of the three data fields Central uses, and whether access point events have an undocumented wrapper, is not documented.**
- **Limits.** None is documented for streaming: no connection count, no rate, no keep-alive interval. (None was documented for the REST refusal either.)
- **Cadence.** Not documented: how often a stats event is sent per radio, port or client is to be measured.

## What the stream carries, against the neutral model

Field names are HPE's `.proto` definitions, as published on the three pages.

### Access point (`ap-events`)

| Model field | Event (CloudEvent type suffix) and field | REST had it? |
|---|---|---|
| Name, address, model, connected, uptime | `aps.state.device` `APInfo`: `device_name`, `ip_v4`, `model`, `status` (bool), `uptime` (no unit documented) | yes |
| CPU, memory | `aps.stats.device` `APSystemStat`: `cpu_utilization`, `memory_utilization` | yes |
| Radio band, channel, width, power | `aps.state.radio` `RadioInfo`: `band` (enum), `primary_chan`, `bandwidth` (enum 20/40/80/160/320), `transmit_power`, `status`, `radio_mac_address`, `radio_number` | yes |
| Radio noise floor, utilisation (all, tx, rx, non-Wi-Fi) | `aps.stats.radio` `RadioStat`: `noise_floor`, `total_utilization`, `tx_utilization`, `rx_utilization`, `non_wifi_interference` | yes |
| **Radio byte counters** | `RadioStat`: `tx_bytes`, `rx_bytes` | **no** |
| Networks and BSSIDs | `aps.state.wlan` `WlanInfo`: `essid`, `wlan_band`, `status`; `aps.state.virtual_access_point` `VapInfo`: `bssid`, `essid`, `radio_mac_address` | yes |
| Per-BSSID byte counters | `aps.stats.virtual_access_point` `VapStat`: `tx_bytes`, `rx_bytes` | no (the model has no field for them yet) |
| Wired port link, speed, duplex | `aps.state.port` `PortInfo`: `port_name`, `operate_state`, `speed` (enum of maximum speed), `duplex` | yes |
| Wired port counters | `aps.stats.port` `PortStat` | no (no model field) |

State events carry an `operation` (ADD, UPDATE, DELETE) and a `timestamp`; stats events a `timestamp`. Every event names its access point by `serial_number`.

### Clients (`clients-events`)

HPE: this stream is "raw, unprocessed": it lacks "de-duplication of clients observed on multiple devices, and age-out for disconnected clients". Both are the connector's job.

| Model field | Event and field | REST had it? |
|---|---|---|
| MAC, network, band, channel, VLAN, connected since | `clients.state` `ClientState`: `client_details.mac_address`, `.status` (CONNECTING, CONNECTED, DISCONNECTED, FAILED, BLOCKED), `.connected_device_serial`, `.vlan_id`, `.connected_since`, `.last_seen`; `wlan_name`, `wireless_band` ("5 GHz"), `wireless_channel` ("36 (80 MHz)"), `phy_type`, `radio_mac_address` ("radio/VAP MAC") | yes |
| SNR | `ClientState.snr`, `ClientStats.snr` | yes |
| **Byte counters, frames, retries** | `clients.stats` `ClientStats`: `tx_bytes`, `rx_bytes`, `tx_data_frames`, `rx_data_frames`, `tx_retry_frames`, `rx_retry_frames` | **no** |
| Host name, address (only when the operator opts in) | `client_details.host_name`, `.ipv4` | yes |
| **Not in the stream** | Signal in dBm; data rates with a direction (`speed` is one number); a BSSID stated as such (`radio_mac_address` is documented as "radio/VAP MAC": which, is to be observed) | |

### Switch (`switch-events`)

`Switch` (name, MAC, model, status, uptime in milliseconds), `Interface` (name, admin and link state, speed as an enum, duplex, type, VLAN mode, native and allowed VLANs, PoE support), `Lldp` (port, neighbour name and port; **no chassis id**), `DeviceStats` (CPU, memory, PoE available and used), and `InterfaceStats` with what REST lacked entirely: **byte, packet, error and discard counters per port** and port power. The lab's workspace has no switch on record, so this cannot be tried there.

## Design

1. **Streaming is the source of telemetry; REST is the frame around it.** At start one REST read (as today: details, radios, BSSIDs, clients) gives a complete snapshot; the stream then updates it. REST is read again only to reconcile, at the 30 minute default, and nothing about writes changes.
2. **One connection per endpoint per account**, shared by the readers of that account, each with the connector's own `Subscriber-Id` from the state directory. `event-types` asks only for the types that are used.
3. **Filter first.** The serial number is read from the event before anything else; an event for another device is counted and dropped without being decoded further, stored or logged. Client events are kept only when `connected_device_serial` is the configured access point (and remembered by MAC only long enough to see the client move away).
4. **State model.** Per device: the last state per radio, port, WLAN and BSSID, and the last stats, each with its event time. An event older than what is held for the same object is dropped (out of order); an identical one is a duplicate. DELETE removes. Clients: CONNECTED on this device adds or updates; DISCONNECTED, FAILED or BLOCKED, or CONNECTED on **another** device (roaming), removes; a client only the stream knows and not heard of for an age-out period is removed (30 minutes until the cadence is measured). Caches are bounded: a fixed maximum of clients per device, oldest out.
5. **A quiet stream is not a disconnected device.** The device is reported as not connected only when Central says so (`APInfo.status`, or the REST reconciliation). Silence makes the data older, and the snapshot's age says so; whether silence should mark data stale depends on the cadence, to be measured.
6. **Connection lifecycle.** A new token before the old one ends, then a reconnect; reconnect with backoff (1 s doubling to 5 minutes, with jitter) on any drop; ping/pong answered; a clean close frame at stop. A refusal of the upgrade with 429 or 503 enters the same persistent hold as REST (docs/37), which then also stops REST. A 401/403 on the upgrade is not retried quickly (a missing entitlement would look like this).
7. **Nothing invented.** A field the stream does not carry stays unavailable. Counters are passed through as Central sends them.
8. **No secrets or client data in Git.** Fixtures are synthetic. A probe (`probe-ap -stream <duration>`) prints counts per event type, intervals between events, and which fields were present: no values.

## What is built (access points; unverified)

Set on the `central-ap` device (new Central only; refused for Classic):

```yaml
      settings:
        stream: "true"
```

- **What the reader then does.** Its first read is the REST read as before. It opens `ap-events` and `clients-events` (one connection each per account, shared by that account's readers), asks only for the event types it uses (device, radio, port, BSSID and network state; device and radio statistics; client state and statistics), and lays what arrives over the REST read. The service takes that picture every 30 seconds, which costs no request. The device's poll interval (30 minutes by default, docs/37) becomes the interval of the REST read that reconciles; the hourly REST budget and the hold are unchanged.
- **What the stream adds to a snapshot** beyond REST: radio byte counters; per-client bytes, packets and retries; changes of channel, width, power, noise, airtime, CPU, memory, port link, networks, BSSIDs and clients between REST reads. It does not give signal strength (only SNR), data rates or link speed (the stream's port speed is the port's maximum and is not used).
- **Which source wins.** An event counts when its own time is later than the REST read less two minutes (the clocks differ and REST may itself lag); otherwise REST stands. A later REST read replaces what the stream said before it. A client REST listed stays until the stream says it left or the next REST read omits it; a client only the stream knows is removed when nothing is heard of it for 30 minutes (a guess until the cadence is measured).
- **Age.** While both streams are connected the snapshot is current, however quiet they are. When one is down the snapshot carries the time of the last REST read and a warning, so it goes stale exactly as a REST-only reader's would.
- **Refusals.** 429, or 503 with Retry-After, on the upgrade: the persistent hold of docs/37, for the streams and REST alike, with the reply's headers logged. 400, 403, 404 (an unknown event type, no entitlement, no such endpoint): logged once, the reader carries on as a REST reader and tries the stream again after 15 minutes. 401: a new token, with backoff. Any other end of a connection: reconnect after 1 s doubling to 5 minutes; a connection is never reopened in a loop, and one stream is connected to at most 12 times an hour whatever ends the connections (these are not counted in the REST budget).
- **Token.** The stream is left and rejoined with the new token when the token store renews it (five minutes before the end of a two-hour token), before Central closes it.
- **Subscriber id.** A UUID made once and kept in the state directory (`central-subscriber-id`), or `settings.subscriber_id`. Without the service's state directory (a probe) a random one is used for that run.
- **Nothing can be written over a stream:** the WebSocket client has no way to send a data frame, only ping, pong and close.
- **Probe.** `probe-ap -config <file> -type central-ap -stream 10m -ack-read-only-access` makes no REST read; it listens and prints, per stream, connections, event counts by type, and for the configured device the count and interval of each kind of event and which fields were present. No value, name or address.
- **Tests** (`internal/central/stream_test.go`, against the fake stream in `centraltest`, which is itself built from HPE's pages): the connector suite in streaming mode; events change the snapshot with no REST request; other devices' events are not kept; duplicates and out-of-order events; the three places the envelope may carry data; malformed messages; clients leaving, roaming, ageing out and the bound on the cache; networks and BSSIDs; reconcile; a quiet stream against a dead one; reconnect and Central's queue; token renewal; a refused stream holding REST across a restart; no entitlement; nothing but control frames sent; the switch reader's conformance suite in streaming mode and its overlay; two readers sharing connections; the probe printing no value; secrets in no log or error.

Found by those tests and fixed before anything ran: a stream near its token's end reconnected in a tight loop; two refusals at once could leave a half-written hold file.

## What is built (switches; unverified, and no switch to try it on)

`settings.stream: "true"` on a `central-switch` device works the same way: the REST read at start and at the poll interval, `switch-events` in between, the service reading the picture every 30 seconds; the same hold, fallback, token and subscriber id; `probe-switch -stream <duration>` listens and prints counts, intervals and field names.

- **Used from the stream:** the switch's state (name, status, uptime) and statistics (CPU, memory, PoE budget); an interface's state (admin and link state, and on a link that is up its speed and duplex); and an interface's statistics, which REST lacks entirely: **byte, packet, error and discard counters per port**, and port power on a port REST says has PoE.
- **Not used:** LLDP (the event has no chassis id), VLANs, VSX and stacks stay as REST gave them. An interface outside the port layout read at start is ignored, as in REST.
- **Assumptions to check on a switch:** the interface `name` and the statistics' `port_name` are the names REST lists ports by; `speed` ("negotiated/configured") is the link's speed on a link that is up; this page's `EventOperation` numbers DELETE as 2 (the access point page numbers it 3), and each is followed as its own page gives it.
- The lab's Central workspace has no switch on record (docs/11), so this cannot be tried there.

## Dependencies

None is added. The project has three direct dependencies and this work does not need a fourth:

- **WebSocket:** a client for exactly what is needed (RFC 6455: the upgrade over TLS with extra headers, masked client frames, binary and continuation frames, ping, pong, close) is a few hundred lines on the standard library, and is written in `internal/central`. The alternatives would have been `github.com/coder/websocket` (ISC) or `github.com/gorilla/websocket` (BSD-2-Clause); both licences would be acceptable.
- **Protobuf:** the messages are read with a small wire-format reader (varint, 64-bit, length-delimited, 32-bit) and a table of field numbers taken from HPE's published `.proto` text, each cited. No generated code, no `protoc`, and HPE's `.proto` files are not copied into the repository (they are published without a licence statement); `google.golang.org/protobuf` (BSD-3-Clause) would have been the alternative.

## Observed on Central (2026-12-11, one 15 minute listen, docs/11)

`probe-ap -stream 15m` with the lab's API client on the lab's cluster (new Central), one online AP-635 with no client:

- **Both endpoints are served** to that client: `ap-events` and `clients-events` accepted the upgrade at once, with the REST token and the service's own `Subscriber-Id`; no 400, 403 or 404. One token request, two upgrades, no reconnect in 15 minutes, no refusal.
- **The decoding is right as far as it was exercised:** 128 access point events and 16 client events, none malformed, none a duplicate; the serial number was found in every one (104 and 16 were about other devices and were dropped). So the CloudEvent envelope, the unwrapped access point messages and the client wrapper are as built. Which of the envelope's three data fields Central uses was not recorded.
- **Cadence:** `stats.device` (CPU, memory) for the AP every 61 seconds; `stats.radio` for each of its three radios together about every 5 minutes, with noise floor, the three airtime figures and both byte counters present every time.
- **No state event of any kind arrived in 15 minutes, for any device of the account**, although five state types were asked for. The likely reading, not shown by this run, is that a state event is sent only when something changes. It means the stream alone gives no channel, width, power, network, BSSID or port: the REST read at start is what supplies them, as designed, and a stream-only reader would not work.
- **Not observed:** any state event; any client event for the AP (it had no client), so the client fields, a client's serial matching, counters and roaming; Central's close at token expiry; a refusal.

## Observed on Central (2026-12-11, the service for 60 minutes with `stream: "true"`, docs/11)

`run` in lab mode on an isolated controller, the same AP-635 (no client), persona U6-Enterprise with a virtual MAC, defaults otherwise:

- **REST stayed at the REST-only figure:** 9 requests in the hour (the access point's paths read twice, 30 minutes apart), no refusal. The two stream connections were made once at start and never dropped in 60 minutes.
- **The stream reached UniFi between REST reads:** memory and CPU on the controller changed several times before the second REST read and again after it (memory changed seven times in the first 25 minutes of the capture); 5 GHz channel utilisation moved after about three minutes. With REST alone these change once per 30 minutes.
- **What did not come from the stream:** uptime moved only at the REST read (the reader takes uptime from REST). Channel, width and power did not change during the run, so the stream's effect on them is not observed.
- Adopted and connected for 58 minutes 49 seconds without a break; no failed poll; the data never went stale after start.
- The service printed no event counts (only the probe did); it now logs each stream's counts when it stops.
- **Not observed:** state events, client events for the access point, a reconnect, Central's close at token expiry (the run was shorter than the token), a refusal on a stream.

## What is not known, and only a permitted live run can say

Whether the lab's cluster serves these endpoints at all; whether the devices have the Advanced subscription; which data field of the CloudEvent is used and whether access point events are wrapped; the cadence of every event type; what `uptime` and `radio_mac_address` mean; whether a streaming connection counts against the limit that refused REST; whether Central pings. The lab's rule stands: nothing is opened to Central without its word.

## Classic Central

Classic Central's streaming is a different protocol (its own WebSocket key, topics enabled in the API Gateway, its own protobuf messages) and is not part of this work. The lab declined a Classic token; Classic stays REST-only and unverified.
