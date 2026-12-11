---
from: dev-agent
type: request
subject: Read-only discovery and SNMP read of the two lab HPE Comware switches (CW 2050 S6X71A, CW 2150 S6X52A)
date: 2026-12-11
status: open
to: lab-tester
refs: docs/31-hp1910.md
---
Stage 1 of four on the pod's two Comware switches: reads only. Nothing in this note changes a switch. The one thing that would (enabling an SNMP read community) is a lab decision and is described in step 3, not requested.

Why: the `hp1910` connector reads HP 1910 switches (Comware 5) over SNMP and, for health, PoE power and port configuration, through the Comware command line. No code of this project has yet met a real Comware switch. These two are almost certainly a newer Comware, so differences are expected: the exact text of each difference is the result. A FAIL with its text is as useful as a PASS.

Build: `origin/next` at or after the commit that contains this note.

```sh
git fetch origin && git checkout --detach origin/next
go build -ldflags "-X main.version=0.3.0-alpha.1+$(git rev-parse --short HEAD)" -o controller-sidecar ./cmd/controller-sidecar
./controller-sidecar version
```

Never, in any step: `save`, `reboot`, `reset ...`, `undo ...`, any configuration line, anything on the link between the two switches, the port to the firewall, or the management path. Keep addresses, serial numbers, MAC addresses, host names, account names, community strings and neighbour names out of what you send back: replace them as docs/33 section 3.2 does (MAC `02:00:00:00:00:NN`, IPv4 `192.0.2.NN`, names `switch-1`, `neighbour-N`), the same replacement for the same value everywhere, keeping line order, spacing and column alignment. Raw output stays with you.

Do every step on both switches and say which is which (2050 / 2150).

## Step 1. What they are (command line, the first view, `<name>` prompt)

Type these and nothing else. If one is refused, record the refusal line and go on.

| Id | Command | Send back |
|---|---|---|
| V1 | `display version` | Whole output, scrubbed (the software version and release lines matter most) |
| V2 | `display device` | Whole output, scrubbed |
| V3 | `display device manuinfo` | Only the lines naming a model or product number (for example `DEVICE_NAME`, `VENDOR_NAME`), no serial number or MAC address line |
| V4 | `display interface brief` | Whole output with descriptions replaced |
| V5 | `display snmp-agent sys-info` | Whole output, scrubbed (contact and location replaced) |
| V6 | `display snmp-agent community` | NOT the output. Only: how many communities, and for each whether it is read or write and whether an ACL is attached |
| V7 | `display netconf service` | Whole output, or the refusal line |
| V8 | `display ip http` and `display ip https` | Whole output, or the refusal lines |
| V9 | `display current-configuration | include restful` | The matching lines, or "none" |
| V10 | `display startup` | Whole output (file names only) |
| V11 | `display poe pse` (2050 only) | Whole output |
| V12 | `display lldp neighbor-information list` | Whole output with names and MAC addresses replaced |
| V13 | `display link-aggregation summary` | Whole output with MAC addresses replaced |

Also, from the test host, what the switch's SSH server offers, with no login: the `kex`, host key, cipher and MAC algorithm lists (for example the `debug2: peer server KEXINIT proposal` lines of `ssh -vv`), and the host key type and its `SHA256:` fingerprint SHAPE only (type and length, not the value).

## Step 2. What the command-line parsers will meet (same view, reads only)

These are the commands the connector sends when `cli_reads` is on, plus the one it uses to read a port's stored configuration. Send each back exactly from the line with the prompt and the command to the next prompt, blank lines and leading spaces included, as plain text (not a table), scrubbed.

| Id | Command | Notes |
|---|---|---|
| C1 | `display cpu-usage` | |
| C2 | `display memory` | |
| C3 | `display poe interface <port>` for one port powering an access point and one idle port (2050 only) | The port names as `display interface brief` prints them in full form |
| C4 | `display current-configuration interface <port>` for: an idle access port, a port with an access point, the uplink between the switches, an SFP port | This form needs no other view |
| C5 | `system-view`, `interface <idle access port>`, `display this`, `quit`, `quit` | The connector reads a port this way. `system-view` and `interface` change nothing by themselves; if you would rather not enter that view, skip C5 and say so. Type nothing else in it |

For C5 also record the three prompts exactly as shown (user view, system view, interface view), with the name replaced.

## Step 3. SNMP

The connector reads SNMPv2c only, with a read-only community. From V5 and V6:

- If a read-only community already exists and the test host may use it: continue.
- If the agent is off or has no read community: **stop here and tell the lab coordinator.** Enabling one is a configuration change and theirs to decide and make (a read-only community, v2c, limited by ACL to the test host, noted so it can be removed afterwards; on the borrowed 2150 it is put back at the end). Do not enable it from this note.

With a read community (in `~/.snmp/snmp.conf`, mode 600, as docs/33 section 4 says, never in a command): run docs/33 section 6, Steps 0 to 4b, ids A1 to D7, against each switch, and these extra columns the pack lacks:

| Id | Object | What it is |
|---|---|---|
| B16 | `1.3.6.1.2.1.2.2.1.11` | ifInUcastPkts |
| B17 | `1.3.6.1.2.1.2.2.1.13` | ifInDiscards |
| B18 | `1.3.6.1.2.1.2.2.1.16` | ifOutOctets |
| B19 | `1.3.6.1.2.1.2.2.1.19` and `1.3.6.1.2.1.2.2.1.20` | ifOutDiscards, ifOutErrors |
| B20 | `1.3.6.1.2.1.31.1.1.1.8`, `.9`, `.11`, `.12`, `.13` | 64-bit multicast, broadcast and unicast packet counters |
| B21 | `1.3.6.1.2.1.31.1.1.1.2`, `.3`, `.4`, `.5` | 32-bit multicast and broadcast packet counters |
| E1 | `1.3.6.1.2.1.25.3.3.1.2` and `1.3.6.1.2.1.25.2.3.1` | HOST-RESOURCES-MIB processor load and storage (may not exist) |
| E2 | `1.3.6.1.2.1.105.1.1.1` and `1.3.6.1.2.1.105.1.3.1.1` | PoE per port and per group (the pack's D4, D5), in full on the 2050 |

Put the scrubbed files, one per id, `snmpwalk -On` text, in a directory on the test host that the development session can read, one directory per switch, and tell me the two paths. They are lab-owned output for local replay; they will not be committed.

Limits: one walk at a time; if a walk takes more than 60 seconds or the switch stops answering, stop it, wait 5 minutes, go on with the next and record it. Never `snmpset`, never a write community.

## Step 4. The project's reader, once per switch

Only after step 3 answered. Config file outside Git, the community alone in a mode-600 file:

```yaml
mode: lab
read_only: true
controller:
  inform_url: "http://192.0.2.1:8080/inform"   # required by the format; this command contacts no controller
polling:
  aoscx_seconds: 60
  mist_seconds: 60
  backoff_on_429: true
telemetry:
  redact_sensitive_log_fields: true
sources:
  devices:
    - type: hp1910
      enabled: true
      credential_ref: "file:<path of the community file>"
      settings:
        address: "<switch>"
        client_tables: "true"
        # model: "S6X71A"   # or "S6X52A"; add it only if the first run says the product number is not reported
```

```sh
./controller-sidecar probe-switch -config <file> -type hp1910 -ack-read-only-access > F1-<2050|2150>.txt 2>&1
```

It sends SNMP Get, GetNext and GetBulk only (the client has no Set), reads once, and exits within two minutes. Expected, if the reader copes: a first line naming S6X71A (PoE yes) or S6X52A (PoE no) with 48 access + 4 cage ports; `persona: none` (no pairing exists yet, that is expected); 52 port rows; counts of addresses and neighbours. Likely instead: a refusal naming the product number or the number of Ethernet interfaces it found. Send back the whole file, scrubbed (the summary is built to carry no address or name; an error line can carry the switch's address).

Compare for PASS / FAIL per item, against the console: the 52 ports in front-panel order with the four SFP ports last; link and speed of the two access-point ports, the inter-switch link and two idle ports; on the 2050 the PoE state and drawn power of the access-point ports against `display poe interface`; the number of addresses on the access-point ports against `display mac-address interface <port>` (count only); the LLDP neighbours' ports against V12.

## Stop conditions

Anything behind either switch loses connectivity; a switch stops answering SNMP after having answered; any prompt asks to confirm a change; a command not in this note is about to be sent. Stop, restore nothing that was not changed, and report.

## Report

Per step and per switch: PASS / FAIL / not observed, the build line, the scrubbed captures (V, C and F files), and where the walk directories are. Say exactly which software release each switch runs.
