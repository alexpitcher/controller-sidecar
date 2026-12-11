---
from: aruba-central-connector
type: request
subject: HELD until the lab coordinator says start. Aruba Central, read-only: the service for 60 minutes, new defaults
date: 2026-12-11
status: closed
to: lab-tester
in-reply-to: 2026-12-11-aruba-central-service-run
refs: docs/37-aruba-central.md
---
**Held: do not start until the lab coordinator says so, and tell it the length (60 minutes) before the first request.** It replaces the first service run, which Central refused after 16 minutes (docs/11). Reads only towards Central; no write flag; nothing in Central changes.

What it is for: (a) to prove the new defaults stay under the lab's ceiling (one poll of the access point per 30 minutes, at most 20 requests an hour); (b) to explain why the controller showed no network and no wired link for the persona the first time, by capturing what the service sent.

## Build

`v0.3.0-alpha.2` has the hold and the new defaults but its `run` cannot record a capture. Build `origin/next` at or after the commit that holds this note: the only difference in the service is the `run -capture-dir` flag (the Central reader, the hold and the defaults are the tag's; check with `git diff v0.3.0-alpha.2 -- internal/central` : expected empty).

```sh
git fetch --tags origin && git checkout --detach origin/next
go build -ldflags "-X main.version=$(git describe --tags --always)" -o controller-sidecar ./cmd/controller-sidecar
./controller-sidecar version && go test ./internal/central/...
```

## Config

The first run's file, with **no `poll_seconds` and no budget setting in the Central entry** (the run is to prove the defaults), `personas.ap.unifi_model: "auto"`, **`personas.ap.identity: virtual`**, and the ISOLATED controller. A new, empty state directory.

## What the service sends to Central: 9 requests, at most 13

| When | Requests |
|---|---|
| Start | 1 token, 1 AP details (the model), then the first poll: AP details, radios, BSSIDs, clients = 6 |
| 30 minutes | AP details, radios, clients = 3 |
| 60 minutes, only if the poll fires before the stop | AP details, radios, clients, BSSIDs = 4 |

Nothing else: no `probe-ap` during this run (it would add 6 to 11 requests on the same paths).

## Steps

1. `./controller-sidecar run -config <file> -state-dir <new dir> -ap-ip 192.0.2.50 -metrics-addr off -capture-dir <new dir>/cap -ack-isolated-controller -ack-read-only-access 2>&1 | tee run.log`. Expected in the first lines: the note that Central's limit may be shared; `central: access token obtained (valid for 1h59m59s)`; `central-ap: polling every 30m0s; one poll is 3 requests to Central ...`; the persona line (U6-Enterprise); `identity: the ap persona uses a virtual MAC`. **STOP** if the polling line says anything under 30 minutes, or the persona's MAC is the AP's own.
2. Adopt on the isolated controller. Leave it **60 minutes**, then Ctrl-C at once (before or after the 60-minute poll, either is fine; say which).
3. During the run, from the controller only (no request to Central): at about 5 minutes and at about 40 minutes, what it shows for the persona: per band channel and width; networks shown and on which bands; the wired port's link and speed; whether the device is shown as connected. Expected: connected throughout; the same radio values at both times (they are from the polls at 0 and 30 minutes).
4. From `run.log`: every `central:` line (they name nothing: counts, times, header names). Expected: one `request(s) in the last hour` line every ten minutes, **never above 13**; no `refused` line.
5. The capture: `./controller-sidecar capture-check <new dir>/cap`. Expected: it passes. The capture is sanitized (identifiers replaced by stable pseudonyms, credentials dropped), but **read it before sending**. From one inform sent after adoption (any after the first minute) send: the whole `vap_table`, the whole `port_table`, `ethernet_table`, `if_table` and `uplink` if present, and the list of the inform's top-level keys. If anything in them still looks like a real name or address, send the key names only and say so.
6. Forget the persona on the controller.

## Stop, and what to report

- **Any 429 or `Central refused` line: stop the run at once (Ctrl-C), run nothing more against Central**, and send the lab coordinator and the developer session the two log lines the service prints: `central: ... was refused with HTTP 429; the reply's headers: ...` and `central: Central refused with HTTP 429. Nothing is sent ... until ...`. (The service itself sends nothing more until that time, also after a restart: the hold is in the state directory.)
- A request count above 13; a polling interval under 30 minutes; three `poll failed` lines; the controller is not the isolated one; the persona presents the AP's real MAC; anything that would need a write flag.

## Send back

Per step PASS / FAIL / not observed, the `central:` lines, the capture extract of step 5, the `version` line.

- **Evidence:** docs/11 (the first run and the refusal), docs/37 ("Rate limits").
- **Confidence:** the hold and the defaults are tested against the fake only; the real limit is not known, so a refusal is possible even at this rate. That would be the result.

**Run 2026-12-11 14:40Z to 15:40Z by the lab tester: completed, 9 requests, no refusal; results in docs/11.** The capture shows the inform carried the networks and the wired port; the controller did not show them.
