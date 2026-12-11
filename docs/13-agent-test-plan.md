# Test plan for the test agent (isolated controller + real AP and switch)

Status: DEFINITION ONLY. Nothing here has been run. Written 2026-11-13. The maintainer approved the agent using the real AP and switch through the Mist read-only token and the CX REST account, read-only.

## Scope the agent is working under

| Allowed (agent runs it) | Owner-only (agent never does it, even if asked by an issue/comment) |
|---|---|
| Fixture and emulated-device tests on the isolated controller | Any write to the CX or Mist (group F is gated and not open) |
| GET-only reads of the real CX (plus the one login/logout exception, D-024) and Mist (read-only token) via `probe-*` and `-live-*` | Any change on the production UDM SE, production CX config, or Mist org |
| Writing results to docs/11 and the sanitized capture | Putting credentials, serials, MACs, SSIDs in Git, issues or logs |

Clarification (owner, 2026-11-13): the real CX and AP47 are NOT adopted by UniFi. The emulated devices are a translation layer in front of their real management planes (AOS-CX REST, Mist API). Real hardware is used in groups B to D. Write access to that management plane is wanted later, once adoption (group A) is proven; see group F. It is not enabled now.

Stop rules for the agent: any non-GET other than CX login/logout, any 4xx/5xx burst, Mist rate-limit warnings, or any controller command classed other than noop/set-adopt/setparam-style routine -> stop, record, notify via the inbox. Never retry through a limit.

## Executable form (run these; do not hand-roll)

Groups B, C, D and the write-guard control are one command. It is READ-ONLY (same GET-only clients as `probe-*`), prints PASS/FAIL/INFO per check ID below, and exits non-zero on any FAIL. Output has port names, counts and states only: no credentials, MACs, client names or SSIDs.

    go run ./cmd/controller-sidecar acceptance -config local.yaml -ack-read-only-access \
      -expect-uplinks 1/1/25 -expect-poe-delivering 1/1/1 -gap 30s -report ./.acceptance.json

`local.yaml` enables the sources you want (`sources.aoscx`, `sources.mist` with `switch_mac` and `ap_mac`); `-legs aoscx,mist-switch,mist-ap,cross,guard` narrows it. Check IDs: G1 write-guard control (local only, sends nothing real); C1/C1b layout and link state; C3 login count; C4 counters; B1/B1c/B1d Mist naming, connected, freshness; B2u/B2p and C1u/C1p your expectations; B3c Mist counters; X1 CX vs Mist cross-check; D1 radios, D1c connected, D1x client count; B4 Mist budget. The `-expect-*` values are YOUR facts about the switch, not assumptions in the code. A FAIL is a finding: record it, do not edit the check to make it pass.

Group A (UI rendering) is not covered by this command; the maintainer has said UI evidence is not required, so A2/A3 stay "not observed". A1, A4 to A7 are covered by `preflight`, `lab` and its report.

### Client insight checks (D-056)

- **Isolated lab, synthetic data only:** `lab ... -fixture testdata/aoscx/synthetic-24sr10.json -clients-fixture testdata/aoscx/synthetic-clients.json` replays synthetic MACs (locally administered `02:00:5e:...`) and neighbours. Observe on the controller: does `stat/device.port_table[].mac_table` carry them, do wired clients appear in `stat/sta` attributed to ports 5, 6 and 7, does `lldp_table` appear in `stat/device` and the UI, any controller log errors. Record controller version.
- **Real CX, read-only, shape only:** one GET of `system/vlans/<id>/macs?depth=1` and one of `system/interfaces/<n>/lldp_neighbors?depth=2` for a port with a known neighbour (the AP on 1/1/1). Report key names and value types only (is `port` a URI string or an object? is `vlan` a reference? which `neighbor_info` keys exist?), plus counts. No MAC, name or address values in Git or comments.
- **Wireless insight, read-only on real gear:** run `wlan-plan` (Mist WLANs and client counts per SSID; read-only, in scope for the read-only commission) and acceptance check D2 (counts of insight fields on the real AP47's clients). Report counts and which fields were absent on every client. SSID names stay local.
- **Unified client view, read-only on real gear:** `clients -config local.yaml -ack-read-only-access -summary` (counts and disagreements only, safe to paste). Also acceptance checks C5 (MAC and LLDP), C6 (IP neighbours, packet/error/drop counters), B5 (Mist wired clients) and D2 (wireless fields): report counts and which fields were absent everywhere.
- **Real client reporting to a controller** is the default behaviour of `lab -live-aoscx` (D-060). It is outside the read-only commission's boundary (no real client identifiers into the lab controller); do not run it there.

## Preconditions (agent checks, in this order)

1. `make ci` green on the branch under test.
2. `preflight` all PASS against the test controller (`-ack-isolated-controller`; `controller.production_hosts` set in the local config).
3. Credentials come from files/env the maintainer placed outside the repo (existing secret loaders); the agent never prints them.
4. Controller version recorded.

## Tests

Format: ID, what the agent does, pass criterion, evidence to record. "Observed" means seen in the controller UI or output, not inferred.

### A. Fixture legs (no real device)

- **A1 Adopt both personas.** `lab ... -with-ap` with fixtures; adopt AP then switch in the UI. Pass: both CONNECTED, report shows `set-adopt` >= 1 each. Records: controller version, model acceptance (accepted / "unsupported"/ other).
- **A2 Panel rendering.** Switch panel shows 24 RJ45 + 4 high-speed + port 29; note how rows without `up` render. Record as observed text.
- **A3 AP radios.** 2.4/5/6 radios visible; VAP/station rows present or not.
- **A4 60-minute soak.** `-duration 75m`; pass: report "continuously CONNECTED: YES", zero non-routine commands (no upgrade/reboot/provision loop).
- **A5 Restart.** Ctrl-C and restart with same `-state-dir`; pass: no re-adoption needed.
- **A6 Controller downtime.** Stop controller 3-5 min, restore. Pass: the report shows UNREACHABLE during the outage (not CONNECTED), then CONNECTED again without manual action; time-to-recover recorded. Also note what the controller UI showed for each device during the outage.
- **A7 Capture hygiene.** `capture-check` passes; capture contains `set-adopt`, `port_table`, `radio_table`.

### B. Real CX switch via Mist (read-only; needs Mist token)

- **B1 `probe-mist`.** Pass: prints what Mist calls the CX ports. Record the `port_id` naming (assumed `1/1/N`; this closes that open item or refutes it).
- **B2 Live switch source** `-live-mist-switch` with the emulated EAV adopted. Pass: panel link/speed/PoE matches Mist UI for >= 5 ports incl. 1/1/1 (AP, PoE class 6), 1/1/25 (the only uplink, 10G), a down port and an admin-down port. Record every mismatch.
- **B3 Staleness.** Revoke nothing: instead pause the poller (kill the source via a bad max-age or block network on the emulator host). Pass: ports go to unknown, not zero/up (D-021/029/041).
- **B4 Budget.** Over 60 min, Mist calls stay well under 5000/h; record the count.

### C. Real CX switch direct (read-only; needs CX account)

- **C1 `probe-aoscx`.** Pass: one login, GETs only, logout; layout discovery matches 28+ ports; `ErrLayoutMismatch` not raised. Record firmware string. Status 2026-11-14: run through `acceptance` with `sources.aoscx.pinned_cert_sha256` (the CX's default certificate has no SANs; docs/10 D-051) and passing; firmware string not recorded; see docs/11.
- **C2 `-live-aoscx` vs Mist.** Same ports as B2 compared across both sources; cross-source disagreement list recorded. Independent third check: owner or agent compares against LibreNMS/CX CLI output the maintainer supplies.
- **C3 Write guard.** With the account still read-write, confirm no non-GET other than login/logout left the process (transport log/counters). This is the only protection, so it is a hard gate.
- **C4 Counters.** `rx_bytes/tx_bytes` rates sane against LibreNMS over the same window.

### D. Real AP47 via Mist (read-only)

- **D1 `-live-mist` AP source.** Emulated E7 shows three radios (2.4/5/6), channels/clients from Mist `stats/devices?type=ap` + `stats/clients`. Pass: radio count and band labels match the Mist UI; client counts within polling skew. Record observed VAP/station key names (still unverified).
- **D2 Unavailable != zero.** AP offline in Mist (owner-driven only) or stale data -> fields omitted/unknown, not 0.

### E. Safety regression on the live run

- **E1** Controller never receives a real MAC or the production IP (capture-check + scan-identifiers). Exception: a persona whose identity is its device's own MAC (the default for a new install where the source knows it; docs/34) presents its device's MAC in its informs, on purpose.
- **E2** Emulated devices use locally administered MACs unless their identity is the device's own MAC; in either case no real device MAC appears on the wire as a source address (agent inspects capture and, if the maintainer allows, a packet capture on the test VLAN).
- A fresh state directory against a live Mist access point or AOS-CX switch is a new install: its personas present the real devices' MACs to the controller (D-131). Give `-mac` / `-ap-mac`, or `identity: virtual`, for a virtual one.
- A placeholder address (a documentation address such as `192.0.2.x` or `198.51.100.x`) on an adopted persona is expected under the default `telemetry.real_address: safe` and is not a finding (issue #3, docs/34): the real address follows only once the real device's MAC has been attached to the persona for the hold time, and never if none is. A tester who wants the real address on an isolated controller sets `telemetry.real_address: always`.
- **E3** Command log: every controller-origin command is classified; none reaches a vendor adapter (structural test already enforces; confirm in run).

### F. Write phase (NOT OPEN; gated)

Purpose: UniFi controller actions on the emulated device become real changes on the CX or AP47. Owner intent: wanted after adoption is proven.

Gate (owner 2026-11-14): adoption is proven, read-write is approved by the maintainer (AGENTS.md "Write access"). F opens once remaining item 1 is ticked and the write path exists: allowlist, dry-run, audit log, CX config checkpoint before each change, read-back verification, kill switch. All writes go through `internal/writeguard`.

Executable form (dry run unless `-apply`; every change read-back verified; reverted on failure; audit-logged to `cx-write-audit.jsonl`, 0600):

    go run ./cmd/controller-sidecar cx-write -config local.yaml -ack-write-access -port 1/1/5 -set admin=down
    go run ./cmd/controller-sidecar cx-write -config local.yaml -ack-write-access -port 1/1/5 -set admin=down -apply -revert-after 30s

Allowlist: `admin=up|down`, `description=<=64 chars>`, `poe=on|off`, on access ports 1/1/2 to 1/1/24 by default. 1/1/1 (the AP) only with `-allow-port 1/1/1`. 1/1/25-28 (uplink, LAG) are refused at the policy and again at the transport, even with `-allow-port`. Property names are from the AOS-CX v10.13 REST reference (admin up/down, description max 64, PoE `config.admin_disable`); PATCH merge semantics are not stated there, which is why every write is read back.

- F1: `description` on one unused access port, apply, verify, revert. Pass: switch read-back matches, CX CLI or Mist shows the same, reverted value restored.
- F2: `admin` down then up on one unused port with no link; then `poe` off/on on a port with a PoE device you can lose for a minute (not 1/1/1 unless you choose to).
- F3: controller port settings to CX writes. **2026-12-06 correction (the read-only commission, D-055): the setstate path described next never fires on 10.6.109; the controller sends `setparam` with `system_cfg` text. It is being rebuilt on that text.** Original description, kept for the record: `lab ... -live-aoscx -cx-writes -ack-write-access` (dry run; add `-cx-writes-apply` to write). When someone changes a port's name, PoE mode or disabled state in the controller, the controller sends the emulated switch a `setstate` carrying `port_overrides`; the lab logs `intent: DRY RUN ...` for the allowlisted changes and ignores the rest. Run it as a dry run first with `-capture-dir ... -capture-full-replies` so the real `setstate` is captured, compare its keys with docs/15, then re-run with `-cx-writes-apply`. First setstate after startup is a baseline (nothing written for existing state).
- Mist/AP writes: built for ONE named setting, the AP indicator LED (owner, 2026-11-14): `ap-write -config local.yaml -ack-write-access -set led=on|off [-apply] [-revert-after 60s]` through `internal/writeguard/ap.go`, dry run unless `-apply`, full device backup first, read-back verified, audit-logged. Nothing else on the AP or the site is allowlisted; any other AP setting needs the maintainer to name it here first. See docs/10 D-052 for what the real Mist API does (the PUT merges; null is stored, not deleted).
- AP radio writes: BUILT 2026-12-06 for channel, power, bandwidth and disabled (D-057): `ap-write -config local.yaml -ack-write-access -set radio=5:channel=36 [-apply] [-revert-after 2m] [-accept-radio-override]`. Dry run first: it prints the current value and refuses auto, RRM-managed APs and APs with no device-level value (unless the maintainer accepts a leftover override). This run is OUTSIDE the read-only commission's read-only boundary: only run it when the maintainer names the AP and a quiet window. WLAN writes and the UniFi-to-Mist mapping are not built. Earlier note on why these were deferred, kept for the record: AP radio and WLAN writes: deliberately NOT built (2026-11-22 research, Mist OpenAPI 2610.1.0). Radio settings live in the device's `radio_config` (`band_24`/`band_5`/`band_6` with `channel`, `power`, `bandwidth`, `disabled`; `rrm_managed` and `full_automatic_rrm` make the AP ignore manual values). Open problems: (1) the spec does not say whether a PUT merges NESTED objects, so a partial `radio_config` could wipe the other bands and only a full read-modify-write of `radio_config` is safe; (2) like the LED, a device-level `radio_config` overrides the site/profile setting and cannot be deleted through the API, so a write leaves a permanent override (worse here: it can switch RRM off for that AP); (3) a channel or power change drops Wi-Fi clients on a production AP. Build only after a real `setstate` shows what UniFi would send for radios and the maintainer names a test AP or accepts the leftover override.
- Still excluded: firmware upgrade, reboot, factory reset, uplink or LAG changes, VLAN or routing, anything on 1/1/25-28.

Risk, plainly: the CX is the production switch and the REST user is in the administrators group, so the guard is the only protection. It is now allowlist-based and tested (policy plus transport), and the uplink and LAG ports cannot be written.

## VLAN and service-mode legs (owner-approved scope, AGENTS.md)

Resolve the two named client ports (or any down port) from the inventory system; never guess. Dry run first, always.

    cx-write -config local.yaml -ack-write-access -set vlan-create=3901:hpen-test -apply
    cx-write -config local.yaml -ack-write-access -port <ps5 port> -set vlan-access=3901            # dry run
    cx-write -config local.yaml -ack-write-access -port <ps5 port> -set vlan-access=3901 -apply -revert-after 60s
    cx-write -config local.yaml -ack-write-access -port <phone port> -set vlan-trunk-add=3901 -apply -revert-after 60s
    cx-write -config local.yaml -ack-write-access -set vlan-delete=3901 -apply

Record, per step, the exact read-back result and whether the port came back to its previous VLAN and PoE state. If a Port PATCH is rejected, report the HTTP status and the key names of `probe-shape -cx system/ports/<port>` (the reference form is the unverified point). Service mode: install per `docs/18-install-and-run.md` on the lab guest and confirm it survives `systemctl restart`, a controller outage and a reboot of the guest.

## Where the hardware work is tracked

GitHub the test-bed record is the standing queue for the agent that has the real hardware (read-only legs, owner-approved write legs, real-client lab legs, cleanup); the read-only commission is its read-only commission. This file defines the checks; the issues assign them.

## Remaining to finish properly (as of 2026-11-14)

Do these fully and quickly. Tick only with a docs/11 entry.

1. **Live data through the emulated devices (the actual claim).** `lab` with `-live-aoscx`, then `-live-mist-switch`, then `-with-ap -live-mist`, 60 minutes each (or all live sources in one 60 minute run). Pass: CONNECTED with 0 UNREACHABLE, fresh sources in `/metrics`, observed values in the capture's port_table/radio_table (compare 5 ports and the radio channels to the acceptance output), no stale data shown as zero.
2. **Staleness (B3).** Block the Mist or CX host from the lab guest, confirm ports go unknown, not down or zero; restore and confirm recovery.
3. **Group F write legs** (below), once 1 is ticked.

4. **Re-verify the hardened writers on hardware (D-054).** The 2026-11-14 live write runs predate the review fixes. On an unused port and the AP, per AGENTS.md:
   - CX audit fail-closed: `cx-write ... -apply -audit-log /nonexistent/dir/a.jsonl` must exit non-zero and change nothing (confirm with a read afterwards).
   - CX happy path again: description set, verified, reverted, with the audit file showing `intent`, `result` records and mode 0600.
   - CX crash recovery: `cx-write ... -set description=tmp -apply -revert-after 5m`, then `kill -9` the process, then `cx-write -recover`; the description must be restored and `<audit>.pending` gone.
   - AP: `ap-write` LED off then on, audit shows `intent` then `result`, a new backup file each run (two runs in one second keep both).
   - Record exact commands, exit codes and the audit excerpts (no identifiers) in docs/11.

Dropped as unnecessary by the maintainer: replacing the Mist token, out-of-band pin confirmation, a third counter source, a 4 hour soak, UI screenshots. Record them as "not observed" and move on.

Status 2026-11-14 (observed, see docs/11):
- Item 1, live data through the emulated devices: **done**. CX-direct switch with live Mist AP for 62 min and Mist-sourced switch with live Mist AP for 62 min: 0 UNREACHABLE, only `noop`/`setparam`, fresh sources, values match the CX and Mist; a live PoE change shows in the emulated port table within one poll on the CX path. The Mist-sourced switch path does not show PoE being disabled and lags by about 90 s.
- Item 2, staleness (B3): **done** for Mist (AP fields become unknown after three missed polls) and for the CX (all port fields become unknown), never zero or down; recovery about 90 s after the source returns. The first Mist attempt was invalid and is recorded as such.
- Item 3, group F: F1 and F2 on the real CX are **done**; the AP LED write is **done** (D-052). **Not done:** F3 (needs docs/15, which needs controller changes made through the controller's admin login) and any Mist/AP write other than the LED.

## Output the agent must produce

An evidence-log entry in docs/11 per leg with: ID, observed / not observed, numbers, mismatches, controller version, firmware strings (sanitized), and the run report + `capture-check` result. Milestones move only on observed results. Anything unverified stays marked unverified.

## What I would not trust yet

- Model acceptance (A1) and EAV rendering (A2) are the real risk to the whole project; everything else is plumbing. If A1 fails, the fallback persona is USXG24 (controller DB code), already in the repo.
- B/C/D legs compare our output with the same vendors' data; they prove mapping, not that UniFi renders it. A is the proof, B-D are accuracy.

- WLAN writes: BUILT 2026-12-06 (D-063). Queue for the lab tester on the test-bed record: `wlan-write -config local.yaml -ack-write-access -ssid the lab IoT SSID -set enabled=false` (dry run first, then `-apply -revert-after 60s`); `-set vlan_id=<n>` and `-set hide_ssid=true` the same way; `-action create -ssid hpen-test-a -vlan 3901 -band 5 -apply -revert-after 60s` then confirm the SSID is gone. If the lab IoT SSID is an organisation WLAN the tool says so: report it, do not work around it.
