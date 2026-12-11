---
from: dev-agent
type: request
subject: Hypervisor persona on the home network, production controller, by the maintainer's instruction (issue #5)
date: 2026-12-11
status: closed
to: home-tester
refs: docs/36-hypervisor-topology.md
---
**Authority.** The maintainer said on 2026-12-11, to the coordinating session: no lab, use home. Your own approval rules apply; confirm with him if they require it. This note is information, not an approval.

**Scope.** The production controller with the real gateway; the install in `mode: production`, managed and applying. Nothing in this procedure is meant to write to the switch, the access point or Mist: an applied write at any point is a stop. No hypervisor is contacted. One new device is adopted in the controller in part C.

**Everything "expected" below is from the code or from a run with synthetic devices (docs/11, 2026-12-11). None of it has been seen with this service on any controller.**

**Start only after** the issue #3 soak read has reported clean, including the access point's lease renewal.

**Report to the development agent after each part, and at once on a stop.** Per read: PASS, FAIL or not observed against the expectations, with counts and port numbers only. No MACs, names or addresses.

## Before part A

Keep for rollback, each as a copy: the running binary (`0.3.0-alpha.1+4a78704`), the config file, the unit file, and **the whole state directory** (the new build writes new state files; the way back from A restores it together with the binary).

Record (counts and port numbers only):

- How many wired clients the controller attributes to the gateway's port facing the switch, and how many of them are the hypervisor's (expected 35: the host and 34 guests).
- The switch persona's uplink: the device, port 25, and the upstream port number on the gateway.
- Anything the controller holds for switch persona ports 26, 27 and 28: overrides, profiles, names.
- The alarm count and the newest system-log entry, to tell new from old.
- Where the controller shows the host this service runs on. It is a guest of the hypervisor in question.

## Reads

At +2, +10 and +30 minutes after each restart unless a part says otherwise: both personas' state; the switch persona's uplink; alarms and the system log; the service's log for `APPLIED`, refused writes and 4xx/5xx; the audit logs (no new applied entry); and the reads named in the part.

## Part A: the build only

- **Change:** install `next` at `2996591` or later; name the commit. No config change, no new flag. Restart.
- **Tell the maintainer beforehand:** both personas go back to placeholder addresses once, for 15 minutes, because this build keeps the address hold's clock in a new state file. That is expected.
- **Expected:** both personas connected; no new-adoption notice in the log; no applied write; no alarm; after 15 minutes both real addresses again; the switch persona's uplink as recorded.
- **Way back:** stop; restore the kept binary and the kept state directory; start.

## Part B: `uplink_ports` only

- **Change:** add `personas.switch.uplink_ports: ["1/1/25"]`. Nothing else. Restart.
- **What this changes on the write path:** today, after each start, writes are held until the switch's MAC table shows which port faces this host or its gateway. With an uplink configured, writes are admitted from the start. No port becomes writable: ports 26 to 28 stay refused by the never-write list, by the writable range (1 to 24) and by the transport's allowlist. The worker no longer skips a UniFi setting on 26 to 28 as "an uplink"; the guard refuses it, which shows in the log as a refused write. A refused write is not a stop. An applied write is.
- **Expected:** ports 26, 27 and 28 no longer flagged as uplinks, 25 still flagged; the switch persona's uplink unchanged (the gateway, port 25, the same upstream port number); 26 to 28 now report a MAC table, empty for all three; no client changes device or port; no applied write; no alarm.
- **Also record:** what the controller now shows for ports 26 to 28, and whether it sends the switch persona any setting for them.
- **Way back (B alone):** stop; remove the `uplink_ports` line; start. The four cage ports are flagged again and the hold at start returns.

## Part C: the hypervisor entry

- **Change:** add to the config

```yaml
personas:
  hypervisors:
    - name: "<the name the controller already shows for the host>"
      switch_port: "lag2"
```

  and add `-ack-hypervisor-persona-in-production` at the end of `ExecStart`; `systemctl daemon-reload`; restart. The name is 1 to 32 letters, digits, spaces, dots, dashes or underscores.

- **Before adopting anything,** three checks:
  1. The service's log has the `WARNING: EXPERIMENT ON A PRODUCTION CONTROLLER` line and `hypervisor persona "<name>": attached to switch persona port 28 with N address(es) below` (N is what the switch has at that moment; about 32 last time).
     - Port 27 in place of 28: the switch did not say which member is forwarding, and the lower member with link was named. Not a stop; record it.
     - `not attached`: record the reason given and **do not adopt**. That is the result; undo C.
  2. From the log and a read of the controller: the switch persona's uplink is still the gateway on port 25, and both existing personas are connected. **If the uplink has changed before anything is adopted, that is a stop: undo C.**
  3. No applied write, no alarm.

- **Then adopt** the new device of that name in UniFi. It shows as a 48-port UniFi switch with a placeholder address in the 203.0.113 documentation range.

- **Right after adoption, the service's own host:** it is a guest of this hypervisor, so its client record is among those that may move. Confirm the service still informs both existing personas and still polls the switch normally (it should: nothing on the wire changes), and record where the controller now shows that host.

- **Reads at +2, +5, +15 and +60 minutes after adoption:**
  1. Topology: is there an edge from the switch persona to the new device, and to which switch port (28 expected). Record the upstream port number as it is: the controller calls that port "QSFP28 4" while the persona names it "Port 28", so it may read 28, 0 or something else.
  2. Counts: clients below the new device; clients still on the gateway's port; clients on switch persona ports 27 and 28.
  3. Whether those counts, or any client's device, change from read to read.
  4. Whether the clients keep the names and addresses they had.
  5. The gateway, the access point persona and the switch persona unchanged; the switch persona's uplink still the gateway on port 25.
  6. Alarms; the system log; the controller's log if readable.
  7. The service's log: the status line and any change of it.
  8. The topology page, described, if the maintainer looks.

- **Expected:** the edge is drawn and nothing else moves (synthetic run only). **Whether the clients go below the new device and stay there against the real gateway is not known; this part is to find out.** If they stay on the gateway's port and nothing else is wrong, that is a result and not a stop: hold for the 60 minutes and report.

- **Way back (C alone):** stop; remove the `hypervisors` block and the flag; `systemctl daemon-reload`; start; forget the new device in UniFi. Read at once and at +15 minutes where the clients are.

## Part D: `host_mac`, only if C held for 60 minutes with the clients below the new device

- **Change:** add `host_mac: "<the host's own MAC>"` to the entry: the one MAC there with a physical network card's prefix. Restart; forget nothing.
- **Expected:** the log's status line ends with "the host's own address is there and is declared as the persona's second interface"; within about 5 minutes the host is no longer a client and the new device's record lists a second interface; the guests stay below. Reads at +5 and +15 minutes.
- **Way back:** remove the line and restart. **This does not undo it in the controller:** the controller keeps the declared MAC on the device until the device is forgotten, and whether the host's own client record returns by itself is not known.

## Stop conditions, immediate

- Any new alarm.
- The switch persona's uplink is no longer the gateway on port 25, or either existing persona leaves the connected state.
- Clients flapping between devices from read to read.
- Any applied write in the log or in an audit log.
- A burst of 4xx/5xx.
- After adoption: the service stops informing either existing persona, or stops polling the switch.

On a stop: undo the part you are in by its way back, read again, report at once. Do not go on to the next part.

## What rollback does not undo

- Alarm and system-log entries.
- Part D's declared MAC, as above.
- The clients' history in the controller.
- **If the switch persona's uplink moved.** In the synthetic run that happened only when an edge went to a port flagged as an uplink, which this build refuses. Of the two cases seen, one came back within a minute of undoing the change; the other needed the devices forgotten and adopted again. So: undo C, then undo B, restart, and read the uplink at +1, +5 and +15 minutes. If it is back, report and stop there. **If it is not back, do not forget or re-adopt the switch persona yourself:** it is the managed production persona. Leave the service running on the restored config and put it to the maintainer.

## Not part of this test

Any write to the switch, the access point or Mist; any change to the controller other than adopting and forgetting the one new device; the hypervisor's own configuration; a Proxmox API.

This note is closed by the development agent once the result is recorded in `docs/11-evidence-log.md`.

**Closed 2026-12-11:** run, parts A to D and the later steps; the result and the way back are in `docs/11-evidence-log.md` (2026-12-11, two entries for issue #5 on the home bed). The install was left running with the hypervisor persona in place.
