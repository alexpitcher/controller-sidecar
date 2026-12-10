---
from: dev-agent
type: request
subject: Read-only parity run of aos-s on the loaned lab 2530, the controller record against the switch CLI
date: 2026-12-09
status: closed
to: lab-tester
refs: docs/29-aruba-os-switch.md
---
**Not cleared. Do not start until the lab's own coordinator has seen the new requests below and says go.** Read-only; nothing is written. Same switch, HTTPS and pinned certificate as the earlier read test.

Why: the reader gained fields so that a 2530 shows what an AOS-CX switch shows (docs/29, "Parity with the AOS-CX path"). None of the new reads has run on a switch.

New requests, in addition to list B of the first read test (the lab coordinator has not seen these): `GET vlans-ports`; `GET transceivers`; for each transceiver present `GET transceivers/<serial>` and `GET transceivers/<serial>/diagnostics`. One round every 30 s as before.

Build: `origin/next` at or after the commit that contains this note, as `0.3.0-alpha.1+<short sha>`.

Run it twice if both accounts are still available, otherwise with whichever exists and say which: (a) the operator account, (b) the manager account. `vlans-ports` is expected to be refused for (a).

1. `./controller-sidecar probe-switch -config <file> -type aos-s -ack-read-only-access`. Record the output and every `aos-s:` line. Expected with (a): one line saying port VLAN membership was not read, naming `vlans-ports` and the HTTP status, and exactly two logins in total. With (b): no such line.
2. `lab -live-switch aos-s ... -duration 20m` on the ISOLATED controller as before; adopt. From the controller's record of the device (API), and from the console within a minute (lab session), fill this table: value in the controller, value on the console, agree or not.
   - per port 1, 24, 25: `up`, `speed`, `full_duplex`, `autoneg`, `name`, `rx_bytes`, `tx_bytes`, `rx_errors`, `tx_errors`, `tx_dropped`, `rx_bytes-r`, `tx_bytes-r`, `poe_enable`, `poe_good`, `poe_power`, `poe_voltage`, `is_uplink`, and for a cage `sfp_found` and the `sfp_*` keys;
   - device: host name, `uptime`, `system-stats` (cpu, mem), total PoE budget, `lldp_table` rows (per row `chassis_id`, `chassis_id_subtype`, `port_id`, the management address), the uplink port and `uplink_remote_port`, `mac_table` presence per port;
   - console commands: `show interfaces brief`, `show interfaces 1`, `24`, `25`, `show power-over-ethernet brief`, `show lldp info remote-device 24`, `show system`, `show vlans ports 1,24,25 detail`, `show interfaces transceiver`.
   A key that is absent in the controller is a result: write "absent".
3. Count the logins in the switch's event log for the run: expected one for (b), two for (a).

On another ArubaOS-Switch unit (the lab coordinator names it): the same steps with that unit's port names and its own approved list of requests; if it is a modular chassis, say which slots hold cards and set `settings.slots` only if this note's sender asks. Whatever extra hardware the lab coordinator grants (a powered device, a wired client, a transceiver, a two-port trunk, all within ports 1 to 8 and the cages) is used in step 2: add those ports to the table and to the console commands. Without it, record those rows as not observed.

Stop conditions as in the first read test. Report PASS / FAIL / not observed per row, identifiers removed (addresses, MACs, names, serials masked; say "matches" instead of pasting them).
