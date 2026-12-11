# One controller record per real device (issues #1 and #3)

Status: **way A is the default for a new install where the source knows the device's MAC, and is allowed in every mode** (D-131, 2026-12-11). It ran for 12 hours on a production controller that sees the real devices, managed mode applying: each persona is the controller's only record of its device, shows the device's real address, and raised no alarm; nothing was written to the devices (home bed, `docs/11-evidence-log.md`). **An existing install keeps its virtual identity until its operator migrates it** (below). Way B is an opt-in and experimental: 10 minutes per persona on the same controller. Not observed: a controller restart, another connector, a second site, a new install taking the default end to end.

## The problem

A controller that serves the network the real device is on knows that device by its real MAC: as a client record, and as a row in the upstream UniFi device's LLDP table. It knows the persona by a virtual MAC. Two records for one device give:

- **Issue #3:** a persona that reports the device's real address makes the controller see one address on two MACs, and it raises `CLIENT_IP_CONFLICT` (observed on a production 11.1.61 controller, 154 s after start).
- **Issue #1:** the controller takes the upstream port number of the switch's uplink from the upstream device's LLDP row whose `chassis_id` is the downlink device's MAC. The row holds the real MAC, so the lookup fails.

## The rule, and what the maintainer changed (2026-12-09, D-126)

The persona may present the real device's MAC to the controller **inside the inform protocol**: the MAC field of the inform header and the `mac` fields of the payload.

Unchanged, and true of both ways below:

- No frame leaves this service with that MAC as a source address. The service has no raw-socket or packet code; every connection is TCP or UDP opened by the host's kernel from the host's own interface and MAC.
- No LLDP is sent. No ARP is sent for that MAC or for the device's address.
- The real device's own identity is never changed. This is not a write to the device.

If a change ever needs the persona's MAC as a layer-2 source, it is outside this rule: stop and ask.

### How this was checked, to repeat when dependencies change

Last done on 2026-12-09 at `69a224b` plus this change:

1. `go.mod`: no packet or raw-socket library. The direct dependencies are `yaml.v3`, `snappy` and `golang.org/x/crypto` (the SSH client of `internal/hp1910`); `golang.org/x/sys` is indirect and not imported by this module's own code.
2. Every place a connection is opened, outside tests:
   `grep -rnE 'net\.(Dial|Listen)[A-Za-z]*\(|Dialer\{|ListenConfig|syscall\.Socket|unix\.Socket|AF_PACKET|SOCK_RAW|"ip4:|"ip:|ListenIP|DialIP' --include=*.go internal cmd`
   Result: TCP dials (the inform client in `internal/emu/loop.go`, the vendor HTTP clients, the certificate pin check, the SSH transport in `internal/hp1910/cli.go`, `preflight`, `doctor`), one UDP dial (`internal/snmpv2c`, SNMP to the switch), one TCP listener (`internal/obs`, metrics). No raw, packet or IP-level socket.
3. Where the persona's MAC goes: `internal/inform/packet.go` (the header) and the payload builders in `internal/inform`. Nowhere else.
4. `internal/netpath` reads `/proc/net/arp`; it sends nothing.

## Two ways to one record

| | A. The real MAC is the persona's identity | B. Virtual identity, the real MAC declared as a second interface |
|---|---|---|
| What the persona sends | Inform header and payload carry the real MAC | Identity unchanged; `if_table` gains a second row (`eth1`) with the real MAC |
| Decided by | The maintainer, 2026-12-09 | Found in the issue #1 lab run, 2026-12-09 |
| Existing installs | The controller sees a new device: forget and re-adopt | No re-adoption |
| Known on isolated 11.1.61 | The gateway's LLDP row naming the persona's MAC gives the upstream port number (positive control, PASS) | Switch: upstream port number set; the controller stores the MAC in the persona's `ethernet_table` and rewrites the gateway's LLDP row. Sticky: only a fresh adoption undoes it |
| Synthetic lab run, 2026-12-09 | No client record for the MAC while another switch reported it; upstream port 2 | The same, for the switch and the access point; each persona's `ethernet_table` gains `eth1` |
| Not known | The alarm; a vendor MAC; a real device; a client with a live address | The same |
| Built | The opt-in below | Switch only, off by default: `telemetry.uplink_chassis_mac` (the base MAC the switch reports). Access point: `telemetry.ap_device_mac`, off by default, sent only while the switch persona sees the access point on a port; not observed on any controller |

On what the lab could measure, A and B are equal, and B needs no re-adoption. B has since passed on the home bed, alarm included; A has not been tried there. The choice between them is the maintainer's.

## Which identity a persona gets

`personas.<role>.identity` is `auto` when unset:

1. A choice made at an earlier start stands, for good (`identity-<role>.json` in the state directory): a changed MAC is a new device to the controller.
2. A persona with adoption state under its virtual MAC, that is an install from before this default, stays virtual. **Nothing changes by itself on an upgrade.**
3. A new install takes **the device's own MAC where the source knows it**: a Mist access point (`sources.mist.ap_mac`), an AOS-CX switch (its base MAC, read once at the first start). A later failed read or a different value does not change it.
4. Otherwise (the SNMP and ArubaOS-Switch readers, the other access point sources, a base MAC that cannot be read, no state directory): a virtual MAC, and a placeholder address.

```yaml
personas:
  switch:
    identity: device                 # auto (default), virtual, or device
    device_mac: "<the switch's MAC>" # with device; default for a switch read through Mist: sources.mist.switch_mac
  ap:
    identity: device                 # uses sources.mist.ap_mac
```

- `identity: virtual` keeps a virtual MAC on a new install; the container takes `SIDECAR_IDENTITY=virtual`.
- `identity: device` is allowed in every mode. `-ack-device-identity-in-production` is still accepted and does nothing.
- The service logs one `identity:` line per persona at start, and `doctor` says which identity each has and why. Neither prints the MAC.
- A test with a fresh state directory against a live AOS-CX switch or Mist access point is a new install: its personas take the devices' MACs unless `-mac` / `-ap-mac` or `identity: virtual` is given.
- A `-mac` or `-ap-mac` flag together with `identity: device` is refused: they contradict each other. A unit that runs `lab` with `-mac` must give `-seed-file` in its place when the switch persona takes `identity: device` (and keep `-ap-mac` while the access point persona stays virtual): `lab` wants one of the two.
- When checking a setting in a dry run, read the audit row, not the log line: the log prints `DRY RUN` for a setting whether or not the device already has that value; the audit row says `verified: true, applied: false` when it does.
- With the access point persona on the real AP's MAC, `telemetry.join_ap_to_switch` has nothing to rewrite: the switch persona's tables already hold that MAC.

Which MAC to give for a switch: the one its upstream device hears as the LLDP chassis id (issue #1) and the one that owns its management address in the controller's client list (issue #3). On a switch managed in-band these are usually the same; on one managed through a separate management port they may differ, and then one persona MAC cannot satisfy both. Not observed.

## When the real address is reported

Attaching the real MAC to the persona is not enough by itself: the controller's client record for the real device stays for a while (315 s and 375 s on the home bed), and a persona reporting the real address in that time is exactly the two-records-one-address state that raised the alarm at 154 s. So the address is gated (`internal/bridge/addressgate.go`, `telemetry.real_address`, default `safe`):

- A persona reports a **placeholder** (a documentation address; the configured one if that already is one) until it has been in the controller's connected state, with the real MAC attached, for `telemetry.real_address_hold_minutes` (default 15). Then it reports the real address.
- "Attached" means: the identity is the device's MAC (way A), or an inform has carried the declared MAC (way B).
- A persona with neither never reports the real address. This is the state of every install made by `setup` or the container today, so their defaults cannot raise the alarm.
- The clock belongs to one adoption of the persona and one attached MAC. It is kept in the state directory and survives a restart: a restart mid-hold keeps the time already served, and one after the hold ended reports the real address at once. It starts again, in full, when the persona is adopted anew (a forgotten and re-adopted persona has lost what the controller attached to it) or when another real MAC is attached. A restart never shortens a hold. (Until 2026-12-10 every restart started the hold again, because a restored persona is briefly not yet connected: seen on the home bed, where the hold ended 15 minutes after a restart instead of after the adoption. Fixed; the first start of the fixed build also starts a full hold once, since the saved clock carries no adoption yet.) Seen on the home bed, 2026-12-11: that one full hold, then the real addresses again. And at a second restart half an hour later both personas reported their real addresses at once, with no alarm (docs/11).

**Why time and not a condition.** The right condition is "the controller no longer lists the real MAC as a client", and the service cannot see that: it speaks the inform protocol, and the controller API is configured only in production installs that chose to give a key. Fifteen minutes is about three times the longest wait observed. It rests on two observations on one controller version; if the controller's ageing is longer elsewhere, the alarm can still appear, and the setting is there to raise. Reading the client list when an API key is configured would be the better gate and is not built.

Not observed on any controller: the gate itself.

## Managed mode and a change of identity

The home test of way A stopped because the install is in managed mode (docs/11, 2026-12-10). This is what the code does when a persona is forgotten and adopted again, under the same MAC or another. Traced at `0c9f78d`; line numbers are of the commit that added this section. Read from the code; **not observed** on a device.

**How managed mode decides what to write.** It keeps the controller's last wanted state and writes the difference to the next one. The first state it sees is a baseline: nothing is written for it.

**Where the last wanted state is kept, and what it is keyed by:**

| State | Kept in | Keyed by |
|---|---|---|
| Switch port overrides (`setstate`) | Memory (`intentWorker.prev`), restored at start from the adoption state file (`lab.go:853`, `lab_intent.go:96`) | The persona's MAC (`internal/statestore/statestore.go:57`) |
| Switch port names and PoE (`system_cfg` lines) | `cfg-managed-state.json` (`lab.go:564`, `lab_intent.go:401`) | Nothing: one file per state directory |
| Switch VLANs and port membership | `vlan-managed-state.json` (`lab.go:543`, `lab_vlan_intent.go:67`) | Nothing |
| Switch forced speed and duplex | `link-managed-state.json` (`lab.go:553`, `lab_link_intent.go:54`) | Nothing |
| Access point radios, Wi-Fi networks, LED | `ap-managed-state.json` (`lab.go:589`, `lab_ap_intent.go:99`) | The persona's model only |

**What a re-adopted persona caused before the fix.** It comes back with the controller's defaults: no port overrides, default radios, and whichever Wi-Fi networks the site gives it.

- Switch, another MAC: the port overrides in memory start empty (keyed by MAC), so that path takes a baseline. The three files do not: the remembered names, PoE settings, VLAN memberships and forced speeds are compared with the defaults (`lab_intent.go:285`, `lab_vlan_intent.go:128`, `lab_link_intent.go:110`), and the difference is **written to the real switch**: ports renamed back, PoE restored, ports moved off their VLANs. On the home install that includes a trunk port.
- Switch, same MAC, service running through the forget: the same, and the in-memory port overrides too if the controller sends an empty list (`lab_intent.go:258`; a `setstate` without the key is ignored, an empty list is "all removed").
- Access point: the remembered state is compared with the new device's (`lab_ap_intent.go:302`). Radio settings that differ are **written to the access point through Mist**. A Wi-Fi network the new device does not list is a removal: in production that is a **delete in Mist** (`lab_ap_intent.go:481`, `lab.go:601`).
- The handed-over networks (`takeover_ssids`) had one protection: the first configuration after a start never removes or switches off one of them (`lab_ap_intent.go:342`, `lab.go:602`). It covers a restart, which the identity change is. It does **not** cover a forget and re-adopt while the service keeps running, nor any network that is not handed over (the `hpen-test-*` ones).

So a write followed from the re-adoption alone. That is a defect, independent of which way issue #3 goes: any forget and re-adopt of a managed persona had it.

**The fix** (`cmd/controller-sidecar/adoption_binding.go`). What managed mode remembers is tied to one adoption of the persona. `emu.AdoptionID` is a digest of the persona's MAC and the adoption key; the controller issues a new key at every adoption (`internal/inform/session.go:376`: the key is taken only while the device is on the default key). Before a worker acts on anything the controller sent, it compares the current adoption with the one recorded in the state directory (`managed-adoption-switch.json`, `managed-adoption-ap.json`):

- the same: as before, including applying changes made while the service was down;
- another one, or none recorded: everything remembered of the controller's wishes is dropped (`lab_intent.go:230`, `lab_ap_intent.go:184`), the next configuration is a baseline, **nothing is written**, and the log says so once. Settings the controller no longer holds are not removed from the device. The values saved for undoing the service's own earlier changes are kept: they describe the device, not the controller;
- not adopted: what the controller sends is not acted on.

Consequences to know:

- The first start of this version on an existing managed install finds no record and takes a new baseline. Changes made in UniFi while the service was stopped for the upgrade are not applied; make them again.
- After a re-adoption the controller and the device disagree until the operator puts the settings back in UniFi. Each one put back is a change, and is written if it is within the write scope. One that already matches the device is written again with the same value.
- At every start and on every new baseline the access point worker brings to Mist each handed-over or test-prefixed network UniFi holds. For one that already exists it reads each setting from Mist (enabled, hidden, VLAN, bands, passphrase and security class, isolation, U-APSD, roaming mode), compares, and writes only what differs; the passphrase is compared in memory and never logged (`internal/writeguard/wlan.go`, the `set` and `doAuth` paths). When everything agrees nothing is sent and no audit line is written. This is unchanged by the fix. Seen: "already in place, nothing written" for both handed-over networks on the home bed (docs/11, 2026-12-10).
- A lab-owned switch or access point (`lab_owned`) mirrors the controller by design: there a new baseline is **applied**, not only recorded. So on lab-owned gear a re-adoption writes the controller's defaults for a new device onto it (seen: PoE turned on on a port, docs/11, 2026-12-10), and the log line says so. Production installs do not take that path (`lab.go:539`, `lab.go:610`: the reconcile is enabled only for a lab-owned switch or by `lab_owned.ap_reconcile_baseline`).

Seen in the lab (docs/11, 2026-12-10): the controller issues a different key when the same MAC is adopted again; the remembered state is dropped and nothing is removed from the device. The production path, where the new baseline is only recorded, has been seen once: release 0.2.1 on the home bed, a managed production install, took a new baseline at its first start (state written by the older version) and wrote nothing; the real devices were unchanged at +30 minutes (docs/11, 2026-12-10). And the lab pair, run in `mode: production` with managed mode applying, showed the rest: a forget and re-adopt with the service running, and a change of identity to the real MACs, each wrote nothing and removed nothing; settings put back in UniFi afterwards were found already in place (docs/11, 2026-12-10, the applying pass). Not seen: any of it on a controller that also holds the real devices as clients.

### Testing the production path in the lab: what `mode: production` would mean for the lab pair

The lab pair runs lab-owned, where a new baseline is applied. The home install runs `mode: production`, where it is only recorded. To see that path on a device the lab pair would have to run in `mode: production` against the isolated controller. Read from the code at `6b07620`; nothing here was run.

What the config would need:

- `mode: production`, and **no `lab_owned` settings at all** (`internal/config/config.go:467` refuses them). So the two pins go: the switch's serial is not checked (`lab.go:1108`) and the access point is whichever `sources.mist.ap_mac` names (`lab_ap_intent.go:986`). Which devices are written is then decided by the config alone.
- The controller as a private IP address. The check that refuses a production controller is not made in this mode; instead the controller must be in `controller.production_hosts` if that list is not empty (`production.go:14`). The list would have to hold the isolated controller's address and nothing else.
- `personas.switch.management_vlans` set to the lab's management VLAN. Without it that VLAN is not protected in this mode.

Write scope, compared with the lab-owned scope the lab's standing approval covers:

| | Lab-owned (today) | `mode: production` |
|---|---|---|
| Switch ports | Any front-panel port except the configured uplinks, the port facing the host and LAG members | Ports 2 to 24 only, less the same, and less cages and any trunk that existed at start (`lab.go:518`, `internal/aoscx/write.go:106`). **Narrower** |
| VLANs | 2 to 4094 except VLAN 1 and the management VLANs | The same range. The management VLAN is still never created or deleted, but **may be set as a port's VLAN** (`write.go:113`). Slightly wider |
| VLAN deletion | Any in scope | Only VLANs this service created |
| Wi-Fi networks | Any name may be created and edited; one removed in UniFi is switched off | Any name UniFi creates is created; an existing one is never touched; only networks this service created, and test-prefixed ones, are edited; **one removed in UniFi is deleted in Mist** (`lab.go:601`, `internal/writeguard/wlan.go:286`). Narrower, except that it deletes |
| Radios, LED | Yes | Yes |
| What a start writes | The controller's state is applied (reconcile) | **Nothing**: the first configuration is a baseline. Exception: a handed-over network (`takeover_ssids`) that UniFi holds is brought to Mist; with none configured, nothing |
| What a new adoption writes | The controller's defaults (seen: PoE turned on) | **Nothing**, by the code |

The never-rules hold in both: the uplink, the port facing the host, LAG members, VLAN 1, an organisation-template network; no firmware, reboot or reset.

**It cannot be narrowed to one port and one network by configuration.** No setting names the ports or networks that may be written: the scope is fixed by the mode. What is written is decided by what is changed in UniFi after the baseline, so a careful run writes only the test port and the test network, but nothing in the config would refuse a change to another port in 2 to 24. Narrowing it would need a new setting (an explicit list of writable ports and network names), which is not built.

### Two things the lab run showed that matter for a home procedure

- **The real device can reappear as a client between the forget and the new adoption.** On the home bed the real access point was listed as a client 4 seconds after its persona was forgotten, with its real address, and was gone within 2 minutes of the real-MAC device being adopted; the real switch did not reappear (docs/11, 2026-12-10). The persona being replaced must therefore be on a placeholder address at that moment, which the default ensures.
- **A re-adopted access point persona gets the site's Wi-Fi networks back by itself**: they belong to the site in UniFi, not to the device. So after a forget and re-adopt there is nothing to put back for the networks, and the first configuration the new persona receives lists them. What does have to be put back is per device: its name, radio settings, and for the switch the port overrides.
- **A persona forgotten while its service is not running could not be adopted again until its adoption file was removed (issue #9; fixed on `next`, run once on an isolated 11.1.61, docs/11 2026-12-10).** The persona dropped its adoption key only when the controller told it to (`setdefault`, `internal/inform/session.go`), which the controller does on a forget if the persona is informing. Otherwise it kept informing with the old key, the controller answered with an error, and the service only logged it: seen in the lab as HTTP 400 for about three minutes until the files were moved aside (docs/11, 2026-12-10, on a build from before this work). Since the fix an adopted persona answered HTTP 400 for six informs in a row over at least five minutes gives the key up and shows up for adoption again (`internal/emu/rejected.go`, docs/10 D-129); no other answer does that. Forgetting with the service running is still the better order: it takes effect at once and leaves no record in "deleting".

## Migrating an existing install to the device's own MAC

An existing install keeps its virtual identity. Moving it is the operator's choice and is not automated: it forgets a device on his controller, and the persona's name, port overrides and radio settings there have to be put back. These steps ran on a production install with managed mode on (docs/11, 2026-12-10). One persona at a time.

1. Copy the binary, config, unit and state directory. Record what the controller holds for the persona: its name; for a switch each port override in full; for an access point each radio's settings and the LED. If Wi-Fi networks were handed to UniFi, compare each in UniFi and in the access point's cloud, setting by setting: they must agree, or the difference is written at the next start.
2. **Forget the persona in the controller while the service is running.** The real device may show as a client within seconds; the persona it replaces is on a placeholder address, so nothing conflicts.
3. Stop the service. Set `personas.<role>.identity: device` (for a switch also `device_mac`). In managed mode, turn that persona's applying off (`service.managed_apply`, or the apply flag); in a `lab` unit give `-seed-file` in place of `-mac`. Start. The start-up banner must say `DRY RUN` for that persona.
4. Adopt the new device, whose MAC is the real device's. Nothing is written: the first configuration is a baseline, and the log says the adoption is a new one.
5. Put the recorded settings back in the controller. In managed mode read the audit rows: each must be `verified: true, applied: false`, meaning the device already has that value; correct in the controller any that is not. Wi-Fi networks belong to the site and return by themselves.
6. Stop, turn applying back on, start. The persona shows its real address once the address hold has passed.

Going back: forget the real-MAC device, restore the config (or set `identity: virtual`), restart, adopt the persona under its virtual MAC, and put its settings back the same way. The controller is then back to two records for the device, and the persona keeps a placeholder address.

## Lab plan (run on 2026-12-09; result in docs/11)

Isolated controller only (UniFi Network 11.1.61), with `cmd/topoprobe`: synthetic devices, locally administered MACs standing for the real ones, no real device contacted. The isolated controller has no client record for anything, so the scene creates one: a synthetic gateway reports the "real" MACs as wired clients on its port, with the addresses the personas report.

**What the lab may not be able to answer.** No inform table is known to give a client record an address; the `ip` key the probe sends in `mac_table` rows is a guess. If the control run shows client records without an address, or no alarm, then question 2 (the alarm) cannot be answered with synthetic devices. It then needs a real UniFi gateway or switch upstream of the real device, on the isolated controller or, with the maintainer's approval, the home network.

Build: `go build -o topoprobe ./cmd/topoprobe` at the commit given in the request. Every run starts from a controller with no `topoprobe-*` device (forget them all first: results are sticky). Adopt every device the probe lists.

Common flags: `-inform-url http://<isolated controller>:8080/inform -ack-isolated-controller -variant-file <file> -with-ap -client-record gateway -ip-prefix <three octets of the controller's LAN, hosts .21 to .24 unused>`

| Run | Extra flags, variant file | Purpose |
|---|---|---|
| 0 | `-identity virtual`, `baseline` | Control: does the lab reproduce the two-record state and the alarm? |
| A | `-identity real`, `baseline` | Way A |
| B | `-identity virtual`, `if-table-real-mac` (written before start) | Way B |

Read at +2, +5 and +10 minutes after the last device is adopted (the home alarm came at 154 s):

1. `stat/sta`: is there a row for `02:ab:78:00:00:99` (switch) and `02:ab:78:00:00:98` (AP)? With an `ip`? Attached to which device and port?
2. Alarms and the system log: `CLIENT_IP_CONFLICT`, or any other alarm or event naming a probe device.
3. `stat/device`: each persona `state`, `adopted`, `ip`, `ethernet_table`; did any state flap in the 10 minutes?
4. `/v2/api/site/default/topology`: `uplinkPortNumber` of the gateway-to-switch edge (0 in run 0; 2 expected in A and B); both port numbers on the switch-to-AP edge.
5. Controller log: warnings or errors naming a probe MAC.

Then stop the probe, wait 2 minutes, and read 1 and 2 again (what is left behind). Forget all probe devices and read 1 and 2 once more (can it be undone).

Expected, if the idea holds: run 0 shows the client rows and the alarm; A and B show no client row for the real MACs, no alarm, and the port number.

Fallback: if run 0 shows no `stat/sta` row for the real MACs after 2 minutes, forget everything and repeat run 0 with `-client-record edge` (a third synthetic switch holds the clients on a port; this input is known to create a client row). Use whichever source worked for A and B. Try the fallback once. If neither gives a client row with an address, do not try other inputs: run A and B anyway for reads 1, 3, 4 and 5, and report that the alarm question cannot be answered with synthetic devices.

Stop conditions: the controller is not the isolated one; a burst of 4xx/5xx in the probe's log; any MAC outside `02:ab:78:*` in the probe's log.

Report each numbered read per run as PASS, FAIL or not observed, with the values seen and identifiers removed.

### What a later step on real lab hardware would add

Only after the synthetic comparison, and only on the isolated controller: the service itself with `identity: device` against the lab's own switch and access point. It answers what synthetic MACs cannot: whether the controller treats a vendor MAC differently from a locally administered one, and client attribution with real tables.

## Home-network test plan

The request as sent is `agent-inbox/open/2026-12-09-one-record-home-test.md`; this is the reasoning behind it. The maintainer approved using his home network for this issue (relayed by the coordinating session, 2026-12-09; the home session may confirm with him). It is a production controller that raised a high-severity alarm earlier the same day, so each step changes one thing, and any new alarm ends the test.

**What the home network can answer and the lab could not:** whether, with the real MAC attached to the persona, a persona reporting the device's real address still raises `CLIENT_IP_CONFLICT`; and what a controller does with a client record it already holds, with a live address, for a vendor MAC.

**Only way B is in the request.** Way A needs a persona forgotten and re-adopted on the production controller; if B fails, A goes to the maintainer as its own decision.

**The access point's address is held by default.** Following Mist's address is what raised the alarm, so it is now off unless `telemetry.ap_address_from_source: true` is set. Steps 1 to 3 therefore leave the access point on its configured address, and step 4 turns the setting on.

| Step | Change (one thing) | Expected | If not |
|---|---|---|---|
| 0 | None: read the running service's state | Client records for the real switch and the real access point, each with its address; `uplinkPortNumber` 0 | No client record for either device: stop, the test cannot show anything |
| Check | None: compare the chassis MAC the gateway hears on the switch's uplink with the MAC of the client record that holds the switch's management address | The same MAC | Different: skip steps 1 and 2 |
| 1. Switch | New build; `telemetry.uplink_chassis_mac: true` | The switch persona's `ethernet_table` gains `eth1`; the real switch's client record goes; `uplinkPortNumber` becomes the gateway's port; no alarm | No `eth1`: the switch did not answer the assumed attribute, go to step 3. Client record stays: skip step 2 |
| 2. Switch, real address | The unit's `-device-ip` becomes the switch's real address | No alarm in 10 minutes | Alarm: roll back, stop |
| 3. Access point | `telemetry.ap_device_mac: true` | The access point persona's `ethernet_table` gains `eth1`; the real access point's client record goes; no alarm | Client record stays: do not do step 4 |
| 4. Access point, real address | `telemetry.ap_address_from_source: true` | No alarm in 10 minutes: the case that failed on 2026-12-09 | Alarm: roll back, stop |

Rollback: stop the service, restore the previous config and unit, start; to leave the test entirely, restore the kept binary too.

What rollback does not undo:
- **B is sticky.** With synthetic devices the controller kept a declared MAC on the persona, and the port number, after the setting was removed; only forgetting the persona and adopting it again cleared it. So after steps 1 and 3 the real MACs stay declared on the personas until each is forgotten and re-adopted, which loses that persona's settings in the controller. Whether the real device's client record comes back by itself after a rollback is not known.
- Alarm and system-log entries stay in the controller.

Stop conditions: `CLIENT_IP_CONFLICT` or any other new alarm (roll the step back at once and stop; no further step); a persona leaving the connected state; a burst of 4xx/5xx; any write in the audit logs; any change to a device other than the two personas.

Not part of this test: way A; any write to the switch, the access point or Mist; any change to the controller's configuration.

## Proposal: the default, the migration, the hold (2026-12-11; decided the same day as D-131: item 1 as recommended, the hold kept)

**What is known.** Both ways give one record per device, the real address without `CLIENT_IP_CONFLICT`, and the upstream port number, on one production 11.1.61 controller with an Aruba CX and a Mist access point. Way A: 12 hours, managed mode applying, no write. Way B: 10 minutes per persona, and its effect a day later.

| | A: the real MAC is the identity | B: the real MAC as a second interface |
|---|---|---|
| Existing install | Forget and re-adopt each persona; its name, port overrides and radio settings are put back by hand | One config line; no re-adoption |
| Undo | Change the setting back, forget, re-adopt | Not by a setting: the controller keeps the MAC until the persona is forgotten and re-adopted |
| What the controller holds | One device whose MAC is the real one, as for a UniFi device | A device with a virtual MAC and a second interface; a shape no real device has been seen to report |
| Needs the device's MAC | Switch: configured today (`device_mac`). AP: known | Switch: read from AOS-CX (one switch, one version); other connectors do not read it. AP: known |
| Evidence | 12 h, two devices | 10 min, two devices; the effect held a day |

**1. Default.** Recommended:
- **Existing installs: nothing changes by itself.** A persona keeps its virtual identity and, since the address hold, a placeholder address. Changing identity forgets a device on the operator's controller; that is never done for him.
- **New installs: way A, where the connector knows the device's MAC** (Mist access points today; AOS-CX switches once the base MAC that way B already reads is used for it). A new install has nothing to migrate, and it then shows real addresses and the port number from the start. Where the MAC is not known (the SNMP and ArubaOS-Switch readers today): virtual identity and a placeholder, as now.
- **Way B stays as an opt-in** for an existing install whose operator does not want to re-adopt. It is not the recommended path: it cannot be undone by a setting and rests on less evidence.

To build for that: the switch's identity taken from the read base MAC at first start and then kept (it must not change if a later read fails); `setup` and the container variables; lifting the production refusal (the maintainer's to lift); the `doctor` line. The alternative, one way only: drop B before 0.3.0 and have every existing install that wants real addresses migrate; simpler to maintain, harder on existing installs.

**2. Migration of an existing install to way A** (what worked on the home bed, managed mode on):
1. Copy the binary, config, unit and state directory. Record the persona's settings in the controller. Compare any handed-over Wi-Fi network in UniFi and in the AP's cloud: they must agree.
2. Forget the persona **with the service running.** The real device may show as a client for a while; the persona it replaces is on a placeholder, so nothing conflicts.
3. Stop. Set `personas.<role>.identity: device` (switch: `device_mac`). Remove that persona's apply flag; in a `lab` unit give `-seed-file` in place of `-mac`. Start; the banner must say `DRY RUN`.
4. Adopt the new device. Nothing is written: the first configuration is a baseline.
5. Put the settings back in the controller. Read the audit rows: each must be `verified: true, applied: false`.
6. Stop, restore the apply flag, start. One persona at a time. The real address follows after the hold.
Going back means forgetting again and re-adopting under the virtual identity. A `migrate` command that does steps 1, 3 and 5's check is possible; steps 2 and 4 stay the operator's.

**3. The 15-minute hold for way A.** Seen once each: the real access point back in the client list 4 seconds after its persona was forgotten, and gone by the first read 2 minutes after the real-MAC device was adopted; the real switch never back. For way B the record took 315 s and 375 s to go. So for way A the hold was about seven times longer than needed, on one observation. Recommended: **keep 15 minutes for both for now.** It costs a placeholder address for 15 minutes once per adoption (with the fixed clock, not per restart); being too short costs a high-severity alarm on a production controller. Revisit when more installs have reported; the setting already allows less.

**4. What closing the issues needs.**
- **Issue #3:** done: the defaults can no longer raise the alarm (the hold; unit-tested, and seen on the home bed as placeholders), and both ways are shown to give the real address without it. Open: the decision in 1; the fixed hold clock seen on a controller (the home install's next restart shows it); the README and container page saying how to get real addresses; way A leaving "experiment" status if it becomes a default.
- **Issue #1:** the port number is shown with either way (seen on the home bed, both). It can close when the way that is chosen is no longer an experiment and the README's known limit says "shown once the persona carries the real MAC". Not known: a real UniFi device other than a gateway upstream.

## Design note: a registered switch connector offering the device's own MAC (2026-12-11; not built)

Asked for by the coordinating session after the `junos` lab run, where the service said at start that "the source does not report the device's own MAC" although the reader's snapshot carried the switch's chassis MAC. Both are true: rule 3 above asks only the two built-in sources (a Mist access point's configured MAC, an AOS-CX switch's base MAC), and a connector that came in through the registry is never asked. **This note proposes how it could be asked. It is not built, and it stays off for registered connectors until the maintainer has confirmed the default itself.**

**The interface.** One optional interface in `internal/connector`, beside `SwitchReader`:

```go
// DeviceMACReader is implemented by a SwitchReader that can read the device's
// own MAC: the one it sends as its LLDP chassis id. It is asked once, at the
// first start of a new install, before the persona's identity is chosen.
type DeviceMACReader interface {
	DeviceMAC(ctx context.Context) (string, error)
}
```

A reader that does not implement it is treated as today. The service's side is one place: the `ReadMAC` function `lab.go` hands to the identity choice asks the registered reader when it implements the interface, with a bounded context, after `Identify`. A failed read, an error or a value `identity.ValidateDeviceMAC` refuses gives a virtual MAC, as now; the choice is written to `identity-<role>.json` either way and is never revisited (rule 1). No vendor package is imported by the service for it: the interface is neutral.

**Which connector could offer what.**

| Connector | Source of the MAC | State |
|---|---|---|
| `junos` | `get-lldp-local-info`, `lldp-local-chassis-id` when its type is a MAC address | Already read into the snapshot's `ChassisMAC`; seen on a vJunos-switch 24.4R2 (lab, 2026-12-11). Not seen on a physical EX or a virtual chassis, where the chassis id may be the virtual chassis's, not the member's |
| `aos-s` | `system/status`, `base_ethernet_address` | Already read into `ChassisMAC`; seen on a lab 2530 and a 5406R. For a modular chassis shown one line card at a time (`settings.slots`) every persona would get the same chassis MAC, so only one of them may take it |
| `hp1910` | `lldpLocChassisId` (LLDP-MIB) or `dot1dBaseBridgeAddress` (BRIDGE-MIB) | Not read today; one more SNMP object. Never seen on a 1910 |

**The limit that decides whether it helps.** The MAC wanted is the one the upstream device hears as the LLDP chassis id (issue #1) **and** the one that owns the management address in the controller's client list (issue #3). On a switch managed in-band these are usually one MAC. A Junos switch managed through a separate management port (`me0`, `vme`, `fxp0`: the lab's virtual switch is) owns its management address with that port's MAC, not the chassis MAC, so a persona on the chassis MAC would settle issue #1 and not issue #3. A connector would have to say which of the two it is offering, or offer both and let the service decide; this note does not settle that, and nobody has observed it.

**What changes for an existing install: nothing.** Rules 1 and 2 come first: a persona with a kept choice or with adoption state under its virtual MAC stays as it is, whatever its connector learns to offer.

**What is proposed, in two steps, each the maintainer's to allow:**

1. *Opt-in only.* `personas.switch.identity: device` without `device_mac` takes the MAC from the connector when it implements the interface (today that combination needs `device_mac` written by hand for a registered connector). `auto` stays virtual for registered connectors. This changes no default and saves the operator copying a MAC.
2. *The default.* `auto` on a new install takes the connector's MAC, as it does for AOS-CX, once the maintainer has confirmed the default for registered connectors and the management-port question above has an answer.

**Tests it would need:** a fake connector with and without the interface through `planLab`; a failed and a refused read fall back to virtual and the choice is kept; an install with state under its virtual MAC stays virtual; a modular chassis shown as two personas gives the MAC to at most one; the MAC is in no log line.

