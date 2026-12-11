---
from: dev-agent
type: request
subject: AP persona alone, follow-up: the 10G media name, and the wired link without the experiment flag
date: 2026-12-11
status: closed
to: lab-tester
in-reply-to: 2026-12-11-ap-only-persona-network-and-wired-link
refs: docs/11-evidence-log.md
---
**Closed 2026-12-11: run, recorded in docs/11-evidence-log.md.** The controller accepts `10GE`; the default `if_table` gives an uplink; step 3 was not needed. The text below is as it was sent.

A short follow-up to the six-step run of 2026-12-11 (docs/11). Same method: a replayed fixture, the tester's ISOLATED controller, each step a fresh device, no Central and no real device. Three things were left open:

- The controller rejects the media name `10GbE` as it rejected `2.5GbE` (42 log lines on 8 December). Five access point profiles and four gateway profiles send `10GbE`. What it accepts for a 10G port has not been measured; `10GE` is in the controller UI's list. The profiles are changed only on what this run shows.
- The own-`if_table` of an access point that stands alone was measured behind a flag. It is now what the service does by itself, and that final form has not met a controller.
- `2.5GE` is now what the U6-Enterprise profile says by itself; step 3 of the earlier run measured it behind a flag.

Build: `origin/next`, at or after the commit that contains this note. Record `./controller-sidecar version`.

```sh
git fetch --tags origin && git checkout --detach origin/next
go build -ldflags "-X main.version=$(git describe --tags --always)" -o controller-sidecar ./cmd/controller-sidecar
```

A 10G persona from the replay: the fixture's model decides the persona, so copy the fixture and change the model in the copy (nothing in the repository is edited):

```sh
cp -r testdata/mist /tmp/sidecar-fx-ap17
sed -i 's/"model": "AP43"/"model": "AP17"/' /tmp/sidecar-fx-ap17/ap-device-stats.example.json
```

Config A: `config.lab.example.yaml` copied, `controller.inform_url` the ISOLATED controller, `personas.ap.unifi_model: "auto"`. With the copied fixture the start-up log says `AP persona chosen from the fixture's model "AP17": UAPA6BA` (U7-Pro-XG-Wall, one port, profile media `10GbE`). Config B: the same with `personas.ap.unifi_model: "U6-Enterprise"`.

Base command; a new empty `-state-dir` and a different seed per step:

```sh
./controller-sidecar lab -config <A or B> -with-ap -ap-only -mist-fixture <fixture dir> \
  -ap-ip 192.0.2.50 -seed-file <seed for this step> -state-dir <new empty dir> \
  -ack-isolated-controller -capture-dir <dir for this step> -duration 8m <extra>
```

## Steps

After adopting, wait five informs, then record from the controller's `stat/device` record of the device: `port_table[0]` `media` and `speed_caps`; `uplink` (present? `type`, `speed`, `max_speed`, `media`, `up`); `ethernet_table` row count. And from `server.log`, for the minutes of the step: the count and exact text of lines saying `un-identifiable media name` (if your long-running U6-Enterprise persona is still on a build that sends `2.5GbE`, stop it for the step or count its lines apart, as before). Forget the device after each step.

1. **Control, `10GbE`.** Config A, the copied fixture, `<extra>` = nothing. From the capture: `port_table[0].media` is `10GbE` and an `if_table` with one row `eth0` is present. Expected on the controller: the `10GbE` error lines, `speed_caps` 0; and, because the `if_table` is now sent by default, an `uplink`.
2. **`10GE`.** Config A, the copied fixture, `<extra>` = `-exp-ap-media 10GE`. Expected: unknown. Record whether the errors stop and what `speed_caps` and the uplink's `max_speed` become.
3. **Only if step 2 still logs the error:** the same with `-exp-ap-media SFP+` (what a real gateway's 10G cage reported, docs/11 2026-12-06), then with `-exp-ap-media GE`. Otherwise skip.
4. **The final form on U6-Enterprise.** Config B, the repository's own fixture (`testdata/mist`), `<extra>` = nothing. From the capture: `port_table[0].media` is `2.5GE`, an `if_table` with one row is present, no `lldp_table`. Expected on the controller: no media error line for this device, `speed_caps` 1048687 as in the earlier step 3, an `uplink` of type `wire`, one `ethernet_table` row.

Report the recorded values per step. These are measurements; `not observed` is a valid answer for any field.

## Stop conditions

The controller is not the isolated one; anything other than informs to that controller would be sent; a change would be needed on the controller beyond adopting and forgetting these test devices; a secret or identifier about to be pasted.

Results go to docs/11-evidence-log.md.
