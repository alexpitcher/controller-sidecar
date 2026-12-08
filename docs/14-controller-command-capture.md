# Capturing the controller's commands (agent runbook)

Goal: record, completely and exactly, what the UniFi controller sends to the emulated switch (EAV persona) and AP (E7 persona) when someone changes things in the controller. That is the input for the only part not built yet: mapping a controller command to an allowlisted write on the real CX or Mist (docs/13 group F, F3). Do not guess any schema; every row in docs/15 must come from a capture.

Scope: the ISOLATED test controller and the two emulated devices only. Log in with the controller credentials the maintainer gave you (kept outside Git). Changes are made to the emulated devices in that controller, never on the production UDM SE. Nothing here writes to the CX or Mist; the emulator answers `ack-virtual`.

Execution standard: AGENTS.md. Finish the whole matrix; do not stop at the first command that works.

## 1. Run with full reply capture

    go run ./cmd/controller-sidecar lab -config local.yaml -ack-isolated-controller -ack-unadopted-model-code \
      -fixture testdata/aoscx/synthetic-24sr10.json -map mapping/cx6300m-24sr10-to-eav-xg-24-poe.yaml \
      -with-ap -mist-fixture testdata/mist -state-dir ./.lab-state \
      -capture-dir ./.lab-capture -capture-full-replies -report ./.lab-report.json -duration 120m

`-capture-full-replies` keeps every controller reply whole (all keys and values) with credentials redacted, SSIDs/serials/names/addresses pseudonymized. Fixtures feed the telemetry, so a live-data run is not needed for this. The replayed AP's persona comes from the fixture's own `model` (the example is an AP43, so a U6-Enterprise-IW) through `mapping/ap-mapping.csv`; edit the fixture's `model` to run another table row.

Optional second pass with live read-only sources (`-live-aoscx` etc.) to confirm nothing changes in the command shapes.

## 2. One change at a time

For each row of the matrix below: note the wall-clock time, make exactly ONE change in the controller (UI, or the controller's own local API with the same login), wait for at least two inform intervals, then list what arrived:

    go run ./cmd/controller-sidecar capture-commands ./.lab-capture

New entries since the last listing belong to the change you just made. Put it back (or note that it persists) before the next row. Several changes at once make the capture useless.

For config pushes (`_type: setparam` with `system_cfg`, which is how a 10.6.109 controller delivers every setting change; docs/15), use the diff view instead:

    go run ./cmd/controller-sidecar capture-commands -cfg-diff ./.lab-capture

It walks the capture in time order and, per device, prints what changed in `system_cfg` since the previous push (`+` added, `-` removed, `~` changed value). The lines are already sanitized; paste only those lines into docs/15.

## 3. The matrix (do all that the controller offers for these personas)

Switch (EAV persona):
1. Rename the device.
2. Port name on one port.
3. Port profile / port override on one port (e.g. change the native VLAN profile).
4. PoE mode on one PoE port: off, then auto (and other modes the UI offers).
5. Disable a port, then enable it.
6. Link speed / duplex / auto-negotiation on one port, if the UI offers it.
7. Port isolation, storm control, flow control, STP/edge/loop protection, if offered.
8. Aggregate two ports (LAG), then remove it.
9. Mirror a port (if offered).
10. Device settings: management VLAN, STP priority, jumbo frames, DHCP snooping, if offered.
11. Locate (LED flash) on, then off.
12. Restart, provision/force-provision, upgrade (these must stay virtual; capture what arrives, do not try to make them real).
13. Forget and re-adopt (capture what the controller sends at each step).

AP (E7 persona):
14. Rename the device.
15. Radio settings per band: channel, channel width, transmit power, enable/disable a radio (2.4, 5, 6).
16. Create a WLAN, edit its name/security/band/VLAN, assign it to the AP, disable it, delete it.
17. Locate on/off, restart, provision, upgrade (virtual).

Anything else the controller shows for these devices: do it and record it.

## 4. Document (docs/15-controller-commands.md)

One entry per change, from the capture, not from memory:
- the UI action and the time;
- the reply `_type` and `cmd`, and the full sanitized body (paste the listing for that entry);
- which inform fields changed afterwards (the next inform's port_table/radio_table), if any;
- the vendor operation it WOULD map to (CX PATCH or Mist call from the allowlist) or "no mapping" with the reason;
- status: OBSERVED (with the capture file name and time) or NOT OBSERVED.

Also record: the controller version, the inform interval, whether config arrives as `setparam` with `mgmt_cfg`, as `port_overrides`/`port_table`/`radio_table_override`-like keys, or as something else (state which key names you actually saw), and any command whose reply the emulator did not handle.

## 5. Finish

`capture-check ./.lab-capture` must pass before any capture file is shared or pasted. Run `make ci`, commit docs/15 (and only sanitized listings), push. If something blocked a row, say so in docs/15; do not mark it done.

After this, the mapping (F3) can be built from docs/15: each allowlisted row becomes a controller-command to writeguard operation, tested against the captured payload.
