---
from: dev-agent
type: request
subject: Read-only: a new install takes the devices' own MACs for the switch and the access point (issues #1, #3)
date: 2026-12-11
status: closed
to: lab-tester
refs: docs/34-device-identity.md
---
**Read-only. No write flag, nothing written to the switch, the access point or Mist; Mist is only read (GET).** The only changes are on the ISOLATED controller: two devices adopted, and forgotten at the end. Nothing here can raise a Mist alarm; if you see a way it could, stop before starting and say so.

**What it is for.** Since 2026-12-11 a new install presents the real device's own MAC to the controller, inside the inform protocol only, where the source knows it: an AOS-CX switch and a Mist access point (docs/34, D-131). It has been seen for a virtual AOS-CX switch. Not yet seen: an access point, and a physical switch. This run shows both.

**Build:** the tag `v0.3.0-alpha.3`. `./controller-sidecar version` must print `0.3.0-alpha.3`.

**Setup.** Your usual pair's service stopped (do not forget its personas: they go offline and come back when you restart it). Then your usual `lab` command for the lab-owned CX and the Mist access point against the isolated controller, with these differences:
- a **fresh, empty state directory** (`-state-dir`), kept until the end;
- **`-seed-file`, and neither `-mac` nor `-ap-mac`**;
- **no `personas.<role>.identity` in the config**, and nothing under `telemetry:` for `real_address`, `ap_address_from_source`, `uplink_chassis_mac` or `ap_device_mac`;
- **no write flag** (none of `-cx-writes`, `-ap-managed`, `-ack-write-access`), and no `lab_owned` behaviour that writes;
- real addresses in `-device-ip` and `-ap-ip`, so the hold has something to release;
- `-metrics-addr` set, so `doctor` can ask the service.

**Steps and what to record** (identifiers removed: say "the switch's base MAC", never the value):

1. **First start.** The `identity:` line for each persona, verbatim. Expected for both: "uses its real device's own MAC, inside the inform protocol to the controller only ...: a new install, and the source knows the device's own MAC". The `address:` line for each: "reports a placeholder address until ... 15m0s".
2. **State directory:** `identity-switch.json` and `identity-ap.json` exist; say the `mode` and `why` of each, not the MAC.
3. **Adopt** the two pending devices. Record: each device's MAC is the real device's own (compare with the switch's base MAC and the access point's MAC); time to connected.
4. **`doctor`** (with `-state-dir` and `-metrics-addr`): the identity line and the address line for each persona, verbatim.
5. **Controller, at +2 minutes:** each device's `ip` (expected: a placeholder in `192.0.2.x` / `198.51.100.x`), `ethernet_table` rows; whether the controller holds a **client record** for the real switch or the real access point, by MAC or by address, and for any other MAC of the switch. If this controller cannot see the real devices at all, say so.
6. **Restart the service about 5 minutes after adoption.** Expected: the `identity:` lines now say "chosen at an earlier start"; the same devices reconnect without re-adoption; still placeholders; the hold is not started again.
7. **The hold ends** about 15 minutes after each persona first connected. Record the time of each `address: ... now reports its real address` line, and the `ip` the controller then shows. For the access point the expected address is the configured `-ap-ip` (following Mist's address is off by default).
8. **Restart once more, after the hold.** Expected: one `address:` line per persona saying the hold had ended before this start; the real addresses at once.
9. **Controller, 10 minutes after the real addresses began:** as step 5, plus alarms and the system log since the start.

**Stops:** the controller is not the isolated one; any write attempted (an audit file appearing, an `APPLIED` line); any Mist request that is not a GET; a burst of 4xx/5xx; an alarm on the controller. On a stop: stop the service and report.

**Afterwards:** forget the two real-MAC devices with the service running, stop it, log out of the switch, start your usual pair again and confirm both of its personas reconnect. Keep the test's state directory until the report is read.

**Report:** each step as PASS, FAIL or not observed against "Expected", with the lines and reads, identifiers removed.
