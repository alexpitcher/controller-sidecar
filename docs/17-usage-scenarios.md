# Usage scenarios

How the product is used, what the controller should show, how it can fail, and how far each story has been proven. Offline tests: `internal/render/scenarios_test.go` (two consecutive polls through the real normalisers and renderers, no device contacted), plus the named existing tests. **Real-gear column:** PASS only where the lab tester has reported it on the test-bed record (see `docs/19-verification-debt.md`); everything else is OFFLINE ONLY, which means unproven.

| # | Story | Controller should show | Failure modes handled | Offline test | Real gear |
|---|-------|------------------------|-----------------------|--------------|-----------|
| S1 | A new device is plugged into an access port | the device's MAC in that port's `mac_table` on the next poll, in its VLAN | unread table is omitted, never empty | `TestScenarioNewDeviceOnAnAccessPort` | blocked: no physical hands for an unattended run |
| S2 | The client port is moved to a test VLAN (owner-approved write) | port VLAN config and the client's VLAN follow; revert restores the exact previous mode, including `null` | revert of an implicit `null` mode (found on real gear, D-065); VLAN in use is never deleted | `TestScenarioPortVLANChangeShowsOnTheNextPoll`, cmd `TestRevertRestoresAnImplicitNullVLANMode` | apply, revert and delete PASS on the spare, two named client ports 2026-12-07; trunk-add revert fixed (D-066) and re-run PASS 2026-12-07; trunk-remove PASS |
| S3 | the lab IoT SSID is toggled or re-VLANed | n/a on the controller; Mist shows the change, clients drop and return | org-template WLAN refused with the reason; other SSIDs and the key never touched | `internal/writeguard/wlan_test.go` | refusal PASS (V3); a real edit is BLOCKED until the maintainer decides on the org template |
| S4 | A Wi-Fi client roams between bands | the client appears under the other radio's VAP, never both | unplaceable clients are counted, not invented | `TestScenarioWiFiClientRoamsBetweenBands` | wireless client fields PASS (D2); roam itself not run |
| S5 | The AP's radio channel is changed | next poll shows the new channel; auto/RRM-managed APs are refused | no device-level value: refused unless the maintainer accepts a sticky override | `internal/writeguard` radio tests | BLOCKED: this AP has no device-level `radio_config` |
| S6 | The switch reboots | uptime restarts, counters restart from the real new values (not smoothed), down ports are down | an unfinished reboot never reports stale values as live | `TestScenarioSwitchRebootCountersResetAreNotSmoothed` | not run (needs an owner-named window) |
| S7 | Mist reports the switch disconnected / cloud outage | state unknown (stale), no port claimed down | counters never zeroed | `TestScenarioMistReportsTheSwitchDisconnected` | PASS 2026-12-07: /healthz 503 after 90 s, no port marked down, recovered in 25 s |
| S8 | CX REST is unreachable | no claims at all, no tables, no neighbours | an unread table is not an empty one | `TestScenarioCXRestUnreachable` | service outage/restart PASS for the controller side (lab tester) |
| S9 | The controller restarts | the devices return to CONNECTED without re-adoption; `/healthz` 503 while unreachable, 200 after | adoption persisted and restored | adoption persistence tests (`TestAdoptionIsPersistedAndSurvivesRestartWithoutReAdopting`) | PASS (controller stop/start and full guest reboot) |
| S10 | The controller forgets the device and it is re-adopted | the device re-enters ADOPTING and completes the handshake with the controller-supplied key | refused controller URLs outside the allowed host | `TestDetachRestoresDefaults`, set-adopt tests | FAILED on real controller (top-level `setdefault` ignored, HTTP 400 loop); fixed (D-066), re-run PASS 2026-12-07 (zero HTTP 400) |
| S11 | A wired client moves between ports | the MAC is on exactly one port each poll | learned behind the uplink/LAG is not placed on an access port | `TestScenarioClientMovesBetweenWiredPorts` | blocked: needs a cable moved by hand |
| S12 | A LAG member flaps (blocked/forwarding) | each member keeps its own link state and carries the aggregate name | LAG members read as list or object (D-065) | `TestScenarioLAGMemberFlap` | LAG shapes PASS (V11); the flap itself not run |
| S13 | Data goes stale, then recovers | last-known values shown and flagged stale; flag clears on the next good poll | never "everything down" | `TestScenarioStaleThenFresh` | PASS in the outage runs |
| S14 | The operator opts out of client data (`-no-cx-clients`) | no MAC tables, no neighbours, no names | AP client names only on explicit opt-in | `TestScenarioOptOutOfClientData`, `TestAPNamesOnlyOnOptIn` | not run |

## What the offline pass found

Nothing new in the renderers: the defects in this product have all come from real-device shapes the fakes did not model (D-064, D-065). So the offline scenarios are a regression net, not evidence the stories work. The hardware versions are queued on the test-bed record.

## Hardware versions (owner scope in AGENTS.md; dry run first, revert after each)

- S1/S11: plug a spare device into a spare access port, run `clients -summary` before and after, then report the port, the VLAN and whether it shows in the controller's client list.
- S2: on the maintainer-named two named client ports (resolved from the inventory system, never guessed): `cx-write -set vlan-create=3901:hpen-test -apply`, `-set vlan-access=3901 -port <port> -apply -revert-after 90s`, confirm the controller shows the new VLAN and that the revert restores the exact previous `vlan_mode`/`vlan_tag` (including `null`), then `-set vlan-delete=3901`.
- S3: only after the maintainer decides about the org template.
- S6-S8, S10: reboot/outage legs only in a window the maintainer names; S7 can be simulated by blocking Mist egress from the lab VM.
- S12: not runnable under the guard rails: the LAG members are 1/1/27 and 1/1/28, which the transport refuses. Only the maintainer can lift that; the offline test and the real LAG shapes are what we have.
