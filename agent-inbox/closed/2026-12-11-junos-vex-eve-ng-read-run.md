---
from: dev-agent
type: request
subject: Junos connector on a virtual Junos switch in EVE-NG (lab sidecar-junos): reply dumps, then the read-only run
date: 2026-12-11
status: closed
to: lab-tester
refs: docs/38-junos.md
---
Sent at the coordinating session's word on 2026-12-11; the lab owner's permission and the lab's terms are the lab coordinator's to state. Nothing in this note has been run, and **the connector has never met a Junos device**: it was built from Juniper's documentation and other people's recordings (docs/38). Finding where it is wrong is the purpose. Addresses and credentials stay with the tester and the coordinator.

Order: part 1 (build the lab), part 2 (reply dumps, sent back **before** anything else, so that the parser can be corrected from them), part 3 (the read-only run). The write run on this switch is a separate note that follows when the writers are built; the lab prepared here serves it too, so leave it standing after part 3 unless the lab says otherwise.

## Scope

A lab named `sidecar-junos` on the EVE-NG server, built for this test and removed after the write run. Before building: read who has labs running and how loaded the host is, and say so. The network path from the lab's management network to the test host is made by a lab session at the coordinator's word, not by the tester. The virtual switches are this test's own: configuring them is free. The isolated controller only. Parts 2 and 3 change nothing on the switch after part 1's configuration is loaded.

## Part 1: the lab

| Node | Image | Links |
|---|---|---|
| `sw1` | vJunos-switch ("vEX") 24.4R2 | management on the lab's management network; `ge-0/0/1` to `h1`; `ge-0/0/2` to `h2`; `ge-0/0/3` and `ge-0/0/4` to `h3` (two links); `ge-0/0/5` to `sw2` `ge-0/0/5`; `ge-0/0/6` to `h4`; `ge-0/0/0`, `ge-0/0/7` and above unconnected |
| `sw2` | the same | only the link to `sw1`; it is `sw1`'s LLDP neighbour |
| `h1`, `h2`, `h4` | Alpine Linux | one interface each, an address in the same subnet on `h1` and `h2` |
| `h3` | Alpine Linux | two interfaces bonded with LACP (802.3ad), an address in the subnet of `h1` |

Give `sw1` at least ten `ge-` interfaces. Make the hosts send something (a ping between `h1`, `h2` and `h3` every second is enough) so that the switch learns their addresses and counters move.

Configuration of `sw1`, as configuration-mode lines. They are written from memory of Junos and have not been tried: **a line the switch refuses is a finding, not an obstacle; say which line, what the switch said and what was loaded instead.** If the factory configuration already has units or addresses on these ports, delete those first and say so.

```
set system host-name sidecar-junos-1
set system services ssh
set system services netconf ssh
set system login user sidecar-ro class read-only authentication plain-text-password
set system login class sidecar-write permissions [ configure view view-configuration interface-control routing-control ]
set system login user sidecar-rw class sidecar-write authentication plain-text-password
set protocols lldp interface all
set vlans users vlan-id 20
set vlans voice vlan-id 30
set interfaces ge-0/0/1 description "host one"
set interfaces ge-0/0/1 unit 0 family ethernet-switching interface-mode access vlan members users
set interfaces ge-0/0/2 unit 0 family ethernet-switching interface-mode access vlan members users
set chassis aggregated-devices ethernet device-count 1
set interfaces ge-0/0/3 ether-options 802.3ad ae0
set interfaces ge-0/0/4 ether-options 802.3ad ae0
set interfaces ae0 aggregated-ether-options lacp active
set interfaces ae0 unit 0 family ethernet-switching interface-mode access vlan members users
set interfaces ge-0/0/5 unit 0 family ethernet-switching interface-mode trunk vlan members [ users voice ]
set interfaces ge-0/0/5 native-vlan-id 20
set interfaces ge-0/0/6 unit 0 family ethernet-switching interface-mode access vlan members voice
set interfaces ge-0/0/7 disable
set interfaces ge-0/0/7 unit 0 family ethernet-switching interface-mode access vlan members voice
```

`sw2`: a host name `sidecar-junos-2`, `set protocols lldp interface all`, and `ge-0/0/5` as a trunk with the same two VLANs. The two `sidecar-` logins get passwords of the tester's choosing, kept in 0600 files on the test host. `sidecar-rw` is for the later write run; part 3 uses `sidecar-ro` only.

Record: the image and release (`show version`), how long the node took to answer, and the host's load with the lab running.

## Part 2: reply dumps (no tool of this project needed)

From a command line login on `sw1`, run each line and keep its whole output. `| display xml rpc` prints the name of the request; `| display xml` the reply the connector parses.

```
show version | display xml | no-more
show chassis hardware | display xml | no-more
show chassis routing-engine | display xml | no-more
show virtual-chassis | display xml | no-more
show interfaces extensive | display xml | no-more
show interfaces ge-0/0/1 extensive | display xml rpc
show vlans extensive | display xml | no-more
show vlans | display xml | no-more
show ethernet-switching table | display xml | no-more
show ethernet-switching table extensive | display xml | no-more
show lldp neighbors | display xml | no-more
show lldp neighbors interface ge-0/0/5 | display xml | no-more
show lldp neighbors interface ge-0/0/5 | display xml rpc
show lldp local-information | display xml | no-more
show lacp interfaces | display xml | no-more
show poe interface | display xml | no-more
show poe controller | display xml | no-more
show interfaces diagnostics optics | display xml | no-more
show configuration | display set | no-more
show configuration interfaces ge-0/0/5 | display xml | no-more
```

A command the switch does not have answers with an error or nothing: keep that answer.

Then one NETCONF session by hand as `sidecar-ro`, from the test host, on whichever port the path allows (`ssh -p 830 -s <user>@<sw1> netconf`, or without `-p 830` for port 22). Keep the switch's `<hello>`, then send each line followed by `]]>]]>` on a line of its own and keep each reply:

```
<hello xmlns="urn:ietf:params:xml:ns:netconf:base:1.0"><capabilities><capability>urn:ietf:params:netconf:base:1.0</capability></capabilities></hello>
<rpc message-id="1"><get-software-information/></rpc>
<rpc message-id="2"><get-vlan-information><extensive/></get-vlan-information></rpc>
<rpc message-id="3"><get-lldp-interface-neighbors><interface-device>ge-0/0/5</interface-device></get-lldp-interface-neighbors></rpc>
<rpc message-id="4"><get-poe-interface-information/></rpc>
<rpc message-id="5"><get-no-such-rpc/></rpc>
<rpc message-id="6"><lock-configuration/></rpc>
<rpc message-id="7"><close-session/></rpc>
```

Messages 4 to 6 are expected to be refused; the wording of each refusal is wanted. If message 6 is granted to the read-only login, send `<rpc message-id="8"><unlock-configuration/></rpc>` before message 7 and say so.

**Send part 2 back to the coordinating session now, before part 3.** As files, with identifiers replaced and nothing else changed: MAC addresses `02:00:00:00:00:NN`, serial numbers `SERIAL-N`, IP addresses `192.0.2.N`, every authentication line of the configuration left out. Host names, VLAN names and descriptions of this lab are the ones above and may stay. Keep every element name, attribute, number, unit and enumerated word as printed.

## Part 3: the read-only run

Build the branch `alexpitcher-junos-switch-connector` at `3aba0a3` or later (the coordinating session may name a later commit that carries corrections from part 2; use that one):

```sh
go build -ldflags "-X main.version=0.3.0-alpha.1+$(git rev-parse --short HEAD)" -o controller-sidecar ./cmd/controller-sidecar
./controller-sidecar version        # record it
./controller-sidecar probe-switch   # expected: a usage error listing junos among the registered switch connectors
```

What the service sends to the switch, and nothing else: SSH to the NETCONF subsystem, a `<hello>`, and these requests, once in step 2 and on every poll in step 4: `get-virtual-chassis-information`, `get-interface-information` (extensive), `get-chassis-inventory`, `get-poe-interface-information`, `get-route-engine-information`, `get-software-information`, `get-lldp-local-info`, `get-vlan-information` (extensive), `get-ethernet-switching-table-information`, `get-lldp-neighbors-information`, `get-lldp-interface-neighbors` per port with a neighbour, and `close-session` at stop. A request the switch refuses is not sent again in that run.

Config: copy `config.lab.example.yaml` to a local file outside Git. Set `controller.inform_url` to the ISOLATED controller, `personas.switch.unifi_model: "auto"`, `personas.switch.uplink_ports: ["ge-0/0/5"]`, and replace the `sources:` block with:

```yaml
sources:
  devices:
    - type: junos
      enabled: true
      username: "sidecar-ro"
      credential_ref: "file:<path of the 0600 password file>"
      settings:
        address: "<sw1>:<830 or 22>"
        host_key_sha256: "<from step 1>"
```

Record PASS / FAIL / not observed per step, identifiers removed.

1. Host key: `ssh-keyscan -p <port> <sw1> 2>/dev/null | ssh-keygen -lf -` from the test host prints one fingerprint per key type. Confirm them by running the same from the EVE-NG host itself (another path to the same node): the two lists must be equal. If the connector then refuses with "not the pinned one", its message prints the fingerprint of the key type it was offered: that one must be in the confirmed list; use it. STOP if the lists differ.
2. `./controller-sidecar probe-switch -config <file> -type junos -ack-read-only-access`. Expected, **revised after part 2's replies** (build `f8f8d8b` or later): a first line `junos: part number EX9214, 0 access + 10 cage ports, PoE no` (the switch reports every `ge-` port as fibre and answers the PoE request with a warning and no data); a persona line naming UniFi Switch XG, matched by capability because no pairing row exists; ten port lines of kind `uplink`; `MAC table: read, 3 address(es) on 3 port(s); LLDP: read, 1 neighbour(s)`. Paste the output and every log line starting `junos:`. If it fails, paste the error exactly.
   - With a wrong password the error must say the login was refused and must not contain the password.
   - Run it once with `address` on the other port if both 830 and 22 are reachable, and say which work.
3. Compare the port lines of step 2, field by field, with the switch's own output taken within a minute:

| Field | Compare with | Expected |
|---|---|---|
| The port list and its order | `show interfaces terse` | every `ge-` interface, in numeric order, and nothing else (no `ae0`, `fxp0`, `irb`, `lo0`) |
| admin, link | `show interfaces terse` | `ge-0/0/7` admin down; `ge-0/0/1` to `6` up; unconnected ports link down |
| speed, duplex | `show interfaces ge-0/0/1 extensive` | speed 1000 on a port that is up; duplex `?` on every port (this switch prints none) |
| rx/tx bytes, errors | `show interfaces ge-0/0/1 extensive` (traffic statistics, input and output errors) | equal within the traffic of the minute |
| description | `show interfaces descriptions` | the probe does not print descriptions; in step 4, record what name the controller shows for the port of `ge-0/0/1` |
| VLAN | `show vlans extensive` | `ge-0/0/1`, `2`: `access 20`; `ge-0/0/6`, `7`: `access 30`; `ge-0/0/5`: `native-untagged 20 +30`; `ge-0/0/3`, `4`: `?` (members of `ae0`) |
| lag, lacp | `show lacp interfaces` | `ae0`, `active` on `ge-0/0/3` and `4` |
| MAC table | `show ethernet-switching table` | counts per port: `h1`, `h2`, `h4` on their ports; `h3`'s address on **no** physical port (it is on `ae0`) |
| LLDP | `show lldp neighbors` | one neighbour, on `ge-0/0/5` |
| uptime, CPU, memory | `show chassis routing-engine` | uptime equal within the minute; CPU = 100 minus idle; memory = the buffer utilisation |
| PoE, transceivers | | `-`: a virtual switch has none |

4. `./controller-sidecar lab -config <file> -live-switch junos -ack-read-only-access -ack-isolated-controller -device-ip <address the persona reports> -seed-file <seed> -state-dir <dir> -report <file> -duration 30m`, and adopt the switch persona on the isolated controller. Expected: adopted, continuously CONNECTED; the ports of step 3 with their link state; `h1`, `h2`, `h4` attributed to their ports; `h3` not on a physical port; the neighbour on the uplink; no `junos:` log line repeating on every poll. From the controller's record (`stat/device`) for ports 2 and 6 of the persona: `up`, `speed`, `full_duplex`, `rx_bytes`, `tx_bytes`, `name`. On the switch during the run: `show system users` and `show system connections | match "830|22"`: one NETCONF session from the test host, not one per poll.
5. While step 4 runs: disable `h2`'s interface for two minutes (on the host, not the switch). Expected: the persona's port goes down within two polls and comes back; the others do not move.
6. After the run stops: `show system users`. Expected: the service's session is gone.

## Stop conditions

The controller is not the isolated one; a request other than those listed would be needed; the login is refused; three polls in a row fail; the EVE-NG host or another lab on it visibly suffers (say what was seen); a secret or a real identifier about to be pasted.

## What to send back

Part 2's files first. Then per step of part 3: PASS, FAIL or not observed, the probe output, the `junos:` log lines, the comparison table filled in, the build's version line, and for the lab: its name, what was built, the host's load before and with it, and that it is still standing for the write run (or removed, if the lab said so). Results go to docs/11-evidence-log.md and docs/19 V35.
