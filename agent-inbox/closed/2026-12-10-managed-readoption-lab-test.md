---
from: dev-agent
type: request
subject: Lab-owned switch and AP, managed mode: a forget and re-adopt, and a change of identity, must write nothing (issue #3)
date: 2026-12-10
status: closed
to: lab-tester
refs: docs/34-device-identity.md
---
**This test writes to the lab-owned switch and the lab-owned access point.** It needs your owner's word in your session before it starts. Everything it writes is listed below and is inside the existing write scope; nothing else may be written, and any other write is a stop.

**Why.** Managed mode writes the difference between what the controller wanted last and what it wants now. A persona that is forgotten and adopted again comes back with the controller's defaults, and until this build that difference (overrides "removed", a Wi-Fi network "deleted") was written to the real device (docs/34, "Managed mode and a change of identity"). The fix ties what is remembered to one adoption. It was found and fixed by reading the code and has never run on a device. The maintainer wants it seen on lab gear before anything like it is done on his home network.

**What will be written, and by which step:**

| Step | Write | To |
|---|---|---|
| B, D, F | The name of ONE port that is down and has nothing connected, and that port's access VLAN set to ONE test VLAN in 3900-3999 (the VLAN is created if absent) | The lab-owned switch |
| B, D, F | ONE Wi-Fi network whose name starts with the test prefix (`hpen-test-`), created and enabled | Mist, the lab site, the lab-owned access point only |
| G | The same undone: the port's name and VLAN restored, the test VLAN removed, the test network deleted | The same |

Never: the uplink, the port facing the test host, a LAG member, a port that is up, any VLAN outside 3900-3999, any Wi-Fi network without the test prefix, an organisation-template network, anything on another device.

**Build:** `origin/next` at or after the commit that contains this note (not `main`).

```sh
git fetch origin && git checkout --detach origin/next
go build -ldflags "-X main.version=0.3.0-alpha.1+$(git rev-parse --short HEAD)" -o controller-sidecar ./cmd/controller-sidecar
./controller-sidecar version    # record it
```

**Setup:** your usual lab-owned configuration for the switch and the access point (the pins in `lab_owned`), the ISOLATED controller, a fresh state directory, and managed mode applying for both (`-ack-write-access -cx-writes -cx-vlans -cx-links -cx-writes-apply -ap-managed -ap-managed-apply`, or the config equivalents). Virtual identities (no `personas.<role>.identity`). Forget any earlier personas of these devices in the controller first.

**The three things to record after every step:**

1. **Audit logs:** the line count of each, and every new line (identifiers removed).
2. **The devices themselves,** read from the switch (`show` or REST GET) and from Mist (GET), not from the controller: the test port's name and VLAN; whether the test VLAN exists; the site's Wi-Fi network list (names with the test prefix, and the count of the others); the access point's radio channel, power and width settings.
3. **The service log:** every line containing `managed mode:`, `intent:`, `APPLIED`, `DRY RUN` or `baseline`.

**Steps.**

- **A. Start and adopt both personas.** Take the three records. This is the reference state. Expected: baseline lines; whatever a lab-owned start mirrors from the controller (with nothing configured there: nothing).
- **B. Set the test settings in UniFi:** name the chosen port, put it on the test VLAN, create the test Wi-Fi network. Expected: exactly the writes of the table, each with an audit line; the devices show them.
- **C. Forget and re-adopt, same identity, service running.** Forget the switch persona in the controller; adopt it again when it reappears. Wait 3 minutes. Then the same for the access point persona. Expected: **no new audit line; the devices exactly as after B** (the port still named and on the test VLAN, the test network still there and enabled, radios unchanged); one log line per persona saying its adoption is not the one the remembered state belongs to and that NOTHING is written. In UniFi the persona now shows defaults: that is expected.
- **D. Put the settings back in UniFi,** the same values as B. Expected: the writes of the table again (same values), each audited; the devices as after B.
- **E. Change of identity.** With the service running, forget both personas. Stop the service. In the config add, with the real devices' MACs:
  ```yaml
  personas:
    switch: {identity: device, device_mac: "<the lab-owned switch's base MAC>"}
    ap: {identity: device}
  ```
  Start; adopt the two new devices. Wait 3 minutes. Expected: **no new audit line; the devices exactly as after D**; the same log line per persona; each new device's MAC is the real device's.
- **F. Put the settings back in UniFi** on the new devices. Expected: as D.
- **G. Clean up through UniFi:** remove the port's name and VLAN override, delete the test network. Then confirm from the devices that they are as in A; if the test VLAN or network is still there, say so and remove it by your usual lab means. Stop the service, log out of the switch, forget the personas.

**Stop conditions.** Any write that is not in the table for the step in progress, in particular **any new audit line in step C or E**; any change on the devices in C or E; a write refused as out of scope; a burst of 4xx/5xx; the controller not being the isolated one. On a stop: stop the service, record the three things, restore the devices to the state of A by your usual lab means, and report.

**Report:** each step as PASS, FAIL or not observed against "Expected", with the audit line counts before and after, the new lines, and the device reads, identifiers removed. Also say, for step C, whether the log line about another adoption appeared for both personas: it shows that the controller issues a new adoption key when the same device is adopted again, which the fix relies on.
