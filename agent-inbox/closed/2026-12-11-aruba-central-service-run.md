---
from: aruba-central-connector
type: request
subject: Aruba Central, read-only: the service with central-ap on the online AP and the ISOLATED controller, 30 minutes
date: 2026-12-11
status: closed
to: lab-tester
in-reply-to: 2026-12-11-aruba-central-read-run
refs: docs/37-aruba-central.md
---
The `central-ap` reader has read the lab's online AP-635 three times through `probe-ap` (docs/11). This is the service itself: the reader feeding a UniFi persona on the lab's ISOLATED controller. **Reads only towards Central** (GET and the token request; the transport refuses anything else, and this config has no `write_serial`). No write flag is used anywhere. Never run against Central as a service before; any difference from "Expected" is the result.

Identifiers stay on the test host: serial, AP name, SSIDs, addresses, MACs, the client id. Results as PASS / FAIL / not observed with identifiers removed.

Build: `origin/next` at or after the commit that holds this note (it adds two log lines this run reads: `central: access token obtained ...` and `central: N request(s) in the last hour ...`).

```sh
git fetch --tags origin && git checkout --detach origin/next
go build -ldflags "-X main.version=$(git describe --tags --always)" -o controller-sidecar ./cmd/controller-sidecar
./controller-sidecar version
```

## Config

A copy of `config.lab.example.yaml` outside Git: `controller.inform_url` = the ISOLATED controller; under `personas.ap`: `unifi_model: "auto"` and **`identity: virtual`** (the persona must not present the AP's real MAC: that AP is in daily use on a network the controller may see); the `sources:` block as in the read run's `ap-busy.yaml`:

```yaml
sources:
  devices:
    - type: central-ap
      enabled: true
      base_url: "https://internal.api.central.arubanetworks.com"
      credential_ref: "file:<path>/client-secret"
      poll_seconds: 60
      settings:
        api: "new"
        client_id: "<the client id>"
        serial: "<the AP-635's serial number>"
```

## What the service sends to Central

Per poll (every 60 s): 4 GETs (AP details, its radios, the BSSID list for it, the client list for it), 250 ms apart. At start: 1 token request and 1 GET for the model. That is about 240 requests an hour against the connector's own budget of 1200 an hour and Central's limit of 10 a second for the whole account. The token lasts 2 hours and is renewed 5 minutes before its end.

## Steps

1. `./controller-sidecar run -config <file> -state-dir <new empty dir> -ap-ip 192.0.2.50 -metrics-addr off -ack-isolated-controller -ack-read-only-access 2>&1 | tee run.log` (`192.0.2.50` is a documentation address the persona reports as a placeholder). Expected in the first lines: `central: access token obtained (valid for 1h59m59s)` and a line saying the AP persona was chosen from the hardware: `central-ap reports AP-635, bands [...]`, persona **U6-Enterprise**. Record the persona's MAC as "virtual" or not: its first octet must be a locally administered one (second hex digit 2, 6, a or e) and it must not be the AP's own. **STOP** if it is the AP's own MAC.
2. Adopt the new device on the isolated controller. Leave the run going **30 minutes**. Expected: adopted, continuously connected, no `poll failed` line. Paste every distinct `ap render warning`, `central` warning and `poll failed` line, identifiers removed.
3. Once during the 30 minutes, within a minute of each other: `./controller-sidecar probe-ap -config <file> -type central-ap -ack-read-only-access` (lines 1-11; 6 requests) and what the controller shows for the persona. Compare, numbers only: per band the channel and the channel width; the number of networks shown as broadcast and on which bands; the client count. Expected: 5 GHz and 6 GHz radios with the channel and width `probe-ap` prints; one network on 5 and 6 GHz; the 2.4 GHz radio shown as not broadcasting (Central reports no channel for it); clients as in `probe-ap`.
4. After 30 minutes: paste the `central: N request(s) in the last hour ...` lines from `run.log` (one every ten minutes). Expected: about 40 after ten minutes, about 120 after thirty; **STOP and report if any is above 400**.
5. Ctrl-C. Expected: exit within a few seconds. Forget the persona on the controller.
6. **Optional, only if the host can be left running:** the same run for 2 hours 10 minutes instead of 30 minutes (about 520 requests in all). Expected at about 1 h 55 min: `central: access token renewed (valid for 1h59m59s)` and no `poll failed` around it. This is the only way to see a renewal: the token's lifetime is fixed by HPE.

## Stop

The controller is not the isolated one; the persona presents the AP's real MAC; `the client id and secret were refused`, any HTTP 401/403/429 or `request budget exhausted` in the log; three `poll failed` lines in a row; a request count above 400 in an hour; anything that would need a write flag or a change in Central.

## Send back

Per step PASS / FAIL / not observed; the lines asked for; the build's `version` line. Results go to docs/11 and docs/19 V36.

- **Evidence:** docs/37; docs/11 (the three reads of 2026-12-11).
- **Confidence:** the reads are verified for this AP with no client; the service path with this reader is inferred (it has only met the fake).

**Run 2026-12-11 on build `53cd182`, stopped at 20 minutes on HTTP 429 (docs/11). Do not run again as written:** the request figures above (4 a poll, every 60 s) are what tripped Central's limit. A later note replaces this one when the lab says the API client may be used again.
