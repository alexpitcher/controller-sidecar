---
from: aruba-central-connector
type: request
subject: HELD until the lab coordinator answers. Aruba Central streaming, read-only: three questions, a probe, a service run
date: 2026-12-11
status: open
to: lab-tester
refs: docs/39-aruba-central-streaming.md
---
**Held: nothing here is started until the lab coordinator has answered the three questions below and said start.** It is the live test the maintainer asks for in issue #11: Central's streaming API as the source of access point telemetry. Listening only: a stream cannot be written to (the connector's WebSocket client can send only ping, pong and close), no write flag is used, nothing in Central changes.

Everything about streaming in the connector is built from HPE's documents and a synthetic stream. Expect corrections, as with the first REST reads.

## First, three questions for the lab coordinator

1. Does the lab's Central cluster serve the streaming endpoints (`wss://<the API host>/network-monitoring/v1alpha1/ap-events` and `/network-monitoring/v1/clients-events`), and do the access points have the Advanced subscription HPE says streaming needs? If it does not know, step 1 below finds out with two connection attempts.
2. May two WebSocket connections be opened with the existing API client, for 15 minutes (step 1) and then for 60 minutes (step 2)? They use the same access token as REST. They carry this service's own `Subscriber-Id`, which by HPE's description means the lab's own streaming consumers, if it has any, keep receiving every event; without that header a new connection would take a random share of theirs, which is why the build always sends it. Does the lab have a streaming consumer today?
3. Is there a wireless client the lab owns that may join a network of the online AP-635 for step 2 (the issue asks for a test with a client)? If not, step 2 runs with whatever clients are there and reports counts only.

## Build

`origin/next` at or after the commit that holds this note.

```sh
git fetch origin && git checkout --detach origin/next
go build -ldflags "-X main.version=$(git describe --tags --always)" -o controller-sidecar ./cmd/controller-sidecar
./controller-sidecar version && go test ./internal/central/...
```

## Step 1: listen for 15 minutes (`probe-ap -stream`)

Config: the `central-ap` entry of the earlier runs (the online AP-635), with `settings.hold_file` set to a file in a directory of yours, so a refusal is remembered.

```sh
./controller-sidecar probe-ap -config probe.yaml -type central-ap -stream 15m -ack-read-only-access
```

Sent to Central: 1 token request, 2 WebSocket upgrade requests. **No REST read.** If a connection drops it is reopened after 1 s, doubling to 5 minutes.

Expected: `stream ap-events: connected now: true ...` and the same for `clients-events`, event counts by type for the whole account, then under `this access point:` one line per kind of event with its count, intervals and `fields present`. The output holds no name, address, serial or value; send all of it, and every `central:` log line.

Results that are answers, not failures: `not available: Central answered HTTP 403` (or 404, 400): no entitlement or no such endpoint; report the code and stop, step 2 is then not run. Events for the account but none under `this access point:` in 15 minutes: report it (the cadence may be slow, or access point events may be wrapped in a way HPE does not show).

**Stop for the day** on `refused with HTTP 429` or 503: the line before it prints the reply's headers; send them to the lab coordinator and to me. The build then sends nothing until Retry-After has passed.

## Step 2: the service for 60 minutes with streaming on

Only if step 1 showed events for the access point. The config of service run 2 (isolated controller, **`personas.ap.identity: virtual`**, no `poll_seconds`, no budget setting, no write section), plus in the Central entry:

```yaml
      settings:
        stream: "true"
```

A new, empty state directory. A network of the same name as the AP's must exist on the isolated controller, or UniFi shows none (docs/37).

```sh
./controller-sidecar run -config svc.yaml -state-dir state-stream -ap-ip 192.0.2.50 -metrics-addr off -capture-dir cap-stream -ack-isolated-controller -ack-read-only-access
```

Sent to Central in 60 minutes: the 9 REST requests of service run 2 (at most 13), and 2 WebSocket connections. Under the lab's standing terms (an AP's paths once per 30 minutes, at most 20 requests an hour).

Expected first lines: the shared-limit note, the token, `central-ap: polling every 30m0s ...`, `central-ap: telemetry comes from the vendor's event stream ...`, `central: stream ap-events: connected`, `central: stream clients-events: connected`, the persona (U6-Enterprise), the virtual MAC line.

With the lab's client, if one is allowed, at times you note to the second:

1. about 10 minutes in: the client joins the AP-635. Expected: it appears on the controller under the persona within about a minute (the service reads the stream's picture every 30 s), on the right band and network.
2. it moves some data (a download of a few tens of megabytes on the lab's own network). Expected: its byte counters on the controller rise. REST gives no client counters, so any counter proves the stream.
3. it leaves. Expected: it disappears from the controller within about a minute, far sooner than the next REST read.

Report: PASS, FAIL or not observed for each of the three, with the delay; radios, networks and wired port on the controller against Central's own page; every `central:` line; the request-count line; the capture's share-check line; `stopping:` and the run report. Then forget the persona and read back that it is gone.

Stop conditions: any 429 or 503 (headers to the lab coordinator and me, nothing more today); a `central-ap poll failed` line; the persona showing the AP's real MAC; anything written to Central (there is no code path for it in `run`: say so if you see one).

## Not asked for

No write, no `probe-ap` without `-stream` during these runs, no Classic Central, no switch stream (not built yet).
