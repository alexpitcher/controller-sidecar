# Test evidence log

Rule (AGENTS.md): record what was **run and observed**. Nothing here is hoped-for. If a milestone is not listed as passed, it has not passed.

## Milestone status

| Milestone | Status | Notes |
|---|---|---|
| M0: adopt on isolated controller | **RUN TWICE (2026-11-13, 2026-11-14); MEASURABLE GATE ITEMS MET** | Real UniFi Network 10.6.109 controller on an isolated lab guest. Both personas adopted; continuously CONNECTED for 1h7m (run 1) and 1h14m59s (re-run, 0 UNREACHABLE); restart restored adoption with no re-adopt (twice); a 4 minute controller outage is now reported as UNREACHABLE and both devices recovered unaided in about 30 s; only `noop`/`setparam` controller commands. Not observed: UI rendering of the panel and radios (owner: not required). Personas are accepted by this controller but still `controller-db`, not `verified` |
| M1: fixture-backed 6300M switch | **PARTIAL** | Mapping (ports, link, speed, PoE, counters, uplinks) built and tested on a *synthetic* CX fixture and on a synthetic Mist fixture, with a cross-source equivalence test. No real inform capture, no real controller UI |
| M2: read-only real CX | **RUN ONCE (read-only, 2026-11-14)** | Direct AOS-CX REST read through the pinned-certificate mode: layout, link state, uplink, PoE and counters all pass, and CX and Mist agree on all 28 comparable ports. One short run, not a multi-hour observation; no independent third source (LibreNMS or CX CLI) compared yet; the pin has not been confirmed on the switch itself |
| M3: E7 / Mist | **PARTIAL** | Live Mist read of the real AP47 passes (connected, three radios, clients attributed). The emulated E7 was adopted and held connected on **fixture** data only; the live AP data has not yet been fed through the emulated E7 (`lab -live-mist`), and UI rendering is not observed |
| M4: production pilot | NOT AUTHORIZED | |

## Entries

### 2026-11-13: offline unit tests

- Environment: Linux container, Go 1.24.7, no network access to any UniFi controller, CX, or Mist.
- Command: `make check` (gofmt check, `go vet ./...`, `go test ./... -race -count=1`).
- Result: all packages pass (aoscx, config, model, render, safety, unifi).
- What this proves: pure mapping functions behave as specified on a hand-authored fixture; the read-only transport blocks POST/PUT/PATCH/DELETE/OPTIONS/TRACE/CONNECT; unsafe config values are rejected.
- What this does **not** prove: anything about real devices, real AOS-CX response shapes beyond the documented field names, controller acceptance, or UI rendering.

### 2026-11-13: upstream and documentation checks

- Cloned `jamesbraid/unifi-emu` at `5654231` and inspected it (see [10](10b-implementation-notes.md) §1). Did **not** build or run it (go.mod needs 1.25; no controller).
- Fetched two HPE AOS-CX REST reference pages (interface, PoE interface); field names recorded in [10](10b-implementation-notes.md) §2. Page content was truncated at 100k of ~350k characters on the interface page, so counters remain unverified.

### 2026-11-13: persona model codes and layouts

- Initial attempt (specs + web search) found **no** codes; those sources do not publish them. Owner pointed out they are public.
- Found in the controller's own device DB (`uidb.json`, Network Application 10.6.109): EAV-XG-24-PoE = `USWF001`, E7 = `UAPA697`, USW-EnterpriseXG-24 = `USXG24`. Corroborated by Ubiquiti's firmware API (filename/size/sha256 matches). Two wrong leads (`EAV24P` as model; `USWED7x`) were disproved by checksum and are recorded in docs/10.
- **Correction of an earlier entry:** the upstream audit above said upstream lacked E7/EAV. That was wrong (display-name search missed bare-code entries). Upstream has placeholder `UAPA697` and `USWF001` descriptors; docs/10 §1 corrected.
- Tests now compare persona codes, port counts/numbering, min version, gain and TX power to `testdata/unifi/uidb-extract.json`. `make check` passes.
- Not done: any adoption. Status remains `controller-db`, never `verified`.
- Owner reported the CX is now on AOS-CX 10.18. Not independently observed.

### 2026-11-13: fork and loopback tests (NOT controller evidence)

- Forked `inform` + `emu` (baseline commit 5ca4303); upstream's tests pass unmodified on Go 1.24.
- Added telemetry overlay, persona corrections, command accounting, URL guard, bridge, identity, `lab`. `make check` passes (race detector on).
- **Loopback end-to-end** (`cmd/controller-sidecar/lab_test.go`, `emu/telemetry_test.go`): the real device code, real TNBU encryption and the real adoption handshake against a *test-written* controller stub. Shows: persona `USWF001` goes PENDING to ADOPTING to CONNECTED; the payload carries 29 ports with fixture state on observed ports and no `up` on unobserved ones; a `set-adopt` pointing at a different host is refused and the device stays connected.
- **This is not M0.** The stub is our code and encodes our understanding of the protocol. It cannot show that a real UniFi Network controller accepts `USWF001`/`UAPA697`, renders the 29-port panel, tolerates port rows without `up`, or avoids provisioning loops.

### 2026-11-13: CX REST and Mist adapters (fake-server tests only)

- Read the official Mist OpenAPI spec and the HPE AOS-CX intro/methods docs; field-level findings in docs/10 §6.
- Built: AOS-CX session client + switch fetcher, Mist client + AP normalizer, poller, secret reader, probe commands, `lab -live-aoscx`. `make check` passes with the race detector.
- Tests run against **fake servers written by us from the documentation** (a TLS switch with the documented login/cookie/CSRF flow; a Mist server with paging, 429 and token checks) and against the **vendor's own example payloads** for Mist. They show: one login reused across polls and transparently renewed after expiry; logout on exit; interface names sent as `1%2F1%2F1`; no URL (hence no password) in any error; certificates verified; redirects never followed; only GET plus login/logout ever reach the switch; token never leaves official Mist hosts; 429 not retried in the client; client budget enforced; per-AP client attribution; 5/5/6 radios flagged; end to end CX state into an emulated EAV's port table.
- **Not shown:** that your CX 10.18 returns what the inferred parts assume (`depth=2` envelope, PoE sub-resource shape), that a non-administrator account works, that Mist's live `stats/clients` semantics match, or any behaviour of a real UniFi controller. No real device or cloud was contacted.

### 2026-11-13: history scrub and E7 renderer (loopback tests only)

- **History scrub (owner-approved):** a real device base MAC had been committed in two tests. Rewrote the two affected commits and everything after, verified 0 commits in the rewritten history contain it (any letter case, plus the serial), verified the final tree is byte-identical to the pre-scrub tip, force-pushed with `--force-with-lease` pinned to the old tip, and confirmed the new head through the GitHub API. **GitHub still serves the old commit `fbea314` by direct SHA** (orphaned objects persist until its garbage collection, which this session cannot trigger). The MAC is a hardware identifier, not a credential.
- Built the AP side: Mist snapshot to E7 inform rows, AP bridge, `lab -with-ap`. Tests use the **official Mist example payloads** end to end (normalize, render, golden file) and run both emulated devices through the real adoption handshake against the controller stub.
- Shows: observed channels/BSSID/station reach the E7's payload; a persona radio the AP lacks carries no channel; hostnames absent unless opted in; stale/disconnected degrade to unknown; the EAV keeps informing alongside the E7.
- **Not shown:** that a real controller accepts observed VAPs or the station row keys, or renders the E7. M0 is still not run.

### 2026-11-13: adoption persistence (loopback tests only)

- Owner stated the AP47 runs 2.4/5/6; added a tri-band render test (3 radios, 6 GHz clients incl. Mist's `6-dedicated`, no warnings).
- Added adoption persistence. Tests show, against the controller stub: after a simulated restart **neither device sends a default-key inform again** (no duplicate adoption), both report as non-default and reconnect; a factory reset deletes the state; a corrupt, group/world-readable or wrongly-moded state fails closed; the saved inform URL is never used; a failed save is logged without the key and retried on the next change; state files are `0600` in a `0700` directory with no temp files left behind.
- A test found a real flaw during development (a restored URL kept informing the old controller); fixed as D-034.
- **Not shown:** behaviour against a real UniFi controller (key rotation, GCM negotiation and `setstate` echoes there). The docs/07 M0 gate "survives restart and reconnection" is therefore only exercised against our stub.

### 2026-11-13: switch counters, layout discovery, metrics, identifier guard (fake-server tests only)

- Read the full AOS-CX interface schema; `statistics.rx_bytes/tx_bytes`, `type`, `hw_intf_info.max_speed` verified from it. Counters now flow CX to model to inform; layout discovery checks the device before any port is trusted. Tests (fake TLS switch built from the documented behaviour, synthetic fixture): counters mapped, absent stays unavailable, a reported zero stays zero, VSF member / missing / extra / speed mismatch warned, a 10-port box refused, an empty interface list refused, end to end into the controller stub's payload.
- Metrics and health tested against a running lab (both devices adopted, live fake switch, replayed AP): states, replies by command, poll health, port summary, PoE total, request budget, and **no MAC, SSID, client name, credential or IP in any output**.
- Identifier scan: wired into `make ci`. First run flagged one more vendor MAC (an LLDP chassis id in Mist's official example) which got a path-scoped allowlist entry. With the maintainer's two real identifiers as a local denylist: absent from the tree and from every commit of this clone (independent confirmation of the history scrub; GitHub's orphaned copy of the old commit is unaffected).
- **Not shown:** real CX/Mist behaviour, real-controller behaviour. The statistics are cumulative counters whose reset behaviour and unit on a real 6300M have not been observed.

### 2026-11-13: owner's infra repo, Mist-sourced switch, agent inbox (fake-server tests only)

- Read the maintainer's infrastructure repo records (facts in docs/10 §7; no identifiers copied). They confirm firmware 10.18, standalone VSF, a single real uplink on 1/1/25, REST enabled read-write, and that Mist already monitors the switch read-only.
- Checked the Mist OpenAPI spec before building on an assumption: the vendor's switch-stats example has **no per-port array**; per-port data comes from `stats/ports/search` (cursor paging; documented "within the hour"; counters since reboot). The first design would have used the wrong endpoint.
- Built the Mist-sourced switch (D-040 to D-044). Tests: documented fields mapped; a link-down port carries no speed; a reported zero stays zero; PoE status never guessed (`poe_on=false` is not "searching"); other switches' records and non-layout ports ignored; Juniper-style port ids refused with the real ids shown; the `next` cursor value is used but a hostile `next` URL is never followed (token never leaves the configured host); a failing source never becomes ports-down; a silent device (old `last_seen`) degrades to unknown; **the CX-sourced and Mist-sourced renderings of the same synthetic switch are identical wherever both can express a value**.
- Two latent defects found by review/tests and fixed: the freshness limit shorter than the poll interval (would have flapped live Mist data to unknown), and unknown-state rows losing site uplink configuration.
- Agent inbox added (`agent-inbox/`, an agent-inbox note), validated in CI.
- **Incident (second occurrence of the identifier leak):** the scanner's own tests used the maintainer's real switch MAC as the example "vendor MAC" and denylist value. They were untracked when `make ci` last ran, so the scan passed, then were committed with `git add -A` and pushed. A denylist history scan found the value in the trees of three pushed commits (`bb32ea5`, `1af2861`, `9d9c4de`). Fixed at the tip (a textbook fake address; secret-shaped test strings are built at runtime). **Root cause fixed:** the scanner now also scans untracked, non-ignored files, so a new file is checked before `git add`. **History not yet rewritten again: that needs the maintainer's approval** (force-push), and GitHub's copy of the earlier orphaned commit is unaffected either way.
- **Not shown:** that Mist names AOS-CX ports `1/1/N` (assumed; `probe-mist` will show the truth), how often Mist refreshes port stats, anything about a real controller.

### 2026-11-13: external review findings (source-verified, fixed, loopback-tested)

Three findings were left by another agent ("ChatGPT GPT-6"). Each was **verified against the code before acting**; all three were correct.

1. **Adoption key could reach logs (HIGH).** `mgmt_cfg` was logged raw and it carries the authkey; non-200 controller bodies were logged verbatim. Fixed: only `cfgversion` and `use_aes_gcm` values are logged, every other value is redacted, the dedup memory holds the redacted form, and controller error text is control-stripped, credential-redacted and bounded. Tests capture the log with a synthetic key and assert it never appears (also for response bodies); the key is still adopted.
2. **Redirects and a hostname-only URL policy (HIGH).** Informs used `http.DefaultClient` (follows redirects, honours environment proxies) and the set-adopt guard compared host names only. Fixed: an owned client that never follows redirects, ignores environment proxies and has timeouts; set-adopt targets must match the configured URL exactly (scheme, host, port, path, after normalization) or an explicitly allowed URL (`WithAllowedInformURLs`). Tests with local servers show a redirect target and another port on the same host receive **zero** informs, including after adoption.
3. **Stale milestone table.** Corrected above (M2 and M3, and M1's wording).

The reviewer also noted that `-ack-isolated-controller` is an operator promise, not evidence. It cannot be made into proof, so two technical backstops were added: `lab` refuses a controller address outside private/loopback/link-local ranges unless `-ack-public-controller` is given, and refuses any address listed in `controller.production_hosts` (the maintainer's local config) with no override; production entries given by name are resolved and an unresolvable entry fails closed. Tested, including that a listed production controller receives zero informs.

Not shown: any of this against a real controller.

## 2026-11-13: M0 harness (not yet run)

Added `preflight`, `lab -capture-dir/-report`, `capture-check` and the run sheet (docs/archive/12). Tests cover report arithmetic, preflight refusals, and a full synthetic lab run whose capture and report contain no MAC/IP/SSID/key. A scanner false positive (12-digit decimal counters flagged as MACs) was found by that test and fixed. `make ci` green.

Not shown: any run against a real controller.

## Definition-of-done check (AGENTS.md)

1. Local tests, exact commands in README: **done**.
2. One model adopted in an isolated controller with evidence: **not done**.
3. Fixture-to-inform mapping test for at least one port or radio: **done for ports and radios** (CX: synthetic fixture; Mist: the vendor's official example payloads; some key names unverified, see 10 §4 and §6).
4. No production endpoint in default config; unsafe write settings rejected: **done**.
5. No silent assumptions about 24SR10 uplinks / AP47 2.4 GHz MIMO: **uplinks handled explicitly** (mapping header, never reports 100G, tests). AP47 not started.

### 2026-11-13: M0 run on an isolated real controller (fixtures only, no CX or Mist)

- **Controller:** UniFi Network Application **10.6.109** (`linuxserver/unifi-network-application:10.6.109-ls154`, MongoDB 8.0.38) in rootless Podman on a dedicated lab guest. Inform published on guest loopback only; discovery not published. The controller is **not** the production UDM SE; the production address was listed in `controller.production_hosts` so `lab` would refuse it.
- **Build:** Go 1.27.4 (checksum-verified download) on the lab guest, commit `c94f845`. gofmt, `go vet` and `go test ./... -count=1` pass there (no `-race`; that was not run). `scan-identifiers` is clean over 163 files (run from a temporary git repo created from the tree). Note: the Windows checkout has CRLF line endings, which makes gofmt and the golden tests fail there; staging from `git archive` gives LF.
- **Preflight:** all PASS (config, lab mode, private controller address, inform port reachable, both persona model codes).
- **Command:** `lab -fixture testdata/aoscx/synthetic-24sr10.json -map mapping/cx6300m-24sr10-to-eav-xg-24-poe.yaml -with-ap -mist-fixture testdata/mist -ack-isolated-controller -ack-unadopted-model-code -state-dir ... -capture-dir ... -report ... -metrics-addr 127.0.0.1:9109 -duration 75m`, device IPs from the RFC 5737 documentation range. No CX, no Mist, no live source.
- **Adoption:** both devices showed as pending in the controller UI (owner observation). The maintainer adopted them; the sidecar logged `set-adopt`/authkey received and `adoption handshake complete -> CONNECTED` for both about 10 s after adoption. Controller models USWF001 (EAV-XG-24-PoE) and UAPA697 (E7) were adopted and the controller sent `setparam` to both; the maintainer reported no "unsupported" state, but whether the UI shows the right model name and icon was not asked or recorded.
- **Soak (run report):** 1h15m run; each device 7m31s PENDING (waiting for the maintainer), 11s ADOPTING, **1h7m18s continuously CONNECTED**. Controller replies: `noop` 336, `setparam` 2 per device; **no upgrade, reboot or provision command**. The report's gate line for the 60-minute clock: YES for both.
- **Restart (A5):** same command with the same `-state-dir`. Both devices logged `restored adoption from the state store`, and went CONNECTED in the same second with HTTP 200; no PENDING state, no re-adoption; 12 min run, 1 s ADOPTING, replies `noop` 35/36 and `setparam` 2.
- **Controller downtime (A6):** controller stopped 18:26:56 and started 18:30:56 (4 min) during the restart run. Informs failed with `connection refused` for the whole outage, then HTTP 503 while the controller started (18:31:05 and 18:31:11), then HTTP 200 at 18:31:25 (AP) and 18:31:31 (switch): about 30 to 35 s after the start, no manual action, no re-adoption. One extra `setparam` followed.
- **Harness limitation found:** the run report and `/healthz` kept the devices in `CONNECTED` for the whole outage (the 12-minute run is reported as 11m59s continuous CONNECTED). The tracker reflects adoption state, not inform success, so a downtime leg cannot be read from the report. What the controller UI showed during the outage was **not recorded**. The 60-minute gate verdict also measures the emulator's state, not the controller's view.
- **Owner observations in the UI (not independently checked):** updates available shown for both devices; the E7 reports no WiFi networks (the controller had none defined, cause not verified); 6 GHz shown as prohibited for the UK country setting (cause not verified); the switch shows active ports but no clients (the fixture carries port state only).
- **Not recorded:** how the 24 RJ45 + 4 high-speed + port 29 panel is drawn and how rows without `up` render; whether the E7 shows three radios or any VAP/station rows; the controller's view of both devices during the downtime leg.
- **Capture:** `capture-check` passes on the directory (two files, no real-looking MACs, addresses, keys or credentials).
- **Safety:** the controller was never given a real device MAC; no real device was adopted. The controller admin credential was created by the maintainer and not used by the agent.
- **What this proves:** a real controller accepts and adopts both persona codes, holds them connected for over an hour with only routine commands, and resumes them after a sidecar restart and a controller outage.
- **What this does not prove:** the UI rendering items listed above, behaviour with live CX or Mist data, behaviour on the production controller, or what a controller restart looks like from the UI.

### 2026-11-13: fix for the harness limitation found in the M0 run (code only, not re-run on a controller)

The run report and `/healthz` kept CONNECTED through the 4 minute controller outage because they reported adoption state. Added per-device reachability: an inform counts as a success only for HTTP 200 that decodes, or HTTP 404 while still pending; connection errors, redirects, 5xx and undecodable replies are failures, and the device reports UNREACHABLE after 3 failures in a row (`emu.UnreachableAfter`) and recovers on the next valid answer. The run report, `/healthz` and `sidecar_device_state` now use it (new state value UNREACHABLE, new metric `sidecar_inform_consecutive_failures`). Tests: connection-dropped and 503 outage with recovery, pending 404 is not an outage, and a lab-level test.

Not shown: A6 re-run on the real controller. Until then the earlier A6 conclusion rests on the logs only.

### 2026-11-14: re-run with outage reporting, pinned-leaf TLS, and live read-only acceptance

Commit under test: `74a055a` plus the pin change (D-051). Controller: UniFi Network 10.6.109, isolated lab guest. Switch and AP are the real CX 6300M and Mist AP47, read-only.

- **Offline suite (lab guest, Go 1.27.4):** gofmt, `go vet`, and `go test ./... -count=1` pass for all 19 packages, including 7 new pin tests (a no-SAN certificate fails normal verification; the matching pin is accepted in plain, upper-case and colon forms; a different certificate is refused with no request sent; expired and not-yet-valid certificates are refused; bad pin formats and pin plus CA are rejected; `InsecureSkipVerify` is confined to `internal/aoscx/pin.go`). `-race` was not run (no C compiler on the guest). `scan-identifiers` clean over 169 files; `capture-check` passes on all 5 capture files.
- **Why a pin (D-051):** the CX's default certificate is self-signed with no SANs, so no trust anchor can make Go name verification pass. First live acceptance run without the pin: **10 passed, 1 failed** (`C1`: `x509: cannot validate certificate ... doesn't contain any IP SANs`). The maintainer declined to issue a certificate on the production switch and directed a code change instead.
- **Pin residual risk:** the fingerprint was taken from the certificate the switch presented to the lab guest. The certificate's CN carries a serial that matches the switch serial on record, which corroborates but does not prove it; it was **not** confirmed on the switch itself. A man-in-the-middle at that first fetch would have been pinned. Re-pinning is needed after a factory reset or certificate regeneration. The fingerprint and serial are deliberately not recorded here.
- **Live read-only acceptance with the pin: 16 passed, 0 failed.** `G1` write-guard control; `C1` layout matches the 24SR10 shape (28 interfaces, 28 mapped); `C1b` every port reports link state; `C1u` uplink 1/1/25 up at 10000 Mb/s; `C1p` port 1/1/1 PoE delivering (17.6 W); `C4` 21 counters compared, 19 increased, none went backwards; `C3` 1 CX login (login and logout are the only non-GET calls the client can make); `B1` 28 of 28 Mist port names matched (the `1/1/N` assumption holds); `B1c`, `B1d` switch connected and fresh; `B2u`, `B2p` as above through Mist; `B3c` 56 counters, none backwards; **`X1` CX and Mist agree on link, speed and PoE for all 28 comparable ports**; `D1c` AP connected; `D1` three radios (2.4, 5 and 6 GHz); `D1x` 5 of 5 site clients attributed to the AP (counts only); `B4` 5 Mist API requests.
- **Credentials note:** the Mist token used is an org-admin token, not read-only as the test plan assumed. Only GET requests were sent (the client cannot send others; `G1` proves the guard), 5 in total.
- **A4 soak (re-run, fixed harness):** 1h15m run, both devices **1h14m59s continuously CONNECTED**, 2 state transitions (ADOPTING then CONNECTED), **0 UNREACHABLE**, controller replies `noop` 375 (switch) and 373 (AP) with no `setparam`, upgrade, reboot or provision. Gate line: YES for both.
- **A5 restart:** each run in this session started from the same `-state-dir` and logged `restored adoption from the state store`; both devices were CONNECTED within a second with no PENDING state and no re-adoption.
- **A6 controller downtime (fixed harness, with a report):** 12 minute run; controller stopped at +180 s for 4 min 5 s. The switch entered UNREACHABLE at +202 s and the AP at +216 s (about 3 failed informs), and `/healthz` was `unhealthy` throughout. After the controller started, `/healthz` was `ok` again within 30 s; the report shows UNREACHABLE 4m10s (switch) and 4m0s (AP), then CONNECTED at +452 s and +456 s with no manual action and no re-adoption. Controller replies stayed `noop`/`setparam`. This closes the harness limitation found on 2026-11-13. An earlier 15 minute attempt the same day was cut short by starting the soak, so it has no report; its `/healthz` samples agreed.
- **Not observed:** what the controller UI showed for each device during the outage; UI rendering of the switch panel and AP radios (owner: not required); the live AP and CX data flowing through the emulated devices (`lab -live-*`); a multi-hour observation; an independent third source for counters and PoE; anything about the production controller.

### 2026-11-14: write path built (code and fake-switch tests only; no real write performed)

`cx-write`, `internal/writeguard` and the PATCH allowlist were added after the maintainer approved read-write. Tested against a fake TLS switch: apply and verify, dry run sends nothing, an ACK that does not change state is caught by read-back and reverted, zero PATCHes reach the switch for the uplink, LAG members, 1/1/1 (default), unknown kinds, bad values, extra fields, query strings and other paths, and a read-only session cannot PATCH at all. The REST property names come from the v10.13 reference, not from a real switch of this firmware: the first real write is the verification of them. Not shown: any write to the real CX; Mist writes (not built); the controller-command to CX-write mapping (not built, needs an observed controller command).

### 2026-11-14: group F write legs on the real CX (F1, F2, guard negatives)

Commit under test: `48560e7` (offline suite, gofmt, vet and the identifier scan pass on it on the lab guest, 175 files). Tool: `cx-write` through `internal/writeguard`, run on the lab guest against the real switch, audit-logged to `cx-write-audit.jsonl` (mode 0600, 9 entries after these runs). Write access is the maintainer's approval recorded in AGENTS.md, confirmed by the maintainer in chat on 2026-11-14.

- **F1 description (observed, PASS):** port 1/1/12 (admin-down, never linked). Dry run printed the change and wrote nothing. Apply: `APPLIED and verified by read-back` (previous value empty), held 30 s, `restored ... and verified`. Not observed: the same value appearing in Mist or a CX CLI during the hold.
- **F2 admin (observed, PASS):** port 1/1/12, `admin=up` then restored to `down`; dry run, apply verified by read-back, restore verified.
- **F2 PoE (observed, PASS):** port 1/1/3 (a PoE monitoring sensor; checked in NetBox first and chosen because losing it for a minute is harmless; the AP port 1/1/1 and the phone port 1/1/7 were left alone). `poe=off` applied 14:21:23 UTC, verified by read-back, held 90 s, restored to `on` and verified. A final read-only probe showed the port delivering again (2.9 W against 4.5 W before: the device had re-started) and ports 1/1/12 and 1/1/25 unchanged.
- **Guard negatives (observed, 13 of 13 refused, nothing written):** port 1/1/25 (uplink) with and without `-allow-port`; 1/1/27 and 1/1/28 (LAG) including with `-allow-port`; 1/1/26; the AP port 1/1/1 without `-allow-port`; a non-allowlisted property (`vlan`, `mtu`); an invalid admin value; a 65-byte description; an out-of-range port; a path-like port name; and a missing `-ack-write-access`. All exited non-zero with a specific policy reason. Deliberately **not** tested: an `-apply` against the uplink, because a guard failure there would take down the production uplink; policy and transport refusal are covered by unit tests.
- **Finding:** NetBox describes port 1/1/24 as "spare, administratively down", but the live switch has it admin-up, link up at 1 Gb/s and delivering 9 W. Something is plugged in. NetBox needs reconciling (not changed here; the port was not touched).
- **Capture note:** the capture recorder keeps the first 20 inform bodies per device and then every 30th (`internal/capture/recorder.go`). During a live run this left a 130 s window with no recorded switch informs that coincided with the writes. The journal shows informs and controller replies continuing and both devices CONNECTED throughout, so this is sampling, not a stall, but it means such a capture cannot show a change made later than the first minutes of a run. Reflection of a switch change in the emulated device's `port_table` is **not yet observed** (see the next entries).
- **Not done:** F3 (the controller-command to write mapping) needs docs/15, which needs controller changes made through the controller's login; Mist/AP writes are not built.

### 2026-11-14: AP write path built and run on the real AP (LED, group F)

Built `ap-write` (`internal/mist/write.go`, `internal/writeguard/ap.go`, `internal/safety` `WithPUT`). Unit tests with a stateful fake Mist server: 10 writeguard tests (dry run writes nothing; apply, verify, revert; exact restore of an existing setting; a replacing PUT is detected and names the lost keys without values; a null the device already had is restored as null; an unknown inherited value fails the revert loudly; audit has no identifiers and is mode 0600; policy denial does nothing; AP lookup by MAC) plus transport tests proving only the exact LED PUT to the exact device can leave the process (other device, other site, other path, query string, extra or nested keys, bad brightness, POST, PATCH, DELETE and a path-traversal form are all refused), and `WithPUT` in `internal/safety`. gofmt, vet and all 20 packages pass on the lab guest; identifier scan clean.

- **Endpoint and schema verified** against the official Mist OpenAPI (2610.1.0): `updateSiteDevice`, `device_ap.led` (`enabled` boolean, `brightness` 0 to 255). Not stated by the spec: whether the PUT merges. Observed below.
- **Real AP, first cycle (observed):** the AP had no device-level `led` setting (it inherits the site setting: enabled, brightness 255). Dry run wrote nothing. Apply `led=off`: read-back showed `enabled: false` and **all other device settings unchanged (the PUT merges)**; a full device backup was written (file mode 0600, directory 0700); the AP's live stats showed the new effective state on the first poll. Held 60 s, then reverted by `{"led": null}`, which the first version of the tool reported as a clean removal.
- **Defect found by an independent GET after that cycle:** Mist had **stored a literal `"led": null` key** (the device went from 23 to 24 keys) and the AP's effective LED in live stats read `null` instead of enabled/255. The tool had treated null as absent, so its verification was wrong. The AP stayed connected throughout.
- **Corrective action (observed):** `led=on` through the same path restored a defined state: independent read showed device `led` = `{enabled: true}` and live stats `{enabled: true, brightness: 255}`, the same effective state as before the test; all other settings unchanged.
- **Fix:** null is never written to clear a setting; a key that is present with null counts as a device-level value; a revert on an AP with no device-level setting writes an explicit value equal to the inherited one and reports `override_left`; an unknown inherited value fails the revert and says to repair by hand. D-052 records this.
- **Real AP, second cycle with the fixed tool (observed):** before = device-level `{"enabled":true}`; apply `led=off` verified by read-back, all other settings unchanged; held 60 s; `restored the AP's previous device-level LED setting exactly (verified)`. Independent read afterwards: device `{enabled: true}`, live stats `{enabled: true, brightness: 255}`, AP connected. Audit log: 7 entries across the session, mode 0600; 3 device backups.
- **Refusals (observed, 9 of 9, no network contact):** missing `-ack-write-access`; kinds `brightness`, `name`, `radio`, `wlan`; values `dim`, `ON`, empty; and a malformed `-set`.
- **Residue left on the AP:** an explicit device-level LED setting `{enabled: true}` where there was none. It is equal to the inherited value, so the AP behaves as before; Mist offers no allowlisted way to delete it. The maintainer can remove it in the Mist UI if they want the AP to inherit again. Not recorded here: the AP's identifiers.
- **Not observed:** whether the physical LED actually went dark (live stats showed the setting; nobody looked at the AP); the Mist org audit trail.

### 2026-11-14: live data through the emulated devices, Mist versus CX source, and staleness (checklist items 1 and 2)

Build: the `48560e7` tree plus the pin mode (offline suite, gofmt, vet and identifier scan green on the lab guest, 175 files). Controller: UniFi Network 10.6.109 on the isolated lab guest. Switch and AP are the real CX 6300M and Mist AP47, read-only except where a `cx-write` PoE cut is stated. The Mist token used is the org-admin token noted earlier; only GETs were sent by the lab itself.

**Run 1: CX-direct switch + live Mist AP, 62 minutes (PASS).** Both devices continuously CONNECTED for 1h1m59s, 2 state transitions, **0 UNREACHABLE**, 0 stale lines after warm-up, controller replies `noop` 308 (switch) and 312 (AP) plus one `setparam` each; `source_aoscx` and `source_mist` healthy throughout, poll failures 0; `capture-check` passes. Values compared with a fresh `probe-aoscx` and a fresh Mist read (first settled inform of the run against the live data a few minutes later): port 1/1/1 up at 10000 with PoE 17.39 W (CX 17.4 W); 1/1/3 up at 1000, PoE 4.47 W (CX 4.0 W, the sensor's draw varies); 1/1/12 down, PoE disabled, 0 W; 1/1/24 up at 1000, 9.01 W (CX 9.0 W); 1/1/25 up at 10000 and flagged as the uplink; 1/1/27 and 1/1/28 up at 25000; counters only ever increased between the two reads. 18 ports were down; 17 of them carried **no** counters (unknown, not zero) and the one with counters was a port that has had traffic. AP: three radios with channels 11 (20 MHz), 149 (40 MHz) and 5 (80 MHz), identical to Mist's radio stats; two VAP rows; Mist reports 5 clients. `tx_power` is 0 on both sides; whether Mist's 0 means "unknown" is **not established**.

**Run 3: live reflection, CX path (observed).** An 8-minute CX-direct run; PoE was cut on 1/1/3 through `cx-write` at +20 s (verified, restored after 60 s). The emulated switch's port table showed `poe_enable` false, `poe_power` 0 and link down at +45 s, within one 30 s CX poll, and the port back at +106 s with the power ramping 1.9, 3.0, 4.1 W as the sensor re-booted. Report: both devices CONNECTED for the whole run, 0 UNREACHABLE.

**Run 2: Mist-sourced switch + live Mist AP, 62 minutes (PASS, with findings).** Both devices continuously CONNECTED for 1h1m59s, 0 UNREACHABLE, controller replies `noop` 308 and 313 only, both sources healthy and fresh, `capture-check` passes. Link state, speed and PoE draw for the five compared ports match the CX. Differences from the CX path, all observed:
- **PoE disabled is not reflected.** The same PoE cut (at +30 s for 90 s) appeared as link down only from +119 s to +167 s (about 90 s late and a shorter window), and `poe_enable` stayed true and `poe_power` stayed at the stale 4.08 W throughout. Use the CX-direct source for PoE.
- All 18 down ports report byte counters of **0** (the CX path reports none for never-linked ports). Whether Mist's 0 is a measurement is not established.
- The `enable` field is absent on up ports (the CX path sets it).

**Staleness (item 2).**
- *First Mist attempt: INVALID, no conclusion.* The block resolved Mist's hostname once and rejected only that one address; the API sits behind rotating addresses, the lab kept polling successfully (0 failures) and nothing degraded.
- *Mist blocked from the lab user (all public TCP 443 rejected for 150 s; counted hits 3):* `source_mist` unhealthy at +65 s, consecutive poll failures 1 then 2; the AP kept its last real values until +175 s and then reported **no channels, no VAP rows and no client count** (unknown, not zero). The CX-fed switch was unaffected. Health returned to ok 91 s after the block was lifted (poll back-off). The gap between health and degradation is by design: telemetry degrades after at least three missed poll intervals (`effectiveMaxAge`; Mist is polled every 60 s), while the health check uses one minute.
- *CX blocked (the switch address, TCP 443, 150 s; counted hits 4):* poll failures rose to 3, `source_aoscx` unhealthy at +96 s; from +95 s **every compared port carried no `up`, speed, PoE or counter field** (unknown, not down and not zero); the Mist-fed AP was unaffected; real values returned in the capture after the block (+345 s) and health was ok again 91 s after it was lifted.
- In every case both devices stayed CONNECTED and the controller received only `noop`: staleness shows as missing fields, not as a connectivity event. The nft table used for the blocks (`sidecar_b3`) was deleted after each run and verified absent; 0 tables remain.

**Housekeeping.** `capture-check` passes on all 7 capture directories; the identifier scan is clean over 175 files; credential files on the lab guest were blanked (not deleted) after the runs; the CX and AP write audit logs are mode 0600.

**Not observed.** What the controller UI showed during the staleness windows (nobody was looking); the physical state of the AP LED; behaviour with the real controller of record (only the isolated lab controller was used); a multi-hour run.

### 2026-11-15: capture recorder keeps changed informs (code and unit test only)

Response to the capture note in the group F entry: sampling (first 20, then every 30th) could hide a state change made late in a run. The recorder now also keeps any inform whose sanitized content, with counters, clocks and load figures removed, differs from the last recorded one for that device. Tested: a late PoE change is recorded exactly once; counter-only changes are still sampled. Not run on a real controller yet.

### 2026-11-15: controller intent to CX writes built on the device protocol (code and tests only)

First built as a polling client of the controller's web API; removed as the wrong layer. Now the emulator hands the controller's `setstate` message to a sink and `lab -cx-writes` applies allowlisted CHANGES to `port_overrides` through writeguard (D-053). Tested: baseline then change then restore with a fake switch; identical re-sends and a setstate without `port_overrides` write nothing; unsupported keys are reported; uplink, LAG, unmapped and AP ports never receive a write; a dry run sends no PATCH; provisioning restored after a restart is the baseline and a change made while the sidecar was down is applied; the sink never blocks the inform loop; the emulator hook delivers only `setstate`. NOT shown: any real `setstate` from a real controller. The shape and the key names are unverified until one is captured.

### 2026-11-22: review findings on the write paths and capture fixed (code and failure-injection tests only)

An external review carried seven review findings (2026-11-14/15). Each was checked against the code; **all were correct**. Fixed (D-054): audit fails closed in the CX and AP writers (zero writes without a usable, verified audit destination and a synced intent record; halt if the result cannot be recorded); recovery has its own bounded context and a revert is reported only after a read-back shows the previous value; the AP LED write refuses before any PUT when it could not be undone; AP backups never overwrite each other; `-revert-after` documented as a foreground timer with `cx-write -recover` for crashes; full-reply captures are local-only with IPv6 and domain redaction and a check that refuses them until reviewed; capture change detection no longer drops `radio_table_stats`; the README status now reflects this log. Tests: unwritable/missing/symlinked/group-readable audit and backup paths with zero writes, intent-before-change ordering, ACKed-but-ignored revert not reported as reverted, cancelled caller context, pending-revert recovery, radio stats change recorded while counter-only changes are not. NOT shown: any of this on the real CX or AP; the earlier live write runs (2026-11-14) predate these fixes and did not exercise these failure modes.

### 2026-12-06: the read-only commission compatibility validation (isolated controller views/commands and real-gear read-only cross-checks)

Starting commit under test: **`1f2fe22a14b5b16dae0148fd7779672cddd3aa77`** (`claude/brave-ride-5fiokl`). Historical results from 2026-11-13/14 (60+ minute soaks, outage recovery, earlier hardware write runs) are retained above as historical evidence; everything in this entry was **newly observed on 2026-12-06 UTC** under the read-only commission's read-only hardware boundary (zero real-device writes, zero production controller informs).

#### Execution environments and roles

- **Assigned workstation:** employer-managed macOS 27.2.1 (`arm64`) endpoint (`Python 3.9.6` / `3.14.10`, `git 2.56.1`, `curl`; no local Go or container runtime installed/cached). Used for repository inspection, offline static/hygiene verification, and documented read-only HTTPS `GET` cross-checks.
- **Isolated test controller guest (owner-approved scoped SSH for fixture-only Legs 1–3):** disposable Ubuntu Linux `6.8.0-149-generic x86_64` VM with `go1.27.4 linux/amd64` (`gcc` absent) and UniFi Network Application **`10.6.109`** (`atag_10.6.109_36013`, `lscr.io/linuxserver/unifi-network-application:10.6.109-ls154`, MongoDB `8.0.38`) in rootless Podman. Inform (`TCP 8080`) bound to guest loopback (`127.0.0.1:8080`) only; discovery (`UDP 10001`) not published; guest egress firewall rejects RFC1918 destinations.
- **Approved read-only real targets:** production UniFi gateway/controller (read-only API attempt only; never informed), production Aruba CX 6300M 24SR10 (`AOS-CX FL.10.18.1002`), and Mist cloud (`GC3` region, AP47 on `0.15.35064` + monitor-only CX switch view).

#### Leg 1: Offline baseline (`2026-12-06T20:10:28Z`–`20:36:12Z`)

| Check | Status | Expected vs actual | Next action |
|---|---|---|---|
| Workstation `make ci` (cached tools only) | **BLOCKED** | Expected Go 1.24+; actual `gofmt: command not found` / `go: No such file or directory` on managed macOS workstation (installing outside toolchains out of bounds). Offline Python check of `identscan` rules (196 files, 0 findings), 11 JSON fixtures, `inbox` (0 open, 10 closed), and `config*.example.yaml` invariants passed. | Run Go suite on isolated Linux lab guest (completed below) or install approved Go 1.24+ on workstation. |
| Isolated lab guest Go suite (`GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off`) | **PASS** (non-race) / **BLOCKED** (`-race`) | `gofmt -l .` PASS; `go vet ./...` PASS; `go test ./... -count=1` **PASS across all 21 packages** (`cmd/controller-sidecar` 33.85 s, `internal/emu` 4.94 s, all others <0.5 s). `-race` failed with `go: -race requires cgo; enable cgo by setting CGO_ENABLED=1` (`gcc` not installed on guest). `scan-identifiers` clean (196 files); `inbox -check` clean (`0 open, 10 closed, 0 invalid`); `validate-config config.example.yaml` PASS. | Keep CI GitHub Actions (`ubuntu-latest` with `gcc`) as the `-race` gate, or preinstall `gcc` in lab image recipe. |
| Lab config & `preflight` check | **PASS** | Local lab config verified before start: `mode: lab`, `read_only: true`, `inform_url: http://127.0.0.1:8080/inform`, `discovery: false`, `production_controller_allowed: false`, `production_hosts` populated, `sources.aoscx.enabled: false`, `sources.mist.enabled: false`, `allow_http_mutations: false`. `preflight -ack-isolated-controller` passed all 7 checks. | None. |

#### Leg 2: Isolated adoption, sidecar restart, and live controller view (`2026-12-06T20:42:27Z`–`21:05:43Z`)

- **Fixture bring-up & sidecar-only restart (`PASS`):**
  - Run 1 (`20:42:27Z`, 35 s, fixtures only, RFC 5737 device IPs `192.0.2.11` / `192.0.2.12`): both personas (`USWF001` and `UAPA697`) restored adoption keys from state, reached `CONNECTED` in `1.00 s` (`HTTP 200`), held `CONNECTED` for the full 34 s, and received only routine replies (`setparam=1` setting inform intervals `12 s` switch / `10 s` AP, `noop=2` switch / `noop=3` AP). `capture-check` PASS.
  - Run 2 (`20:43:03Z`, 35 s, sidecar-only restart against same state dir): both devices reached `CONNECTED` in `1.00 s` with `controller_replies: [noop=4]` each—zero re-adoption, zero reprovision loop, zero upgrade loop. `capture-check` PASS.
- **Controller live device/UI data model (`GET /api/s/default/stat/device`, `GET /v2/api/site/default/device`, `GET /api/s/default/stat/sta` at `21:05:43Z`, controller `10.6.109`):**
  - **Model acceptance (`PASS`):** `v2/api/site/default/device` lists `USWF001` with default display name `"EAV XG 24 PoE"` (`state: 1`, `adopted: true`, `unsupported: false`, `model_incompatible: false`, `upgradable: true` -> `7.6.11.17272`) and `UAPA697` with `"E7"` (`state: 1`, `adopted: true`, `unsupported: false`, `model_incompatible: false`, `upgradable: true` -> `8.8.14.20179`).
  - **EAV (`USWF001`) 29-port layout & PoE (`PASS`, with port-29 OOB side effect):** `stat/device.port_table` contains all **29** ports:
    - Ports `1–24`: `media: "GE"`, `poe_caps: 7`, `speed_caps: 1048623`. Fixture link, speed (`10000` on ports 1 & 5, `2500` on port 2, `1000` on port 6), byte counters, `enable: false` (port 4), and PoE fields (`poe_enable`, `poe_good`, `poe_power`: `23.1` W on port 1, `7.4` W on port 2, `0` W on port 3, `4.2` W on port 6) **all populate directly in `stat/device.port_table`**.
    - Ports `25–28`: `media: "SFP28"`, `poe_caps: 0`, `speed_caps: 1057120`, controller-assigned default names `"QSFP28 1"`..`"QSFP28 4"`; port 25 shows `is_uplink: true, up: true, speed: 10000`, port 26 `enable: false, up: false`, ports 27–28 `up: true, speed: 25000`.
    - Port `29` (unobserved in fixture, no `up` or `speed` sent): controller renders it with `"name": "MGMT"`, `"oob": true`, `"enabled": true`, and omits `up` and `speed` (not fabricated as up or down). **Side effect:** adoption also initializes `oob_port_config: [{"enabled": true}]` on the switch document while `switch_caps` lacks `UNIFI_SWITCH_CAP_OOB_PORT` (`536870912`), which breaks `PUT /api/s/default/rest/device/{_id}` (see Leg 3).
  - **E7 (`UAPA697`) radios & wired port (`PARTIAL`):** `port_table` shows 1 port (`port_idx: 1, up: true, speed: 1000, full_duplex: true, is_uplink: true`). `radio_table` carries all 3 radios (`wifi-ng` `nss: 2`, `wifi-na` `nss: 4`, `wifi-6e` `nss: 4`). In `radio_table_stats`, `wifi-na` (5 GHz, which has 1 client in the Mist fixture) shows `state: "RUN", channel: 36, tx_power: 17, num_sta: 0`, whereas `wifi-ng` (2.4 GHz, 0 fixture clients) and `wifi-6e` (absent from official Mist 2-radio example fixture) show `state: "INIT"` without channel/power.
  - **Client rows (`FAIL` / `NOT OBSERVED` in controller client view):** Despite the Mist fixture sending 1 VAP (`essid: "Live_demo_only"`) and 1 station in `sta_table`, the controller reports `stat/sta` `count: 0`, `UAPA697.vap_table: []`, and `UAPA697.num_sta: 0` (the controller drops/ignores `vap_table` entries that do not correspond to a controller-provisioned `wlanconf` VAP).
  - **Browser pixel/DOM rendering (`NOT OBSERVED`):** Desktop browser automation is prohibited on the managed workstation; observations above come from the controller's live `v1`/`v2` UI backing endpoints.

#### Leg 3: Controller-originated command captures (`2026-12-06T21:05:41Z`–`21:15:23Z`, in progress: follow-up switch override check)

 Full details and sanitized command bodies are recorded in [docs/15-controller-commands.md](15-controller-commands.md). Key findings against `docs/10` D-053:

1. **D-053 `setstate` assumption refuted on `1f2fe22` personas (`FAIL` vs D-053 expectation, `OBSERVED` actual protocol):** UniFi Network `10.6.109` **never sent `_type: "setstate"`** for any switch or AP change. Every configuration push (switch `force-provision`, E7 radio channel/width/power change, throwaway WLAN create/disable, E7 rename) arrived as **`_type: "setparam"`** carrying `cfgversion`, `mgmt_cfg`, and multiline **`system_cfg`** (`# unifi` `key=value` text), because both personas advertise `slimcfg_caps: 0`. Consequently, `emu.WithSetstateSink` and `internal/intent` receive **zero** events from a real `10.6.109` controller.
2. **Default `USWF001` rejects all `PUT /api/s/default/rest/device/{_id}` edits (`FAIL`):** Attempting EAV port description (`S1`), PoE `off`/`auto` (`S2`), port `forward: "disabled"` (`S3`), speed/isolation (`S4`), and switch rename (`S5`) on the unmodified adopted `USWF001` all returned **`HTTP 400 {"meta":{"rc":"error","msg":"api.err.OobPortNotSupported"}}`** and emitted only `noop` replies. Cause: `USWF001`'s 29-port layout causes `10.6.109` to attach `oob_port_config: [{"enabled": true}]` at adoption, which fails controller validation because `USWF001` does not set `UNIFI_SWITCH_CAP_OOB_PORT` (`536870912`) in `switch_caps`.
3. **Top-level `_type: "reboot"` and `mesh-halt` mismatch (`FAIL` in `inform.Session.Apply`):** Restarting either synthetic device via `cmd/devmgr {"cmd": "restart"}` sends **`{"_type": "reboot", "reboot_type": "soft", ...}`** (top-level `_type`, not `_type: "cmd"`), which `inform.Session.Apply` logs as `ignoring unknown response _type "reboot"`; restarting the switch also sends `{"_type": "cmd", "cmd": "mesh-halt", "timeout": 600}` to the AP. `set-locate` and `unset-locate` arrive as `_type: "cmd"`.
4. **Full-reply capture defects (`FAIL`):** `Sanitizer.freeTextFull` (`hostRE`) rewrites dotted `system_cfg` property keys (e.g. `*.name`, `*.status`, `*.channel`) into `host-<hex>.invalid`, and leaves 32-hex device keys inside `system_cfg` multiline strings, causing `capture-check -reviewed-full` to fail with 7 findings.

#### Leg 4: Real-gear read-only cross-checks (`2026-12-06T20:16:47Z`–`20:24:10Z`)

- **Go CLI probes on workstation (`BLOCKED`):** `go run ./cmd/controller-sidecar acceptance` / `probe-*` could not run directly on the managed macOS workstation (`go` absent; copying real credentials onto the lab guest avoided to guarantee zero real identifiers/secrets on the lab VM). Equivalent read-only HTTPS `GET` checks (plus the single D-024 AOS-CX session `POST /rest/v10.18/login` and verified `POST /rest/v10.18/logout` -> `HTTP 200` after checking the leaf certificate's exact hardware serial and validity window) were executed directly against the documented endpoints.
- **Real UniFi controller (`BLOCKED` at API authentication):** Checked all 5 labelled keys in the synced custody file (`mode 0600`) against the local console endpoint (`/proxy/network/integration/v1/sites`): TCP/TLS succeeded, and all 5 returned `HTTP 401 {"error":{"code":401,"message":"Unauthorized"}}`. Checked the documented Site Manager cloud fallback (`https://api.ui.com/v1/hosts` and `/v1/devices` -> `HTTP 200`, 6 consoles listed), and verified against NetBox inventory OUI/device records that the production Core UDM SE is not among the 6 consoles exposed to that cloud key. Minimum unblock action: owner mints a replacement local Network API key in UniFi OS Integrations and updates `core-41AR` in custody.
- **Real Aruba CX 6300M (`AOS-CX FL.10.18.1002`) vs Mist cloud (`GC3` monitor-only switch view, `last_seen` age `26.7 s`) (`PASS`, with two real-gear schema findings):**
  - All **28** physical ports (`1/1/1`–`1/1/28`) matched `1/1/N` naming in both sources (`cx_physical_1_1_ports: 28`, Mist `30` total including `lag2` and `mgmt`).
  - **Representative ports compared (100% agreement on link, speed, and PoE watts):**
    - PoE access port `1/1/1` (AP47): CX `link: up, speed: 10000 Mbps, poe_status: delivering, power_drawn: 17.88642 W` | Mist `up: true, speed: 10000, poe_on: true, power_draw: 17.88642 W`. (Also `1/1/7`: `1000 Mbps`, `4.40352 W` in both; `1/1/24`: `1000 Mbps`, `9.010816 W` in both.)
    - Live non-PoE access ports: `1/1/5`, `1/1/6`, `1/1/8` (`1000 Mbps`, PoE disabled in both) and `1/1/9` (`100 Mbps`, PoE disabled in both).
    - Down / admin-down ports: `1/1/2` (`shutdown`, PoE searching `0.0 W` on CX; `up: false, disabled: true` on Mist), `1/1/3` (`no shutdown`, unplugged, `Waiting for link`, historical `rx_bytes: 2676485810` / `tx_bytes: 19121917857` preserved identically in both), `1/1/12` (`shutdown`, PoE disabled in both).
    - Uplink & high-speed ports: `1/1/25` (`max_speed: 50000`, negotiated `10000 Mbps` in both; never overstated as 100G), `1/1/26` (`shutdown`, down), `1/1/27` & `1/1/28` (`max_speed: 25000`, negotiated `25000 Mbps` in both; `1/1/27` is LACP-blocked standby and `1/1/28` carries `~21.6 TB` RX / `~22.2 TB` TX).
  - **Finding 1 — `admin_state` vs `admin` / `user_config.admin` defect in `internal/aoscx`:** On live AOS-CX `FL.10.18.1002`, unplugged `no shutdown` ports (`1/1/3` and `1/1/4`, `error: "Waiting for link"`) return **`"admin_state": "down"`** while `"admin"` is `null` and `"user_config"` has no `"admin"` key; truly `shutdown` ports (`1/1/2`, `1/1/10–23`, `1/1/26`, `error: "Administratively down"`) return `"admin": "down"` and `"user_config": {"admin": "down"}`. Mist (`disabled: null` on `1/1/3`–`1/1/4`, `disabled: true` on `shutdown` ports) reflects true admin state, whereas `internal/aoscx` reads `admin_state` and falsely marks unplugged enabled ports as administratively disabled (`enable: false`).
  - **Finding 2 — `unknown != 0` byte counters:** Direct AOS-CX omits `rx_bytes`/`tx_bytes` (`null`) on all 16 never-linked ports (`1/1/2`, `1/1/4`, `1/1/10–23`, `1/1/26`) and omits `rx_bytes` (`null`) on LACP-blocked `1/1/27`, whereas Mist reports literal `0` for all of them.
- **Real Mist AP47 (`0.15.35064`, `last_seen` age `30.7 s`) (`PASS`):**
  - `status: "connected"`, `eth0: {up: true, speed: 10000, full_duplex: true}`, `eth1: {up: false, speed: 0}`, `led: {enabled: true, brightness: 255}`.
  - Three active serving radios: `band_24` (`usage: "24"`, ch `11`, `20 MHz`, `power: 0`, `num_clients: 1`, `noise_floor: -94`, `util_all: 37`), `band_5` (`usage: "5"`, ch `157`, `40 MHz`, `power: 0`, `num_clients: 5`, `noise_floor: -95`, `util_all: 8`), `band_6` (`usage: "6"`, ch `85`, `160 MHz`, `power: 17`, `num_clients: 2`, `noise_floor: -84`, `util_all: 3`). Notably, `power` is `17` dBm on 6 GHz while 2.4/5 GHz report `0`, showing Mist emits `0` on auto-power bands where effective EIRP/power is unset rather than an unavailable null.
  - Aggregate clients (`stats/clients`): `8` site total, `8` attributed to the AP47, all `8` fresh (`<= 600 s`), `by_band: {24: 1, 5: 5, 6: 2}` (exact match to `radio_stat.num_clients`), across `3` active `(band, BSSID, SSID)` triples.
- **Offline stale-data verification (`PASS`):** Verified in `internal/bridge` / `internal/render` and unit tests (`go test ./internal/bridge ./internal/render -count=1` on lab guest) that snapshots exceeding `maxAge` or `DeviceSilenceLimit` (`10m`) or `Connected == false` drop all observed port `up`/`speed`/PoE/counters (retaining only `port_idx`, `name`, `is_uplink`) and drop all AP radio channels/TX power/`vap_table` rows rather than reporting `0` or `down`.

### 2026-12-06: fixes from the the read-only commission evidence (code and unit tests only)

Source: a lab branch (test agent, isolated controller 10.6.109 and read-only real gear). Each finding below was checked against the code; all were correct. Changed (D-055): top-level `_type: reboot` handled; `unset-locate` and `mesh-halt` classified virtual-only; full-reply captures keep `system_cfg`/`mgmt_cfg` keys verbatim and redact key-shaped hex (the agent's capture-check had 7 findings and the host-name rule had rewritten dotted keys); AOS-CX admin state no longer treats `admin_state: down` alone as administratively disabled; Mist zero counters on down ports and radio power 0 are unavailable. Added an opt-in `-exp-switch-feature-caps` / `-exp-udapi-version` experiment for the OOB capability. NOT shown: that any of this changes behaviour on the real controller or gear; the intent path (`lab -cx-writes`) still receives nothing from 10.6.109 until rebuilt on `system_cfg`.

### 2026-12-06: re-verification on `fdca163` and refreshed production UDM SE read-only cross-check

Commit under test: **`fdca1639b2b0fd498e87692f0b87c93f4c11f895`** (`claude/brave-ride-5fiokl`).

#### Refreshed Leg 4a: Real production UniFi controller read-only check (`2026-12-06T22:19:11Z`, `PASS`)

After the maintainer supplied a refreshed local Network API key (`core-41AR` updated in custody; dead keys removed and backed up), the production UDM SE was queried read-only (`GET` only; zero informs, zero mutations):

- **Controller & OS versions:** UniFi OS **`6.1.36`**, UniFi Network Application **`11.1.61`** (`atag_11.1.61_38169`; gateway firmware `6.1.7.37215` / `UDMPROSE.al324.v6.1.7`, `uptime: 72132 s`). Note: the production controller (`11.1.61`) is one major release ahead of the isolated lab controller (`10.6.109`). In Site Manager (`https://api.ui.com/v1/hosts/{id}` -> `HTTP 200`), the console has `organizationManaged: true`, which explains why personal-scope Site Manager keys omit it from `/v1/hosts` and return `HTTP 403` on `/v1/connector/consoles/...`.
- **Adopted devices (`stat/device`, 2 devices):**
  1. `UDMPROSE` (`state: 1` connected, `adopted: true`, `num_sta: 46`):
     - `port_idx: 11` (`eth10`, `media: "SFP+"`, trunk facing CX 6300M `1/1/25`): **`up: true, enable: true, speed: 10000, full_duplex: true`**, `rx_bytes: 448806615237`, `tx_bytes: 484615766864` — **exact link/speed/duplex agreement with direct AOS-CX and Mist on `1/1/25` (`10000 Mbps`, full duplex)**.
     - `port_idx: 9` (`eth8`, `media: "2.5GE"`, WAN1): `up: true, enable: true, speed: 1000, full_duplex: true, is_uplink: true`.
     - `port_idx: 1–8` (`eth0–eth7`, copper RJ45) and `port_idx: 10` (`eth9`, SFP+ WAN2): all `up: false, enable: true`.
  2. `UAPA6A9` (`U7 Pro XG`, `version: "8.7.11.19419"`, `adopted: true`): **`state: 0` (disconnected/offline, `num_sta: 0`)** — **exact agreement with CX `1/1/2` (`admin: "down"`, `link_state: "down"`, configured `shutdown`)**.
- **Active client visibility (`stat/sta`, `46` total):** `43` reported as `is_wired: true` and `3` wireless; **all `43` wired client entries report `sw_port: 11` (`eth10`, the single SFP+ trunk from the CX 6300M)**, including wireless clients bridged onto Core VLANs by the Mist AP47 on CX `1/1/1`. This directly demonstrates the visibility gap on the production controller without an adopted switch/AP view.

#### Re-verification of `fdca163` fixes and OOB / `system_cfg` / client-row experiments (`2026-12-06T22:00:40Z`–`22:26:32Z`)

All checks below ran on the isolated `10.6.109` lab guest against exact commit **`fdca1639b2b0fd498e87692f0b87c93f4c11f895`** with fixtures only (`GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off`), and every controller/DB setting was restored and verified afterwards.

| Item | Status | Observed result (`fdca163`) | Next action |
|---|---|---|---|
| 1. Offline suite & `capture-check -reviewed-full` | **PASS** (non-race) / **BLOCKED** (`-race`, no `gcc`) | `gofmt` PASS, `go vet ./...` PASS, `go test ./... -count=1` **PASS across all 21 packages** (`cmd/controller-sidecar` 33.76 s, `internal/emu` 4.97 s), `scan-identifiers` clean (197 files), `inbox -check` clean (`0 open, 10 closed, 0 invalid`). Fresh `-capture-full-replies` runs (`run-2a` and `run-2b`) both **PASSED `capture-check -reviewed-full` with `0` findings**, and `system_cfg` / `mgmt_cfg` property keys are preserved verbatim while `<redacted>` masks `unifi.key`, `switch.wevent.key`, `aaa.*.iapp_key`, and `wireless.*.authmode`. | None. |
| 2a. `-exp-switch-feature-caps 536870912` only | **PASS** | On an already-adopted `USWF001` (no forget/re-adopt needed), `stat/device.switch_caps` **immediately updated to `{"feature_caps": 536870912, "vlan_caps": 7}`** without `-exp-udapi-version`. `PUT /api/s/default/rest/device/{id}` for port 5 name returned **`HTTP 200 {"rc": "ok"}`** (no `OobPortNotSupported`), and configuration still arrived as **`_type: "setparam"` + `system_cfg`** (`138` lines: the 131 baseline lines plus 7 `switch.oob.*` lines). Both devices held `CONNECTED` (`42.3 s`, `0 UNREACHABLE`). | Promote `UNIFI_SWITCH_CAP_OOB_PORT` (`536870912`) onto `USWF001` without needing `udapi_version`. |
| 2b. `-exp-switch-feature-caps 536870912 -exp-udapi-version 2.0.0` | **PASS** | `PUT /api/s/default/rest/device/{id}` also returned **`HTTP 200 {"rc": "ok"}`**. Configuration **still arrived as `_type: "setparam"` + `system_cfg`** (`138` baseline lines, identical reply keys `_type, blocked_sta, cfgversion, mgmt_cfg, server_time_in_utc, system_cfg`; `stat/device.udapi_caps` remained `null`). Both devices held `CONNECTED` continuously for `663.2 s` (`0 UNREACHABLE`). Because `2a` alone suffices, claiming `udapi_version` is unnecessary. | Keep `-exp-udapi-version` off. |
| 3. Switch `system_cfg` diffs (`rows 1–10` on `fdca163`) | **PARTIAL** (`name`, `speed/duplex`, `rename` emit `system_cfg`; `poe_mode` & `forward: disabled` emit none; `LAG`/`mirror`/`jumbo` rejected `400`) | Verbatim diffs recorded in [docs/15](15-controller-commands.md): port 5 name changes `switch.port.5.name`; switch rename adds `resolv.host.1.name`; manual `1000/full` adds `switch.port.5.{autoneg,duplex,speed,ld_mode}`. **Critical gap found:** `poe_mode: "off"`/`"auto"` (`HTTP 200`) emits **zero PoE lines** in `system_cfg` (likely because `USWF001` advertises `hw_caps: 0`, lacking `UNIFI_HW_CAP_802_3AF/AT`), and `forward: "disabled"` (`HTTP 200` without a `portconf`) emits `noop` only (`switch.vlan.status=disabled`). `LAG`, `mirror`, and `jumboframe_enabled` return `HTTP 400` due to unset `switch_caps` bits. | Test `UNIFI_HW_CAP_802_3AF\|802_3AT` + switch VLAN/L2 cap bits on isolated controller before building `system_cfg` PoE/admin-disable intent parser. |
| 4. AP `system_cfg` diffs (`rows 14–16` on `fdca163`) | **PASS** | Verbatim diffs recorded in [docs/15](15-controller-commands.md): rename adds `resolv.host.1.name`; `wifi-na` channel/power changes `radio.2.channel` (`auto` -> `36`) and `radio.2.txpower_mode` (`auto` -> `medium`), while `ht: "80"` left `radio.2.ieee_mode=11naht40` unchanged (`UAPA697` has `radio_caps: 0`); WLAN create/disable adds/removes 130 `radio.*`, `aaa.*`, `wireless.*`, `bridge.*`, `netconf.*`, `ebtables.*` lines (`185 <-> 314`). | Deferred per D-053 / Mist `radio_config` notes. |
| 5. Client rows with matching `wlanconf` SSID | **PASS** | Creating a throwaway open `wlanconf` on `2g`+`5g` whose SSID matched the Mist fixture VAP's `essid` (with **non-matching BSSID**: fixture `5c:5b:35:...` vs synthetic AP `b2:f4:9b:...`) immediately populated **`stat/sta` (`count: 1`, `is_wired: false, radio: "na", channel: 36, rssi: -39`)**, `UAPA697.num_sta: 1`, `user-num_sta: 1`, and **`UAPA697.vap_table` (`count: 1`, `name: "wlan0", radio: "na", channel: 36, num_sta: 1, up: true`)**. **SSID match alone is required and sufficient; BSSID match is not required.** | Document that controller SSID definitions matching Mist SSIDs are required if client rows are desired in UniFi UI. |
| `_type: "reboot"`, `unset-locate`, `mesh-halt` (`fdca163`) | **PASS** | Verified live in `run-2b`: `unset-locate` and `mesh-halt` log `class=lifecycle disposition=ack-virtual`; top-level `_type: "reboot"` logs `reboot requested (emulated reboot)` instead of `unknown response _type`. | None. |
| Cleanup & restoration verification | **PASS** | Verified after stopping `lab` (`0` running `controller-sidecar` processes on guest): `admin_count: 1`, `shadow_exact: true`, `sw_name: ""`, `sw_po_len: 0`, `sw_oob_exact: true`, `sw_caps_exact: true`, `ap_name: ""`, `ap_rt_exact: true`, throwaway WLANs deleted (`wlanconf` count restored to `1` pre-existing entry). | None. |

### 2026-12-06: client insight built (code and fake-switch tests only)

Owner approved reading the CX MAC table, LLDP neighbours and client insights. Built D-056: reads, rendering (`mac_table`, `lldp_table`), `lab -cx-clients -ack-real-client-data`, acceptance check C5. Tested with a fake switch (both reference forms for the port, a MAC behind a LAG is not placed, a failed read is "not read" never empty) and render/inform tests. NOT shown: that a real CX returns these shapes, or that any controller attributes clients from them.

### 2026-12-06: Mist radio write built (code and fake-Mist tests only)

D-057: `ap-write -set radio=...` with full read-modify-write of `radio_config`, refusal on auto, RRM-managed APs and unaccepted overrides, verified recovery. Tested against a fake Mist: whole-object PUT leaves other bands untouched, exact revert, already-set is a no-op, nine refusals send nothing, a deep-merging server is handled with a neutral fallback, no audit trail means no write, and the transport admits only schema keys with in-range values. NOT shown: any radio write on the real AP, how Mist's effective radio config relates to the device-level one on the AP47 (a dry run shows whether it has one), or the UniFi-to-Mist mapping (needs the `system_cfg` radio lines).

### 2026-12-06: verification on `995aa53` (synthetic client/LLDP attribution on `10.6.109` and real AOS-CX `FL.10.18.1002` shape check)

Commit under test: **`995aa536d15960f797abc3364e50fc780a41b8b1`** (`claude/brave-ride-5fiokl`), observed `2026-12-06T22:39:26Z`–`22:43:23Z`.

| Item | Status | Observed result (`995aa53`) | Next action |
|---|---|---|---|
| 1. Offline Go suite & `capture-commands -cfg-diff` | **PASS** (non-race) / **BLOCKED** (`-race`, no `gcc`) | `gofmt` PASS, `go vet ./...` PASS, `go test ./... -count=1` **PASS across all 21 packages** (`cmd/controller-sidecar` 36.24 s, `internal/emu` 5.03 s, `internal/aoscx` 0.22 s, `internal/writeguard` 0.13 s), `scan-identifiers` clean (204 files), `inbox -check` clean (`0 open, 10 closed, 0 invalid`). Verified `capture-commands -cfg-diff` against `fdca163` full-reply captures (`~ switch.port.5.name: Port 5 -> HPEN-2A-TEST`). | None (GitHub Actions `ubuntu-latest` covers `-race`). |
| 2. Synthetic client & LLDP attribution on isolated controller (`10.6.109`, `-clients-fixture testdata/aoscx/synthetic-clients.json`) | **PASS** (`stat/sta` + `stat/device.lldp_table` populated; `port_table[*].mac_table` consumed, not echoed) | **Wired client attribution (`PASS`):** `GET /api/s/default/stat/sta` immediately returned **`4` wired client rows** (`02:00:5e:00:00:01` & `02` on `sw_port: 5, vlan: 10, wired_rate_mbps: 10000, eagerly_discovered: true`; `02:00:5e:00:00:03` on `sw_port: 6, vlan: 20, wired_rate_mbps: 1000`; `02:00:5e:00:00:04` on `sw_port: 7, vlan: 10, wired_rate_mbps: 0`). Every row carries `is_wired: true`, `sw_mac: "02:e1:02:91:1e:52"`, `sw_depth: 1`, `last_uplink_mac`, `last_uplink_name: "EAV XG 24 PoE"`, and `last_uplink_remote_port` matching `sw_port` (no `name`/`hostname` unless a DHCP/user record supplies one). Uplink port `25`'s fixture MAC (`02:00:5e:00:00:05`) was omitted as expected.<br>**`port_table[5].mac_table` (`NOT ECHOED`):** `stat/device.port_table[*].mac_table` is `null` (absent; controller consumes `mac_table` from the inform into `stat/sta` and `db.user`, and stores port keys `aggregated_by, bytes-r, custom_anomalies, enable, enabled, forward, ifname, is_uplink, last_connection, masked, media, name, op_mode, poe_caps, poe_enable, poe_good, poe_power, port_idx, rx_bytes-r, speed, speed_caps, tx_bytes-r, up`).<br>**`stat/device.lldp_table` (`PASS`):** Present with **2** entries: controller preserves `chassis_id`, `chassis_name`, `chassis_descr`, `port_id`, `port_desc`, `local_port_idx` (`1` and `25`), `is_wired: true`, adds `local_port_name` (`"Port 1"`, `"Port 25"`), and rewrites `mgmt_addr: "192.0.2.50"` into `"management_addresses": ["192.0.2.50"]`.<br>**Controller logs & cleanup:** **Zero** `server.log` warnings/errors for `mac_table` or `lldp_table`. `capture-check` PASS; synthetic `02:00:5e:*` rows removed from `db.user` and `admin.x_shadow` restored (`shadow_exact: true`, `user_count` `1 -> 1`). | Controller inform schema (`port_table[*].mac_table` + top-level `lldp_table`) is verified on `10.6.109`; fix real CX read parser in Item 3 before live `-cx-clients` test. |
| 3. Real AOS-CX `FL.10.18.1002` read-only shape check (`system/vlans`, `macs`, `lldp_neighbors`) | **FAIL** against `internal/aoscx/clients.go` (**3 real-firmware schema mismatches found**; zero writes, `logout` `HTTP 200`) | 1. `GET /rest/v10.18/system/vlans` -> `HTTP 200`, JSON object (`12` entries) mapping VLAN ID string keys (`"1"`, `"10"`, ...) to URI strings (`"/rest/v10.18/system/vlans/1"`). Matches `clients.go` key parser.<br>2. **`macs` depth mismatch (`FAIL`):** `GET /rest/v10.18/system/vlans/<id>/macs?depth=1` returns **`map[string]string` of unexpanded URI strings** (`{"<from>,<mac>": "/rest/v10.18/system/vlans/<id>/macs/..."}`), so `clients.go` fails with `undecodable` on every populated VLAN. **`?depth=2` is required** to expand entry objects (`aged_on_dataplanes, aged_on_subsystems, attributes, denied, derived_entry_src, desired_*, flex_filter, from, gbp_role_id, inactivity_timeout, l2_*, mac_addr, move_history, network_infra_mac, never_ageout, number_of_moves, port, rapid_move_detection_details, selected, tunnel_endpoint`; no `vlan` key in entry—VLAN ID comes from URL).<br>3. **`macs` `port` reference shape mismatch (`FAIL`):** At `?depth=2`, `port` is neither a string nor `{"name": ...}`; it is a **1-entry JSON object `{"<ifname>": "/rest/v10.18/system/interfaces/<escaped-ifname>"}`** (note `/system/interfaces/`, **not** `/system/ports/`), so `portFromRef` currently returns `""`.<br>4. **`lldp_neighbors?depth=2` `mgmt_ip_list` type mismatch (`PARTIAL`):** Entry keys `"<chassis>,<port>"` and fields `chassis_id` (`str`), `port_id` (`str`), `neighbor_info.{chassis_name, chassis_description, port_description}` (`str`) all match `clients.go`, **except `neighbor_info.mgmt_ip_list` is a comma-separated `string` (1 IPv4 on `1/1/1`; 2 comma-separated IPv4+IPv6 addresses on `1/1/25`), not a JSON `[]string` array**, so `json.Unmarshal(..., &[]string)` silently drops management IPs. | Update `internal/aoscx/clients.go`: (a) query `macs?depth=2`, (b) parse 1-key `map[string]string` / `/system/interfaces/` in `portFromRef`, and (c) accept both `string` (comma-separated) and `[]string` for `neighbor_info.mgmt_ip_list`. |
| 4. OOB experiment (`2a`/`2b`) & `system_cfg` diffs | **PASS** (note later `db.device` persistence correction in `8277e9f` Leg 7 below) | See `8277e9f` Leg 7 below: while `stat/device` (in-memory merge) reflects `-exp-switch-feature-caps 536870912` alone when persona firmware `< 4.1.0`, once `AttachSwitch` sets firmware `>= 4.1.0` (`7.x`), **`PUT /api/s/default/rest/device/{id}` validates against MongoDB `db.device`, so BOTH `-exp-switch-feature-caps 536870912` AND `-exp-udapi-version 2.0.0` are required** for `10.6.109` to persist `switch_caps` into `db.device`. | Promote `536870912` + `udapi_version` (or adopt/inform before `>=4.1.0` gate) and test `UNIFI_HW_CAP_802_3AF\|802_3AT` for PoE `system_cfg` lines. |
| 5. UniFi OS Server `5.1.42` vs `11.1.61` package check | **OBSERVED** | Inspected the maintainer-approved `5.1.42` x64 installer (`f6111e9396a42c74016f5dde9b01fbef486a6fe69efe137935e6e38b7c22f94d`) and queried `fw-update.ubnt.com` using `unifi-core`'s product parameters: `5.1.42` is Debian 11 (`uos-deb11-amd64`), which bundles `unifi 10.5.67-35187-1` and whose latest official `uos-deb11-amd64` release in `fw-update.ubnt.com` is **`10.6.109-36013-1`** (matching the existing lab controller). Network **`11.1.61-38169-1`** is published only on the **`uos-deb13-amd64` (Debian 13 / UniFi OS 6.x)** track. Temporary installer files/images were cleaned up on the lab guest. | Test `11.1.61` only if a Debian 13 / `11.1.61` container is staged; `11.1.61` ground-truth device/client schemas are captured read-only from the production gateway below. |

### 2026-12-06: wireless client insight (code and unit tests only)

D-058: the full documented Mist client field set reaches the station rows, with a unit fix (dBm was being sent as UniFi's rssi); `wlan-plan` (read-only) lists the WLANs UniFi needs; acceptance check D2 counts which insight fields the real AP's clients carry. Tests: golden for the vendor's own example payload, noise/SNR/rate derivations, IP and names off by default, `wlan-plan` never prints a key. NOT shown: that a controller accepts the extra station keys, or that `wlan-plan`/D2 look right on the real site.

### 2026-12-06: system_cfg intent rules (code and fake-switch tests only)

D-059: rule-driven mapping from controller `system_cfg` lines to allowlisted CX writes. Tests: rule validation (nine rejected shapes), extraction keeps only matching lines (a Wi-Fi key and a password hash in the text are dropped), diff and restore semantics, worker end to end (baseline, apply once, no repeat, removal restores, the secret never reaches the logs), emulator hook delivers text only to sinks that ask. NOT shown: any real key name (the example rules use placeholders on purpose) or any real controller message through this path.

### 2026-12-06: client insight on by default; wired insight deepened (code and fake-server tests only)

D-060. Tests: with no flag a live lab reports `mac_table` on access ports, none on the uplink, and `lldp_table`; the banner says so; the opt-outs work (names only, everything); the old flags are gone; the unified `clients` view joins CX and Mist and flags an IP disagreement, an infrastructure chassis, a client behind the uplink and a wired-versus-wireless conflict; the summary carries no identifiers; packet/error/drop counters render only when observed; metrics carry counts only. NOT shown: that a real CX or Mist returns these shapes (checks C5, C6, B5, D2 count them on real hardware), or that a controller accepts the keys.

### 2026-12-06: switch data audit and fixes (code and fake-server tests only)

D-061, docs/16. Tests: real uptime replaces the emulator's and the placeholder health is gone (and nothing is invented when nothing is observed); CX description, duplex and autonegotiation reach the port rows; Mist health parses; `switch-config` shows VLAN mode, native and trunk VLANs and a two-member LAG; `probe-shape` prints no values, collapses collections and refuses non-allowlisted paths (an allowlist hole that let any `system/...` path through was found and fixed while testing). NOT shown: any of the new CX property names on real firmware (the Port resource names are unverified), or that a controller still adopts a switch whose payload has no `sys_stats`.

### 2026-12-06: service mode and CX VLAN writes (code and fake-switch tests only)

D-062. Tests: `run` derives the harness from the config, creates a stable 0600 identity seed and refuses without a live source or addresses; the transport refuses VLAN ids and names outside the test range, deletes outside it, ports 1/1/25-28 and any property but the three VLAN ones; create, tag, revert and delete work on an allowed port with exact restoration and audit records; a VLAN a port still uses is not deleted; trunk-add keeps the native VLAN and the existing trunk form; `-revert-after` and `-recover` restore a port. NOT shown: any of it on the real CX (the reference form in a Port PATCH is the main unverified point), or any Mist WLAN operation (not built yet).

### 2026-12-06: Mist WLAN writes (fake-Mist tests only)

D-063. Tests: the lab IoT SSID `enabled` toggles, reads back and reverts exactly while the pre-shared key is untouched; other SSIDs, `auth`, `ssid`, bad values, VLANs outside 3900-3999 for tests, unprefixed names and unknown actions are refused with zero writes; an organisation-template WLAN is refused with a reason; a test SSID is created hidden, open, on one AP, reverted and deleted, and the transport refuses PUT/DELETE of any id the writer did not register. NOT shown: any of it on real Mist.
### 2026-12-06: the test-bed record hardware verification, UniFi schema ground truth, `probe-shape`, hardened writers, and live `system_cfg` intent (`8277e9f`)

Commit under test: **`8277e9f4d9f3086fc09dc00024bbe745a64f1024`** (`claude/brave-ride-5fiokl`), observed `2026-12-06T23:05:29Z`–`23:49:10Z`. Offline Go suite on lab VM (`go1.27.4`): `gofmt` PASS, `go vet ./...` PASS, `go test ./... -count=1` **PASS across all 22 packages** (`scan-identifiers` clean on 219 files, `inbox -check` `0 open, 10 closed, 0 invalid`).

#### the test-bed record Legs 1–7 summary

| Leg | Status | Expected vs actual (`8277e9f`) | UTC | Next action |
|---|---|---|---|---|
| **Leg 1:** `clients -summary`, `wlan-plan`, `acceptance` (`C5, C6, C7, B5, B6, D2`) | **PARTIAL** (`D2` & `wlan-plan` **PASS**; `C5`, `C6`, `C7`, `B5`, `B6` expose exact real-firmware schema differences) | **`wlan-plan` (`PASS`):** `2` Mist site WLANs, `0` orphans (`WLAN-1`: enabled, bands `5,6`, VLAN `30`, `psk`, hidden `false`, `7` AP clients; `WLAN-2`: enabled, band `24`, VLAN `40`, `psk`, hidden `true`, `1` AP client).<br>**`D2` (`PASS`):** `8/8` fresh AP47 clients carry **every** documented insight field (`rssi`, `snr`, `proto`, `uptime`, `idle_time`, `tx_rate`, `rx_rate`, `tx_pkts`, `rx_pkts`, `tx_retries`, `rx_retries`, `vlan_id` [`str`], `assoc_time`, `is_guest`, `ip`, `hostname`, `channel`, `band`, `rx_bytes`, `tx_bytes` — zero fields absent everywhere).<br>**`C5` (`FAIL`, 3 CX mismatches):** `macs?depth=1` returns unexpanded URI strings (`?depth=2` required); `port` at `depth=2` is 1-key `{"1/1/N": "/rest/v10.18/system/interfaces/..."}`; `lldp_neighbors` `mgmt_ip_list` is comma-separated `string`, not `[]string`.<br>**`C6` (`PARTIAL`, CX `neighbors` depth & `port` shape):** `system/vrfs/<vrf>/neighbors?depth=1` returns unexpanded URI strings (`partial reads: 1`); **`?depth=2` is required** (`default`: `1` entry, `mgmt`: `0`), where `ip_address` (`str`), `mac` (`str`), `state` (`"reachable"`), `address_family` (`str`) match, `port` is `{"vlanN": "/rest/v10.18/system/interfaces/..."}` (L3 SVI), and physical egress is in **`phy_port`: `{"1/1/N": "/rest/v10.18/system/interfaces/..."}`**. `11/28` ports carry packet/error/drop counters (`statistics.rx_packets, tx_packets, rx_errors, total_errors, total_dropped, tx_dropped, fe_if_in_discard_packets`).<br>**`C7` (`FAIL`, `HTTP 404`):** `GET /rest/v10.18/system/ports` returns **`HTTP 404`** on `FL.10.18.1002` — VLAN (`vlan_mode`, `vlan_tag`, `vlan_trunks`, `applied_vlan_*`) and LAG (`bond_status`, `lacp_status`) live on **`system/interfaces`**, not `system/ports`!<br>**`B5` (`FAIL`, `undecodable`):** Mist `wired_clients/search` returns **`port_id: []string`**, **`vlan: []int`**, **`ip: []string`**, **`hostname: []string`** (arrays of history), plus scalar **`last_port_id: string`**, **`last_vlan: int`**, **`last_ip: string`**, **`last_hostname: string`** (`41` wired clients total).<br>**`B6` (`FAIL`, `cpu known=false`):** Mist switch `memory_stat.usage` is **`27` (integer percent `0..100`, not fraction)**, while **`cpu_stat` has NO `usage` key** — it has **`{"idle": 89, "user": 6, "system": 3, "interrupt": 1, "load_avg": [11.0, 15.0, 21.0]}`** (integer percents; CPU busy = `100 - idle` = `11%`). | `23:05Z`–`23:24Z` | Fix parsers for `C5` (`depth=2` + `port` map), `C6` (`depth=2` + `phy_port`), `C7` (read VLAN/LAG from `system/interfaces`), `B5` (`last_port_id`/`last_vlan`/`last_ip` or array types), and `B6` (`100 - cpu_stat.idle`). |
| **Leg 2:** Gateway client list per-VLAN alignment (read-only) | **PASS** (ground-truth counts aligned within 1–2 host skew; `clients -summary` wired side blocked on `C5`/`B5` above) | Production UDM SE (`11.1.61`, `stat/sta` = `45` clients: `42` `is_wired` on trunk + `3` gateway-Wi-Fi) vs raw CX `macs?depth=2` (non-uplink `1/1/1–24` + `lag2`) + Mist wireless (`8` on AP47: `7` on VLAN `30`, `1` on VLAN `40`):<br>- **VLAN 10:** UDM `6` wired \| CX `5` (`2` access + `3` `lag2`, +1 gateway/switch SVI) \| Mist wired `4`<br>- **VLAN 20:** UDM `4` wired \| CX `4` (`lag2`) \| Mist wired `4`<br>- **VLAN 30:** UDM `9` (`7` trunk-wired [= AP47 wireless + CX wired] + `2` UDM wireless) \| CX `9` access (`7` behind AP47 `1/1/1` + `2` wired access) \| Mist AP47 `7` wireless + `1` wired<br>- **VLAN 40:** UDM `1` wireless \| CX `1` access (behind AP47 `1/1/1`) \| Mist AP47 `1` wireless<br>- **VLAN 50:** UDM `1` \| CX `1` (`lag2`) \| Mist wired `1`<br>- **VLAN 61:** UDM `1` \| CX `2` (`1` phone `1/1/7` + `1` PBX `lag2`) \| Mist wired `1`<br>- **VLAN 70:** UDM `19` \| CX `18` (`lag2`) \| Mist wired `21` (historical TTL)<br>- **VLANs 98, 99, 254, 255:** **`1` each across UDM, CX, and Mist (`100% exact match`)**. | `23:06Z` | Re-run `clients -summary` after `C5`/`C6`/`B5` parser fixes land. |
| **Leg 3:** Hardened writers (D-054) on real CX (`1/1/20`, spare admin-down) & Mist AP47 LED | **PASS** (`4/4` sub-checks) | - **3a (unusable audit path):** `cx-write -port 1/1/20 -set description=test -apply -audit-log <missing>/audit.jsonl` exited **`rc=1`** at `preflight()` with `applied=false`, `0` CX writes.<br>- **3b (CX set, verify, revert, audit order):** Dry run `before=""`; `-apply` set `description="hpen-d054-test"` (verified by read-back), reverted to `""` (verified by read-back); `audit.jsonl` phases: **`['intent', 'result', 'intent', 'result']`**.<br>- **3c (`-revert-after` + `SIGKILL` + `-recover`):** Started `cx-write -port 1/1/20 -set description=hpen-d054-kill9 -apply -revert-after 90s`, confirmed `.pending` written while holding, sent `SIGKILL` (`rc=-9`), ran `cx-write -recover` -> **`rc=0`, `"restored 1/1/20 description to \"\" (verified by read-back)"`**, `.pending` removed.<br>- **3d (AP LED off/on + non-overwriting backups):** Dry run `before=device-level {"enabled":true}`; applied `led=off` then `led=on` (`all other device settings unchanged=true`), produced **2 distinct backup files** (`...-2dcaff6a.json`, `...-5c8deb28.json`), `audit.jsonl` `['intent', 'result', 'intent', 'result']`, verified `led: {"enabled": true}` restored. | `23:08Z`–`23:31Z` | None — D-054 hardened writers verified on real CX and Mist hardware. |
| **Leg 4:** Mist 6 GHz radio write (D-057, dry run first) | **PASS** (stopped cleanly per rule; `0` writes) | `ap-write -set radio=6:power=15` dry run exited `rc=1`: **`ap radio band 6 power="15": before=(none)` — `refusing: the AP has no device-level value for this setting; writing one creates an override that the Mist API cannot delete`**. Confirmed via `GET /sites/{site}/devices?type=ap`: AP47 has `has_radio_config: false` (`deviceprofile_id` set). Stopped without `-accept-radio-override` per Leg 4 instructions. | `23:08Z` | Owner decision only if sticky device-level `radio_config` override on AP47 is desired. |
| **Legs 5 & 6:** 60-min live CX + Mist client insight into isolated controller + cleanup | **BLOCKED** on `C5` parser fix (`macs?depth=2` + `port` map) | Loopback SSH inform forwarding from workstation to isolated controller (`127.0.0.1:<ephemeral> -> 127.0.0.1:8080`) verified working with zero credentials on the lab VM (`Leg 7` below), but on `8277e9f` `FetchClients` (`C5`) returns `0` learned MACs (`mac_table read=false`) due to the 3 `FL.10.18.1002` schema differences in Leg 1. | `23:35Z` | Run 60-min live `lab` + cleanup immediately once `C5` parser fix lands on `claude/brave-ride-5fiokl`. |
| **Leg 7:** `controller-intents.yaml` dry-run + live apply & revert on unused CX port `1/1/20` | **PASS** (both dry-run & live hardware apply/revert verified; **2 protocol nuances found**) | Rule `key: '^switch\.port\.(\d+)\.name$'`, `op: description` tested against isolated `10.6.109` controller + the real CX switch (`1/1/20`):<br>- **Nuance 1 (`-exp-udapi-version` required for DB persistence):** Once `AttachSwitch` sets switch firmware `>= 4.1.0`, `10.6.109` skips persisting `switch_caps` into MongoDB `db.device` unless `-exp-udapi-version` (e.g. `2.0.0`) accompanies `-exp-switch-feature-caps 536870912`. With both flags, `db.device.switch_caps.feature_caps == 536870912` and `PUT /api/s/default/rest/device/{id}` returns **`HTTP 200`**.<br>- **7A (dry run):** `intent: DRY RUN 1/1/20 description="Port 20" (currently "")`; real CX `1/1/20` unchanged (`""`).<br>- **7B (live apply + revert):** `intent: APPLIED 1/1/20 description="Port 20" verified by read-back (was "")`, `audit.jsonl` recorded `['intent', 'result']`, independent CX read confirmed `'Port 20'`, then CX `1/1/20` restored to `""` and lab MongoDB restored (`shadow_exact: true, po_len: 0, caps_exact: true`).<br>- **Nuance 2 (clearing override in UniFi does not remove line):** Clearing `port_overrides: []` in UniFi changes `switch.port.20.name` back to **`Port 20`** rather than deleting the line from `system_cfg`, so `Rules.Diff` writes `"Port 20"` instead of firing key-removal restore. | `23:44Z`–`23:45Z` | Treat `Port <N>` (ports 1–24) / `QSFP28 <k>` (ports 25–28) as default/unset in `port-description` rule or `Rules.Diff`, and pair `udapi_version` with `switch_caps` if enabling controller port edits. |

#### Comment `#issuecomment-7466768747` Groups A, B, C, D (`3975035` / `docs/16`)

- **Group A1 — Production UDM SE (`11.1.61`) `stat/device` & `stat/sta` key/type ground truth (`23:21:41Z`):**
  - **`port_table` keys on copper (`port_idx: 1`) vs WAN 2.5GE uplink (`port_idx: 9`) vs SFP+ down (`port_idx: 10`) vs SFP+ 10G trunk (`port_idx: 11`):**
    - Common to all ports: `aggregated_by` (`bool`), `anomalies` (`int`), `autoneg` (`bool`), `bytes-r` (`float`|`int`), `enable` (`bool`), `flowctrl_rx` (`bool`), `flowctrl_tx` (`bool`), `forward` (`str`), `full_duplex` (`bool`), `ifname` (`str`), `is_uplink` (`bool`), `mac` (`str`), `masked` (`bool`), `media` (`str`), `name` (`str`), `network_name` (`str`), `num_port` (`int`), `op_mode` (`str`), `poe_class` (`str`), `poe_current` (`str`), `poe_enable` (`bool`), `poe_good` (`bool`), `poe_power` (`str`), `poe_voltage` (`str`), `port_idx` (`int`), `port_poe` (`bool`), `rx_broadcast` (`int`), `rx_bytes` (`int`), `rx_bytes-r` (`float`), `rx_dropped` (`int`), `rx_errors` (`int`), `rx_multicast` (`int`), `rx_packets` (`int`), `rx_rate-max` (`int`), `speed` (`int`), `speed_caps` (`int`), `tx_broadcast` (`int`), `tx_bytes` (`int`), `tx_bytes-r` (`float`), `tx_dropped` (`int`), `tx_errors` (`int`), `tx_multicast` (`int`), `tx_packets` (`int`), `tx_rate-max` (`int`), `type` (`str`), `up` (`bool`).
    - Copper PoE extra (`port_idx: 1`): `poe_caps` (`int`), `poe_mode` (`str`), `port_delta` (`{time_delta: float, time_delta_activity: float}`), `rx_rate` (`int`), `tx_rate` (`int`), `last_connection` (`{connected: bool, connected_at: int, ip: str, last_seen: int, mac: str}`).
    - **SFP+ DOM/optics keys (`port_idx: 11` with live 10G-SR optic):** `sfp_found` (`bool`), `sfp_eeprom` (`bool`), `sfp_vendor` (`str`), `sfp_part` (`str`), `sfp_serial` (`str`), `sfp_temperature` (`float`), `sfp_voltage` (`float`), `sfp_current` (`float`), `sfp_txpower` (`float`), `sfp_rxpower` (`float`), `sfp_rx_los` (`bool`), `sfp_tx_fault` (`bool`). (All `sfp_*` keys are absent on `port_idx: 10` empty cage.)
    - Note: `mac_table`, `stp_state`, and `link_caps` are **not** present on `UDMPROSE` gateway ports (`speed_caps` is used instead of `link_caps`).
  - **Device-level health/table keys on `UDMPROSE`:** `uptime` (`int`), `_uptime` (`int`), `system-stats` (`{cpu: str, mem: str, uptime: str}`), `sys_stats` (`{loadavg_1: str, loadavg_5: str, loadavg_15: str, mem_buffer: int, mem_total: int, mem_used: int}`), `temperatures` (`list[dict{name: str, type: str, value: float}]`), `has_fan` (`bool`), `has_temperature` (`bool`), `overheating` (`bool`) (`general_temperature` and `fan_level` absent on `UDMPROSE`, present on USW switches—see A2), `total_max_power` (`int`), `total_max_effective_power` (`int`), `total_used_power` (`float`), `lldp_table` (`list[dict{chassis_id: str, chassis_id_subtype: str, is_wired: bool, local_port_idx: int, local_port_name: str, port_id: str}]`), `link_aggregation_groups` (`list`), `switch_caps` (`{agg_groups: list[dict{id: int, max_lag: int, ports_idx: list[int]}], feature_caps: int, max_aggregate_sessions: int, max_lag_ports: int, max_mirror_sessions: int, max_vlan_count: int}`).
  - **`stat/sta` wired vs wireless client keys (`11.1.61`):**
    - Wired (`is_wired: true`): `mac, ip, ipv6_addresses (list[str]), hostname, hostname_source, name, oui, is_wired, is_guest, sw_mac, sw_port (int), sw_depth (int), wired_rate_mbps (int), network, network_id, vlan (int), gw_mac, gw_vlan (int), last_uplink_mac, last_uplink_name, last_uplink_remote_port (int), wired-rx_bytes, wired-rx_bytes-r, wired-rx_packets, wired-tx_bytes, wired-tx_bytes-r, wired-tx_packets, uptime, assoc_time, latest_assoc_time, first_seen, last_seen, dev_cat, dev_family, dev_id, dev_vendor, os_class, os_name, confidence, fingerprint_source, fingerprint_engine_version, anomalies, satisfaction_avg`.
    - Wireless (`is_wired: false`): `mac, ip, last_ipv6 (list[str]), hostname, oui, is_wired, is_guest, wlanconf_id, last_radio, network, network_id, gw_mac, gw_vlan, rx_bytes, rx_bytes-r, rx_packets, tx_bytes, tx_bytes-r, tx_packets, bytes-r, uptime, assoc_time, latest_assoc_time, first_seen, last_seen, dev_cat, dev_family, dev_id, dev_vendor, os_name, confidence, fingerprint_source, satisfaction_avg` (plus AP-reported `ap_mac, channel, radio, proto, rssi, signal, noise, tx_rate, rx_rate, essid, bssid` when connected to an adopted AP).
- **Group A2 — Lab controller (`10.6.109`) `internal-dependencies.jar` + webapp switch inform key verification (`23:44Z`):**
  - **Switch `port_table` inform/DB model (`bccfhZmSuPJVNcK$dwuoZJCFG` / `$FdFfYRmNeYhVjwrVQlV` / `TrkSVTyXnQneuR$qemBJTmR` / `vFiJoQiuQjMZUx`):**
    - **`aggregated_by`:** FOUND (`port_table` — integer master port index when aggregated, `false` when not; paired with `aggregate_num_ports` and `lacp_state`).
    - **`lacp`:** FOUND as `lacp_state` on `port_table` (and `aggregate_members` in `port_overrides` / `Device.json`).
    - **`stp_state`:** FOUND on `port_table` (`"forwarding"`, `"blocking"`, `"disabled"`, `"learning"`, `"listening"`), alongside `stp_pathcost` and `stp_bridge_id`.
    - **`mac_table`:** FOUND on `port_table` (`mac_table` and `mac_table_ipv6`; consumed into `stat/sta` as proven in `995aa53` Item 2).
    - **`lldp_table`:** FOUND at **device top-level** (`TrkSVTyXnQneuR` / `bccfhZmSuPJVNcK`).
    - **`sfp_*`:** FOUND on `port_table` (`14` keys: `sfp_compliance, sfp_current, sfp_eeprom, sfp_found, sfp_part, sfp_rev, sfp_rxfault, sfp_rxpower, sfp_serial, sfp_temperature, sfp_txfault, sfp_txpower, sfp_vendor, sfp_voltage`).
    - **`poe_class`:** FOUND on `port_table` (`poe_caps, poe_class, poe_current, poe_enable, poe_good, poe_mode, poe_power, poe_voltage, port_poe`).
    - **`rx_bytes-r`:** FOUND on `port_table` (`rx_bytes-r`, `tx_bytes-r`, `bytes-r` — controller also computes rates from consecutive `rx_bytes`/`tx_bytes` deltas).
    - **`temperatures` / `general_temperature` / `fan_level` / `overheating`:** ALL FOUND at **device top-level** (`temperatures` array + `general_temperature`, `fan_level`, `has_fan`, `has_temperature`, `overheating`, `fan_table`).
    - **`total_max_power`:** FOUND at **device top-level** (`total_max_power`, `total_used_power`, `poe_power_used`, `power_budget_table`, `system_max_power_usage`).
    - **`dot1x_status`:** **NOT FOUND** in `10.6.109` (`dot1x_portctrl_enabled`, `dot1x_ctrl`, `dot1x_idle_timeout`, `dot1x_fallback_networkconf_id` exist in config/`Device.json`, not `dot1x_status`).
- **Group B — Real CX & Mist `probe-shape` highlights (`23:24Z`):**
  - **`system/ports?depth=2` -> `HTTP 404`**; instead on `system/interfaces/<id>`:
    - VLANs: `$.vlan_mode` (`"native-untagged"` | `"native-tagged"` | `"access"`), `$.vlan_tag.<id>` / `$.applied_vlan_tag.<id>` (`object` 1-key ref or `null` when native-tagged VLAN 1), `$.vlan_trunks.<id>` / `$.applied_vlan_trunks.<id>` (`object` keyed by VLAN ID strings `"10"`, `"30"`, ...).
    - LAG: `$.bond_status`, `$.lacp_status`, `$.lacp_current`, `$.other_config` (plus `lag2` interface entry in `system/interfaces`).
    - Throughput rates: `$.rate_statistics.{rx_bytes_per_second, tx_bytes_per_second, bytes_per_second, rx_packets_per_second, tx_packets_per_second, rx_bcast_packets_per_second, rx_mcast_packets_per_second, tx_bcast_packets_per_second, tx_mcast_packets_per_second, rx_utilization, tx_utilization, utilization}` (all `number`!).
    - Optics (`1/1/25` SFP+): `$.pm_info.{vendor_name, vendor_part_number, vendor_serial_number, vendor_revision, formfactor, connector, dom_supported}` and `$.pm_monitor.common.{temperature, vcc}` + `$.pm_monitor.1.{rx_power, tx_power, tx_bias, rx_los_state, tx_fault_state}`!
    - Subsystems (`system/subsystems?depth=2`): `$.*.resource_utilization.{cpu, cpu_avg_1_min, cpu_avg_5_min, memory, free_memory, used_memory, physical_memory}` (`number`) and `$.*.poe_power.{available_power, drawn_power, reserved_power}` (`number`); `fans`, `power_supplies`, `temp_sensors` are URI strings at `depth=2` (need `?depth=3` or sub-collection GET).
    - `system/client_insights?depth=1` & `system/device_fingerprinting_clients?depth=2`: empty `{}` (`$ object`, feature not enabled on the real CX switch); `system/stp_instances?depth=1`: `{"mstp,0": "<uri>"}`.
- **Group C — Controller adoption/connection without invented `sys_stats` (`23:49Z`, soak in progress):**
  - Started 31-minute fixture run on `8277e9f` (`PID 347708` on lab guest). Verified in captured `device->controller` inform that **`sys_stats` and `system-stats` are absent (`null`)** and `uptime: 10` is present; controller responded `HTTP 200`, transitioned `USWF001` to **`CONNECTED` (`state: 1, adopted: true, uptime: 10, _uptime: 10, sys_stats: {}, system-stats: {}`)** with zero `server.log` errors. Full 31-minute report will be collected on the `00:19Z` hourly wake.
- **Group D — Feasibility of mirroring CX VLAN/PoE config into `port_overrides` (record only, no action):**
  - **Feasible on both `10.6.109` and `11.1.61`**, with two concrete prerequisites proven by Groups A & Leg 7: (1) the emulated switch must report both `switch_caps.feature_caps` (`536870912` for OOB port 29) **and** `udapi_version` so MongoDB `db.device` accepts `PUT .../rest/device/{id}` without `400 OobPortNotSupported`, and (2) `port_overrides` maps VLANs by UniFi `native_networkconf_id` (`_id` from `rest/networkconf` matching `vlan`), `tagged_vlan_mgmt` (`"all"` | `"block_all"` | `"custom"` + `excluded_networkconf_ids`), `poe_mode` (`"auto"` | `"off"`), and `name` (`Device.json` & `UDMPROSE` `port_overrides` verified).

### 2026-12-07: first real-firmware results on 8277e9f, and the parser fixes they forced

Lab tester (the test-bed record): D2 (8/8 wireless clients carry every insight field), wlan-plan, hardened writers D-054 on the real CX and AP (4/4), the intent rules live on a spare port, and an inform without invented sys_stats adopts. Failures that were mine, now fixed in code and unit-tested against the reported shapes (NOT yet re-run on hardware, see docs/19): C5 (MAC table needs `?depth=2`; `port` is a one-key map `{"1/1/N": uri}` under `system/interfaces`; `mgmt_ip_list` is a comma string), C6 (neighbors need `?depth=2`; physical egress is `phy_port`, `port` is the SVI), C7 (`system/ports` is a 404 on FL.10.18.1002: VLAN and LAG properties live on `system/interfaces`; the VLAN PATCH and read paths in `cx-write` pointed at the wrong resource, so V4 could never have passed), B5 (Mist `wired_clients/search` returns lists plus `last_*` scalars), B6 (`cpu_stat` has no `usage`, only integer idle/user/system/interrupt; `memory_stat.usage` is an integer percent). Also: clearing a port name in UniFi rewrites it to the default `Port N`, which the intent rules now treat as unset; `run` now sends `switch_caps.feature_caps=536870912` with `udapi_version=2.0.0`.

### 2026-12-07: verification of `2e649d1` & `cbc9fe3` (`V1–V12` register, `wlan-write`, `cx-write` VLANs, `controller-sidecar.service`, and `V12` SFP/throughput rendering)

Commits under test: **`2e649d1`** and **`cbc9fe32de7a97276ba2d17a41a65da4e8bc7b90`** (`claude/brave-ride-5fiokl`), observed `2026-12-07T00:18:51Z`–`00:56:15Z`. Offline Go suite on lab VM (`go1.27.4`): `gofmt` PASS, `go vet ./...` PASS, `go test ./... -count=1` **PASS across all 22 packages** (`scan-identifiers` clean on 229 files, `inbox -check` `0 open, 10 closed, 0 invalid`).

#### `docs/19-verification-debt.md` register (`V1–V12`) & Service Mode results

| Row | Status | Observed real-hardware / controller result (`cbc9fe3`) | UTC | Next action |
|---|---|---|---|---|
| **V1** (`wlan-write` `the lab IoT SSID` edit) | **BLOCKED** (by Mist org template; stopped per rule) | `the lab IoT SSID` is an organisation-template WLAN (`in_site_wlans: false, for_site: false, template_id_present: true`). Per `#issuecomment-7467164944` item 4, stopped without working around it; `the lab IoT SSID` verified 100% unchanged after check. | `00:31Z` | None unless org-template WLAN path is requested. |
| **V2** (`wlan-write` create/delete `hpen-test-a`) | **PASS** | Created CX test VLAN `3901` first, ran dry-run (`rc=0`), then `wlan-write -action create -ssid hpen-test-a -vlan 3901 -band 5 -apply -revert-after 60s` (`rc=0`, `APPLIED and verified by read-back=true`, `restored (verified=true)`, audit lines: `3`). Independent `GET /sites/{site}/wlans` during hold confirmed `hpen-test-a` appeared with `enabled: true, hide_ssid: true, auth.type: "open", vlan_enabled: true, vlan_id: 3901, bands: ["5"], apply_to: "aps"`, and was completely gone after revert (`V2_AFTER_REVERT_GONE: true`). Top-level Mist WLAN reply keys: `ap_ids, apply_to, auth, bands, created_time, enabled, for_site, hide_ssid, id, interface, modified_time, mxtunnel_id, org_id, site_id, ssid, template_id, vlan_enabled, vlan_id, wxtunnel_id`. | `00:31Z`–`00:32Z` | Close `V2`. |
| **V3** (`the lab IoT SSID` site vs org `for_site` check) | **PASS** | `wlan-write -ssid the lab IoT SSID -set enabled=false` dry run exited `rc=1` before any write with exact refusal: `the WLAN "the lab IoT SSID" comes from an organisation template (for_site is false): it cannot be edited at site level; change the template or tell the maintainer (applied=false reverted=false)`. | `00:31Z` | Close `V3` (and mark `V1` N/A for site-level API). |
| **V4** (`cx-write` VLAN create/tag/trunk/delete, D-062/D-064) | **FAIL** on revert & delete (**apply works!** 2 1-line bugs pinpointed; all 3 ports & VLAN 3901 manually restored & verified `HTTP 204`) | - **Apply (`PASS`):** `vlan-create=3901:hpen-test -apply` (`rc=0`), `1/1/20` (spare down) `vlan-access=3901 -apply` (`APPLIED and verified by read-back`), `1/1/6` (game-console) `vlan-access=3901 -apply` (`APPLIED and verified by read-back`), and `1/1/7` (client phone) `vlan-trunk-add=3901 -apply` (`APPLIED and verified by read-back`) **all succeeded on real `FL.10.18.1002`**!<br>- **Bug 1 (Revert blocked by `PortVLANPATCHAllowed`):** Before our write, `GET system/interfaces/{1/1/6, 1/1/7, 1/1/20}` returned **`"vlan_mode": null`** (AOS-CX's default implicit access mode; `1/1/20` also had `"vlan_tag": null`). When `-revert-after` tried to restore `"vlan_mode": null`, `PortVLANPATCHAllowed` (`internal/aoscx/write.go:237`) rejected it (`s != "access" && ...`) with: `REVERT FAILED: aoscx: PATCH: safety: mutating request blocked (v1 is read-only)`.<br>- **Bug 2 (`vlan-delete` blocked by `C7` below):** `vlan-delete=3901` failed with `cannot read port configuration to prove no port uses VLAN 3901, not deleting: aoscx: ports: not a JSON object`.<br>- **Manual restoration verified (`logout 200`):** Immediately restored `1/1/6` (`vlan_tag` `30`, `vlan_mode: null`), `1/1/7` (`vlan_tag` `61`, `vlan_mode: null`, phone MAC re-learned on VLAN 61, link `up`), and `1/1/20` (`vlan_mode: null, vlan_tag: null`), and deleted VLAN `3901` (`HTTP 204`, verified `404`). Audit lines: `15`. | `00:51Z`–`00:54Z` | Allow `"vlan_mode": null` in `PortVLANPATCHAllowed` (`write.go:236`) and fix `portconfig.go:74` (`Interfaces` map vs slice) so `vlan-delete` & `-revert-after` both pass. |
| **V5** (AP radio writes, D-057) | **BLOCKED** (by design without `-accept-radio-override`) | Dry run verified in `8277e9f` (`before=(none)` — AP47 has `has_radio_config: false`); creating a device-level `radio_config` leaves an undeletable Mist override unless `-accept-radio-override` is authorized. | `23:08Z` | Keep as-is unless sticky `radio_config` override is explicitly requested. |
| **V6** (`clients -summary` + live controller client insight) | **PASS** (`clients -summary` + live `stat/sta` + `/metrics` verified; 60-min soak ready) | - **`clients -summary` (`rc=0`):** `39 wired, 7 wireless, 2 infrastructure (LLDP chassis); per VLAN: -1=1 10=5 20=4 30=8 40=1 50=2 61=2 70=21 98=1 99=1 254=1 255=1; per access port: 1/1/24=1 1/1/5=1 1/1/6=1 1/1/7=1 1/1/8=1 1/1/9=1` — matches production UDM SE per-VLAN counts!<br>- **Live controller (`lab -live-aoscx -with-ap -live-mist` into `10.6.109`):** `stat/sta` immediately populated **`13` wired clients** across `sw_port` `{'1': 8, '5': 1, '6': 1, '8': 1, '9': 1, '24': 1}`, `stat/device.lldp_table` = `2`, `uptime` = `5661406`, `/metrics`: **`sidecar_switch_mac_table_read 1`**, **`sidecar_switch_learned_macs 24`**, **`sidecar_ap_connected 1`**. Full cleanup removed all real MACs/LLDP from lab MongoDB and restarted `unifi-network` (`shadow_exact: true, user_count: 1`). | `00:51Z`–`00:53Z` | Run 60-minute continuous live soak once `C7` fix lands. |
| **V7** (Real UniFi inform key names) | **PASS** | Delivered in `e3ab9a4` (`UDMPROSE` `11.1.61` + `10.6.109` `internal-dependencies.jar`). Additional DOM & temperature unit ground truth from `UDMPROSE` `port_idx: 11` recorded under `V12` below. | `23:44Z` / `00:55Z` | Close `V7`. |
| **V8** (31-min adoption soak without invented `sys_stats`) | **PASS** | Completed `31m0s` (`1860.0 s`) run on `10.6.109`: both `USWF001` (`noop=155, setparam=1`) and `UAPA697` (`noop=152, setparam=1`) held **`CONNECTED` continuously for `30m59s` (`1859.0 s`, `0 UNREACHABLE`)** with `sys_stats` omitted from switch informs; `capture-check` PASS. | `23:47Z`–`00:18Z` | Close `V8`. |
| **V9** (`acceptance` `C5`, `C6`, `C7` on `cbc9fe3`) | **PARTIAL** (`C5` **PASS**, `C6` **PASS**, `C7` **FAIL** — 1-line fix) | - **`C5` (`PASS`):** `MAC table read=true: 25 entries on 8 layout ports; LLDP read=true: 4 neighbours; partial reads: 0`.<br>- **`C6` (`PASS`):** `1 IP neighbour binding(s) across VRFs (partial reads: 0); 11 of 28 ports carry packet/error/drop counters`.<br>- **`C7` (`FAIL`):** `aoscx: ports: not a JSON object` — in `internal/aoscx/portconfig.go:74`, `Interfaces []json.RawMessage` fails to unmarshal `lag2`'s `"interfaces"` field, which is a **JSON object `map[string]json.RawMessage`** (`{"1/1/27": {...}, "1/1/28": {...}}` at `depth=2`), not an array! | `00:50Z` | Change `Interfaces` in `portconfig.go:74` from `[]json.RawMessage` to `map[string]json.RawMessage` (extracting keys `"1/1/27"`, `"1/1/28"`). |
| **V10** (`acceptance` `B5` & `B6` Mist units on `cbc9fe3`) | **PASS** | - **`B6` (`PASS`):** `Mist switch health: cpu 6.00 (known=true), memory 27.00 (known=true), uptime 5661245s (known=true)`.<br>- **`B5` (`PASS`):** `41 wired client(s) seen by Mist on this switch: ip 4, dhcp name 4, vlan 41 (truncated=false)`. (Only `B3c` had 0 counter delta inside the 25s poll window, < Mist's ~30s switch stats cadence.) | `00:50Z` | Close `V10`. |
| **V11** (`lag2`, `1/1/27`, `1/1/28` `bond_status` / `lacp_status` / member list shapes) | **PASS** (all shapes captured) | - On **`system/interfaces/lag2`**: member list is **`$.interfaces` (`object`: keys `"1/1/27"`, `"1/1/28"`, values URI strings at `depth=1` or expanded interface objects at `depth=2`)**; `$.bond_status`: `{"bond_speed": 25000000000 (int, bps), "state": "up" (str)}`; `$.lacp`: `"active"` (`str`); `$.lacp_status`: `{"bond_speed": "25000" (str), "bond_status": "defaulted" (str), "bond_status_reason": str}`; `$.other_config.lacp-fallback-static`: `true` (`bool`).<br>- On **`1/1/27` (LACP-blocked member) vs `1/1/28` (forwarding member)**: `$.other_config.lacp-aggregation-key`: `2` (`int`, matches `lag2`!); `$.bond_status.state`: `"blocked"` on `1/1/27` vs `"up"` on `1/1/28`; `$.forwarding_state.forwarding`: `false` on `1/1/27` (`blocking_layer: "AGGREGATION", blocking_trigger: "LACP"`) vs `true` on `1/1/28`; `$.lacp_fallback_static_status`: `false` on `1/1/27` vs `true` on `1/1/28`; `$.lacp_status`: `{actor_key, actor_port_id, actor_state, actor_system_id, partner_key, partner_port_id, partner_state, partner_system_id}` (all `str`). | `00:51Z` | Close `V11` — read LAG members from `lagN.interfaces` map keys and forwarding/blocked state from `bond_status.state` / `forwarding_state.forwarding`. |
| **V12** (`sfp_found/vendor/part/serial` & `*bytes-r` on controller + DOM/temp units) | **PASS** (`sfp_*` rendered in `stat/device`; `*bytes-r` nuance & DOM units captured) | - **SFP identity (`PASS`):** `stat/device.port_table` on `10.6.109` accepted and echoed **`sfp_found: true`, `sfp_vendor`, `sfp_part`, `sfp_serial`** on `port_idx: 25` (10G-SR optic) and `port_idx: 27, 28` (25G DACs), and omitted them on copper ports `1, 6, 7`.<br>- **Throughput (`*bytes-r` nuance):** `stat/device` showed `0.0` within a single CX poll window because UniFi recomputes `rx_bytes-r`/`tx_bytes-r`/`bytes-r` from `(rx_bytes_now - rx_bytes_prev) / dt` between informs.<br>- **Verified DOM & temperature units (`UDMPROSE` `port_idx: 11` vs CX `1/1/25` `pm_monitor`):**<br>  - `sfp_temperature`: °C (`52.0` on UDM; CX `pm_monitor.common.temperature` = `38.625` °C — **1:1 match**)<br>  - `sfp_voltage`: V (`3.314` on UDM; CX `pm_monitor.common.vcc` = `3.3509` V — **1:1 match**)<br>  - `sfp_current`: mA (`7.0` on UDM; CX `pm_monitor.1.tx_bias` = `6.352` mA — **1:1 match**)<br>  - `sfp_txpower` / `sfp_rxpower`: **dBm** (`-2.21` / `-1.56` on UDM), whereas CX `pm_monitor.1.{tx_power, rx_power}` (`0.636` / `0.4657`) are **milliwatts (`mW`) — convert via `10 * log10(mW)`** (`-1.97` / `-3.32` dBm)!<br>  - `temperatures`: `[{"name": "CPU", "type": "cpu", "value": 54.25}, {"name": "Local", "type": "board", "value": 53.25}]` (°C `float`). | `00:52Z`–`00:55Z` | Close `V12`; use `10 * log10(mW)` when adding `sfp_txpower`/`sfp_rxpower`. |
| **Service mode** (`controller-sidecar.service` & `docs/18` on lab guest) | **PARTIAL** (**runtime/restart/outage/reboot all PASS**; **3 install/permission bugs in `docs/18` + `.service`**) | - **3 install bugs found before runtime:** (1) `deploy/controller-sidecar.service` comment `install -m 0640 -o root -g controller-sidecar` fails (`install: invalid group 'controller-sidecar'`) unless static group/user is created (`DynamicUser=yes` only exists while running); (2) `docs/18` `sudo install -m 0640 local.yaml /etc/controller-sidecar/config.yaml` creates `root:root 0640` -> service fails (`open /etc/controller-sidecar/config.yaml: permission denied`); (3) even with `0640 root:controller-sidecar`, **`internal/secret.Read` rejects `0640`** (`secret: /etc/controller-sidecar/cx.pw is accessible to group/other (mode -rw-r-----); chmod 600`)!<br>- **Runtime lifecycle (`PASS` once static user `controller-sidecar` + `0600 -o controller-sidecar` used):** Adopted cleanly (`INITIAL_ADOPT_HEALTHZ: 200 ok`), `systemctl restart controller-sidecar` kept adoption (`restored adoption from the state store`, `200 ok`), stopping `unifi-network.service` flipped state to `UNREACHABLE` and `/healthz` to **`503 unhealthy`**, starting `unifi-network.service` auto-recovered to `CONNECTED` + **`200 ok`**, and **full guest `systemctl reboot`** brought both `unifi-network` and `controller-sidecar.service` back automatically (`POST_REBOOT_ACTIVE: active`, `restored adoption`, `CONNECTED`, `/healthz: 200 ok`). Journal logged `client insight ON: reporting the CX's MAC table and LLDP neighbours`. Service and temporary DB rows cleaned up (`shadow_exact: true, device_count: 2`). | `00:35Z`–`00:46Z` | Fix `docs/18` & `deploy/controller-sidecar.service` to either create static user `controller-sidecar` (`DynamicUser=no`) with `0600 -o controller-sidecar` secrets or use systemd `LoadCredential=`. |

### 2026-12-07: verification of `f79d8ee` (D-065 fixes: `acceptance` 22/22, `V12` DOM on controller, `V4`/`S2` VLAN revert & delete, static-user service install, and hardware scenarios `S1/S11, S2, S7, S10`)

Commit under test: **`f79d8eebc7b4797a465b9d7b35957b0086eea6f4`** (`claude/brave-ride-5fiokl`), observed `2026-12-07T02:27:41Z`–`04:49:10Z`. Offline Go suite on lab VM (`go1.27.4`): `gofmt` PASS, `go vet ./...` PASS, `go test ./... -count=1` **PASS across all 22 packages** (`scan-identifiers` clean on 232 files, `inbox -check` `0 open, 10 closed, 0 invalid`).

| Item | Status | Observed real-hardware / controller result (`f79d8ee`) | UTC | Next action |
|---|---|---|---|---|
| **1. `acceptance` (`V9`/`C7`) & `switch-config -summary`** | **PASS (`22/22`)** | - **`acceptance` (`-gap 35s`, `rc=0`):** **`22 passed, 0 failed`** (`G1, C1, C1b, C1u, C1p, C5, C6, C7, C4, B1, B1c, B1d, B2u, B2p, B6, B5, B3c, X1, D1c, D1, D2, B4` **ALL PASS**). `C7`: `port configuration for 32 port resources; of 28 layout ports: vlan_mode 26, native VLAN 26, trunk list 3, in a LAG 2; 1 aggregate(s) found`.<br>- **`switch-config -summary` (`rc=0`):** `28 ports: 13 labelled, 28 with duplex, 26 with VLAN configuration, 2 in a LAG; aggregates found: 1`. | `02:27Z` | Close `V9` / `C7`. |
| **2. `V12` DOM (`sfp_*`) on `10.6.109` vs real CX `1/1/25`** | **PASS (exact 4-decimal match)** | On `stat/device.port_table[25]` (`10G-SR` optic) vs live CX `1/1/25` `pm_monitor`:<br>- `sfp_found`: `true`<br>- `sfp_temperature`: **`38.8516`** (CX `38.8516` °C)<br>- `sfp_voltage`: **`3.3473`** (CX `3.3473` V)<br>- `sfp_current`: **`6.358`** (CX `6.358` mA)<br>- `sfp_txpower`: **`-1.9620`** dBm (CX `10*log10(mW)` = `-1.9620` dBm)<br>- `sfp_rxpower`: **`-3.3273`** dBm (CX `10*log10(mW)` = `-3.3273` dBm). | `04:40Z` | Close `V12`. |
| **3. D-065 Service install (`docs/18` & `deploy/controller-sidecar.service`)** | **PASS** | Executed `docs/18`'s updated `useradd --system --no-create-home --shell /usr/sbin/nologin controller-sidecar` + `install -m 0600 -o controller-sidecar -g controller-sidecar` + `deploy/controller-sidecar.service` verbatim on lab guest: `systemctl is-active` -> **`active`**, zero permission or `0640` errors, banner logged `feature_caps=536870912`, `udapi_version="2.0.0"`, `client insight ON`. Cleaned up cleanly. | `02:27Z` | Close service install debt. |
| **4. `V4` & `S2` (`cx-write` VLAN create, `vlan-access` revert, `vlan-trunk-add` revert, `vlan-delete=3901`)** | **`vlan-access` & `vlan-delete` PASS**; **`vlan-trunk-add` revert FAIL** (AOS-CX `{}` vs `null` OVSDB clear semantic found; `1/1/7` restored & verified) | - **`vlan-create=3901:hpen-test` (`PASS`, `rc=0`):** dry run + `-apply` verified.<br>- **`vlan-access=3901 -apply -revert-after` (`PASS`, `rc=0` on all 3 ports!):** `1/1/20` (spare down, `vlan_mode: null, vlan_tag: null`), `1/1/6` (game-console, `vlan_mode: null, vlan_tag: 30`), and `1/1/7` (client phone, `90s` hold) **all exited `rc=0`: `restored port ... exactly and verified by read-back`**!<br>- **Safety guard proven:** When `1/1/7` still held `3901` in `vlan_trunks` (from the `trunk-add` bug below), `vlan-delete=3901` refused cleanly (`port 1/1/7 still uses VLAN 3901: remove it from the port first`); once cleared, **`cx-write -set vlan-delete=3901 -apply` exited `rc=0`: `APPLIED and verified by read-back: vlan delete 3901 ""`**!<br>- **`vlan-trunk-add` revert bug (`internal/writeguard/vlan.go`):** When a port starts with empty `vlan_trunks: {}` and `vlan-trunk-add=3901` adds `"3901"`, `Revert` sends `"vlan_trunks": {}` in `PATCH`. On AOS-CX `FL.10.18.1002`, **both `"vlan_trunks": {}` and `"vlan_trunks": []` are OVSDB merge no-ops (`HTTP 204` leaving `"3901"` in `vlan_trunks`); ONLY `"vlan_trunks": null` clears `vlan_trunks` back to `{}`** (proven live on `1/1/7`, `logout 200`).<br>- **`S2` controller `stat/sta` note:** During the 90s `vlan-access=3901` hold on `1/1/7`, the idle handset transmitted zero frames on isolated VLAN `3901` (no gateway/DHCP on `3901`), so CX learned 0 MACs in `vlans/3901/macs` and UniFi `stat/sta` retained last-seen `vlan: 61` until traffic resumed on `61` after revert. | `04:41Z`–`04:49Z` | In `RevertPortVLAN` (`vlan.go`), send `"vlan_trunks": null` (and allow `null` in `PortVLANPATCHAllowed`) whenever the saved `before` `vlan_trunks` is empty (`"{}"` or `"[]"`). |
| **5. `S1` / `S11` (plug spare device / move cable between spare ports)** | **BLOCKED** (physical cabling) | Spare ports `1/1/10–24` are uncabled (`peers_count: 0` in NetBox, `shutdown`) and the run is unattended overnight with no physical operator on-site to move a patch lead. | `04:40Z` | Run when a physical device/patch cable is moved by hand, or skip in unattended runs. |
| **6. `S7` (Mist egress blocked for >= 2 polls, then restored)** | **PASS** | Ran `lab -live-mist-switch` (`mist_seconds=30`, `-max-age 90s`, `-inform-interval 6s`):<br>- Baseline: `/healthz` **`200 ok`** (`newest observation 1s old`).<br>- Blocked Mist HTTPS egress for `>3` poll intervals: `/healthz` flipped to **`503 unhealthy` at `+90.5 s`** (`{"name":"source_mist-switch","healthy":false,"detail":"newest observation 1m31s old"}`); in `stat/device.port_table`, **`0` ports were falsely marked `up: false`** (`up` omitted/`null` on stale informs, byte counters never zeroed).<br>- Restored Mist egress: `/healthz` recovered to **`200 ok` in `25.2 s`** (`newest observation 1s old`). | `04:43Z`–`04:45Z` | Mark `S7` **PASS**. |
| **7. `S10` (Forget switch in controller & re-adopt)** | **FAIL** (real `10.6.109` sends top-level `_type: "setdefault"`) | Forgetting `USWF001` via `POST /api/s/default/cmd/sitemgr {"cmd": "delete-device", "mac": "02:e1:02:91:1e:52"}` (`HTTP 200`) caused `10.6.109` to reply with **top-level `_type: "setdefault"`** (not `_type: "cmd", cmd: "set-default"`). Verbatim log:<br>`controller command "setdefault" class=lifecycle disposition=ack-virtual`<br>`ignoring unknown response _type "setdefault"`<br>`[02:e1:02:91:1e:52] inform: HTTP 400 after 3 x 200`<br>Because `inform.Session.Apply` ignored `_type: "setdefault"`, the session kept encrypting informs with the deleted `x_authkey` instead of detaching/resetting to `DefaultKey` (`_default_key: true`) and wiping the persisted state-store key, so `10.6.109` rejected every subsequent inform with `HTTP 400` and the switch never re-appeared as pending. (`USWF001` was then cleanly re-adopted with fresh state and verified `device_count: 2, shadow_exact: true`.) | `02:28Z` | Handle top-level `_type: "setdefault"` (and `"set-default"`) in `inform.Session.Apply` + `statestore` by clearing the adopted key back to `DefaultKey` and re-entering `ADOPTING`. |

### 2026-12-07: verification of `a7fca56` (D-066 fixes: `V4` `vlan-trunk-add` revert on empty & pre-existing trunk lists, and `V13`/`S10` top-level `setdefault` forget/re-adopt)

Commit under test: **`a7fca56a661871ce3d092dbcdfbe5d21aafd6acd`** (`claude/brave-ride-5fiokl`), observed `2026-12-07T06:31:00Z`–`06:32:51Z`. Offline Go suite on lab VM (`go1.27.4`): `gofmt` PASS, `go vet ./...` PASS, `go test ./... -count=1` **PASS across all 22 packages** (`scan-identifiers` clean on 232 files, `inbox -check` `0 open, 10 closed, 0 invalid`).

| Item | Status | Observed real-hardware / controller result (`a7fca56`) | UTC | Next action |
|---|---|---|---|---|
| **1. `V4` (`vlan-trunk-add` revert: empty trunk & pre-existing trunk list + `vlan-delete`)** | **PASS (`100%`)** | - **Case A — Empty initial `vlan_trunks` (`1/1/7` client port, `90s` hold):** `cx-write -port 1/1/7 -set vlan-trunk-add=3901 -apply -revert-after 90s` exited **`rc=0`**: `APPLIED and verified by read-back: port 1/1/7 vlan trunk-add 3901` -> held 90s -> **`restored port 1/1/7 exactly and verified by read-back`**.<br>- **Case B — Pre-existing trunk list (`1/1/20` spare down port holding `{3902}`, `15s` hold):** Configured base trunk `{3902}` on `1/1/20`, then ran `cx-write -port 1/1/20 -set vlan-trunk-add=3901 -apply -revert-after 15s` -> exited **`rc=0`**: **`restored port 1/1/20 exactly and verified by read-back`** (`{3902}` preserved, `3901` removed!). Immediately ran `cx-write -set vlan-delete=3901 -apply` while `{3902}` remained on `1/1/20` -> **`rc=0` (`APPLIED and verified by read-back: vlan delete 3901 ""`)**, proving `3901` was completely cleared from `1/1/20`. Restored `1/1/20` to `null/{}` and deleted `3902` via `cx-write` (`rc=0`).<br>- **Final CX verification (`logout 200`):** `exact_match_pre: true, v3901_http: "404", v3902_http: "404"`, audit lines: `18`. | `06:31Z`–`06:32Z` | Close `V4` **PASS**. |
| **2. `V13` / `S10` (Controller forget `setdefault` & re-adopt on `10.6.109`)** | **PASS (`100%`, zero `HTTP 400`)** | Started `lab` (`USWF001` restored adoption -> `CONNECTED`), sent `POST /api/s/default/cmd/sitemgr {"cmd": "delete-device", "mac": "02:e1:02:91:1e:52"}` (`HTTP 200`). Verbatim log:<br>`controller command "setdefault" class=lifecycle disposition=ack-virtual`<br>`setdefault received, factory reset, back to PENDING`<br>`state=PENDING controller replies=map[setdefault:1 setparam:2]`<br>`[02:e1:02:91:1e:52] inform: HTTP 404 (nothing queued)`<br>`USWF001` immediately re-appeared as pending (`adopted: false`) in `stat/device`; sent `cmd/devmgr {"cmd": "adopt", "mac": "02:e1:02:91:1e:52"}` (`HTTP 200`) -> `authkey adopted from mgmt_cfg, now ADOPTING` -> **`adoption handshake complete -> CONNECTED`**, **zero `HTTP 400` responses** (`S10_ZERO_HTTP_400: true`), new key persisted to `-state-dir`, DB baseline verified (`shadow_exact: true, device_count: 2`). | `06:31Z` | Close `V13` / `S10` **PASS**. |
| **3. `S1` (Device link/MAC appearance on `1/1/6` game-console & `1/1/7` client phone) & `cx-write` `KindAdmin` real-firmware bug** | **`S1` PASS**; **`cx-write -set admin=...` FAIL** (2 real-firmware `user_config.admin` bugs found; both ports restored & verified `link_state: up`) | - **`S1` live link-down -> link-up client attribution (`PASS`):**<br>  - **Before (`1/1/6` & `1/1/7` shut down):** `clients -summary` `per access port: 1/1/1=4 1/1/24=1 1/1/5=1 1/1/8=1 1/1/9=1` (`1/1/6` & `1/1/7` absent); controller `stat/sta` on ports `6, 7`: **`[]` (`0` clients)**.<br>  - **After (`1/1/6` & `1/1/7` brought administratively up):** `clients -summary` `per access port: 1/1/1=2 1/1/24=1 1/1/5=1` **`1/1/6=1 1/1/7=1`** `1/1/8=1 1/1/9=1`; controller `stat/sta` immediately populated **both** wired clients on their exact ports and VLANs: **`(sw_port: 6, vlan: 30, wired_rate_mbps: 100)`** (game-console) and **`(sw_port: 7, vlan: 61, wired_rate_mbps: 1000)`** (client phone)! (`S11` physical patch-lead swap between port numbers remains out of scope—owner confirmed cables stay in place.)<br>- **Two real-firmware `cx-write` `KindAdmin` bugs uncovered on `FL.10.18.1002` (`internal/writeguard/writeguard.go` & `internal/aoscx/write.go`):**<br>  1. **`w.current` fails on CLI `no shutdown` ports (`rc=1`):** On `1/1/6` & `1/1/7`, `GET /system/interfaces/<id>` returns `"admin": null` and `user_config` has no `"admin"` key, so `cx-write -port 1/1/7 -set admin=down` fails with: `cannot read the current value, not writing: writeguard: admin state not present in the switch's reply`. (`v.Admin == nil && v.UserConfig.Admin == nil` means `"up"`, matching `aoscx.Normalize`.)<br>  2. **`PATCH {"admin": "up"}` alone is a silent false-positive no-op:** On spare shut-down port `1/1/20`, `PATCH {"admin": "up"}` returns `HTTP 204` and sets top-level `admin: "up"`, **but leaves `user_config.admin: "down"` untouched and `error: "Administratively down"` (port stays shut down while `cx-write` falsely reports `APPLIED and verified by read-back`!)**. Sending **`{"admin": v, "user_config": {"admin": v}}`** (`v` in `{"up", "down"}`) partial-merges into `user_config` (preserving all 12 sibling `user_config` keys) and actually transitions `admin_state` / `error` (`"Administratively down"` <-> `"Waiting for link"` / `link_state: "up"`).<br>- **Restoration verified (`logout 200`):** `1/1/6` (`link_state: "up", 100M, VLAN 30`), `1/1/7` (`link_state: "up", 1000M, VLAN 61`), `1/1/20` (`shutdown`), lab MongoDB wiped (`shadow_exact: true, device_count: 2, user_count: 1`). | `08:09Z`–`08:13Z` | Fix `KindAdmin` in `writeguard.go` + `WritePATCHAllowed` (`write.go`): read `v.UserConfig.Admin` first (defaulting `nil`/`nil` to `"up"`), PATCH `{"admin": v, "user_config": {"admin": v}}`, and verify `v.UserConfig.Admin == v`. |

### 2026-12-07: verification of `ddcbc9a` (D-068 real-firmware `cx-write -set admin=` re-run, AOS-CX interface/PoE write schema, and isolated controller upgrade to UniFi Network `11.1.61` + `system_cfg` captures)

Commit under test: **`ddcbc9ac210f0231d4c0098ac653598962db9c4a`** (`claude/brave-ride-5fiokl`), observed `2026-12-07T09:20:00Z`–`09:49:00Z`. Offline Go suite on lab VM (`go1.27.4`): `gofmt` PASS, `go vet ./...` PASS, `go test ./... -count=1` **PASS across all 23 packages** (including `internal/apintent`). Isolated lab controller upgraded to official **UniFi OS Server `5.1.42` + UniFi Network `11.1.61` (`atag_11.1.61_38169`, PostgreSQL `14/apps`)** with `nftables` LAN isolation blocking external `:8080` and UDP `10001/10003/1900`.

| Item | Status | Observed real-hardware / `11.1.61` controller result (`ddcbc9a`) | UTC | Next action |
|---|---|---|---|---|
| **1. D-068 `cx-write -set admin=up\|down` real-firmware re-run (`FL.10.18.1002`)** | **PASS (`4/4`)** | - **`1/1/20` (spare shut-down) `admin=down` idempotent (`rc=0`):** `before="down" -> APPLIED and verified by read-back`.<br>- **`1/1/20` `admin=up -apply -revert-after 8s` (`rc=0`):** Mid-hold GET: `{"admin": "up", "user_config.admin": "up", "error": "Waiting for link"}`; post-revert GET: `{"admin": "down", "user_config.admin": "down", "error": "Administratively down"}`.<br>- **`1/1/4` (pure CLI `no shutdown`: `admin: null`, `user_config.admin` absent) dry-run (`rc=0`, zero writes):** `1/1/4 admin="down": before="up" -> DRY RUN: would set admin to "down"`.<br>- **`1/1/7` (client phone `no shutdown`) `admin=down -apply -revert-after 8s` (`rc=0`):** Mid-hold GET: `{"admin": "down", "user_config.admin": "down", "admin_state": "down", "link_state": "down", "error": "Administratively down"}`; post-revert GET: `{"admin": "up", "user_config.admin": "up", "admin_state": "up", "link_state": "up", "link_speed": 1000000000, "error": null}`. (`CX_LOGOUT: 200`, `11` audit lines.) | `09:20Z`–`09:21Z` | Close D-068 **PASS**. |
| **2. AOS-CX `FL.10.18.1002` `Interface` & `PoE_Interface` write-property schema** | **PASS** | - **Top-level `/rest/v10.18/system/interfaces/<id>` relevant keys & types:** `admin` (`null\|str`), `admin_state` (`str`), `autonegotiation` (`str`), `autoneg_result` (`str`), `description` (`str`), `duplex` (`str`), `error` (`null\|str`), `error_control` (`str`), `flow_control_status` (`dict`), `link_speed` (`int`), `link_state` (`str`), `mtu` (`int`), `pause` (`null\|str`), `poe_interface` (`str` URI), `port_description` (`str`), `speed_downshift` (`bool`), `user_config` (`dict`), `vlan_mode` (`null\|str`), `vlan_tag` (`null\|dict`), `vlan_trunks` (`dict`), `applied_vlan_mode` (`str`), `applied_vlan_tag` (`dict`), `applied_vlan_trunks` (`dict`).<br>- **`user_config` keys & types:** `admin` (`str`: `"up"\|"down"`), `eee` (`bool`), `error_control` (`str`), `interpacket_gap` (`str`), `leader_follower` (`str`), `link_clock_tolerance` (`str`), `link_state_snmp_if_mib_trap` (`bool`), `link_state_snmp_trap` (`bool`), `pause_override` (`bool`), `speed_downshift` (`bool`), `speed_override` (`bool`), `split_count` (`str`), `vsb_partner_link_timeout` (`int`). *(Note: CLI speed/duplex/autoneg overrides live under `user_config` when set — e.g. `autoneg`, `speeds`, `duplex`; omitted from `user_config` when on default autoneg.)*<br>- **`/rest/v10.18/system/interfaces/<id>/poe_interface` keys & types:** `config` (`dict` — keys & sample safe enums: `{"admin_disable": bool, "allocate_by_method": "usage", "cfg_power_pairs": "alt-a-and-alt-b", "pd_class_override": bool, "pre_standard_detect": bool, "priority": "low"}`), `effective_allocate_by_method` (`str`), `effective_priority` (`str`), `measurements` (`dict`: `average_power, current, peak_power, power_drawn, voltage`), `pd_information` (`dict`), `pd_signature` (`str`), `pd_type` (`str`), `poe_cycle_timeout` (`int`), `poe_port_power_consumed_average` (`float`), `power_down` (`dict`: `state`), `power_mgmt` (`dict`: `port`), `pre_std_device_status` (`str`), `self_test_status` (`str`), `statistics` (`dict`), `status` (`dict`). | `09:16Z`–`09:20Z` | Use exact CX property names in managed-mode writers. |
| **3. `model_profiles.json` `hw_caps` / `radio_caps` audit & `11.1.61` Run 1 captures** | **PASS (completed in Batch 2 below)** | - **`model_profiles.json` finding:** **0 of 182 models in `internal/emu/model_profiles.json` carry `hw_caps`** (`ModelProfile` has no `hw_caps` field), and **0 of 182 carry non-zero `radio_caps`**. `USWF001` (`EAV-XG-24-PoE`) and 29 other PoE switches carry `poe_caps: 7` on ports `1..24`, **but `internal/inform/tables.go` `portTable()` omits `"port_poe": true`**, whereas `11.1.61` bytecode (`com/ubnt/service/config/i/aSqUlVeW`) gates `switch.port.N.poe` on **`port_poe`**!<br>- **Item 1 (`11.1.61` VLANs & native override, `_type: "setparam"`):** Unlike `10.6.109` (`switch.vlan.status=disabled`), **`11.1.61` emits full `switch.vlan.*` & `switch.port.*` lines**! Baseline has `switch.vlan.1.id=1`, `switch.vlan.1.mode=untagged`, `switch.vlan.1.status=enabled`; creating VLAN `3901` added:<br>  `+ switch.vlan.2.id=3901`<br>  `+ switch.vlan.2.mode=tagged`<br>  `+ switch.vlan.2.status=enabled`<br>  Setting Port 5 `native_networkconf_id=<3901>, tagged_vlan_mgmt=block_all` added:<br>  `+ switch.port.5.pvid=3901`<br>  `+ switch.vlan.1.port.5.mode=exclude`<br>  `+ switch.vlan.2.port.5.mode=untagged`<br>  `+ switch.vlan.3.port.5.mode=exclude`<br>  And `portconf` trunk profile on Port 7 emitted `switch.port.7.pvid=3901`, `switch.vlan.1.port.7.mode=tagged`, `switch.vlan.2.port.7.mode=untagged`, `switch.vlan.3.port.7.mode=tagged`.<br>- **Item 4A (`11.1.61` AP radio with `radio_caps: 0`, `_type: "setparam"`):** Baseline: `radio.1.phyname=wifi-6e` (`freq=6135, ieee_mode=11naht40, txpower_mode=auto, txpower=auto`), `radio.2.phyname=wifi-na` (`channel=auto, ieee_mode=11naht40`), `radio.3.phyname=wifi-ng` (`channel=auto, ieee_mode=11nght20, cwm.mode=0`). Setting `channel` (`ng=6, na=44, 6e=37`) + `ht` (`ng=40, na=80, 6e=160`) emitted:<br>  `+ radio.2.channel=44`, `+ radio.3.channel=6`, `+ radio.3.cwm.mode=1`, `+ radio.3.ieee_mode=11nght40` *(note: with `radio_caps=0`, `radio.2` stayed `11naht40` and `radio.1` `wifi-6e` stayed `freq=6135`!)*.<br>  Setting `tx_power_mode=medium` emitted `+ radio.{1,2,3}.txpower_mode=medium` (`txpower=auto`); setting `tx_power_mode=custom, tx_power=17` emitted `+ radio.{1,2,3}.txpower_mode=custom` and `+ radio.{1,2,3}.txpower=17`. `capture-check -reviewed-full`: **`rc=0` PASS**. | `09:44Z` | Completed in Batch 2 below. |
| **4. `11.1.61` Batch 2 complete captures: Item 1 (tagged/excluded), Item 2 (PoE, speed/duplex, port disable), Item 3 (WPA2-PSK/WPA3/VLAN/band/hidden WLAN), Item 4B (`radio_caps != 0` & band disable)** | **PASS (`capture-check -reviewed-full` `rc=0`, `<PSK>` redacted)** | All replies on `11.1.61` arrived as `_type: "setparam"` with full `system_cfg`:<br>- **Item 1 remaining diffs (`tagged_vlan_mgmt` custom vs auto):**<br>  - Port 6 `native=Default(1), tagged_vlan_mgmt="custom", excluded_networkconf_ids=[<3902>]` (`3901` tagged, `3902` excluded): `+ switch.vlan.1.port.6.mode=untagged`, `+ switch.vlan.2.port.6.mode=tagged`, `+ switch.vlan.3.port.6.mode=exclude` *(no `switch.port.6.pvid` line when native is VLAN 1)*.<br>  - Port 6 `native=Default(1), forward="all", tagged_vlan_mgmt="auto"` (all VLANs tagged): removes all `switch.vlan.*.port.6.mode` lines (port inherits each `switch.vlan.M.mode`: `1=untagged`, `2..N=tagged`).<br>- **Item 2 (PoE, speed/duplex/autoneg, port disable):**<br>  - Advertising `port_table[].port_poe: true` (where `poe_caps != 0`, tested with `hw_caps: 6144`) emits baseline `switch.port.1..24.poe=auto`. `poe_mode="off"` on Port 5: `- switch.port.5.poe=auto` / `+ switch.port.5.poe=shutdown`; `poe_mode="auto"`: `- switch.port.5.poe=shutdown` / `+ switch.port.5.poe=auto`.<br>  - `autoneg=false, speed=100, full_duplex=true` on Port 5: `+ switch.port.5.autoneg=disabled`, `+ switch.port.5.duplex=enabled`, `+ switch.port.5.speed=100`, `+ switch.port.5.ld_mode=disabled`.<br>  - Port disable: `forward="disabled"` alone (both manual override and `portconf`) emitted `noop` (`0` `system_cfg` changes); with `-exp-switch-feature-caps 1073741823`, `port_security_enabled=true, port_security_mac_address=[]` emitted `- switch.port.5.port-security=disabled`, `+ switch.port.5.status=disabled`, `+ switch.port.5.port-security=enabled`.<br>- **Item 3 (AP WLAN WPA2-PSK / WPA3 / VLAN / band / hidden / disable via `/v2/api/site/default/apgroups`):**<br>  - **Security keys:** **`wireless.N.security` is always `"none"` even for WPA2/WPA3!** Security lives in `aaa.N.*`:<br>    - Open WLAN: `aaa.N.status=disabled` (no `wpa*` keys).<br>    - WPA2-PSK (`security="wpapsk", wpa_mode="wpa2", wpa_enc="ccmp"`): `aaa.1.status=enabled`, `aaa.1.wpa=2`, `aaa.1.wpa.1.pairwise=CCMP`, `aaa.1.wpa.key.1.mgmt=<redacted>` (`WPA-PSK`), `aaa.1.wpa.psk=<PSK>`, `aaa.1.pmf.status=disabled`, `aaa.1.pmf.mode=0`.<br>    - WPA2/WPA3 transition + 6 GHz (`wpa3_support=true, wpa3_transition=true, pmf_mode="optional", wlan_bands=["2g","5g","6g"]`): 5G/2G (`aaa.1`, `aaa.2`) get `aaa.N.wpa3.support=enabled`, `aaa.N.wpa3.transition=enabled`, `aaa.N.pmf.status=enabled`, `aaa.N.pmf.mode=1`; 6G (`aaa.3`, `wireless.3.parent=wifi-6e`) gets `aaa.3.wpa3.support=enabled`, `aaa.3.wpa3.transition=disabled`, `aaa.3.pmf.status=enabled`, `aaa.3.pmf.mode=2`, `aaa.3.sae.psk.1.psk=<PSK>`.<br>  - **VLAN keys:** Tagged VLAN `3901` sets `aaa.N.br.devname=br0.3901`, `vlan.status=enabled`, `vlan.1.devname=eth0`, `vlan.1.id=3901`, `bridge.2.devname=br0.3901`, `bridge.2.port.1.devname=ath0`, `bridge.2.port.2.devname=eth0.3901`. Switching `networkconf_id` to untagged `Default` changes `aaa.N.br.devname=br0`, `vlan.status=disabled`, `bridge.1.port.N.devname=athX`.<br>  - **Band selection:** Emits one `wireless.N` + `aaa.N` pair per enabled band, linked by `wireless.N.parent=wifi-na` (5 GHz, `radio.2.devname=ath0`), `wifi-ng` (2.4 GHz, `radio.3.devname=ath1`), `wifi-6e` (6 GHz, `radio.1.devname=ath2`).<br>  - **Hidden:** `hide_ssid=true` flips both `aaa.N.hide_ssid=true` and `wireless.N.hide_ssid=true`.<br>  - **Disable (`enabled=false`):** Removes all `wireless.N.*`, `aaa.N.*`, and `radio.M.{devname,status=enabled}` lines.<br>- **Item 4B (`radio_caps=50479108, radio_caps2=65` + band disable):**<br>  - `channel` & `ht` output matched `radio_caps=0` (`radio.2.channel=44`, `radio.3.channel=6`, `radio.3.cwm.mode=1`, `radio.3.ieee_mode=11nght40`).<br>  - `tx_power_mode` `low` -> `medium` -> `high` -> `custom` (`tx_power=17`): `radio.{1,2,3}.txpower_mode=low\|medium\|high` (`txpower=auto`), then `radio.{1,2,3}.txpower_mode=custom` + `radio.{1,2,3}.txpower=17`.<br>  - **Band disable:** `radio_table[na].disabled=true` is ignored (`noop`); **`radio_table[na].tx_power_mode="disabled"` disables the radio**, emitting `- radio.2.txpower_mode=custom`, `- radio.2.status=enabled`, `- wireless.1.status=enabled`, `- bridge.1.port.2.devname=ath0`, `+ radio.2.txpower_mode=disabled`, `+ radio.2.status=disabled`, `+ wireless.1.status=disabled`. | `10:06Z`–`10:11Z` | Turn observed `11.1.61` keys into PoE, WLAN (PSK/VLAN/band/hidden), and AP radio power/disable rules; verify D-069 `-cx-vlans` live next. |

### 2026-12-07: verification of `6b3ae4e` (D-069 live `-cx-writes -cx-vlans` dry-run & `-cx-writes-apply` from UniFi `11.1.61` to real CX `1/1/20`, plus stock `port_poe` verification)

Commit under test: **`6b3ae4e`** (`claude/brave-ride-5fiokl`), observed `2026-12-07T10:27:30Z`–`10:31:35Z`. Offline Go suite on lab VM (`go1.27.4`): `gofmt` PASS, `go vet ./...` PASS, `go test ./... -count=1` **PASS across all 24 packages** (including `internal/vlanintent`).

| Item | Status | Observed real-hardware / `11.1.61` controller result (`6b3ae4e`) | UTC | Next action |
|---|---|---|---|---|
| **1. Stock `6b3ae4e` `port_table[].port_poe: true` (with `hw_caps: 0`)** | **PASS** | Unmodified `6b3ae4e` (`hw_caps: 0`, `port_poe: true` on `poe_caps != 0` ports) made `11.1.61` emit **`switch.port.1.poe=auto` .. `switch.port.24.poe=auto`** and `poe_mode="off"` on Port 20 emitted **`switch.port.20.poe=shutdown`** (`poe_port` alone is sufficient; no `hw_caps` override required). | `10:27Z`–`10:28Z` | Wire `switch.port.N.poe=auto\|shutdown` into `controller-intents.yaml` / `intent`. |
| **2. D-069 `lab -live-aoscx -cx-writes -cx-vlans` DRY RUN (`11.1.61` -> CX `1/1/20`)** | **PASS (with expected dry-run precheck note)** | - Baseline: `vlan intent: baseline taken (0 test VLAN(s), 0 port(s)); nothing is written for existing state`.<br>- Create VLAN `3901`: `vlan intent: DRY RUN vlan-create vlan 3901; run with -cx-writes-apply to write`.<br>- Put Port 20 (`1/1/20`) native=`3901`: `vlan intent: FAILED port-access port 20 vlan 3901: VLAN 3901 does not exist (create it first): <nil>` *(expected in dry-run because `vlan-create 3901` did not write to CX, so `DoPortVLAN`'s `VLANExists(3901)` precheck saw `404`)*.<br>- CX read-back: `VLAN 3901 = 404`, `1/1/20` untouched (`P20_UNCHANGED: True`). | `10:27Z`–`10:28Z` | Optional polish: skip `VLANExists` check when `dryRun == true` (or track dry-run created VLANs). |
| **3. D-069 `lab -live-aoscx -cx-writes -cx-vlans -cx-writes-apply` LIVE (`11.1.61` -> real CX `1/1/20`)** | **PASS (`5/5` ops verified on CX + 1 `access -> trunk-add` nuance noted)** | Verbatim `lab` log + simultaneous CX REST read-backs:<br>1. `10:30:29 vlan intent: baseline taken (0 test VLAN(s), 0 port(s))`<br>2. **Create VLAN `3901` in UniFi `11.1.61`:** `10:30:41 vlan intent: APPLIED vlan-create vlan 3901 verified by read-back` -> CX `GET /system/vlans/3901` **`200` `{"id": 3901, "name": "hpen-unifi-3901", "admin": "up"}`**.<br>3. **Set Port 20 `native=3901, block_all`:** `10:30:51 vlan intent: APPLIED port-access port 20 vlan 3901 verified by read-back` -> CX `1/1/20`: **`vlan_mode: "access", vlan_tag: {"3901": ...}, vlan_trunks: {}`**.<br>4. **Switch Port 20 to `native=Default(1), tagged=custom []` (`3901` tagged):** `10:31:01 vlan intent: APPLIED port-trunk-add port 20 vlan 3901 verified by read-back` -> CX `1/1/20`: `vlan_mode: "native-untagged", vlan_trunks: {"3901": ...}` *(nuance: because `1/1/20` came directly from `port-access 3901`, `vlan_tag` stayed `{"3901": ...}` alongside `vlan_trunks: {"3901": ...}`, and `vlanintent.Removed` also logged a spurious `ignored` line alongside the `Diff` op when switching from `pvid=3901` to `tagged=3901` on the same VLAN)*.<br>5. **Delete VLAN `3901` in UniFi `11.1.61`:** `10:31:32 vlan intent: APPLIED port-restore port 20 verified by read-back`, then `10:31:33 vlan intent: APPLIED vlan-delete vlan 3901 verified by read-back` -> Final CX read-back (`CX_LOGOUT: 200`): **`1/1/20` `{"admin": "down", "uc_admin": "down", "vlan_mode": null, "vlan_tag": null, "vlan_trunks": {}}` (100% exact match to pre-test state!) and `vlans/3901` `404`**. (`9` audit lines.) | `10:30Z`–`10:31Z` | Close D-069 live check **PASS** (optional: clear `vlan_tag` back to saved native when transitioning `port-access -> port-trunk-add`). |
| **4. All-28-ports read-only `user_config` scan on CX (`FL.10.18.1002`)** | **OBSERVED** | Across all 28 interfaces on the real CX, every port uses default autonegotiation (`speed_override: false`, no explicit speed/duplex override keys set in `user_config`; SSH CLI remains disabled per non-negotiable scope). Full union of `user_config` keys across all 28 ports: `admin`, `eee`, `error_control`, `interpacket_gap`, `leader_follower`, `link_clock_tolerance`, `link_state_snmp_if_mib_trap`, `link_state_snmp_trap`, `pause_override`, `speed_downshift`, `speed_override`, `split_count`, `vsb_partner_link_timeout`. | `10:27Z` | Defer CX speed/duplex writer until spare lab-owned CX is wired & pinned by owner. |

### 2026-12-07: verification of `85a28c6` / `5449dd3` (D-070 AP47 test-bed queue: full `0600` Mist backup, `-ap-managed` dry-run & live apply, WPA2 fail-closed, `radio_config` hierarchy & `null` clear, `S6` reboot convergence, and verified restore)

Commit under test: **`85a28c6`** (`claude/brave-ride-5fiokl`), observed `2026-12-07T10:40:00Z`–`10:52:00Z`. Offline Go suite on lab VM (`go1.27.4`): `gofmt` PASS, `go vet ./...` PASS, `go test ./... -count=1` **PASS across all 24 packages**. Full local `0700`/`0600` Mist backup (`device.json`, `device-stats.json`, `site.json`, `site-setting.json`, `site-wlans.json`, `derived-wlans.json`, `org-rftemplates.json`, `org-deviceprofiles.json`) saved outside Git before any write.

| Item | Status | Observed real-hardware / `11.1.61` + Mist GC3 result (`85a28c6`) | UTC | Next action |
|---|---|---|---|---|
| **1A. `lab -ap-managed` DRY RUN (`11.1.61` -> AP47)** | **PASS** | Verbatim log:<br>`ap managed mode: baseline taken (0 WLAN(s), 2 radio channel(s)); only later changes are applied`<br>`ap managed mode: DRY RUN radio band 5 channel 44 (was (none), verified=false)`<br>`ap managed mode: DRY RUN wlan-create ssid="hpen-test-m1" bands=[5] hide=false (was , verified=false)`<br>`ap managed mode: left alone: WLAN "hpen-test-wpa2": security "secured-or-unknown" is not carried to Mist yet (only open: the passphrase key has not been observed)`<br>`ap managed mode: FAILED wlan-disable ssid="hpen-test-m1" bands=[5] hide=false: no WLAN named "hpen-test-m1" at this site` *(expected in dry-run since `wlan-create` did not write to Mist)*.<br>Mist read-back after dry-run: `site_wlans = []`, `radio_config = null`. | `10:42Z` | Dry-run proven safe. |
| **1B. `lab -ap-managed -ap-managed-apply` LIVE (`11.1.61` -> real AP47) + D-070 WPA2 fail-closed** | **PASS (`6/6`)** | Verbatim log + simultaneous Mist API read-backs:<br>1. `ap managed mode: baseline taken (0 WLAN(s), 2 radio channel(s))`<br>2. **Open WLAN on VLAN `3901` (`5 GHz`, `hide_ssid=false`):** `ap managed mode: APPLIED wlan-create ssid="hpen-test-m1" bands=[5] hide=false (was , verified=true)` -> Mist `GET /sites/{site}/wlans`: **`[{"ssid": "hpen-test-m1", "enabled": true, "hide_ssid": false, "vlan_enabled": true, "vlan_id": 3901, "bands": ["5"], "auth_type": "open", "apply_to": "aps", "ap_ids_len": 1}]`** (`aaa.1.br.devname=br0.3901` -> Mist `vlan_id: 3901` proven live!).<br>3. **5 GHz channel `44`:** `ap managed mode: APPLIED radio band 5 channel 44 (was (none), verified=true)` -> Mist `devices/{id}.radio_config`: **`{"band_5": {"channel": 44}}`**, AND **live AP47 RF telemetry (`stats/devices/{id}.radio_stat.band_5`) retuned to `{"channel": 44, "bandwidth": 40}`**! Resetting UniFi channel to `"auto"` logged: `ap managed mode: left alone: band 5 channel "auto": auto (or not a number) means leave the AP alone`.<br>4. **Hide / unhide:** `ap managed mode: APPLIED wlan-hide ssid="hpen-test-m1" bands=[5] hide=true (was false, verified=true)` -> Mist `hide_ssid: true`; then `APPLIED wlan-hide ... hide=false (was true, verified=true)` -> Mist `hide_ssid: false`.<br>5. **WPA2-PSK fail-closed (D-070):** Created `hpen-test-wpa2` (`security="wpapsk"`) in `11.1.61` -> logged `ap managed mode: left alone: WLAN "hpen-test-wpa2": security "secured-or-unknown" is not carried to Mist yet` and Mist `site/wlans` contained **only** `hpen-test-m1` (`hpen-test-wpa2` never written!).<br>6. **Disable:** `ap managed mode: APPLIED wlan-disable ssid="hpen-test-m1" bands=[5] hide=false (was true, verified=true)` -> Mist `enabled: false`. (`8` audit lines.) | `10:42Z`–`10:49Z` | Close D-070 open-WLAN + VLAN + channel + hide + disable + WPA2-fail-closed **PASS**. |
| **2. AP47 `radio_config` acceptance, RF object hierarchy, & `null` clear discovery** | **PASS** | - **Current Mist RF hierarchy on this AP47:** `site/setting` has no `radio_config` (`{}`); the site points to an **Org RF Template** (`rftemplate_id`: `band_24` 20MHz 8-17dBm, `band_5` 40MHz ch `[36..48, 149..161]` 8-17dBm, `band_6` 320MHz 8-17dBm), and the AP47 points to an **Org Device Profile** (`deviceprofile_id`, whose `radio_config` overrides `band_6` to `channel: 85, bandwidth: 160, power: 24`). By default AP47 has `radio_config: null` (`has_radio_config: false`).<br>- **Device-level `radio_config` overrides `deviceprofile_id` cleanly:** Tested `channel=44` (live RF retuned to ch `44`), `ap-write -set radio=5:power=14 -apply -revert-after 8s` (`rc=0`, verified & reverted), and `ap-write -set radio=5:disabled=true -apply -revert-after 8s` (`rc=0`, verified & reverted).<br>- **Key Mist API discovery:** **`PUT /api/v1/sites/{site}/devices/{id}` with `{"radio_config": null}` completely deletes the device-level `radio_config` override (`has_radio_config: false, radio_config: null`)**, restoring pure `deviceprofile_id` / `rftemplate_id` inheritance (unlike OVSDB partial merge, `radio_config: null` clears the whole override!). | `10:44Z`–`10:49Z` | Target device-level `radio_config` on AP47; `{"radio_config": null}` can also restore clean inheritance when going back to `auto` if desired. |
| **3. `S6` (AP47 reboot & persona re-convergence)** | **PASS** | Triggered `POST /api/v1/sites/{site}/devices/{id}/restart` (`pre_uptime = 4840017s`): Mist reported `status: "connected"` again at **`+125.9 s`** with reset **`new_uptime = 88s`**. After one Mist poll cycle (`32s`), `11.1.61` `stat/device` showed `UAPA697` **`state: 1` (`CONNECTED`), `adopted: true`, `uptime: 229`**, and `/healthz` returned **`HTTP 200`** (`device_ap: state CONNECTED`, `source_mist: healthy: true`). | `10:49Z`–`10:52Z` | Close `S6` (AP reboot) **PASS**. |
| **5. Final restore & read-back against `0600` backup** | **PASS (`0` diff)** | Deleted test WLANs and restored `radio_config: null`; verified against `0600` backup:<br>- `mist_status`: **`"connected"`** (`uptime: 88s`)<br>- `device_config_diff_keys_vs_backup` (excluding `modified_time`): **`[]` (`0` keys differ!)**<br>- `has_radio_config`: **`false`**<br>- `site_wlans_count_vs_backup`: **`[0, 0]`**<br>- `derived_wlans_count_vs_backup`: **`[2, 2]`**, `derived_wlans_enabled_match`: **`true`**<br>- Live `radio_stat`: `band_24` ch `11` (`20` MHz), `band_5` ch `149` (`40` MHz, `17` dBm), `band_6` ch `85` (`160` MHz, `17` dBm). | `10:52Z` | Home AP47 100% restored and verified live. |

### 2026-12-07: verification of `a847524` (D-071 `access -> tagged` transition on `1/1/20`) and `a8db5fa` (D-072 AP47 managed radio power & band disable)

Commits under test: **`a847524`** (D-071) and **`a8db5fa`** (D-072), observed `2026-12-07T10:57:08Z`–`11:02:15Z`. Offline Go tests PASS.

| Item | Status | Observed real-hardware / `11.1.61` result (`a847524` & `a8db5fa`) | UTC | Next action |
|---|---|---|---|---|
| **1. D-071 (`a847524`) `access -> tagged` transition on `1/1/20`** | **PASS (`100%`)** | Verbatim `lab` log + simultaneous CX REST read-backs:<br>- `vlan intent: APPLIED vlan-create vlan 3901 verified by read-back`<br>- `vlan intent: APPLIED port-access port 20 vlan 3901 verified by read-back` -> CX `1/1/20`: `vlan_mode: "access", vlan_tag: {"3901": ...}, vlan_trunks: {}`.<br>- **Direct transition to `native=Default(1), tagged=custom []` (`3901` tagged):**<br>  `vlan intent: APPLIED port-restore port 20 verified by read-back`<br>  `vlan intent: APPLIED port-trunk-add port 20 vlan 3901 verified by read-back`<br>  *(Zero spurious `ignored` lines!)* CX `1/1/20` read-back: **`{"vlan_mode": "native-untagged", "vlan_tag": null, "vlan_trunks": {"3901": ...}, "applied_vlan_tag": {"1": ...}}`** (`vlan_tag` cleanly cleared!).<br>- Delete VLAN `3901` -> `APPLIED port-restore port 20` + `APPLIED vlan-delete vlan 3901` -> `EXACT_MATCH: True, V3901: 404` (`logout 200`). | `10:57Z` | Close D-071 **PASS**. |
| **2. D-072 (`a8db5fa`) AP47 `-ap-managed -ap-managed-apply` custom power & band disable** | **PASS (`0` restore diff)** | Verbatim `lab` log + Mist `devices/{id}.radio_config` read-backs:<br>1. **5 GHz `tx_power_mode=custom, tx_power=14`:** `ap managed mode: APPLIED radio band 5 power 14 dBm (was (none), verified=true)` -> Mist `radio_config`: **`{"band_5": {"power": 14}}`**.<br>2. **5 GHz `tx_power_mode=disabled`:**<br>  `ap managed mode: left alone: band 5 power left custom: the AP keeps 14 dBm (low/medium/high/auto are not mapped to dBm)`<br>  `ap managed mode: APPLIED radio band 5 disabled=true (was (none), verified=true)`<br>  `ap managed mode: APPLIED wlan-disable ssid="hpen-test-r5" bands=[5] hide=true (was true, verified=true)`<br>  -> Mist `radio_config`: **`{"band_5": {"disabled": true, "power": 14}}`**.<br>3. **Re-enable (`tx_power_mode=custom, tx_power=14`):**<br>  `ap managed mode: APPLIED radio band 5 power 14 dBm (already set)`<br>  `ap managed mode: APPLIED radio band 5 disabled=false (was true, verified=true)`<br>  `ap managed mode: APPLIED wlan-enable ssid="hpen-test-r5" bands=[5] hide=true (was false, verified=true)`<br>  -> Mist `radio_config`: **`{"band_5": {"disabled": false, "power": 14}}`**.<br>4. **Restore with `{"radio_config": null}` & delete test WLAN:** `status: "connected", diff_keys_vs_backup: [], has_radio_config: false, site_wlans_count: 0`. *(Note: Mist `stats/devices/{id}.radio_stat` updates on the AP's ~60s cloud stats push cadence rather than synchronously within 12s.)* | `11:00Z`–`11:02Z` | Close D-072 **PASS**. |

### 2026-12-07: D-073 (`1736683`) WPA2-PSK verification + 6-item hardware/controller probe batch (`#issuecomment-7479916784`)

| Probe / Item | Status | Observed result (`11.1.61` + Mist GC3 + CX `FL.10.18.1002`) | UTC |
|---|---|---|---|
| **D-073 (`1736683`) WPA2-PSK carriage & secret redaction** | **PASS** (with `radio_caps=0` WPA3-transition note) | - Plain WPA2-PSK `hpen-test-psk` on VLAN `3901` (`5 GHz`): `ap managed mode: APPLIED wlan-create ssid="hpen-test-psk" bands=[5] hide=false (was , verified=true)` -> Mist read-back: **`{"ssid": "hpen-test-psk", "enabled": true, "vlan_enabled": true, "vlan_id": 3901, "bands": ["5"], "auth_type": "psk", "pairwise": ["wpa2-ccmp"], "psk_present": "yes", "psk_exact_match": "yes"}`**.<br>- **Secret scan:** `0` hits across audit log, state files (`ap-managed-state.json`), sidecar log, capture files, and `11.1.61` `server.log`.<br>- **`radio_caps=0` nuance found:** On stock `UAPA697` (`radio_caps: 0`), `11.1.61` omits `aaa.N.wpa3.support=enabled` on a 2.4/5 GHz WPA2/WPA3-transition WLAN (emitting `aaa.N.wpa=2` + `aaa.N.pmf.mode=1`, downgrading it to WPA2-PSK unless non-zero `radio_caps`, e.g. `50479108`, or 6 GHz `sae.psk` is present). Restored to `0` diff. | `11:16Z`–`11:18Z` |
| **Probe 1 (Mist `radio_config` leaf `null` vs `{}`)** | **OBSERVED** | Mist `PUT /sites/{site}/devices/{id}` **replaces `radio_config` wholesale (not a partial merge)**:<br>- `PUT {"band_5": {"channel": null, "power": 14}}` -> `HTTP 200`, read-back `{"band_5": {"channel": null, "power": 14}}` (`null` key kept).<br>- `PUT {"band_5": {"power": null}}` -> `HTTP 200`, read-back `{"band_5": {"power": null}}` (omitted `"channel"` dropped).<br>- `PUT {"band_5": {}}` -> `HTTP 200`, read-back `{"band_5": {}}`.<br>- `PUT {"radio_config": null}` -> `HTTP 200`, read-back `null` (`has_radio_config: false`). | `11:08Z` |
| **Probe 2 (Mist `band_5.bandwidth` & UniFi `ieee_mode` width)** | **OBSERVED** | - Mist accepts `bandwidth: 20`, `40`, `80` (`HTTP 200`, `cfg={"band_5": {"bandwidth": 20\|40\|80}}`).<br>- On `11.1.61`, `ht` changes `radio.N.ieee_mode` suffix (`11nght20` <-> `11nght40` on `ng`; `11naht20` <-> `11naht40` on `na` with `UDAPIVersion="2.0.0"` + `radio_caps`; and `has_ht160: true` in `radio_table` emits `radio.1.ieee_mode=11naht160`). | `11:08Z`–`11:21Z` |
| **Probe 3 (Mist WLAN `PUT` `auth.psk` edit)** | **PASS (requires full `auth` object!)** | - **`PUT {"auth": {"type": "psk", "psk": <new>, "pairwise": ["wpa2-ccmp"]}}`:** **`HTTP 200`**, `type="psk"`, `pairwise=["wpa2-ccmp"]`, `psk_matches_new=true`.<br>- **WARNING — partial `PUT {"auth": {"psk": <new>}}`:** returns `HTTP 200` **but wipes `auth.type: null` and `auth.pairwise: null`** (Mist replaces `auth` wholesale!). Always send full `auth` object. | `11:09Z` |
| **Probe 4 (`E7` `low`/`medium`/`high` `tx_power` in `stat/device`)** | **OBSERVED** | Across all 3 modes (`low`, `medium`, `high`), `11.1.61` stores `tx_power: null` (device firmware computes dBm locally from `txpower_mode=low\|medium\|high`); static bounds on `UAPA697` are `ng`: `min_txpower=5, max_txpower=22, antenna_gain=4`; `na` & `6e`: `min_txpower=5, max_txpower=29, antenna_gain=6`. | `11:17Z` |
| **Probe 5 (CX `1/1/20` speed/duplex/autoneg `PATCH` & restore)** | **PASS (`0` diff restored)** | - Top-level `autonegotiation`, `duplex`, `speed_downshift` are read-only (`HTTP 400 Non-configurable column`).<br>- **`user_config` accepts (`HTTP 204`):** `{"user_config": {"autoneg": "off"\|"on"\|"default", "speeds": "1000"\|"100,1000", "duplex": "full"\|"half", "speed_override": true}}` (`autoneg: "off"` immediately flips top-level `autonegotiation` to `"off"`). Note: OVSDB `user_config` is an untyped string/scalar map (does not 400 on unknown strings), so sidecar must enum-check.<br>- **Clean clear/restore proven:** `PATCH {"user_config": null}` (`HTTP 204`) resets `user_config` to switch hardware defaults (dropping `autoneg`, `duplex`, `speeds`), and `PATCH {"user_config": {"admin": "down"}}` restored `1/1/20` to `100%` exact match with untouched `1/1/21` (`logout 200`). | `11:08Z`–`11:12Z` |
| **Probe 6 (`forward="disabled"` on Port 5 with `feature_caps=1073741823` + VLAN 3901, no port-security)** | **OBSERVED** | Emitted **`0` `system_cfg` changes** (`noop`); on `11.1.61`, `switch.port.5.status=disabled` is emitted by `port_security_enabled=true, port_security_mac_address=[]` (not `forward="disabled"` alone). | `11:17Z` |

### 2026-12-07: consolidated end-to-end verification of `d165383` / `9ab582a` (D-075: `run -cx-managed[-apply]`, persisted VLAN state across service restart, `run -ap-managed[-apply]` WLAN edits, `auto` radio clear, secret scan, and `0`-diff restore)

Commit under test: **`d165383`** (`9ab582a`, D-075), observed `2026-12-07T11:34:47Z`–`11:46:30Z`. Offline Go suite on lab VM (`go1.27.4`): `gofmt` PASS, `go vet ./...` PASS, `go test ./... -count=1` **PASS across all 24 packages**.

| Leg | Status | Verbatim log lines & real-hardware read-backs (`11.1.61` + CX `FL.10.18.1002` + Mist AP47) |
|---|---|---|
| **A. Service mode, switch (`run -cx-managed` dry-run -> `run -cx-managed -cx-managed-apply` + mid-run restart)** | **PASS (`100%`)** | - **Dry run (`run -cx-managed`):**<br>  `vlan intent: DRY RUN vlan-create vlan 3901; run with -cx-writes-apply to write`<br>  `intent: DRY RUN 1/1/20 description="hpen-dry-20" (currently ""); run with -cx-writes-apply to write`<br>  `intent: DRY RUN 1/1/20 poe="off" (currently "off"); run with -cx-writes-apply to write`<br>  CX read-back: `A1_CX_UNCHANGED: True, V3901: 404`.<br>- **Live apply (`run -cx-managed -cx-managed-apply`):**<br>  - **Port rename & reset (`1/1/20`):** `intent: APPLIED 1/1/20 description="hpen-svc-p20" verified by read-back (was "")` -> CX `description: "hpen-svc-p20"`; reset `"Port 20"` -> `intent: APPLIED 1/1/20 description="" verified by read-back (was "hpen-svc-p20")` -> CX `description: ""`.<br>  - **PoE off/on (`1/1/20`):** `intent: APPLIED 1/1/20 poe="on" verified by read-back (was "off")` -> CX `poe_admin_disable: False`; then `intent: APPLIED 1/1/20 poe="off" verified by read-back (was "on")` -> CX `poe_admin_disable: True`.<br>  - **VLAN 3901 + access + tagged + MID-RUN SERVICE RESTART:**<br>    Before restart:<br>    `vlan intent: APPLIED vlan-create vlan 3901 verified by read-back`<br>    `vlan intent: APPLIED port-access port 20 vlan 3901 verified by read-back`<br>    `vlan intent: APPLIED port-restore port 20 verified by read-back`<br>    `vlan intent: APPLIED port-trunk-add port 20 vlan 3901 verified by read-back`<br>    Stopped `run` (`svc-state/adoption/vlan-managed-state.json` persisted), restarted `run -cx-managed -cx-managed-apply`, then removed override & deleted VLAN `3901`:<br>    `restored adoption from the state store`<br>    `vlan intent: APPLIED port-restore port 20 verified by read-back`<br>    `vlan intent: APPLIED vlan-delete vlan 3901 verified by read-back`<br>    CX read-back (`logout 200`): **`EXACT_MATCH_INITIAL: True, V3901: 404`**. |
| **B. Service mode, AP47 (`run -ap-managed -ap-managed-apply`: create, VLAN edit, band edit, PSK rotate, hide/unhide, WPA2->open refusal, disable)** | **PASS for `psk2` & all 6 edit types**; **`UAPA697` `RadioCaps=0` blocks `11.1.61` from emitting WPA3 on `psk23`/`psk3`** | - **Creates:**<br>  - `hpen-test-psk2` (WPA2, `5 GHz`, VLAN `3901`): `ap managed mode: APPLIED wlan-create ssid="hpen-test-psk2" bands=[5] hide=false (was , verified=true)` -> Mist: **`auth.type="psk", auth.pairwise=["wpa2-ccmp"], bands=["5"], vlan_id=3901, psk_present=yes (exact match)`**.<br>  - `hpen-test-psk23` (`2g+5g+6g` transition, VLAN `3901`): `APPLIED wlan-create ssid="hpen-test-psk23" bands=[24 5 6] hide=false` -> Mist: `auth.type="psk", auth.pairwise=["wpa2-ccmp"], bands=["24","5","6"], vlan_id=3901, psk_present=yes`.<br>  - **`UAPA697` `RadioCaps=0` finding on `psk23` & `psk3`:** Because `internal/emu/personas.go` leaves `UAPA697` `RadioCaps: 0`, `11.1.61` thinks the AP lacks WPA3 capability: it **omits `aaa.N.wpa3.support=enabled`** on `psk23` (downgrading it to `wpa2-ccmp`) and **provisions 0 `wireless.N.*` VAPs** for pure-WPA3 `hpen-test-psk3`! Verified directly against Mist GC3 that D-074's `pairwise` shapes **both succeed (`HTTP 200`)**: `["wpa2-ccmp", "wpa3"]` on `["24","5","6"]` and `["wpa3"]` on `["5","6"]` — setting `RadioCaps: 50479108` (`radio_caps2: 65`) on `UAPA697` (proven in `d424a95` step `3.5`) will make `11.1.61` emit `aaa.N.wpa3.support=enabled` for both!<br>- **Edits on existing WLANs (`100% PASS`):**<br>  - **VLAN (`3901 -> 3902`), bands (`[5] -> [24,5]` & `[24,5,6] -> [5,6]`), PSK rotation, hide (`false -> true`):**<br>    `ap managed mode: APPLIED wlan-hide ssid="hpen-test-psk2" bands=[24 5] hide=true (was false, verified=true)`<br>    `ap managed mode: APPLIED wlan-vlan ssid="hpen-test-psk2" bands=[24 5] hide=true (was 3901, verified=true)`<br>    `ap managed mode: APPLIED wlan-auth ssid="hpen-test-psk2" bands=[24 5] hide=true (was (auth redacted), verified=true)`<br>    `ap managed mode: APPLIED wlan-bands ssid="hpen-test-psk2" bands=[24 5] hide=true (was ["5"], verified=true)`<br>    (Same 4 `APPLIED` lines for `hpen-test-psk23`!) Mist read-back: `vlan_id: 3902`, `bands: ["24","5"]` / `["5","6"]`, `hide_ssid: true`, `auth.type: "psk"`, `auth.pairwise: ["wpa2-ccmp"]` preserved, **`psk_matches_expected: "yes"` (rotated PSK verified!)**.<br>  - **Unhide (`true -> false`):** `APPLIED wlan-hide ... hide=false (was true, verified=true)` -> Mist `hide_ssid: false`.<br>  - **WPA2 -> open refusal (`PASS`):** `ap managed mode: left alone: WLAN "hpen-test-psk2": security changed to "none", which is not carried to Mist (a secured WLAN is never turned open)` -> Mist `auth.type` remained `"psk"`.<br>  - **Disable:** `APPLIED wlan-disable` on both -> Mist `enabled: false`. |
| **C. Radio (`custom` power, band off/on, channel `44` -> `auto`)** | **PASS (`100%`)** | Verbatim log & Mist read-backs:<br>1. **Channel `44` + custom power `14`:**<br>  `ap managed mode: APPLIED radio band 5 channel 44 (was (none), verified=true)`<br>  `ap managed mode: APPLIED radio band 5 power 14 dBm (was (none), verified=true)`<br>  -> Mist `radio_config`: **`{"band_5": {"channel": 44, "power": 14}}`**, live `radio_stat.band_5`: **`{"channel": 44, "bandwidth": 40, "power": 14, "disabled": null}`**!<br>2. **Band off (`tx_power_mode=disabled`):**<br>  `ap managed mode: APPLIED radio band 5 power auto (was 14, verified=true)`<br>  `ap managed mode: APPLIED radio band 5 disabled=true (was (none), verified=true)`<br>  -> Mist `radio_config`: **`{"band_5": {"channel": 44, "disabled": true, "power": null}}`** (`power: null` accepted & stored!).<br>3. **Band on + channel `auto` + power `auto`:**<br>  `ap managed mode: APPLIED radio band 5 channel auto (was 44, verified=true)`<br>  `ap managed mode: APPLIED radio band 5 disabled=false (was true, verified=true)`<br>  -> Mist `radio_config`: **`{"band_5": {"channel": null, "disabled": false, "power": null}}`** (`null` leaves stay in `band_5`, accepted `HTTP 200`!). |
| **D. Secret scan across all 19 state, audit, backup & log files** | **PASS (`0` hits)** | Grepped all 6 test passphrases across `run-full.log`, `ap-managed-state.json`, `vlan-managed-state.json`, `ap-managed-audit.jsonl`, `cx-managed-audit.jsonl`, `intent-journal.json`, and all `ap-device-backup-*.json` files: **`D_SECRET_HITS_COUNT: 0`**. |
| **E. Full restore & backup diff** | **PASS (`0` diff)** | CX `1/1/20`: `EXACT_MATCH_INITIAL: True, V3901: 404` (`logout 200`). Mist AP47: deleted test WLANs and cleared `radio_config: null` -> **`{"status": "connected", "diff_keys_vs_backup": [], "has_radio_config": false, "site_wlans_count": 0}`**. |
### 2026-12-07: work-lab controller guest on Network `11.1.61` (second guest, for the lab-owned spare CX and Mist AP)

Base commit: **`6b3ae4e`** (`claude/brave-ride-5fiokl`). Observed `09:31Z`–`10:12Z` on a new disposable Ubuntu 24.04 guest (`6.8.0-151-generic x86_64`, 2 vCPU, 8 GiB) in the work lab. Nothing informed to this controller and no device was written to. Recipe: the one the test agent verified on the first lab guest, reproduced here step for step.

| Item | Status | Observed | Next action |
|---|---|---|---|
| **1. Where `11.1.61` is published** | **OBSERVED** | `fw-update.ubnt.com`: `unifi` **`11.1.61-38169-1`** exists only for platform `uos-deb13-amd64` (sha256 `3f83b641128fac9f8ef7516ad2d42cb7d329a5b88ce7cba7689bb0fd733ba1c2`, 158918840 bytes). `dl.ui.com/unifi/11.1.61/` returns `404` for both standalone package names. Newest public UniFi OS Server for `linux-x64` is `5.1.42`. | None. |
| **2. `11.1.61` application files without UniFi OS** | **FAIL** | The package's `/usr/lib/unifi` on the linuxserver runtime (Java `25.0.5.1`, external MongoDB 8.0, default Spring profile): `Environment: UniFi-OS[false], UniFi-Cloud[false], UniFi-MongoService[false]`, then `APPLICATION FAILED TO START ... required a bean named 'mongoDbRunning' that could not be found` on every start. Cause (test agent): that bean is registered only under `-Dspring.profiles.active=unifi-os`, which also needs `unifi-core` and PostgreSQL. | Do not retry; use item 3. |
| **3. `11.1.61` inside UniFi OS Server `5.1.42`** | **PASS** | Installer sha256 `f6111e9396a42c74016f5dde9b01fbef486a6fe69efe137935e6e38b7c22f94d` (`--non-interactive -f`, exit 0). Before: `unifi 10.5.67-35187-1`, `unifi-core 5.1.132-uosserver.1`, `postgresql-14 14.24`, `mongodb-server 3.6.23`. Then `temurin-25-jre 25.0.5.1.0+2-0` (sha256 `6b49259e57f124c13913db2aa0a79cdc9a2079d3fa8c9f14f4db9b5067f143fc`), PostgreSQL cluster `14/apps` on port 5434, `dpkg -i --force-depends` of the `11.1.61` package, `mongod` on 27117 for the first-boot migration. After: `GET :8081/status` in the container returns `server_version: "11.1.61", server_running: true, db_running: true, db_connected: true, ucore_installation: true`; `stat/sysinfo` reads `build: atag_11.1.61_38169, previous_version: 10.5.67`; `unifi`, `unifi-core` and `postgresql@14-apps` are `active`. | Adopt the personas here and compare with the `10.6.109` results. |
| **4. Isolation of this guest** | **PASS** | `nftables` table `sidecar_isolation` (the test agent's rule set) loaded before the install and present after a reboot. Inform answers on the guest's loopback (`HTTP 400` to a bare `GET`); the same port from the operator workstation gets no connection. `stat/device` is `[]`. | Re-check before the first real-device run. |

Not observed on this guest: any adoption, any `setparam`, the UniFi OS web UI (no owner account was created), anything from the lab-owned CX or AP.

### 2026-12-07: personas adopted on Network `11.1.61`, and the lab-owned pair located (work-lab guest)

Commit under test: **`6b3ae4e`** (`claude/brave-ride-5fiokl`), built with `go1.24.11` on the work-lab guest. Fixtures only for the controller legs; `-exp-switch-feature-caps 536870912 -exp-udapi-version 2.0.0`.

| Item | Status | Observed | UTC | Next action |
|---|---|---|---|---|
| **1. Adopt both personas on `11.1.61`** | **PASS** | `lab ... -with-ap` with the synthetic CX, client and Mist fixtures. Both appeared pending (`state: 2`, `adopted: false`); `POST cmd/devmgr {"cmd":"adopt"}` for each returned `rc: ok`; log: `authkey adopted from mgmt_cfg, now ADOPTING` then `adoption handshake complete -> CONNECTED` for both, 52 s after start. `stat/device`: `USWF001` `adopted: true, state: 1`, 29 `port_table` rows; `UAPA697` `adopted: true, state: 1`, 3 `radio_table` rows. `use_aes_gcm=true` in `mgmt_cfg`. | `10:28Z`–`10:30Z` | None. |
| **2. 45-minute hold on `11.1.61`** | **PASS** | `report.json`: both devices `CONNECTED` continuously for **2648 s** of a 2700 s run (the rest is pending and adopting), one transition each into `CONNECTED`, replies `noop` 222 / 219 and `setparam` 2 each; `0` `UNREACHABLE` and `0` `HTTP 400` lines in the log. Shorter than the 60-minute M0 gate by design: it was run to compare with `10.6.109`, not to re-prove M0. | `10:28Z`–`11:13Z` | A 60-minute run if M0 is to be claimed on `11.1.61`. |
| **3. Capture of that run** | **LOCAL ONLY** | Taken with `-capture-full-replies`; `capture-check` reports it is not safe to share (full controller replies). Kept on the guest, not committed. | `11:13Z` | Review by hand before any use. |
| **4. Lab-owned AP located and read** | **PASS** (read-only) | The spare AP is an **AP45** (Wi-Fi 6E, so the E7 persona overstates its generation). Claimed into a site of its own; Mist reports it connected, powered by LLDP from the spare switch's port `1/1/1` at 5 Gb/s full duplex, three radios with no WLAN (all disabled). `probe-mist` from the guest: `1 APs at the site; configured AP found`, `connected: true`, three radio rows, 0 clients. The sidecar's token is limited to that one site. | `10:43Z`–`11:58Z` | `lab -with-ap -live-mist` into the `11.1.61` controller. |
| **5. Lab-owned switch located** | **OBSERVED** | The spare switch is a **CX 6300M 24SR5** (JL660A: 24 multigig ports to 5 Gb/s, 4 SFP56), not a 24SR10; AOS-CX `FL.10.17.1030` (boot menu), REST versions offered up to `v10.17`. Factory reset by the lab tester on the maintainer's instruction. REST root and SSH banner answer from the guest. **No authenticated read yet.** | `11:58Z` | Authenticated `probe-aoscx` and `acceptance` once the administrator login is set; check the 24SR10 mapping against the 24SR5's interface list rather than assuming it fits. |

### 2026-12-07: `V6` / `A4` / `A5` 62-minute continuous live soak (`d165383`), `V13` on `11.1.61`, and consolidated `673ab50` (`D-076`..`D-079`) live verification (home 24SR10 + AP47)

Commits under test: **`d165383`** (`V13` + 62-minute live soak `12:04Z`–`13:08Z`) and **`673ab50`** (`D-076`..`D-079` offline suite `25/25` packages PASS + live hardware/controller pass `13:11Z`–`13:22Z`).

| Item | Status | Observed real-hardware & `11.1.61` result | UTC | Next action |
|---|---|---|---|---|
| **1. `V13` / `S10` (`setdefault` forget & re-adopt on `11.1.61`)** | **PASS (`100%`)** | Deleting adopted `USWF001` via `cmd/sitemgr delete-device` emitted top-level `setdefault`: `setdefault received, factory reset, back to PENDING`, **`0` `HTTP 400`** responses; re-adopting immediately completed `ADOPTING -> CONNECTED` and persisted the new key to `-state-dir`. | `12:05Z`–`12:06Z` | Close `V13` on `11.1.61`. |
| **2. `V6` / `A4` / `A5` 62-minute continuous live soak (`lab -live-aoscx -with-ap -live-mist -state-dir ... -duration 62m`)** | **PASS (`>= 1h0m0s continuously CONNECTED: YES` for both)**; **`capture-check` IPv6 bug found** | - **Restart survival (`A5`) & 60m gate (`A4`):** Both `switch (USWF001)` and `ap (UAPA697)` restored adoption into `CONNECTED` at `t=1.00s` (`transitions: 2`) and held **`longest_connected_sec: 3719.00s` (`61m59s >= 1h0m0s`: `YES` for both)**; `controller_replies`: `{"noop": 308}` (switch) and `{"noop": 303}` (AP), **`0` non-routine commands**.<br>- **15-minute health & client insight (`V6`) samples (`+1m, +15m, +30m, +45m, +60m`):** `/healthz: 200` (`device_ap`, `device_switch`, `source_aoscx`, `source_mist` all `true` at every sample); `12` live wired clients attributed across access ports (`{"1": 6, "5": 1, "6": 1, "7": 1, "8": 1, "9": 1, "24": 1}`); `port_idx: 25` `sfp_found: true`, `sfp_temperature: 37.59..37.82 °C`, live `rx_bytes-r`/`tx_bytes-r`; RSS flat (`25,536 -> 24,256 -> 23,968 -> 23,536 -> 24,848 kB`).<br>- **`capture-check` finding with `client_insights: true`:** `capture-check` exited `rc=1` (`an IPv6 address outside the pseudonym range`, 140 lines) because real CX `lldp_neighbors` `mgmt_ip_list` / client IPv6 addresses are not yet pseudonymized into `2001:db8::/32` by `capture.Sanitizer` (with `-no-cx-clients`, `capture-check -reviewed-full` exits `rc=0`). | `12:06Z`–`13:08Z` | Close `V6` / `A4` / `A5` **PASS**; pseudonymize IPv6 strings in `capture.Sanitizer`. |
| **3. `D-079` (`673ab50` catalog-matching persona versions)** | **PASS (`100%`)** | In `11.1.61` `stat/device`:<br>- `USWF001`: `version: "7.6.11.17272", displayable_version: "7.6.11", upgradable: false, upgrade_to_firmware: null, unsupported: false`.<br>- `UAPA697`: `version: "8.8.14.20179", displayable_version: "8.8.14", upgradable: false, upgrade_to_firmware: null, unsupported: false`, `radio_caps_table: [["ng", 50479108, 65], ["na", 50479108, 65], ["6e", 50479108, 65]]`.<br>"Update available" badge is gone on both personas. | `13:11Z` | Close `D-079` **PASS**. |
| **4. `D-078` (`673ab50` forced speed/duplex on CX `1/1/20`)** | **PASS (`100%`)** | - **Dry run (`run -cx-managed`):** `link intent: DRY RUN link-force port 20 100/full; run with -cx-writes-apply to write` -> CX `1/1/20` unchanged (`autoneg: "on"`).<br>- **Step 1 (`100/full`):** `link intent: APPLIED link-force port 20 100/full verified by read-back` -> CX `1/1/20`: `user_config: {"admin": "down", "autoneg": "off", "duplex": "full", "speeds": "100", ...}` (all 12 sibling keys preserved), `autonegotiation: "off"`, `link_state: "down"`.<br>- **Step 2 (`1000/full`):** `link intent: APPLIED link-force port 20 1000/full verified by read-back` -> CX `1/1/20`: `user_config: {"admin": "down", "autoneg": "off", "duplex": "full", "speeds": "1000", ...}`, `autonegotiation: "off"`, `link_state: "down"`.<br>- **Step 3 (`back to auto`):** `link intent: APPLIED link-restore port 20 verified by read-back` -> CX `1/1/20`: `autonegotiation: "on"`, `link_state: "down"`, **`exact_match_initial: true`** (`autoneg`, `speeds`, `duplex` removed; all 13 original keys including `"admin": "down"` preserved, matching untouched `1/1/21`). | `13:11Z`–`13:18Z` | Close `D-078` **PASS**. |
| **5. `D-076` (`673ab50` WPA2/WPA3 transition & pure WPA3-SAE + width + `low/medium/high` dBm)** | **WPA3/transition & power PASS (`100%`)**; **2 minor edge cases (`ht=80` & combined re-enable+unhide)** | - **WPA2/WPA3 transition & pure WPA3-SAE (`PASS`):** With `radio_caps=50479108, radio_caps2=65`, `11.1.61` emitted both WLANs on VLAN `3901`:<br>  - `APPLIED wlan-create ssid="hpen-test-psk23" bands=[24 5 6] hide=true` -> Mist: **`{"ssid": "hpen-test-psk23", "vlan_id": 3901, "bands": ["24","5","6"], "auth_type": "psk", "pairwise": ["wpa2-ccmp","wpa3"], "psk_matches": "yes"}`**.<br>  - `APPLIED wlan-create ssid="hpen-test-psk3" bands=[5 6] hide=true` -> Mist: **`{"ssid": "hpen-test-psk3", "vlan_id": 3901, "bands": ["5","6"], "auth_type": "psk", "pairwise": ["wpa3"], "psk_matches": "yes"}`**.<br>  - **Secret scan:** **`0` hits** across all state, audit, backup, and log files.<br>- **Power presets (`PASS`):** `low` -> `APPLIED radio band 5 power 8 dBm` (`{"power": 8}`); `medium` -> `APPLIED radio band 5 power 12 dBm (was 8)` (`{"power": 12}`); `high` -> `APPLIED radio band 5 power 17 dBm (was 12)` (`{"power": 17}`); `auto` -> `APPLIED radio band 5 power auto (was 17)` (`{"power": null}`).<br>- **Edge case 5a (`ht=80` on `5 GHz`):** `ht=20` (`APPLIED radio band 5 width 20 MHz` -> `{"bandwidth": 20}`) and `ht=40` (`APPLIED radio band 5 width 40 MHz` -> `{"bandwidth": 40}`) work, but `ht=80` still emits `11naht40` on `11.1.61` because `UAPA697` `radio_table` (`internal/inform/tables.go`) omits `is_11ac`/`is_11ax` capability flags on `"radio": "na"`.<br>- **Edge case 5b (combined re-enable + unhide):** Saving `enabled: true, hide_ssid: false` on a previously disabled+hidden WLAN in one step logged `APPLIED wlan-create ssid="hpen-test-psk23" ... hide=false (was false, verified=true)` while Mist retained `hide_ssid: true` (the existing-SSID re-enable path in `mist/wlan.go` updates `enabled` without updating `hide_ssid`). | `13:18Z`–`13:20Z` | Optional polish: add `is_11ac`/`is_11ax` for `ht80` and include `hide_ssid` when re-enabling an existing Mist WLAN. |
| **6. `D-077` (`673ab50` live `upgrade` capture & real-gear safety)** | **Real gear untouched (`PASS`)**; **`11.1.61` `"version": "unknown"` wire quirk found** | - **Real hardware untouched (`PASS`):** CX `boot_time` identical (`cx_boot_same: true`); Mist AP47 `uptime` advanced monotonically (`8788s -> 9088s`, `+300s`).<br>- **Exact sanitized `11.1.61` `upgrade-external` reply (`capture-check -reviewed-full` `rc=0`):**<br>  `{"_type": "upgrade", "server_time_in_utc": "...", "url": "http://fw-local.invalid/dl/firmware/USWF001/7.6.10.17000/fw.bin", "version": "unknown"}`<br>  Because `11.1.61` sends literal **`"version": "unknown"`** (not `""`), `emulateUpgrade` (`if version == "" && r.URL != ""`) kept `"unknown"` (`upgrade to unknown applied`) instead of parsing `"7.6.10.17000"` from `r.URL`. Fix: treat `version == "" \|\| version == "unknown"` as unset, and match `versionInURL` against `url.Parse(r.URL).Path` (so an IPv4 literal host in `r.URL` cannot match `\d+\.\d+\.\d+\.\d+` first). | `13:20Z`–`13:21Z` | Treat `r.Version == "unknown"` as empty and parse `u.Path` in `emulateUpgrade`. |
| **7. Full restore & cleanup verification** | **PASS (`0` diff across all 3)** | - **`11.1.61`:** `devices: 0, sta: 0, extra_wlans: 0, extra_nets: 0`.<br>- **CX `1/1/20`:** `exact_match_initial: true, matches_p21: true, v3901_http: 404` (`logout: 200`).<br>- **Mist AP47:** `status: "connected", diff_keys_vs_backup: [], has_radio_config: false, site_wlans_count: 0`. | `13:21Z`–`13:23Z` | Ready for next iteration. |
| **8. `D-080` (`4f74e5f` hardware-derived `unifi_model: "auto"` with no manifest)** | **PASS (`100%`)** | Offline Go suite `26/26` packages PASS (`preflight` `rc=0`). Ran `run` with `personas.switch.unifi_model: "auto"`, `personas.ap.unifi_model: "auto"`, and **no `-mapping-dir`** against live CX 24SR10 (`FL.10.18.1002`, including empty SFP28 cage `1/1/26`) + live Mist AP47 + `11.1.61`:<br>- `persona chosen from the hardware: EAV-XG-24-PoE (24 access + 4 high-speed ports mapped onto EAV-XG-24-PoE)`<br>- `AP persona chosen from the hardware: E7`<br>- Both adopted and entered `CONNECTED` (`state: 1`), `USWF001` reporting `29` ports (`p25_media: "SFP28", p26_media: "SFP28"`), `UAPA697` reporting `3` radios; cleaned `11.1.61` back to `devices: 0`. | `13:29Z`–`13:30Z` | Close `D-080` **PASS** on 24SR10 + AP47. |

### 2026-12-07: verification of `98de514` (`D-081` & `D-082`: `5b` re-enable+unhide, `5a` `80 MHz` width with `is_11ac`, `6` `upgrade` URL version extraction, and `capture-check` IPv6 key paths)

Commit under test: **`98de514b2ddc981ab4002ce8a2496ccc80744a25`** (`claude/brave-ride-5fiokl`), observed `2026-12-07T14:34Z`–`14:43Z`. Offline Go suite (`26/26` packages), `gofmt`, `go vet`, `scan-identifiers` (`250` files), and `inbox -check` all **PASS**.

| Item | Status | Observed real-hardware & `11.1.61` result (`98de514`) | UTC | Next action |
|---|---|---|---|---|
| **1. `5b` (`D-081` `16e1d14`: re-enable + unhide + band edit in one step, and no startup width write)** | **PASS (`100%`)** | - **Startup width check:** Mist `radio_config` stayed `null` after `run -ap-managed -ap-managed-apply` baseline (zero spurious startup width writes).<br>- **Re-enable + unhide + band change in one step:** Created `hpen-test-5b` (`enabled=true, hide_ssid=true, bands=["24","5","6"]`) -> disabled (`enabled=false, hide_ssid=true`) -> edited in one `PUT` to `enabled=true, hide_ssid=false, wlan_bands=["5g","6g"]`:<br>  `ap managed mode: APPLIED wlan-create ssid="hpen-test-5b" bands=[5 6] hide=false (was false, verified=true; was true, verified=true; was false, verified=true; was ["24","5","6"], verified=true; was (auth redacted), verified=true)`<br>  Mist read-back: **`enabled: true, hide_ssid: false, bands: ["5", "6"], psk_matches: true`**. | `14:35Z`–`14:36Z` | Close `5b` / `D-081` **PASS**. |
| **2. `5a` (`D-082` `98de514`: `is_11ac: true` -> `ht=80` on 5 GHz)** | **PASS (`100%`)** | Setting `channel: 44, ht: 80` on `UAPA697` `"radio": "na"` caused `11.1.61` to emit **`radio.2.channel=44`** and **`radio.2.ieee_mode=11naht80`** in `system_cfg`! Sidecar logged:<br>`ap managed mode: APPLIED radio band 5 channel 44 (was (none), verified=true)`<br>`ap managed mode: APPLIED radio band 5 width 80 MHz (was (none), verified=true)`<br>Mist read-back: **`{"band_5": {"bandwidth": 80, "channel": 44}}`**. | `14:36Z`–`14:42Z` | Close `5a` / `D-082` **PASS**. |
| **3. `6` (`D-082` `98de514`: `upgrade` `"version": "unknown"` URL path extraction + catalog `upgrade`)** | **PASS (`100%`)** | - **`upgrade-external` with IPv4 host in URL (`http://10.1.2.3/dl/firmware/USWF001/7.6.10.17000/fw.bin` & `.../UAPA697/8.8.10.20000/fw.bin`):**<br>  `upgrade to 7.6.10.17000 applied (emulated reboot)` / `upgrade to 8.8.10.20000 applied (emulated reboot)` -> `11.1.61` `stat/device` immediately reflected **`version: "7.6.10.17000", state: 1 (CONNECTED), upgradable: true, upgrade_to_firmware: "7.6.11.17272"`** (ignoring `10.1.2.3` in the host!).<br>- **Live catalog `upgrade` note (`UAPA697`):** Once `11.1.61` refreshed Ubiquiti's online firmware feed, `UAPA697` `upgrade_to_firmware` updated from `8.8.14.20179` to **`8.8.16.20189`**; triggering `{"cmd": "upgrade"}` sent `{"_type": "upgrade", "md5sum": "...", "url": "https://.../9868-UAPA697-8.8.16-....bin", "version": "8.8.16.20189"}` -> **`upgrade to 8.8.16.20189 applied (emulated reboot)`** (`CONNECTED`). | `14:41Z`–`14:42Z` | Close `6` / `D-082` **PASS** (optional: bump `UAPA697` default version to `8.8.16.20189` so online controllers show no badge either). |
| **4. `capture-check` IPv6 JSON key paths & exact root causes** | **PINPOINTED** | Only 2 JSON key paths in `dir=device->controller` (`dev=switch`) triggered `an IPv6 address outside the pseudonym range`:<br>1. **`body.lldp_table[].management_addresses[]`** (shape: `link-local-v6`, `fe80:...`): `walkPayload` (`internal/capture/capture.go:171`) calls `s.freeText(t)` (MAC + IPv4 only, no `ipv6RE`), whereas `CheckWith` (`check.go:88`) scans every JSON string token with `ipv6RE`.<br>2. **`body.lldp_table[].port_id`** (shape: 6-octet MAC followed by a trailing `:`, `parts=7, lens=[2,2,2,2,2,2,0]`): `s.freeText(t)` rewrites the 6-octet MAC to `02:xx:xx:xx:xx:xx`, leaving `02:xx:xx:xx:xx:xx:` (with the trailing colon), which then matches `ipv6RE`'s `(?:[0-9a-f]{1,4}:){1,7}:...` alternation in `check.go:88`! | `14:38Z` | Rewrite `ipv6RE` in `freeText` (or `walkPayload`), and require `net.ParseIP(m) != nil` on `ipv6RE` matches so `02:xx:xx:xx:xx:xx:` is not treated as an IPv6 address. |
| **5. Full restore & cleanup verification** | **PASS (`0` diff)** | `11.1.61`: `devices: 0, sta: 0`; Mist AP47: `diff_keys_vs_backup: [], has_radio_config: false, site_wlans_count: 0`. | `14:38Z`–`14:43Z` | Ready for next iteration. |

### 2026-12-07: verification of `06603bd` (`D-083`: `setup` wizard, `doctor`, embedded mapping, systemd install, `dist` release builds, TLS pin fetch) and `25bca24` (`D-084`: `FetchSerial` & `cx_serial` / `uplink_ports` scope guards)

Commits under test: **`06603bd`** (`D-083`) and **`25bca24`** (`D-084`), observed `2026-12-07T14:54Z`–`15:02Z`. Offline Go suite (`28/28` packages), `gofmt`, `go vet`, `scan-identifiers` (`259` files), `inbox -check`, and `dist` static cross-builds (`linux-amd64` + `linux-arm64` + `sha256sum -c SHA256SUMS --ignore-missing` **OK**, `controller-sidecar 0.1.0-test`) all **PASS**.

| Item | Status | Observed real-hardware & Linux guest result (`06603bd` / `25bca24`) | UTC | Next action |
|---|---|---|---|---|
| **1. `D-083` (`06603bd`) verbatim `docs/18` Linux install (`sudo ./controller-sidecar-linux-amd64 setup`)** | **PASS (`100%`)** (with 3 polish notes) | Ran `sudo ./controller-sidecar-linux-amd64 setup` verbatim on the Ubuntu Linux guest against real CX 24SR10 (`FL.10.18.1002`), real Mist GC3 (`api.gc3.mist.com`), and isolated `11.1.61`:<br>- **Live TLS fingerprint fetch (`aoscx.FetchLeafFingerprint`):** Presented `CN=switch\,SN=<redacted>,OU=HPE ANW,...` + 64-hex SHA-256 fingerprint before sending any credentials; after `y`, logged in and reported: `Logged in. It has 28 ports; it will appear in UniFi as a EAV-XG-24-PoE.`<br>- **Live Mist GC3 discovery (`mist.Discoverer`):** `/api/v1/self` listed the site & org (`AP Lab`), `/stats/devices?type=ap` listed `AP47` (`usable: 1`).<br>- **Files & systemd service:** Wrote `/etc/controller-sidecar/{config.yaml,aoscx-password,mist-token}` (`0600`, `controller-sidecar:controller-sidecar`), installed `/usr/local/bin/controller-sidecar` and `/etc/systemd/system/controller-sidecar.service` (`ExecStart=/usr/local/bin/controller-sidecar run -config /etc/controller-sidecar/config.yaml`, `StateDirectory=controller-sidecar`), started `active`, extracted embedded mappings to `/var/lib/controller-sidecar/mapping/`, and adopted both `USWF001` & `UAPA697` to **`CONNECTED` (`state: 1`)**.<br>- **3 polish items spotted in `setup`:**<br>  1. `CXPortsViaREST` (`internal/setup/setup.go:519`) omits `defer s.Close(ctx)` (`POST /logout`), leaving one AOS-CX REST session open until idle timeout.<br>  2. `setup` (`internal/setup/setup.go:436-440`) omits `personas.switch.uplink_ports` from `cfgTmpl` — asking which switch port faces the router/gateway (e.g. `1/1/25` or `1/1/24`) ensures copper uplinks (`1/1/1..24`) are refused by `HomeScopeWith(uplinks)` in Managed Live mode and sets `is_uplink: true` in UniFi.<br>  3. `cmd/controller-sidecar/setup.go:100` prints `Next: 1) run controller-sidecar doctor -config /etc/controller-sidecar/config.yaml` without `sudo` (after chowning `/etc/controller-sidecar/*` `0600` to `controller-sidecar`). | `14:54Z`–`14:58Z` | Close `D-083` **PASS**; optional 3-item `setup` polish. |
| **2. `D-083` (`06603bd`) `controller-sidecar doctor`** | **PASS (`8/8 OK`, `rc=0`)** | Both `sudo /usr/local/bin/controller-sidecar doctor` and `sudo -u controller-sidecar /usr/local/bin/controller-sidecar doctor` exited **`rc=0`** (`Everything checked is fine.`): `OK config is valid`, `OK the test controller answers on 127.0.0.1:8080`, `OK switch password file is present and private`, `OK Mist token file is present and private`, `OK switch login works; 28 ports; it shows in UniFi as EAV-XG-24-PoE`, `OK Mist token works; the access point (AP47) is found and supported`, `OK the service is running`, `OK the service reports healthy: devices connected, sources fresh`. | `14:58Z` | Close `doctor` **PASS**. |
| **3. `D-084` (`25bca24`) real-firmware `FetchSerial` (`system/subsystems/chassis,1`) & fail-closed `cx_serial` / `uplink_ports` refusals** | **PASS (`100%`)** | - **Confirmed real AOS-CX `FL.10.18.1002` path (`unverified` in `docs/10` -> verified!):** `GET /rest/v10.18/system/subsystems/chassis,1?attributes=product_info` returns **`HTTP 200`** with `product_info` keys `["base_mac_address", "base_part_number", "device_version", "instance", "number_of_macs", "part_number", "product_description", "product_name", "serial_number", "vendor"]` (`serial_nonempty: true, serial_len: 10, logout: 200`).<br>- **Mismatched `lab_owned.cx_serial` against production 24SR10 (`rc=1`, refused before any inform/write):** `error: this switch's serial does not match lab_owned.cx_serial: refusing to write (wrong switch)`.<br>- **Empty `uplink_ports` with `lab_owned.cx_serial` (`rc=1`):** `error: lab_owned.cx_serial is set but personas.switch.uplink_ports is empty: the writer must know which ports face the rest of the network before it may touch a whole switch`. | `15:01Z` | Close `D-084` `FetchSerial` & pin-guard **PASS** on `FL.10.18.1002`. |
| **4. Cleanup verification** | **PASS (`0` residue)** | Removed `/etc/systemd/system/controller-sidecar.service`, `/usr/local/bin/controller-sidecar`, `/etc/controller-sidecar`, `/var/lib/controller-sidecar`; `11.1.61` verified `devices: 0, sta: 0`; no writes sent to CX or Mist AP47 (`0` diff). | `14:58Z`–`15:02Z` | Ready for next iteration. |

### 2026-12-07: verification of `acb734e` (`D-085`: topology join variant `a`, `DetectUplinks`, capability-matched switch persona, and `unifi_model: "auto"` diagnostics)

Commit under test: **`acb734e16952c00ab00c659635b196f846985ac5`** (`claude/brave-ride-5fiokl`), observed `2026-12-07T15:06Z`–`15:26Z`. Offline Go suite (`28/28` packages), `gofmt`, `go vet`, `scan-identifiers` (`260` files), and `inbox -check` all **PASS**.

| Item | Status | Observed real-hardware & `11.1.61` result (`acb734e`) | UTC | Next action |
|---|---|---|---|---|
| **1. Capability-matched switch persona (`catalog.ChooseSwitch`) & `aoscx.DetectUplinks` (with `uplink_ports` omitted)** | **PASS (`100%`)** | With `personas.switch.unifi_model: "auto"`, `personas.ap.unifi_model: "auto"`, and **no `uplink_ports` configured**:<br>- `persona chosen from the hardware: EAV-XG-24-PoE (24 copper + 4 cage ports matched to USWF001 (USWF001); persona ports with no real counterpart are shown without state)`<br>- `AP persona chosen from the hardware: E7`<br>- In `11.1.61` `stat/device`, `USWF001` automatically reported **`is_uplink: true` on port indices `[25, 26, 27, 28]`** (`aoscx.DetectUplinks` detected all 4 cage/LAG/trunk ports without config!). *(Note: this also resolves polish item #2 from D-083 `setup` whenever the uplink is a cage, LAG, or trunk port!)* | `15:07Z` | Close `ChooseSwitch` + `DetectUplinks` **PASS** on 24SR10. |
| **2. Diagnostics (`acceptance`, `switch-config -summary`, `clients -summary`) with `unifi_model: "auto"`** | **PASS (`100%`)** | All three commands succeeded (`rc=0`) using the hardware-derived layout with no manifest:<br>- `acceptance`: **`11 passed, 0 failed`** (`1` CX login, `2` Mist GETs).<br>- `switch-config -summary`: `28 ports: 13 labelled, 28 with duplex, 26 with VLAN configuration, 2 in a LAG; aggregates found: 1`.<br>- `clients -summary`: `7 wired, 4 wireless, 2 infrastructure (LLDP chassis)`. | `15:06Z` | Close `auto` diagnostics **PASS**. |
| **3. Topology join (`telemetry.join_ap_to_switch` variant `a`) on `11.1.61`** | **Duplicate client icon gone & `sw.downlink_table` populated (`PASS`)**; **`/v2/.../topology` `edges` still `[]`** | - **Duplicate anonymous wired client eliminated (`PASS`):** `real_ap_in_stat_sta: false`, `virt_ap_in_stat_sta: false`, `port1_wired_clients_count: 0`, `client_vertex_has_real_ap: false`.<br>- **Switch `lldp_table` & `downlink_table` populated (`PASS`):** `sw_lldp_has_ap_virt_mac: true`, `sw_lldp_has_ap_real_mac: false`, and `11.1.61` computed **`sw.downlink_table: [{"mac": "<ap_virt_mac>", "port_idx": 1, "speed": 10000, "full_duplex": true}]`**!<br>- **`/v2/api/site/default/topology` `edges` observation:** `vertices` lists both `DEVICE` nodes (`USWF001` & `UAPA697`), `has_unknown_switch: true`, and **`edges: []`** (`ap.uplink: null, ap.last_uplink: null`). Isolated synthetic wire probe confirmed that even adding `lldp_table` + `uplink` (`uplink_mac`, `uplink_remote_port: 1`) on `UAPA697` left `ap.uplink: null` and `edges: []` when no UniFi gateway/STP root is adopted in the site (or `11.1.61` requires exact native `lldp_table` keys such as `chassis_id_subtype`/`lldp_chassis_id`; visual UI check on #4 will confirm how `sw.downlink_table` renders in the Topology page). | `15:07Z`–`15:26Z` | Check UI rendering on #4; if line still absent, inspect native UniFi AP `lldp_table` keys. |
| **4. Cleanup verification** | **PASS (`0` residue)** | `11.1.61` `devices: 0, sta: 0`; `0` writes to CX or Mist AP47. | `15:26Z` | Ready for next iteration. |

### 2026-12-07: verification of `aadf1a7` (`D-086`, `D-087`, `D-088`: `speed_caps`/`poe_caps`, `cx-write` uplink policy refusal, and 2 defects caught in `netpath.go` & `aoscx/write.go`)

Commit under test: **`aadf1a7`** (`claude/brave-ride-5fiokl`), observed `2026-12-07T15:32Z`–`15:37Z`. Go unit tests `29/29` packages PASS, `gofmt` & `go vet` PASS, **`scan-identifiers` FAIL (`rc=1`, see item 1)**.

| Item | Status | Observed real-hardware & `11.1.61` result (`aadf1a7`) | UTC | Next action |
|---|---|---|---|---|
| **1. `make ci` / `scan-identifiers` regression in `internal/netpath/netpath.go:54`** | **FAIL (`rc=1`)** | `controller-sidecar scan-identifiers` exits **`rc=1`** on `internal/netpath/netpath.go:54` (`f[3] != "<all-zero-mac>"` literal flagged as a non-locally-administered MAC). | `15:33Z` | Replace literal in `netpath.go:54` (e.g. `strings.Trim(f[3], "0:") == ""`) or allowlist the all-zero ARP placeholder in `identscan`. |
| **2. `D-088` hardware-derived `speed_caps` & `poe_caps` (no passive 24V) on 24SR10** | **PASS (`100%`)** | Under `unifi_model: "auto"` on real CX 24SR10 + `11.1.61`:<br>- **Smart Rate 10G ports (`port_idx: 20`):** `{"media": "GE", "speed_caps": 1049064, "poe_caps": 3, "port_poe": true}` (`1049064` = `100/1G/2.5G/5G/10G + autoneg`; `poe_caps: 3` = `AF+AT` with passive 24V bit `4` stripped!). `11.1.61` `PUT` accepted `speed: 2500`, `5000`, and `10000` (`HTTP 200`).<br>- **SFP28 25G cages (`port_idx: 25`):** `{"media": "SFP28", "speed_caps": 1089832, "poe_caps": 0, "port_poe": null, "is_uplink": true}` (`1089832` = `1G/10G/25G + autoneg`). | `15:34Z` | Close `speed_caps` / `poe_caps` **PASS** on 24SR10. |
| **3. `D-088` forced `2500/full`, `5000/full`, `10000/full` on Smart Rate port `1/1/20`** | **FAIL** (`speedsRe` in `aoscx/write.go:478` still `100\|1000` only!) | `linkintent` parsed `2500/full`, `5000/full`, `10000/full`, **but `ValidUserConfigBody` (`internal/aoscx/write.go:478`) still has `var speedsRe = regexp.MustCompile("^(100|1000)(,(100|1000))*$")`**, so the transport guard blocked all three:<br>`link intent: FAILED link-force port 20 2500/full: aoscx: PATCH: safety: mutating request blocked (v1 is read-only)` (same for `5000/full` and `10000/full`).<br>**`D-087` no-spurious-revert confirmed (`PASS`):** When returned to `auto`, sidecar logged `link intent: ignored: no saved pre-change state for port 1/1/20; not restored` (`1/1/20` untouched, `exact_match_initial: true`). | `15:34Z`–`15:35Z` | Widen `speedsRe` in `internal/aoscx/write.go:478` to `^(10\|100\|1000\|2500\|5000\|10000\|25000\|50000)(,(10\|100\|1000\|2500\|5000\|10000\|25000\|50000))*$`. |
| **4. `D-087` `cx-write` uplink policy refusal (both `1/1/25` and configured copper uplink)** | **PASS (`100%`)** | With `uplink_ports: ["1/1/25", "1/1/20"]`, `cx-write -apply` refused **both** in policy before touching the network (`rc=1`, `0` reverts):<br>- `error: writeguard: operation denied by policy: port 1/1/25 is an uplink or a LAG member and is never writable`<br>- `error: writeguard: operation denied by policy: port 1/1/20 is an uplink or a LAG member and is never writable`. | `15:36Z` | Close `D-087` `cx-write` uplink policy refusal **PASS**. |

### 2026-12-07: verification of `2bc652a` / `8a16914` (`D-089`: `100/2500/5000/10000 -> auto` link writer on 24SR10 `1/1/20`, `poe_power`/`poe_voltage` strings, and 24SR10 PoE capability / `power-cycle` probes)

Commit under test: **`2bc652a`** (`8a16914`, D-089), observed `2026-12-07T15:43Z`–`15:46Z`. Go unit tests `29/29` packages PASS (`internal/netpath/netpath.go:54` `scan-identifiers` fix from `a96401a` still needed).

| Item | Status | Observed real-hardware & `11.1.61` result (`2bc652a`) | UTC | Next action |
|---|---|---|---|---|
| **1. `D-089` live link writer across all Smart Rate speeds (`100`, `2500`, `5000`, `10000` -> `auto`) on 24SR10 `1/1/20`** | **PASS (`100%`)** | Real 24SR10 `1/1/20` `hw_intf_info`: `{"connector": "RJ45", "description": "10G-SmartRate", "forced_speeds": "100-full", "max_speed": "10000", "speeds": "100,1000,2500,5000,10000"}`.<br>- **`100/full` (in `forced_speeds`):** `link intent: APPLIED link-force port 20 100/full verified by read-back` -> CX `user_config`: `autoneg="off", speeds="100", duplex="full"`, top `autonegotiation="off"`.<br>- **`2500/full`:** `link intent: APPLIED link-force port 20 2500/full verified by read-back` -> CX `user_config`: `autoneg="on", speeds="2500", duplex="full"`, top `autonegotiation="on"`.<br>- **`5000/full`:** `link intent: APPLIED link-force port 20 5000/full verified by read-back` -> CX `user_config`: `autoneg="on", speeds="5000", duplex="full"`, top `autonegotiation="on"`.<br>- **`10000/full`:** `link intent: APPLIED link-force port 20 10000/full verified by read-back` -> CX `user_config`: `autoneg="on", speeds="10000", duplex="full"`, top `autonegotiation="on"`.<br>- **`auto` revert:** `link intent: APPLIED link-restore port 20 verified by read-back` -> **`exact_match_initial: true, matches_p21: true, logout: 200`**. | `15:44Z`–`15:45Z` | Close `D-089` link writer **PASS** up to `10G` Smart Rate. |
| **2. `D-089` `poe_power` & `poe_voltage` two-decimal strings in `11.1.61` `stat/device`** | **PASS (`100%`)** | - `port_idx: 1`: `poe_enable: true, poe_good: true, poe_power: "17.94" (str), poe_voltage: "55.22" (str)`.<br>- `port_idx: 7`: `poe_enable: true, poe_good: true, poe_power: "5.50" (str), poe_voltage: "55.04" (str)`. | `15:44Z` | Close `poe_power` / `poe_voltage` **PASS**. |
| **3. Read-only answers for `D-089` open questions (AOS-CX PSE capability & `11.1.61` `power-cycle`)** | **OBSERVED** | - **Switch port 802.3bt PSE capability on empty ports:** On unpowered `1/1/20`, `poe_interface.config.cfg_power_pairs` is **`"alt-a-and-alt-b"`** (4-pair 802.3bt PSE; 2-pair 802.3af/at PSEs report `"alt-a"` only), and `system/subsystems/chassis,1` `product_info.part_number` (**`R8S89A`** on the 24SR10 — *corrected from an earlier misquoted `JL659A`, which is a 48-port model* — and `JL660A` on the 24SR5) identifies Class 6 60W BT (`poe_caps: 35`).<br>- **`11.1.61` `power-cycle` gate:** `POST /api/s/default/cmd/devmgr {"cmd": "power-cycle", "mac": ..., "port_idx": 20}` returns `400 api.err.InvalidTargetPort` unless `poe_good: true` on that port (`poe_interface` on CX also exposes `"poe_cycle_timeout": 0` alongside `config.admin_disable`). | `15:43Z`–`15:45Z` | Optional: use `cfg_power_pairs == "alt-a-and-alt-b"` (or SKU) for `poe_caps: 35`, and fix `netpath.go:54` for `make ci`. |

### 2026-12-07: verification of `56d5edc` (`D-090`..`D-093`: SKU correction & `R8S89A` pairing match, `poe_caps: 35`, `make ci` clean, and `D-093` Mist org-template `/wlans/derived` finding)

Commit under test: **`56d5edcf57811fcc424d0baf7ce5b4ae493048da`** (`claude/brave-ride-5fiokl`), observed `2026-12-07T16:31Z`–`16:35Z`. Offline Go suite (`29/29` packages), `gofmt`, `go vet`, **`scan-identifiers` (`269` files clean, `rc=0`)**, and `inbox -check` all **PASS**.

| Item | Status | Observed real-hardware & `11.1.61` result (`56d5edc`) | UTC | Next action |
|---|---|---|---|---|
| **1. `R8S89A` SKU confirmation & `D-092` pairing-table match on real 24SR10** | **PASS (`100%`)** | Read directly from the home 24SR10 (`GET /rest/v10.18/system/subsystems/chassis,1?attributes=product_info`): **`{"part_number": "R8S89A", "base_part_number": "R8S89A", "product_name": "6300M 24SR CL6 PoE 2p50G 2p25G Sw", "product_description": "6300M 24p Smart Rate 1G/2.5G/5G/10G Class6 PoE 2p 50G 2p 25G Switch"}`** (`JL659A` in the earlier `6a5e033` note was my typo — owner confirmed `JL659A` is 48p).<br>Live `run` log on `56d5edc`:<br>`persona chosen from the hardware: EAV-XG-24-PoE (from the pairing table: CX 6300M R8S89A -> EAV-XG-24-PoE (access: Meets access profile with differences; uplinks: No native peak-rate match); 24 copper + 4 cage ports matched to USWF001 (USWF001))`. | `16:31Z`–`16:33Z` | Close `D-092` `R8S89A` pairing **PASS**. |
| **2. `D-090` (`A8`) `poe_caps: 35` via `cfg_power_pairs == "alt-a-and-alt-b"` & `netpath.go` `scan-identifiers`** | **PASS (`100%`)** | - `scan-identifiers`: **`rc=0`** (`identifier scan clean: 269 files`).<br>- In `11.1.61` `stat/device`, 24SR10 access ports now report **`{"port_idx": 20, "media": "GE", "speed_caps": 1049064, "poe_caps": 35, "port_poe": true}`** (`AF+AT+BT` Class 6!). | `16:33Z` | Close `poe_caps: 35` & `scan-identifiers` **PASS**. |
| **3. `D-093` VAPs per enabled WLAN on home AP47 (`sites/{id}/wlans` vs `sites/{id}/wlans/derived`)** | **Site-WLANs PASS**; **org-template WLANs need `/wlans/derived` in `GetWLANs`** | On the home Mist site, all production WLANs are org-template WLANs (`for_site: false`), so `GET /api/v1/sites/{id}/wlans` returns **`0` rows** (`vap_count: 0` when 0 clients are associated), whereas **`GET /api/v1/sites/{id}/wlans/derived` returns all `2` enabled WLANs** (both site-level AND org-template WLANs, with identical `ssid`, `enabled`, `bands` (`["24"]`, `["5","6"]`), `apply_to`, and `ap_ids` keys!). Switching `wlanLister` (`cmd/controller-sidecar/lab_ap_wlans.go`) to read `/api/v1/sites/{site_id}/wlans/derived` (and filtering `apply_to != "aps"` or `ap_id in ap_ids`) will cover both site-level and org-template Mist deployments. | `16:33Z`–`16:34Z` | Use `/wlans/derived` for read-only VAP enumeration (keep `/wlans` for writes). |

### 2026-12-07: Go-to-Production Readiness Audit (`867dbca`, `docs/22b-production-readiness.md` Rows 1–8) & Destructive Chaos Pass (`180ebb9`)

Commits under test: **`180ebb9`** (`D-094`..`D-095` chaos + `bundle`) and **`867dbca`** (`D-096` no-placeholder VAP BSSIDs + `docs/22` go/no-go audit), observed `2026-12-07T16:45Z`–`17:27Z`. Offline Go suite (`29/29` packages), `gofmt`, `go vet`, `scan-identifiers` (`277` files clean), and `inbox -check` all **PASS**.

| `docs/22` Row / Item | Verdict | Evidence & exact values observed (`11.1.61` + real UniFi consoles + CX 24SR10 `R8S89A` + Mist AP47) |
|---|---|---|
| **Row 1: AP VAP BSSIDs (`867dbca` `D-096` + Mist BSSID arithmetic)** | **CLOSED BY CODE** (`ap-bssids-<ap>.json` + warning **PASS**; also use `/wlans/derived`) | - **Live `867dbca` verification (Item 7):** Unassociated test WLAN `hpen-test-noclient` was omitted from `vap_table` with warning: `ap render warning: 3 WLAN/band pair(s) have no observed BSSID yet and are not reported as VAPs`; `<state-dir>/ap-bssids-<ap>.json` (`0600`) persisted real client BSSIDs; `wifi-ng` (`ch 11`) and `wifi-na` (`ch 132`) transitioned `INIT -> RUN`.<br>- **Mist BSSID offset arithmetic (Item 5, `1,000` 30-day client events + live clients):** Mist REST exposes no `vap_stat`/BSSID list on the device object (`stats/bssids` = `404`). Radio base MACs step by `0x10` (`band_6` `...:c0`, `band_5` `...:d0`, `band_24` `...:e0`). Older org WLAN (`created: 1789467975`) is **`+1`** (`0xd1` on 5G, `0xc1` on 6G) and newer org WLAN (`created: 1789476306`, 2.4G-only) is **`+2`** (`0xe2` on 2.4G) — proving offsets are **cross-radio WLAN slot indices (`1..15`)** that stayed **100% unchanged** across today's test WLAN creates/deletes, disable/enable, and `S6` AP47 reboot. |
| **Row 2: `fw_caps`, `hw_caps`, `feature_caps`, `radio_caps`, `udapi_caps`** | **CAPTURED (real values per model)** | Captured read-only from live UniFi `11.1.61` consoles + bundled `model_profiles.json`:<br>- **`UAPA697` (`E7`, bundled profile):** `fw_caps: -402850113` (`0xe7fd2eff`).<br>- **`UAPA6A9` (`U7 Pro XG`, `8.7.11.19419`):** `fw_caps: -402850113, fw2_caps: 407437312, fw3_caps: 206, hw_caps: 53248, switch_caps: {"vlan_caps": 7}, udapi_caps: null, udapi_version: null`; `radio_caps`: `ng=(16404, 31)`, `na=(134889492, 1055)`, `6e=(-2012856300, 1055)`, all 3 radios `is_11ac: true, is_11ax: true, is_11be: true` (`wifiRadios[].protocol: "be"`).<br>- **`U7PRO` (`8.8.14.20179`):** `fw_caps: -402850113, fw2_caps: 407437312, fw3_caps: 206, hw_caps: 20480`, identical `radio_caps` & `is_11be: true`.<br>- **`UALR6v2` (`U6-LR`, `6.7.57.15670`):** `fw_caps: -402719185, fw2_caps: 1212743680, fw3_caps: 2, hw_caps: 4096`; `radio_caps`: `ng=(67256324, 11)`, `na=(251805700, 15)`.<br>- **`UDMPROSE` (`6.1.7.37215`):** `fw_caps: -487784915, hw_caps: 24, switch_caps.feature_caps: 135274796, udapi_caps: 1610612718`. |
| **Row 3: `is_11ac: true` on 5/6 GHz radios (`80 MHz` width)** | **CLOSED BY EVIDENCE (`KEEP is_11ac: true`)** | Tested live on `11.1.61` + AP47 at `ht=80` on both `na` (`ch 44`) and `6e` (`ch 37`):<br>- **WITH `is_11ac: true`:** `11.1.61` emitted **`radio.1.ieee_mode=11naht80`** (`6e`) and **`radio.2.ieee_mode=11naht80`** (`na`), and Mist applied `bandwidth: 80`!<br>- **WITHOUT `is_11ac: true`:** `11.1.61` capped BOTH at **`11naht40`**. |
| **Row 4: `media` strings** | **CLOSED BY EVIDENCE** | Real UniFi `11.1.61` `stat/device` + `swai.*.js` + `model_profiles.json` vocabulary:<br>- Live `UDMPROSE` / `UDRULT`: `"GE"` (1G), **`"2.5GE"`** (2.5G), **`"SFP+"`** (10G SFP+).<br>- `11.1.61` UI enum (`swai.js`) & `model_profiles.json`: `"GE"`, `"2.5GE"` / `"2.5GbE"`, `"10GE"` / `"10GbE"`, `"25GE"`, `"40GE"`, `"100GE"`, `"SFP"`, `"SFP+"`, `"SFP28"`, `"QSFP28"`. |
| **Row 5: Topology line between switch and AP (`/v2/api/site/default/topology` `edges`)** | **SOLVED & PROVEN LIVE ON `11.1.61`!** | Pinpointed in `11.1.61` (`com/ubnt/service/devmgr/ctLYrciI` + `p/DLMj`) and **verified live on isolated `11.1.61` (even WITHOUT a gateway!)**:<br>- Real UniFi APs send **`if_table`** (NOT `port_table`!) for `eth0`: `[{"name": "eth0", "mac": "<ap_virt_mac>", "ip": "<ap_ip>", "up": true, "speed": 10000, "max_speed": 10000, "full_duplex": true, "num_port": 1, "rx_bytes": ..., "tx_bytes": ...}]` (all measured in Mist `port_stat.eth0`!), plus<br>- **`lldp_table`** on the AP: `[{"chassis_id": "<sw_virt_mac>", "chassis_id_subtype": "mac", "port_id": "Port 1", "local_port_idx": 1, "local_port_name": "eth0", "is_wired": true}]` (matching `11.1.61`'s `(?i)\bport\s*(\d+)` regex; Mist `lldp_stats.eth0` already reports real `chassis_id` = CX base MAC and `port_id` = `"1/1/1"`, which maps via `PortMap` to `"Port 1"`!).<br>- **Live `11.1.61` result:** `11.1.61` immediately computed `ap.uplink` (`"uplink_mac": "02:ab:55:00:00:02", "uplink_remote_port": 1, "uplink_source": "lldp_uplink", "uplink_device_name": "EAV XG 24 PoE"`) AND emitted the **`WIRED` topology edge** in `GET /v2/api/site/default/topology`:<br>  **`{"downlinkMac": "02:ab:55:00:00:03", "downlinkPortNumber": 1, "duplex": "FULL_DUPLEX", "rateMbps": 10000, "type": "WIRED", "uplinkMac": "02:ab:55:00:00:02", "uplinkPortNumber": 1}`**! |
| **Row 6: `poe_current` value & unit** | **CLOSED BY EVIDENCE (`mA`, two-decimal string)** | Real `UDMPROSE` / `UDRULT` `stat/device`: `"poe_current": "0.00"` (two-decimal string, like `poe_power` & `poe_voltage`). `11.1.61` UI bundle (`dynamic.insights.js` `{{model.get('poe_current')}}mA` and `propertyPanel.json` `DEVICE_PROPERTIES_SWITCH_TOOLTIP_VALUES_CURRENT: "{{current}} mA"`) proves the unit is **milliamps (`mA`)**. AOS-CX `measurements.current` is **Amps** (`0.325` A * `55.215` V = `17.94` W on `1/1/1`), so **`poe_current` MUST be `fmt.Sprintf("%.2f", amps * 1000)`** (`"325.00"`). |
| **Row 7: `setstate` `port_overrides` field names** | **NOT USED BY `11.1.61` (system_cfg path `100%` verified)** | Both `10.6.109` and `11.1.61` deliver all switch/AP config via `_type: "setparam"` + `system_cfg` (never `setstate`); either remove dead `setstate` intent code or accept as unused fallback. |
| **Row 8: Non-24-port switch persona numbering** | **OWNER-SCOPED (`R8S89A` & `JL660A` both 24+4 `EAV-XG-24-PoE` verified)** | Home switch confirmed `part_number: "R8S89A"` (`"6300M 24p Smart Rate 1G/2.5G/5G/10G Class6 PoE 2p 50G 2p 25G Switch"`) and lab switch `JL660A` — both are 24+4 and verified live on `EAV-XG-24-PoE`. |
| **Destructive Chaos Pass (`180ebb9` #1–#6) & Full Restore (Item 8)** | **5/6 PASS, 1 defect reported (`#issuecomment-7489949633`) & RE-VERIFIED FIXED in `443b0b5` (`D-098`); `0`-diff restore CONFIRMED** | - Forced `5000/full` on live 1G client phone `1/1/7` -> auto-reverted in 30s (`link_state: up, 1G`) (**PASS**).<br>- `power-cycle` on `1/1/7` -> `poe off` 3s `poe on`, phone back `up` at 1G (**PASS**).<br>- `bundle` -> `0` secret/MAC/IP/serial leaks (**PASS**).<br>- Dual `delete-device` forget + re-adopt -> `CONNECTED`, `0` `HTTP 400` (**PASS**).<br>- **Chaos #3 fix verified live on `443b0b5` (`D-098` `cfg-managed-state.json`, `17:40Z`–`17:41Z`):** Set `1/1/20` `name="hpen-d098-test"`, stopped sidecar, reset `"Port 20"` while stopped, restarted sidecar -> `intent: restored the last known controller state (53 setting(s)) from .../cfg-managed-state.json; changes made while the service was down are applied` -> **`intent: APPLIED 1/1/20 description="" verified by read-back (was "hpen-d098-test")`** (`p20_desc == ""`, **PASS**!).<br>- **Explicit restore check:** CX `1/1/6`, `1/1/7`, `1/1/20`, `1/1/21` `100%` match pre-test baseline (`3901..3903` `404`, `logout: 200`); Mist AP47 `status: "connected"`, **`diff_keys_vs_backup: []` (`0` differences from original pre-test backup)**, `has_radio_config: false`, `site_wlans: 0`, `derived_wlans: 2`. |

### 2026-12-07: Live Production Deployment on Owner's Home UDM SE (`11.1.61`, `mode: production`, `D-102`..`D-113` `0d723aa` -> `e529a3d`)

Commits under test: **`0d723aa`** (`D-102`..`D-104`), **`2e44384`** (`D-106`), **`90cf0ef`** (`D-107`), **`66f34fa`** (`D-108`), **`e0725da`** (`D-111`), **`222fd57`** (`D-112`), and **`e529a3d`** (`D-113`), observed `2026-12-07T18:50Z`–`21:40Z` against the maintainer's real home UDM SE (`11.1.61`), real CX 6300M 24SR10 (`R8S89A`, `FL.10.18.1002`), and real Mist AP47 (`0.15.35064`) via `controller-sidecar.service` (`mode: production`, `doctor` `7/7 OK`).

| Item | Status | Observed live home UDM SE + CX 24SR10 + Mist AP47 result | UTC | Next action |
|---|---|---|---|---|
| **1. Production adoption, topology edge & `poe_current` (`0d723aa` / `2e44384`)** | **PASS (`100%`)** | Both `USWF001` (`EAV-XG-24-PoE`) and `UAPA697` (`E7`) adopted on the maintainer's real home UDM SE (`CONNECTED`, `0` unintended writes); `/v2/api/site/default/topology` rendered the live `WIRED` `10000 Mbps` switch-to-AP edge (`uplink_source: "lldp_uplink"`) + wired client edges on ports `5, 6, 7, 8, 9, 24` + `8` wireless clients across `3` VAPs; `poe_current` reported in `mA` (`"335.00"` / `"93.00"`); brownfield drift logged once on start without `DRIFT:` spam (`2e44384`). | `18:55Z`–`19:05Z` | Keep running. |
| **2. Live owner UI edits (`Port 18` trunk + `management_vlans: [10]` + Wi-Fi create/delete, `90cf0ef`..`e0725da`)** | **PASS (`100%`)** | - **Port 18 VLAN trunking (`66f34fa` + `e0725da`):** Applied `native-untagged` `40` + tagged trunks `[10, 20, 30, 50, 61, 70, 98, 99, 254, 255]` on CX `1/1/18` (`DetectUplinks` excluded user-configured ports; management VLAN `10` allowed as port member while never created/deleted; all existing household VLAN names preserved).<br>- **Wi-Fi create/delete (`222fd57`):** Created owner's test SSID on AP47 via Mist (`ap_ids: [<ap_id>]`), ignored controller-injected `element-*` / `vwire-*` mesh VAPs (`0` created in Mist), and disabled/deleted sidecar-created networks cleanly. | `19:30Z`–`21:05Z` | Keep running. |
| **3. PoE budget warning (`total_max_power: 370`, `222fd57` `D-112`)** | **PASS (`100%`)** | `USWF001` reported `total_max_power: 370` (`device_near_power_limit: false`), flipping `UAPA697` `detailed_states` from `{"uplink_near_power_limit": true}` -> **`{"uplink_near_power_limit": false}`** (PoE warning cleared). | `21:02Z` | Closed **PASS**. |
| **4. Airtime / Spectrum scan (`EVT_AP_QuickScanEvent`, `d525a65` / `e529a3d`)** | **PASS (`100%`)** | With `inform_url` + full regular payload base in `EncodeNotif`, `GET /api/s/default/stat/spectrum-scan/<e7-mac>` populated **all 3 bands** from Mist RRM (`/rrm/current/devices/{ap_id}/band/{24,5,6}`): **`ng`: `5` rows, `na`: `25` rows, `6e`: `24` rows** (`54` channels total; `quick_scan_state.in_progress: false`). | `21:33Z` | Closed **PASS**. |
| **5. System stats, Per-VAP counters, `24hr-tx-retries` & Wi-Fi generations (`e529a3d` `D-113`)** | **PASS (`100%`)** | - **`system-stats` & `systemBySiteByDevice`:** `USWF001` (`cpu: "90.0", mem: "18.0"`) and `UAPA697` (`cpu: "3.0", mem: "69.5"`) both populated `systemBySiteByDevice` 5-min series (`avgCpuUtilizationPct`, `avgMemoryUtilizationPct`).<br>- **`vap_table` counters & `wirelessBySiteByDevice` + `24hr-tx-retries`:** `vap_table` accumulated per-station deltas (`rx_bytes`, `tx_bytes`, `rx_packets`, `tx_packets`, `tx_retries`, `wifi_tx_attempts`), immediately populating `wirelessBySiteByDevice` (`Client activity` + `Network performance`) and flipping `/24hr-tx-retries` from `not_reported: true` to live per-band retry scores (`tx_retry_percentage: 7.8%`).<br>- **Client Wi-Fi generations:** `is_11be`/`is_11ax`/`is_11ac`/`is_11n` flags fixed `/v2/api/site/default/clients/active` from `WIFI_2`/`WIFI_3` to accurate `be` (`WiFi 7`), `ax` (`WiFi 6`), and `na`/`ng` (`WiFi 4`). | `21:33Z`–`21:37Z` | Closed **PASS**. |
| **6. Nearby SSIDs / Neighboring APs in `Environment` (`stat/rogueap`, `338850b` `D-114`)** | **PASS (`36/36` unique BSSIDs!)** | Deployed `338850b` (`f61134d` `D-114`): `GET /api/s/default/stat/rogueap` jumped immediately from `1` row to all **`36` unique BSSIDs** (`20` with non-empty SSIDs; `ng: 22`, `na: 14`; `bw` clamped to `[20, 40]` on `ng` and `[20, 80]` on `na`; `has_center_freq: 36/36`), and subsequent informs sent `0` `scan_table` rows until Mist `last_seen` advanced. `Channel AI` (`isolation-matrix?radioBand={ng,na,6e}`) also includes `UAPA697` on all 3 bands. | `21:55Z` | Closed **PASS**. |
| **7. Live UI polish & 3-tier topology chain (`caaaeef` `D-116`, `e4e6392` `D-117`, `5eab815` `D-119`)** | **PASS (`100%`)** | Deployed `0.1.0+5eab815` (`doctor` `7/7 OK`) and verified live on the home UDM SE:<br>- **Client `WiFi Experience` (`D-116`):** All 7 active wireless clients flipped from `0` (`"No Experience"`) to `[89, 92, 96, 94, 90, 91, 75]`.<br>- **E7 6 GHz unlock, `2x2`/`4x4` MIMO & `WiFi 7` (`D-117`):** `support_wifi6e: true`, `wlan-capabilities` `{"6ghz_band_supported": true}` (clearing `"6 GHz Radio — Prohibited in United Kingdom"`), `wifi-ng` `2x2 WiFi 7` (`radio_caps: 50479124`), `wifi-na` & `wifi-6e` `4x4 WiFi 7` (`radio_caps: 117587972`).<br>- **Switch `Connected To` & 3-tier topology (`D-119`):** `USWF001.uplink` populated (`uplink_source: "lldp_uplink", port_idx: 25, media: "SFP28", speed: 10000`), and `/v2/api/site/default/topology` rendered both `UDMPROSE -> USWF001 (port 25, 10G)` and `USWF001 (port 1) -> UAPA697 (port 1, 10G)` wired edges. | `22:28Z`–`22:45Z` | Closed **PASS**. |
| **8. Controller persona rename (`50590e0` `D-118` + `D-120` + `D-121`) & scratch `setup`/`doctor` rehearsal** | **PASS (`100%` — real hostnames + `8/8` `doctor` OK)** | Verified `0.1.0+50590e0` (`D-121`) live on the home UDM SE (`#issuecomment-7499223776`):<br>- **Live real-hostname rename (`D-121`):** Caught in `D-120` (`#issuecomment-7498971033`) that `11.1.61` latches `device.hostname` (`"hpen-lab"` / `"hpen-lab-ap"`) on adoption; `50590e0` reads live `SwitchSnapshot.Hostname` & `APSnapshot.Name` directly, renaming `USWF001` to the real CX hostname and `UAPA697` to `"AP47"` (`verified: true`), while preserving owner-set custom names (`action: "keep"`).<br>- **Human scratch rehearsal (`setup -config-dir <scratch> -no-service` -> `doctor -config <scratch>/config.yaml`):** Interactive PTY run exited `0` and `doctor` passed **`8/8 OK`** (including the new controller API key check); scratch directory deleted afterwards. | `22:54Z`–`23:16Z` | Closed **PASS**. |
| **9. Live household Wi-Fi takeover (`5db18f7` `D-122`, `personas.ap.takeover_ssids`)** | **PASS (`100%` — `17.13s` cutover, `14.8s–36.1s` real per-client outage, >20-min clean soak)** | Verified `0.1.0+5db18f7` (`D-122`) live on the home UDM SE + Mist AP47 (`#issuecomment-7499811137`, `#issuecomment-7500397616`):<br>- **Wait-before-detach guard:** Logged `still served by the Mist organisation template; waiting for it to be detached` once per network with `0` duplicate-BSSID writes while the Org template remained attached.<br>- **Backup & atomic template detach:** Saved `0600` JSON backups (`org-template.json`, `org-wlans.json`, `site-wlans.json`, `derived-wlans.json`), cleaned old disabled test site WLAN, and detached `applies.site_ids` on the Mist Org template (`23:39:44Z`, radio VAP teardown `23:39:50.27Z`–`23:39:52.34Z`).<br>- **Automatic site-WLAN push & per-client Mist event recovery:** Created both site-level WLANs at `23:40:01.88Z` & `23:40:02.12Z` (`VLAN 30` `5+6 GHz` WPA2/WPA3 `hide_ssid: false` + `VLAN 40` `2.4 GHz` WPA2 `hide_ssid: true`, `ap_ids_len: 1`, `for_site: true`). Per-client Mist event stream (`clients/events/search`) confirmed all `5` active household devices rejoined automatically within `14.8s–36.1s` of teardown (`5.0s–24.7s` after create: `2.4G` IoT `14.8s`, `802.11be` phone `18.5s` -> roamed to `6 GHz` WPA3-SAE ch `85` at `+49s`, `5G` `802.11ax` TV `23.3s`, `5G` phones `35.1s` & `36.1s`); the remaining `3` pre-cutover TTL rows were idle/sleeping devices with `0` auth/assoc failure events.<br>- **Bidirectional UniFi control & >20-min soak:** Pausing IoT in UniFi deleted it in Mist in `10.72s`; re-enabling recreated it in `15.05s`; >20-min continuous soak passed `doctor` `8/8 OK` with `0` errors (`0` secrets in `ap-managed-audit.jsonl`). | `23:38Z`–`00:05Z` | Closed **PASS**. |
| **10. `WiFi -> Connectivity` tab (`5538105` -> `c56122d` -> `a0c4bca` -> `2b12723` `D-123` live + 30-min soak)** | **PASS (`100%` — all 5 latency columns across all 3 bands, flat `total_attempts` across 3 restarts, negative scratch tests PASS, `30m06s` soak `0` errors)** | Deployed `0.1.0+a0c4bca` then `0.1.0+2b12723` (`doctor` `8/8 OK`, `rest/wlanconf` `HTTP 200` `2` WLAN IDs, `0` journal errors; `#issuecomment-7501785914`, `#issuecomment-7502355027`, `#issuecomment-7502739480`):<br>- **All 5 latency columns on all 3 bands:** `ng` (`assoc 42.2 ms, auth 68.2 ms, dhcp 10.9 ms, traffic 69.3 ms, total 130.0 ms`), `na` (`assoc 41.9 ms, auth 871.6 ms, dhcp 0.7 ms, traffic 50.8 ms, total 496.0 ms`), `6e` (`assoc 44.0 ms, auth 175.1 ms, dhcp 0.7 ms, traffic 45.5 ms, total 152.6 ms`).<br>- **Restart dedup & `1h` backfill (`2b12723`):** `total_attempts` held flat (`262 -> 262 -> 262 -> 262`) across install + 2 restarts.<br>- **Scratch negative tests:** Verified both wrong `api_pinned_cert_sha256` (`wifi connectivity: reading network ids: ... certificate does not match the pinned fingerprint` while informs continue `HTTP 200`) and missing `api_key_ref` (`wifi connectivity: no network ids ...; events are not sent`) in `0700` scratch configs.<br>- **`30m06s` continuous production soak (`01:30:59Z`–`02:01:05Z`, `PID 409602`):** `doctor` `8/8 OK`, `0` errors/warnings, `noop:105` (`switch`) / `noop:108` (`ap`), `1` CX login (`59` polls), `146/5000` Mist requests/h, all write counters `0` (`switch-writes=none vlan=none link=none ap-writes=none`). | `00:59Z`–`02:01Z` | Closed **PASS**. |

### 2026-12-08: Release-Caveat Read-Only Audit on Live Production Bed (`0.1.0+2b12723`, `PID 409602`, `>6h15m` Continuous Without Restart, `#issuecomment-7509708926`)

Observed `2026-12-08T07:35Z`–`07:48Z` on `the sidecar VM` (`controller-sidecar.service` `0.1.0+2b12723`, `PID 409602` started `2026-12-08T01:30:59Z`, **`0` restarts, `0` network/device/controller writes performed**).

| # | Release-caveat item | Verdict | Empirical evidence (`11.1.61` + live home UDM SE + CX 24SR10 + Mist AP47) |
|---|---|---|---|
| **1** | **E7 `wifi_caps` (`-377569571` / `0xe97ecaff`) & `wifi_caps2` (`28661` / `0x6ff5`)** | **PARTIAL (quick-scan answered live; the bit audit is from the controller's own code and UI bundles, not proven against a real E7; borrowed values stay borrowed)** | - **Live `quick-scan` (Airtime Scan) proof:** At `03:00:00Z`, `03:00:53Z`, and `03:01:46Z`, the live UDM SE sent `3` `quick-scan` commands (`sidecar_controller_replies_total{command="quick-scan",device="ap"} 3`). Each logged `controller command "quick-scan": answered from the AP's scanning radio data` (plus harmless cosmetic `ignoring cmd "quick-scan"` from `session.Apply`), and `GET /api/s/default/stat/spectrum-scan/<e7-mac>` finished cleanly (`quick_scan_state: {"in_progress": false, "last_band": "6e", "last_width": "160"}`, `quickscan_scanning: false`, `spectrum_scanning: false`).<br>- **`11.1.61` bit-by-bit UI/backend audit (`oDGTgI.class` + `242926`/`871622` bundles):**<br>  - **Essential bits SET (`1`):** `wifi_caps` `0x10` (`RF_SCAN`), `0x8000000` (`RF_SCAN_6G` — unlocks 6 GHz spectrum tab in `30667.js`/`airview.js`/`wifi-scanner.js`), `0x8000` (`supportElement` — `apintent` already ignores `element-*`/`vwire-*`); `wifi_caps2` `0x80` (`QUICK_SCAN` — unlocks Airtime Scan / Channel AI), `0x200` (`supportNeighbourInScan`), `0x2000` (`supportsRoamTopologyStats`).<br>  - **Essential bits CLEAR (`0`):** `wifi_caps` `0x10000` (`HIDE_CH_WIDTH` = `0`, keeps channel width selector visible), `0x2000000` (`STA_ONLY` = `0`), `0x4000000` (`LOW_PERFORMANCE_MODE` = `0`); `wifi_caps2` `0x1000` (`DFS_BACKGROUND_SCAN` = `0`), `0x8000` (`MESH_MLO_CHILD` = `0`), `0x20000` (`WIRELESS_UPLINK_ONLY` = `0`).<br>  - **UI controls unlocked that are NOT translated to Mist (candidate mask-out bits):** `wifi_caps` `0x4` (`BANDSTEER` — AP-level Band Steering toggle in `swai.js`), `0x20` (`AIRTIME_CONFIG` — Airtime Fairness in `swai.js`), `0x80` / `0x800` / `0x1` (`MESH` / `MESHV3` / `VWIRE` — Meshing), `0x1000000` (`supportLockAp`); `wifi_caps2` `0x1` (`MLO` — Wi-Fi 7 MLO checkbox on WPA3 WLANs, not written by `apintent` yet), `0x4` (`GREEN_AP`), `0x20` (`ROAMING_ASSISTANT`), `0x4000` (`MESH_MLO_PARENT`).<br>  - *(Bonus note on `docs/22` Row 2: `UAPA697` in `emu/model_overrides.json:5` already sends real `fw_caps: -402850113`, confirmed in live `stat/device`; only `USWF001` still sends `fw_caps: 3`.)* |
| **2** | **2.4 GHz channel 1 in the spectrum table** | **PASS for the steady state (all 6/6 channels present); the restart-time cause given below is INFERRED from code, not reproduced, and it self-heals within 5 minutes** | - **Live `stat/spectrum-scan/<e7-mac>` right now:** `wifi-ng` has **all `6` rows (`[1, 5, 6, 9, 11, 13]`)**, including `{'channel': 1, 'width': 20, 'center_freq': 2412, 'interference': -93, 'utilization': 31}`, alongside `wifi-na` (`25` rows) and `wifi-6e` (`24` rows) = **`55/55` channels**!<br>- **Why `21:33Z` / `22:08Z` yesterday showed `5/6` right after restart:** On restart of an *already-adopted* device, `LoadState` restores `d.state = StateConnected` (`wasAdopting == false` on Inform #1), so `D-115`'s `!wasAdopting && d.state == StateConnected` check in `internal/emu/loop.go:220` fired `sendNotifs` immediately after Inform #1 while `11.1.61` was still committing Inform #1's radio state, dropping `events[0]` (`ng` channel `1`), which then self-healed 5 minutes later on the next `spectrumResendEvery` (`5m`) tick (`hriAaQNHBhVCaldlDZF` upserts by `(width, channel)`). Holding notifications until `informsSent >= 2` per process start makes channel `1` land on Inform #2 (~10s). |
| **3** | **Derived WiFi satisfaction vs Mist measured fields** | **OBSERVED (keep derived from `/stats/clients`, refine with `snr` + delta retries)** | - **Mist `/stats/clients` (already polled, `1` req/poll):** Exposes per-client `rssi` (`-34..-57` dBm), **`snr` (`25..60` dB)**, `tx_rate`/`rx_rate`, `tx_pkts`, `tx_retries`, `rx_pkts`, `rx_retries` — **no** single `0..100` client score.<br>- **Mist `/sle/client/{client_mac}/metric/{coverage,capacity,throughput,time-to-connect,roaming}/summary-trend` (`HTTP 200` verified live):** Returns hourly bucketed client-minute `degraded / total` ratios (`interval: 3600`s), which would cost **`N_clients * N_metrics` API calls/poll** (e.g. `20 * 3 * 60 = 3,600 req/hr`, `72%` of Mist's `5,000/hr` budget) and lag real-time fades by up to 1 hour (`/sle/site/.../impacted-clients` only lists degraded clients, `count: 0` when healthy).<br>- **Recommendation:** Keep `stationSatisfaction` derived at zero extra API cost, but incorporate Mist's measured **`snr`** alongside `rssi` and compute retry % from **per-poll packet/retry deltas** (`tx + rx`) rather than lifetime cumulative `tx_retries / (tx_pkts + tx_retries)`. |
| **4** | **`"ignored: port N wants VLAN"` journal check** | **PASS (`0` lines in `>12h`; only `2` historical pre-`D-111` lines)** | Full journal retention has **only `2` historical lines**, both on `Port 18` yesterday during active `D-107`/`D-111` scope widening (`19:07:59Z` `PID 296017` pre-`D-107`, and `19:30:04Z` `PID 303889` pre-`D-111` before management VLAN `10` was allowed as a port member in `e0725da`). **`0` occurrences since `2026-12-07T19:30:04Z` (`>12h`).** |
| **5** | **The 3 pre-cutover clients after `23:40Z` (`PRE_CLIENT_2`, `7`, `8`)** | **CONFIRMED IDLE / AWAY (`0` events in `>8h` post-cutover)** | Across `/clients/events/search` (`23:30Z` -> `07:36Z`, `>8h`) and `/clients/search`:<br>- `PRE_CLIENT_2` (`6 GHz`): last seen **`2026-12-07T23:35:31Z`** (`4m19s` *before* cutover); `0` events after `23:39:50Z` `CLIENT_DEAUTHENTICATION`.<br>- `PRE_CLIENT_7` (`5 GHz`): last seen **`2026-12-07T23:36:31Z`** (`3m19s` *before* cutover); `0` events after `23:39:50Z` `CLIENT_DEAUTHENTICATION`.<br>- `PRE_CLIENT_8` (`2.4 GHz`): last seen **`2026-12-07T23:13:31Z`** (`26m21s` *before* cutover); `0` events after `23:39:52Z` `CLIENT_DEAUTHENTICATION`.<br>All `5` active household clients (`PRE_CLIENT_1, 3, 4, 5, 6`) remain associated (`last_seen: 07:17Z–07:21Z`). |
| **6** | **Steady-state real connectivity events (no restart)** | **PASS (`2` real overnight associations ingested -> `262` to `264`; 1-min TTL boundary spotted)** | - Between `01:30:59Z` and `07:36Z` (`0` restarts), Mist recorded **2** real client reassociations (`02:49:41Z` on `5 GHz` and `02:50:12Z` on `6 GHz`). `controller-sidecar` sent `STA_ASSOC_TRACKER` at `02:51:32Z` and `GET /v2/api/site/default/wifi-connectivity` rose from **`262` -> `264`** (`?start=01:31Z&end=07:36Z` returns `total_attempts: 2`, `association_latency: 45.0 ms`, `total_latency: 131.0 ms`).<br>- **1-minute TTL overlap spotted in `ap-assoc-sent-<mac>.json`:** One event had timestamp `03:50:38Z` (~59m after `02:51:32Z`) because `attemptReader` (`lab_ap_attempts.go:20`) keeps attempts for `attemptKeep = 1h` with `attemptOverlp = 2m` while `newAssocEvents` (`internal/bridge/ap.go:258`) prunes `assocSent` at `now.Sub(at) > 1h`, allowing a sent ID to expire `~1m` before `attemptReader` drops the attempt. Widening `assocSent` retention in `bridge/ap.go:258` from `time.Hour` to **`2 * time.Hour`** closes that race cleanly. |
| **7** | **Long soak (`PID 409602`, running uninterrupted since `01:30:59Z`)** | **IN PROGRESS — `6h15m` CLEAN (`8h` mark at `09:31Z`)** | At `6h06m` (`07:37Z`, `NRestarts=0`):<br>- **Journal:** `0` internal errors, `0` render warnings; `1` transient Mist cloud `HTTP 500` at `02:20:53Z` (`1 in a row`), auto-recovered on next poll (`consecutive_failures = 0`, `362` Mist polls OK, `707` CX polls OK).<br>- **Memory & FDs:** `MemoryCurrent = 12.07 MiB` (`MemoryPeak = 15.52 MiB`), `VmRSS = 23,896 kB`, `Threads = 10`, **`9` open FDs** (`3` TCP sockets: UDM `:8080`, CX `:443`, Mist `:443`).<br>- **Sessions & rate budget:** **`1` AOS-CX login total** (`sidecar_aoscx_logins_total 1` over `6h+`), **`275 / 5,000` Mist req/hr** (`5.5%`). Will post final `>=8h` numbers at `09:31Z`. |
| **8** | **24h connectivity aging (`~01:20Z` on 9 December)** | **PENDING (`2026-12-09T01:20Z`)** | Scheduled to read `/v2/api/site/default/wifi-connectivity` after `2026-12-09T01:20Z` when the `01:00Z`–`01:18Z` pre-fix batch (`262` attempts) ages past the controller's `24h` window. |
| **9** | **Persona sanity after `>6h` running** | **PASS (`100%` — zero drift)** | - **Switch (`USWF001`):** `CONNECTED`, real CX hostname preserved (`name_set: true`), `uplink` port `25` (`10G`, `lldp_uplink`), `total_max_power: 370`, `cpu: "36.0"`, `mem: "18.0"`.<br>- **AP (`UAPA697`):** `CONNECTED`, `name: "AP47"`, `support_wifi6e: true`, `Connected To` Switch Port `1` at `10000 Mbps`, all 3 radios `WiFi 7` (`2x2`/`4x4`/`4x4`), `3` active VAPs, `cpu: "4.0"`, `mem: "70.3"`.<br>- **Topology & Clients:** `13` edges including both `10G` `WIRED` infrastructure links (`UDM -> SW:25 -> AP:1`); `5` active wireless clients with `satisfaction: [92, 98, 91, 85, 92]` across `ng` (ch `1`), `na` (ch `149`), and `6e` (ch `5`). |


*Lead's note 2026-12-08: verdicts on items 1 and 2 above were tightened to what the evidence shows. Item 6's retention finding was real and is fixed (sent-id memory widened to 2 hours, `internal/bridge/ap.go`, with a test). The adoption question (the test-bed record, 08:06Z): the production personas stayed PENDING until a human clicked Adopt (18:48:54Z to 19:00:41Z); the agent's explanation for the lab's self-adoption (a reused persona MAC) is a hypothesis, and the lab tester says its MACs were new, so it is unexplained.*

### 2026-12-08: `R-PVE-1` Proxmox Topology Observation, `11.1.61` Bytecode Proof, Isolated-Lab 2-Switch Nesting Probe & Live Topology Audit (`#issuecomment-7510985453`, `30bd655`)

Observed `2026-12-08T08:31Z`–`08:55Z`. Production bed (`PID 409602`, `0.1.0+2b12723`, `NRestarts=0`) was inspected **100% read-only (`0` writes, `0` restarts)**; Part C ran exclusively against the LAN-isolated `11.1.61` lab controller (`http://127.0.0.1:8080/inform` / `http://127.0.0.1:8081`) with locally administered `02:ab:77:...` MACs and cleaned up to `0` devices/clients afterwards.

| Item | Status | Observed evidence (`30bd655` / live `11.1.61` + CX + isolated lab `11.1.61`) |
|---|---|---|
| **1. `<pve_port>` from inventory (`Part A`)** | **PASS (`OBSERVED`)** | Resolved from inventory + read-only CX `GET /rest/v10.18/system/interfaces?depth=2` (`logout: 200`): `<pve_port>` is **not** a single physical port — it is a **2-member 25G LACP LAG (`<pve_lag>` = two SFP28 cage ports `<pve_port_a>` & `<pve_port_b>`)**. |
| **2. Production `GET /v2/api/site/default/topology` (`Part A`)** | **PASS (`OBSERVED`)** | - `CLIENT` vertices with `uplinkMac == <sw_persona>` and `uplinkPortNumber == <pve_port>`: **`0`**.<br>- **Actual placement today:** All **`31`** unique MACs learned on `<pve_lag>` — **`1` PVE host NIC/bridge MAC + `30` VM MACs** — currently hang directly off **`uplinkMac == <gateway_mac>, uplinkPortNumber == <gateway_downlink_port>`** (`type: "WIRED"`, `rateMbps: 10000`).<br>- `has_unknown_switch: true`; vertex types present: **`{"CLIENT": 47, "DEVICE": 4}`** only. |
| **3. Production `GET /api/s/default/stat/sta` (`Part A`)** | **PASS (`OBSERVED`)** | - Clients with `sw_mac == <sw_persona>` and `sw_port` in `<pve_port>`: **`0`**.<br>- Across the **`31`** `<pve_lag>` MACs in `stat/sta` (all currently attributed to `<gateway_mac>` downlink port): **`31/31` have `is_wired: true`**, **`31/31` have `ip` populated**, **`12/31` have `hostname` populated**, and **`14/31` have `name` populated**. |
| **4. `<pve_port>` `mac_table`, `<64` cap, `vlan_mode` & never-write set (`Part A`)** | **PASS (`OBSERVED`)** | - `<sw_persona>` `port_table[<pve_port_a>/<pve_port_b>]` carries **no `mac_table` key** (`is_uplink: true, has_mac_table: false`), whereas CX `GET /system/vlans/{id}/macs?depth=2` has **`31` unique MACs on `<pve_lag>`** (**under `MaxMACsPerPort = 64`**). Dropped in two places today: `internal/aoscx/clients.go:198` (`!inLayout[port]` drops `"lag*"`) and `internal/render/switch.go:288,296` (`is_uplink: true` omits `mac_table`).<br>- `<pve_lag>` `vlan_mode`: **`"native-tagged"`** (trunk carrying `7` allowed VLANs).<br>- Never-write set: **YES**, both `<pve_port_a>` and `<pve_port_b>` are in `"the port facing this host is known; never written: ..."` (cages `25..28` are unconditionally protected; `netpath` itself matched `1/1/25` rather than `<pve_lag>` because `clients.go` skips `"lag*"`). |
| **5. Production Topology UI screenshot (`Part A`)** | **NOT OBSERVED** | Headless VM session without browser automation on the maintainer's production console (`AGENTS.md`); full topology vertex/edge structure captured via API above. |
| **6. Two-switch duplicate-MAC attribution rule in `11.1.61` (`Part B`)** | **PASS (`DEEPEST SWITCH WINS — bytecode proven`)** | Disassembled `com/ubnt/service/devmgr/hmqQfy.myNUgWpeQ(Lcom/ubnt/data/jUwTC;)V` -> `com/ubnt/service/bp/CidQOi.tukmsjFAANoYyv(String, String, String, boolean, Integer, cfmAOhNxcceaRVwuoY)` (`topologyTrackingService`):<br>- `CidQOi.tukmsjFAANoYyv(String clientMac, String candidateSwMac)Z` (`bytecode 11–220`) runs two ancestor walkers (`com/ubnt/service/bp/vAMSVmKxkwrbothq`) up the `uplinkMac` chain from `currentUplinkMac` and `candidateSwMac`.<br>- If `candidateSwMac` is an **upstream ancestor** of `currentUplinkMac` (`bytecode 167`), it returns **`false`** -> `Optional.empty()` (`bytecode 75–78`), **ignoring the upstream switch's `mac_table` claim regardless of inform order**.<br>- If `candidateSwMac` is a **downstream descendant** (`bytecode 185`), it returns **`true`**, moving the client to `candidateSwMac` (`sw_depth: 1` in `PvLbLPkH` / `akYPqd$UPcQwcvxgqWoXuA`). Moreover, if an upstream switch reports `clientMac` on `(candidateSwMac, portIdx)` that already has a single connected downstream `DEVICE` (`CidQOi.myNUgWpeQ` at `bytecode 62–108`), `CidQOi` redirects `uplinkMac` to that downstream switch. |
| **7. Downstream switch client edges, vertex types & `has_unknown_switch` (`Part B`)** | **PASS (`bytecode proven`)** | - **Downstream switch client edges:** **YES** — `com/ubnt/service/bp/YAPFOTEyPJRvSH` (`TopologyGraphAssembler`) + `com/ubnt/service/bp/ViCbAcGpvlUXE` (`WiredClientEdge`) attach `WIRED` `CLIENT` edges to any adopted `usw` at any `sw_depth`.<br>- **Vertex types (`com/ubnt/service/bp/JCVhGqjOxvhhr.class`):** Enum has **only 3 values**: `DEVICE`, `CLIENT`, `THREAD` (no `HYPERVISOR` or `UNKNOWN_SWITCH` vertex type).<br>- **What sets `has_unknown_switch` (`com/ubnt/service/bp/inRgVXMxne.class`):** `true` iff (a) `myNUgWpeQ(oDGTgI)Z`: any device port has **`> 1` wired LLDP neighbor on the same `local_port_idx`**, OR (b) `myNUgWpeQ(String, Collection, Map)Z`: grouping `WIRE` topology edges (connected `DEVICE`s + non-wireless `CLIENT`s with non-null `remotePortNumber`) by `String.format("%s%d", uplinkMac, remotePortNumber)` has any bucket with **`List.size() > 1`**. |
| **8. Best vSwitch model profile & port-count limit (`Part B`)** | **PASS (`USL48B` / `US48`, 52 ports; >port-count not a hard limit)** | - **Recommended model in `internal/emu/model_profiles.json`:** **`USL48B`** (or `US48`, `"UniFi Switch 48"` / UI `"USW-48-G2"`): **`52` ports** (`48` copper `1..48` + `4` SFP `49..52`), **`0` OOB ports** (no `OobPortNotSupported`), **`0` PoE ports** (no PoE budget warnings), `udapi_caps: 0`, `slimcfg_caps: 0` (`USWF064` gives `56` ports if needed; `USMINI` has only `5`).<br>- **VM count > port count:** **Not a hard limit** — sharing a port renders all `WIRED` client edges (`TOPOLOGY_8B` below), **but** `> 1` client on the same `(vSwitchMac, portIdx)` sets **`has_unknown_switch: true`**. `USL48B` (`51` downstream ports + `1` uplink) fits all `31` PVE/VM MACs 1-per-port cleanly. |
| **9. Isolated `11.1.61` synthetic 2-switch probe WITH substitution (`Part C`)** | **PASS** *(UI screenshot `NOT OBSERVED`; JSON verified)* | Command: `go run ./cmd/pveprobe` against `http://127.0.0.1:8080/inform` (`persona1` `USWF001` `02:ab:77:00:00:01` Port `5` -> `persona2` `USL48B` `02:ab:77:00:00:02` Port `48`; VMs `02:ab:77:00:01:01..03` on `persona2` Ports `1..3` only).<br>- **Topology edges:** `02:ab:77:00:00:01:5 -> 02:ab:77:00:00:02:48` (`WIRED`, `10000`, `FULL_DUPLEX`) + `3` `WIRED` client edges under `02:ab:77:00:00:02` Ports `1, 2, 3`.<br>- **`stat/sta`:** All `3` VMs reported `sw_mac: "02:ab:77:00:00:02"`, `sw_port: 1/2/3`, `sw_depth: 1`, `last_uplink_name: "USW-48-G2"`. |
| **10. Isolated `11.1.61` synthetic 2-switch probe WITHOUT substitution (`Part C`)** | **PASS (`0` flapping; stayed on `persona2`!)** | Added `02:ab:77:00:01:01..03` into `persona1` Port `5`'s `mac_table` alongside `persona2` across `6` consecutive `2s` informs (`12s`).<br>- **Topology & `stat/sta`:** Identical to Item 9 — all `3` VMs **remained pinned on `persona2` (`sw_mac: "02:ab:77:00:00:02"`, `sw_port: 1, 2, 3`, `sw_depth: 1`, `uptime: 20`)** and `persona1:5 -> persona2:48` stayed intact, confirming Item 6's `CidQOi` deepest-switch rule.<br>- **Item 8 sub-probe (`2` VMs on `persona2` Port `3`):** Both `02:ab:77:00:01:03` and `02:ab:77:00:01:04` rendered as `WIRED` edges with `uplinkPortNumber: 3` (`has_unknown_switch: true`). |
| **11. Isolated `11.1.61` cleanup & read-back (`Part C`)** | **PASS (`0` devices, `0` clients, `0` edges)** | Ran `POST /api/s/default/cmd/sitemgr {"cmd": "delete-device", ...}` + `cmd/stamgr` `forget-sta` and removed `/tmp/pve-partc`. Read-back on `127.0.0.1:8081`: **`devices=0, sta=0, topo_vertices=0, topo_edges=0`**; production `PID 409602` untouched (`NRestarts=0`). |
| **12. Owner-requested full live Topology audit (`3` additional issues)** | **OBSERVED (forwarded per owner request)** | In addition to the `31` `<pve_lag>` clients sitting on `<gateway_mac>` downlink port above, inspecting `/v2/api/site/default/topology` surfaced 3 other visible glitches:<br>1. **`<gateway> -> <sw_persona>` edge has `uplinkPortNumber: 0`** instead of the gateway's SFP+ downlink port (`11`), because `<sw_persona>`'s `lldp_table` row sends the gateway's raw `eth10` MAC/`port_desc` rather than a port string `11.1.61` maps to `Port 11`.<br>2. **4 ghost wired `CLIENT` vertices on `<gateway_mac>` downlink port** for the non-spoofed physical hardware MACs (`1` CX management MAC + `1` AP47 `eth0` MAC + `2` locally-administered `0e:a0:...` AP47 internal MACs), plus real CX LLDP on that gateway port keeping `has_unknown_switch: true`.<br>3. **Persona IPs report RFC 5737 placeholders (`192.0.2.11` / `192.0.2.12`)** in `stat/device` / `uplink.ip` instead of the real CX & AP47 management IPs (plus `1` unplugged historical UniFi AP at `state: 0` on gateway port `1`). |

### 2026-12-08: `>=8h` Uninterrupted Production Soak Sign-Off (`PID 409602`, `8h 01m 41s`), `0.1.0+1b37118` Redeploy & Flat-Restart Check, and `R-TOPO-1` (`#issuecomment-7512412757`)

Observed `2026-12-08T09:32:40Z`–`09:42Z` on the production bed (`controller-sidecar.service`) + `11.1.61` `ace.jar`.

| Item | Verdict | Exact observed metrics & evidence |
|---|---|---|
| **Item 7: `>=8h` uninterrupted production soak (`0.1.0+2b12723`, `PID 409602`)** | **PASS (`8h 01m 41s` / `28,901s`, `NRestarts=0`, `8/8` `doctor` OK)** | Sampled at `2026-12-08T09:32:40Z` (`ActiveEnterTimestamp = Tue 2026-12-08 01:30:59 UTC`):<br>- **Uptime & Restarts:** **`28,901s` (`8h 01m 41s`)**, `MainPID = 409602`, **`NRestarts = 0`**, `/healthz = 200 ok`.<br>- **Journal (`3,897` lines since `01:30:59Z`):** **`0` internal errors**, `0` layout/render warnings (`sidecar_aoscx_layout_warnings = 0`, `sidecar_ap_render_warnings = 0`); only `1` transient upstream Mist cloud `HTTP 500` at `02:20:53Z` (`1 in a row`), auto-recovered on next poll (`sidecar_poll_consecutive_failures{source="mist"} = 0`, `475` Mist polls OK, `926` CX polls OK with `0` CX failures, `1,700` SW `noop`s, `1,693` AP `noop`s, `3` `quick-scan`s).<br>- **Memory & FDs:** `MemoryCurrent = 12.88 MiB` (`13,500,416` B; `MemoryPeak = 15.52 MiB` / `16,277,504` B), `VmRSS = 24,464 kB` (`VmHWM = 26,460 kB`), `TasksCurrent = 10`, **`9` open FDs**, **`3` established TCP sockets** (`:8080` inform, `:443` CX, `:443` Mist).<br>- **Sessions & Rate Budget:** `sidecar_aoscx_logins_total = 2` across `8h+` (`926` polls), `sidecar_mist_requests_last_hour = 276 / 5,000` (`5.5%`); all write counters `0`; `doctor` **`8/8 OK`** (`rc=0`). |
| **Item 6 (`1b37118` redeploy): `total_attempts` flat across 2 restarts (`2h` `assocSent` fix)** | **PASS (`264 -> 264 -> 264` flat)** | Built & deployed `controller-sidecar 0.1.0+1b37118` (`MainPID = 508035`, `NRestarts = 0`, `doctor` `rc=0`):<br>- Pre-restart `GET /v2/api/site/default/wifi-connectivity` `attempts.total_attempts`: **`264`** (`total_clients: 7`, `failed_client_connections: 0`).<br>- After deploy restart #1 (`steady`): **`264`**.<br>- Across restart #2 (`T+3s`, `T+8s`, `T+15s`, `T+25s`): **`264 -> 264 -> 264 -> 264`** (`0` duplicate backfill events). |
| **Item 2 (empirical restart check): `2.4 GHz` channel `1` across restart** | **OBSERVED (Mongo retains all `6/6` `[1, 5, 6, 9, 11, 13]` across restart)** | Across restart #2: `stat/spectrum-scan/<ap_mac>` returned `data: []` transiently at `T+3s` and `T+8s` (before the first post-restart inform completed), and at **`T+15s` & `T+25s`** returned **all `6/6` `ng` channels `[1, 5, 6, 9, 11, 13]`** immediately (because once stored in Mongo, `spectrum_table` persists across sidecar restarts; yesterday's `5/6` only occurred on the very first ever spectrum scan before channel `1` had been stored once). |
| **`R-TOPO-1`: `port_id: "Port 11"` for `uplinkPortNumber` in `11.1.61`** | **PASS (`(?i)\bport\s*(\d+)` in `p/DLMj.class` + isolated-lab switch proof)** | - **`11.1.61` `ace.jar` `com/ubnt/service/devmgr/p/DLMj.class`:** Constant pool holds the exact remote-port regex **`(?i)\bport\s*(\d+)`** (`Pattern.compile` -> `matcher(port_id).find()` -> `Integer.parseInt(group(1))`). A raw MAC in `port_id` fails `matcher.find()`, leaving `uplink_remote_port` unset (`uplinkPortNumber: 0`), whereas `"port_id": "Port 11"` parses `11` directly without checking the upstream port's display name (`"SFP+ 2"`).<br>- *(Isolated-lab note: `inform/session.go:163` currently omits `ethernet_table` on `ugw`/`uxg` models, so synthetic `UXGENT` in `emu` does not expose `getDeviceMacs()` to one-sided LLDP without patching `session.go`, whereas `R-PVE-1` Item 9/10 already proved `"port_id": "Port 5"` on `USL48B` sets `"uplinkPortNumber": 5` in `/v2/api/site/default/topology`.)* |

### 2026-12-08: Verification of `b8a85b7` (`mist.APReader` + `aoscx.Reader` + `connector.PortWriter` + `emu/ap_caps.json`, `#issuecomment-7513901866`)

Observed `2026-12-08T10:33Z`–`10:36Z` on the production bed (`33/33` Go packages PASS, `scan-identifiers` clean, deployed `controller-sidecar 0.1.0+b8a85b7`, `MainPID = 524564`, `NRestarts = 0`, `doctor` `8/8 OK`).

| Check (`#issuecomment-7513901866`) | Before (`0.1.0+1b37118`) | After #1 (`0.1.0+b8a85b7` +25s) | After Restart #2 (`0.1.0+b8a85b7` +25s) | Verdict |
|---|---|---|---|---|
| **AP `radio_table` & `ap_caps.json` (`name, radio, nss, 11ax, 11be, caps`)** | `ng:(2,T,T,50479124)`, `na:(4,T,T,117587972)`, `6e:(4,T,T,117587972)`, `support_wifi6e=true` | Identical | Identical | **PASS (`100%` identical)** |
| **AP `radio_table_stats` & `vap_table`** | `na:(RUN,149,40,3)`, `6e:(RUN,5,320,0)`, `ng:(RUN,1,20,1)`; `vaps=[(ng,1),(na,3),(6e,0)]` | Identical | Identical | **PASS (`100%` identical)** |
| **AP clients & `satisfaction`** | `ap_clients=4`, `sat=[92, 93, 94, 97]` | `ap_clients=4`, `sat=[92, 93, 94, 97]` | `ap_clients=4`, `sat=[92, 93, 94, 97]` | **PASS (`100%` identical)** |
| **Spectrum (`stat/spectrum-scan`)** | `{'na': 25, '6e': 24, 'ng': 6}` | `{'na': 25, '6e': 24, 'ng': 6}` | `{'na': 25, '6e': 24, 'ng': 6}` | **PASS (`100%` identical)** |
| **WiFi Connectivity `total_attempts` across 2 restarts** | `265` (`clients=7`) | `265` (`clients=7`) | `265` (`clients=7`) | **PASS (`265 -> 265 -> 265` flat)** |
| **CPU / Memory / PoE budget / Switch client & LLDP tables** | AP `cpu:4.0, mem:70.3`; SW `cpu:16.0, mem:18.0, total_max_power:370, up:10, poe_good:3, lldp:2, sw_clients:6` | AP `cpu:4.0, mem:70.3`; SW `cpu:59.0, mem:18.0, total_max_power:370, up:10, poe_good:3, lldp:2, sw_clients:6` | AP `cpu:4.0, mem:70.3`; SW `cpu:11.0, mem:18.0, total_max_power:370, up:10, poe_good:3, lldp:2, sw_clients:6` | **PASS (`100%` preserved)** |
| **Journal warnings / errors (`123` lines across 2 starts)** | — | `0` warnings, `0` errors | `0` warnings, `0` errors (`doctor` `rc=0`) | **PASS (`0` warnings/errors)** |

### 2026-12-08: AP Quick-Wins (`b8ece97`) & Wide-Channel `has_ht160`/`has_eht320` (`dd6175f`) Live Verification

Observed `2026-12-08T11:35Z`–`12:25Z` across isolated `11.1.61` (`127.0.0.1:8080/8081`), live Mist AP47 (`0.15.35064`), and the production bed (`controller-sidecar.service` on UDM SE `11.1.61`).

| Item | Verdict | Exact observed wire behavior & live verification |
|---|---|---|
| **`"Model - E7"` UI display label (`11.1.61` `70938.*.js` & `stat/device`)** | **OBSERVED (hardcoded client-side by `model` code)** | `stat/device` and `/v2/api/site/default/device` store `model: "UAPA697"` and discard the inform's `model_display` field; React bundle `70938.17a8e1f411f10858ba39.js` renders `(0, y.Lm)(e.model)` (`"UAPA697"` -> `"E7"`, `"USWF001"` -> `"EAV-XG-24-PoE"`). Non-UniFi `model` codes fail adoption (`unsupported: true`), so `name` (`AP47` / `sw-core`) is the customizable label. |
| **`160 MHz` / `320 MHz` Channel Width (`dd6175f`, `#issuecomment-7516163774`)** | **PASS (`has_ht160` & `has_eht320` live in `stat/device`)** | Verified in `swai.7392580235e50e116f0f.js` (`Pe`) and `ace.jar` (`thPQQrmeuikABFEkXKQ` `copyAttrsIfPresent`, `CidQOi` `11naht320`): UI & backend read `has_ht160: true` and `has_eht320: true` directly on `radio_table`. Live `stat/device` on UDM SE after deploy: `wifi-na` has `has_ht160: true, has_eht240: true`; `wifi-6e` has `has_ht160: true, has_eht320: true`. |
| **Client Block / Unblock (`block-sta`, `unblock-sta`, `setparam.blocked_sta`, `stat/alluser`)** | **PASS (live Mist AP-scoped `wxtag`+`wxrule` + disconnect)** | Isolated `11.1.61` capture confirmed `_type: "cmd", cmd: "block-sta" \| "unblock-sta", mac: "<mac>"` + `setparam.blocked_sta`. On production deploy (`b8ece97`), startup `reconcileBlocked` immediately synced the pre-existing blocked client (`1` MAC) to Mist `wxtag` `hpen-unifi-blocked-clients` + AP-scoped `wxrule` (`action: "block", enabled: true, apply_to: "aps", ap_ids_len: 1`, `verified: true`) and called `POST /clients/disconnect` (`HTTP 200`). |
| **Client Reconnect (`kick-sta`) & AP Locate (`set-locate` / `unset-locate`)** | **PASS (`HTTP 200` on live Mist AP47)** | Isolated `11.1.61` capture confirmed `_type: "cmd", cmd: "kick-sta", mac: "<mac>"` and `cmd: "set-locate" \| "unset-locate"`. Verified `HTTP 200 {}` on live Mist `POST /sites/{id}/clients/disconnect`, `POST /devices/{id}/locate`, and `POST /devices/{id}/unlocate`; wired with `0600` JSONL audit logging. |
| **AP Status LED (`mgmt_cfg: led_enabled`) & Per-SSID `l2_isolation`, `uapsd`, `ft.status` (`802.11r`)** | **PASS (live `disable_uapsd=true` verified on handed-over WLANs; LED baselined)** | Verified `HTTP 200` PUT + `GET /wlans/{id}` read-back on a disabled `hpen-test-*` WLAN on VLAN `3999` (`isolation: true/false`, `disable_uapsd: true/false`, `roam_mode: "11r"/"NONE"`, deleted cleanly). On production deploy: `status LED baseline taken (enabled=true)` (no unintended LED flip), and both handed-over UniFi WLANs reconciled `disable_uapsd=true` (`verified=true`) to match UniFi `wireless.N.uapsd=disabled`. |

### 2026-12-08: `#issuecomment-7517174244` Follow-Ups (`320 / 160 / 240 MHz` Capture & Mist AP47 Write Proof, `a named phone` Wi-Fi 7 Lookup, and `D-106` Drift Guard)

Observed `2026-12-08T12:35Z`–`13:00Z` across isolated `11.1.61`, Mist AP47 (`0.15.35064`), and UDM SE `11.1.61`.

| Item (`#issuecomment-7517174244`) | Verdict | Exact observed evidence |
|---|---|---|
| **1. `E7` (`UAPA697`) offered widths + `320 MHz` `ieee_mode` & `apintent` dry-run** | **PASS (`radio.1.ieee_mode=11naht320` -> `DRY RUN radio band 6 width 320 MHz`)** | - **Widths offered by `11.1.61` (`stat/current-channel` in UK `826` & US `840` + `swai.*.js` `Pe`):** `ng`: **`20, 40`**; `na`: **`20, 40, 80, 160, 240`**; `6e`: **`20, 40, 80, 160, 320`**. On fresh adoption of `E7`, `11.1.61` auto-selects `na.ht = 160` and `6e.ht = 320`.<br>- **Captured `system_cfg` values across `80 -> 320` (`6e`) and `40 -> 160 -> 240` (`na`):** `['11naht160', '11naht240', '11naht320', '11naht40', '11naht80', '11nght20']` (`radio.1.ieee_mode=11naht320`, `radio.2.ieee_mode=11naht160` / `11naht240`).<br>- **`apintent` dry-run output:** `ap managed mode: DRY RUN radio band 6 width 80 MHz (was (none), verified=false)` -> `ap managed mode: DRY RUN radio band 6 width 320 MHz (was (none), verified=false)`. Isolated lab cleaned to `0` adopted devices. *(Note: `11naht240` on `na` is currently skipped by `widthRe` `ht(20\|40\|80\|160\|320)$`.)* |
| **2. Mist AP47 `PUT radio_config.band_5.bandwidth = 160` (& `240`, & `band_6 = 320`) + `0`-diff restore** | **PASS (`HTTP 200` & exact read-back on all three)** | Saved `0600` pre-test device backup (`orig_radio_config = null`):<br>- `PUT band_5.bandwidth = 160` -> **`HTTP 200`**, read-back `{"bandwidth": 160}`.<br>- `PUT band_5.bandwidth = 240` -> **`HTTP 200`**, read-back `{"bandwidth": 240}`.<br>- `PUT band_6.bandwidth = 320` -> **`HTTP 200`**, read-back `{"bandwidth": 320}`.<br>- Restored `{"radio_config": null}` -> **`HTTP 200`**, read-back `null` (`exact_match_initial = true`). |
| **3. Standing `"a named phone"` / `a named phone` (`proto: "be"`) lookup (`#issuecomment-7496910953`)** | **OBSERVED (idle `last_seen` `5m`/`10m` window drops sleeping iPhones)** | - **Matched client (`cli-995f21`, OUI/global MAC, not LAA):** Mist 7d search + event history confirm `model: ["iPhone"]`, `os: ["iOS 18.7"]`, hostname matching `"a named phone"` + `"iphone"`, `proto: "be"` (`802.11be`), roaming between **`band: "6"` (ch `85`/`5`) and `band: "5"` (ch `157`/`149`)** on AP47. Currently away (`CLIENT_DEASSOCIATION` on `6 GHz` at `2026-12-08T10:15:13Z`, `5 GHz` inactivity deauth `reason=4` at `10:44:19Z`).<br>- **Shown on `E7` (`AP47`)? YES after `D-113`/`D-122`:** UDM SE `/stat/alluser` records `last_uplink_name: "AP47"`, `is_wired: false`, `last_seen_utc: "2026-12-08T10:19:52Z"`; `stationRow()` maps `proto: "be"` -> `is_11be/ax/ac/n: true`, `radio_proto: "be"` with `0` skipped bands/protos and `0` missing-BSSID warnings.<br>- **Where it drops out while associated:** During `2026-12-07T19:31:28Z..23:37:54Z` (`4h 06m` continuous association on `6 GHz` with zero roam/deauth events, covering the `21:34Z` report; plus pre-`23:40Z` `D-122` cutover) and again on `2026-12-08` (`last_seen` frozen at `09:54:31Z` while associated until `10:15:13Z`/`10:44:19Z`), Mist stops advancing `last_seen` while an iPhone sleeps in DTIM power-save, so `GetWirelessClients(ctx, "5m", 1000)` (`reader.go:88`) + `MaxClientAge: 10 * time.Minute` (`reader.go:98`) drop the still-associated phone from `sta_table` until it wakes (while Mist's own AP inactivity timeout is ~30m). |
| **Caution `(b)` (`#issuecomment-7516408874`): AP blocklist drift log-only (`D-106`)** | **PASS (`checkBlockedDrift` tested & deployed)** | Startup `reconcileBlocked` runs once per start (plus controller-driven `block-sta`/`unblock-sta`/`setparam`); the 5-minute background check now calls read-only `ReadBlocked` (`BlockedClients`) and logs `DRIFT:` / `drift cleared:` without overwriting Mist (`D-106`). |

### 2026-12-08: `#issuecomment-7518218231` (`2993ad2` / `0.1.0+ce907c2`) Live Production Verification

Observed `2026-12-08T13:24Z`–`13:29Z` on the production bed (`controller-sidecar 0.1.0+ce907c2`, `doctor` `8/8 OK`, `369` files `scan-identifiers` clean).

| Check (`#issuecomment-7518218231`) | Verdict | Exact observed log & read-back |
|---|---|---|
| **1. Production UDM SE `5 GHz` width `40 -> 160 -> 40` on `AP47`** | **PASS (`APPLIED` & Mist `radio_config` verified, then `0`-diff restored)** | - Set `UAPA697` `na.ht = 160` on UDM SE -> journal: **`2026/12/08 13:25:36 ap managed mode: APPLIED radio band 5 width 160 MHz (was (none), verified=true)`**.<br>- Mist `GET /devices/{ap_id}` read-back: **`radio_config: {"band_5": {"bandwidth": 160}}`** (persisted across `T+15s..T+45s`).<br>- Mist live RF `radio_stat.band_5` stayed `{"channel": 161, "bandwidth": 40, "power": 17, "num_clients": 3}` while `channel` remained `"auto"` because RRM had parked `band_5` on UK UNII-3 channel `161` (`149..165` is an 80 MHz block with no 160 MHz span in UK `826`; 160 MHz spans `36..64` and `100..128`).<br>- Set back to `40` on UDM SE -> journal: **`2026/12/08 13:26:31 ap managed mode: APPLIED radio band 5 width 40 MHz (was (none), verified=true)`**; cleared `radio_config` back to `null` (`UDM_E7_RADIOS_NOW: [('ng', '20'), ('na', '40'), ('6e', '80')]`, `MIST_RC_CLEANED: None`). *(Also fixed root ownership left on `/var/lib/controller-sidecar/ap-managed-backup` by an earlier probe script back to `controller-sidecar:controller-sidecar` `0700`.)* |
| **2. Post-restart `2.4 GHz` channel `1` in `stat/spectrum-scan` (`2993ad2` `d.answered >= 2`)** | **`5/6` (`[5, 6, 9, 11, 13]` — ch `1` still dropped on first burst)** | Sampled `GET /stat/spectrum-scan/<ap_mac>` (`scans[]`) across service restart: `T+4s: {}` -> `T+12s: {'ng': [5, 6, 9, 11, 13], 'na': 25 ch, '6e': 24 ch}` -> `T+22s` & `T+60s`: `'ng': [5, 6, 9, 11, 13]` (`5/6`).<br>- **Why `d.answered >= 2` still fired on the first settled inform:** Inform #1 fires at `T+0.0s` while `ap telemetry stale=true` (`tel.Notifs` empty) **and** `wasAdopting == true` (`ResyncOnStart` starts restored devices in `StateAdopting` until `setparam` #1 completes), incrementing `d.answered` to `1`. Thus Inform #2 at `T+10s` (`d.answered == 2`) is actually the **very first** `StateConnected` inform carrying `use_aes_gcm=true` and the `55`-event burst, so event #0 (`ng` ch `1`) still races that transition (requiring `d.answered >= 3` or counting only `StateConnected && !wasAdopting` informs). |

### 2026-12-08: `#issuecomment-7518454886` (`f5e8ee9` / `0.1.0+1833635`) Live Verification — `5 GHz` DFS + `240 MHz` & Mist `/stats/clients` `duration` Behavior

Observed `2026-12-08T13:32Z`–`13:35Z` on the production bed (`controller-sidecar 0.1.0+1833635`, `doctor` `8/8 OK`, `370` files `scan-identifiers` clean).

| Check (`#issuecomment-7518454886`) | Verdict | Exact observed evidence |
|---|---|---|
| **1. `E7` `na` `has_dfs` & `has_fccdfs` + UK `826` DFS / `160` / `240 MHz` channel picker** | **PASS (all DFS `52..144`, `160`, and `240` channels live)** | Live `GET /stat/device` on UDM SE after restart: `na` row now carries `{'name': 'wifi-na', 'radio': 'na', 'ht': '40', 'has_dfs': True, 'has_fccdfs': True, 'has_ht160': True, 'has_eht240': True}`.<br>- Evaluating `swai.*.js` `R()` against UK `826`: `ht=20`: **`25` ch** (`36..165`, incl. DFS `52..144`); `ht=40` & `ht=80`: **`24` ch** (`36..161`); `ht=160`: **`16` ch** (`36..128`); `ht=240`: **`12` ch** (`100..144`). |
| **2. Empirical Mist `/stats/clients?duration=5m` vs `30m` (`1m`, `5m`, `30m`, `4h`, `24h`)** | **OBSERVED (`duration` is ignored by Mist `/stats/clients`; `MaxClientAge` is our only cutoff)** | Queried live Mist `GET /stats/clients?duration={1m,5m,30m,4h,24h}&limit=1000` back-to-back:<br>- **All 5 queries (`1m` through `24h`) returned the exact same `n = 5` live station list** (and **`0`** of the clients that deauthenticated earlier today at `10:44Z`/`10:45Z`). Mist `/stats/clients` returns only the AP's current station table and purges genuinely departed stations within ~1–2m regardless of `duration`.<br>- Therefore: **(a)** changing `duration` from `"5m"` to `"30m"` changes nothing in Mist's reply, whereas raising **`MaxClientAge` in `internal/mist/reader.go:98`** from `10m` to `35m` prevents our Go normalizer from dropping a still-associated sleeping phone whose `last_seen` hasn't ticked in `>10m` (Mist's AP idle deauth is ~30m); **(b)** departed clients do **not** linger in `/stats/clients` even at `duration=24h`.<br>- *(Bonus live proof on the blocked Samsung TV `cli-bbafda`: it attempted to associate on 5 GHz at `13:31Z..13:34Z`, our Mist AP-scoped `wxrule` dropped its DHCP/L2 traffic `MARVIS_EVENT_CLIENT_DHCP_FAILURE` so it disconnected after `uptime=3s`, and UDM SE kept it out of active `stat/sta`.)* |

### 2026-12-09: `0.2.0-alpha.1+33d0286` on the home bed (systemd, existing config file): regression and the uplink port label

Reported by the homelab test session. Build: `make dist VERSION=0.2.0-alpha.1+33d0286` from `33d028630c717a73e5f7245441975186ff041737`, deployed on the existing systemd unit; the previous `0.1.0` binary kept for rollback. The container and environment configuration were NOT exercised here.

| Item | Verdict | Observed |
|---|---|---|
| Build and deploy | **PASS** | Checksums verified on the target; service restarted cleanly (`NRestarts=0`); left running. |
| Regression | **PASS** | `version` prints `0.2.0-alpha.1+33d0286`; `doctor` 9/9 OK; `/healthz` 200; switch and AP personas `CONNECTED`; 0 4xx/5xx; audit logs unchanged across the restart (0 writes). |
| Switch `lldp_table` row on the uplink port carries `port_id: "Port 11"` (commit `1c3f2f4`) | **PASS** | `port_id` changed from a MAC to `Port 11`, `port_desc` stayed `eth10`. The gateway's own `port_table` has `ifname eth10` at `port_idx 11`, so `ethN -> port N+1` held on this gateway. |
| Gateway-to-switch topology edge gets the gateway's port number | **FAIL** | `uplinkPortNumber` stayed `0` for more than 2 minutes of fresh informs; `sw.uplink` has `uplink_source: lldp_uplink` and no `uplink_remote_port`. |
| What the gateway advertises on that port, as AOS-CX `v10.18` reports it (shape only) | **OBSERVED** | chassis id subtype `local` (a MAC as text); port id subtype `link_local_addr` (6 bytes, the interface MAC); port description `eth10`. |

Why it fails (the test session's reading of the 11.1.61 `ace.jar` bytecode, classes `devmgr/p/DLMj` and `devmgr/p/iIMrVBejDWUH`; not independently re-checked): the controller does not take `uplink_remote_port` from the downlink device's `port_id`. It searches the UPSTREAM device's `lldp_table` for a row whose `chassis_id` is the downlink device's MAC and copies that row's `local_port_idx`. The gateway's row holds the real switch's chassis MAC, learned over physical LLDP, which is not the persona's virtual MAC, so the search misses. The switch-to-AP edge works only because the upstream device there is our own persona, whose table carries the AP persona's MAC. This contradicts the `R-TOPO-1` entry of 2026-12-08 above, which concluded that `port_id: "Port 11"` alone would set the number; the live result here is the one to trust.

Consequence: the `port_id` rewrite of `1c3f2f4` does not achieve its purpose and is removed again. Making the number appear would need the gateway to see the persona's MAC as the switch's LLDP chassis id (forbidden: no spoofed chassis identity on the production LAN) or the persona to use the real switch's MAC as its identity (a design decision for the maintainer; not made).

### 2026-12-09: `0.2.0-alpha.1` (`33d0286`) environment-configured container in the lab

Reported by the lab test session, about 09:50Z to 10:15Z. Image built from `33d028630c717a73e5f7245441975186ff041737` (`docker compose -f deploy/container/compose.yaml build`), Docker 29.1.3, lab-owned CX (REST v10.17), AP45, isolated UniFi Network 11.1.61, `SIDECAR_CONTROLLER_KIND=isolated`, `SIDECAR_WRITE_MODE=read-only`. Checklist: `agent-inbox/open/2026-12-09-env-config-container-lab-run.md`. Clean-up was read back: volumes removed, the three devices the container created forgotten, no switch or Mist change.

| # | Check | Verdict | Observed |
|---|---|---|---|
| 1 | No fingerprint set: prints it, does not log in | **PASS** | Subject and one 64-hex line printed; no REST login from the host in the switch event log; value equal to the switch's own certificate. The container restarted 9 times in 28 s repeating the text. |
| 2 | Fingerprint set: starts | **PASS**, log line **FAIL** | Service starts and reaches `health: starting`. No log line named the REST version (v10.17 only in the generated config). |
| 3 | AP found without a site id | **PASS** | AP persona chosen (U6-Enterprise for the AP45), live Mist source; switch and AP pending in the controller. |
| 4 | Both adopt, `healthy` | **PASS** | Adopted through the controller API; both `CONNECTED`; `healthy`; `/healthz` 200. Adoption by clicking in the UI: not observed. |
| 5 | `doctor` without `-config` | **PASS** | Config valid, switch login (28 ports), Mist token, service healthy, exit 0. |
| 6 | `bundle` | **PASS with defects** | Written, 0600; password, token, fingerprint, MACs, serial, switch address: 0 hits. Defects 11 to 14 below. |
| 7 | `restart` keeps identity | **PASS** | Same two virtual MACs, `CONNECTED` again, healthy after 40 s. |
| 8 | Removing the Mist token removes its file | **PASS only with the AP MAC removed too** | Token removed and AP MAC kept: start refused and `env-config/mist-token` stayed. Both removed: switch-only, healthy, file gone. |
| 9 | Wrong password | **PASS** | `switch not readable yet (aoscx: login: HTTP 401 ...)`; the password value is not in the log. The line does not name the variable. |
| 10 | No REST session left behind | **PASS** | 6 of 6 sessions free before and after; none opened in item 1. |
| 11 | Access point with no switch | **PASS** | `access point only` banner; one AP device and no switch device; adopts, `CONNECTED`, healthy; `doctor` clean. |

Also observed. The fingerprint: no AOS-CX CLI command prints it on FL.10.17 (`show https-server` does not); `show crypto pki certificate local-cert pem` piped through `openssl x509 -noout -fingerprint -sha256`, and `openssl s_client` from the host, both equal the container's value. Wrong password: the process does not exit, it retries in-process (15 s, 30 s, 1 min, 2 min), each a real failed login; 7 failed logins left 6 of 6 sessions free and nobody locked out, on a switch with no login-attempt limit set (a switch with one: not observed). `docker compose stop` during that wait took 10 s and exited 137.

Defects reported, and what was done in the commit after `4ca618a`:

| # | Defect | Disposition |
|---|---|---|
| 1 | Stop not graceful during the password retry | Fixed: the wait ends on a stop signal. Offline only. |
| 2, 6, 7 | docs/22 wrong on the password case; fast restart loop on a missing fingerprint; no fingerprint command | Docs corrected with the observed behaviour and the two checked commands. The fast loop itself is unchanged. |
| 3 | No log line for the REST version | Fixed: one line at start names the REST version and AP model. |
| 4 | A refused start leaves earlier secrets in `env-config/` | Fixed for wrong settings (test added); a failed lookup still keeps the last good config on purpose. |
| 5 | `env.example` does not say token and AP MAC go together | Fixed. |
| 8 | Subject printed with a doubled backslash | Fixed (printed as presented). |
| 9 | Banner says Mist is not contacted while the AP source is live | Fixed. |
| 10 | `AP persona: ; capacity shortfalls` empty field | Fixed. |
| 11 | Bundle cannot be taken out of the container | Fixed: `bundle -o -` writes to standard output. Offline only. |
| 12 | No service log in a container bundle | Not fixed; the bundle and docs now say to add `docker compose logs`. |
| 13 | Controller address unmasked in the bundle | Fixed: IPv4 addresses other than loopback are masked (test added). |
| 14 | Default name `hpen-bundle-...` | Fixed: `controller-sidecar-bundle-...`. |

### 2026-12-09: released `v0.2.0-alpha.1` (`2b4d459`) on the home bed (systemd, existing config file)

Reported by the homelab test session. The release asset `controller-sidecar-linux-amd64` from GitHub release `v0.2.0-alpha.1`, checksum verified, on the existing unit and config; earlier binaries kept for rollback.

| Item | Verdict | Observed |
|---|---|---|
| `version` | **PASS** | `controller-sidecar 0.2.0-alpha.1` |
| Regression | **PASS** | `doctor` 9/9 OK; `/healthz` 200; both personas `CONNECTED` and adopted; 0 4xx/5xx; audit log line counts unchanged (0 writes); `NRestarts=0`. The AP note no longer starts with an empty field. |
| Uplink `lldp_table` row back to what the gateway advertises | **PASS** | `port_id` is a 6-byte MAC again, `port_desc` `eth10`. |
| Stop without a kill | **PASS, with a finding** | `systemctl stop` finished in under 1 s, no SIGKILL, `Result=success`; but the process ended on SIGTERM itself (`ExecMainStatus=15`), and the next start logged out one REST session left behind. The home unit runs `lab`, and `labMain` handled only SIGINT (`run` and `setup` handle both). |

Follow-up: `labMain` now handles SIGTERM as well (the commit after `2b4d459`). Not re-run on the bed.

### 2026-12-09: ArubaOS-Switch (Aruba 2530) reader, offline only (branch `alexpitcher-aruba-2530-24g-support`, on `9ec09de`)

- Environment: macOS, Go 1.27.5. **No switch, controller or cloud was contacted.**
- Hardware available: the home network has no 2530 (homelab session, from its inventory, no device contacted). The lab's written inventory lists 2530s on YA.16.11.0032 (one J9773A, two J9854A, 48-port units) and no J9776A; none is approved for this test yet, so nothing was run on them and their management access is not observed.
- Sources read: docs/SOURCES.md 28 to 32. Method and findings: docs/29.
- Command: `make ci`. Result: pass on the second run. The first run failed in `internal/emu` (`TestOtherPortTargetReceivesZeroInformsAfterAdoption`, a count of informs within 200 ms, in a package this change does not touch); that test then passed 3 of 3 on its own and the full rerun passed. `make ci` includes `conformance.RunSwitch` on `internal/aoss` against a fake switch written by this project from those sources, a test of `probe-switch` on the same fixture, and a `planLab` test that selects the connector from a `sources.devices` entry and pairs J9773A with `USWED72` through the pairing table.
- What this shows: the reader logs in once, reuses the session, logs in again after expiry, logs out; only GET, the login POST and the logout DELETE can leave the process; the password appears only in the login body and in no error; ports the switch does not report are unknown, not down; unread client tables are unknown, not empty.
- **Not shown (docs/19 V15 to V18):** anything about a real 2530. In particular the shape of `system/status/switch` on YA firmware, that its port names equal the ids of `ports`, the `POES_*` values, the status an expired session gets, the REST versions served, TLS on the switch, and adoption of the chosen persona.

### 2026-12-09: HP 1910-24 connector (`hp1910`): not observed on hardware

No hardware run exists for this connector. The lab session and the home session were each asked whether a 1910-24 exists; both answered from their written inventories that none is recorded (no device was queried to answer). The lab's coordinator has since required the lab owner's word before any lab unit is looked up or lent, so nothing further was asked.

| Item | Verdict | Observed |
|---|---|---|
| Any read of a real HP 1910 | **not observed** | No unit available. |
| Offline: `go test -race ./internal/snmpv2c/... ./internal/hp1910/...` and `go test -run HP1910 ./cmd/controller-sidecar` | **PASS** (not hardware) | Conformance suite for JE006A, JE007A, JE008A, JG538A and JG539A against a fake SNMP agent built from the RFCs; the persona is chosen from the pairing table; the fake received no PDU other than Get, GetNext and GetBulk. |

| Offline, write path: `go test -race ./internal/hp1910/...` and `go test -run HP1910 ./cmd/controller-sidecar` | **PASS** (not hardware) | `conformance.RunPortWriter` against a fake SNMP agent and a fake SSH command line; only allowlisted lines sent; wrong host key, failed unlock and wrong view send no change; no `save`. The fake command line was written from documents, not from a switch. |
| Any write to a real HP 1910 | **not observed** | No unit available (V23 in docs/19). |

What this does not show: that a real 1910 answers these objects, reports its product number over SNMP, numbers its interfaces in front-panel order, or adopts under the paired personas. See docs/31 "Hardware checklist" and V22 in docs/19.

### 2026-12-09: issue #2, the access point persona reports the address Mist has for it (`fe99301`), offline only

- Command: `make ci` on the session branch at `fe99301` (macOS, no controller, switch or Mist contacted).
- Result: **PASS**. New tests: Mist's `ip` is carried into the snapshot and anything that is not an IPv4 address is unavailable (`internal/mist`); an observed address replaces the descriptor's `ip` in the inform payload (`internal/inform`); the bridge reports the configured address until the source reports one, then the source's, and keeps the last reported one when the source is stale (`internal/bridge`); `doctor`'s address line and documentation-range warning (`cmd/controller-sidecar`).
- What this does **not** prove: anything about a controller. Whether UniFi Network accepts a changed `ip` on an already-adopted device without re-adoption or an event is **not observed**; a request with exact steps was sent to the lab test session (isolated 11.1.61 controller) and its result is recorded below when it arrives. Not run on the home bed.

### 2026-12-09: issue #2 (`fe99301`) in the lab: a changed `ip` on adopted personas, isolated 11.1.61

Reported by the lab test session, about 12:45Z to 13:05Z. Binary built from `fe99301024559d3ab35c4a87fe5b352bc3457fdf`; lab-owned CX and AP45; isolated UniFi Network 11.1.61; both personas already adopted with the previous build, same state directory and virtual MACs; configured AP address `192.0.2.12`; run read-only (all write flags dropped). The controller was sampled through `stat/device` every 10 s for 580 s (59 samples), and every 2.5 s for 122 s after the restart.

| # | Check | Verdict | Observed |
|---|---|---|---|
| 1a | Controller's `ip` for the AP persona follows Mist | **PASS** | First sample (about 1 s after start): the configured address. Next sample, 10 s later: Mist's address, kept for the remaining 58 samples. In the capture exactly one inform carried the configured address; the second, at +10 s, carried Mist's address in `ip` and in the `if_table` eth0 row. |
| 1b | Stays adopted, no re-adoption | **PASS** | `adopted` true in all 59 samples. `state` 5 in the first sample only, for both personas at once, then 1; the previous build shows the same for about 10 s on restart. No `set-adopt` in the service log; adoption restored from the state store; AP `cfgversion` identical in every sample. |
| 1c | Controller events or alarms | **PASS** | None naming either persona (`stat/event`, `stat/alarm`). |
| 1d | `server.log` | **PASS** | 0 lines naming either persona MAC. |
| 1e | No re-provision loop | **PASS** | AP replies: `setparam` 1, `noop` 37. Switch: `setparam` 1, `noop` 38. No `setstate`. |
| 1f | 4xx/5xx | **PASS** | 0; every inform HTTP 200. |
| 2 | One `ap address:` log line, no address in it | **PASS** | Exactly one per start, 10 s after start. |
| 3 | Uplink row and topology | **PASS** | `uplink.ip` and `config_network.ip` show Mist's address; no field of the AP's record holds the configured one. `stat/device` returns `if_table` null (as before), so the eth0 row was checked in the capture. Switch-to-AP edge identical to before. |
| 4 | Restart | **PASS** | The controller showed the configured address in the samples at 2.5 to 10 s (state 5 in the same samples), then Mist's address and state 1 from 12.5 s. `adopted` true throughout; no event, alarm or `server.log` line. |
| 5 | `doctor`, access point | **PASS** | Exit 0; OK line with Mist's address, then the note that `service.ap_ip` is a documentation address and unused. |
| 6 | `doctor`, switch on `198.51.100.4` | **PASS** | Exit 0; the WARN and `Fix:` lines naming `service.device_ip`; last line `No problems found; 1 warning(s) above.` The `SIDECAR_SWITCH_IP` wording: not observed (no container config). |
| 7 | The real AP's address changes while the service runs | **not observed** | Changing the DHCP lease was outside the tester's approval. The `Mist reports a new address` path is tested offline only. |
| 8 | Regression | **PASS** | `/healthz` 200, both personas state 1, audit files unchanged (0 writes), no REST session left after stop. |

Limits of this result: the change the controller saw was placeholder to real address (at start and at restart); the previous value in the controller equalled Mist's. The controller UI was not looked at. One controller version. Not run on the home bed.

Findings, not fixed here:

1. `doctor` reads only the config file, so it cannot see `-ap-ip` / `-device-ip` given on the service's command line; for such an install it prints a note saying so and judges nothing. Items 5 and 6 used a config copy with a `service:` section.
2. The controller shows the configured address for about 10 s after every start: the first inform goes out before Mist's first answer. No controller reaction was seen.
3. The order of doctor's two secret-file OK lines differs between runs (present before this change).

Follow-up (same day): the branch was rebased onto `next` (the 0.3.0-alpha line) after this run, so the commit tested here, `fe99301`, is not in the history that lands; the same change is there under another id (`git log --grep '(#2)' origin/next`). Finding 1 was then fixed: the service publishes where each persona's address comes from and whether it is a documentation address (`sidecar_persona_address` on `/metrics`, no address in it) and `doctor` judges that, saying so when it cannot. The rebased code and that fix have **not** been run in the lab; offline `make ci` only. Finding 2 is recorded as a known behaviour in docs/18. Finding 3 is left.

### 2026-12-09: HPE OfficeConnect 1820-8G (J9979A), first read of a real switch by the SNMP reader (`38212b1`)

Run by the "rr 1820-8G SNMP read test" session (coldaisle-infra), on the maintainer's approval in that session. Read-only. Run host: the estate's existing SNMP poller (Linux x86_64, another site, routed overlay, roughly 30 to 70 ms), unprivileged user, community from a file. No controller, no adoption. Binary built from `38212b1` with `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath` (no `-ldflags`: built before the step list arrived). Reported without identifiers.

**This is evidence that the shared SNMP reader works on real hardware. It is not evidence for the HP 1910**: a different product, no Comware, no ENTITY-MIB, no command line.

| Item | Verdict | Observed |
|---|---|---|
| Step 1, net-snmp reads of sysDescr, entPhysicalModelName, entPhysicalDescr, ifName, ifType (`-t 3 -r 1`) | **PASS** | sysDescr answered and contains `J9979A` (shape: product name and number, firmware, kernel, boot loader). Both ENTITY-MIB walks: `No Such Object available on this agent at this OID`. 13 interface rows: 8 of type 6 named `1` to `8` at ifIndex 1 to 8; one of type 1 named `CPU`; four of type 161 named `TRK1` to `TRK4`, at ifIndex 53 to 57. ifDescr `<n> Gigabit - Level`. ifAlias present and empty. |
| Step 2, `probe-switch -config probe.yaml -type hp1910 -ack-read-only-access` (no `settings.model`, no `client_tables`) | **PASS** | `hp1910: part number J9979A, 8 access + 0 cage ports, PoE no`; model identified from sysDescr alone; 8 port rows `1` to `8`; admin up on 8, link up on 4; speeds 1000, 1000, 1000, 100 on the up ports; byte counters up to about 4.4e12 (so the 64-bit counters answer); error counters read; host name and uptime read; exit 0; 3.85 s; no partial or error line; no file written. |
| Duplex | **not observed** | `?` on all 8 ports, including the 4 with link up: this firmware does not answer `dot3StatsDuplexStatus`. The reader leaves it unavailable. |
| CPU, memory, PoE | not read | As designed for this model. |
| Request count and PDU types on the wire; the switch's own SNMP statistics afterwards; MAC table and LLDP (`client_tables`); adoption on a controller | **not observed** | No capture taken; not requested. |

Follow-up in the commit after `56f7696`: a fake shaped like the observed unit and a test (`TestThe1820AsObserved`); the persona was already changed from the PoE model the run printed (`USL8LP`) to `USWED98`, which this run did not exercise.

### 2026-12-09: HP 1910-24G, a third party's report (not observed by this project)

Reported by the agent of the owner of an HP 1910-24G on his own home network, from a read-only SNMPv2c walk it ran on its own initiative; relayed by the Nokia Beacon session and the coordinating session. Its agent later disclosed that the walk used the switch's read-write community (get and walk requests only, no set), before the test pack existed; the owner has since added a read-only community, and the pack's Stage A is to be a fresh run with that one, reusing nothing from this walk. **Nobody in this project ran or saw it. Nothing is marked verified on it.**

Reported: Comware 5.20, Release 1519P06. ifTable/ifXTable 30 rows, of which 28 are bridge ports (24 copper + 4 SFP) and the rest logical interfaces; ifAlias and ifHighSpeed present. ENTITY-MIB entPhysical 39 rows. BRIDGE-MIB 28 base ports; dot1dTpFdb and dot1qTpFdb populated, the latter with the VLAN; dot1qPvid 28 rows; dot1qVlanStatic 4 VLANs. LLDP-MIB answers and the remote table is populated, but the local port table lists only 3 ports although neighbours are seen on others. The uplink device sends no LLDP. The web login has a captcha.

Not reported: whether the product number is readable and where; the ifIndex order against the front panel; the interface name strings; whether dot1qVlanFdbId answers; POWER-ETHERNET-MIB (the unit has no PoE).

What was changed because of it (the commit after `56f7696`), with tests built from the reported shapes and labelled so:
- If the number of Ethernet-typed interfaces is not the model's, only those the device lists as bridge ports are kept, and the count is checked again. (Whether the 1910's logical interfaces are typed as Ethernet was not reported; if they are not, this path is not taken.)
- A neighbour on a local port the LLDP local port table does not list is matched through the bridge port number, as LLDP-MIB's `LldpPortNumber` definition says it should be for a bridge. Before, it was dropped.


### 2026-12-09: issue #2 on the home bed (`0.3.0-alpha.1+e1a49aa`): **FAIL**, the production controller raises an address-conflict alarm; rolled back

Reported by the homelab test session, about 13:25Z to 13:40Z. Binary built from `e1a49aaed3c98157d4910fb7bb4dd68aed3315a5` as `0.3.0-alpha.1+e1a49aa`, checksum verified, on the existing systemd unit and config, nothing else changed; production UniFi Network 11.1.61 on a gateway that is also the DHCP server; AP47 and CX. The unit runs `lab` with `-metrics-addr`, and gives both addresses twice: the config file holds private addresses, the `ExecStart` line holds `-device-ip` / `-ap-ip` documentation placeholders, and the command line is what the service uses. Sampled every 10 s for 600 s (61 samples).

| # | Check | Verdict | Observed |
|---|---|---|---|
| 1 | `version` | **PASS** | `controller-sidecar 0.3.0-alpha.1+e1a49aa` |
| 2 | Controller follows the address, without a reaction | **FAIL** | The address part passed: the placeholder in the samples at 0 and 10 s, Mist's address from 20 s for the remaining 59 samples; `adopted` true in 61 of 61; `state` 5 at 10 s only; `cfgversion` unchanged; no `set-adopt`; 0 4xx/5xx. **But 154 s after the start the controller raised a critical system-log alarm, severity HIGH, shown on the dashboard: `CLIENT_IP_CONFLICT`, "Device IP Address Conflict", "Multiple devices are using the same IP address"**, naming the AP persona and the real access point's own wired client record, both with Mist's address. |
| 3 | Service log | **PASS** | One `ap address:` line at +11 s and one start-up `warning:` line for the switch; no address in either. |
| 4 | Switch `ip`, topology edge, uplink `lldp_table` row | **PASS** | Unchanged. |
| 5 | `/metrics` | **PASS** | The two `sidecar_persona_address` lines as expected (`ap`: source, not documentation; `switch`: configured, documentation); no IP address anywhere in the page. |
| 6 | `doctor` | **PASS** | Exit 0, `No problems found; 1 warning(s) above.` OK line for the access point with Mist's address. The switch WARN said the address was given as `-device-ip` on the command line and that doctor cannot see the value, and the fix named the unit's `ExecStart`: that is how this unit passes it. No note about `service.ap_ip`, correctly (the config's value is not a documentation address). |
| 7 | Regression | **PASS** | `/healthz` 200, both personas `CONNECTED`, `NRestarts=0`, audit log line counts unchanged (0 writes), ports, radios and clients populated, no REST session left on the switch after stop. |

Disposition by the tester: rolled back to the kept `0.2.0-alpha.1` binary; `doctor` 9/9 OK, `/healthz` 200, 0 writes. Whether the alarm cleared or is still listed on the controller: not observed.

Reading (the tester's, not re-checked): the real access point is itself a wired client of that network, with its own MAC and the address Mist reports. A persona with a different, virtual MAC that reports the same address is, to the controller, a second device on that address. The isolated lab controller holds no client record for the real access point, which is why the lab run above saw no reaction. So the lab result does not carry over to a controller that serves the access point's own network, which is every production install.

Consequence: the access point half of issue #2, as merged into `next` at `59b25f8`, must not be released as it is. The maintainer's decision (same day): the code stays on `next` as it is, and the cause is to be resolved under issue #3; issue #2's behaviour is re-tested on the home bed once that is settled. The `doctor` and `sidecar_persona_address` parts passed and are not affected.

Consequence: the access point half of issue #2, as merged into `next` at `59b25f8`, must not be released as it is. What to do instead is a decision for the maintainer and is not made here. The `doctor` and `sidecar_persona_address` parts passed and are not affected.

### 2026-12-09: 1820-8G (J9979A), second read-only run with the client tables (`730faad`)

Same tester, host and rules as the first run; built from `730faad` with `-ldflags "-s -w -X main.version=0.3.0-alpha.1+730faad"`. Evidence for the shared SNMP reader, not for the HP 1910.

| Item | Verdict | Observed |
|---|---|---|
| `snmpbulkwalk` of `1.3.6.1.2.1.10.7.2.1.19` (dot3StatsDuplexStatus) and `1.3.6.1.2.1.26.2.1.1.3` (ifMauType) | answered, both empty | `No Such Instance currently exists at this OID` for the first, `No Such Object available on this agent at this OID` for the second. Duplex cannot be read from this switch by either object. |
| `probe-switch` with `client_tables: "true"` | **PASS** | `hp1910: part number J9979A, 8 access + 0 cage ports, PoE no`; persona `USWED98 (USWED98)` from the pairing table (shown by its code: it has no product name); `MAC table: read, 19 address(es) on 3 port(s); LLDP: read, 2 neighbour(s)`; the busiest port (16 addresses, 1 neighbour) is the recorded uplink; one note: `1 forwarding database entries are not on a front-panel port or have no single VLAN, and are not reported`; duplex `?` on all ports; 2.66 s; exit 0; no file written. |
| Whether the 19 addresses and 2 neighbours match the switch's own web page; request count and PDU types on the wire; adoption on a controller | **not observed** | Not in this test. |

### 2026-12-09: issue #1, which input sets the upstream port number of the switch's uplink (`cmd/topoprobe`, isolated lab controller)

Reported by the lab test session. Isolated UniFi Network 11.1.61; two synthetic devices only (`02:ab:78:*` MACs), no switch, access point or vendor cloud contacted. `go build ./cmd/topoprobe`, run with `-inform-url <isolated controller> -ack-isolated-controller -variant-file <file>`; each variant held for six informs of both devices, then `GET /v2/api/site/default/topology` and `GET /api/s/default/stat/device`. The synthetic gateway's own `lldp_table` names a third MAC (standing for the real switch's chassis), never the persona's, except in the control.

Run 1, `6f22879`, 12:29Z to 12:40Z, gateway UXGPRO: **stopped at baseline**, the probe did not reproduce the defect. No gateway-to-switch edge; the switch's `uplink` was port 1 with `uplink_source: legacy`; the gateway was stored as a child of the switch with empty `port_table` and `ethernet_table`, and `server.log` had `Skip updating capability for device [...] due to empty udapi_version` on every gateway inform. Two faults of the probe were changed for run 2 (every switch port states `is_uplink`; gateway UXGENT, which reports a `udapi_version`). Which of the two made the difference was not separated.

Run 2, `455c215`, 12:48Z to 13:43Z, gateway UXGENT on its port 2, switch persona USWF001 uplink port 25:

| Variant (what the switch persona's inform adds) | Verdict | `uplinkPortNumber` | `uplink_remote_port` | Observed |
|---|---|---|---|---|
| `baseline` | **reproduces the defect** | 0 | absent | Edge gateway to switch, `downlinkPortNumber` 25, `uplink_source: lldp_uplink`. |
| `lldp-port-id`: uplink row `port_id: "Port 2"` | **FAIL** | 0 | absent | Only the stored row changed. Agrees with the home-bed result for `1c3f2f4`. |
| `lldp-row-keys`: `uplink_remote_port`, `remote_port_idx`, `port_idx` in the row | **FAIL** | 0 | absent | Keys stored, no effect. |
| `uplink-object`: an `uplink` object with `uplink_mac`, `uplink_remote_port` | **FAIL** | 0 | absent | Nothing changed. |
| `last-uplink`: the same as `last_uplink` | **FAIL** | 0 | absent | Nothing changed. |
| `top-level`: `uplink_mac`, `uplink_remote_port` at top level | **FAIL** | 0 | absent | Nothing changed. |
| `ethernet-real-mac`: the chassis MAC as a second `ethernet_table` row | **FAIL** | 0 | absent | The stored `ethernet_table` kept one row. |
| `if-table-real-mac`: the chassis MAC as a second `if_table` row (`eth1`) | **PASS** | 2 | 2 | The switch's stored `ethernet_table` gained the row; the controller rewrote the gateway's stored `lldp_table` row `chassis_id` to the persona's MAC; `parent_device.port` 2. |
| `gw-control` (positive control: the gateway's `lldp_table` names the persona's MAC) | **PASS**, on a fresh adoption | 2 | 2 | Fresh baseline 0 and absent, then 2 and 2. Confirms the cause given in issue #1. |

Also observed:

- The number is sticky. After either passing variant, six informs of baseline did not return it to 0 (still 2 after 10 minutes for `if-table-real-mac`, 4 for the control), and the extra row stayed in the switch's stored `ethernet_table`. Only forgetting and re-adopting showed 0. The six FAILs ran before the first PASS, with the edge at 0 throughout, so they are not affected.
- The chassis MAC did not appear as a client or vertex (`stat/sta`, `rest/user`, topology) before or during the two variants that send it; no `server.log` line names it.
- `server.log` lines naming the switch: one, during the control, `WARN devicepower - PoE port validation failed for device <switch>: switch <gateway> port 2 - PORT_NOT_POE_CAPABLE`. The gateway drew adoption-time warnings (`UDAPI feature <x> is defined, but is not supported by firmware`, 148 times; `Could not find port information for NetworkConf interface eth0`, 3 times) and one `ERROR ... device.history ... DevicePropertyUpdateEvent` at the first adoption. No 4xx/5xx after adoption.
- Clean-up read back: both devices forgotten, no `02:ab:78:*` device, client, vertex or edge left.

**Not observed:** the same with a real UniFi gateway upstream; what the controller does when the chassis MAC is also seen as a client of the gateway (on the home network the real switch's management MAC is one, `R-PVE-1` item 12) or belongs to another adopted device; the topology page in a browser; the controller's bytecode for this match.

### 2026-12-09: ArubaOS-Switch reader, first read of a real 2530 (lab J9854A, read-only)

Reported by the lab test session. Build `controller-sidecar 0.3.0-alpha.1+59b25f8` from `origin/next`. Switch: lab-owned Aruba 2530-24G-PoE+-2SFP+ (J9854A), firmware YA.16.11.0032, reached over HTTPS only with an operator-level account. Approved by the lab owner for read-only use. Nothing was written. Steps are those of `agent-inbox/open/2026-12-09-aos-s-2530-read-test.md`.

| Step | Verdict | Observed |
|---|---|---|
| 1. `show version`, `show system`, `show rest-interface`, `show web-management` (console, lab session) | **PASS** | YA.16.11.0032; REST enabled and operationally Up; HTTPS on, HTTP off; session idle timeout 600 s. |
| 2. Certificate fingerprint and TLS (`openssl s_client`, no request sent) | **PASS** | The fingerprint read from the test host equals the one the lab read from the switch. TLS 1.2 (1.3 refused). With Go's default suites the switch chooses ECDHE-RSA-AES128-GCM-SHA256; unrestricted it prefers an RSA key exchange suite. Self-signed RSA 2048 certificate with no SANs, so the pin is the only usable trust. |
| 3. `probe-switch -config <file> -type aos-s -ack-read-only-access`, API `v4`, one run | **PASS** | Exit 0 in 6 s, no log line, no 401/403/404: the operator account could read every resource the connector uses. Part number J9854A, 24 access + 2 cage ports, PoE yes. Port with link: 1000 full, PoE searching, non-zero byte counters; 23 ports without link and both cages: admin up, link down, speed and duplex unknown. Host name read; MAC table read (14 addresses, all on the port with link); LLDP read (1 neighbour). |
| 4. Comparison with the CLI (`show interfaces brief`, `show interfaces <port>` for a linked port, an unlinked port and a cage, `show power-over-ethernet brief`, `show trunks`, `show mac-address`, `show lldp info remote-device`), console output taken 20 to 60 s after step 3 | **PASS** | Admin, link, speed and duplex of the linked port, PoE status, byte counters (the later console read slightly higher on the linked port, 0 on the others), errors, trunk membership, MAC count per port and neighbour count per port all agree. No column disagrees. Where the probe prints unknown and the console has a value: drawn power on searching ports (console 0.0 W; the connector does not request `poe/stats` for a searching port) and the mode column of unlinked ports (the console shows the configured mode, not a negotiated speed). The console also shows a PoE budget of 195 W and, in `show system`, uptime, CPU and memory, which the connector does not read. |
| 5. `lab -config <file> -live-switch aos-s -ack-read-only-access -ack-isolated-controller -device-ip <addr> -seed-file <seed> -state-dir <dir> -report <file> -duration 45m` against the isolated UniFi Network 11.1.61 controller, 30 s polls | **PASS** | Adopted through the controller API; CONNECTED 31 s after start and for 2669 s in one stretch, no transition afterwards; controller state adopted and `/healthz` 200 in all 85 samples. Model code adopted: `USLP24P` (type usw, not flagged unsupported or end of life); the name the UI gives it was not observed (API only). 26 ports: 1 to 24 copper with PoE capability, 25 and 26 SFP+. Ports 1 to 23 and both cages down (not unknown); port 24 up at 1000 full, flagged as the uplink, counters rising through the run. No `aos-s:` log line in the whole run; no 4xx/5xx from the switch; one inform 404 before adoption. Controller replies: `setparam` 2, `noop` 157, no `setstate`. The process stopped by itself at 45 minutes. |
| 5, clients attributed to ports | **not observed** | The switch's only learned addresses are behind its uplink port, for which no `mac_table` is sent by design; no access port had a device. Ports 1 to 23 carried no `mac_table` key. |
| 5, topology edge | **not observed** | The switch's upstream is not a UniFi device. |
| 6. REST sessions on the switch after stop (console, lab session) | **PASS** | YA.16.11 has no REST or web session list (`show rest-interface session` and `show web-management session` print nothing). The switch's event log shows, for the test account, one login and one logout for the probe (6 s apart) and one login and one logout for the run (45 minutes apart), and nothing after: one session for the whole run, no re-login, logged out at stop. |

What step 3 settles (docs/19 V15, V16): `v4` is served by YA.16.11; the login, the `sessionId` cookie and every GET work at operator level; `system/status/switch` has the shape the connector assumed and its port names match the ids of `ports`; the cages are not typed `PT_RJ45`; `is_poe_supported` and `product_number` are as assumed. Logout is confirmed by step 6.

What step 5 settles (docs/19 V18): the persona chosen for a 2530 adopts and stays connected on 11.1.61 with the real port state. It does not settle client attribution.

Findings:
- The persona printed is "UniFi Switch XP 24 POE (`USLP24P`)", while the pairing table calls that code USW-Pro-24-PoE. The controller database in this repository names `US24PRO` "UniFi Switch Pro 24 PoE". The J9854A row copied the code that 25 older rows use for USW-Pro-24-PoE; whether those rows carry the wrong code is open and is not changed here.
- On this firmware a session that ends on the idle timeout leaves no line in the event log, so a missed logout shows only as an absent logout line. The service did not log its own login or logout in this build; it does from the commit that records this run (not run on hardware).
- The run report's last line says the switch was not continuously CONNECTED for an hour: its gate is 60 minutes and this run was 45. Not a fault of the run.
- Uptime, CPU, memory and PoE budget are not read, as documented in docs/29: the console shows the first three, the REST resources read do not.

### 2026-12-09: 1820-8G (J9979A) persona adopted on a production controller (`fb3b8c6`): first adoption of an SNMP-read switch and of model code USWED98

Run by the "rr 1820-8G SNMP read test" session on the maintainer's approval in that session. Controller: UniFi Network 11.1.61, production, the site's own gateway-hosted controller, reached over a routed overlay (the service host is not on its LAN). Read-only: no writer is configured and none exists for this model. **This is the 1820-8G, not an HP 1910; it is evidence for the SNMP reader, the registered-connector path of `run`, and persona USWED98.**

Deviations from the step list (the tester started before it arrived): built from `fb3b8c6` (version `0.3.0-alpha.1+fb3b8c6`, the same build line), not `3824c57`; `polling.aoscx_seconds: 60`; `MemoryMax=256M` added to the unit; adopted through the controller's integration API (adopt-by-MAC for the one pending device) and not the UI, the service itself holding no controller credential; `probe-switch` not re-run before start. Command: `controller-sidecar run -config /etc/controller-sidecar/config.yaml` under the repository's systemd unit, mode production, one `hp1910` device, no access point, client tables off, a documentation-range reported address.

| Item | Verdict | Observed |
|---|---|---|
| The controller lists model code USWED98 | **PASS** | It names it "USW Industrial DIN 8", supported, 8 RJ45 + 2 SFP. |
| Pending device appears | **PASS** | About 1 s after start. Before that, three informs were answered HTTP 404, then 200. |
| Adoption | **PASS** | PENDING to ADOPTING to CONNECTED in 21 s; controller state ONLINE. Informs from a routed source address are accepted. |
| Stays connected | **PASS, short** | About 4 minutes at the time of the report, across one deliberate restart: adoption restored from the state store, CONNECTED within 1 s, no controller event. 0 inform failures, 0 poll failures, about 8 MB of memory. |
| Ports | **PASS** | 10 shown. 1 to 8 match the real switch (four up: three at 1000, one at 100; four down). 9 and 10 down with no counters. Uplink flagged on the configured port. Counters and uptime advance. No PoE shown. Duplex absent. |
| Address conflict or other alarm (issue #3) | **PASS** | None. Two new system log entries, both low severity: ready for adoption, adopted. No other device changed state. |
| `/healthz`, `doctor` | **PASS** | 200 after adoption; `doctor`: one expected warning for the placeholder address. |
| Controller commands seen | recorded | `setparam` (3) and `noop`. Nothing else. |
| A one-hour soak; the web UI itself (API only was used); a firmware upgrade command; client tables on this controller | **not observed** | The controller offers the persona an upgrade from 7.3.109 to 7.6.11 and the site upgrades automatically at 03:00, so an `upgrade` command is expected that night. From the code (`internal/inform/session.go`), the emulator answers it by taking the version number from the command and reporting that version, without fetching anything; that has not been seen for this persona. |

The service was left running, enabled at boot, read-only.

### 2026-12-09: 1820-8G (J9979A) re-adopted as USW-Ultra (USM8P) with PoE not advertised (`1288127`)

Same tester, site, host and controller (UniFi Network 11.1.61, production) as the USWED98 adoption above, on the maintainer's direction. Build `0.3.0-alpha.1+1288127`. Read-only, placeholder address, client tables off. **The 1820-8G, not an HP 1910.** The controller was looked at through its API only.

The first persona (USWED98) ran 13:56Z to 14:13Z: about 16 minutes connected, 0 failures, commands `noop` and `setparam` only; the firmware-upgrade command was never seen on it.

| Item | Verdict | Observed |
|---|---|---|
| Forgetting the old persona | **PASS, with a finding** | Forgotten after the service was stopped, the controller held it in DELETING: the forget is delivered as a command on the next inform. Starting the old build briefly delivered `setdefault` (`back to PENDING`) and the device left the controller's list, but that brief return left a stale entry in the pending list. One medium "removed entity" event. Order to use: forget while the service is running, then stop. |
| `probe-switch` and the start-up line | **PASS** | `persona: USW-Ultra (USM8P): from the pairing table`; `the switch has no PoE: the USW-Ultra persona's ports are reported without PoE capability (poe_caps 0)`. |
| Listed and adopted | **PASS** | Named "USW Ultra", supported, firmware shown as 2.1.8. Three informs answered 404, then 200; CONNECTED 15 s after the adopt call; ONLINE. |
| A USW-Ultra that advertises no PoE is accepted | **PASS** | Adopted, connected, no alarm. Through the API: `poe_caps` 0 on all eight ports, no per-port PoE fields, no power budget fields. |
| Ports | **PASS** | Exactly 8. Link and speed match the real switch (three at 1000, one at 100, four down); uplink flagged; counters populated. |
| Alarms and events | **PASS** | Ready for adoption and adopted (low). No address conflict. The site's real devices unchanged. |
| Firmware upgrade offered | no | `upgradable` false, so the 03:00 automatic upgrade will probably send nothing to this persona. |
| What the web UI draws (PoE markings, budget, per-port controls, the Ultra's PoE-input port); a soak (about two minutes at the report); an upgrade command | **not observed** | |

Left running with the USW-Ultra persona, enabled at boot.

### 2026-12-09: 1820-8G as USW-Ultra: what the web UI and the controller's records show, and what the switch can give

After the maintainer looked at the persona in the web UI (no PoE shown; device name, port names, LLDP, client addresses, system stats and history not as wanted), the same tester read the controller's records and the switch, read-only (`1288127` running, client tables still off).

| Question | Observed | Consequence |
|---|---|---|
| Device name | The controller's `name` is the model name "USW Ultra"; `hostname` is the switch's sysName. | The title is the controller's own field; a device cannot set it. It needs a rename in the controller. No code change. |
| Port names | "PoE Out + Data" on ports 1 to 7, "PoE In + Data" on port 8: the controller's defaults for the model. The persona sends "Port 1" to "Port 8", which the controller does not use. The switch has no port labels (ifAlias empty). Indexes are not shifted. | Only a port name set in the controller changes them. |
| LLDP, client MACs | Empty: client tables were off. On the switch, 2 neighbours on local ports 1 and 8; capability values 2 octets; management addresses IPv4 with a length number in the index. | Turned on by config (`client_tables`). |
| Keys a real device's `lldp_table` row has (the site's gateway; there is no real UniFi switch there) | `chassis_id`, `chassis_id_subtype` (string), `is_wired`, `local_port_idx`, `local_port_name`, `port_id`. No capability or management-address key. | Capabilities have no known key and are not sent. |
| CPU, memory | hrProcessorLoad, hrStorageTable and hrSystemUptime: `No Such Object available on this agent at this OID`. The persona's `system-stats` and `sys_stats` are empty objects in the controller. | Not available from this switch by any standard object. Stays empty. |
| Port rows compared with the gateway's | The persona's rows have bytes, packets, errors and drops; they lacked rates (`rx_rate`, `tx_rate`, `bytes-r`), which the gateway's have. | The reader now computes throughput between polls. |
| History | **not observed.** The report endpoint the tester has returns no rows for any device, real ones included; the persona was 7 minutes old. | Unknown whether history is empty for lack of age or for lack of a field. |

Follow-up, same tester, read-only: on the six `lldp_table` rows of that controller's real UniFi devices, `chassis_id_subtype` is the word `mac` (4 rows) or `local` (2 rows); `chassis_id` and `port_id` are colon-separated lower-case MAC addresses on all six; there is no port-id subtype key. Single rows also carry `mgmt_ips` (one) and `power_allocated` (one), whose types were not read. The persona now sends `chassis_id_subtype` in those two words and nothing for any other subtype.

### 2026-12-09: 1820-8G as USW-Ultra with client tables on, then renamed in the controller (`1de6326`)

Same tester, site and controller (UniFi Network 11.1.61, production); the maintainer confirmed the client-tables deploy in the tester's session. Build `0.3.0-alpha.1+1de6326`; config change `client_tables: "true"` and `telemetry.client_insights: true`; restart with the state kept (CONNECTED in under 1 s, no re-adoption). The previous build had been CONNECTED 30m18s continuously (noop 93, setparam 2). The controller was read through its API; the web UI was not looked at. **The 1820-8G, not an HP 1910.**

| Item | Verdict | Observed |
|---|---|---|
| LLDP | **PASS** | 2 rows, on local ports 1 and 8, with the keys sent (`chassis_id`, `port_id`, `chassis_name`, `chassis_descr`, `port_desc`, `management_addresses`, `local_port_idx`, `local_port_name`, `is_wired`). The neighbour on port 8, an access point the controller manages, appeared in the persona's `downlink_table`. |
| Client attribution | **PASS** | One wired client moved from the gateway to the persona's port 7, where it is plugged in; the persona's client count went 0 to 1. The other 11 wired clients and all wireless clients kept their attribution; nothing on the uplink. The controller's stored `port_table[].mac_table` stays empty, as on its gateway: it uses the table and does not keep it. Two low-severity disconnect/connect event pairs for that client in the first 30 s, then none. |
| Throughput | **PASS** | `rx_bytes-r`, `tx_bytes-r`, `bytes-r` on all 8 port rows 21 s after the restart, non-zero on busy ports. |
| The persona's own address (issue #3) | **PASS** | `ip` and `config_network.ip` are the placeholder; the switch's real address is nowhere in the controller's device record. No alarm at +2 minutes. |
| Rename and port names, set in the controller by the tester on the maintainer's answer | **PASS** | Device name set to the switch's sysName; ports 1 to 8 named "Port 1" to "Port 8". The persona received one `setparam` with a new configuration version and nothing else; the controller showed provisioning for about 45 s, then online. |
| The real switch | unchanged | SNMP snapshot before and after identical (names, labels, admin and link state, VLAN ids); its `snmpInSetRequests` counter reads 0. |
| LLDP capabilities | **finding** | The switch answers 2 octets with the first zero and the bits in the second, which `1de6326` read as empty. Fixed in the next commit. |
| History, the web UI, a soak | **not observed** | |

Also read from real UniFi devices' rows there: `mgmt_ips` is a list of address strings (IPv4 and IPv6), the key they use where this project sent only `management_addresses`; the persona now sends both.

### 2026-12-09: ArubaOS-Switch writers, offline only

- **Nothing was sent to any switch.** Writes are not approved on the lab 2530.
- Built: `internal/aoss` port writer (name, admin state, PoE) and VLAN writer (VLAN table, port membership), registered with `connector.RegisterSwitchWriters`; no link writer. Request shapes from Aruba's sample code and Ansible module (docs/SOURCES.md 29, 30); assumptions listed in docs/29.
- Command: `make ci`. Result: pass. Includes `conformance.RunPortWriter` and `conformance.RunVLANWriter` against a fake switch written by this project, tests that the transport refuses every request outside its port list, VLAN range and field list, that a trunk member is refused, and that a port is restored to its own VLANs.
- Also: the reader fills the LLDP subtype and capability fields of `model.Neighbor` from `chassis_type`, `port_type` and the two capability objects. Only the two subtype values seen in a recording are translated. Not run on hardware.
- **Not shown (docs/19 V27, V28; first numbered V19, V20):** that a 2530 accepts any of these requests.

### 2026-12-09: pairing table codes for the USW Pro PoE models (issue #4), offline only

- Checked in the repository's own data before changing anything: all 26 rows named USW-Pro-24-PoE give a 400 W budget, 2 x 10G SFP+ and the `usw-pro-24-poe` spec page; all 24 rows named USW-Pro-48-PoE give 600 W and 4 x 10G SFP+. The controller database names `US24PRO` "UniFi Switch Pro 24 PoE" and `US48PRO` "UniFi Switch Pro 48 PoE", and `USLP24P` / `USLP48P` "UniFi Switch XP 24 POE" / "XP 48 PoE". The profiles of each pair have the same ports: 24 (48) copper with PoE, SFP+ at 25-26 (49-52), so `candidate_profile_cage_indices` are unchanged. The rows' names and specifications were right and their codes wrong.
- Changed: `candidate_controller_code` on those 50 rows. New test `TestPairingNamesAgreeWithTheControllerDatabase`; it found no other mismatch (one spelling alias, USW-EnterpriseXG-24; nine codes the database gives no name for are listed in the test).
- Command: `make ci`. Result: pass.
- **Not observed:** adoption of any device as `US24PRO` or `US48PRO`, and what a controller does with a device adopted as `USLP24P` that then informs as `US24PRO`.

### 2026-12-09: issues #1 and #3, one record per device with synthetic devices (`ddbcd44`): both ways give one record; the alarm was **not reproduced**

Reported by the lab tester, 14:47Z to 15:32Z, after its 2530 run. `cmd/topoprobe` built from `origin/next` at `ddbcd44`, isolated UniFi Network 11.1.61, request `agent-inbox/open/2026-12-09-one-record-probe.md`. Synthetic devices only: gateway `UXGENT`, switches `USWF001`, access point `UAPA697`, all MACs `02:ab:78:*`. `:99` stands for the real switch's MAC and `:98` for the real access point's; `:02` and `:04` are the personas' virtual MACs, `:01` the gateway, `:03` the third switch of the fallback. Each run a fresh adoption. Every device state 1 in every 15 s sample; no burst of 4xx/5xx (one 404 per device before adoption).

| Run | Client rows for `:99` / `:98` (`stat/sta`) | `CLIENT_IP_CONFLICT` | Personas' stored `ethernet_table` | Gateway-to-switch edge, upstream port | Verdict against the request |
|---|---|---|---|---|---|
| 0, control, `-client-record gateway`, read at +2 min only | None, and no `rest/user` row | None | One row each (`:02`, `:04`) | 0 | Read 1 **FAIL** (the gateway's `mac_table` creates no client); reads 3, 4 PASS; read 2 not observed |
| 0, control, fallback `-client-record edge`, +2, +5, +10 min identical | Both present, wired, on `:03` port 2; **no `ip` field**; `last_ip` is the matching persona's address; hostnames as sent | None | As above | 0 | Read 1 partial; read 2 **FAIL** (no alarm in the control); 3, 4 PASS |
| A, `-identity real`, edge | **None**, no `rest/user` row, although `:03` still reported both MACs in its `mac_table` | None | One row each (`:99`, `:98`) | **2** | Reads 1, 3, 4 **PASS**; read 2 passes only trivially |
| B, `if-table-real-mac`, edge | **None**, no `rest/user` row | None | Switch gains `eth1` with `:99`; access point gains `eth1` with `:98` | **2** | Reads 1, 3, 4 **PASS**; read 2 passes only trivially |

Also read: switch-to-access-point edge 1 / 1 in every run. Switch `uplink.uplink_remote_port` null in run 0, 2 in A and B. In run 0 (edge) the two real MACs were client vertices under `:03`; in A and B there were no client vertices. After stopping the probe (+2 min): run 0 rows still present; A and B none. After forgetting: run 0 rows gone from `stat/sta` but still in `rest/user` until forgotten too; A and B nothing. No state carried between runs once devices and clients were forgotten. UI not observed.

What this shows, for synthetic devices on 11.1.61:
- **Both ways leave the controller with one record.** With the real MAC as the persona's identity (A), or declared as a second `if_table` interface (B), the controller holds no client record for that MAC even while another switch reports it on a port. B works for the access point as it does for the switch.
- **Both ways give the upstream port number** (issue #1) on a fresh adoption.
- **The alarm question is not answered.** The control raised no `CLIENT_IP_CONFLICT` in 10 minutes, so its absence in A and B proves nothing.

Why the control may not have raised it (the tester's observations, not checked further):
- No input gave a client row an `ip`: a gateway `mac_table` row creates no client at all, and a switch `mac_table` row gives `last_ip` only. The `ip` key in those rows was a guess (docs/34).
- The controller already held two `CLIENT_IP_CONFLICT` entries from about 10:00Z, not from this test: each lists two **devices** of the same model and no client. So on 11.1.61 the alarm may compare devices with devices. The home-bed report (above, issue #2) describes the alarm as naming the persona and the real access point's client record; the two descriptions have not been reconciled.

Other things seen:
- One `DEVICE_UNREACHABLE_WITH_DOWNLINKS_V2` alarm naming `:01`, `:02`, `:03` about a minute after the fallback run was adopted, while every sample showed state 1. The tester's guess: a late effect of forgetting the previous run four minutes earlier. Not confirmed.
- `server.log`, WARN only, no ERROR. Per run: 74 `UDAPI feature <name> is defined, but is not supported by firmware` for the gateway; one `Could not find port information for NetworkConf interface eth0`; `PoE port validation failed` (`PORT_NOT_POE_CAPABLE` for the device on a gateway port, `UPLINK_NOT_SUPPLYING_POWER` for the access point on the switch) in every run including the control. At the forget in run 0: `Wired Client ... disconnected, but no switch ... found`. At each forget: `Removing Device[...] in 'UNKNOWN' state. It will require factory reset to be adopted.`
- The gateway's `ethernet_table` is stored empty although the probe sends one.

Not observed: any of this with a vendor MAC, with a real device, with a real UniFi gateway upstream, or with a client record that has a live address (a DHCP lease on the controller's own gateway). Returning from A or B to the two-record state without forgetting the persona was not tried.

Clean-up, read back by the tester: probe stopped, no device, client, vertex or edge matching `02:ab:78:*`, binary removed. Left in the controller's system log: the unreachable entry and the adopt, discover and remove entries of the test devices.

### 2026-12-09: 1820-8G as USW-Ultra, one-hour look (`1de6326`): a "Device Offline" alert caused by the path to the site

Same tester, read-only, 15:51Z, about 66 minutes after the restart with client tables. **The 1820-8G, not an HP 1910.**

| Item | Verdict | Observed |
|---|---|---|
| Controller alert | **FAIL** (cause outside the service) | From 15:19:50Z to 15:23:57Z the service host could reach neither the controller nor the switch: its overlay client logged the outage and the site's gateway shows uninterrupted uptime, so the path from the host, which is at another site. The controller raised `DEVICE_UNREACHABLE`, severity high, "Device Offline", for the persona about 3.5 minutes after the last good inform, and `DEVICE_RECONNECTED` (low) 31 s later. |
| Recovery | **PASS** | By itself: no re-adoption, no new `setparam`. The first fresh snapshot came 3.5 minutes after the path returned, because of the poll backoff (retries at 1m4s, 1m49s, 3m53s); until then `telemetry stale=true`. |
| Service log during the outage | **finding** | `controller UNREACHABLE (3 informs in a row without a valid answer)` was logged, but the 10-second `state=` lines kept saying `state=CONNECTED`, and the "N in a row" count of good informs did not reset. Fixed in the next commit: the `state=` and heartbeat lines use the same unreachable-aware state the metrics and health page already used, and an inform that gets no HTTP answer ends the streak. |
| Since the restart | **PASS** | No service restart; polls 57 ok and 3 failed, all in the outage; commands `noop` 165 and `setparam` 2, no `upgrade`. Continuously connected about 35 minutes before the outage and 27 since. |
| LLDP, client attribution, address | **PASS** | Unchanged: 2 rows; the one re-attributed client stays on its port, all others unchanged, no further events; placeholder address only. |
| Throughput | **PASS, with one unexplained read** | One read at 15:51:02Z showed 0.0 on every port, busy ones included; 42 s later all four linked ports were non-zero. Not known whether the zero came from the persona or the controller. One candidate, not checked: the reader reports a rate of zero when a byte counter is unchanged between two polls, which is what it would see if the switch's agent answered a poll from cached counters. |
| History | **not observed** | Not readable through the tester's API. |

The service was left running: the alert came from the path and cleared by itself. A service that runs away from the site it serves turns any break in that path into a "Device Offline" alert on the site's controller.


### 2026-12-09: lab J9854A adopted under the corrected code `US24PRO` (read-only)

Reported by the lab test session. Build `controller-sidecar 0.3.0-alpha.1+f972688` from `origin/next`, same switch, operator account and config as the first read test; announced to the lab coordinator first. Nothing was written.

| Item | Verdict | Observed |
|---|---|---|
| `probe-switch -config <file> -type aos-s -ack-read-only-access` | **PASS** | Exit 0. Persona line names "UniFi Switch Pro 24 PoE (`US24PRO`)" from the pairing table. Port lines as on the first run apart from the linked port's byte counters. The two new log lines appear: logged in, and 5 s later logged out. |
| Upgrade in place (a device adopted as `USLP24P` that then informs as `US24PRO`) | **not observed** | The earlier adoption had been forgotten on the controller. |
| Fresh adoption: `lab -live-switch aos-s ... -duration 20m` with a new state directory and the same seed (same virtual MAC), isolated UniFi Network 11.1.61 | **PASS** | Listed as `US24PRO`, adopted through the API, CONNECTED 35 s after start and for 1169 s in one stretch; adopted in all 37 samples. The controller API's `name` field reads "USW Pro 24 PoE" (it was empty on the `USLP24P` run; the tester did not set it). Not flagged unsupported, end of life or LTS. UI not observed. |
| Port panel | **PASS** | 26 ports: 1 to 24 copper with PoE capability, 25 and 26 SFP+ without link; 1 to 23 down; only port 24 flagged as uplink. |
| Log and errors | **PASS** | No `aos-s:` line other than one login at start and one logout at stop; no 4xx/5xx from the switch; one inform 404 before adoption. Replies: `setparam` 2, `noop` 70. |
| Clean-up | done | Persona forgotten on the controller. |

### 2026-12-09: lab AP-305 (Instant mode), `aruba-instant` read test, build `0.3.0-alpha.1+f972688`: stopped at sign-in, connector not exercised

Reported by the lab test session, following `agent-inbox/open/2026-12-09-aruba-instant-ap305-read-test.md`. The lab owner confirmed the test in that session; the AP had been factory-reset by him earlier the same day. Nothing was changed on the AP (none of C1 to C4), nothing was adopted, and the sidecar sent the AP nothing.

| Step | Verdict | Observed |
|---|---|---|
| 1. Sign in over SSH, `show version` | **FAIL** (stop condition: login refused) | Two sign-ins as `admin`, one with the serial number read off the label, one with the lab's generated password: both `Permission denied (password)`. The only prompt was SSH's password prompt: no forced password change, no country-code prompt, no command prompt. `show version` was not run, so the software build is **not observed**. No further attempts. |
| 2. Certificate fingerprint on 4343 | **PASS** | A fingerprint was returned, the same twice. TLS 1.3, `TLS_AES_256_GCM_SHA384`, ECDH P-256; an RSA 2048 certificate from an Aruba Instant issuer. |
| 3 to 8 | **not observed** | |

Also observed: TCP 22, 80, 443 and 4343 answer; SSH needs no legacy options (ED25519 host key, password method only).

What this does and does not show:

- The manufacturer's statement that a factory-default Instant AP signs in as `admin` with its serial number (Instant 8.5 and later) **did not hold on this unit as it stood.** Why is not known: a build before 8.5 (documented default password `admin`), an incomplete reset, or configuration received since the reset (Activate, Central, or an Instant cluster on the same VLAN) are all possible and none was checked.
- Port 4343 answering TLS says an HTTPS service is there; it does not say the REST API is enabled.
- Nothing about the connector, the parsers or the persona was tested. docs/19 V19 to V21 are unchanged: NOT RUN.

Second sign-in, 16:23Z: the lab coordinator, on the owner's word, named exactly one more password to try, the fixed default the manufacturer documents for builds before Instant 8.5. **Refused**, same text. Three refusals in all; no command prompt was reached, so the build stays **not observed**; nothing changed on the AP. No further attempts.

So neither documented factory default signs in to this unit: it holds a password nobody in the test knows. That rules out nothing about the build, and is consistent with an incomplete reset or with credentials inherited after the reset (not checked). The lab has been told that a look at the console or a clean reset on the test VLAN is needed; the test restarts from step 1 when the lab supplies the password in force.

Parked, 16:28Z: the maintainer put Aruba access points out of scope for this version, so the test is withdrawn and nothing further is asked of the lab. The Aruba access point readers remain unverified on hardware (docs/19 V19 to V21, deferred beyond 0.3.0).


### 2026-12-09: `aos-s` parity with the AOS-CX path, offline only

- Compared field by field what the AOS-CX reader fills with what `aos-s` fills; table in docs/29. Built what a documented REST resource offers: chassis MAC, port VLAN membership, LACP mode, transceiver serial, type and DOM; an optional resource refused for the account is asked for once per run.
- Command: `make ci`. Result: pass (fake switch and synthetic fixture only).
- **Not run on hardware:** all of the above. These reads add requests the lab coordinator has not seen: `GET vlans-ports`, `GET transceivers`, `GET transceivers/<serial>` and `.../diagnostics`.
- Not available from any documented REST resource and left unknown: uptime, CPU, memory, PoE budget, PoE current and allocated power, received drops.

### 2026-12-09: `aos-s` write test on the lab J9854A: the first port write is rejected (HTTP 400); stopped

Reported by the lab test session. Build `controller-sidecar 0.3.0-alpha.1+f972688`, manager test account, `write_ports` 1 to 8, port 1, steps of `agent-inbox/open/2026-12-09-aos-s-2530-write-test.md`. Approved by the lab owner; times agreed with the lab coordinator.

| Step | Verdict | Observed |
|---|---|---|
| 1. Refusals: `cx-write -type aos-s -port 24 -set description=x -apply`; `-port 9 ...`; `-set vlan-create=10:hpen-x -apply`; `-set vlan-delete=1 -apply`; `-port 1 -set vlan-access=1 -apply` | **PASS** | Each refused by policy (uplink; not a writable port; VLAN outside 3900-3999, three times). No write was sent. |
| 2. `-port 1 -set description=sidecar-test`, dry run | **PASS** | `before=""`, `DRY RUN`. |
| 2. The same with `-apply -revert-after 60s` | **FAIL** | `PUT ports/1: HTTP 400`. The guard then sent a revert `PUT`, also answered 400. `applied=false reverted=false`. |
| 3 to 8 | not run | Stopped, as the note requires. |
| Switch state after the stop (console, four reads over 11 minutes) | **PASS** | Port 1 name empty, enabled, down, PoE settings as before; VLAN 3900 absent; running-config identical to the copy taken before. The switch's event log has the account's logins (one per refusal, two for the dry run, two for the apply) and **no line for either rejected write**: this firmware does not log a refused REST write. |

Findings, and what the commit that records this changes (none of it run on hardware):
1. YA.16.11.0032 rejects `PUT ports/1` with body `{"id":"1","name":"sidecar-test"}` from a manager login. That body is what Aruba's own sample and Ansible module send (SOURCES 29, 30), so the sources are wrong or incomplete for this firmware. The build printed only the status. Errors now include the switch's reply text.
2. After a write the switch rejected, the guard sent a second write (the revert) although nothing had been applied. The guard now reads the value first and sends no revert when it is still the previous one.
3. Each command logged in twice (a read-only session to find trunk members, then the write session), and a policy refusal logged in once. Now one session per command, and a port refused by the settings alone (not listed, or an uplink) contacts nothing.
4. The audit log held two lines and no password.


### 2026-12-09: `aos-s` SNMP supplement and modular chassis preparation, offline only

- Built: an opt-in SNMPv2c source for uptime, CPU, memory and PoE budget (objects and sources in docs/29 and docs/SOURCES.md 49, 50); `settings.slots` and line-card part numbers for a modular chassis.
- Command: `make ci`. Result: pass. Tests use this project's SNMP test agent and a fake chassis built from the fixture.
- **Not run on hardware:** all of it. Not verified: that a 2530 or a 5400 implements those SNMP objects; anything about a real chassis's `system/status/switch`.

### 2026-12-09: `aos-s` write test, port-name step repeated to read the switch's reason: "Access is unauthorized."

Reported by the lab test session. Build `controller-sidecar 0.3.0-alpha.1+2d46349`, lab J9854A, manager test account, port 1, cleared by the lab coordinator for this one step.

| Step | Verdict | Observed |
|---|---|---|
| `cx-write -config <file> -type aos-s -ack-write-access -port 1 -set description=sidecar-test` | **PASS** | Dry run, `before=""`. One login, one logout. |
| The same with `-apply -revert-after 60s` | **FAIL** | `PUT ports/1: HTTP 400`, and the switch's reply is an HTML page: "400 Bad Request ... Access is unauthorized." The guard read the value, found it unchanged and sent no revert. One login, one logout. Nothing applied. |

What the fixes of the previous entry showed on hardware: the reply text is printed; no second write after a rejected one; one login per command.

What the reason means, as far as it can be said: the refusal is about authorization, not about the request body, and it comes as an HTML page from the switch's web server rather than as a REST error. The same account logs in and reads. Two explanations fit and this run cannot tell them apart: the account (or the switch's REST authorization settings) does not permit a `PUT` although it permits manager-level reads; or something in this client's request other than the body (for example its `content-type: application/json` header, which Aruba's sample code and the `curl` examples in HPE's guide do not send) makes the web server treat the write as unauthorized. No code was changed on a guess. The next step is the lab's: the same `PUT` sent with `curl` exactly as HPE's guide shows, with the same account.

### 2026-12-09: issues #1 and #3 on the home bed, the real MAC declared as a second interface (`0.3.0-alpha.1+eac51dd`): **PASS**, no alarm; the change is left on the production controller

Reported by the homelab test session, about 16:05Z to 16:55Z, following `agent-inbox/open/2026-12-09-one-record-home-test.md`. Binary built from `origin/next` at `eac51dd`, checksum recorded by the tester. Production UniFi Network 11.1.61 on a gateway that is also the DHCP server; Aruba CX 6300M (AOS-CX v10.18) and Mist AP47; the existing systemd unit and config, changed one setting per step. Before step 1 the binary in use (`0.2.0-alpha.1`), config, unit and state directory were copied aside. Reads at +2, +5 and +10 minutes after each start. Nobody in this session saw the controller; this is the tester's report.

| Step | Change | Verdict | Observed |
|---|---|---|---|
| 0 | None (running `0.2.0-alpha.1`) | **PASS** | A wired client record for the real switch and one for the real access point, each holding the device's real address. Both personas connected, placeholder addresses, one `ethernet_table` row each. Gateway-to-switch edge `uplinkPortNumber` 0; switch-to-AP 1 / 1. No active critical entry. |
| Check | None | **PASS** | The `chassis_id` in the gateway's own LLDP row for the switch's port equals the MAC of the client record that holds the switch's management address. |
| 1 | New build; `telemetry.uplink_chassis_mac: true` | **PASS** | The switch answered `system_mac` (no "could not be read" line). At +2 min the switch persona's `ethernet_table` had `eth1` with the real switch's MAC and **`uplinkPortNumber` was 11, the gateway's port** (issue #1). The real switch's client record was still listed at +2 and +5 min and **left the client list at +315 s**; a historical record without an address remains. No alarm. |
| 2 | The switch persona reports the switch's real address | **PASS** | Identical at +2, +5, +10 min: no client record for the switch; the persona shows the real address; **no `CLIENT_IP_CONFLICT`**, no other alarm. |
| 3 | `telemetry.ap_device_mac: true` | **PASS**; +2 min **not observed** | The tester's sampler stopped on a `/healthz` 503 at +15 s (first Mist poll not finished) and re-attached at +176 s without restarting the service. At +5 min the AP persona's `ethernet_table` had `eth1` with the real access point's MAC. The real access point's client record **left the client list at +375 s**. No alarm. |
| 4 | `telemetry.ap_address_from_source: true` | **PASS** | Identical at +2, +5, +10 min: no client record for either real device; the AP persona shows Mist's address and the switch persona the switch's; **no `CLIENT_IP_CONFLICT` in 10 minutes**, where the same address without `eth1` raised it at 154 s earlier the same day (the entry for issue #2 above). |

Throughout: both personas `state` 1 and adopted, `/healthz` ok (but for the 503 noted), no 4xx/5xx, audit log line counts unchanged (0 writes), switch-to-AP edge 1 / 1. The gateway and the one other adopted device were unchanged at the end (`cfgversion`, state, uptime).

Leaving the test: the tester restored the kept `0.2.0-alpha.1` binary, config and unit; `doctor` 9/9 OK, `/healthz` 200, no REST session left on the switch. A copy of the tested binary was left beside the installed one.

**What is left on the production controller** (read 2 minutes after the restore): both personas still hold `eth1` with the real MACs; the gateway's stored LLDP row still names the switch persona's MAC; `uplinkPortNumber` is still 11; neither real device's client record has come back. The personas' addresses are placeholders again. So the stickiness seen with synthetic devices holds on a real controller, and the install now runs `0.2.0-alpha.1` with the effect of way B in place. As far as known only forgetting and re-adopting a persona removes it; not tried.

What this shows:
- Way B (docs/34) works with real devices and vendor MACs on a production 11.1.61 controller, for the switch and for the access point: one record per device, the upstream port number, and the real address without the alarm in the 10 minutes observed.
- The client record does not go at once: about five minutes after the MAC is declared (the tester reads this as the controller's wired-client ageing; not checked).
- `system_mac` is the right attribute on AOS-CX v10.18: observed once, on one switch.

Not observed: anything beyond 10 minutes per step (a DHCP renewal, a controller restart, a day); what happens if a persona reports the real address **before** the client record has gone, which is the first five minutes of any new install; whether the client records return if the declared MAC is ever removed; the controller's UI; way A, which was not run.


### 2026-12-09: `aos-s` read-only parity run on the lab J9854A (controller side; console side still to come)

Reported by the lab test session on 2026-12-10 from the files the run left (its connection dropped while collecting). Build `controller-sidecar 0.3.0-alpha.1+2d46349`, steps of `agent-inbox/open/2026-12-09-aos-s-2530-parity-run.md`. Read-only. The console reads taken at the same minute and the switch's login counts have not reached the tester, so nothing below is compared with the CLI yet.

| Item | Verdict | Observed |
|---|---|---|
| `probe-switch`, operator account and manager test account | **PASS, with a finding** | Both exit 0 with one login and one logout. **Both** log `GET vlans-ports: HTTP 400`: the VLAN membership resource is refused for the manager test account as well, with the status the port write got. Ports otherwise as before; no transceiver line (cages empty). |
| 20 minute `lab` run, operator account, isolated controller | **PASS** | Adopted as `US24PRO`, CONNECTED 1169 s in one stretch, one login and one logout, the `vlans-ports` line once, no error from the switch. |
| Controller record, linked port (24) | as rendered | up, 1000 full, autoneg true, byte counters and `rx_bytes-r`/`tx_bytes-r` present and non-zero, errors and tx drops 0, `poe_enable` true, `poe_good` false, no `poe_power` or `poe_voltage` (searching), `is_uplink` true, no `mac_table` (uplink). |
| Controller record, unlinked port (1) and empty cage (25) | as rendered | up false, no `speed` or `full_duplex`, counters 0; the cage has no PoE keys and no `sfp_*` key. |
| Controller record, device | as rendered | LLDP row on port 24 with `chassis_id`, `chassis_id_subtype: mac`, port id, description, name and management addresses; uplink port 24 from LLDP. `system-stats` empty and no PoE budget (the SNMP source was not in this build). **`uptime` shows the persona's own run time (589 s), not the switch's.** No native or tagged VLAN keys on ports. |
| Powered device, access-port client, transceiver, trunk | **not observed** | No such hardware on the unit. |

Findings:
- `vlans-ports` is not readable with either account on this unit (HTTP 400). Together with the rejected write, this points at the test account not being treated as a manager by REST, or at REST authorization on the switch; the lab is checking. VLAN membership of a 2530 is therefore still unread on hardware.
- When the switch's uptime is not read, the controller shows how long the persona has been running. That is how the emulator behaves for every source without an uptime; with the SNMP source it should show the switch's.
- A 400 is not a 401 or 403, so that build asked for `vlans-ports` on every poll. The commit that records this asks once per run for a resource answered 400 as well, and prints the switch's text with a refused GET (not run on hardware).

### 2026-12-10: cause of both HTTP 400s on the lab 2530: an operator-level authorized-managers entry for the test host

Reported by the lab test session from the lab coordinator. Nothing was sent to the switch by this project for this entry.

- The switch had an `ip authorized-managers` entry for the test host with `access operator`. It holds **every** session from that address to operator level, whatever account logs in. From a lab host listed with `access manager`, the same manager-group account gets manager-only GETs answered 200.
- That explains both observations of 2026-12-09: the rejected `PUT ports/1` and `GET vlans-ports` refused for both accounts, each with HTTP 400 and the page "Access is unauthorized.". The request body and headers were not at fault; neither explanation offered in the earlier entry was the cause.
- Console for the repeated port-name step: port 1's name empty before, during and after; running-config difference empty; the switch logged the two sessions and nothing for the refused write.
- Next: the lab changes that entry to `access manager`; then the port-name step and the two probes are repeated. **Not yet run:** any write that succeeded, and `vlans-ports` on hardware.

### 2026-12-10: issue #3, way A on the home bed: **stopped at the pre-check, nothing changed** (the install is in managed mode)

Reported by the homelab test session, about 09:25Z, following `agent-inbox/open/2026-12-10-device-identity-home-test.md`. Nothing was forgotten, stopped or modified; `0.2.0-alpha.1` kept running.

| Pre-check | Result | Observed |
|---|---|---|
| 1. Copies | **PASS** | Binary, config, unit and state directory copied aside, with a snapshot of both personas' controller records. |
| 2. Write mode | **STOP** | Not read-only: `mode: production` with the managed and apply settings for the switch and the access point, in the config and on the unit's command line, and two Wi-Fi networks handed to UniFi (`takeover_ssids`). The request says to stop here; the tester did. |
| 3. What the controller holds for each persona | Observed | Switch: a custom name; 2 port overrides (names, VLANs including a trunk, PoE mode, one link setting); 6 wired clients on 6 ports. Access point: a custom name; 3 radios on automatic channels; 2 site Wi-Fi networks; 7 wireless clients. The gateway lists the switch persona as a downlink, the switch persona lists the access point persona, and the access point persona names the switch persona as its uplink. |
| 4. Alarms and other devices | Observed | One unrelated WAN entry from overnight; no device or address-conflict alarm. The gateway and the other adopted device as the day before. |
| 5. Yesterday's way B, about 16.5 hours on | Observed | Both personas still hold `eth1` with the real MACs; neither real device has reappeared as a client. The install has run `0.2.0-alpha.1` since the restore. |

Row 5 is the first observation of way B's effect beyond 10 minutes: it held overnight with no alarm, on the old release, with the personas on placeholder addresses.

Why the stop matters (from reading the code, **not observed**): managed mode takes the controller's first configuration as a baseline and writes later differences to the real device, and the switch's baseline is kept in the state directory. A persona adopted again under a new MAC starts with the controller's defaults, that is without the two port overrides, which a service holding the old baseline could read as "the overrides were removed" and write to the real switch. What it does for the access point and the two Wi-Fi networks was not traced.


### 2026-12-10: console side of the 2026-12-09 parity run on the lab J9854A

Reported by the lab test session from the lab's summary of its console reads (17:05:00 to 17:05:16Z on 2026-12-09, the minute of the controller record above). Read-only.

| Field | Verdict | Controller record against console |
|---|---|---|
| Link, speed, duplex on ports 1, 24, 25 | **PASS** | Agree: 1 and 25 down, 24 up at 1000 full. |
| PoE on ports 1 and 24 | **PASS** | Console: searching, 0 W. Controller: `poe_good` false, no `poe_power`. Consistent; the 0 W is not reported because power is not requested for a searching port. |
| VLAN membership | **not observed** | Console: all three untagged in VLAN 1 only. Controller: no native or tagged keys, because `vlans-ports` was refused that day. |
| Sessions | **PASS** | One operator session for the whole run. |
| Byte and error counters of the linked port; LLDP row | **PASS** | From the same console text: bytes slightly higher than the controller record read a few seconds earlier, all error counters 0; the neighbour's chassis id is a MAC address (the record says `chassis_id_subtype: mac`) and its port id has the form the record shows. |
| Throughput rates, host name against the console | **not compared** | |

### 2026-12-10: `aos-s` write test on the lab J9854A: port name and admin state pass; PoE rejected for a field in the body; stopped

Reported by the lab test session. Build `controller-sidecar 0.3.0-alpha.1+d1c94ea`, manager test account, port 1, `write_ports` 1 to 8, after the lab changed the test host's authorized-managers entry to `access manager`. Steps of `agent-inbox/open/2026-12-09-aos-s-2530-write-test.md`; each command one login and one logout.

| Step | Verdict | Observed |
|---|---|---|
| `probe-switch`, operator account | **PASS** | `vlans-ports` refused (HTTP 400, "Access is unauthorized."), with the switch's text printed; chassis MAC read. |
| `probe-switch`, manager account | **PASS** | No `vlans-ports` line: the VLAN membership resource is read at manager level. |
| 2. `cx-write -type aos-s -port 1 -set description=sidecar-test`, dry run then `-apply -revert-after 60s` | **PASS** | Applied and verified by read-back; after 60 s restored to "" and verified. First write of this connector accepted by a real switch. |
| 3. `-set admin=down`, dry run then `-apply -revert-after 60s` | **PASS** | Applied and verified (previous "up"); restored to "up" and verified. |
| 4. `-set poe=off`, dry run | **PASS** | `before="on"`. |
| 4. `-set poe=off -apply -revert-after 60s` | **FAIL** | `PUT ports/1/poe: HTTP 400`, the switch said: "allocated_power_in_watts can be set only when poe_allocation_method is PPAM_VALUE". Value unchanged, no revert sent. |
| 5 to 9 | not run | Stopped, as the note requires. |
| Console during the holds and afterwards; running-config comparison | **PASS** | The console agrees with the tool on every point: port 1 named `sidecar-test` during the hold and empty after; disabled during the hold and enabled after; PoE settings untouched; VLAN 3900 absent; running-config before and after identical; one REST session per command in the switch's log. |

Finding: the PoE body echoed the port's `allocated_power_in_watts`, which this firmware refuses for a port that allocates by usage. Aruba's module sends that field only for allocation by value; the connector now does the same (the commit that records this; not run on hardware).

### 2026-12-10: issues #3 and #8, managed mode and a re-adoption on the lab pair (`0.3.0-alpha.1+b25b80b`): **stopped at step C**; the fix seen working, the production path not exercised

Reported by the lab tester, about 09:55Z to 10:20Z, following `agent-inbox/open/2026-12-10-managed-readoption-lab-test.md`. Lab-owned Aruba CX and Mist AP45, isolated UniFi Network controller, managed mode applying for both, virtual identities, fresh state directory.

| Step | Verdict | Audit lines, switch / AP | Observed |
|---|---|---|---|
| A. Start, adopt | PASS, with **one write the request did not list** | 0 to 3 / 0 | The "another adoption" notice for both personas. Then the lab-owned start applied the controller's defaults for the newly adopted switch: **PoE turned on on one port** where it was off (it had been off through a UniFi override that the earlier forget removed), applied and verified. One refused, audited attempt to set PoE on the uplink ("an uplink or a LAG member and is never writable"). VLAN and access point reconcile: nothing written. |
| B. Set the test settings | PASS | 3 to 9 / 0 to 4 | The listed writes, each audited and verified: the test VLAN created, the port's access VLAN and name. Access point: the test network created, plus one further setting on that same network (not listed in the request). |
| C. Forget and re-adopt, switch, service running, 3 min | **FAIL** against "no new audit line" | 9 to 10 / 4 | The notice appeared. **The devices were identical to step B**: the port still named and on the test VLAN, the VLAN and the test network present. The lab-owned reconcile then ran again; everything was already set; the one new audit line is the refused uplink PoE attempt (`applied false`). |
| C. Access point, about 1 min (not 3) | PASS | 10 / 4 | The notice; no new audit line; reconcile found everything in place; devices identical. |
| D to G | not observed | | The tester stopped on the request's stop condition. |

Confirmed: the controller issues a new adoption key when the same MAC is adopted again (both personas), which the fix relies on.

What this shows and does not:
- The fix did what it is for: after a re-adoption nothing was removed from the devices.
- The request was wrong about lab-owned gear. There a new baseline is applied, not only recorded, so "nothing is written" does not hold: a re-adoption writes the controller's defaults for a new device. That is how step A turned PoE on. The log line said "NOTHING is written" in that mode too; corrected in the commit that adds this entry. Released 0.2.1 has the uncorrected line; only lab-owned installs see it.
- **The production path was not exercised**: there the new baseline is recorded and not applied (read from the code). No device has shown it.
- The change of identity (step E) was not reached.

Also reported:
- Wi-Fi networks are site-level in UniFi: a re-adopted access point persona gets them back by itself.
- With the older build the lab normally runs (`f5e8ee9`), a re-adoption had set the access point's 6 GHz width to UniFi's default (160 from 80). Whether through the defect or the lab-owned reconcile cannot be told from the report.
- That older build could not re-adopt after a forget: it informed with the stale key and got HTTP 400 for about 3 minutes, until its adoption files were moved aside. Not investigated.

Restore, read back by the tester: the test port without name and VLAN, the test VLAN gone, the test network gone from Mist and UniFi, the test personas forgotten, the lab's usual pair running. The tester put back through UniFi what the forgets had removed: the switch persona's 11 port overrides (which set the PoE port back to off) and the access point's 6 GHz width.


### 2026-12-10: `aos-s` write test on the lab J9854A resumed: PoE and the VLAN steps pass

Reported by the lab test session. Build `controller-sidecar 0.3.0-alpha.1+17deb66`, manager test account, port 1, `write_ports` 1 to 8, on the lab coordinator's go. Steps 4 to 8 of `agent-inbox/open/2026-12-09-aos-s-2530-write-test.md`; a dry run before each apply; ten commands, one login and one logout each.

| Step | Verdict | Observed |
|---|---|---|
| 4. `cx-write -type aos-s -port 1 -set poe=off`, then `-apply -revert-after 60s` | **PASS** | Applied and verified (previous "on"); restored to "on" and verified. The corrected body (no wattage for a port allocating by usage) is accepted. |
| 5. `-set vlan-create=3900:hpen-test`, then `-apply` | **PASS** | The dry run read the missing VLAN as absent; created and verified by read-back. |
| 6. `-port 1 -set vlan-trunk-add=3900`, then `-apply -revert-after 60s` | **PASS** | Applied and verified; port restored exactly and verified. |
| 7. `-port 1 -set vlan-access=3900`, then `-apply -revert-after 60s` | **PASS** | Applied and verified; port restored exactly and verified. |
| 8. `-set vlan-delete=3900`, then `-apply` | **PASS** | Deleted and verified by read-back. |
| 9. Console: running-config comparison, `show vlans`, the holds, the account's log lines | **PASS** | The lab's timed console reads agree with the tool at every step: PoE disabled on port 1 during the hold and enabled after, priority and allocation unchanged; VLAN 3900 `hpen-test` listed after the create; port 1 untagged in 1 and tagged in 3900 during the tagged hold; untagged in 3900 only during the access hold; untagged in 1 only after each restore; only VLAN 1 at the end. Running-config before and after identical. Ten REST sessions in the switch's log for the ten commands; the switch logs nothing for the changes themselves. |

The audit log has 18 lines and no password. With step 9 the write test's steps 0 to 9 are complete across three runs. Not exercised: `trunk-remove` on its own, any port other than 1, a port with link or a powered device, the controller-driven path (`lab -cx-writes`).


### 2026-12-10: 1820-8G persona (USW-Ultra) after about 21 hours: survives a controller self-update without re-adoption; no upgrade command; port rates read 0.0 (explained in the next entry)

Reported by the rr test session, read-only, identifiers removed. Build `controller-sidecar 0.3.0-alpha.1+1de6326`, running since 2026-12-09 14:45Z. The check planned for 03:20Z was run late, at 11:26Z to 11:27Z.

| Item | Verdict | Observed |
|---|---|---|
| Service | **PASS** | Active, `/healthz` 200, no service restart, about 9 MB. Polls 1194 ok, 3 failed (all in the 2026-12-09 path outage). Commands received: `noop` 3357, `setparam` 2, nothing else. |
| Nightly firmware upgrade | **not observed** | No `upgrade` command arrived and nothing was ignored. The controller holds the persona as firmware 2.1.8.971, not upgradable, no target. The emulated-upgrade path is therefore still unexercised for this persona. |
| Controller self-update | **PASS** | At about 03:16Z the Network application updated itself from 11.1.61 to 11.1.65. The service saw one HTTP 503, four refused connections and one timeout, logged `controller UNREACHABLE` at 03:17:52 and `controller reachable again` at 03:19:14. No re-adoption, no `setparam` afterwards, no poll failed, and the controller raised no Device Offline for the persona. |
| Connection | **PASS** | Longest continuous connection 11 h 52 min (to the self-update), then 8 h 7 min up to the check. No alarm; the critical list is empty; the four real devices are unchanged. |
| Controller record | **PASS** | Online; the name and "Port 1" to "Port 8" as set; placeholder address only; LLDP 2 rows with the same nine keys; downlink table 1 row; the one re-attributed wired client still on its real port, the other 11 unchanged. |
| Port throughput | **FAIL** | Three reads of the controller over 68 s: `rx_bytes-r` and `tx_bytes-r` are 0.0 on all four linked ports, while the same rows' `rx_bytes` advanced on three of them and `tx_bytes` on all four between the first two reads (61 s apart). The device-level `uplink` rate keys were non-zero in two of the three reads. The inform payload was not captured. |
| History | **not observed** | The legacy report endpoints return zero rows on 11.1.65 as on 11.1.61. |

On the throughput FAIL, what is established from the code and what is not:

- The reader cannot hold a rate at zero while a counter advances. A rate is the counter's change since the last successful poll divided by the time between them; it is absent (not zero) on the first poll and when a counter went backwards. Test: `TestThroughputRecoversAfterFailedPollsAndCounterReset` (failed polls, then a reset).
- The service polls once at start and then about every 60 s (1194 polls in about 20.7 h), and informs about every 22 s (3357 in the same time). So every inform between two polls carries the same counters and the same rate.
- The service has no metric and no log line for the rates it sends, so what it sent at 11:26Z was not seen.
- Not shown, the working explanation: the controller computes the `*-r` keys itself from the change in byte counters between two informs, so they read 0.0 after about two informs in three. For it: on 2026-12-09 the keys were present and non-zero 21 s after a restart, when the service had polled once and could not have sent a rate. A series of reads to tell this from the controller (11.1.65) discarding the keys has been asked of the tester.

UniFi Network 11.1.65 is not in `mapping/controller-versions.csv`; this run is the only observation of it and it is not marked verified.


### 2026-12-10: the 0.0 port rates on the 1820 persona explained: the controller derives them from counter changes between informs

Reported by the rr test session, read-only: 24 GETs of the persona's device record on the controller (UniFi Network 11.1.65), 10 s apart, all HTTP 200. Same build as the entry above (`1de6326`). The inform payload itself was not observed.

| Item | Verdict | Observed |
|---|---|---|
| Byte counters of the linked ports | as expected | Changed 4 times in 221 s (gaps of about 70, 60 and 50 s), matching the service's 4 successful polls in that time. |
| `rx_bytes-r` / `tx_bytes-r` | explained | Non-zero only in the read where a counter change appears and the one or two reads after it, 0.0 otherwise: 9 of 24 reads. Pattern `00NN00000NN0000NNN00NN00` against counter changes `?-C------C-----C----C---`. Each port shows one non-zero value per counter change. |
| A port whose rx counter never moves | as expected | `rx_bytes-r` 0.0 in all reads; its tx side follows the pattern above. |
| Device record | noted | `last_seen` changes about every 20 s (the informs); `uptime` changes exactly when the port counters do. The device-level `uplink` rate keys are non-zero more often and do not follow the port pattern. |

Conclusion: the controller does not keep the rate the service sends. A rate sent by the service would be the same in every inform between two polls and so would read steady and non-zero; what is stored is non-zero for about one inform period after the counters change and 0.0 until they change again. With counters that move once per poll (about 60 s) and an inform about every 20 s, the controller therefore shows 0.0 about two-thirds of the time on any persona whose source is polled more slowly than it informs. The three reads of the entry above all fell in zero periods; "persistent" was wrong. This is not a reader fault and not new in 11.1.65: the single zero read of 2026-12-09 on 11.1.61 has the same cause. Nothing has been changed for it.


### 2026-12-10: 1820-8G persona redeployed with `poll_seconds: 20`: no zero rate in 24 reads; the newer LLDP keys are kept by the controller

Reported by the rr test session, identifiers removed. Build `controller-sidecar 0.3.0-alpha.1+d0d39e4`, same config plus `poll_seconds: 20` on the `hp1910` entry, state directory kept, restart only (11:46:14Z). Controller: UniFi Network 11.1.65. The looks were at +0.5 and +5.5 minutes; nothing longer has been seen on this build.

| Item | Verdict | Observed |
|---|---|---|
| Start | **PASS** | "restored adoption from the state store", CONNECTED 1 s after start, no re-adoption. Commands in 5.5 min: `noop` 15, `setparam` 1 (the same configuration version as before). |
| The previous build's closing report (`1de6326`) | noted | Ran 21 h 0 min; CONNECTED 20 h 56 min, UNREACHABLE 4 min 34 s; longest continuous 11 h 53 min; replies `noop` 3411, `setparam` 2. |
| LLDP rows | **PASS** | 2 rows on the same ports. The controller kept `chassis_id_subtype` (the words `local` and `mac`), `mgmt_ips` (a list of one per row) and `management_addresses`. No capability key, as intended. |
| Port rates, 24 reads 10 s apart | **PASS** | On the three linked ports with traffic, and tx on the fourth: non-zero in 24 of 24 reads (it was 9 of 24 with a 60 s poll). The fourth port's rx counter never moves and its rate is 0.0 throughout, as it should be. `last_seen` and the counters change together, about every 22 s: every inform in the window carried changed counters. |
| Poll cost | **PASS**, duration not observed | 11 successful polls in 240 s, a period of about 21.8 s; 0 failures; the next-delay metric read 18.7 and 19.7 s. Nothing in the metrics or the journal gives the time one poll takes. |
| The switch | **PASS** | `snmpInSetRequests` 0. The tester's own single reads answered in 46 to 48 ms, no timeout; no `poll failed` line. |
| Address | **PASS** | Placeholder only in the controller's record; neither the real address nor the community in the journal. |
| Alarms, clients | **PASS** | No alarm at +0.5 or +5.5 min; the four real devices unchanged; the re-attributed client still on its port, the other 11 wired clients unchanged. |

Not observed: the web UI, history, anything beyond 5.5 minutes on this build, and how the switch's agent takes the faster poll over hours. The poll period (about 21.8 s) is close to the inform period (about 22 s), so over a longer time some informs can still carry unchanged counters and read 0.0; none did in these four minutes.


### 2026-12-10: 1820-8G persona on `c13e612`: the controller keeps `system-stats` with the uptime alone and adds nothing

Reported by the rr test session, identifiers removed. Build `controller-sidecar 0.3.0-alpha.1+c13e612`, binary only, same config, state directory kept, restarted 12:15:39Z after the maintainer's yes there. Controller: UniFi Network 11.1.65. **One look only, 20 s after the start**; the looks at +2 and +10 minutes were not taken.

| Item | Verdict | Observed |
|---|---|---|
| Start | **PASS** | Restored from the state store, CONNECTED in under 1 s, no re-adoption. Commands: `noop` 1, `setparam` 1. The controller showed the persona as provisioning for about 15 s, then online. |
| The previous build's closing report (`d0d39e4`) | noted | Ran 29 min 24 s, CONNECTED 29 min 23 s continuous; replies `noop` 92, `setparam` 1; 0 poll failures. |
| `system-stats` in the controller's record | **PASS** | One key, `uptime`, a string holding a number. It equals the top-level `uptime` (int) and matches the switch's own sysUpTime read separately 30 s later: about 217 days, so the switch's uptime and not the service's. |
| Keys added by the controller | **PASS** | None: no `cpu`, `mem` or temperature key in `system-stats` or at top level. `sys_stats` is an empty object. |
| The rest | **PASS** | Port rates non-zero on the linked ports; LLDP 2 rows; placeholder address only; the re-attributed client in place; no event about the persona; critical list empty; 0 poll and inform failures. |

Not observed: whether the web UI's system health panel draws the uptime; anything after 20 s on this build.

### 2026-12-10: `aos-s` controller-driven writes on the lab J9854A, first dry run: nothing written; stopped at the native-network change

Reported by the lab test session. Build `controller-sidecar 0.3.0-alpha.1+ad0aa53`, `lab -live-switch aos-s -cx-writes -cx-vlans -intent-rules mapping/controller-intents.yaml` **without** `-cx-writes-apply`, manager account, `write_ports` 1, new state directory, isolated UniFi Network 11.1.61 controller. Changes made through the controller's API (`PUT rest/device/<id>`), not the UI. Approved by the lab owner. Phase A of `agent-inbox/open/2026-12-10-aos-s-2530-controller-write-run.md`.

| Action | Verdict | Observed |
|---|---|---|
| Adopt as `US24PRO` in managed mode, three minutes untouched | **PASS** | Two `baseline taken` lines (2 test VLANs, 50 matching lines); no `reconciling`, no `APPLIED`. Adopting in managed mode writes nothing for this connector, as read from the code. |
| Port 1 name set | **PASS** | Controller pushed `switch.port.1.name`; `intent: DRY RUN 1 description="sidecar-ui" (currently "")`. |
| Name cleared with an empty override list | **not observed** | The controller kept the override and pushed nothing. |
| PoE off (override without the name) | **PASS** | `intent: DRY RUN 1 poe="off" (currently "on")`. For the name the controller pushed its default "Port 1", which the service treats as "unset" (`ignored ... nothing to restore`, correct in a dry run). |
| PoE auto | **PASS** | `already set, nothing written` (the dry run had not changed it). |
| Network with VLAN 3900 created | **PASS** | `vlan intent: DRY RUN vlan-create vlan 3900`. |
| Port 1 native network set to it | **FAIL (stop)** | The controller made port 1 untagged in 3900 **and tagged in every other network** (1, 26, 3000, 3901, 3902). Three `FAILED` lines: `port-access port 1 vlan 3900`, `port-trunk-add ... 3901`, `... 3902`, each "does not exist (create it first): <nil>". |
| Native back to default, network deleted | not run | |
| Nothing written | **PASS (service side)** | No `APPLIED` line, no audit file, `probe-switch` before and after identical for port 1. The lab's console afterwards: running-config identical to the earlier copy; port 1 unnamed, PoE enabled, untagged in VLAN 1 only; VLAN 3900 absent. The switch logged two REST sessions for the service (the reader's from the start, the writers' from the first controller change), both closed at the stop. |

Findings:
1. The controller accepts, stores and pushes PoE mode and native network for a `US24PRO` persona port (API; UI not observed).
2. **An applying run of the same sequence would have created VLANs 3901 and 3902 on the switch and tagged port 1 in them**: inside the approved 3900 to 3999 but not asked for, and those are another lab test's networks. The dry run caught it. Changed in the commit that records this (not run on hardware): `settings.write_vlans` limits the VLANs `aos-s` may write, and a VLAN outside a registered connector's scope is now ignored when the controller's configuration is read instead of being asked for.
3. The `FAILED` lines for port 1 were an artefact of the dry run (the VLAN a dry run "creates" does not exist when the membership is checked). Such a step now logs a `DRY RUN` line. The literal `<nil>` in the guard's message is gone.
4. From the PoE change until the stop the controller showed the persona as provisioning (state 5) instead of connected. Cause not established.
5. Not exercised: any applied write from the controller. Phase B was not started.

### 2026-12-10: `aos-s` SNMP supplement on the lab J9854A: all four values read and consistent with the console

Reported by the lab test session. Build `controller-sidecar 0.3.0-alpha.1+ad0aa53`, operator account, `settings.snmp_community_ref` set to the read-only community file the lab handed over (the lab owner approved SNMPv2c read-only for this). Read-only. Steps 1 and 2 of `agent-inbox/closed/2026-12-09-aos-s-2530-snmp-run.md`.

| Item | Verdict | Observed |
|---|---|---|
| `probe-switch -config <file> -type aos-s -ack-read-only-access`, three runs one minute apart | **PASS** | Each exit 0, one REST login and logout, no `aos-s: SNMP:` line: every object answered. The community is in no output. |
| Uptime (`sysUpTime`) | **PASS** | 1,132,233, 1,132,293 and 1,132,353 s: 60 s apart, 13.1 days; console `show system` says 13 days. |
| Memory (`hpLocalMemTotalBytes`, `hpLocalMemFreeBytes`) | **PASS** | 44 % used in all three; console total and free give 43.7 % used. |
| PoE budget (`pethMainPsePower`) | **PASS** | 195 W; console `show power-over-ethernet` total available power 195 W. |
| CPU (`hpSwitchCpuStat`) | **answers; not equal to the console at the instant** | 32, 7 and 21 % in the three probes; console at the middle probe: `show system` 0 %, `show cpu` 2 % busy, one-minute average 16 %. Same order as the one-minute average. Which window the object averages over is not known, and the probe's own requests may raise it. |
| The four values in the controller's record | **not observed** | To be read during the controller-driven run, with the SNMP setting added to its config. |

So a 2530 on YA.16.11 implements all four objects (docs/SOURCES.md 49, 50), which had been unverified.

### 2026-12-10: issue #8, release 0.2.1 on the home bed, a managed production install: **the first start took a new baseline and wrote nothing**

Reported by the homelab test session through the coordinating session; nobody in this session saw it. The install was moved to the released 0.2.1 at about 12:06Z: the binary only, the existing config, unit and state directory, nothing forgotten. `mode: production`, managed and applying for the switch and the access point; Aruba CX and Mist access point; UniFi Network 11.1.61. Reads at +2, +10 and +30 minutes.

| Check | Verdict | Observed |
|---|---|---|
| The notice at first start | **PASS** | Once per persona: its adoption "is not the one the remembered controller state belongs to (it was forgotten and adopted again, or the state was written by an older version) ... NOTHING is written". Here the cause is the second: state written by 0.2.0. |
| Switch | **PASS** | `vlan intent: baseline taken`, `link intent: baseline taken`, `intent: system_cfg baseline taken`, each ending "nothing is written for existing state". No reconcile line. |
| Access point | **PASS** | `baseline taken` for its Wi-Fi networks and radio channels; for each of the two handed-over networks "is already in UniFi at first start: bringing it to Mist", followed by "already in place, nothing written"; the status LED baseline taken. |
| Writes | **PASS** | Audit log line counts unchanged at every read: 0 writes. |
| The real devices, read directly | **PASS** | Identical to before the upgrade: the two overridden switch ports including the trunk, the two household networks in Mist, the access point's radios and LED. |
| Controller | **PASS** | Both personas connected and adopted, `cfgversion` unchanged, no new alarm, `doctor` 9/9. |
| Way B's effect from 2026-12-09 | **PASS** | Still in place a day later: the real MACs still declared on the personas, no client record for the real devices, the gateway-to-switch edge still carries the port number. |

Two adoption-binding files were created in the state directory.

What this shows: the production path of the fix, for the case "state written by an older version": the remembered state was dropped, the controller's current configuration became the baseline, and nothing was written to the switch, the access point or Mist. It also shows the upgrade consequence the changelog states (a new baseline once).

**Not observed there: a forget and re-adopt itself**, under the same identity or another. That is what the production-mode lab test is for (`agent-inbox/open/2026-12-10-managed-readoption-production-mode-lab-test.md`).


### 2026-12-10: `aos-s` on a lab 5406R zl2 (J9850A, KB.16.11.0015), read-only probes: **layout, cards, state, tables and SNMP read; PoE not read (defect, fixed afterwards, fix not yet run)**

Run by the lab test session on the lab owner's word; nobody in the developing session touched the switch. Build `0.3.0-alpha.1+8e61f9f`, operator account, API `v4`, `settings.snmp_community_ref` set, `probe-switch -config <file> -type aos-s -ack-read-only-access`, four probes 13:52:12Z-13:53:51Z. Pin: confirmed by two handshakes from different networks (lab host and test host) with the subject naming the unit, and at 13:53Z by the lab from the switch's CLI over SSH (`show crypto pki local-certificate local-cert-web` prints SHA-1 only on KB.16.11; matched through the served certificate's SHA-1). The probes signed in on the two-handshake confirmation, about a minute before the CLI read. TLS 1.2; ECDHE offered.

| Probe | Verdict | Observed |
|---|---|---|
| Whole chassis, `uplink_ports: ["A8"]` | **PASS except PoE** | 6.0 s, exit 0, one login and logout. `J9850A`, 28 access + 12 cage ports, 40 port lines A1-A8, B1-B8, C1-C24, no management port. A and C21-C24 `uplink`, B and C1-C20 `access`. `persona: none`, naming the six cages the nearest model would show as copper and pointing to `settings.slots` (issue #6 behaviour). A8 up 10000; B1 up 1000 full; C23, C24 `Trk1`; the other 36 down. MAC table 8 addresses on 2 ports, LLDP 2 neighbours. These agree with the lab's stated facts; the console comparison is in the table below. |
| PoE | **FAIL** | `PoE not reported` for the chassis and each card; B1 without PoE status, watts or volts, while the lab's own read has B1 delivering (about 5.4 W by LLDP). No `aos-s:` line explained it. |
| `slots: "B"` | **PASS except PoE** | `J9995A`, 8 access + 0 cages, persona USW-Pro-XG-8-PoE (`USWED76`). |
| `slots: "A"`, uplink A8 | **PASS** | `J9993A`, 0 access + 8 cages, UniFi Switch Aggregation (`USL8A`); A8 up, one neighbour. |
| `slots: "C"` | **PASS** | `J9990A`, 20 access + 4 cages, USW-Pro-HD-24-PoE (`USWED72`); all down; C23/C24 `Trk1`, kind `uplink`. |
| SNMP (UDP 161) | **answers; see the console comparison below** | No `aos-s: SNMP:` line. Uptime 492, 532, 559, 585 s (the switch was reloaded at 13:43Z); memory 28 %; PoE budget 873 W; CPU 0, 0, 80, 5 %. |
| Errors | **PASS** | No 405, 401 or timeout. The only 4xx: `vlans-ports` 400 "Access is unauthorized." once per probe (operator account), as on the 2530. |
| Duplex of an up 10G port | **not read** | A8 printed `?`. |

The switch's raw answers, read by the lab test session at 13:57Z with the same account (one session, five GETs, identifiers removed), give the cause. `system/status/switch` has **no `is_poe_supported` at the top level**; each blade carries `product_number`, `slot_id` and its own `is_poe_supported` (A false, B and C true); empty slots are blades with only `slot_id`. Data ports carry `poe_status` (`POES_DELIVERING` on B1, `POES_SEARCHING` on a down C port, none on A). An up 10G port has `oper_mode` `OM_10_GIG_FD`; a down port still reports `OM_1000_FDX`. The 10GBASE-T card: `sub_type` `10GbE-T`, `is_smartrate: true`. `ports/B1/poe/stats`: `PPDS_DELIVERING`, 54 V, `actual_power_drawn_in_watts` 6.7, class 4.

Fix, built on those answers and tested on a fake only: PoE capability is taken from the top level where given, else from the shown line cards, else from a shown port carrying a PoE status; `OM_..._FD` is read as full duplex; the note about MAC rows left out now says they may be on line cards not shown. **The fix has not run on the switch.** Not yet run: the adoption of card B on the isolated controller, the transceiver keys.

Console side, read by the lab on the switch's CLI (show commands only) at 14:00:30Z, against the 13:52Z-13:53Z probes:

| Item | Console | Probe | Verdict |
|---|---|---|---|
| Modules | A 8-port SFP+, B 8-port 10GBASE-T PoE+, C 20-port PoE+ / 4-port SFP+, all up | the cards' part numbers; 28 access + 12 cages | **agrees** |
| Link | A8 up 10G, B1 up 1000 full, the rest down | the same | **agrees** |
| Trunk | Trk1 = C23, C24, LACP, both down | `Trk1` on C23 and C24, down | **agrees** |
| LLDP | A8 one neighbour, B1 one neighbour (the AP), one more on the out-of-band management port | A8 1, B1 1 | **agrees**; the management port's neighbour is left out as intended |
| MAC counts | A8 6, B1 1 | A8 7 then 6, B1 1 | **agrees** (the uplink's count moved by one between reads) |
| Uptime | 16 min at 14:00:30Z | 492-585 s at 13:52-13:53Z | **agrees** |
| PoE budget (SNMP) | 873 W available from one supply; a second supply is fitted and faulted | 873 W | **agrees** |
| CPU (SNMP) | one-minute average 4 % | 0, 0, 80, 5 % | **the 80 % reading is not borne out by the console**; as on the 2530, which window the object averages over is not known |
| PoE on B1 | Delivering, class 4, 6.7-6.8 W, 54.7 V | nothing (the defect above); the raw REST read gave 6.7 W, 54 V, class 4 | **FAIL** on this build; the switch's REST values agree with the console |
| PoE on the other B and C copper ports | Searching, 0 W | nothing | **FAIL** on this build |

**Repeat on the fixed build**, `0.3.0-alpha.1+12822fe`, same account and configs, 14:06:09Z-14:06:27Z, three probes, each exit 0 in 6 s with one login and logout: **PASS**. Whole chassis `PoE yes`; `slots: "B"` `J9995A`, `PoE yes`; `slots: "A"` `J9993A`, `PoE no`. B1 `delivering`, 6.0 W, 54.0 V; the other B and the C copper ports `searching`; A ports and the cages no PoE columns; A8 `10000 full`. The 6.0 W is the switch's whole-watt field; its finer `actual_power_drawn_in_watts` was 6.7 and the console 6.7-6.8 W, so the reader now prefers the finer field (tested on a fake, not yet run). The reworded MAC-rows note printed as intended. CPU over SNMP in these probes: 29, 24, 30 %, against the console's one-minute 4 % half a minute earlier: **the probe's CPU reading is high on both units**; the reader now reads the SNMP values before the poll's REST requests, and a lab read of the object alone, with nothing of ours running, is requested to decide whether the value is kept. Still not run: the adoption of card B, the transceiver keys.

### 2026-12-10: the SNMP CPU object read alone on both lab units: **a momentary sample; matches the console on the 2530, not on the 5406R**

Run by the lab test session, console reads by the lab. Single SNMPv2c GETs of `hpSwitchCpuStat.0` with a minimal client; nothing of this project touched either switch from 14:06:27Z to 14:22:00Z; one `probe-switch` (build `12822fe`, SNMP read after the REST requests) at 14:26:00Z.

| | J9854A (YA.16.11) | 5406R zl2 (KB.16.11) |
|---|---|---|
| Quiet, 14:22, 14:23, 14:24 | 0, 0, 0 | 5, 30, 5 |
| Quiet, every 10 s from 14:24:10 | 0, 0, 1, 0, 0 | 5, 9, 5, 0, 0 |
| Console at 14:23:00 | `show cpu` 1 s 1, 5 s 1, 1 min 1; `show system` CPU Util 0 | 1 s 2, 5 s 1, 1 min 1; CPU Util 2 |
| The probe's own figure | 30 | 7 |
| At the probe's end | 44 | 7 |
| Console at 14:26:10 | 1 s 41, 5 s 38, 1 min 20; CPU Util 41 | 1 s 2, 5 s 9, 1 min 1; CPU Util 2 |
| +10 s, +30 s, +60 s | 0, 0, 0 | 0, 0, 0 |

| Question | Verdict |
|---|---|
| 2530: the object alone matches the console | **PASS**: 0-1 against 0-1; it is the momentary figure `show system` shows |
| 2530: the high probe readings are the probe's own work | **PASS**: 44 at its end, 0 ten seconds later |
| 5406R: the object alone matches the console | **FAIL**: 30 at 14:23:00 while all console windows read 1-2 in the same second. Whether the lab's own SSH session caused it is not established |

Applied as agreed beforehand with the coordinating session: the reader reads the SNMP values before each poll's REST requests and keeps CPU for fixed switches; a modular chassis reports no CPU. Tested on a fake; the changed order and the withheld value have not yet run on a switch.

### 2026-12-10: issues #3 and #8, the lab pair in `mode: production`, **non-applying pass** (`0.3.0-alpha.1+c13e612`): no switch write intended by a re-adoption or a change of identity; one line outside the request's table

Reported by the lab tester, 12:23Z to 14:55Z (idle 12:26Z to 13:51Z), following `agent-inbox/open/2026-12-10-managed-readoption-production-mode-lab-test.md`. Lab-owned Aruba CX and Mist access point, isolated controller, `mode: production`, managed without the apply flags. `validate-config` printed `config OK: PRODUCTION MODE`. The switch and access point the config pointed at were read from the devices and equal the lab's pins. **Nothing was written:** the audit files were never created, no `APPLIED` line, and the switch and Mist were identical to the start after every step.

| Step | Verdict | Observed |
|---|---|---|
| A. Start, adopt | PASS, with **one intended write outside the table** | Per persona the "another adoption ... NOTHING is written" notice; the VLAN, link, `system_cfg`, access point and LED baseline lines as predicted; **no `reconciling` line**. But also, for a test-prefixed network the lab's usual pair already has in UniFi and in Mist: "is already in UniFi at first start: bringing it to Mist" and a `DRY RUN wlan-create` for it. |
| B. Set the test settings | PASS for what a dry pass can show | `DRY RUN vlan-create` and `DRY RUN ... description=` for the test port: in the table. The port's VLAN and the Wi-Fi network never appeared as DRY RUN lines: `FAILED port-access ... VLAN does not exist (create it first)` and `FAILED wlan-create ... no WLAN named ...` (five tries, then "giving up"), because in a dry pass the VLAN and the network were never created. |
| C. Forget and re-adopt, same identity | **PASS** for the switch | Switch: the notice, the baselines, **no DRY RUN line**. Access point: the notice, the baselines, and the same two "bringing it to Mist" lines (the run's network: FAILED as in B; the usual pair's network: `DRY RUN wlan-create` again). |
| D. Put the port back | PASS | The description DRY RUN; the same `FAILED port-access`. |
| E. Change of identity (`identity: device`, the production override) | **PASS** for the switch | The two `WARNING: EXPERIMENT ON A PRODUCTION CONTROLLER` lines; the notice per persona; the baselines; **no switch DRY RUN line**; the access point lines as in C. |
| F. Put the port back on the new device | PASS | As D. |
| G. Clean up | no DRY RUN | "left alone ... not present in Mist", "no saved pre-change state ... not restored", "this tool never changed it, nothing to restore", `FAILED vlan-delete ... does not exist`: all because nothing had been applied. |

What this shows:
- In production mode, a start, a re-adoption under the same identity and a change of identity made the switch side intend **no write**, and there was no reconcile. This is the first run of the production path through a forget and re-adopt, and of `identity: device` with the production override, on real devices. Intentions only: nothing was applying.
- **The request's table was wrong for the access point.** At every start and every new adoption the service wants to bring to Mist **every** test-prefixed (or handed-over) network UniFi holds, not only the run's own. And for one that already exists in Mist it does not stop at two settings: after the refused create it sets `enabled`, `hide_ssid`, the VLAN, the bands, the passphrase (for a PSK network), isolation, U-APSD and the roaming mode to what UniFi holds (`cmd/controller-sidecar/lab_ap_intent.go`, the "already exists" branch), each written only if it differs. Whether the passphrase can be compared, or is written every time, is **not known**.
- A dry pass cannot show writes that depend on an earlier write having happened. Not seen, so untested before an applying pass: the port's VLAN write (the FAILED line does name it `port-access`, an access VLAN, not a trunk), the network create and its settings, and the undo in G.

Also reported: the controller keeps a port override when sent an empty list, so removing one needs the port's row sent without settings; a network cannot be deleted while a port uses it as native; the lab's management address is on VLAN 1, which is never writable, so `personas.switch.management_vlans` was left empty; no logout line is logged in this mode (the empty session file after the stop is the evidence); the blocked-client sync line was not observed.

Restore, read back by the tester: test objects gone from UniFi, the test VLAN not on the switch, the test network not in Mist, the switch with 0 differences against the start, the usual pair running with its 11 overrides and radio widths put back. The usual pair's older, lab-owned build again wrote on its own re-adoption (PoE on one port on, then off when the overrides returned; the 6 GHz width changed, then back).

### 2026-12-10: `aos-s` controller-driven run on the lab J9854A, phase A2 (second dry run): **PASS, nothing written; every intended write is port 1 or VLAN 3900**

Run by the lab test session; changes made through the controller's API (no browser). Build `0.3.0-alpha.1+ca6b99f`, `lab -live-switch aos-s -cx-writes -cx-vlans` without `-cx-writes-apply`, `write_ports: "1"`, `write_vlans: "3900"`, the SNMP setting on, a new state directory, the persona (`US24PRO`) adopted afresh. Service 15:03:17Z-15:14:46Z. 0 `APPLIED`, 0 `reconciling`, no audit file; the before and after probes agree. The lab's console read of the running-config at 15:20Z-15:23Z against the copy from before the pass: no difference.

| # | Change in UniFi | Verdict | Log line |
|---|---|---|---|
| 0 | adoption | **PASS** | the "NOTHING is written" notice; `vlan intent: baseline taken (0 test VLAN(s), 0 port(s))`; `intent: system_cfg baseline taken (50 matching line(s))` |
| 1 | port 1 name | **PASS** | `intent: DRY RUN 1 description="sidecar-ui" (currently "")` |
| 2 | port 1 PoE off (the name dropped) | **PASS** | `intent: ignored: port 1: setting removed but this tool never changed it, nothing to restore`; `intent: DRY RUN 1 poe="off" (currently "on")`; later a `DRIFT:` line, which in a dry run is the unapplied change itself |
| 3 | PoE auto | **PASS** | `intent: 1 poe="on" already set, nothing written`; `drift cleared` |
| 4 | a network for VLAN 3900 | **PASS** | `vlan intent: DRY RUN vlan-create vlan 3900` |
| 5 | port 1 native network 3900 with `tagged_vlan_mgmt: block_all` | **PASS** | `vlan intent: DRY RUN port-access port 1 vlan 3900 (the VLAN itself would be created first)`; one line only |
| 6 | native network back to the default | **PASS** | `vlan intent: ignored: no saved pre-change state for port 1 (not changed by this process); not restored` |
| 7 | the network deleted | **PASS with a wrong word** | `vlan intent: FAILED vlan-delete vlan 3900: VLAN 3900 does not exist: nothing to delete`: the dry run never created it. Fixed afterwards: such a delete is now a `DRY RUN` line (test on a fake) |

What else it showed:

- **`tagged_vlan_mgmt: block_all` keeps the controller from tagging the other networks** (issue #10): for action 5 it pushed `pvid=3900`, VLAN 3900 `untagged` and every other VLAN `exclude` on port 1, and stored `forward: "native"`.
- **The worker accepts its own persona's messages** after the change that makes workers act only on messages addressed to their MAC: every expected line appeared.
- **The provisioning state is not stuck.** After every change the controller shows the persona as provisioning (state 5) for 20-23 s and then connected: the persona's next inform carrying the new configuration version arrives 20-24 s after the controller's `setparam`. The persona informed about every 27 s (25 informs in 11 min 21 s) although the interval asked for was 10 s: the capture shows the controller's own replies setting `interval` to 20-24 s for this persona (the AOS-CX lab pair on the same controller is given values from 10 to 24), so the persona is obeying the controller. While provisioning, the record's top-level `uptime` read 0 in five of seven reads.
- **The SNMP values reach the controller's record**: memory 43.6-43.8 %, uptime rising correctly, PoE budget 195 W. CPU over 25 informs: 0 twenty times, 1 twice, 30 twice (two consecutive informs before any action). So the read-first order gives the low figure expected, with one unexplained 30 % episode.
- Two REST logins and two logouts (reader and writers), as in the first dry run.

### 2026-12-10: `aos-s` on the lab 5406R zl2, two line cards adopted one at a time on the isolated controller: **PASS, read-only, with findings**

Run by the lab test session; changes to nothing; the whole-chassis persona was never adopted. Build `0.3.0-alpha.1+ca6b99f`, operator account, `lab -live-switch aos-s`, UniFi Network 11.1.61 (isolated). Values read from the controller's API. The switch's log, read by the lab at 20:10Z (the buffer starts at the reload of 13:43Z): 16 REST logins and 16 logouts between 13:45:57Z and 15:27:21Z, all by the read-only account, no other REST user, and no startup-configuration line. The count includes the lab's own proof of the account and every probe of the day; it was not reconciled one by one.

Card B (`slots: "B"`, J9995A), REST session 14:56:50Z-15:16:55Z:

| Row | Verdict | Observed |
|---|---|---|
| Persona | **PASS** | USW-Pro-XG-8-PoE, `USWED76`, which the controller names "USW Pro XG 8 PoE"; not flagged unsupported or end of life |
| Adopted and connected | **PASS** | connected 1119 s unbroken; state 1 in 35 of 37 samples, 5 in two (the controller's provisioning window after a `setparam`) |
| Ports | **PASS, with a difference** | ten ports in the record: the card's eight, and the model's two SFP+ cages with no state |
| B1 | **PASS** | up, 1000, full duplex, counters rising, no errors; B2-B8 down |
| PoE on B1 | **PASS** | `poe_good` true, `poe_power` 6.80-6.90, `poe_voltage` 54.00 (the finer figure; the console said 6.7-6.8 W); `poe_class` absent |
| Device | **PASS** | uptime advancing in step; memory 27.8 %; **no CPU**, as intended for a chassis; `total_max_power` 873, `total_used_power` 6.8-6.9 |
| LLDP, MAC, client | **PASS** | one LLDP row and one address on port 1; the AP appears as one wired client of the persona on port 1, with one wired topology edge |
| Uplink | **recorded** | none: no uplink object and no port flagged, because the real uplink is on a card not shown |
| Sessions, errors | **PASS** | one login, one logout, no poll failure; the only 4xx is the operator account's `vlans-ports` 400 |

Card A (`slots: "A"`, `uplink_ports: ["A8"]`, J9993A), REST session 15:17:16Z-15:27:21Z:

| Row | Verdict | Observed |
|---|---|---|
| Persona | **PASS** | UniFi Switch Aggregation, `USL8A` ("USW Aggregation"); state 1 in 18 of 18 samples |
| Ports | **PASS** | eight SFP+ ports without PoE; 1-7 down; A8 up, 10000, full duplex, flagged as the uplink, with an uplink object whose source is LLDP |
| Transceiver on A8 | **PASS** | `sfp_found` true, `sfp_part` "SFP+DA1", a serial; vendor empty; no diagnostics (a direct-attach cable) |
| LLDP | **PASS** | one row on port 8 |
| PoE budget | **FAIL** | `total_max_power` 873 on a card without a PoE port. Fixed afterwards: the budget is not reported when the shown ports have no PoE (test on a fake, not yet run) |

Other findings: the line saying CPU is not reported for a chassis was printed again whenever another finding changed (fixed afterwards: each finding is logged when it is new); the persona reports a placeholder address as its own whatever `-device-ip` says (the address gate of issue #3, not this connector).

### 2026-12-10: `aos-s` controller-driven run on the lab J9854A, phase B (applying): **PASS, eight writes, all port 1 or VLAN 3900, each read back**

Run by the lab test session on the lab owner's word, at the lab's start time 15:45:00Z; changes made through the controller's API (no browser). Build `0.3.0-alpha.1+4b46ad0`, `lab -live-switch aos-s -cx-writes -cx-vlans -cx-writes-apply`, manager account, `write_ports: "1"`, `write_vlans: "3900"`, the SNMP setting on, a new state directory, the persona (`US24PRO`) adopted afresh on the isolated controller. Service stopped 15:59:00Z. 8 `APPLIED`, 0 `FAILED`, 0 `reconciling`, no `ignored`, `already set` or `DRIFT` line; 15 audit lines; two logins and two logouts. The lab's console reads agree at every action (table below). The switch's log for the account: two REST sessions (logins 15:44:54 and 15:45:30, logouts 15:58:54 and 15:58:55), nothing else.

| # | Change in UniFi | Verdict | Log line |
|---|---|---|---|
| 0 | adoption, three minutes untouched | **PASS** | the "NOTHING is written" notice and the two `baseline taken` lines; no `APPLIED` |
| 1 | port 1 name | **PASS** | `intent: APPLIED 1 description="sidecar-ui" verified by read-back (was "")` |
| 2 | PoE off, the name dropped | **PASS** | `intent: APPLIED 1 description="" verified by read-back (was "sidecar-ui")`; `intent: APPLIED 1 poe="off" verified by read-back (was "on")` |
| 3 | PoE auto | **PASS** | `intent: APPLIED 1 poe="on" verified by read-back (was "off")` |
| 4 | a network for VLAN 3900 | **PASS** | `vlan intent: APPLIED vlan-create vlan 3900 verified by read-back` |
| 5 | port 1 native network 3900, `tagged_vlan_mgmt: block_all` | **PASS** | `vlan intent: APPLIED port-access port 1 vlan 3900 verified by read-back` |
| 6 | native network back to the default | **PASS** | `vlan intent: APPLIED port-restore port 1 verified by read-back` |
| 7 | the network deleted | **PASS** | `vlan intent: APPLIED vlan-delete vlan 3900 verified by read-back` |

The write followed the change in UniFi by 1 to 18 s (it arrives with the persona's next inform). The name removed in UniFi, which the controller sends as its default "Port 1", was written as an empty name, as intended. Afterwards: the port override reset, the persona forgotten, the test network gone from UniFi. The controller's record before the stop: memory 43.6 %, uptime right, PoE budget 195 W, CPU 20 % at the one read taken.

One deviation from the request: the actions ran on a fixed timetable, so the console reads fell between actions by time rather than each being seen before the next action.

Console side, the lab's own timed reads (show commands only):

| Read (UTC) | On the switch | After action |
|---|---|---|
| 15:28:02 | port 1 down, no name, PoE on, untagged in VLAN 1 only; only VLAN 1 exists | before |
| 15:48:50 | name `sidecar-ui` | 1 |
| 15:50:20 | name empty (not "Port 1"), PoE off | 2 |
| 15:51:50 | PoE on | 3 |
| 15:53:20 | VLANs 1 and 3900 | 4 |
| 15:54:50 | port 1 untagged in 3900 only | 5 |
| 15:56:20 | port 1 untagged in VLAN 1 only | 6 |
| 15:57:50 | only VLAN 1 | 7 |
| 15:59:51 | as before the run | end |
| 16:00:01 | running-config before against after: no difference | end |

A finding from the switch's log, reported by the lab: seven lines "Startup configuration changed by SNMP", one per action (15:47:59 to 15:57:05). The lab reads them as the switch saving its startup configuration for each REST change. The connector sends no save request, so if that is what they mean, the switch does it by itself. **Not observed: the startup configuration itself, before or during the run**, and whether the operator-command write test earlier that day logged the same. Until it is, a write through `aos-s` is to be treated as persistent (docs/29).

### 2026-12-10: which AOS-CX field is the powered device's PoE class: **`pd_information.port.power_classification`**

A read-only look at the maintainer's home switch (CX 6300M, REST v10.18), reported through the coordinating session; nobody in this session saw it. `poe_interface` read with `depth=2`.

| Port | `pd_information.port.power_classification` | `power_mgmt.port.pse_assigned_class` |
|---|---|---|
| delivering to a Wi-Fi 7 access point (Type 3) | `Class6` | `Class6` |
| delivering to a VoIP phone (Type 1) | `Class3` | `Class3` |
| delivering to a sensor (Type 2) | `Class4` | `Class4` |
| PoE enabled, nothing attached | absent: `pd_information` is `{"pair-a": {}, "pair-b": {}}` | absent: `power_mgmt` is `{}` |

`config.pd_class_override` was false on all of them. So neither field is the port's ceiling: the first is the device's own class, the second what the switch granted. That the granted class can be lower when a port is capped is an inference, not observed.

Built on it: the AOS-CX reader fills the model's PoE class from `power_classification` for a port that is delivering (test on synthetic replies). **Not run on hardware.** Seen afterwards on the same switch, reported the same way: the reader's own request, `poe_interface` without a `depth` parameter, returns `pd_information` and `power_mgmt` inline, with `power_classification` present (`Class6` on the delivering port read). So the existing request carries the class.

### 2026-12-10: "Startup configuration changed" lines on the lab 2530 for earlier write tests (the lab's read of the switch log, 20:10Z)

| When | Our activity | Lines "Startup configuration changed by SNMP" |
|---|---|---|
| 2026-12-09 16:14-16:18Z | the write test in which every write was refused (HTTP 400, the session held at operator level); 9 logins and logouts | none |
| 2026-12-10 about 09:40Z | operator-command write test (`cx-write -type aos-s`), port name and admin state with their reverts | 4 |
| 2026-12-10 about 10:25Z | the same test resumed, PoE and the VLAN steps with their reverts | 8 |
| 2026-12-10 15:47-15:57Z | controller-driven run, phase B | 7 |

So the line appears with applied REST writes on both paths and not with refused ones. That is consistent with the switch saving its startup configuration for each applied REST change; the lines were not matched to writes one by one, and **the startup configuration itself is still not observed** (docs/19 V32, the console check the lab has agreed to arrange).


### 2026-12-10: a third party's SNMP read of a real HPE V1910-24G (JE006A), replayed through the reader: one fault found and fixed, one improvement; **nothing of this project has yet sent anything to a 1910**

What this is. The owner of an HPE V1910-24G (label JE006A; `sysDescr` "HPE V1910-24G Switch Software Version 5.20, Release 1519P06") ran Stage A of docs/33 himself on 2026-12-09: net-snmp reads (`snmpwalk -On`) of the listed standard objects with a read-only community, scrubbed by his own assistant, and sent as 28 text files with a SHA-256 each. All 28 checksums were verified twice (by the session that received them and again here). The owner's assistant states that two LLDP chassis-id values its scrubber missed were replaced by hand before the checksum was taken. The files hold no MAC address other than placeholders, no real IP address, and no name; checked here before reading them. **The read is not in the repository and is not to be added** (maintainer, 2026-12-10). It is a third party's observation: the project did not run it and cannot repeat it.

How it was used. The files were loaded into the fake SNMP agent (`snmptest.LoadWalk`) and the unchanged reader was run against it (`HP1910_WALK_DIR=<directory> go test ./internal/hp1910 -run TestReplayOfAWalk -v`), on the commit of this entry. 661 objects in the first 24 files; the reader sent 74 requests, none other than a read.

| Item | Verdict | What the switch answered, and what the reader made of it |
|---|---|---|
| Product number | **PASS** | `entPhysicalModelName` is "JE006A" alone, on two rows (the chassis and a module). `sysDescr` carries no product number. Identified as JE006A, no PoE. |
| Ports | **PASS** | ifIndex 1 to 28 are `GigabitEthernet1/0/1` to `1/0/28` (ifDescr and ifName identical), typed gigabitEthernet(117); ifIndex 29 `NULL0` (type 1) and 30 `Vlan-interface1` (type 136). 28 ports in that order, the last four as uplinks. **Whether that order is the front panel's is not confirmed by the owner.** |
| Port type | fixed earlier | No port is typed ethernetCsmacd(6). The reader as first built would have found no port; fixed in `aa44c6d` from the owner's summary. |
| Link, speed, duplex | **PASS** | Three ports up, one of them at 100 Mbit/s, all full duplex. A port without link answers ifHighSpeed 0, ifSpeed 1000000000 and duplex unknown(1); the reader gives it no speed and no duplex. |
| Autonegotiation | **PASS** | `ifMauAutoNegAdminStatus` exists per port (index ifIndex.1), enabled on all 28. |
| Counters | **PASS**, part | 64-bit byte counters and input errors read. Packet counts could not be checked: the pack did not ask for the multicast and broadcast columns. |
| Port VLAN | **PASS** | `dot1qPvid` by bridge port; bridge port number equals ifIndex on this switch. One port in VLAN 10, the rest in VLAN 1. |
| MAC table | **PASS** | `dot1qVlanFdbId` exists (4 VLANs; the index carries a non-zero time mark; the FDB id equals the VLAN id). All 32 forwarding entries placed on their ports with their VLANs, none skipped. |
| Port descriptions | **FAIL, fixed** | An unlabelled port answers `"<interface name> Interface"` as ifAlias. The reader reported it as a label, so every port would have been named that way in UniFi. Now treated as no description (`352d970`). |
| LLDP local ports | as allowed for | The table lists only the three ports with link, numbered like bridge ports, and names two of them by a MAC address and one by its interface name. The reader's match by name fails for the two and its bridge-port rule places them. |
| LLDP neighbours | **PASS**, one improvement | Three rows on two ports (two neighbours on one port), indexed by a large time mark that differs per row. All three placed on the right ports with names, port ids and one IPv4 management address (the index has a length before the address). Chassis ids of three kinds: a MAC address, a local string, and a network address (address family, then four octets), which the reader printed as hex and now prints as the address. Capabilities are one octet. |
| PoE | **PASS** | Both POWER-ETHERNET-MIB tables answer "No Such Object" on this non-PoE model; the reader does not ask for them on a JE006A. |

What this does and does not establish. It shows that the reader understands what one real V1910-24G answers for the objects that were asked, from a recording. It is not a run on hardware: timing, the agent's behaviour under the reader's GetBulk requests, anything the pack did not ask for (packet counters, discards, output errors), and every PoE model are unobserved, as are the command-line reads and all writes. The made-up switch `hp1910test.NewV1910` reproduces the shape above with invented values, and `TestReadsTheShapeOfARealV1910` holds the reader to it.

Still open with the owner: the front-panel order, and whether he agrees to Stage C (one run of `probe-switch` against the switch).

### 2026-12-10: issues #3 and #8, the lab pair in `mode: production`, **applying pass** (`0.3.0-alpha.1+7eba576`): **PASS**; a start, a forget and re-adopt, and a change of identity each wrote nothing

Reported by the lab tester step by step, 20:33Z to 21:13Z, following `agent-inbox/closed/2026-12-10-managed-readoption-production-mode-lab-test.md`. Lab-owned Aruba CX and Mist access point, isolated UniFi Network controller, `mode: production`, managed mode **applying** for both, fresh state directory. Started on the lab coordinator's word; paused after step B until the coordinating session had read the audit lines. No stop at any point. The switch and access point the config pointed at equal the lab's pins; the lab's existing test network was compared in UniFi and Mist before the start and agreed.

| Step | Applied writes | Audit lines, switch / AP | Observed |
|---|---|---|---|
| A. Start, adopt | **0** | 0 / 0 | The "another adoption ... NOTHING is written" notice for both personas, the VLAN, link, `system_cfg`, access point and LED baseline lines. No `reconciling` line. For the lab's existing test network: "already in UniFi at first start: bringing it to Mist", then "already in place, nothing written". Devices equal to the start. |
| B. Set the test settings in UniFi | 5 | 6 / 4 | The test VLAN created; the test port's access VLAN; the test port's name; the test network created in Mist; one setting on that network (`disable_uapsd`). Each with an intent and a result record, read-back verified. The devices show exactly these and no other difference. |
| C. Forget and re-adopt, same identity, service running | **0** | 6 / 4 | Switch persona, then access point persona, 3 minutes each. The notice and the baselines for each. For both test networks "already in place, nothing written". The test port still named and on its VLAN; the switch with 0 differences; Mist unchanged. |
| D. Put the port's settings back | 0 | 7 / 4 | "already in place, nothing written" and "already set, nothing written". One audit record with `applied: false, verified: true`. |
| E. Change of identity: both personas forgotten with the service running, stopped, restarted with `identity: device` and `-ack-device-identity-in-production`, the two real-MAC devices adopted | **0** | 7 / 4 | The two `WARNING: EXPERIMENT ON A PRODUCTION CONTROLLER` lines and the two `identity:` lines; the notice and the baselines for each persona; both test networks "already in place, nothing written". Devices identical after the forgets and after the adoption. |
| F. Put the port's settings back on the new device | 0 | 8 / 4 | As D. |
| G. Clean up through UniFi | 4 | 13 / 6 | The test network deleted in Mist; the port's VLAN restored; the port's name restored; the test VLAN deleted. Read-back verified in the log. |
| Final forget, service running | 0 | 13 / 6 | Devices unchanged. |

Nine applied writes in all, every one inside the request's table. Not observed anywhere in the pass: a write outside the table, a write or an audit line for the lab's existing test network, a write to any other Mist object, an out-of-scope refusal, a `FAILED` line, a burst of 4xx/5xx. Alarms, read after B, C and G: none on the isolated controller, none for the lab site in Mist; in Mist three expected configuration events for the access point after the network was created. Whether Mist sent any email, and the lab coordinator's own monitoring: not observed by the tester.

After G, read from the devices: the test VLAN gone, the test port without name or VLAN mode, the switch with 0 differences from the start over its VLAN list and all ports (admin state and PoE included); the test network gone from Mist and UniFi; Mist equal to the start. Nothing had to be removed by other means. The two real-MAC records are no longer listed in the controller.

**What this shows.** With managed mode applying on the path a production install takes: a start on an empty state directory, a forget and re-adopt with the service running, and a change of the persona's identity to the real device's MAC each wrote nothing to the switch or to Mist and removed nothing from them. Settings put back in UniFi afterwards were found already in place. This closes what issue #8 expected, and is the first applying run of `identity: device` with the production override.

**Not shown.** Any of this against a controller that also sees the real devices as clients (the lab controller is isolated): so nothing here speaks to `CLIENT_IP_CONFLICT` or to the address hold. A re-adoption found at start with a state directory from an earlier adoption of the **same** identity was not a separate step (E's restart found a new identity). A network handed over with `takeover_ssids`.

Small findings, none a defect of the fix:
- The switch VLAN path writes an audit record for a no-change result (`applied: false, verified: true`); the Wi-Fi path writes none.
- The undo of a port's VLAN is one audit record, `phase: revert`, with `verified: false`, while the log line says "verified by read-back" and the device confirms it. The audit record understates it.
- The audit record of a VLAN delete has an empty `name`.
- A VLAN the service creates is named by the service on the switch, not with UniFi's name for the network.
- After a re-adoption the VLAN baseline counts no ports although the device still holds the port's VLAN: the controller no longer lists it. Designed: UniFi and the device disagree until the setting is put back.

Restore, read back by the tester: the lab's usual pair running on its usual lab-owned build, both personas connected, its 11 port overrides and three radio widths back, UniFi's networks equal to the record taken before the run. That older build again applied the controller's defaults on its own adoption and then the restored values (PoE on one port on, then off; the 6 GHz width changed, then back): the lab-owned behaviour, not this build.

### 2026-12-10: V32, is an `aos-s` write persistent: **yes, the switch saves its startup configuration at once, by itself**

Run by the lab test session at a time the lab gave; console reads by the lab. J9854A (YA.16.11.0032), build `0.3.0-alpha.1+7eba576`, manager account, `write_ports: "1"`, `cx-write -config <file> -type aos-s -port 1 -set description=<value> -ack-write-access`.

| Step (UTC) | Verdict | Observed |
|---|---|---|
| Console before, 21:16:30 | recorded | running and startup do not differ; port 1 has no name in either |
| 21:36:00 dry run, `description=sidecar-v32` | **PASS** | `DRY RUN: would set description to "sidecar-v32". Nothing was written.` |
| 21:37:01 the same with `-apply`, no revert | **PASS** | `APPLIED and verified by read-back (previous value "")` |
| Console after the apply, 21:37:43 | **persistent** | the STARTUP configuration has port 1's name, the running configuration the same, `show config status` says running matches saved; one new log line "Startup configuration changed by SNMP" stamped 21:37:00 on the switch's clock (the two clocks differ by some seconds, not measured) |
| 21:40:00 `description=` with `-apply` | **PASS** | the empty value is accepted: `APPLIED and verified by read-back (previous value "sidecar-v32")` |
| Console after the clear, 21:40:44 | **persistent** | port 1 unnamed in both configurations, running matches saved; one more log line, stamped 21:39:59 |
| Running configuration, before against after | **PASS** | no difference |

One login and one logout per command; four audit lines. The connector sends no save request, so the switch does this itself for a REST change. The log held 24 such lines before, 25 after the dry run and the apply, 26 after the clear: exactly one per applied write and none for the dry run. With the earlier runs of the day (4, 8 and 7 lines for their applied writes, none for a run whose writes were all refused) the pattern is one line per applied write throughout.

### 2026-12-10: issue #9, a persona forgotten while its service was stopped recovers by itself (`0.3.0-alpha.1+2855215`): **PASS**; two controller restarts did not reset the adoption; a restart that answers HTTP 400 or 503 was not produced

Reported by the lab tester, 21:51:19Z to 22:13:10Z, following `agent-inbox/closed/2026-12-10-forgotten-while-stopped-recovery-lab-test.md`. Build: `next` at `285521558013419acebcfd1fa132d45a2ccb2e3e`. Isolated UniFi Network 11.1.61, the lab pair in `mode: lab`, lab-owned, managed and applying, the switch persona only, a fresh state directory, started with `lab`. Run inside the tester's standing approval; the lab owner was told. No stop. MACs masked by the tester.

| Step | Verdict | Observed |
|---|---|---|
| 1. Adopt | **PASS** | Adopt sent 21:54:50; `adoption handshake complete -> CONNECTED` 21:55:06. The adoption file is `<state-dir>/<mac>.json`: the request said `<state-dir>/adoption/`, which is where `run` puts it (`run.go`), not `lab -state-dir`. |
| 2. Stop, forget | **PASS** | Service stopped 21:57:37, forget sent 22:00:30 (the tester's driver broke after the stop, so about 3 minutes later, not seconds). The persona left the device list at the next poll, 1 s; no "deleting" state. |
| 3. Start, recovery | **PASS**, in the expected order | Started 22:00:31: `restored adoption from the state store`; `inform: HTTP 400`; `inform got 400` on every inform, every 10 s; `still HTTP 400 (7 in a row, 1m0s)` and so on each minute to `(31 in a row, 5m0s)` at 22:05:31; at 22:05:31 `the controller no longer accepts this device's adoption key (HTTP 400 for 31 informs in a row, 5m0s) ... Back to PENDING with the default key`; 22:05:41 `inform: HTTP 404 (nothing queued)`. Adoption file gone at 22:06:00. No `setdefault received` line. |
| 4. Adopt again | **PASS** | Listed as pending 29 s after the "no longer accepts" line. Adopt sent 22:06:00; `inform: HTTP 200 after 2 x 404` 22:06:02; `adoption handshake complete -> CONNECTED` 22:06:12; the adoption file back with other content. The state directory was not touched. |
| 5. Statuses before the reset | **only HTTP 400** | 22:00:31 to 22:05:31: 31 informs, all HTTP 400; no other status, no transport error. |
| 6. Managed mode | **PASS** | 22:06:12 the lab-owned notice (`this switch persona's adoption is not the one the remembered controller state belongs to ... This device is LAB-OWNED and mirrors the controller`). Then `vlan intent: reconciling 4 VLAN(s) and 0 port(s)`, all four already on the switch; `intent: reconciling 53 setting(s)`, ports 1/1/1 to 1/1/23 `poe="on" already set, nothing written`. Nothing APPLIED after step 4: the step 1 adoption had already written the one default (21:55:07 `APPLIED 1/1/10 poe="on" verified by read-back (was "off")`). One refused line at each adoption: `ignored 1/1/24 poe="on": writeguard: operation denied by policy: port 1/1/24 is an uplink or a LAG member and is never writable`. Mist was not in the run. |
| 7. Controller restart, twice | **PASS** | The Network application only, restarted inside the controller's container. Restart 1 at 22:08:16: API out 35 s; three informs failed (22:08:22, :32, :42), all `connection reset by peer`; `controller UNREACHABLE` 22:08:42; `inform: HTTP 200` and `controller reachable again` 22:08:52. Restart 2 at 22:11:45: API out 32 s; three informs failed, the same error; UNREACHABLE 22:12:13, reachable again 22:12:23. HTTP statuses during both: 200 only; no 400, 404 or 503. No "no longer accepts" line, no handshake line, no `setdefault`; the adoption file unchanged (same digest and time); 0 pending entries in UniFi; audit lines unchanged. |
| 8. Restore of a backup | **skipped** | No backup of the isolated controller taken with the persona adopted under its present key. |

Also seen, not in the request: during the five minutes of step 3 the persona logged `controller UNREACHABLE (3 informs in a row without a valid answer)` at 22:00:51 and `controller reachable again` at 22:05:41. A forgotten persona reports the controller as unreachable while the controller is answering it with 400. That is how the reachability state has always counted a 400; not changed here.

Clean-up, read back by the tester at 22:22:15Z: the test persona forgotten with the service running (`setdefault received, factory reset, back to PENDING`), the service stopped, the adoption file gone; the pending entry stayed in UniFi's list for 173 s after the stop. The usual pair restored: both personas connected, 11 overrides and the widths as before, switch 0 differences, Mist equal. No capture was shared.

What this shows and does not:
- On 11.1.61 a persona forgotten while stopped is answered HTTP 400 and nothing else, recovers after five minutes without the state directory being touched, and is adopted again. In managed mode the adoption that follows is a new one.
- A persona informing with the default key after this reset is listed for adoption (29 s).
- **The margin against a restarting controller was not exercised.** Both restarts gave connection resets only, for about 30 s; a restart that answers 400 or 503 for a while was not produced. The only such observation remains the self-update of 11.1.61 to 11.1.65 (one 503, refusals, a timeout).
- Not observed: any other controller version; a restore of a backup; a migration; a `mode: production` pair in this test; the access point persona; the test service's logout from the switch (its log has no logout line at stop).

### 2026-12-10: issue #3 on the home bed, way A (`0.3.0-alpha.1+4a78704`): **PASS**: both personas use their real device's MAC and report its real address, one record each, no alarm in 30 minutes; left running for the soak

Reported by the homelab test session part by part, about 21:35Z to 23:45Z, following `agent-inbox/open/2026-12-10-device-identity-home-procedure.md`. Nobody in this session saw the install. Production UniFi Network controller on a gateway that is also the DHCP server; Aruba CX and Mist access point; `mode: production`, managed mode on and applying for both, two handed-over Wi-Fi networks. Reads from the controller, the service and the devices themselves (the switch and Mist).

**Before anything.** Copies of the binary (0.2.1), config, unit and state directory; both personas' controller records saved on the host. The two household networks compared in UniFi and Mist setting by setting, passphrase included: no difference.

**Part 1: 0.2.1 to the alpha, nothing else changed: PASS.** No "another adoption" notice (the existing binding files were honoured; the remembered state was restored). Both household networks "already in place, nothing written". Reads at +2, +10, +30 min: both personas connected, `cfgversion` unchanged, no client record for the real devices, the real MACs still declared from 2026-12-09, the gateway-to-switch port number unchanged, no alarm, **no applied write**, the devices identical to the reference.

**Part 2: the switch persona takes the real switch's MAC: PASS.**

| Step | Observed |
|---|---|
| Forget, service running | The real switch did **not** reappear as a client between the forget and the new adoption. |
| Config and unit; start | The banner said `DRY RUN` for the switch before anything was adopted. The override warning, the `identity:` line and the address-hold line. The unit needed `-seed-file` in place of `-mac`. |
| Adopt | Connected in 35 s. The "another adoption ... NOTHING is written" notice and the VLAN, link and `system_cfg` baselines. No applied write, no alarm. The service's rename gave the new device the switch's hostname (a controller write, the existing rename feature). |
| +2, +5, +10 min | One switch device, with the real MAC and one `ethernet_table` row; a placeholder address; no client record for either real device; `uplinkPortNumber` the gateway's port; devices identical to the reference. |
| Put back both port overrides through the controller API, apply flag off | All 23 port-VLAN and link audit rows are dry-run rows with `verified: true, applied: false`: the values match what the switch has, the trunk included. |
| Apply flag on, restart (22:26Z) | No new-adoption notice, no applied write. |
| The hold | Ended 22:41:36Z, 15 minutes after that restart, not after the adoption: the restart had started it again (a defect, fixed after this test). |
| On the real address | From 22:41:36Z to the part 3 restart at 22:59:09Z, about 17 minutes: **no alarm** (read at 22:43Z, 22:45Z, 22:52Z), no client record for the real switch. |

**Part 3: the access point persona takes the real access point's MAC: PASS.**

| Step | Observed |
|---|---|
| Forget, service running | **The real access point reappeared as a client 4 s after the forget, with its real address,** and was still listed just before the adoption. The persona being forgotten was on a placeholder. |
| Config and unit; start | The banner said `DRY RUN` for the access point. The second warning, `identity:` and hold lines. |
| Adopt | Connected in 41 s. The notice, the LED and access point baselines, both household networks checked and in place. **The real access point's client record was gone by +2 min.** |
| +2, +5, +10 min | One access point device, with the real MAC; no client record for either real device; all wireless clients attributed to it; both port numbers on the switch-to-AP edge; no alarm. |
| Put back, apply flag off | Name and LED already matched; two radios matched. The 6 GHz width did not: the old persona's record held one value, UniFi's default is another, Mist runs a third. Per the request the tester set UniFi to the value Mist runs. Nothing was written. |
| Apply flag on, restart (22:59:09Z) | No new-adoption notice, no applied write in any audit file, Mist's radio configuration unchanged. Both holds started again. |

**Both real addresses live.** The switch persona began reporting its real address at 23:14:23Z and the access point persona at 23:14:27Z.

| Read | 23:09Z (before) | +2 min | +10 min | +30 min (23:44Z) |
|---|---|---|---|---|
| Devices | One switch, one access point, both with the real MAC; none with a virtual MAC | same | same | same |
| Client record for a real device | none | none | none | none |
| Alarms, `CLIENT_IP_CONFLICT` | none | **none** | **none** | **none** |
| Address each persona reports | placeholder | the real one, both | the real one, both | the real one, both |
| Gateway-to-switch port number; switch-to-AP edge | the gateway's port; both numbers | same | same | same |
| Gateway and the other adopted device | unchanged | unchanged | unchanged | unchanged |
| Applied writes | 0 | 0 | 0 | 0 |
| Switch and Mist against the reference | identical | identical | identical | identical |

`doctor` 11/11 OK at the last three reads. `/healthz` gave one 503 at 23:09Z at a switch poll boundary and recovered on the next poll (seen once before in part 1, then attributed to the tester's own helper).

**What this shows.** On a production controller that sees the real devices, with managed mode applying: a persona whose identity is its real device's MAC is the controller's only record of that device, the client record does not exist while it is adopted, and it reported the device's real address for 30 minutes (the access point) and for 17 plus 30 minutes (the switch) without `CLIENT_IP_CONFLICT`. The same setup without it raised the alarm at 154 s on 2026-12-09. The upstream port number is shown. Nothing was written to the switch, the access point or Mist by the change of identity or by putting the settings back.

**Not shown.** More than 30 minutes; a DHCP renewal; a restart of the controller; whether the 15-minute hold is needed at all for way A (the access point's client record went within 2 minutes of adoption; the switch's never came back). The soak is to cover the first two: the install is left on `4a78704` with both identities, both apply flags and the override flag; the tester gives the DHCP lease as 24 hours, so half of it has passed at about 11:15Z on 2026-12-11.

Findings for the code and the docs: the hold restarts at every restart (fixed, `3bdebba`); `-mac` must become `-seed-file` in a `lab` unit; a dry run logs `DRY RUN` whether or not the value is already in place.

### 2026-12-11: issue #5, a hypervisor as a further switch persona, with synthetic devices (`cmd/topoprobe`, `2855215`): the design draws; an edge to an uplink-flagged port breaks the switch persona's own uplink

Reported by the lab tester, 2026-12-10 22:26Z to 2026-12-11 00:30Z. Request `agent-inbox/closed/2026-12-10-hypervisor-topology-probe.md`. `cmd/topoprobe` built from `next` at `285521558013419acebcfd1fa132d45a2ccb2e3e`; isolated UniFi Network 11.1.61; synthetic devices only, every MAC `02:ab:78:*`: `:00:01` gateway (`UXGENT`), `:00:02` switch persona (`USWF001`, uplink port 25), `:00:05` virtual switch persona (`USL48B`, uplink port 48) on switch port 2, `:00:97` stands for the hypervisor host, `:01:01` to `:01:03` for guests, `:01:fe` for a MAC the hypervisor does not account for. No switch, access point, hypervisor or vendor cloud contacted. Reads: `/v2/api/site/default/topology`, `stat/sta`, `stat/device`, alarms and `server.log`. Each variant held for six informs of every device unless said. 0 alarms and 0 critical log entries in every read. The controller was left with no probe device or client (read back). The tester's own lab pair is adopted on the same controller and was not touched.

**Not observed in any run: the topology page in a browser.** Everything below is from the API.

| Run, variant | Verdict | Observed |
|---|---|---|
| H0, `-hypervisor flat` | **PASS** (reproduces the issue) | Four `CLIENT` vertices (host and three guests), each `WIRED` to the switch persona, `uplinkPortNumber` 2; no node between. `sw_mac` the switch persona, `sw_port` 2, `sw_depth` 1. Read after 12 to 13 informs. |
| H1 `baseline`, `-hypervisor vswitch` | **PASS**, except the depth | Edge switch persona port 2 to virtual switch port 48, `WIRED`. Host and guests below the virtual switch on its ports 1 to 4, `sw_mac` its MAC; no client on switch port 2. The switch persona's `downlink_table` holds the virtual switch on port 2; the virtual switch's uplink is `lldp_uplink`, `uplink_remote_port` 2. |
| `sw_depth`, every read of every run | **FAIL** against the request | 1 for every client, the same as in H0; `uplink_depth` 1 for both the switch persona and the virtual switch. The request expected one more below the virtual switch; that was an inference from `R-PVE-1`. Not explained. |
| H1 `vswitch-no-upstream-lldp` | **No difference from baseline** | The edge and the `downlink_table` entry stay without an `lldp_table` row on the switch persona. This is the shape the service sends. |
| H1 `vswitch-lag` | **No difference from baseline** | The second member (switch port 3) is up and nothing is drawn on it. |
| H1 `vswitch-lag-uplinks` | **The switch persona's own uplink breaks** | The edge to switch port 2 and the clients stay. But the switch persona's uplink `port_idx` goes from 25 to 2 (`uplink_mac` still the gateway, `uplink_source: legacy`), its `downlink_table` empties, and the gateway-to-switch edge is removed 27 s after the change (`server.log`: "removed topology link"). Back at baseline the uplink returned after 18 s and the edge after 53 s. |
| H1 `vswitch-lag-other-member` | **The edge does not move** | Still switch persona port 2 to virtual switch port 48; the virtual switch's `uplink_remote_port` stays 2. Only the switch persona's `downlink_table` moves to port 3. No client moved or lost. |
| H1 `vswitch-port-is-uplink` | **Breaks the switch persona's uplink, and leaves residue** | A reverse edge virtual switch port 48 to switch persona port 2 appears; the gateway-to-switch edge goes; the switch persona's uplink becomes the virtual switch (`port_idx` 2, `uplink_remote_port` 48). At the next baseline the gateway-to-switch edge carried port 48 and the switch persona kept `uplink_remote_port` 48: cleared only by forgetting everything and adopting again. |
| H1 `vswitch-guests-upstream`, 1, 5 and 10 minutes | **PASS** | No difference from baseline at any read; no client moved. The 1-minute read was after two informs. |
| H1 `vswitch-stray-upstream` | **The stray MAC is drawn below the virtual switch, and stays** | `:01:fe`, listed only on the switch persona's port 2 beside the virtual switch, appears after 10 s as a client of the VIRTUAL switch: `sw_mac` its MAC, `sw_port` null, edge `uplinkPortNumber` 0. Not on switch port 2. It stayed at the next baseline; cleared only by forgetting everything. |
| H1 `vswitch-shared-port` | **FAIL** | The clients stay on `sw_port` 1 to 4 although the virtual switch then reports its ports 2 to 4 down and all four MACs on port 1. It ran after a normal baseline, so the controller may be keeping a port it had learned; not separated. |
| H1 `vswitch-guest-names` | **PASS** | `hostname` `guest-01` to `guest-03` on the guests, `name` null; the host's `hostname` null. No gateway on this controller knows these clients. |
| After H1, probe stopped 2 minutes | Observed | Devices state 0; every edge and the four clients (with hostnames) still present; the switch's `downlink_table` empty. |
| H2, `-vswitch-host interface`, `vswitch-guests-upstream` | **PASS**, not run as written | At 2 minutes `:00:97` is still a client on port 1 and the persona's `ethernet_table` has `eth1` with it; at 5 and 10 minutes it is in neither `stat/sta` nor the topology, three guests below. It left 2 min 25 s after the persona connected and did not return, although the switch persona still listed it. Its known-client record (`rest/user`) remained. It followed a baseline-only H1: see the probe's limit below. |
| H3, `-vswitch-host identity` | **PASS** | The persona is device `:00:97`; no client row for it; edge switch persona port 2 to `:00:97` port 48; guests on its ports 1 to 3. Same at 5 minutes. |
| H4, `-guests 50` | **PASS**, with one FAIL | 51 clients on ports 1 to 47 and 49 to 52, all below the virtual switch, all devices state 1 throughout. **No topology edge for `:00:97`**, although its vertex and `stat/sta` row (port 1) exist. |
| H5, `USMINI`, uplink port 5 | **PASS**, with the same FAIL | Edge switch persona port 2 to virtual switch port 5; guests on ports 2 to 4; no topology edge for `:00:97`. H4 and H5 followed H3, where that MAC had been a device; whether that is the cause was not tested. |

Also observed:

- `has_unknown_switch` was already true on this controller before the probe started, so it says nothing in this run.
- `server.log` at each adoption of the virtual switch: one "Wired Client '...' connected, but no port provided" per client, and "PoE port validation failed ... UPLINK_NOT_SUPPLYING_POWER" for the virtual switch on the switch's port.
- Undo: after a forget with the devices connected, the device, client and known-client lists are empty at once; the topology API keeps the device vertices in state 8, without edges or clients, for 2 to 2.5 minutes.
- **A limit of the probe:** it keeps no adoption key across a restart, so a restarted probe is rejected ("used default key in PENDING / INFORM_ERROR state, reject it!"). H2 as written (restart with another flag, nothing forgotten) hit that. It was redone after a fresh H1 baseline by sending the adopt command again for the three devices, which the controller accepted in 14 s ("re-adopted after a reset, authkey replaced").
- Stop conditions: no MAC outside `02:ab:78:*` in any probe log; no 4xx/5xx after adoption other than the H2 rejection.

What this shows, for synthetic devices on 11.1.61 with a synthetic gateway:

- **A further switch persona is drawn between the switch port and its clients**, and the edge needs no `lldp_table` row on the switch persona. The virtual switch's own report is enough.
- **An edge to a port the switch persona flags as an uplink must not be made.** In both variants that did it the switch persona lost its uplink to the gateway, and in one the damage outlived the variant. The service refused a named uplink port already; it now also never names an uplink-flagged member of an aggregate.
- **A MAC the switch persona lists beside the virtual switch is drawn below the virtual switch**, not on the switch port, and stays there. So whatever the switch persona still lists on that port ends up below the persona in the controller.
- **Once the controller has an edge to one port, naming another member does not move it.**
- **The host's own MAC can be the node**: declared as a second interface (as for issues #1 and #3) or as the persona's identity, its client record goes.
- **The controller keeps a `hostname` sent in a `mac_table` row** when nothing else names the client.

**Not shown:** anything with a real UniFi gateway, which also sees every guest; the web page; real MAC tables with VLANs and ageing; more than 10 minutes; why the depths do not change; why H4 and H5 drew no edge for the host; `vswitch-shared-port` from a fresh adoption.

### 2026-12-11: issue #3 on the home bed, way A soak (`0.3.0-alpha.1+4a78704`): **PASS** after 12 hours on the real addresses

Reported by the homelab test session at 11:25Z; nobody in this session saw the install. The service had run without a restart since 22:59Z on 2026-12-10 (12 h 26 min) and both personas had reported their real addresses since 23:14Z (12 h 11 min). Nothing was changed for the read.

| Read | Observed |
|---|---|
| Devices | One switch and one access point device, each with its real device's MAC, adopted and connected. None with a virtual MAC. |
| Client records | None for either real device, by MAC or by address, in the active client list, the known-client list and the 24-hour client history. |
| Alarms since 23:14Z | None: no `CLIENT_IP_CONFLICT`, no other critical entry, no device alert. |
| Personas | Each shows its device's real address; one `ethernet_table` row each; every inform answered since the start (about 2,600 in a row each). |
| Topology | The gateway-to-switch edge carries the gateway's port number; the switch-to-AP edge both numbers. |
| Gateway and the other adopted device | Unchanged. |
| Service | 0 restarts; `doctor` 11/11 OK; 0 poll failures; **audit log line counts unchanged, 0 applied writes**. |
| Switch and Mist, read directly | Identical to the reference of 2026-12-10 (the two overridden ports, the VLAN list, the two household networks, radio widths, LED). Mist's own radio management changed one radio's transmit power overnight; not this service. |

**DHCP renewal: inferred, not read.** Neither the controller nor Mist exposes the lease timer. The lease is 24 hours and the access point has been up for four days on DHCP, so at least one half-lease renewal fell inside the 12 hours; its address did not change and no client record or alarm followed. The switch's management address is static.

A finding outside the test: `/healthz` answered 503 for a few seconds before many Mist polls, with no poll failure. The tester traced it to the health page judging the access point's source by the configured one-minute limit while the poll is 60 s with jitter. Confirmed in the code and fixed in the commit that adds this entry.

Not shown: a controller restart; a restart of the service under the fixed hold clock (`3bdebba`); way A with a connector other than AOS-CX and Mist. The install then moves to a newer build for another test, so this is the end of the soak on `4a78704`.

### 2026-12-11: issue #5, a hypervisor persona below a GATEWAY port, with synthetic devices (`cmd/topoprobe`, `2996591`): the edge is drawn; the port number needs the host's LLDP and the host's MAC on the persona together

Reported by the lab tester from the run's own log on the test host: the run was made on 2026-12-11 01:07Z to 01:46Z by a helper that failed before reporting, and was read at 11:38Z. Request `agent-inbox/closed/2026-12-11-hypervisor-gateway-port-probe.md`. `cmd/topoprobe` built from `next` at `29965911fcf426dddf7a5389926a75805862b95c`; isolated UniFi Network 11.1.61; synthetic devices only, every MAC `02:ab:78:*`: `:00:01` gateway (`UXGENT`), `:00:02` switch persona on gateway port 2, `:00:05` virtual switch persona (`USL48B`, uplink port 48) naming gateway port 3, `:00:97` for the hypervisor host, `:01:01` to `:01:03` for guests. Flags `-hypervisor vswitch -hypervisor-upstream gateway`. Each run a fresh adoption; reads after six informs of every device, except the G2 baseline reads, timed from the connected state. In every read: 0 alarms; the switch persona's own edge to the gateway unchanged (gateway port 0 to switch port 25); `sw_depth` and `uplink_depth` 1; no 4xx/5xx after adoption; no MAC outside `02:ab:78:*`. The controller was left clean (read back twice). **Not observed: the topology page.**

| Run, variant | Verdict | Observed |
|---|---|---|
| G1 `baseline` (host a client of the persona) | **PASS** | Edge gateway to virtual switch, `WIRED`, upstream port 0; the virtual switch's `uplink_remote_port` absent, `uplink_source: lldp_uplink`. All four clients attributed to the virtual switch, its ports 1 to 4. |
| G1 `baseline`, the host's edge | **FAIL** against the request | The three guests have topology edges; the host has none, although its vertex and its `stat/sta` row (port 1) exist. On a clean controller. In G2 a guest on the same port 1 had its edge, so it is not the port. Not explained. |
| G1 `vswitch-gw-host-lldp` (the gateway's `lldp_table` names the host on port 3) | **No difference** | The host's LLDP does not supply the port number while the host is only a client. |
| G1 `vswitch-gw-control` (the gateway's row names the persona itself; not possible on a real network) | **PASS** | 18 s after the change: edge gateway port 3 to virtual switch port 48, `uplink_remote_port` 3. |
| G1, back to `baseline` | Sticky | Port 3 stays although the gateway's row is gone, as in the issue #1 run. |
| G2 `baseline`, `-vswitch-host interface`, at 2, 5 and 10 minutes | **PASS** | The host never becomes a client: no vertex, no `stat/sta` row, no known-client record. The virtual switch's stored `ethernet_table` has `eth1` with the host's MAC. Edge with upstream port 0. Three guests below on ports 1 to 3, each with its edge. |
| G2 `vswitch-gw-host-lldp` | **PASS** | 18 s after the change: upstream port 3, `uplink_remote_port` 3. Sticky back at baseline. |

On the G2 result: the controller's stored copy of the gateway's row then reads the persona's own MAC as chassis id. The probe sent the host's MAC (`cmd/topoprobe/main.go`, the `vswitch-gw-host-lldp` case); the controller rewrites the stored chassis id to the device that owns that MAC, as it did in the issue #1 run of 2026-12-09.

What this shows, for synthetic devices and a synthetic gateway:

- A further switch persona can hang below a gateway's port: the edge is drawn and its clients are attributed to it.
- The upstream port number is missing unless the gateway hears the host's LLDP **and** the host's MAC is declared on the persona. Either alone does nothing.

**Not shown:** anything with a real gateway, which attributes the guests to its own port; the page.



### 2026-12-11: 1820-8G persona, the 24-hour look: 13 h 16 min connected at a 23 s poll, then the whole site unreachable from the service host; most items not observed

Reported by the rr test session, read-only, identifiers removed. Build `controller-sidecar 0.3.0-alpha.1+c13e612`, `poll_seconds: 20`, running since 2026-12-10 12:15:39Z. Looked at 11:46Z.

**The site has been unreachable from the service host since 01:31:53Z.** Every other node at that site left the overlay at about 01:32Z and the site's monitoring marks all nine devices there down between 01:28Z and 01:33Z, while the service host reaches its own site and the Internet. So it is the site or its path, not the service; the cause is not established. The service was left running.

| Item | Verdict | Observed |
|---|---|---|
| Service | **PASS** | Active, no service restart, about 11 MB; `/healthz` 503 and state UNREACHABLE, correctly, during the outage. |
| Poll period at `poll_seconds: 20` | **PASS** | 2061 successful polls in the 13 h 16 min before the outage: one about every 23.2 s. |
| Poll failures before the outage | noted | Three single ones (16:33Z, 16:47Z, 17:20Z), each a different table, each `no reply ... after 3 attempt(s)`, each recovered at the next poll; seven `telemetry stale=true` lines (snapshot age 1 m 0 s to 1 m 17 s) between 16:30Z and 16:52Z and none at other times. The 60 s build had no such failure in 21 hours. Too few to call strain on the switch's agent, and the cluster may equally be the path. |
| Connection | **PASS** until the outage | CONNECTED continuously from the start to 01:31:53Z (13 h 16 min). Commands: `noop` 2159, `setparam` 1; no `upgrade`. |
| Behaviour in the outage | **PASS**, with a known lag | The `state=` lines say UNREACHABLE (the fix of `175e66d`, seen working). 1272 failed informs about 29 s apart, with no backoff; polls back off to about 15 minutes apart (46 failed in a row). When the site returns, the first fresh snapshot can be up to about 16 minutes after the controller answers. |
| Rate series, the switch's `snmpInSetRequests`, the controller's record, alarms | **not observed** | The controller and the switch are both unreachable. |

To be completed by the tester when the site is back: the rate series, the switch's set-request counter, the controller's record and alarms.
### 2026-12-11: Aruba access points in the work lab, inventory without sign-in: no Instant AP can be tested as things stand

Reported by the lab test session (step 0 of `agent-inbox/open/2026-12-09-aruba-instant-ap305-read-test.md`). Nothing was sent to any access point and nothing was signed in to. Sources: the lab's own records, the test host's routing table and neighbour cache, and one LLDP read on the tester's own lab switch. Versions and modes are the records' or LLDP's, not read from the devices.

| | Model | Mode | Software | Serves | Sign-in available | Reachable from the test host |
|---|---|---|---|---|---|---|
| A | AP-305 | Instant, alone | AOS 8 Instant, build not known | not known | no: the unit of 2026-12-09 that refused three passwords | same VLAN; not seen up since 2026-12-10 |
| B | AP-325 | Instant image | AOS 8 Instant, build not known | not known (a PoE load for a wired demo) | none recorded | no |
| C | AP-305 | campus AOS 8 image, no controller, no address | not known | nothing expected | none | no |
| D | AP-305 | Central-managed, AOS 10 | 10.8.1.1 | a demo network others use | Central only | no |
| E | about 16 APs, 5xx/6xx/7xx series | Central-managed, AOS 10 | mostly 10.8.1.1 | lab and office Wi-Fi in daily use | Central only | no |
| F | 5 x AP-503H | Instant, not assigned to Central | not known | not known | none | no |

Result: the Instant read test **did not start**. It needs the lab to recover A to a known password, to give a sign-in and a path for B or one of F, or to put another Instant AP on the test host's network. D and E are not for the `aruba-instant` or `aruba-aos8` readers at all (AOS 10 under Central). The lab's answer the same day: none of those today (recovering A needs a hand on its reset button or console and nobody is in the room; no other Instant AP that serves nobody has both a sign-in and a path). It may say later whether one of the AP-503H could be reached. Corrected by the lab's own read at 11:59Z: row F is out of date. The five AP-503H were converted to AOS 10 on 1 December and their switch ports are down, so they are not Instant APs. The only Instant-mode APs in the lab are A and B. docs/19 V19 to V21 unchanged: not run.

### 2026-12-11: issue #3 on the home bed, a restart on a build with the fixed hold clock (`0.3.0-alpha.1+7e473b8`): PASS as far as one restart can show

Relayed by the coordinating session from the homelab tester and the hypervisor session (part A of the hypervisor test, issue #5); this session saw neither the install nor the report itself. The install moved from `4a78704` to `7e473b8`, which contains the hold-clock fix (`3bdebba`) and not yet the new default identity (`82f5a42`); its config sets `identity: device` for both personas. Nothing else changed.

Observed: both personas connected throughout, 0 restarts, **no "another adoption" notice**; placeholder addresses for 15 minutes, then both real addresses again by the +30 minute read; two `address-hold-*` files saved; 0 applied writes; 0 alarms; `/healthz` 200 at every read; the uplink unchanged.

What this shows: the build with the fix behaves on a production controller, the one full hold the changelog predicts for its first start happened, and returning to the real addresses raised no alarm a second time.

**What it does not show: the fix itself.** The old clock also held for 15 minutes after any restart, so one restart cannot tell the two apart. The fix is seen only at a **second** restart of this build: mid-hold it must keep the time already served, and after the hold it must report the real addresses at once, with the log line saying the hold had ended before the start. Not observed. Also not read: the exact time the hold ended.

### 2026-12-11: `aruba-aos8` against a virtual Mobility Controller 8.13.3.2 with no access points (`a0006ad`): sign-in, logout and the `showcommand` shapes are as built; nothing about radios or clients

Reported by the lab test session, following `agent-inbox/closed/2026-12-11-aruba-aos8-vmc-read-test.md`. Build `controller-sidecar v0.3.0-alpha.1-63-ga0006ad` from `origin/next`. One EVE-NG lab made for the test, one Mobility Controller VMC node (`AOS-8 (MODEL: ArubaMC-VA), Version 8.13.3.2 LSR`), standalone, no access point, no licence, no Conductor. The first real ArubaOS 8 device any of this code has met. The sidecar sent `POST /v1/api/login`, `GET /v1/configuration/showcommand` and `GET /v1/api/logout`, and nothing else.

| Step | Verdict | Observed |
|---|---|---|
| 1. CLI | **PASS** | Version as above. `show web-server profile`: user session timeout 900 seconds (as the documentation says), absolute timeout 0, TLS 1.2 and 1.3, 25 concurrent clients. `show ap active` and `show ap database` print their titles, column headers and `Num APs:0` / `Total APs:0`. The Active AP Table's columns are the documented ones, with `Radio 0`, `Radio 1` and `Radio 2` columns. |
| 2. Certificate | **PASS** | A fingerprint was returned on 4343 and pinned. TLS 1.3, `TLS_AES_256_GCM_SHA384`. The factory certificate cannot be verified by name (verify code 21), which is why the pin is needed. |
| 3. `probe-shape`, admin, eight commands | **PASS** | Every reply HTTP 200 and a JSON object. An empty table is **its title as a key with an empty array, beside `_meta` (array of strings) and `_data` (array of strings)**. A command naming an access point that does not exist answers **the same empty table, not an error**. `show version` answers an object with **`_data` only**. |
| 4. The same as a `read-only` account | **PASS** | It signs in to the API and runs all eight commands; output byte-identical to step 3. |
| 5. `run` with an AP name the controller does not have | **PASS** | Stopped in under a second, exit 1: `aruba-aos8: reading the access point's identity: aruba-aos8: the controller lists no active access point with the name given as ap_name`. No persona started. (That nothing was sent to a UniFi controller was not captured; the evidence is the immediate exit.) |
| 6. Sessions left behind | **PASS as far as it goes** | `show loginsessions` straight after step 5 lists only the tester's console. **Not established:** that this table lists API sessions at all, so "logged out" is not proven by it. |
| 7. One wrong password | **PASS** | `aruba-aos8: login failed (HTTP 401): wrong user or password, or the controller's 64 sessions are in use`. |
| 8. Clean-up | done | Node stopped; the lab kept. |

What it settles (docs/30, "What is not verified"):

- The login form, the `UIDARUBA` token, `showcommand` and logout work as the developer pages describe, on 8.13.3.2, with a pinned factory certificate.
- The reply envelope is the documented one for these AP commands: title key, list of rows, `_meta`. A `_data` key the documentation's example does not show is always present; the reader ignores keys that start with `_`, which is right.
- **A `read-only` management account can use the API for show commands.** `mgmt-user <name> read-only` in configuration mode, then `write memory`, is accepted as written; `show mgmt-user` lists it with role `read-only`.
- A failed sign-in is HTTP 401.

What it does not settle: anything with rows in it. No access point was on the controller, so the row objects of the three commands (one object per AP or BSS, keyed by column name), the band and channel formats, uptime, clients and Wi-Fi networks are all still from documentation. docs/19 V20 stays open for those.

Findings, and what was done in the commit after `a0006ad`:

| # | Finding | Disposition |
|---|---|---|
| 1 | `probe-shape` printed the same heading for `show ap active` and `show ap active ap-name <n>`, so the two could be told apart only by order | Fixed: the heading says `ap-name <name>` (the name itself is still never printed). |
| 2 | A refused sign-in went to standard output and `probe-shape` exited 0 | Fixed: a command that was allowed and did not come back makes `probe-shape -aruba` exit non-zero after printing which. Test added. |
| 3 | `run` stopping on an expected configuration error (an AP name the controller does not have) writes a file called a crash report | Not changed here: the crash-report code is not this connector's. Passed to the coordinating session. |
| 4 | The factory VMC image starts zero-touch provisioning by itself before any dialog: it took a DHCP lease and tried to reach Aruba Activate ("Conductor info not received, trying activate"), then logged that it failed to generate a certificate and to send the request; by its own log nothing was sent | For any later run: keep the node's network port disconnected until the first-boot dialog is finished. Recorded in docs/30. |
| 5 | The address the dialog configures is on VLAN 1, port GE0/0/0, not the out-of-band management port; 4343 answers there | Recorded in docs/30. |

The first-boot dialog (`full-setup`), which the request could not list, in order: confirm stopping auto-provisioning; system name; switch role (`standalone` or `md`, default `md`); controller VLAN id, port and port mode; IPv4 address, mask, gateway, DNS; IPv6 (declined); country code and its confirmation; time zone, time, date; admin password twice; a summary to accept; then a restart of about two and a half minutes. No licence, Central, AirWave, clustering or e-mail prompt.

Fixtures: `testdata/aruba/aos8/show-ap-active.empty.json` and `show-version.json` are in the observed shape; the populated fixtures now carry the `_data` key every real reply had (its strings are placeholders: their content was not observed).

### 2026-12-11: issue #3 on the home bed, a second restart on the fixed build (`0.3.0-alpha.1+7e473b8`): **PASS**, the hold survives a restart

Reported by the homelab test session at 12:15Z; nobody in this session saw the install. This is the observation the previous entry says was missing.

- **First start of the build (11:31:48Z):** placeholders, then `address: the switch persona now reports its real address to UniFi (the real MAC has been attached to it for 15m0s)` at 11:46:51Z and the same for the access point at 11:47:04Z: the one full hold.
- **Second start (12:04:14Z, for part B of the hypervisor test):** both personas reported their real addresses at once. In the same second as the start the log has, for each, `address: the <role> persona reports its real address to UniFi (the hold of 15m0s had ended before this start; the same adoption and attached MAC)`. Read from the controller at +2 and +10 minutes: both show the real address.
- **Alarms in the 10 minutes after:** none.

Two small things: the access point persona showed its configured fallback address for about 10 seconds, until the first Mist poll of that start (the source's address is followed only once it has been read); and the start still logs the general line "reports a placeholder address until ..." for each persona just before the line saying the hold had already ended, which reads as a contradiction. The second is a wording defect, not fixed here.

### 2026-12-11: the AOS-CX reader against a virtual AOS-CX switch (EVE-NG, image 10.18.1010), read-only (`0.3.0-alpha.1+e95189f`): the fixes for the first run's findings PASS; one item not observed

Reported by the lab test session (`agent-inbox/closed/2026-12-11-aoscx-virtual-switch-reads.md`); the development session saw the report, not the switch. Switch A of the lab `sidecar-hv-20261211`, shared with the hypervisor run, whose service kept running. GET, login and logout only, 12:20:18-12:22:38Z: five logins, each logged out, none refused. No real switch was involved, and a virtual image says nothing about real hardware.

Commands: `probe-shape -config <file> -ack-read-only-access -cx "<paths>"`; a GET-only script for the values below (pinned certificate checked before login); `probe-aoscx -config <file> -ack-read-only-access`.

What the image sends:

| | Observed |
|---|---|
| Chassis subsystem `poe_power` | an object with no keys (no `available_power`); the same on the line card and the management module |
| 1/1/1 `poe_interface` | HTTP 200; `status.port.powering_status` `searching` (pair-a and pair-b too); every measurement 0.0; `pd_information` empty |
| Ports 1-10 `hw_intf_info` | connector `RJ45`, `max_speed` 1000, `speeds` 1000 |
| Ports 11-48 | connector `SFP_PLUS`, 10000, `1000,10000` |
| Ports 49-52 | connector `QSFP_PLUS`, 40000, 40000 |
| Chassis part number, product name | `ABC123`, `AOS-CX_OVA` |
| `ubt` | `type` `ubt`; its `interfaces` holds one entry, itself; `admin`, `admin_state` and `link_state` null; no MAC table row names it (15 rows over 2 VLANs) |
| 1/1/4 (link up, transmitting, the idle leg of a static `lag1`) | `statistics` has `tx_bytes` and `tx_packets` only; `rate_statistics` has no rx key either. Ports that have received (1/1/1, 1/1/2, 1/1/3, 1/1/5) carry `rx_bytes`. That the key is absent until the first received frame fits, and was not shown |
| `admin` on down ports (6-52) | null, so the probe shows `?` (by design: `admin_state` "down" alone is ambiguous) |

`probe-aoscx` at `e95189f`:

| Expected | Result |
|---|---|
| No "24SR10" line; `layout: read from the switch itself`; a `maxMbps` column; `layout check:` with the counts (10 access, 42 uplink-class) | PASS |
| Every `poe` column `-`, with the `PoE: the switch answers PoE reads but reports no PoE power to give` line | PASS |
| `ubt` only in the out-of-layout line (`[lag1 ubt]`) | PASS |
| 1/1/4 `rxBytes` `?`, never `0` | PASS |
| Ports 11-52 uplink-class: 11-48 by connector alone, 49-52 by connector and speed | PASS |
| `probe-aoscx -aggregates` does not list `ubt` | **not observed**: the flag was not run (it is not in the command's help text, and the tester took it to be missing) |
| `show power-over-ethernet brief` | not observed: the command line was not in scope |

Found beside the checklist, fixed after this run and not re-run on the switch: `probe-shape` printed a neighbour's MAC as a key name (`lldp_network_port_client_info.<mac>` under 1/1/1) although it is meant to print no values, and `-cx` split `system/subsystems/chassis,1` at its comma. The 3,397-line shape output stays on the test host for that reason.

What this does not show: that a real CX without PoE behaves like the image (a real one was recorded answering 404 to the per-port read), or that the classing of a real switch with copper 10G ports is right.

### 2026-12-11: `central-ap`, first contact with Aruba Central (new Central API, build `8e838c4`): **FAIL** at the first read; access works, the AP details reply is not in the documented shape

Reported by the lab tester at 12:29Z; nobody in the developer session saw Central or the replies. Read-only, with an existing full-scope API client (no view-only client can be made; the maintainer allowed those keys for read testing in `agent-inbox/open/2026-12-11-maintainer-central-credentials.md`). Before any request the tester checked in the source that the reader's client can send only GET and the token request.

Command, per access point: `controller-sidecar probe-ap -config <file> -type central-ap -ack-read-only-access -shapes`.

| Run | Requests (inferred: token + AP details) | Result |
|---|---|---|
| A busy AP-635, online | 2 | `error: identify: central: AP details: the reply (2520 bytes) is not the documented JSON` |
| An AP-615, offline since 7 December | 2 | the same, 1825 bytes |

- **PASS:** the GreenLake token request with client credentials is accepted; `GET /network-monitoring/v1/aps/{serial}` on the workspace's API host answers 2xx for an online AP **and for an offline one** (not 404). No 401, 403, 404 or 429.
- **FAIL:** the reply does not decode into the fields HPE's reference types as numbers or lists (`docs/SOURCES.md` 63). Which field: **not observed** (the probe printed shapes only after a successful identify, so none was printed).
- **Not observed:** the model, radios, networks, clients, every other request.

Changed because of it (not yet re-run): every scalar the readers take is accepted as a number, a numeric string or null, and anything else leaves that field unavailable instead of failing the reply; the nested parts of the AP details are decoded one by one; a decode error names the key and the two JSON types, never a value; `probe-ap -shapes` prints the shapes whether or not the reader could parse the replies.

### 2026-12-11: issues #1 and #3, a new install takes the default identity (`0.3.0-alpha.1+79d862b`), switch only: interim, from the service's log

Relayed by the hypervisor session from the lab tester's EVE-NG run (issue #5); this session saw neither the install nor the log. Mode lab, a fresh state directory, the built-in AOS-CX source against a **virtual** AOS-CX 10.18 switch, `personas.switch.identity` not set, isolated UniFi Network 11.1.61. No access point persona.

- **First start:** `identity: the switch persona uses its real device's own MAC, inside the inform protocol to the controller only (nothing is sent on the network with it): a new install, and the source knows the device's own MAC`. So the base MAC was read (`system_mac` answered on a second AOS-CX, a virtual one) and the default applied.
- **Adoption:** adopted and connected 11 s after the adopt, under a persona chosen by capability.
- **Address lines:** "reports a placeholder address until ... 15m0s" at the first start and at a restart 2 minutes later; at a restart 18 minutes after the first start, "reports its real address to UniFi (the hold of 15m0s had ended before this start; the same adoption and attached MAC)".

Not yet reported: whether `identity-switch.json` is in the state directory, whether the persona stayed connected throughout, and what the controller showed as its address. Not covered by this run: an access point; a controller that sees the real device as a client (this one is isolated); a physical switch.

### 2026-12-11: `central-ap`, second read of Aruba Central (new Central API, build `120d5ad`): **PASS** for one online and one offline access point with no clients; two documented shapes are wrong

Reported by the lab tester at 12:40Z, the probe's whole output for both runs (key names, value types, counts; read by the tester for identifiers before sending). Nobody in the developer session saw Central. Same command as the entry above; 11 requests per run by construction, 22 in total, all 2xx; nothing written. The tester repeated its source check that the read path cannot write at this commit.

| | Online AP-635 | Offline AP-615 |
|---|---|---|
| Model, persona | `AP-635`, U6-Enterprise | `AP-615`, U6-Enterprise |
| Bands (identity) | 2.4 + 5 + 6 | 2.4 + 6 |
| Connected | yes | no |
| Uptime | read | not reported (`uptimeInMillis` null) |
| Radios in the snapshot | 2: 5 GHz channel 120, 80 MHz, 17 dBm, noise -92; 6 GHz channel 69, 160 MHz, 21 dBm, noise -90 | none (every radio has null channel, width, power) |
| Networks, BSSIDs | 1 network on 5 and 6 GHz, 2 BSSIDs (agrees with the lab's record of 26 November) | 0 |
| Clients | 0 (the list was empty) | 0 |
| CPU, memory | **not read**: `apStats` is a list, the reference says an object | the same |
| Wired port speed | **not read**: a bare number string, the reference says "5 Gbps" | no link |

- **PASS:** token, the four reads and the inventory; model and bands; radio band, channel (with a width suffix the parser accepted), width, power, noise floor; networks with their bands and BSSIDs; an offline AP answered 2xx with nothing known.
- **FAIL, corrected after this run and not re-run:** CPU and memory (`apStats` a list of objects), wired port speed (a bare number).
- **Not observed:** any client field (no client on either AP); whether utilisation 0 and client count 0 on the two radios were true; the 2.4 GHz radio of the AP-635 (in the identity, no row: its channel, width and power were null); the switch reader; Classic Central; any write.

The fake (`internal/central/centraltest`) now sends `apStats` and `radioStats` as lists, a port speed as a bare number and a channel with a width suffix; docs/37 "First contact" lists each difference from HPE's reference.

### 2026-12-11: `central-ap`, third read of Aruba Central (build `0965660`): **PASS**, CPU, memory and wired port speed are read after the correction; still no client seen

Reported by the lab tester at 12:54Z. One run, the online AP-635, same command, 11 requests by construction, exit 0, no warning, no HTTP error, nothing written.

- **PASS:** `CPU: 6; memory: 72` (from `apStats` as a list of one); `wired port 1: link up, speed 2500 Mb/s`, which agrees with the lab's record of that AP's link, so a bare port speed is Mb/s (observed, no longer only inferred). The five shape blocks are byte-identical to the previous read's.
- **PASS:** uptime. Two reads 905 s apart gave 4416635 and 4417543 seconds, a rise of 908: `uptimeInMillis` is milliseconds as its name says (the reader divides by 1000).
- **Not observed:** a wireless client (the list was empty at all three reads today), so no client field; why the 2.4 GHz radio has no channel, width or power; whether utilisation 0 on both radios is true.

### 2026-12-11: `junos`, the first real replies: a vJunos-switch 24.4R2.23 in EVE-NG read by hand; the connector was not run. Three parser faults found and corrected from them

Reported by the lab tester at 12:46Z; the developer session read the 30 scrubbed files, not the switch. Lab `sidecar-junos` on the lab's EVE-NG server: two vJunos-switch nodes, four Alpine hosts, one LACP aggregate, the initial configuration of `agent-inbox/open/2026-12-11-junos-vex-eve-ng-read-run.md` (parts 1 and 2 of that note; part 3, the connector's own run, has not happened).

What was sent to the switch: the configuration lines of the note; twenty `show ... | display xml | no-more` commands over SSH as the writer login; one NETCONF session by hand as the `read-only` class login on the SSH subsystem, port 22 (hello, three reads, a PoE read, an unknown request, a configuration lock, close).

| Item | Result |
|---|---|
| Every configuration line of the note (written from memory of Junos) | PASS: none refused, `commit check` succeeds |
| NETCONF as the `netconf` subsystem on TCP 22 | PASS |
| A `read-only` class login may read (`get-software-information`, `get-vlan-information` extensive, `get-lldp-interface-neighbors`) | PASS for those three; the other requests of the reader as `read-only`: **not observed** |
| A `read-only` class login is refused the configuration lock | PASS: `operation-failed`, "permission denied" |
| The model a vJunos-switch reports | `EX9214` (chassis), `ex9214` (product model): as guessed in docs/38 |
| `show virtual-chassis` | an error, "the virtual-chassis-control subsystem is not running" |
| `show poe interface`, `show poe controller` | a warning and no data; over NETCONF an `rpc-error` of severity warning |
| `show interfaces diagnostics optics` | an empty reply |

Read by the reader from the recorded replies (`TestRecordedVJunosSwitchIsReadAsItsConsoleShowedIt`, `TestProbeSwitchOnARecordedVJunosSwitch`), after the corrections: ten `ge-` ports and nothing else of the 37 interfaces; admin and link state, 1000 Mb/s, counters and rates; VLAN membership including the trunk's native VLAN; `ae0` with both members forwarding and the address learned on it kept off the physical ports; three addresses on three ports in their VLANs; one neighbour with its subtypes and capabilities; host name, chassis MAC, uptime, CPU, memory. This is a replay, not a run against the switch.

**Faults the replies exposed in the connector as first built (`e322498`), all corrected:**

- The brief MAC table has one group for every VLAN, carrying the first VLAN's id; the reader took that id for every entry, so an address in VLAN 30 was reported in VLAN 20. Now the entry's VLAN name is looked up.
- The interface list has no LACP state; the reader looked for it there and would have reported no forwarding members and no LACP mode. Now `get-lacp-interface-information` is read.
- A neighbour's management address sits one element deeper than in the older recordings, and here it is a MAC; it would not have been read, and a MAC would have been reported as an address had it been. Now found at either depth, IP addresses only.

Also learned: every `ge-` port of a vJunos-switch reports the medium `Fiber`, so the persona is chosen for ten cages (UniFi Switch XG by capability), and the ports print no duplex.

Not observed: the connector's own session; copper ports, PoE, transceivers, a virtual chassis, real speeds and duplex; anything of the write path.

One incident on the lab side, reported by the tester: for about twelve minutes the new node shared a management MAC with a node of another of the tester's labs (EVE-NG derives MACs from pod and node number); fixed by the tester, and every file used here is from one run after that.

### 2026-12-11: issue #5, the hypervisor persona from the service itself on virtual AOS-CX switches (`0.3.0-alpha.1+79d862b`, EVE-NG, isolated controller): **PASS**, with the switch end of every edge numbered 0

Reported by the lab tester, 12:02Z to 13:18Z. Request `agent-inbox/closed/2026-12-11-hypervisor-persona-eve-ng-run.md`. The service built from `next` at `79d862b`, mode lab, read-only (no managed mode, no write flags), isolated UniFi Network 11.1.61. A lab built in EVE-NG for the run and deleted after it: switch A (the one read) and switch B upstream of it, both Aruba OS-CX Virtual Switch 10.18.1010; three hosts behind a bridge on A 1/1/2; a Linux node with an active-backup bond and three hosts on A 1/1/3 and 1/1/4 as a static aggregate `lag1`; seven hosts on A 1/1/5. The virtual switch presents 52 ports (10 copper, 42 cages), so `unifi_model: "auto"` refused it and `personas.switch.allow_medium_mismatch: true` was set; the persona chosen was UDC48X6. Identity not set: the build's default. No write, no audit file, 0 poll failures; every persona connected after each adoption and across six restarts. "No alarm" rests on the system log: the controller's alarm list call answered an error to the tester. **Not observed: the topology page.**

| Step | Verdict | Observed |
|---|---|---|
| E0, `probe-aoscx -aggregates` | **PASS** | REST `v10.18` served; MAC table read completely, 12 addresses on layout ports and 3 on `lag1`, as on the switch's console; `lag1: members 1/1/3 (link up), 1/1/4 (link up); forwarding: 1/1/3, 1/1/4`. A static aggregate forwards on both members. |
| The same on the home switch (home tester, 12:0xZ, read-only) | **PASS** | `lag2: members 1/1/27 (link up), 1/1/28 (link up); forwarding: 1/1/28; 32 address(es) learned (32 rows in 7 VLAN(s))`. The standby member is left out of "forwarding". |
| E1, no hypervisor entry | **PASS** | UDC48X6 listed and adopted by the controller (first adoption of that code by the project). 3 clients on persona port 2 and 7 on port 5, side by side. The 3 addresses on `lag1` are shown nowhere. |
| E2, an entry on 1/1/2; 2, 5 and 15 minutes | **PASS** | Edge from the switch persona to the hypervisor persona's port 48; 3 clients on its ports 1 to 3; none left on persona port 2; placeholder address. The same at all three reads. |
| E3, an entry on `lag1`; 2, 5 and 15 minutes | **PASS** | Attached to persona port 3 (member 1/1/3); 3 clients below; edge to its port 48. |
| E4, the host's bond fails over | **not observed** | The lab cannot produce it: its bridges carry no link state to the switch and the aggregate is static, so the switch kept both members up and forwarding. The edge stayed on member 3 while traffic ran on member 4. |
| E5, a host silent until aged out (age time 300 s), then back | **PASS** | The service stopped reporting it; the controller showed it stale for about 5 minutes, then gone, not moved elsewhere. It returned on the same port of the persona. |
| E6, a new guest appears and goes | **PASS** | On the persona's next free port within a minute; gone from the controller about 11 minutes after removal. |
| E6b, seven addresses on a five-port model (`USMINI`) | **PASS** | All seven drawn: one each on ports 1 to 3 and four on port 4; port 5 is the uplink. |
| E7, `host_mac` | **PASS** | The host's MAC became the persona's second interface; its client record was gone within 5 minutes. The remaining guests moved to the persona's ports 1 and 2 (the restart renumbers). |
| E9, a second instance reading switch B | **PASS** | Edge from B's persona port 1 to A's persona port 1 with both port numbers (real LLDP between two personas on their devices' own MACs); the three hypervisor personas below A. One interface address of switch A showed as a client on B's port 1. |
| E8, undo | Done | Devices forgotten; the EVE-NG lab stopped and deleted, read back. Client history records of the lab hosts remain on the isolated controller. |

Against what was expected:

- **The switch end of every edge to a hypervisor persona is port 0**; the persona's end is right (48, 48, 5). The synthetic run of 2026-12-11 had a number there and showed "no difference" without the switch persona's `lldp_table` row, but that variant ran after a baseline that had the row, and the number is sticky. So that variant showed only that the edge survives, not that the number does. The number comes from the upstream device's own LLDP row naming the downlink device, for a switch upstream as for a gateway.
- **The controller shows the model's default name** for a hypervisor persona; the configured name arrives as its hostname only.

Not from this change, seen in the run: `probe-aoscx` prints "the device matches the expected 24SR10 shape" for a 52-port switch; every copper port of a switch without PoE reads PoE "searching", and every poll logs that the PoE budget was not read; a `lab` start refused on the port layout after logging in left a REST session, which the next start logged out; the lab clashed on a management MAC with another EVE-NG node from 12:19Z to 12:31Z, with no failed poll and no read that differs from those outside the window.

For issues #1 and #3: the fresh install took the device's own MAC as the switch persona's identity ("a new install, and the source knows the device's own MAC"); `identity-switch.json` appeared; placeholder address from adoption until the 15-minute hold ended, counted from first connection and not restarted by restarts; then the real address.

**Not shown:** a real UniFi gateway upstream (the home test); failover of an aggregate member; the page.

### 2026-12-11: issues #1 and #3, a new install takes the default identity (`0.3.0-alpha.1+79d862b`), switch only: final

Relayed by the hypervisor session from the lab tester's final report of the EVE-NG run, 12:09Z to 13:16Z; this session saw neither. The run's own record is the 2026-12-11 hypervisor entry of this log. It completes the interim entry above.

- **Identity:** the device's own MAC at the first start ("a new install, and the source knows the device's own MAC"); `identity-switch.json` appeared in the state directory; later starts say "chosen at an earlier start".
- **Adoption:** adopted and connected for the whole run, across six restarts of the service, without re-adoption.
- **Address:** a placeholder from adoption until 12:25:27Z, then "now reports its real address ... 15m0s". A restart 2 minutes into the hold did not start it again: the hold counted from the first connection. This is the mid-hold case of the hold-clock fix, seen on a controller.
- **A second instance** on the upstream virtual switch took that switch's own MAC the same way, and the edge between the two switch personas carried both port numbers.
- **`doctor` printed no identity line.** A defect: it looked for the kept choice only where `run` keeps adoption state, and this install ran `lab -state-dir`. Fixed in the commit that adds this entry.
- **One interface address of the downstream switch showed as a client on the upstream persona's port.** A switch has more MACs than its base MAC; the persona carries only that one. Not investigated: which interface, whether a physical switch does the same, and whether such a client record can meet the persona's address (the alarm of issue #3 needs the same address on both).

Not covered: an access point; a physical switch; a controller that sees the real device as a client.

### 2026-12-11: issue #5 on the home bed, parts A to C (`0.3.0-alpha.1+7e473b8`): **PASS**: against the real gateway the hypervisor's clients move below the hypervisor persona and stay there for an hour

Reported by the home tester, 11:30Z to 13:39Z. Request `agent-inbox/open/2026-12-11-hypervisor-persona-home-test.md`; the maintainer's instruction of that day ("no lab; use home"). Production controller with a real UniFi gateway; the install in `mode: production`, managed and applying, both personas on their devices' own MACs. The hypervisor is on a link aggregation group of two cage ports of the switch (one member forwarding, one standby) and sends no LLDP. Counts and port numbers only. **Not observed: the topology page.** Parts D (`host_mac`) and D2 (LLDP from the host) were still running when this was written.

Before: 35 wired clients of the hypervisor (the host and 34 guests) attributed to the gateway's port 11, none to the switch persona; the switch persona's uplink the gateway, local port 25, upstream port 11; ports 26 to 28 flagged as uplinks, no overrides, no profile. Kept for the way back: binary, config, unit, state directory.

| Part | Verdict | Observed |
|---|---|---|
| A. Build only (`7e473b8`), reads at +2, +10, +30 | **PASS** | Both personas connected, 0 restarts, no new-adoption notice. Placeholder addresses for one 15-minute hold, then the real ones. 0 applied writes, audit logs unchanged, no alarm, uplink unchanged. |
| Pre-check, `probe-aoscx -aggregates` (`992c446`, read-only) | **PASS** | `lag2: members 1/1/27 (link up), 1/1/28 (link up); forwarding: 1/1/28; 32 address(es) learned (32 rows in 7 VLAN(s))`. |
| B. `personas.switch.uplink_ports: ["1/1/25"]` only, reads at +2, +10, +30 | **PASS** | Port 25 still flagged; 26, 27 and 28 no longer. The controller's view of 26 to 28 otherwise unchanged, and it sent no setting for them: no refused write, no applied write. Uplink unchanged. No client moved. Both personas on their real addresses from the start. No alarm. |
| C, before adopting | **PASS** | The production warning line; `hypervisor persona "<name>": attached to switch persona port 28 with 31 address(es) below` (the forwarding member); uplink still the gateway on 25; no write, no alarm. |
| C, adoption | **PASS** | `USL48B` with a placeholder address, connected 26.7 s after the adopt. The service's own host, a guest of this hypervisor, moved below the new device; informs and polls continued with 0 failures. |
| C, +2, +5, +15, +60 minutes | **PASS** | Clients below the new device: 31, 31, 32, 33, one per port. On the gateway's port 11: 3, then **0, 0, 0**. On switch persona ports 27 and 28: 0. No client changed device in 220 reads 15 s apart; none returned to the gateway. Every client kept its name and address. Gateway, access point persona, switch persona and its uplink unchanged; 0 restarts. No alarm: only the informational discovered and adopted entries for the new device. 0 applied and 0 refused writes. |
| C, the edge | As expected | Switch persona to the new device: upstream port 0, downstream port 48. The device shows its model's name. |

Deviation: at a first start at 12:36Z the tester's script took the controller's "device discovered" entry for the pending device as an alert and undid part C before anything was adopted; it was started again at 12:38:45Z and ran without interruption.

What this shows: a real UniFi gateway, which itself sees every one of those clients, gives them up to a deeper switch persona and does not take them back within an hour. The aggregate path of the AOS-CX reader works on a real switch, and the forwarding member is named. Unflagging the aggregate's members by listing only the real uplink changed nothing else that was read.

**Not shown:** the page; more than an hour; a failover of the aggregate; `host_mac` and LLDP from the host (running); the way back.


### 2026-12-11: `central-ap` as a service on the isolated controller (build `53cd182`): adopted and connected 20 minutes, then **stopped on HTTP 429**; the service did not honour Retry-After

Reported by the lab tester at 13:28Z; nobody in the developer session saw Central or the controller. Reads only towards Central (the tester checked that `run` cannot build Central writers); persona on a virtual MAC. Command: `run -config <file> -state-dir <dir> -ap-ip 192.0.2.50 -metrics-addr off -ack-isolated-controller -ack-read-only-access`, started 13:05:06Z, stopped by the tester 13:25:55Z.

- **PASS:** token obtained; `AP persona chosen from the hardware (central-ap reports AP-635, bands [2.4 5 6]): U6-Enterprise`, model U6ENT; the persona's MAC is locally administered and not the AP's; adopted and `CONNECTED` within a minute, connected 19 min 57 s; informs stayed 200 throughout; clean stop in about 2 s; persona forgotten afterwards.
- **PASS, controller against `probe-ap` at 13:07Z:** 5 GHz channel 120, 80 MHz, power 17; 6 GHz channel 69, 160 MHz, power 21; 2.4 GHz shown as not broadcasting; CPU 6, memory 72; clients 0.
- **FAIL, cause not determined:** the controller's network table for the persona was empty (the probe: 1 network on 5 and 6 GHz), and its wired port showed no link or speed (the probe: up, 2500 Mb/s). Against the fake the same service path puts both in the inform (`TestCentralAccessPointIsReportedThroughItsPersona`: `vap_table` rows with the BSSIDs, `port_table` up at 2500), so either the lab snapshot differed from the fake in a way the probe's summary does not show, or the controller does not display them for this persona (no such network is configured on the isolated controller; an AP persona without a switch persona reports no uplink table). The inform the lab run sent was not captured.
- **FAIL, a defect, fixed after this run:** at 13:21:25Z Central answered **HTTP 429 with `Retry-After` 30 minutes**; the service asked again after 57 s and after 1 min 51 s (each refused the same way) and had a fourth try scheduled. The 429 came after about 75 requests in 16 minutes (the one count line: 43 in the first ten minutes), far below the documented 10 a second and the connector's 1200 an hour. **Why Central refused is not known**, and the documented limit (10 a second, no other) is a **FAIL** as a description of this cluster. Second-hand from the lab, 13:31Z, from its own tools' records: none of its tools on the same API client was refused in that half hour, and it reads the same access point paths every 1800 s without refusal, so the limit appears to fall on paths read often, not on the client as a whole (the lab's inference).
- **Not observed:** a token renewal (the long leg was cancelled), any client, the request count beyond the first line.

No further request to Central with that client on that day (the tester's stop rule and the lab's).

### 2026-12-11: `junos` read-only against a vJunos-switch 24.4R2.23 (EVE-NG, build `0.3.0-alpha.1+d7cbc40`): probe and 30 minutes on the isolated controller **PASS**; three items not determined or not observed. The write path's requests by hand: as the writers expect

Reported by the lab tester at 13:40Z; nobody in the developer session saw the switch or the controller. Part 3 of `agent-inbox/open/2026-12-11-junos-vex-eve-ng-read-run.md` and part W1 of the write-run note. The service ran as a login of the predefined `read-only` class, NETCONF as the SSH subsystem on port 22.

Commands: `controller-sidecar probe-switch -config <file> -type junos -ack-read-only-access`; `controller-sidecar lab -config <file> -live-switch junos -ack-read-only-access -ack-isolated-controller -device-ip <address> -seed-file <seed> -state-dir <dir> -report <file> -duration 30m`.

| Step | Result |
|---|---|
| 1. Host key confirmed from two paths | PASS. The switch has three host keys; the connector was offered the ECDSA one and refused the ED25519 fingerprint first pinned, printing the fingerprint it was offered |
| 2. `probe-switch` | PASS: `junos: part number EX9214, 0 access + 10 cage ports, PoE no`; UniFi Switch XG by capability; ten port lines; MAC table 3 addresses on 3 ports; one neighbour; no `junos:` log line. A wrong password: "the device refused the login", without the password |
| 3. Field by field against the switch's own output, taken within 10 s | PASS for the port list and order, admin and link, speed (1000; the switch prints no duplex), bytes and errors, VLAN membership on every port, the aggregate and its LACP mode, the MAC table (the bonded host's address on no physical port), LLDP, uptime, memory, PoE and transceivers (none) |
| 3. CPU | **not determined**: the probe read 11 %; five seconds later the switch showed 80 % busy over 5 s and 22 % over a minute |
| 3. Port description | **not observed in the probe** (it prints none); the controller names the port `SFP+ 2`, not the configured description |
| 4. Adopted on the isolated controller, 30 minutes | PASS: adopted 13:03:20Z, connected 13:03:32Z, continuously connected for 29 min 19 s to the stop. **No `junos:`, warning, error or "not read" line: the `read-only` class was granted every request.** Persona ports 2 to 7 up at 1000 with no duplex claimed, port 8 disabled; three clients on the ports of the three single-homed hosts and none on the aggregate's members; the neighbour on the uplink. One SSH connection from the test host for the whole run |
| 5. A host's link taken down | **not observed**: EVE-NG keeps the switch's end of a link up when the host's interface is down; the port's counters stood still, and so did the persona's |
| 6. After the stop | PASS: the last request in the switch's log is `close-session`, then a logout; no connection left |

Seen in the switch's command log during step 4: `get-poe-interface-information` sent on every poll although the switch only ever answers it with a warning. Seen in the service's log: the start says the source does not report the device's own MAC, while the probe says the chassis MAC is read (the identity choice at start asks only the built-in AOS-CX source; a service matter, not this connector's).

**The write path's requests by hand** (one NETCONF session as a login whose class has `configure`, `view`, `view-configuration`, `interface-control`; 13:35:40 to 13:35:43Z; the replies are fixtures):

| Request | Reply |
|---|---|
| `get-configuration` of an aggregate member, a trunk, the VLAN table | as the writers parse them |
| `lock-configuration` | granted: an empty reply, no `<ok/>` |
| comparison with nothing pending | `<configuration-information>` with a `<configuration-output>` holding one line break |
| a one-statement load, then the comparison | `<ok/>`; `[edit interfaces ge-0/0/7]` and the added line |
| confirmed commit, one minute | `<ok/>`; `show system commit`: "via netconf commit confirmed, rollback in 1mins", the log comment, "rollback pending" |
| the session ended without confirming | the statement was still there at once; 65 s after the commit the switch had rolled back by itself (a new commit "by root via other"); `show configuration \| display set` before and after identical, 50 lines |

Changed because of this run (not re-run on the switch): the pinned host key is found under any algorithm; CPU is the one-minute figure; a switch without PoE is asked about PoE once.

Not observed: the writers themselves (W2); copper ports, PoE, transceivers, a virtual chassis, real speeds and duplex; a physical Junos device.

### 2026-12-11: `junos` writes on a vJunos-switch 24.4R2.23 (EVE-NG, `cx-write`, build `0.3.0-alpha.1+c3c7db1`): refusals, the pass without applying and three port changes **PASS**; the first two-statement change **FAIL** (a fault in the connector, corrected); the VLAN steps not run. A vSRX read once

Reported by the lab tester at 14:16Z; nobody in the developer session saw the switch. Part W2 of `agent-inbox/open/2026-12-11-junos-vex-eve-ng-write-run.md`: `controller-sidecar cx-write -config <file> -type junos -ack-write-access -audit-log <file>`, one command at a time, a login whose class has `configure`, `view`, `view-configuration`, `interface-control`; no controller.

| Step | Result |
|---|---|
| 1. Nine refusals (`ge-0/0/5` the uplink and `ge-0/0/3` an aggregate member, both listed in `write_ports` on purpose; `ge-0/0/8` unlisted; `ae0`; `fxp0`; VLAN 20 created, deleted, put on a port; PoE off) | PASS: each refused by the guard's policy or as unsupported; no commit on the switch after all nine |
| 2. The complete pass without `-apply` | PASS: `DRY RUN` with the value now, or the expected "does not exist"; no commit |
| 3. Description on `ge-0/0/7`, `-apply -revert-after 60s` | PASS: applied and verified, shown by the switch during the hold, restored and verified |
| 4. Admin up on `ge-0/0/7` (a disabled port) | PASS, the same |
| 5. Admin down on `ge-0/0/6` | PASS: admin down on the switch during the hold, up again after |
| The commits of steps 3 to 5 | Two pairs per step, by the test login "via netconf": `commit confirmed, rollback in 2mins` with the log `controller-sidecar: port ge-0/0/N ...`, then the confirming commit. **The confirming commit carried no log text** |
| 6. `vlan-create=3900:hpen-test -apply` | **FAIL**, twice, nothing changed either time. First: "permission denied for vlans" (the class lacked `routing-control`; the switch's `display detail` says `## require: routing`; added by the tester). Second: "syntax error": the switch's command log shows the two statements received as ONE line; the connector sent the line break between them as a character reference. The same two statements with a literal line break load by hand |
| 7 to 10 (port membership, a write against somebody else's uncommitted change, VLAN delete) | **not run** |
| 11. Configuration before and after | One line differs: `routing-control` in the test class, kept for the re-run. No session of the test login left. Audit log 22 lines, no password |

Corrected because of this run (not re-run on the switch): line breaks and quotes are sent as they are, only `&`, `<`, `>` escaped; a permission refusal on a load is reported as the login's, not as a blocked request; errors that changed nothing no longer carry the wording "mutating request blocked (v1 is read-only)"; the confirming commit has a log text.

**A vSRX NextGen 26.2R1.7** (its own lab, factory configuration plus `netconf ssh` and a `read-only` login; read-only; lab deleted after): `probe-switch` exit 0: `junos: part number VSRX, 3 access + 0 cage ports, PoE not reported`, a switch persona by capability, three `ge-` ports down, host name, chassis MAC, uptime and CPU read, memory not read, MAC table and LLDP "read" with nothing in them. The device answers the switching and LLDP requests with empty replies, the PoE and virtual-chassis commands with a syntax error, LACP with a warning. Changed because of it: memory is also read from `memory-system-total-util`, which this device prints; and, by the coordinating session's decision after this run, a device that does not say it is an EX or QFX switch is now refused at start unless `settings.allow_non_switch` is set (not re-run on a device).

Not observed: any VLAN or port-membership write on a device; the revert of a failed multi-statement change.

### 2026-12-11: `junos` writes on the vJunos-switch, re-run from step 6 (build `0.3.0-alpha.1+240b32e`): VLAN create, port membership, restore, a foreign uncommitted change, VLAN delete: all **PASS**; the configuration afterwards as before. The lab is removed

Reported by the lab tester at 14:31Z; nobody in the developer session saw the switch. The second part of W2 of `agent-inbox/closed/2026-12-11-junos-vex-eve-ng-write-run.md`, with the build that sends line breaks as they are; `cx-write -type junos` through the guard, the test class now with `routing-control`.

| Step | Result |
|---|---|
| Dry run on the new build | PASS: `DRY RUN`, nothing written |
| 6. `vlan-create=3900:hpen-test -apply` | PASS: applied and verified. On the switch: `hpen-3900` with `vlan-id 3900` and the description `hpen-test` |
| 7. `ge-0/0/7`, `vlan-trunk-add=3900`, held 60 s, restored | PASS. During the hold: `interface-mode trunk`, members `3900` and `voice`, `native-vlan-id 30` (the access port's VLAN kept as the native one), the port still disabled. After: an access port in `voice` with no `native-vlan-id`: `restored port ge-0/0/7 exactly and verified by read-back` |
| 8. `ge-0/0/7`, `vlan-access=3900`, held, restored | PASS. During the hold the only member is `3900`; after, `voice` |
| 9. A write while another session holds an uncommitted change | PASS: refused, nothing committed, the other session's change still pending. The refusal came at the lock, not at the comparison: `the device refused lock-configuration: configuration database modified` |
| 10. `vlan-delete=3900 -apply` | PASS: applied and verified |
| 11. Configuration after against the copy taken before the whole run | PASS: one line differs, `routing-control` in the test class (added during the run). 12 commits in six pairs, each `commit confirmed, rollback in 2mins` with the log `controller-sidecar: ...` followed by one whose log ends `(confirmed)`. No session of the test login left; audit log 12 lines, no password |

With the first part (above) every step of the write run has now passed on this virtual switch: refusals, the pass without applying, description, admin state, VLAN create and delete, tagged and untagged membership with an exact restore, and the refusal against somebody else's uncommitted change.

Port names, asked separately (the same lab, read-only, a captured inform): the inform carried the switch's description as the port's `name`; the controller's record showed `SFP+ 2`; a name set in the controller appeared in `port_overrides` and then in the `port_table` row. For the UniFi Switch XG persona the controller does not show a name a device sends. Other models: not determined.

**Not observed, and now not observable without a rebuild** (the lab, both virtual switches and the vSRX were removed at 14:29Z, before two last read-only items reached the tester): the refusal of a non-switch on a real device (`579ab89`; tested against the recorded replies and the fake only); CPU against the switch's one-minute column; a port losing its link during a run; a failed multi-statement change being rolled back on a device; PoE writes (the switch has none). No physical Junos device has been read or written.

### 2026-12-11: issue #5 on the home bed, parts D, D2 and the rename (`7e473b8` to `0.3.0-alpha.2+da8519f`): **PASS**: the hypervisor is the device, on a numbered port of the switch, under its own name, with its guests below it; left running

Reported by the home tester, 13:40Z to 15:30Z; it continues the entry above (parts A to C). Same install and controller. Counts and port numbers only. **Not observed: the topology page.** 0 alarms and 0 applied or refused writes to the switch or to Mist in every read; the switch persona's uplink (gateway port 11 to switch port 25) and the switch-to-access-point edge (1, 1) unchanged throughout; every restart without re-adoption.

| Step | Build | Verdict | Observed |
|---|---|---|---|
| D, `host_mac`; +5, +15 min | `7e473b8` | **PASS** | Log: `attached to switch persona port 28 with 31 address(es) below; the host's own address is there and is declared as the persona's second interface`. The device's record lists two interfaces. The host's client record went 5 min 45 s after the restart and did not return. 32 guests below, 0 on the gateway's port, 0 on switch ports 27 and 28. |
| Move to the tag; +2, +10 min | `v0.3.0-alpha.2` | **PASS**, rename **FAIL** | Everything as before. The hypervisor device was not renamed: the controller names an adopted `USL48B` "USW-48-G2", which the rename did not know as a default, so it recorded the device as named by its owner. |
| D2, stock `lldpd` on the host; +2, +5, +15 min | `v0.3.0-alpha.2` | Done, **no port number** | The switch hears the host on both member ports, not on the aggregate; the switch persona reports both neighbours. The edge stays (0, 48): the chassis id `lldpd` sends is the MAC of the host's lowest-numbered physical card, an unused one, not the bond's MAC that `host_mac` holds. |
| Rename, second try; +2, +10 min | `5e2d538` | **FAIL** | No row: the loop skipped a device already marked as decided before the new recheck could run. |
| D2b, `lldpd` with the bond's first member as chassis source; +2, +5, +15 min | `5e2d538` | **PASS** | Naming the bond itself made `lldpd` fall back to a host-name chassis id: it takes only physical interfaces. Naming the bond's first member, whose permanent MAC is the bond's, gave a chassis id equal to `host_mac` on both member ports. The edge became **(27, 48)** within 2 minutes and stayed; the device's `uplink_remote_port` 27. The controller rewrote the stored neighbour rows to the hypervisor device. It took port 27, the standby member; the service's own report names 28. |
| Rename, third try; +2, +10 min | `4e6c353` | **FAIL** | One row, `reverted`: the name was written, the read-back at once still showed the old name, and the old name was written back (`revert_error` nil: a second write). The device list lags a write on this controller; the switch persona had the same on 2026-12-10 and succeeded five minutes later. No later pass, because the device still counted as decided. |
| Rename, fourth try; +2, +10 min | `da8519f` | **PASS** | One row: `renamed`, `verified: true`, 30 s after the start. The device carries its configured name. Its entry in `controller-rename.json` went from `owner` to `renamed`; the switch and access point entries and names untouched, no row for either. |
| End state, +10 min | `da8519f` | **PASS** | Three devices connected. Edges (11, 25), (1, 1), (27, 48). 32 guests below the hypervisor device; the host is the device, not a client; 0 clients on the gateway's port and on switch ports 27 and 28; `has_unknown_switch` false. |

Left in place: the install on `0.3.0-alpha.2+da8519f` with `uplink_ports`, the hypervisor entry with `host_mac`, and the production flag; `lldpd` on the hypervisor with its chassis id taken from the bond's first member.

The way back, as it stands on those two hosts (the tester's inventory; `B` is the backup directory `/var/backups/controller-sidecar-issue5-pre-partA` on the service's host):

| To undo | Do |
|---|---|
| The chassis id setting of `lldpd` (hypervisor host) | `cp -a /etc/default/lldpd.pre-d2b.bak /etc/default/lldpd && systemctl restart lldpd` |
| `lldpd` altogether (hypervisor host) | `apt-get remove -y lldpd` |
| `host_mac` | Restore `B/pre-partD.config.yaml` as `/etc/controller-sidecar/config.yaml`; restart the service. The controller keeps the declared MAC on the device until the device is forgotten |
| The hypervisor persona | Restore `B/pre-partC.config.yaml` and `B/pre-partC.service` (the unit without the flag); `systemctl daemon-reload`; restart; forget the hypervisor device in UniFi |
| `uplink_ports` | Restore `B/pre-partB.config.yaml`; restart |
| The build | Stop; install one of `B/pre-da8519f…` (`4e6c353`), `B/pre-4e6c353…` (`5e2d538`), `B/v0.3.0-alpha.2…`, `B/pre-alpha2…` (`0.3.0-alpha.1+7e473b8`), `B/controller-sidecar.bin` (`0.3.0-alpha.1+4a78704`, with `B/state-dir/` as the state from before part A) as `/usr/local/bin/controller-sidecar`; start |

The way back was not run. Not known: how long the clients take to return to the gateway's port after the device is forgotten, and whether the host's own client record returns.

What this adds: `host_mac` on a production controller; the edge's port number from the host's own LLDP, with nothing synthetic, and what `lldpd` needs for it; three defects of the rename found and fixed in the hour each was seen (`9b14f94`, `7d90d54`, `3e5978d`), the last of which had been undoing renames that worked.

**Not shown:** the page; more than about three hours in all; a failover of the aggregate; the way back.


### 2026-12-11: `central-ap` as a service, second run, 60 minutes under the new defaults (`v0.3.0-alpha.2-6-gb34d4cb`): **PASS** towards Central (9 requests, no refusal); the controller still shows no network and no wired link although the inform carries both

Reported by the lab tester at 15:42Z; nobody in the developer session saw Central or the controller. Reads only; persona on a virtual MAC; isolated controller; allowed by the lab coordinator under its ceiling. Command: `run -config <file> -state-dir <dir> -ap-ip 192.0.2.50 -metrics-addr off -capture-dir <dir> -ack-isolated-controller -ack-read-only-access`, 14:40:00Z to 15:40:05Z (stopped before the 60-minute poll).

- **PASS:** `central-ap: polling every 30m0s; one poll is 3 requests ...`; **9 requests in the hour** (token, model, a first poll of 4, a poll of 3 at 30 minutes), every one answered with success; no `poll failed`, no refusal; adopted in under a minute and `CONNECTED 59m3s` without a break; clean stop in about 1 s.
- **Observed, Central's rate-limit headers** (first reply): `X-Ratelimit-Limit=10, X-Ratelimit-Remaining=9, X-Ratelimit-Reset=1`: the documented 10 a second, and nothing that describes the limit which refused the first run. That limit is still not known.
- **PASS, controller at 5 and 40 minutes:** 5 GHz channel 120, 80 MHz, 17 dBm; 6 GHz channel 69, 160 MHz, 21 dBm; 2.4 GHz not broadcasting; CPU 6, memory 73; clients 0.
- **FAIL, located by the capture (share-check passed; values are the capture's pseudonyms):** the controller's record of the persona shows no network and no wired port link or speed. The inform as sent, twice, carried a `vap_table` of two rows (the one network on 5 GHz and on 6 GHz, `up: true`, `state: RUN`, with BSSID, channel, width and power), a `port_table` row `eth0` `up: true`, `speed: 2500`, `media: "2.5GbE"`, and an `ethernet_table` row; no `if_table`, `uplink` or `uplink_table`. So the reader and the render did their part and **the controller did not show what it was sent; why is not established.** Leads from the tester, unproven: that controller's log has long printed `un-identifiable media name: 2.5GbE`, and no uplink table is sent for an access point persona without a switch persona.
- **Not observed:** a token renewal (the run was under 2 hours), a client, a refusal (so the hold has only met the fake).
- A wording defect: the request-count line is printed when a request is made, not every ten minutes; with a 30-minute poll it appeared once.

### 2026-12-11: an access point persona on its own (`7a2cd2b`): the wired link needs an `if_table`, the Wi-Fi network needs a controller network of the same name, and `2.5GbE` is not a media name the controller knows

Reported by the lab test session, following `agent-inbox/closed/2026-12-11-ap-only-persona-network-and-wired-link.md`. Build `v0.3.0-alpha.3-7-g7a2cd2b` from `origin/next`. Mist's published example replayed as a U6-Enterprise persona (`U6ENT`) with no switch persona, isolated UniFi Network 11.1.61, each step a fresh device, six captures all passing `capture-check`. Central was not contacted and no real device was read. The question came from the Aruba Central service run earlier the same day, where the controller showed no network and no wired link for such a persona.

Step 1's capture has the Central run's shape: `vap_table`, `port_table` (`eth0`, `up`, `media: "2.5GbE"`), `ethernet_table`; no `if_table`, `uplink` or `lldp_table`.

The controller's `stat/device` record after at least five informs:

| Step | Changed | `port_table[0]` | `uplink` | `ethernet_table` | `vap_table` | `num_sta` |
|---|---|---|---|---|---|---|
| 1 | nothing | media `2.5GbE`, `speed_caps` 0 | absent | empty | empty | 0 |
| 2 | media `GE` | media `GE`, `speed_caps` 1048623 | absent | empty | empty | 0 |
| 3 | media `2.5GE` | media `2.5GE`, `speed_caps` 1048687 | absent | empty | empty | 0 |
| 4 | an `if_table` of the persona's own `eth0` | as step 1 | **present**: type `wire`, speed 1000, up, full duplex, `max_speed` 2500 | 1 row `eth0` | empty | 0 |
| 5 | both (media `GE`) | as step 2 | as step 4 | 1 row `eth0` | empty | 0 |
| 6, before | nothing | as step 1 | absent | empty | empty | 0 |
| 6, a controller network named as the fixture's | | as step 1 | absent | empty | **1 row**, up, 1 client | 1 |
| 6, network deleted | | as step 1 | absent | empty | empty | 0 |

What it shows:

- **The wired link:** the controller records an uplink, and keeps the `ethernet_table` row it was sent, only when the persona sends an `if_table`. The media name does not change that. (The newer `/v2/api/site/default/device` view showed the port up at 1000 in every step; its `uplink` likewise only in steps 4 and 5.)
- **The Wi-Fi network:** the controller keeps a reported network and its client only while a network of exactly that name is configured on it, as measured on 2026-12-06. For the Central run this means the controller most likely held no network of the name Central reported; that name was never printed, so this is inference.
- **The media name:** `2.5GbE` is not recognised. Per inform the controller logs `Error: getting speed_caps for port_table entry of port_idx: 1 w/ un-identifiable media name: 2.5GbE` and `Error: getting max speed for un-identifiable media name: 2.5GbE`, and stores `speed_caps` 0. `GE` and `2.5GE` raise no error and get a `speed_caps`. The same errors exist for `10GbE` (42 lines on 8 December, from an earlier persona). 53,960 such lines since 7 December on that controller, all from personas of this project.
- Not established: where the uplink's `max_speed` 2500 comes from (the `if_table` row said 1000). The device page in the UI was not looked at; all readings are from the API.

Step 6's network was limited to an AP group holding only the test persona, existed for 49 seconds and was deleted; the controller's network list read back as before. The tester stopped its own lab pair for those minutes because that pair copies controller networks to a real access point, and restarted it afterwards (both personas back without re-adoption, nothing applied).

Done in the commit after `7a2cd2b`:

| Finding | Disposition |
|---|---|
| No uplink without an `if_table` | Fixed: an access point persona with no switch persona reports its own `eth0`, as the source observed it and only while the source reports it up, as an `if_table` row under the persona's MAC; no `lldp_table`. Test added. A persona that has a switch persona is unchanged. Not re-run on a controller in its final form (step 4 ran the same table behind a flag). |
| `2.5GbE` unrecognised | Fixed in the profile data: `2.5GE` in the 13 access point and 3 gateway profiles that had it. For access points this rests on step 3; for gateways on what real UniFi gateways report (2026-12-06). |
| `10GbE` unrecognised | **Not changed**: 5 access point and 4 gateway profiles still send it. Its replacement was not measured (`10GE` is in the UI's list, untested against the server). One more step with `-exp-ap-media 10GE` on a persona that has it would settle it. |
| Network needs a same-named controller network | Documented in README, docs/30 and docs/37. Nothing to fix in the service. |

### 2026-12-11: follow-up on an access point persona alone (`4fab1e7`): the controller accepts `10GE`; the default `if_table` gives a wired uplink; U6-Enterprise sends `2.5GE` with no error

Reported by the lab test session, following `agent-inbox/closed/2026-12-11-ap-only-persona-10g-media-follow-up.md`. Build `v0.3.0-alpha.3-12-g4fab1e7` from `origin/next`. Replay only, isolated UniFi Network 11.1.61, each step a fresh device, captures passing `capture-check`. The tester's own long-running persona (an older build still sending `2.5GbE`) was left running and its log lines counted apart.

| Step | Persona, change | `port_table[0]` media / `speed_caps` | `uplink` (type, speed, max_speed, media, up) | `ethernet_table` rows | media error lines for this device |
|---|---|---|---|---|---|
| 1 | `UAPA6BA` (U7-Pro-XG-Wall), none | `10GbE` / 0 | wire, 1000, 10000, `10GbE`, true | 1 | 13 in 218 s |
| 2 | `UAPA6BA`, media `10GE` | `10GE` / 1048864 | wire, 1000, 10000, `10GE`, true | 1 | 0 |
| 3 | skipped: `10GE` logs no error | | | | |
| 4 | `U6ENT`, no flags | `2.5GE` / 1048687 | wire, 1000, 2500, `2.5GE`, true | 1 | 0 |

- **`10GE` is accepted for a 10G port**: no error, and a `speed_caps`. `10GbE` logs the same two errors per inform that `2.5GbE` did. Nowhere in that controller's log is `10GE`, `2.5GE`, `SFP+` or `GE` named as un-identifiable.
- **The wired link in its final form:** with no flag, a persona on its own sends an `if_table` of one row and no `lldp_table`, and the controller records an uplink of type `wire` and keeps the `ethernet_table` row, in all three steps. That closes the "not re-run in its final form" of the entry above.
- **`2.5GE` by default** on U6-Enterprise: confirmed, with the `speed_caps` measured earlier.
- Not explained: the uplink's `max_speed` (10000, 2500) is not the `if_table` row's value (1000) and is 10000 even where the name `10GbE` is rejected for `speed_caps`, so it comes from somewhere else; where is not established. On `UAPA6BA`, unlike `U6ENT`, the controller's `port_table[0]` also carries `up`, `speed` and `full_duplex`.

Done in the commit after `4fab1e7`: `10GbE` is `10GE` in the 5 access point and 4 gateway profiles that had it. For the access points this is step 2. For the gateways no gateway persona was run: the basis is that the controller's error names the media string alone, not a device type, so the same string is unrecognised whoever sends it; that is inference.

### 2026-12-11: the service's hypervisor persona below a synthetic gateway's port (`upstream_mac`), isolated controller, runs S1 to S4 (`next` at `e17c542`): **PASS**; the gateway's port number, once given, stays

Reported by the lab tester, 15:53Z to 17:08Z, from the request `agent-inbox/closed/2026-12-11-hypervisor-below-gateway-service-run.md`. Isolated controller (UniFi Network 11.1.61), reads through its API; **the topology page was not observed.** No real device: `topoprobe -hypervisor external -hypervisor-upstream gateway` supplied a synthetic gateway (and its own switch persona), `controller-sidecar lab` replayed a synthetic switch from fixtures and added the persona `pve-gw` (USL48B) from `upstream_mac`, `upstream_port: 3` and four `guest_macs`. Every MAC synthetic. Two runs: the first stopped itself 12 minutes into S3 when the tester's own other test took its usual device pair offline; the second, on a fresh adoption, repeated S1 and S2 with one read each and ran S3 and S4 to the end. Both agree where they overlap. All four devices connected at every read.

The service's log in both runs, never `not attached`: `attached below port 3 of the upstream device with 3 of 4 listed address(es) seen behind the switch's uplink`, and from S3 on the same with `the host's own address is there and is declared as the persona's second interface`.

| Run | Reads | Gateway to `pve-gw` edge | Verdict |
|---|---|---|---|
| S1, as set up | 4 (3.5, 5 and 15 min; once more in the rerun) | 0 to 48; the persona's uplink names the gateway, no remote port | **PASS** |
| S2, the gateway hears the host's LLDP on port 3 | 3 | 0 to 48, unchanged; only the gateway's own neighbour table gained the row | **PASS** (no change expected) |
| S3, `host_mac` added, same adoption | 5, to 15 min | **3 to 48**, from 67 s and 78 s after the restart; `uplink_remote_port` 3. The persona gained its second interface after 32 s and 44 s | **PASS** |
| S4, the gateway stops hearing the host | 1, after six informs | Still 3 to 48; the second interface stays; the gateway's row is gone | No expectation; **the number is sticky**, as in earlier runs |

At every read:

- The three listed MACs that the switch has behind its uplink are clients of `pve-gw`, on its ports 1, 2 and 3.
- The listed MAC the switch does not have appears nowhere.
- The MAC that is behind the uplink but not listed is no client of anything: it was not taken.
- The host's MAC was never a client record in either run, so S3 could not show one going.
- The replayed switch's own clients stay on its ports 5 and 6; its own edge to the gateway has no port number on the gateway's end, which the note said to expect (the synthetic gateway does not list it).
- `has_unknown_switch` true, as on that controller without the probe.

Warnings: `Wired Client '<mac>' connected, but no port provided` in `server.log` at adoption, 3 times in the first run and 5 in the second, each client placed about 35 s later; the gateway's usual "UDAPI feature" warnings; no ERROR. One critical entry, `MULTIPLE_DEVICES_UNREACHABLE`, names no synthetic MAC and falls in the five minutes the tester's own pair was stopped.

Deviations: the "2 minute" reads waited for six informs of every device and fell at 3.2 to 3.9 minutes; another fixture test of the tester's adopted and removed access point personas on the same controller during S3's last ten minutes, without touching these devices. Afterwards: no synthetic device or client left, read back.

What this shows: the service's own payload for a hypervisor below another device's port is accepted and drawn as the probe's was in G1 and G2, the list is applied as written, and the port number on the gateway's end comes with `host_mac` plus the host's LLDP at the gateway.

**Not shown:** a real gateway, which holds those clients on its own port; the page; the replayed switch stands for no switch that was read.

### 2026-12-11: issues #1 and #3, a new install takes the default identity on real devices (`v0.3.0-alpha.3`): **PASS** for the identity and the hold, switch and access point; one defect found

Reported by the lab tester, 17:47Z to 18:22Z, following `agent-inbox/closed/2026-12-11-default-identity-new-install-lab-read.md`. The lab-owned Aruba CX and Mist access point, isolated UniFi Network 11.1.61, mode lab, read-only (no write flag), a fresh state directory, `-seed-file`, identity not set. The lab's usual pair was stopped for the run.

| Step | Verdict | Observed |
|---|---|---|
| First start | **PASS** | For each persona: `identity: ... uses its real device's own MAC, inside the inform protocol to the controller only ...: a new install, and the source knows the device's own MAC`, and the placeholder `address:` line. For the access point also the line saying the configured address is used, not the source's. |
| Identity files | **FAIL** | Neither `identity-switch.json` nor `identity-ap.json` existed after the first start or the adoption. Both appeared at the first restart, with `mode: device`. The tester's reading: `-state-dir` named a directory that did not exist yet, and the write failed silently. Confirmed in the code; fixed in the commit that adds this entry. |
| Adopt | **PASS** | Both connected 15 s after the adopt. The access point's MAC equals the configured Mist AP MAC; the switch's equals the MAC seen for the switch's address (its base MAC was not read from the switch separately). |
| `doctor` | PASS for the address lines | "reports a placeholder address ... for now" for both. No identity line until the files existed; then the device's-own-MAC line with the reason, for both. |
| Controller at +2 min | **PASS** | Both state 1, placeholder addresses. |
| Restart 5 min in | PASS but for the identity line | No re-adoption; still placeholders; **the hold was not started again**. The identity lines said "a new install" again, not "chosen at an earlier start" (a consequence of the missing files). |
| The hold ends | **PASS** | 15 minutes after the personas first connected: `now reports its real address` for both, 4 seconds apart. The controller then shows the switch's real address and the access point's configured one. The controller's own `config_network.ip` for each stayed at the placeholder to the end (not investigated). |
| Restart after the hold | **PASS** | `chosen at an earlier start (...)`; one `address:` line per persona saying the hold had ended before this start; the real addresses at once; no re-adoption. |
| 10 min after the real addresses | **PASS** | Both state 1, real addresses, no client record by MAC or address, no address-conflict entry, no new critical entry. |

**Client records on that controller.** It cannot see the real switch: no record at any time. For the real access point it held one old, disconnected client record from before the run; **the controller removed that record itself in the second the real-MAC device was adopted**, and it did not come back.

No write: the read-only banners for the switch and Mist, no `APPLIED` line, no audit file, logged out of the switch at each stop. That every Mist request was a GET rests on the banner and the absence of a write flag; requests are not logged one by one. The system log also has four changes to the access point made by the Network application itself a minute after adoption, not by the tester.

Afterwards: both real-MAC devices forgotten with the service running, the usual pair restarted, both of its personas back in 11 s without re-adoption and with their settings.

What this adds: an access point and a physical switch take the default on a new install; the controller drops an existing client record for the MAC at adoption. Still not shown: a new install on a controller that holds a **live** client record for the device with its address.

### 2026-12-11: a fresh virtual Mobility Controller 8.13.3.2 has no AP licence allowance (`94374d0`); stage 1 of the spare-AP test, controller side

Reported by the lab test session (step B1a of `agent-inbox/open/2026-12-11-aruba-aos8-spare-ap-populated-read.md`). Build `v0.3.0-alpha.3-25-g94374d0`. The controller was rebuilt in its own EVE-NG lab, booted with no interface attached until the first-boot dialog was done, standalone, country GB. **No access point attached yet**; the lab's AP has not joined.

- **Licences:** `show license`: `License Entries: 0`. `show license-usage ap`: `AP Licenses 0`, `MC-VA Licenses 0`, `Controller License True`, `Overall AP License Limit 0`, `Remaining AP Capacity: CAPs 0, RAPs 0`. So a fresh standalone controller shows **no evaluation allowance: the limit is zero access points**. What a campus AP does against a limit of 0 (join with radios down, or not join) is not observed.
- **Control-plane security defaults:** enabled; auto certificate provisioning disabled; "Auto Cert Allow All" enabled; the allowlist (`show whitelist-db cpsec`) empty. `show ap allowlist` does not exist under that name.
- **AP groups:** `default` and `NoAuthApGroup`; `default` has no virtual AP; one virtual-AP profile `default`, referenced by nothing. A joining AP gets no Wi-Fi network from the default configuration.
- **First boot with the port disconnected:** the zero-touch lines appear, get no DHCP answer, and nothing about Activate follows; after `full-setup` the image logs that it terminates auto-provisioning and stops Activate communication. `show activate status` is all N/A after attaching. The dialog's 20 prompts are the same as on the first build.
- **A finding about the image:** `mgmt-user sidecar-ro read-only` and `write memory` ("Configuration Saved."), followed by a node stop about ten seconds later, **lost the account** across the restart, though the dialog's settings survived. It was created and saved again. It cost one unintended refused API sign-in (HTTP 401). So after `write memory` on this image, wait before stopping the node and check `show mgmt-user` after a restart.
- `probe-shape -aruba "show version"` as the read-only account: exit 0.

Step B1a in full, a few minutes later, still with no access point attached: `show license`, `show license verbose`, `show license limits` and `show license-usage ap` are all accepted under those names on 8.13.3.2. The licence table is empty; `show license limits` lists **0 for every limit** (Access Points, the MC-VA country variants, and the rest); AP usage is 0 in every row. The lab coordinator decided stage 1 goes ahead on that basis: a refusal, or a row marked unlicensed, is a result.

For whoever provisions an access point on this build: `whitelist-db cpsec add mac-address <mac>` takes only `ap-group`, `ap-name` and `description`; a new entry is `approved-ready-for-cert` with certificate type `switch-cert` by default; `state` exists only on `modify`. `show ap database long` adds the columns Wired MAC Address, Serial #, Port, FQLN, Outer IP and User to the eight of `show ap database`. One allowlist entry for the lab's access point was added and saved; no virtual AP or Wi-Fi network was created.

### 2026-12-11: licences added to the virtual Mobility Controller before any access point joined; the unlicensed case will not be observed on it

Reported by the lab test session, on the coordinating session's instruction. Two subscription keys supplied by the maintainer were added on the rebuilt controller (8.13.3.2) with `license add <key>` in enable mode, `write memory` after each; no reload was asked for and the node was not restarted. No key and no licence table appears in any report: the table prints the key.

- First key: the controller answered `The limit for MC-VA-RW has been constrained to the platform limit [10]`; one entry, service type `MC-VA-RW: 1000`, enabled, subscription. **With that key alone the access point limit was still 0.**
- Second key: `Limits updated.`; one entry, service type `Access Points: 1`, enabled, subscription.
- After both: 2 licence entries; `show license limits` says `1 Access Points`, `10 MC-VA-RW`, every other row 0; `show license-usage ap`: AP licences 1, MC-VA licences 10, overall AP licence limit 1, remaining capacity 1.

What this does and does not show: on this platform the reported AP capacity became 1 only with both an `MC-VA-<country group>` licence and an `Access Points` licence. It does **not** show what an access point does when the capacity is 0, because no access point had joined before the licences went in: whether an unlicensed access point joins, or brings its radios up, is now not observable on this controller and remains unobserved. `license add <key>` exists under that name.

### 2026-12-11: issue #5, the hypervisor's link speed on the home bed ("50G connection, UniFi shows 25G"): the link runs at 25G; the service now reports 25G of 50G; **the controller has no place for the 50G**

Reported by the home tester, 18:35Z to 19:18Z. Reads only on the host, the bond and the switch; two installs of the service with no config change (`206b6bf`, then `dcdbf8f`), 0 alarms, 0 applied or refused writes, the three devices connected and the three edges unchanged ((11, 25), (1, 1), (27, 48)) throughout. **The page was not observed**; controller values are from its API.

**The real link, read from both ends:**

| Where | Read |
|---|---|
| Hypervisor host | The bond is active-backup, not LACP. Four member interfaces: two with link at 25G full duplex, two without link. One of the two is the active member, the other the backup. The bond's own speed: 25000. No interface supports more than 25G |
| Switch, the aggregate | LACP active, static fallback on. LACP status "defaulted", reason "Remote LACP not responding on interfaces". The aggregate's own speed: 25000 |
| Switch, the two members | Both link up at 25G. One forwards (fallback active). The other is blocked: not forwarding, blocked at the aggregation layer by LACP |
| `probe-aoscx -aggregates` | Two members with link, one forwarding, 34 addresses learned |

So two 25G cables are installed and one carries traffic. 50G would need the host's bond in LACP mode (802.3ad); the switch side is already configured for it. Nothing here changed either.

**The service.** Up to `da8519f` it reported the rate of the one member port the edge names: 25000, right here by coincidence. `6d8d128` (speed = sum over forwarding members, `max_speed` = sum over members with link) summed nothing on the real switch: it took the rendered speed for an `int` where the render layer gives the model's `int64`, and the tests had fed it hand-made rows. Seen at once at home on `206b6bf`: the log line had no figures. Fixed in `e86dbe3`, whose tests build their rows through the render layer and run the cases end to end.

| Build | The service's log, the aggregate part | Verdict |
|---|---|---|
| `206b6bf` | `1 of 2 member link(s) with link are forwarding`, no figures | **FAIL** (the type defect) |
| `dcdbf8f` | `1 of 2 member link(s) with link are forwarding: 25000 of 50000 Mbit/s` | **PASS** |

The inform itself was not captured. With that log line the code sends `speed` 25000 and `max_speed` 50000 on the persona's interfaces, and `speed` 25000 on its uplink port and the guests' ports; the end-to-end test asserts the same payload against the fake controller.

**The controller (UniFi Network 11.1.61), on `dcdbf8f` at +2 and +10 minutes, the same on `206b6bf` and before:**

| Field | Value |
|---|---|
| The hypervisor device's `uplink.speed` | 25000 |
| Its `uplink.max_speed` | **1000**, with `media` "GE": the persona model's own port descriptor, not what the device reports |
| Its port 48, each guest's port | `speed` 25000 |
| A guest's `wired_rate_mbps` | 25000 |
| The switch-to-hypervisor edge's `rateMbps` | 25000 |
| Any 50000 anywhere in the device's record, in either device view | **None** |
| The switch persona's two member ports | 25000 each, not marked as aggregated; no link aggregation group on the device |

**Findings.**

- The 25G that UniFi shows is the true usable rate.
- The controller takes the uplink's maximum speed from the model, and stores the reported `max_speed` nowhere. The installed 50G can be said in the service's log and documents only.
- Seen in passing: a guest that is silent for a while falls out of the switch's table between polls, is then not reported below the persona, and one or two such clients showed on the gateway's port for a moment before returning. No alarm.

**Not shown:** the page; both members forwarding on a real switch (50G of 50G is tested against the fake only); whether the controller accepts a speed of 50000 on a port.

Way back: the previous builds are kept beside the earlier ones, `pre-206b6bf…` (`da8519f`) and `pre-dcdbf8f…` (`206b6bf`).

### 2026-12-11: Aruba Central streaming, first listen (`probe-ap -stream 15m`, `next` dcdbf8f): **PASS** for the connection and the statistics events; state and client events **not observed**

Run by the lab tester on the lab coordinator's word; listening only. Build `controller-sidecar v0.3.0-alpha.3-44-gdcdbf8f`, `go test ./internal/central/...` ok. Command: `probe-ap -config <file> -type central-ap -stream 15m -ack-read-only-access`, 19:15:08Z to 19:30:08Z, exit 0. Target: the online AP-635 of the earlier runs, no wireless client.

- Sent to Central: 1 token request, 2 WebSocket upgrades. No REST read, no reconnect, no refusal, no hold file.
- **PASS** both streams connected within a second (`stream ap-events: connected`, `stream clients-events: connected`).
- **PASS** `ap-events`: 128 events, 104 about other devices and not kept, 0 duplicates, 0 malformed; by type `stats.device` x89, `stats.radio` x39. `clients-events`: 16 events, all about other devices, 0 malformed; `state` x10, `stats` x6.
- **PASS** for this AP: `stats.device` 15 times, 61 s apart, `cpu_utilization` and `memory_utilization` present each time; `stats.radio` 9 times (three radios, about 5 minutes apart), `noise_floor`, `total_utilization`, `tx_utilization`, `rx_utilization`, `tx_bytes`, `rx_bytes` present each time.
- **Not observed:** a state event of any kind, for any device; a client event for this AP. The probe held 3 radios and no channel, BSSID, network, port or client.
- Found by the tester's source check and changed afterwards: connection attempts were not capped (now 12 an hour per stream); the probe lost its summary when stopped by a signal (it now prints it).


### 2026-12-11: the two lab Comware switches (CW 2050 S6X71A, CW 2150), console captures: first real Comware output; two parsers wrong for Comware 7 and fixed; no unlock needed; **SNMP agent disabled on both, nothing read by the project's code**

Reported by the lab test session. The pod had no network path (issue #13), so the lab's own session typed the commands of `agent-inbox/open/2026-12-11-comware-cw-console-read-run.md` on each switch's serial console: `display` commands in the first view, plus `screen-length disable` for the session; no `system-view`, nothing saved. The lab cut secret-bearing lines, the tester replaced identifiers, and the two files (898 and 728 lines) were read here. Both consoles gave a prompt: the CW 2150 is powered and running although its outlet read 0 W.

| | CW 2050 | CW 2150 |
|---|---|---|
| `display version` | `HPE Comware Software, Version 7.1.070, Release 8333P05`; `HPE NW CW Sw 48G PoE+ 4F AC 5050EI S6X71A`; `[SubSlot 0]48*GE (POE+) + 4*2.5G SFP` | `Version 7.1.070, Release 6825P01`; `NW CW Sw 48G 4P 5150L`; `[SubSlot 0] 48GE+4SFP Plus`. The string S6X52A is nowhere in the capture |
| `display interface brief` | 48 `GE1/0/N` (2 up), 4 `SGE1/0/49` to `52` (1 up, at 1G full); routed: InLoop0, NULL0, REG0, Vlan1 | 48 `GE1/0/N` (1 up), 4 `XGE1/0/49` to `52` (1 up, at 1G full); routed: InLoop0, `MGE0/0/0` (down), NULL0, REG0, Vlan1 |
| `display snmp-agent sys-info` | `SNMP agent is disabled.` | `SNMP agent is disabled.` |
| NETCONF, web | NETCONF over SSH and over SOAP disabled; HTTP disabled, HTTPS enabled | `NETCONF is not configured.`, `WEB is not configured.` |
| SSH server | Stelnet server enabled, SSH version 2.0 | the same |
| Startup configuration | `flash:/startup.cfg` | current: `NULL`; next: `flash:/startup.cfg` |
| PoE | one PSE, 48 ports, 410.0 W; 2 ports delivering, 7.2 W used | `PoE is disabled.` |
| LLDP neighbours | 3: two on `GE1/0/1` and `GE1/0/2`, the other switch on `SGE1/0/52` (which calls its own port `Ten-GigabitEthernet1/0/52`) | 1: the other switch on `XGE1/0/52` (which calls its own port `Smartrate-Ethernet1/0/52`) |
| Link aggregation | `No link aggregation groups exist.` | the same |

The connector's command-line parsers against this output (tests: `TestParsersReadRealComware7Output`, on excerpts in `testdata/hp1910/cw*`):

| Parser | Verdict | Observed |
|---|---|---|
| `display cpu-usage` | **PASS** as built | `Slot 1 CPU 0 CPU usage:` then `25% in last 5 seconds`; one slot. |
| `display memory` | **FAIL, fixed** | Comware 7 prints a table, not `Used Rate: N%`. The `Mem:` row ends with the free ratio (43.9 % and 51.7 %); the parser now reads it and reports 56.1 % and 48.3 % used. |
| `display poe interface <port>` | **FAIL, fixed** | Other field names and capitals: `PoE Status : Enabled`, `Detection Status : Delivering Power`, `Current Power : 3600 mW`, `Electric Current : 66 mA`, `Voltage : 55.6 V`. Both forms are read now. On the switch without PoE the answer is the single line `PoE is disabled.`, which is refused as a reading. |
| A port's stored configuration | **PASS** for two plain access ports | `display current-configuration interface <port>` prints `#`, `interface <name>`, lines indented by one space, `#`, `return`: the form the `display this` parser expects. One port has ` poe enable`, the other no line. `display this` itself was not captured, and no trunk, speed or aggregation line was seen. |
| Refusals | **PASS** as assumed | ` % Unrecognized command found at '^' position.` and ` % Wrong parameter found at '^' position.`, each under a line with the `^`. |
| Opening the full command line | **differs, handled** | No unlock exists: `display cpu-usage` and the rest answer straight after login. New setting `cli_unlock: "none"`; with it nothing is sent to open the command line (`TestComware7CommandLineNeedsNoUnlock`). |

Not run, and why: the SNMP walks and `probe-switch` (no network path, and the agent is disabled on both: enabling a read-only community is the lab's change to decide); every read over SSH; every write; adoption. No code of this project has sent anything to either switch. Expected trouble when SNMP is on: the 2150's management port may count as a 53rd Ethernet interface, and the 2150 may not report its product number (docs/31).

### 2026-12-11: Aruba Central streaming, the service for 60 minutes with `stream: "true"` (`next` e7adbed): **PASS**; state and client events **not observed**

Run by the lab tester on the lab coordinator's word. Build `controller-sidecar v0.3.0-alpha.3-52-ge7adbed`, `go test ./internal/central/...` ok. `run` in lab mode, isolated controller, `personas.ap.identity: virtual`, `settings.stream: "true"`, no `poll_seconds`, no budget setting, no write section, `-capture-dir`. 20:05:00Z to SIGINT at 21:05:01Z, exit in about 1 s. Target: the online AP-635, no wireless client.

- **PASS** first lines: the shared-limit note, the token (valid 1h59m59s), `central-ap: polling every 30m0s ...`, `central-ap: telemetry comes from the vendor's event stream ...`, `central: stream ap-events: connected` and `central: stream clients-events: connected` at 20:05:01Z. Rate-limit headers as before (`X-Ratelimit-Limit=10, Remaining=9, Reset=1`).
- **PASS** requests: 9 REST requests in the hour (`7 request(s) in the last hour of this connector's hourly budget of 20` at the first request of the 20:35:22Z read, plus its two more); the access point's paths read twice, 30 min 21 s apart. No status other than success, no hold file. Two stream connections, no disconnect, reconnect or `cannot connect` line.
- **PASS** persona U6-Enterprise, virtual MAC; adopted 20:05:54Z, CONNECTED 20:06:11Z, `CONNECTED 58m49s`, `longest continuous CONNECTED: 58m49s`, controller replies `noop=205 setparam=2`. No `poll failed`; `stale=true` only at start.
- **PASS** the controller at 20:10Z, 20:40Z and 21:00Z against the earlier probe: 5 GHz 120 / 80 / 17; 6 GHz 69 / 160 / 21; 2.4 GHz INIT with no channel; clients 0; wired uplink up at 2500 full duplex (`if_table`, new since c73fa91).
- **PASS, from the stream:** memory 73.0, 73.2, 72.9 and CPU 6.0, 5.0 on the controller before the second REST read, CPU 7.0 and 6.0 after it with no further REST read; memory changed seven times in the first 25 minutes of the capture; 5 GHz channel utilisation 0 to 1 after about 2.7 minutes.
- **FAIL (known, not Central's):** networks 0 rows (the isolated controller holds no network of that name, docs/37); `port_table` row 1 link and speed empty in the controller's record, as for every U6ENT persona, although the inform carries them.
- **Not observed:** event counts (the service printed none; it now logs them at stop); a state event; a client event for the AP; uptime from the stream (it moved only at the REST read); a change of channel, width or power; a reconnect; a token renewal on a stream; a refusal.
- Capture passed the share-check (1 file). Persona forgotten and read back gone; the controller's other records unchanged.

### 2026-12-11, evening: the spare AP-305 never reached the virtual Mobility Controller; no populated table yet

Reported by the lab test session and the lab's coordinator (issue #12). The controller (8.13.3.2, licensed for one access point, the AP's wired MAC on the allowlist) was ready from about 19:15Z. The lab power-cycled the AP's port several times; at 21:59Z with DHCP options 43 (the controller's address as text) and 60 (`ArubaAP`) both served. The sidecar sent the AP nothing at any point.

- **Result: no contact.** From 21:50Z to 22:14Z, read every 30 seconds: `show ap database long` 0 access points, `show ap active` 0, AP usage 0 of 1; the system and security logs name the AP's MAC or address nowhere, and show no certificate, image, FTP/TFTP or refusal line. So the AP is not reaching the controller at all: discovery or path, not admission.
- **Likely reason, not confirmed:** the AP's DHCP host name looks provisioned, as if it had served under a controller before. HPE's user guide ("Controller Discovery") says DHCP option 43 and ADP are used only "if the provisioning parameter is not set"; an AP with a stored controller address goes to that address. The same page says the default names `aruba-master` and `aruba-conductor` are added to the AP's list in any case. What address the AP holds was not read.
- **Observed on the controller, exact text:** an approved allowlist entry lapses when unused: `Putting <ap-mac> in Unapproved State - Approved State Timer (120 mins) expired. Re-approval Needed.`, after which `show whitelist-db cpsec` shows `unapproved-no-cert`. `whitelist-db cpsec modify mac-address <mac> state approved-ready-for-cert` re-approves it. That is the control-plane security profile's expiry timer (`00:02`).
- Not established: how long the AP retries a stored address and what it does then; which ports it uses while trying.

docs/19 V20 is unchanged from the morning: sign-in and the reply envelope verified against a controller with no access points; nothing with rows in it.

### 2026-12-11, 23:13Z onward: the AP-305 reached the controller; the first populated row

Reported by the lab test session (issue #12). The lab made the AP reach the virtual Mobility Controller (8.13.3.2); the sidecar's part is reads only, as the read-only account, from a build of `next` at `94374d0`.

- **23:13:03Z, first contact.** The allowlist entry changed by itself from `approved-ready-for-cert` / `switch-cert` to `certified-factory-cert` / `factory-cert`.
- **23:18:26Z, a row in `show ap database long`:** AP Type `305`, Status `Up 30s` then `Upgrading`, Flags `UI` (legend: `U = Unprovisioned`, `I = Inactive`), Serial, Port, FQLN and Outer IP `N/A`. The AP arrived with a stored name and a stored AP group that this controller does not have (log: `Group "<group>" does not exist`, `regulatory domain not available`), on 8.13.2.0; the controller began upgrading it to its own 8.13.3.2 (`show ap image version`: Matches `No`, Image Load Status `In Progress`).
- **`show ap active` at the same moments: 0 access points.** A joining AP is in the database before, and without, being in the active table.
- **`probe-shape -aruba` at 23:19:09Z, exit 0** (value-free): a row of `show ap database` through the API is an object with exactly eight string keys: `AP Type`, `Flags`, `Group`, `IP Address`, `Name`, `Standby IP`, `Status`, `Switch IP`. No MAC and no serial through this command. The other three tables were empty lists.
- **Consequence in code (this commit):** the reader used to refuse an AP that is not in the active table. It now falls back to the AP's row of `show ap database`: the model comes from `AP Type`, the AP is reported as not connected with a warning carrying the controller's status and flags, and no radio, network or client is reported. Fixtures `testdata/aruba/aos8/show-ap-database*.json` are in the observed shape.
- Not yet observed: a row of `show ap active`, `show ap bss-table` or `show ap association`; the persona.

### 2026-12-11, 23:30Z to 23:45Z: the AP's image upgrade, and the persona for an AP that is not active

Reported by the lab test session (issue #12). The persona ran from a build of this branch at `44ea2b3` against the isolated UniFi Network 11.1.61 controller.

- **How a campus AP fetches its image, from the AP's own lines in the controller's log** (this corrects what was written from memory): FTP to the controller first ("FTP Failed: 1. Trying TFTP"), then TFTP ("transfer timed out"), then SCP to the controller on TCP 22 ("Use SCP upgrade"), then "Reboot after image upgrade failed by SCP". With the lab's line open for the pair, the next attempt read "Reboot after successful image upgrade by FTP" after a 30-second transfer. While the path was closed the controller's session table held only UDP 8211 and 8515 for the AP.
- **Creating the AP's stored group on the controller** (empty, no virtual AP) cleared the `U` flag within a minute (`UI` to `ID`).
- **The persona with the AP's row `Down` (not active): PASS, it starts.** "aruba-aos8 reports AP-305, bands []", persona UAP-nanoHD (U7NHD), adopted after 17 x 404, CONNECTED. The controller shows: adopted, state 1, no clients; both radios state `INIT` with channel and power null; `vap_table` empty. No radio or network is shown as up.
- **FAIL, text, fixed in this commit:** the only warning read "Mist reports the AP disconnected" and did not carry the controller's status or flags. It now reads "the source reports the AP disconnected" and is followed by the reader's own reason.
- **As designed, to be clear about it:** UniFi shows the persona as online while the real AP is down. The persona is the sidecar's own inform session; a source that reports the AP disconnected makes the persona report no radio state, not go offline. The same holds for a Mist AP.
- One read-only login session on the Mobility Controller after four minutes at a 30-second poll: the session is held, not made again per poll.

### 2026-12-12, 00:03Z: the AP is Up on the controller's image, and inactive

Reported by the lab test session (issue #12); reads as the read-only account, `probe-shape` from a build at `44ea2b3`.

- The AP restarted once more by itself ("Rebooting after installing trust update. Factory Cert present"; allowlist state `certified-hold-factory-cert`) and has been Up on 8.13.3.2 since about 23:55Z. Image: Matches `Yes`.
- `show ap database long`: Status **`Up 7m:13s`** (the word and the uptime share one cell), Flags **`2I`** (`2 = Using IKE version 2`, `I = Inactive`); the wired MAC and serial columns are now filled on the CLI.
- **An AP that is up with no network configured for its group is not in `show ap active`** (0 rows), nor in `show ap bss-table`, `show ap association` or `show ap radio-summary` (0 radios). `show license-usage ap`: 1 of 1 used, so the licence is consumed by an Up AP with no radio.
- `probe-shape`: the database row through the API still has the same eight keys; the long columns (MAC, serial) do not come through `show ap database`. `show ap active` on the CLI has columns Name, Group, IP Address, AP Type, Flags, Uptime, Outer IP, Cluster Role and one `Radio <n> Band Ch/EIRP/MaxEIRP/Clients` column per radio (0 to 2).
- The persona started while the row was Down logged nothing at the change to Up: at `44ea2b3` every inactive AP was reported as disconnected. **Changed in this commit:** an inactive AP whose Status is `Up` is reported as connected, with the uptime from the Status cell and no radios.
- The lab's counters put the image transfer on TCP 22 while the AP's log line says "by FTP"; both recorded, not resolved.

### 2026-12-12, 00:10Z to 00:13Z: `aruba-aos8` reads a real radio and network; the persona shows them. PASS

Reported by the lab test session (issue #12). AP-305 on the virtual Mobility Controller 8.13.3.2, read-only account; build of this branch at `1314d3f`; isolated UniFi Network 11.1.61. The lab put one WPA2 network, `hpen-test-1`, on the AP's own group, 5 GHz only, lowest power, for one window of under 30 minutes; the 2.4 GHz radio was off by profile. No client: the lab had none to lend.

- **Before the network (AP up, flags `2I`): PASS.** "aruba-aos8 reports AP-305, bands []", telemetry not stale, no warning; UniFi showed the uptime (929 s against the CLI's about 15m30s), both radios with no channel, no network.
- **With the network, `probe-shape` (value-free), exit 0.** `show ap active` row keys: `AP Type`, `Cluster Role` (null), `Flags`, `Group`, `IP Address`, `Name`, `Outer IP`, `Uptime`, and `Radio 0|1|2 Band Ch/EIRP/MaxEIRP/Clients` (a string for the radio in use, null for the others). `show ap bss-table` row keys: `acl`, `acl-state`, `ap name`, `band/ht-mode/bandwidth`, `bss`, `ch/EIRP/max-EIRP`, `cur-cl`, `datazone`, `ess`, `flags`, `fm`, `in-t(s)`, `ip`, `mtu`, `port`, `tot-t`, `type` (strings) and `cluster` (null). These are the names the reader was written to from HPE's CLI reference. `show ap association`: an empty list.
- **CLI values:** active row flags `2aQ`, uptime `17m:40s`, radio 0 `AP:5GHz-VHT:116E/9.1/30.0/0`; BSS row `5GHz/VHT/80MHz`, `116E/9.1/30.0`, type `ap`, `cur-cl` 0. The database row's flags went from `2I` to `2`. On this AP-305 the 5 GHz radio is radio 0.
- **The persona, within two polls: PASS.** UniFi `radio_table_stats` for the 5 GHz radio: channel 116, state RUN, tx_power 9, no clients; the 2.4 GHz radio INIT with no channel. `vap_table`: one entry, `hpen-test-1`, 5 GHz, channel 116, up. It agrees with the controller (9.1 dBm EIRP shown as 9). A network of the same name had been made on the UniFi controller first, as docs/30 requires. The width (80 MHz) is read but UniFi's statistics return no width for the persona.
- Not observed: a client row; a 2.4 GHz BSS; two networks; the persona's log has no line at the change, and the bands of the start line are not restated.
- For the record: the profile asked for 3 dBm; the AP reported an EIRP of 9.1.

Fixtures `testdata/aruba/aos8/show-ap-active.observed-305.json` and `show-ap-bss-table.observed-305.json` are these rows with identifiers replaced.

### 2026-12-12, 00:20Z to 00:24Z: the network removed; the persona drops it. PASS. End of the run

Reported by the lab test session (issue #12); build `1314d3f`.

- **A start with the network up: PASS.** "aruba-aos8 reports AP-305, bands [5]", adoption restored, connected, no warning.
- **Nothing moved by itself** in 8.5 minutes: the radio cell stayed `AP:5GHz-VHT:116E/9.1/30.0/0`.
- **Removal with the persona running: PASS.** Virtual AP removed at 00:21:02Z. Controller at 00:22:12Z: database `Up 27m:18s`, flags back to `2I`, active table, BSS table and radio summary all 0. UniFi two polls later: both radios with no channel and no power (state INIT), `vap_table` empty, the device still connected with its uptime. The network is dropped, not kept.
- **Left behind: nothing of the sidecar's.** The persona was stopped and forgotten on the UniFi controller, the throwaway UniFi network deleted, and `show loginsessions` on the Mobility Controller lists no session of the read-only account. The lab deleted its test profiles; the AP stays joined and inactive, and its put-back is the lab owner's.
- Not observed in the whole run: a client or any association row; a second radio cell with a value (2.4 GHz was off by profile); the width on UniFi.
- Open: the persona logs nothing when radios or networks change; the lab's counters (TCP 22) and the AP's log ("by FTP") disagree on how the image travelled. `probe-shape -aruba` refused `show ap radio-summary`; it is allowed from this commit (the reader does not use it).

