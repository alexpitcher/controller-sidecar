---
from: dev-agent
type: request
subject: AP persona alone on the isolated controller: what makes the Wi-Fi network and the wired link show (no Central)
date: 2026-12-11
status: closed
to: lab-tester
refs: docs/11-evidence-log.md
---
**Closed 2026-12-11: run, all six steps, recorded in docs/11-evidence-log.md.** The wired link needs an `if_table`; the network needs a controller network of the same name; the media name changes neither but `2.5GbE` is not recognised. The `-exp-ap-if-table` flag this note uses no longer exists: what it did is now the default. The text below is as it was sent.

Why: in the Aruba Central service run of 2026-12-11 (persona U6-Enterprise, code `U6ENT`, no switch persona, isolated controller 11.1.61) the inform carried a `vap_table` and a `port_table` row `eth0` up at 2500 with `media: "2.5GbE"`, and the controller's record showed no Wi-Fi network and no wired link (docs/11). This test finds out why, **without Central**: the same persona is fed from a replayed fixture, and one thing is changed at a time. Central is not contacted and no real access point is involved.

What is already known, so the test checks it instead of rediscovering it:

- **The Wi-Fi network.** docs/11 (2026-12-06, isolated controller, the Mist replay): the controller kept a persona's `vap_table` row and its client only once a Wi-Fi network **with the same name** was configured on the controller; "SSID match alone is required and sufficient; BSSID match is not required". The home E7 persona shows its networks because that controller has networks of those names. Whether the Central run's controller had a network of that name was not reported. Expected here: step 1 shows no network, step 6 shows it.
- **The media name.** `2.5GbE` is not from any device: it is this project's own spelling in `internal/emu/model_overrides.json`, written by the profile generator from the port speed on Ubiquiti's spec pages. 13 access point codes carry it (U6ENT among them) and 5 carry `10GbE`; the other 50, including the E7 persona that is adopted at home and has a 10G port, say `GE`. The only media names seen from real UniFi devices are gateways' `GE`, `2.5GE` and `SFP+` (docs/11, "Row 4: media strings"). No real access point's `port_table` has been captured, so what a real U6-Enterprise says is **not known**. The controller's own log complaining about `2.5GbE` fits the name being wrong; it does not show that the name is why the link is empty.
- **The uplink table.** An access point persona sends `if_table` and `lldp_table` only when a switch persona has seen it on a port. Alone, it sends neither.

Build: `origin/next`, at or after the commit that contains this note (it adds the three flags used below). Not `main`.

```sh
git fetch --tags origin && git checkout --detach origin/next
go build -ldflags "-X main.version=$(git describe --tags --always)" -o controller-sidecar ./cmd/controller-sidecar
./controller-sidecar version        # record it
```

Config: copy `config.lab.example.yaml` to a local file; set `controller.inform_url` to the ISOLATED controller and `personas.ap.unifi_model: "U6-Enterprise"`. Leave `sources` as the example has them (nothing is enabled; nothing live is read).

The base command, used in every step; `<extra>` is what the step adds. A new, empty `-state-dir` and a different seed file for each step make each step a new device on the controller, so one step's record cannot colour the next:

```sh
./controller-sidecar lab -config <file> -with-ap -ap-only -mist-fixture testdata/mist \
  -ap-ip 192.0.2.50 -seed-file <seed for this step> -state-dir <new empty dir> \
  -ack-isolated-controller -capture-dir <dir for this step> -duration 12m <extra>
```

The fixture is Mist's published example (an access point with `eth0` up at 1000 full duplex, one client on a 5 GHz network named `Live_demo_only`); the persona's virtual MAC comes from the seed. The service sends only informs to the isolated controller.

## Steps

After adopting the device in each step, wait five informs, then read the controller's record of it (`stat/device` for that MAC) and record exactly these, as present/absent and value: `port_table[0]` keys `up`, `speed`, `full_duplex`, `media`; `uplink` (present? its `type`, `speed`, `up`); `ethernet_table`; `vap_table` row count and, per row, `essid`, `radio`, `up`; `num_sta`; and what the device page shows for the wired port and for Wi-Fi networks. Also copy every line of the controller's `server.log` written during the step that names the device's MAC or says `media` (exact text, MAC replaced). Forget the device at the end of each step.

1. **Check the capture matches the Central run's shape.** `<extra>` = nothing. From the capture: `port_table[0].media` is `2.5GbE`; top-level keys include `vap_table`, `port_table`, `ethernet_table` and not `if_table`, `uplink`, `lldp_table`. Record the controller's record as above. Expected: no network, and the wired link as the Central run showed it (empty). If the wired link shows here, the Central run's cause is elsewhere: say so and still do steps 2 to 6.
2. **Media `GE`** (what the adopted E7 persona says). `<extra>` = `-exp-ap-media GE`.
3. **Media `2.5GE`** (the spelling real gateways use). `<extra>` = `-exp-ap-media 2.5GE`.
4. **Own `if_table`, profile media.** `<extra>` = `-exp-ap-if-table`. The capture now has an `if_table` with one row, `eth0`.
5. **Both.** `<extra>` = `-exp-ap-media <whichever of steps 2 and 3 changed something, else GE> -exp-ap-if-table`.
6. **The Wi-Fi network, on step 1's command line.** `<extra>` = nothing. First record that no network shows (as step 1). Then, on the isolated controller, create one throwaway Wi-Fi network named `Live_demo_only` (any security, any passphrase the tester generates; it is never broadcast by anything real), wait five informs, and read the record again. Expected: the `vap_table` row and one client appear. Delete that network at the end.

Report per step the recorded values, and one line: which single change made the wired link show, and which made the network show. PASS / FAIL does not apply to steps 2 to 5; they are measurements. `not observed` is a valid answer for any field.

## Stop conditions

The controller is not the isolated one; anything other than informs to that controller would be sent; a change would be needed on the controller beyond adopting and forgetting these test devices and the one throwaway network of step 6; a secret or identifier about to be pasted.

Results go to docs/11-evidence-log.md. A fix (the profile's media names, or an uplink row for an access point that stands alone) is made only for what this shows.
