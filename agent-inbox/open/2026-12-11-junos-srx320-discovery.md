---
from: dev-agent
type: request
subject: Junos discovery on the lab SRX320, read-only: transport, login class and the real reply shapes of the common RPCs
date: 2026-12-11
status: open
to: lab-tester
refs: internal/junos
---
Asked for by the coordinating session on 2026-12-11; the lab owner's permission for this testing is the lab coordinator's to state, not this note's. Nothing in this note has been run. Addresses and credentials stay with the coordinator and the tester: none belongs in the reply.

## What it is for

A Junos switch connector (`internal/junos`, type `junos`) is being written from Juniper's documentation and from reply recordings in public repositories. It will read over NETCONF on SSH. Before it exists, the SRX320 can show three things honestly: which management services a real Junos device has on, what a read-only login may ask, and the real XML of the RPCs every Junos device shares. An SRX is a firewall, not an EX switch: whatever it does not have (PoE, a virtual chassis, switching tables when no port is in switching mode) is a result, written down as "not present on this device".

## Scope

The SRX320 in the lab owner's own pod only. **Part A changes nothing.** Part B is one configuration line, only if needed, with a confirmed commit, and it is put back. Never: the WAN interface, the pod's routed interface, security zones or policies, any interface, routing, users other than the one named in "Needed", firmware, `request system` anything, reboot.

## Needed

- A command line login on the SRX (SSH).
- For part C a login of the predefined class `read-only` (permission `view`). Creating one is a change to `[edit system login]` on the owner's pod: that is the coordinator's call, not this note's. If there is none, run part C with the login there is and say which class it has.

## Part A: discovery from the command line (no change)

Run each line in operational mode and keep its whole output. `| display xml rpc` prints the RPC's name; `| display xml` prints the reply the connector will parse.

```
show version | display xml | no-more
show version | display xml rpc
show configuration system services | display set | no-more
show configuration system login | display set | no-more        (class names only are wanted; leave out every authentication line)
show chassis hardware | display xml | no-more
show chassis routing-engine | display xml | no-more
show system uptime | display xml | no-more
show interfaces extensive | display xml | no-more
show interfaces extensive | display xml rpc
show interfaces diagnostics optics | display xml | no-more
show lldp neighbors | display xml | no-more
show lldp neighbors interface <one interface that has a neighbour> | display xml | no-more
show lldp neighbors interface <the same> | display xml rpc
show lacp interfaces | display xml | no-more
show ethernet-switching table | display xml | no-more
show ethernet-switching table extensive | display xml | no-more
show ethernet-switching table | display xml rpc
show vlans extensive | display xml | no-more
show vlans | display xml rpc
show ethernet-switching interface | display xml | no-more
show poe interface | display xml | no-more
show poe controller | display xml | no-more
show virtual-chassis | display xml | no-more
```

A command the SRX does not have answers with a syntax error or an empty reply: keep that answer, it is the result.

## Part B: NETCONF on, only if part A shows it is off

If `show configuration system services` has no `netconf ssh` line:

```
configure exclusive
set system services netconf ssh
show | compare
commit confirmed 5 comment "sidecar junos test: netconf ssh on"
```

`show | compare` must print exactly one added line, `+ netconf { ssh; }` in whatever layout the device uses, under `[edit system services]`. Anything else in it: `rollback 0`, `exit`, stop and report. After the confirmed commit, open a **second** SSH login; when it works, type `commit` in the first to confirm. If the second login does not work, do nothing: the device rolls back by itself after 5 minutes.

Do not change a security zone to reach port 830. If 830 is not reachable from the test host, NETCONF is also offered as an SSH subsystem on port 22 once the line above is committed (`ssh -s <user>@<device> netconf`): use that and say so.

Put back, at the end of part C, only if part B added the line:

```
configure exclusive
delete system services netconf
show | compare
commit confirmed 5 comment "sidecar junos test: netconf ssh off"
```

then confirm from a second login as before, and read back `show configuration system services | display set`: it must equal part A's output.

## Part C: one NETCONF session by hand

```
ssh -p 830 -s <user>@<device> netconf          (or: ssh -s <user>@<device> netconf)
```

Keep the device's `<hello>` (its capability list). Then send, each followed by `]]>]]>` on its own line, and keep each reply:

```
<hello xmlns="urn:ietf:params:xml:ns:netconf:base:1.0"><capabilities><capability>urn:ietf:params:netconf:base:1.0</capability></capabilities></hello>
<rpc message-id="1"><get-software-information/></rpc>
<rpc message-id="2"><get-interface-information><extensive/></get-interface-information></rpc>
<rpc message-id="3"><get-no-such-rpc/></rpc>
<rpc message-id="4"><lock-configuration/></rpc>
<rpc message-id="5"><close-session/></rpc>
```

Message 3 is a deliberate unknown request and message 4 a deliberate request a `read-only` login should be refused: the wording of both refusals is what is wanted. If message 4 is **granted** (the login is not read-only), send `<rpc message-id="6"><unlock-configuration/></rpc>` at once, before message 5, and say so.

## Expected

| Step | Expected | Basis |
|---|---|---|
| A | `show version` names the model and the Junos release; `display xml rpc` prints `get-software-information`, `get-interface-information`, `get-ethernet-switching-table-information`, `get-vlan-information`, `get-lldp-interface-neighbors` (or `get-lldp-interface-neighbors-information` on an older style) | Juniper's documentation and YANG modules; none on this device |
| A | PoE, virtual chassis: a syntax error or an empty reply | An SRX320 without PoE has neither; unknown |
| B | One line added, a second login works, the commit is confirmed | Juniper's NETCONF guide |
| C | A `<hello>` with a session id; replies 1 and 2 as in part A but inside `<rpc-reply>`; reply 3 an `<rpc-error>`; reply 4 an `<rpc-error>` saying permission is denied | Juniper's NETCONF guide; the wording is unknown |

## Stop conditions

- `show | compare` shows anything but the one line: roll back, stop.
- The pod behind the SRX (the two Comware switches, the two access points) loses its path at any time: stop; if a confirmed commit is pending, leave it unconfirmed.
- The login in part C can lock the configuration and it was not expected to: unlock, stop part C.
- Any alarm on the device that was not there before (`show system alarms`, `show chassis alarms` before and after).

## What to send back

To the coordinating session, not into this repository: the outputs as files, with identifiers replaced and nothing else changed. Replace MAC addresses with `02:00:00:00:00:NN`, serial numbers with `SERIAL-N`, host and domain names with `host-N`, IP addresses with `192.0.2.N`, interface descriptions and VLAN names with `text-N`, and leave out every line of authentication configuration. Keep every element name, attribute, number, unit and enumerated word exactly as printed (`1000mbps`, `Full-Duplex`, `Mac address`, `Enabled`): those are what the parser is checked against. Also say which parts ran, and for part B that the line is gone again, with the read-back that shows it.
