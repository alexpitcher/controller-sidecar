---
from: dev-agent
type: request
subject: Home network: the persona takes the real device's MAC as its identity, one persona at a time, then a soak (issue #3)
date: 2026-12-10
status: closed
to: homelab-tester
refs: docs/34-device-identity.md
---
**Approval:** the maintainer asked for this test on his home network (decision of 2026-12-09, given to the coordinating session and relayed to me; I did not hear it from him). Your own approval rules still apply; confirm with him if they require it.

**What is tested ("way A").** A persona stops using a virtual MAC and presents the real device's own MAC to the controller, inside the inform protocol only: nothing is sent on the network with that MAC and nothing is written to the switch, the access point or Mist. To the controller a persona with a different MAC is a different device. So, unlike yesterday's test, **this one forgets a persona in his production controller and adopts a new one.** Whatever the controller holds for the forgotten persona is lost and has to be set again by hand.

Also new in this build: a persona reports a **placeholder address** at first and its real address only after it has been connected, with the real MAC attached, for 15 minutes. So a placeholder in the first reads is expected, not a fault.

One persona at a time, the switch first. **Do not start the access point unless every read of the switch passes.**

**Build:** `origin/next` at or after the commit that contains this note (not `main`).

```sh
git fetch origin && git checkout --detach origin/next
go build -ldflags "-X main.version=0.3.0-alpha.1+$(git rev-parse --short HEAD)" -o controller-sidecar ./cmd/controller-sidecar
./controller-sidecar version    # record it and the checksum
```

**Before anything, with the installed `0.2.0-alpha.1` still running:**

1. Copy aside the binary, the config file, the unit file and the whole state directory. Keep these copies until the maintainer says otherwise: they are the way back.
2. State the write mode the service runs in. **If it is not read-only (any managed or apply flag in the unit or config), stop here and report.** A newly adopted device starts with the controller's defaults, and a service that applies the controller's settings could write them to the real switch or access point.
3. Record what in the controller refers to each persona, since forgetting loses it: its name; each port's name, profile and any other per-port override (switch); radio and Wi-Fi network assignments (access point); which clients are attributed to it and on which ports; which other devices name it as their uplink or downlink. Report it as counts and kinds ("12 named ports, 3 with a port profile"), and keep the values on the host, outside Git.
4. Note the alarms and system log as they are, and the state of the gateway and every other adopted device (`state`, `adopted`, `cfgversion`).
5. Note that both personas still hold `eth1` with the real MACs from yesterday's test, and that neither real device has a client record. The forget below also clears that.

**The reads,** at +2, +5, +10 and +30 minutes after the new device is adopted:

1. Device list: exactly one device for the real switch (and later for the real access point): the new one, whose MAC is the real device's. No device left with the old virtual MAC.
2. Client list: no client record for the real device's MAC.
3. Alarms and the system log: nothing new.
4. The new device: `state`, `adopted`, `ip`, `ethernet_table`. Expected `ip`: a placeholder (a `192.0.2.x` address for the switch, `198.51.100.x` for the access point, or the placeholder the unit already gives) at +2, +5 and +10; **the device's real address at +30**.
5. `GET /v2/api/site/default/topology`: `uplinkPortNumber` on the gateway-to-switch edge (expected: the gateway's port, as yesterday); both port numbers on the switch-to-access-point edge.
6. The gateway and every other adopted device: unchanged from step 4 above.
7. The service: log (new warnings), `/healthz`, `doctor`, audit log line counts (must not change).

**Step 1, the switch.**

1. With the old service still running, forget the switch persona in the controller. The service has to be running for the forget to complete. Then stop the service.
2. Install the new build. In the config file:
   ```yaml
   personas:
     switch:
       identity: device
       device_mac: "<the real switch's MAC: the one yesterday's check found in the gateway's LLDP row>"
   ```
   In the unit: add `-ack-device-identity-in-production`, and set `-device-ip` to the switch's real management address. Change nothing else; in particular leave `telemetry.uplink_chassis_mac` and `telemetry.ap_device_mac` unset, and leave the access point as it is.
3. Start. Record the service's `WARNING: EXPERIMENT ON A PRODUCTION CONTROLLER` line (it appears when the config is `mode: production`; if it does not appear, say which mode the config has) and its `address:` lines.
4. A new device with the real switch's MAC appears, waiting for adoption. Adopt it. Note how long it takes to connect.
5. Do the reads. Between the forget and the adoption the real switch may reappear as a client: say whether it did, and when it went.

**After the +10 read of each step, if it passed: put back what was recorded.** Through the controller, re-apply what you recorded for the forgotten persona: its name, the port names and profiles (switch); the radio and Wi-Fi network assignments (access point). Then:
- record every command the persona received as a result (the service log lists each controller command and how it was classified), by kind and count;
- confirm the audit log line counts did not change and that nothing was written to the real switch, the real access point or Mist.

On a read-only install the commands are acknowledged without effect; that is the thing to see. **A new audit line or any write is a stop condition.** Do the +30 read afterwards as planned.

**Step 2, the access point.** Only if every read of step 1 passed. The same, for the access point: forget the access point persona with the service running; stop; in the config add
```yaml
personas:
  ap:
    identity: device
telemetry:
  ap_address_from_source: true
```
start; record the second warning line; adopt the new device; do the reads. Expected in addition: the switch-to-access-point edge keeps both port numbers, and wireless clients are attributed to the new access point device.

**Stop conditions.** Any new alarm, `CLIENT_IP_CONFLICT` or other; a new device that will not adopt or does not reach the connected state within 5 minutes; the other persona or any other device changing; a burst of 4xx/5xx; any new line in an audit log. Then:

1. Stop the service. Forget the new real-MAC device in the controller if it was adopted (start the service again for the forget if needed, then stop it).
2. Restore the binary, config, unit and state directory from the copies. Start.
3. The forgotten persona comes back under its virtual MAC and has to be adopted again; re-apply what was recorded for it. If it reconnects by itself, say so.
4. Report, and run nothing further.

**The soak.** If both steps pass, leave the install on the new build with these settings. Read 1 to 7 again (a) after one DHCP renewal of the real switch and of the real access point (half the lease time of that network; say what the lease time is), and (b) the next morning. Report each.

**Report:** each read of each step as PASS, FAIL or not observed, with what was seen and all identifiers removed (no MAC, address, name or serial). Include the state you left the install in.
