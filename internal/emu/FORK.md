# Fork provenance: internal/emu and internal/inform

These two packages are a fork of [jamesbraid/unifi-emu](https://github.com/jamesbraid/unifi-emu).

- **Upstream commit:** `56542317eeb8c49868624d489d90db5dcd20f6af` (2026-11-01)
- **Licence:** MIT, Copyright (c) 2026 James Braid. Full text in `LICENSE.upstream` (same directory). It must stay with any copy of this code.
- **Forked on:** 2026-11-13. Baseline commit contains upstream files with **only the import path changed** (`github.com/jamesbraid/unifi-emu/inform` to `github.com/alexpitcher/controller-sidecar/internal/inform`). Upstream's tests pass unmodified on Go 1.24 (`go test ./internal/inform ./internal/emu`).

## What was taken

| Upstream | Here |
|---|---|
| `inform/` (TNBU packet, crypto, session, tables) | `internal/inform/` |
| root package `emu` (device, loop, registry, profiles, descriptor) and its embedded `model_profiles.json`, `model_overrides.json`, `capability_bits.json` | `internal/emu/` |

## What was deliberately left out

| Upstream | Why |
|---|---|
| `discovery/` (UDP 10001 L2 broadcast) | Decision D-008 / docs/07 M4: no broadcast discovery, directed inform only |
| `cmd/unifi-emu`, `cmd/unifi-emu-herder`, `cmd/modelgen`, `internal/adopt`, `internal/herder`, Dockerfile | Container/fleet tooling for upstream's CI use case; heavy dependencies (testcontainers, moby, otel); not needed |
| `itest_*`, `sweep_*` tests | Need Docker and a live controller |
| Upstream docs | Still at the upstream repo; `PROTOCOL.md` is the wire-level reference |

## Modification policy

1. Every change to a forked file is a separate commit after the baseline, so `git diff 5ca4303..HEAD -- internal/emu internal/inform` is the complete list of our changes (5ca4303 is the baseline commit).
2. Keep upstream's tests passing unless a change intentionally alters behaviour; then update the test in the same commit and say why.
3. Our own additions go in new files where practical (not edits to upstream files), to keep re-syncing possible.
4. Changes worth upstreaming (e.g. correct E7 and EAV descriptors) should be offered back as pull requests, but only when the owner asks for that.

## Our changes so far

Edits to upstream files are marked `controller-sidecar` in comments. New files are ours entirely.

| Commit | Change | Files |
|---|---|---|
| ba045c2 | Live telemetry overlay: strips upstream's hard-coded `up/speed/full_duplex/rx_bytes/tx_bytes` on port rows when attached; observed state wins over controller-echoed tables | `inform/telemetry.go` (new), small edit in `inform/session.go` |
| 5c3fea9 | Telemetry provider hook; corrections to the `USWF001` (add port 29) and `UAPA697` (radio nss 2/4/4) descriptors | `emu/telemetry.go`, `emu/personas.go` (new); small edits in `emu/device.go`, `emu/loop.go` |
| 619dee2 | Count and classify every controller reply; refuse a `set-adopt` URI whose host is not the configured controller | `emu/commands.go`, `inform/uripolicy.go` (new); small edits in `inform/session.go` (new `EffectInformURLRejected`, appended so upstream values keep their numbers), `emu/device.go`, `emu/emu.go` |
| 79dfbae | AP telemetry overlay: radio table / radio stats keyed by name (strips invented channel, tx_power, utilisation, station counts) and `vap_table` replaced by exactly the observed VAPs | `inform/telemetry.go` |
| 2ea4666 | Adoption persistence: `Session.State()/Restore()` (saved inform URL is never restored), `StateStore` hook, save on change, delete on `setdefault`, fail closed on unreadable state | `inform/state.go`, `emu/persist.go` (new); small edits in `emu/device.go`, `emu/emu.go` |
| bb2ac27 | Log redaction (`mgmt_cfg`, error bodies), owned inform HTTP client (no redirects/proxies, timeouts), exact-URL set-adopt policy (`WithAllowedInformURLs` replaces `WithAllowedInformHosts`) | `emu/redact.go` (new); edits in `emu/loop.go`, `emu/device.go`, `emu/commands.go`, `emu/emu.go` |
| 1dda2eb | Recorder hook: `WithRecorder`, record each payload, controller reply and HTTP-status event; `Session.LastPayload()` | `emu/record.go` (new); small edits in `emu/device.go`, `emu/loop.go`, `emu/emu.go`, `inform/session.go` |
| (this commit) | Reachability tracking: `Emu.Reachability`, UNREACHABLE after 3 failed informs, recovery on next valid answer | `emu/loop.go` (`informOnce` result tracking, `noteResult`), `emu/emu.go`, `emu/device.go` (two fields) |
| (issue #9) | An adopted device answered HTTP 400 for 6 informs in a row over at least five minutes gives up its adoption key and returns to PENDING, as after a `setdefault` (the controller forgot it while the device was not running). No other answer counts, and any other answer or none restarts the count. `WithKeyRejectedReset` changes or switches off the policy | `emu/rejected.go` (new); one call in `emu/loop.go`, one field each in `emu/device.go` and `emu/emu.go` |
| (issue #3) | `Emu.AdoptionID`: a digest of the device's MAC and adoption key, empty while unadopted, so a caller can tell one adoption from the next without seeing the key | `emu/sink.go` |

Upstream behaviour is unchanged unless one of these features is used: with no telemetry attached, no URL policy and no command inspection, the forked packages behave as upstream (upstream's own tests still pass, plus `TestWithoutTelemetryUpstreamDefaultsUnchanged`).
