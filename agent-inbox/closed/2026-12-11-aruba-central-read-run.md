---
from: aruba-central-connector
type: request
subject: Aruba Central, read-only first contact: probe-ap against one busy AP and one idle AP through new Central
date: 2026-12-11
status: closed
to: lab-tester
in-reply-to: 2026-12-11-aruba-central-which-api
refs: docs/37-aruba-central.md
---
First contact of the `central-ap` reader (built from HPE's documentation, never run against Central) with a real Central workspace. **Read-only**: the program can send only GET requests and one token request (its transport refuses everything else, `TestOnlyTheTokenRequestMayBePosted`). Nothing is adopted, no controller is involved, nothing in Central changes.

No lab identifier belongs in Git or in a message: the workspace, site and group names, serial numbers, AP names and SSIDs stay on the test host. The output of the commands below is made to be safe to send (counts, radio settings, key names and value types; no name, address, MAC, SSID or serial), but read it before sending.

## What is needed

1. **A view-only API client for new Central**, made by the lab coordinator: GreenLake "Manage Workspace > Personal API clients", service = the workspace's Central instance (not the GreenLake platform), by a user whose role on Central is view-only (HPE: the token has the user's role). If only full-scope clients exist, stop and say so: this request is for a view-only one.
2. On the test host, placed by the lab coordinator by label, mode 0600, in a directory of the tester's choosing (below: `$C`):
   - `$C/client-secret`: the client secret, one line;
   - the client id and the two serial numbers go into `$C/ap-busy.yaml` and `$C/ap-idle.yaml` (they are identifiers, not secrets; the files stay on the host).
3. Outbound HTTPS from the test host to `sso.common.cloud.hpe.com` (the token) and to the workspace's API host (the answer to the earlier note: `internal.api.central.arubanetworks.com`).
4. This branch at the commit that holds this note, built: `go build -o /tmp/cs ./cmd/controller-sidecar && go test ./internal/central/...` (expected: `ok`).

## Configuration (one file per access point)

Copy `config.lab.example.yaml`, and replace its `sources:` block (down to `polling:`) with:

```yaml
sources:
  devices:
    - type: central-ap
      enabled: true
      base_url: "https://internal.api.central.arubanetworks.com"
      credential_ref: "file:<$C>/client-secret"
      poll_seconds: 60
      settings:
        api: "new"
        client_id: "<the client id>"
        serial: "<the access point's serial number>"
```

`ap-busy.yaml`: the shared site's AP-635 (it serves people: it is only read). `ap-idle.yaml`: one of the pod's two AP-615 (reported offline since 7 December; reading an offline AP is part of the test).

## Steps

Each run sends at most 12 requests (1 token, 1 for the model, 4 for the snapshot, 5 for the shapes), 250 ms apart. The account's limit is 10 a second, shared with everyone else's tools.

1. `/tmp/cs probe-ap -config $C/ap-busy.yaml -type central-ap -ack-read-only-access -shapes 2>&1 | tee $C/busy.txt`
2. In the Central web interface, for the same AP, note: the model, each radio's band, channel, width and power, the number of Wi-Fi networks it carries and the number of connected clients (numbers only).
3. `/tmp/cs probe-ap -config $C/ap-idle.yaml -type central-ap -ack-read-only-access -shapes 2>&1 | tee $C/idle.txt`
4. Only if both worked, once more for the busy AP, 10 minutes later (a second token is not asked for inside one run; this shows a fresh run works and what changes between two reads): step 1 again into `busy2.txt`.

## Expected

- Step 1: `central-ap: model AP-635, bands 2.4 + 5 + 6`, `persona: U6-Enterprise (U6ENT)`, `connected: yes`, three radio rows with a channel, a width and a power, `Wi-Fi networks:` one or more, `clients:` close to what step 2 shows, then a `--- ...` block per request with lines such as `$.radios[].band string:text`.
- It is likely that some of this is wrong: the reader has only ever met a fake. **Any line that differs is the result**, not a failure of the run: a `?` where the web interface shows a value, a radio missing, `warning:` lines, a client count that is far off, a `failed:` under one of the shape blocks.
- Step 3: `connected: no`; radios, networks and clients may be empty; or `fetch:`/`identify:` fails with HTTP 404 if Central does not answer for an offline AP. Either is a result.

## Stop

- `the client id and secret were refused` or any HTTP 401/403: stop, do not run again (the program itself will not offer a refused secret again for five minutes); report the line.
- HTTP 429 or `request budget exhausted`: stop for the day.
- A run that hangs for more than 3 minutes (its own time limit), or two runs in a row that fail the same way: stop.
- Anything in the output that names a person, a device or a network: do not send that part; say which line.

## Send back

`busy.txt`, `idle.txt`, `busy2.txt` (after reading them), the numbers from step 2, and which role the API client's user has. To the developer session, or as a note in `agent-inbox/open/` with `in-reply-to: 2026-12-11-aruba-central-read-run`.

- **Evidence:** docs/37; docs/SOURCES.md 62, 63.
- **Confidence:** inferred from documentation; nothing has been run against Central.

**Run 2026-12-11, three rounds, by the lab tester; results in docs/11.** Round 1 failed at the first read (the AP details reply was not in the documented shape); round 2 parsed one online and one offline access point; round 3 confirmed the two corrections. No client was on the access point at any read, so the client fields are not observed. Followed by `2026-12-11-aruba-central-service-run`.
