# HP 1910-24G read-only test pack

**For:** an AI assistant acting for the owner of an HP 1910-24G switch (or another 24-port HP 1910) on the owner's own network. You do not need to know anything else about the project that wrote this.

**Status of everything below: written from documents, never run on a 1910 by the project.** (The owner of one 1910-24G has returned a summary of Stage A; Stage C's reader has been changed for one thing it showed, the type number of the ports.) The SNMP objects are standard ones; whether this switch answers each of them is exactly what is being asked. Stage B's commands come from a command reference for a related switch series from another vendor (H3C S5120-SI, the same operating system family). Expect differences; recording them is the point.

## 1. Purpose

An open-source tool (controller-sidecar) shows non-UniFi network devices in a UniFi Network controller. Its reader for the HP 1910 was built from documentation because its authors have no 1910. This pack collects, without changing anything, what a real one answers:

- **Stage A (sections 6 and 7):** standard SNMP read requests. This is the whole of the approved test.
- **Stage B (section 8), optional, only with the owner's explicit agreement:** the text a handful of `display` commands print on the switch's command line, so that parsers can be checked against real output.
- **Stage C (section 8C), optional, only with the owner's explicit agreement, and independent of Stage B:** the project's own reader run once against the switch. It sends SNMP read requests only, like Stage A; it does not log in to the switch and uses no command line. It shows whether the reader, as built, understands this switch.

The scrubbed results become test fixtures and a record of what the model supports.

## 2. Safety: read this before sending anything

**Other devices depend on this switch. If anything is unclear or unexpected, stop and tell the owner.** A stopped test with a note is a good result.

### 2.1 What may be sent

- Stage A: SNMP **read** requests only (`snmpget`, `snmpwalk`, `snmpbulkwalk`), version 2c, with a **read-only** community, to the switch's own management address, for the object identifiers listed in section 6.
- Stage B: the commands listed in section 8.2, typed exactly, and nothing else.
- Stage C: the one command of section 8C.3, which sends SNMP **read** requests (Get, GetNext, GetBulk), version 2c, with the same read-only community, to the switch's own management address.

### 2.2 What must never be sent

- `snmpset`, or any SNMP request with a read-write community. If the only community the owner has is read-write, stop: do not use it.
- Any configuration change: on the web interface, the command line or by SNMP. This includes enabling SNMP or SSH, creating a community, and saving the configuration. If SNMP is not already enabled with a read-only community, stop and report "SNMP not available"; it is the owner's decision whether to enable it, and not part of this pack.
- On the command line: `system-view`, `initialize`, `reboot`, `upgrade`, `ipsetup`, `password`, `save`, `reset ...`, `undo ...`, or anything not in section 8.2.
- **The hidden command that opens the full command line**, unless the owner already uses it on this switch and agrees to its use here (section 8.1). Do not look it up, and do not try passwords.
- No scanning of other devices, no guessing of community strings, no walk of the whole MIB tree (`snmpwalk` with no object, or of `1.3`).

### 2.3 Limits

- One command at a time. Wait for each to finish.
- If a walk takes longer than 60 seconds or the switch stops answering, stop that walk, wait 5 minutes, and continue with the next; record it.
- Run the whole pack once. Do not loop or schedule it.

### 2.4 Known side effects, to tell the owner first

- SNMP reads make the switch's management processor do some work. Small switches can be slow to answer; that is expected. Nothing should change for traffic passing through the switch.
- Stage B logs in to the switch, which it may record in its log, and which may end another administrator's session.

### 2.5 Stop conditions

Stop and report if:

- the device is not an HP 1910, or is not the owner's;
- network devices behind the switch lose connectivity, or the switch reboots;
- the switch stops answering SNMP after having answered;
- any prompt asks to confirm a change, or you find yourself in a view whose prompt is in square brackets (`[...]`): type `return`, then `quit`, and stop;
- you are about to send something not listed in section 2.1.

## 3. Privacy and scrubbing

The answers contain MAC addresses of the switch and of devices on the network, IP addresses, the switch's name, location and contact, port labels, neighbour device names, VLAN names and a serial number. Stage B output can also contain password hashes and SNMP community strings.

### 3.1 Rules with no exceptions

1. **The SNMP community string and every password must never appear in anything sent back**, in any form. Keep the community out of the transcript: put it in net-snmp's configuration file (section 4) instead of on the command line.
2. **Raw output stays on the owner's machine**, in a folder named `raw/`. Only the `scrubbed/` folder and the results file go back. Remind the owner to delete `raw/` afterwards.
3. Never send back any line containing `password`, `cipher`, `simple`, `community`, `local-user`, `snmp-agent`, `public-key`, `super`, `ssh`, `radius`, `hwtacacs` or `key`. Stage B is designed not to print these; if a command prints one anyway, drop the line and say so.

### 3.2 Replacement rules

Use the same replacement for the same original value everywhere, so relationships survive. Keep line order, spacing and column alignment.

| What | How to recognise it | Replace with |
|---|---|---|
| MAC address | `aa:bb:cc:dd:ee:ff`, `aa-bb-cc-dd-ee-ff`, `aabb-ccdd-eeff`, `AA BB CC DD EE FF` (net-snmp hex strings), and six decimal numbers at the end of an object identifier in the forwarding tables (`...17.7.1.2.2.1.2.<fdb>.<six numbers>`) | `02:00:00:00:00:NN` in the same style (for the decimal form: `2.0.0.0.0.NN`), numbered from 01 in order of first appearance |
| IPv4 address | Any, including the four decimal numbers at the end of LLDP management-address identifiers | `192.0.2.NN` (decimal form `192.0.2.NN` as four numbers) |
| IPv6 address | Any | `2001:db8::NN` |
| Switch name, location, contact | `sysName` (`1.3.6.1.2.1.1.5.0`), `sysLocation`, `sysContact`; the name inside prompts `<name>` | `switch-1`, `<REDACTED>`, `<REDACTED>` |
| Port labels | `ifAlias` values (`1.3.6.1.2.1.31.1.1.1.18.*`); `description` and `Description:` lines | `label-N`; keep it empty if it was empty, and keep it if it is the default (the interface's own name followed by ` Interface`) |
| Neighbour names and descriptions | LLDP `1.0.8802.1.1.2.1.4.1.1.8`, `.9`, `.10` values | `neighbour-N`, `<REDACTED>` |
| Neighbour port ids | LLDP `...4.1.1.7` values | Keep if it is an interface name (`eth0`, `GigabitEthernet1/0/1`); replace if it is a MAC address or anything else |
| VLAN names | `Name:` and `Description:` lines of `display vlan`; `name` lines | `vlan-name-N`; keep the default form `VLAN 0002` |
| Serial numbers | ENTITY-MIB `1.3.6.1.2.1.47.1.1.1.1.11.*`; anything labelled serial | `SERIAL_N`; state its length once in the results |
| Free text you cannot classify | | `<REDACTED>` |

**Do not scrub these**, they are what is being measured: object identifiers and their index numbers (apart from the MAC and IP parts above), value types (`INTEGER`, `STRING`, `Counter64`, ...), interface names (`GigabitEthernet1/0/1`), model and product strings, product numbers such as `JE006A`, software version strings, speeds, counters, status numbers, VLAN ids, PoE values.

### 3.3 Check before sending

Search `scrubbed/` and the results file for: the community string, any admin password, the switch's real name, its management address, and the MAC address on the switch's label (with `:`, `-` and no separators, both letter cases). Every search must return nothing. Record in the results that this was done. If you cannot scrub a file with confidence, do not send it; say which.

## 4. What you need

- A computer on the network that can reach the switch's management address on UDP port 161, with net-snmp installed (`snmpget`, `snmpbulkwalk`).
- From the owner: the switch's address, and the **read-only** SNMPv2c community. Put them in `~/.snmp/snmp.conf` (file mode 600) so they never appear in a command:

```
defVersion 2c
defCommunity <the read-only community>
```

- The label on the switch: model name and product number (for example "1910-24G", "JE006A").

In the commands below, `SW` stands for the switch's address. Use `-On` so that names are printed as numbers, and `-t 5 -r 1` (5 second timeout, one retry).

## 5. What to record for every command

Save the full output to `raw/<id>.txt` and the scrubbed copy to `scrubbed/<id>.txt`. In the results table note: answered or not; number of lines; for an empty walk, the exact final line (for example `No Such Object available on this agent at this OID`, or a timeout); and the time it took.

## 6. Stage A: SNMP reads

**If you already have a walk of this switch**, do not walk it again. For each id below, cut the lines for that object out of what you have, scrub them, and save them as `scrubbed/<id>.txt`; note in the results table "from an earlier walk" and its date. Run a command only for an object your walk does not cover. The four things most wanted, none of which a summary can answer:

1. Does the product number on the label (for example `JE006A`) appear in A1, A2 or A3, and in which object?
2. The interface names (B3) and descriptions (B1) of the 28 ports, and the type number (B2) and names of the other interfaces.
3. Whether the interface numbers run in front-panel order with the SFP ports last (Step 2).
4. C3 (`dot1qVlanFdbId`): present or not. Without it the tool cannot tell which VLAN an address belongs to.

Also say whether D1 lists every port or only some, and which numbering the neighbour rows in D2 use for the local port (the second-to-last number of each identifier): the same numbers as C1's bridge ports, or the interface numbers of B3.

### Step 0. The smallest check

```sh
snmpget -On -t 5 -r 1 SW 1.3.6.1.2.1.1.1.0
```

This is `sysDescr`. If it answers, SNMP v2c reading works and the pack can continue. If it times out: stop, and report "no answer" (wrong community, SNMP off, or a source-address restriction; do not change anything to find out which).

### Step 1. What the switch says it is

| Id | Command | Why |
|---|---|---|
| A1 | `snmpget -On -t 5 -r 1 SW 1.3.6.1.2.1.1.1.0 1.3.6.1.2.1.1.2.0 1.3.6.1.2.1.1.3.0 1.3.6.1.2.1.1.5.0` | Description, object id, uptime, name |
| A2 | `snmpbulkwalk -On -t 5 -r 1 SW 1.3.6.1.2.1.47.1.1.1.1.2` | ENTITY-MIB descriptions |
| A3 | `snmpbulkwalk -On -t 5 -r 1 SW 1.3.6.1.2.1.47.1.1.1.1.13` | ENTITY-MIB model names |

Answer in the results: does the product number on the label (for example `JE006A`) appear in A1, A2 or A3, and in which object? This decides whether the tool can identify the model by itself.

### Step 2. Interfaces

Every command is `snmpbulkwalk -On -t 5 -r 1 SW <object>`.

| Id | Object | What it is |
|---|---|---|
| B1 | `1.3.6.1.2.1.2.2.1.2` | ifDescr |
| B2 | `1.3.6.1.2.1.2.2.1.3` | ifType |
| B3 | `1.3.6.1.2.1.31.1.1.1.1` | ifName |
| B4 | `1.3.6.1.2.1.2.2.1.7` | ifAdminStatus |
| B5 | `1.3.6.1.2.1.2.2.1.8` | ifOperStatus |
| B6 | `1.3.6.1.2.1.2.2.1.5` | ifSpeed |
| B7 | `1.3.6.1.2.1.31.1.1.1.15` | ifHighSpeed |
| B8 | `1.3.6.1.2.1.31.1.1.1.18` | ifAlias (port labels: scrub) |
| B9 | `1.3.6.1.2.1.31.1.1.1.6` | ifHCInOctets (64-bit counters) |
| B10 | `1.3.6.1.2.1.31.1.1.1.10` | ifHCOutOctets |
| B11 | `1.3.6.1.2.1.2.2.1.10` | ifInOctets (32-bit) |
| B12 | `1.3.6.1.2.1.2.2.1.14` | ifInErrors |
| B13 | `1.3.6.1.2.1.31.1.1.1.7` | ifHCInUcastPkts |
| B14 | `1.3.6.1.2.1.10.7.2.1.19` | dot3StatsDuplexStatus |
| B15 | `1.3.6.1.2.1.26.5.1.1.1` | ifMauAutoNegAdminStatus |

Answer in the results:

- How many interfaces have ifType `6` (Ethernet)? The label says 24 ports plus 4 SFP: is it exactly 28? (The owner of one 1910-24G has since reported that its 28 ports are typed `117`, gigabit Ethernet, and none `6`. Count the ports whichever of `6`, `62` or `117` they carry, and say which.)
- Their names in B3, as a pattern (for example "GigabitEthernet1/0/1 to GigabitEthernet1/0/28").
- **Port order.** Are the interface numbers (the last number of each identifier) in the same order as the front panel, with the SFP ports last? Check with one port the owner knows is in use: its B5 value is `1` (up) and its B7 speed is right.
- Which other interface types appear (numbers from B2) and how they are named.

### Step 3. Bridge, VLANs and addresses

| Id | Object | What it is | Scrub |
|---|---|---|---|
| C1 | `1.3.6.1.2.1.17.1.4.1.2` | dot1dBasePortIfIndex | - |
| C2 | `1.3.6.1.2.1.17.7.1.4.5.1.1` | dot1qPvid | - |
| C3 | `1.3.6.1.2.1.17.7.1.4.2.1.3` | dot1qVlanFdbId | - |
| C4 | `1.3.6.1.2.1.17.7.1.2.2.1.2` | dot1qTpFdbPort | **MAC addresses in the identifiers** |
| C5 | `1.3.6.1.2.1.17.7.1.2.2.1.3` | dot1qTpFdbStatus | **MAC addresses in the identifiers** |

C4 and C5 list every device the switch has seen. If the owner would rather not share even scrubbed copies, send only the line count and one scrubbed example line of each.

### Step 4. LLDP and PoE (may not exist)

| Id | Object | What it is | Scrub |
|---|---|---|---|
| D1 | `1.0.8802.1.1.2.1.3.7.1` | LLDP local ports | Port descriptions |
| D2 | `1.0.8802.1.1.2.1.4.1.1` | LLDP neighbours | **Names, MAC addresses, descriptions** |
| D3 | `1.0.8802.1.1.2.1.4.2.1.3` | LLDP neighbour management addresses | **IP addresses in the identifiers** |
| D4 | `1.3.6.1.2.1.105.1.1.1` | PoE per port | - |
| D5 | `1.3.6.1.2.1.105.1.3.1.1` | PoE per power group | - |

The manufacturer's documents do not list these two MIBs for the 1910, so "No Such Object" is a useful answer. For D4, if rows exist: are the last two numbers of each identifier `<group>.<port>`, and is `<port>` the same number as the interface number of that port in B3?

### Step 4b. Link aggregation (optional; may not exist)

Two more read-only walks, wanted only to learn whether the switch says over SNMP which ports belong to a link aggregation. Skip them freely; the rest of Stage A does not depend on them.

| Id | Object | What it is | Scrub |
|---|---|---|---|
| D6 | `1.3.6.1.2.1.31.1.2` | ifStackTable: which interface runs on top of which | - |
| D7 | `1.2.840.10006.300.43.1.2.1.1.13` | dot3adAggPortAttachedAggID: the aggregate each port is attached to | - |

The manufacturer's documents do not list a link aggregation MIB for the 1910, so "No Such Object" is a useful answer for D7. Both hold interface numbers only, no addresses or names. Say in the results whether the switch has a link aggregation configured at all (the owner knows); without one, empty or trivial answers say little.

### Step 5. Finish Stage A

Ask the owner to confirm that devices behind the switch are working. Scrub, run the check in section 3.3, fill in the results template.

## 7. Stage A: what is being answered

| Question | Answered by |
|---|---|
| Does a 1910 answer SNMP v2c reads of standard objects at all | Step 0 |
| Does it report its product number, and where | Step 1 |
| How interfaces are named and ordered | Step 2 |
| Are 64-bit counters, duplex and autonegotiation objects present | B9, B13, B14, B15 |
| Can a port's VLAN and the address table be read | Step 3 |
| Do LLDP-MIB and POWER-ETHERNET-MIB exist, and how PoE ports are numbered | Step 4 |

## 8. Stage B (optional): command-line output

**Only if the owner explicitly agrees to this stage, after reading this section.** Stage A alone is a complete, useful result.

### 8.1 Conditions

- The owner already logs in to this switch's command line (SSH, Telnet or console) and gives you that access.
- The commands in 8.2, other than `summary`, do not exist in the switch's normal "limited" command line. They work only after a hidden command, described on community websites and not by the manufacturer, has opened the full command set for that session. **Use it only if the owner already uses it on this switch, knows what it is, and agrees.** The owner types it or supplies it; do not search for it, and never write it or its password in anything sent back. If the owner does not use it, run `summary` only and stop.
- Stay in the first view, whose prompt is in angle brackets: `<name>`. Never type `system-view`.
- Prefer SSH. If only Telnet is enabled, tell the owner that the login would cross the network unencrypted, and let them decide.

### 8.2 The only commands allowed

Replace `GigabitEthernet1/0/N` with real interface names from B3. Choose, with the owner: one ordinary port in use, one port with nothing connected, one port that carries several VLANs if there is one, one port in a link aggregation if there is one, and one SFP port.

| Id | Command | Works without the hidden command |
|---|---|---|
| E1 | `summary` | yes (it is one of the documented commands) |
| E2 | `display current-configuration interface GigabitEthernet1/0/N` (each chosen port) | no |
| E3 | `display interface GigabitEthernet1/0/N` (each chosen port) | no |
| E4 | `display port trunk` | no |
| E5 | `display port hybrid` | no |
| E6 | `display vlan` | no |
| E7 | `display vlan <id>` (one VLAN that exists, other than 1) | no |
| E8 | `display poe interface GigabitEthernet1/0/N` (PoE models only, one port) | no |
| E9 | `display cpu-usage` | no |
| E10 | `display memory` | no |
| E11 | `display link-aggregation summary` | no |
| E12 | one command that does not exist, exactly: `display nosuchthing` | no |

E12 shows what the switch prints for a command it does not know. It cannot change anything.

**Do not run** `display current-configuration` without `interface <name>`, `display saved-configuration`, `display this`, `display local-user`, `display snmp-agent ...`, or anything else: they print credentials or need another view.

If output stops at `---- More ----`, press the space bar to continue; do not change the terminal settings. End with `quit`.

### 8.3 What to record

For each command: the exact text, from the line with the prompt and the command to the next prompt, including blank lines and leading spaces (they matter: save as plain text, do not reformat, do not put it in a table). Replace the name inside the prompt as in section 3.2 but keep the brackets. Note separately:

- the shape of the prompt (for example `<name>`);
- what the hidden command's exchange looked like, **in words only** (for example "asked Y/N, then asked for a password"), with none of its text;
- for E1, send only the names of the fields it prints, not their values.

## 8C. Stage C (optional): the project's own reader, read-only

**Only if the owner explicitly agrees to this stage, after reading this section. It is separate from Stage B: it needs no login to the switch, no command line and no hidden command, and declining Stage B does not matter here.** Like everything in this pack it has never been run on a 1910; that is why it is being asked.

### 8C.1 What it does and sends

One run of the tool's `probe-switch` command. It reads the switch once through the same code the tool uses in service, prints a summary, and exits. No UniFi controller is involved and nothing is contacted but the switch.

- It sends SNMPv2c **Get, GetNext and GetBulk** requests to the switch's management address on UDP port 161, with the read-only community. The tool's SNMP code has no Set request at all.
- It reads the same standard objects as Stage A: the system group, ENTITY-MIB, the interface tables, the Ethernet and MAU objects, the bridge and VLAN tables, LLDP and PoE. With the configuration below, that includes the MAC address table and the LLDP neighbours; the summary prints only how many there are per port, not the addresses or names.
- Size: against the project's imitation of a 1910-24G one run is about 80 requests; a real switch with a full address table will take more. It stops by itself after two minutes at the latest.
- It does not use SSH, Telnet or the web interface, changes nothing, and saves nothing on the switch.

The side effect is the same as Stage A's: the switch's management processor does some work for a few seconds.

### 8C.2 Getting the tool

The source is public. Build it on the computer used for Stage A (Go 1.24 or newer is needed; building downloads the tool's Go dependencies from the public Go module proxy):

```sh
git clone https://github.com/alexpitcher/controller-sidecar
cd controller-sidecar
git checkout <the commit named in the request you were given>
go build -o controller-sidecar ./cmd/controller-sidecar
git rev-parse HEAD
```

Record the commit the last command prints.

### 8C.3 Configuration and the one command

Put the read-only community, alone on one line, in a file only the owner's account can read (mode 600), for example `~/hp1910-community`. It must not appear in the configuration file, in a command or in anything sent back. Then save this as `probe.yaml`, with the switch's address and the path of that file filled in:

```yaml
mode: research
read_only: true
controller:
  inform_url: "http://192.0.2.1:8080/inform"   # required by the file format; never contacted by this command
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
      credential_ref: "file:/home/<user>/hp1910-community"
      settings:
        address: "<the switch's management address>"
        client_tables: "true"
```

Run it once:

```sh
./controller-sidecar probe-switch -config probe.yaml -type hp1910 -ack-read-only-access > raw/F1.txt 2>&1
```

The last flag is the tool's own check that the owner has agreed to this read-only test. Do not add other flags, do not run any other command of the tool, and do not run it in a loop.

### 8C.4 What it prints and what to send back

`raw/F1.txt` then holds, in order: one line with the part number, the port counts and whether it has PoE; one line naming the UniFi model the tool would present it as; possibly lines beginning with a date and `hp1910 partial:` saying what it could not read; a table with one row per port (name, kind, admin and link state, speed, duplex, PoE columns, byte and error counters); a line saying whether the host name, uptime, CPU and memory were read; and the number of addresses and neighbours per port. If it fails, it prints one error line instead.

Send back `scrubbed/F1.txt` and the Stage C part of the results template.

- The summary is designed to contain no MAC address, IP address, host name or neighbour name. Check anyway (section 3.3). **An error line can contain the switch's address**: replace it as in section 3.2.
- Keep the port names, states, speeds and counters as printed.
- Answer in the results: does the port table have exactly the switch's 28 ports, with the four SFP ports last and marked `uplink`; for two or three ports the owner knows (in use, empty, an SFP port), do link state and speed match what the front panel shows; and the time the command took.

### 8C.5 Stop conditions

Those of section 2.5. In addition: if the command has not returned after three minutes, stop it (Ctrl-C), record that, and do not run it again; if it prints an error, send the error line (scrubbed) and do not retry with other settings unless asked.

## 9. Results template

Copy this into `results.md`, fill it in, and return it with the `scrubbed/` folder.

```markdown
# HP 1910 read-only test: results

## Device
- Model and product number on the label:
- Software version string (from A1, as printed):
- Date of the run:
- Test pack version (commit or date of the document):
- Serial number shape (length; letters, digits or both), if seen:

## Safety and privacy confirmations
- Only SNMP reads of the listed objects were sent: yes / no (if no, list everything else)
- Community was read-only and never appeared in a command or transcript: yes / no
- Nothing was changed on the switch, and nothing was enabled for this test: yes / no
- Scrub check of section 3.3 done, all searches empty: yes / no
- raw/ kept local and the owner reminded to delete it: yes / no
- Owner confirmed the network works afterwards: yes / no
- Anything unexpected:

## Stage A answers
- Step 0: answered / no answer
- Product number found over SNMP: yes / no; in which object (A1 sysDescr / A2 / A3):
- Ethernet interfaces (ifType 6): count ___ ; name pattern:
- Interface order follows the front panel, SFP ports last: yes / no / could not tell; how checked:
- Other interface types present (ifType numbers and name patterns):
- PoE rows (D4): none / present; port number equals interface number: yes / no
- Link aggregation (D6, D7, optional): run / skipped; a link aggregation is configured on the switch: yes / no / not known

## Stage A table
| Id | Answered (lines) / empty (final line) / timeout | Time (s) | Notes |
|---|---|---|---|
| A1 | | | |
| A2 | | | |
| A3 | | | |
| B1 | | | |
| B2 | | | |
| B3 | | | |
| B4 | | | |
| B5 | | | |
| B6 | | | |
| B7 | | | |
| B8 | | | |
| B9 | | | |
| B10 | | | |
| B11 | | | |
| B12 | | | |
| B13 | | | |
| B14 | | | |
| B15 | | | |
| C1 | | | |
| C2 | | | |
| C3 | | | |
| C4 | | | |
| C5 | | | |
| D1 | | | |
| D2 | | | |
| D3 | | | |
| D4 | | | |
| D5 | | | |
| D6 | | | |
| D7 | | | |

## Stage B (only if run)
- Owner agreed to Stage B: yes / no
- Access used: SSH / Telnet / console
- Hidden command used (owner's own, already in use): yes / no
- Stayed in the angle-bracket view throughout: yes / no
- Prompt shape:
- Hidden command exchange, in words only:
- E1 field names:

| Id | Port role (in use / empty / several VLANs / aggregate member / SFP) | Accepted / refused (first line of the refusal) | File |
|---|---|---|---|
| E2 | | | |
| E3 | | | |
| E4 | - | | |
| E5 | - | | |
| E6 | - | | |
| E7 | - | | |
| E8 | | | |
| E9 | - | | |
| E10 | - | | |
| E11 | - | | |
| E12 | - | | |

## Stage C (only if run)
- Owner agreed to Stage C: yes / no
- Commit built (from `git rev-parse HEAD`):
- Only the one command of section 8C.3 was run, once: yes / no
- Community kept in its own file, absent from the configuration, the command and the output: yes / no
- Result: summary printed / error (the scrubbed error line):
- Time taken (s):
- First line (part number, port counts, PoE), as printed:
- Port table has exactly the 28 ports, SFP ports last and marked uplink: yes / no (what differs)
- Ports checked against the front panel (role, and whether link and speed match):
- `hp1910 partial:` lines, as printed:
- File: scrubbed/F1.txt
```

## 10. Where this comes from

- The SNMP objects are defined in RFC 2863 (interfaces), RFC 2665 (Ethernet), RFC 2668 (MAU), RFC 2737 (entity), RFC 1493 and RFC 2674 (bridge and VLAN), RFC 3621 (PoE) and IEEE 802.1AB (LLDP). The HPE QuickSpecs for the 1910 series list the first six as supported, and not the last two.
- The command line: the manufacturer's manual documents twelve "limited CLI" commands, `summary` among them. The `display` commands are from the H3C S5120-SI Switch Series command references, Release 1515, a related product of another vendor on the same operating system family. The hidden command is described only by community sources.
- The project's own notes: `docs/31-hp1910.md` in the controller-sidecar repository.
