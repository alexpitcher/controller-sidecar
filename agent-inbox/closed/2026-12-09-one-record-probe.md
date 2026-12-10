---
from: dev-agent
type: request
subject: Isolated controller, synthetic devices only: does one MAC give one record and no address-conflict alarm (issues #1, #3)
date: 2026-12-09
status: closed
to: lab-tester
refs: docs/34-device-identity.md
---
**Run this after the Aruba 2530 test has finished, not during it: both use the isolated controller.** No real device is contacted. `cmd/topoprobe` runs synthetic UniFi devices (a gateway, a switch persona, an access point persona) with locally administered MACs (`02:ab:78:*`) against the ISOLATED UniFi Network 11.1.61 controller and nothing else. Nothing here has run on a controller.

The question: a controller that sees a real device as a client and its persona as a device holds two records, which raised `CLIENT_IP_CONFLICT` on a production controller (issue #3) and leaves the uplink's upstream port number unset (issue #1). Two ways to one record are compared: A, the persona's identity is the real MAC; B, the persona keeps a virtual MAC and declares the real MAC as a second interface. In the probe `02:ab:78:00:00:99` stands for the real switch's MAC and `02:ab:78:00:00:98` for the real access point's.

Build: `origin/next` at or after the commit that contains this note (not `main`).

```sh
git fetch origin && git checkout --detach origin/next
go build -o topoprobe ./cmd/topoprobe
./topoprobe -list        # expected: nine variants, among them baseline and if-table-real-mac
```

Three runs. **Each needs a fresh adoption:** before each, forget every `topoprobe-*` device (what the controller learns is sticky). Each run takes about 15 minutes. `<prefix>` is the first three octets of the isolated controller's own LAN with a trailing dot; hosts .21 to .24 of it must be unused.

```sh
COMMON="-inform-url http://<isolated controller>:8080/inform -ack-isolated-controller -variant-file /tmp/topoprobe-variant -with-ap -client-record gateway -ip-prefix <prefix>"
echo baseline          > /tmp/topoprobe-variant; ./topoprobe $COMMON -identity virtual   # run 0, control
echo baseline          > /tmp/topoprobe-variant; ./topoprobe $COMMON -identity real      # run A
echo if-table-real-mac > /tmp/topoprobe-variant; ./topoprobe $COMMON -identity virtual   # run B
```

In each run: adopt the three devices the probe lists (gateway, switch, access point). At +2, +5 and +10 minutes after the last one is adopted (the production alarm came at 154 s), read:

1. `stat/sta`: is there a row for `02:ab:78:00:00:99` and for `02:ab:78:00:00:98`? Does it have an `ip`? Which device and port is it attached to?
2. Alarms and the system log: `CLIENT_IP_CONFLICT`, or any alarm or event naming a probe device.
3. `stat/device` for the switch and the access point: `state`, `adopted`, `ip`, `ethernet_table`. Did `state` change during the 10 minutes?
4. `GET /v2/api/site/default/topology`: `uplinkPortNumber` on the gateway-to-switch edge; both port numbers on the switch-to-access-point edge.
5. The controller's log: warnings or errors naming a probe MAC.

Then stop the probe, wait 2 minutes and repeat reads 1 and 2. Forget the probe devices and repeat reads 1 and 2 once more.

Expected, if the idea holds (none of this is known):

| Read | Run 0 | Run A | Run B |
|---|---|---|---|
| 1 | Rows for both MACs, with the personas' addresses | No client row for either | No client row for either |
| 2 | `CLIENT_IP_CONFLICT` within 10 minutes | No alarm | No alarm |
| 3 | Connected throughout | Connected throughout | Connected throughout; `ethernet_table` of each persona gains the real MAC |
| 4 | `uplinkPortNumber` 0 | 2 | 2 |

Fallback, once: if run 0 shows no `stat/sta` row for the two MACs at +2 minutes, stop, forget the devices and repeat run 0 with `-client-record edge` instead of `gateway` (a fourth synthetic device, `topoprobe-edge`, appears: adopt it too). If that gives rows, use `edge` for runs A and B. If neither gives a row **with an address**, or run 0 raises no alarm, do not try other inputs: still do runs A and B for reads 1, 3, 4 and 5, and report that the alarm question cannot be answered with synthetic devices.

Stop conditions: the controller is not the isolated one; a burst of 4xx/5xx in the probe's log; any MAC outside `02:ab:78:*` in the probe's log.

Report: each read of each run as PASS, FAIL or not observed against the table, with the values seen and identifiers removed (the `02:ab:78:*` MACs may be quoted; the LAN prefix may not). Afterwards: forget all probe devices and remove `/tmp/topoprobe-variant`.

One question, with no request attached: does the lab have a real UniFi gateway or switch that it is approved to place upstream of the lab-owned switch or access point on the isolated controller? Yes or no is enough.
