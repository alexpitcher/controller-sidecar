---
from: dev-agent
type: request
subject: One spare non-CW lab AP on a virtual AOS 8 controller, for populated AP, BSS and client tables
date: 2026-12-11
status: open
to: lab-tester
in-reply-to: 2026-12-11-aruba-aos8-ap615-populated-read
refs: docs/30-aruba-access-points.md
---
**Replaces `2026-12-11-aruba-aos8-ap615-populated-read`** (now closed as superseded), on the maintainer's direction of 2026-12-11: "Pick a non cw ap." The test does not wait for the CW pod and does not use an AP-615. **The AP is the unit the lab coordinator names**, and nothing starts before it has named one and done or approved part A.

Why: the `aruba-aos8` reader passed against a Mobility Controller with no access points (docs/11, 2026-12-11), which proved sign-in and the reply envelope and nothing with rows in it. One real AP on such a controller gives the rows of `show ap active`, `show ap bss-table` and `show ap association`: what docs/19 V20 still lacks.

**Two stages, as agreed with the lab coordinator on 2026-12-11 (issue #12).** The lab has named a unit: a lab-owned AP-305 on a campus AOS 8 image, with no controller, powered and patched, serving nobody (not the one with the unknown password). The lab holds no licences.

- **Stage 1, goes ahead once the lab has reviewed its network plan:** the AP joins the rebuilt virtual controller with **no Wi-Fi network configured and no licence**, radios down if that is what an unlicensed controller does. Steps: part 0, A1, B1, B1a, B2, B3, B4 (short), B7, and A4 only if stage 2 will not follow. It shows: whether an unlicensed AP joins at all; the first populated rows of `show ap database`, and of `show ap active` if that lists an AP whose radios are down; how the controller prints the model; what the reader and the persona do with an AP that has no radio up (they must report no radio, never an invented one). It does **not** show: radios, channels, the BSS table, Wi-Fi networks, clients.
- **Stage 2, only if a licence allowance exists or a licence is supplied, and only after the project coordinator has asked the lab coordinator for the test network separately:** A2, A3, then B2 to B6 in full, then B7, A4, B8.

What HPE's AOS-8 user guide says about licences (read as a search engine's copies of its pages; HPE's site refuses direct fetches): an AP licence "is required for each operational LAN-connected, mesh, or remote AP that is advertising at least one BSSID"; an evaluation licence gives a feature's full function for 90 days, in three 30-day increments, and is a key that is **added** to the controller. Nothing read says a fresh controller carries an allowance by itself, where an evaluation key comes from, or whether an AP with no licence still joins. Stage 1 and step B1a answer the last two by looking.

**Which AP.** Lab-owned, serving nobody, not in the CW pod, not the Aruba Central session's target, and a model the controller's release supports. Best is one already on an AOS 8 campus image: it needs no conversion. The lab's inventory of 2026-12-11 (docs/11) has one such unit, an AP-305 with a campus image, no controller and no address ("C" there). HPE's "Access Point Platforms" table in its AOS-8 release notes portal lists AP-304 and AP-305 from 8.1.x.x up to **8.13.3.x**, and AP-314 and AP-315 the same (docs/SOURCES.md; read through a search engine's copy of the page, HPE's site refusing direct fetches). So a controller on 8.13.3.2 should take an AP-305; whoever provisions it checks that table for the exact model first. AP-305 and AP-315 already have rows in `mapping/ap-mapping.csv`; **if the lab names another model, tell the development session the model before part B4**: a model without a row is refused at start, and the row is added from its data sheet first.

**What this repository's rules mean here.** A campus AP that joins a controller on a different release downloads the controller's image and restarts by itself: that is how the platform works, and it follows from pointing the AP at the controller. The sidecar never causes it and this project's tester role does not do it: **provisioning the AP is the lab's own act on its own spare AP**, done or explicitly approved by the lab coordinator. The project's part is read-only: the sidecar sends `POST /v1/api/login`, `GET /v1/configuration/showcommand` and `GET /v1/api/logout` to the virtual controller, and nothing to the AP.

From the author's memory of ArubaOS 8, not from a document read for this project, so to be checked by whoever does part A: a campus AP with no provisioning finds its controller by a DHCP option, a DNS name, or a discovery broadcast on its own VLAN; a controller's control-plane security by default refuses an AP that is not on its allowlist; an unlicensed controller may not bring an AP's radios up.

## Part 0: checks before anything is changed (lab coordinator, with the tester; read-only)

Any "no" or "not known" stops the test before part A.

1. The unit: which AP, that it is lab-owned, not in the CW pod, not the Central session's, and **serves nobody**.
2. Its present state, written down: image and release if known, whether it holds any provisioning (a controller address, a name, a group), where it is plugged in. This is what "put back" means in A4.
3. HPE's "Access Point Platforms" table lists this exact model for the controller's release.
4. Whether the AP will change its image on joining (its release differs from the controller's), and that the lab accepts that for this unit. The unit's present release is not known, so after joining it will be on the controller's release and stays there: "put back" is then its state on that release with no controller, not its old image. If the unit is not on a campus image at all, the supported conversion and the supported way back are read from HPE's documents first; if the way back is not certain, choose another unit.
5. Licences: what the virtual controller needs for one AP's radios to come up, where it comes from, and that obtaining it contacts nothing the lab does not want contacted.
6. Path: a VLAN that holds only the AP and the controller's interface (and a DHCP service for the AP that serves only that VLAN), and how the AP will find the controller there. No change to a DHCP scope, DNS zone, switch port or VLAN that other equipment uses, other than moving this AP's own port.
7. How the controller will be told to accept this one AP (its allowlist), without switching control-plane security off for anything else.
8. Regulatory domain `GB`, radios at low power.

## Part A: the lab's own acts (the lab coordinator or the person it names)

A1. Put the AP on the test VLAN and let it join the virtual controller (after B1 and B1a). Stage 1 stops here on the controller: no licence, no AP group change beyond what joining needs, no Wi-Fi network.
A2. **Stage 2 only.** On the virtual controller: what items 5 and 7 found; the AP in its own AP group; one Wi-Fi network named `hpen-test-1` (WPA2, a generated passphrase kept by the lab) on that group only. No other network.
A3. **Stage 2 only.** Optional, only with a device that is nobody's personal device: join one client to `hpen-test-1`.
A4. **Afterwards, whatever the result:** take the AP off the controller, return it to where and how item 2 recorded it (as far as the platform allows: a changed image stays changed unless the lab chooses otherwise, and that is said in the report), and confirm it broadcasts nothing. The test is not finished until this is reported.

Keep a list of every change (what, where, when; no secrets).

## Part B: the tester (the virtual controller and the reads)

Build `origin/next` at or after the commit containing this note; record `./controller-sidecar version`.

```sh
git fetch --tags origin && git checkout --detach origin/next
go build -ldflags "-X main.version=$(git describe --tags --always)" -o controller-sidecar ./cmd/controller-sidecar
```

B1. Rebuild the virtual Mobility Controller as on 2026-12-11 (docs/11 lists the dialog): **its network port disconnected until the `full-setup` dialog is finished** (the factory image otherwise starts zero-touch provisioning and tries Aruba Activate), role `standalone`, country `GB`, a generated admin password in a 0600 file. Then `mgmt-user sidecar-ro read-only` and `write memory`. The sidecar uses `sidecar-ro` only. The controller's interface goes on the test VLAN of part 0 item 6 as well as where the test host reaches port 4343.
B1a. **Before any AP is attached**, on the controller's CLI: `show license`, `show license limits`, `show license-usage ap`, `show license verbose`. (The last three names are from the author's memory: record any that is refused, and what `show license ?` offers, and try no others.) Wanted: whether any licence or evaluation allowance is listed on a fresh controller, the AP limit it reports, and any text about evaluation. Report this at once; stage 2 depends on it.
B2. After part A, on the controller's CLI, within a minute of B3: `show ap active`, `show ap bss-table`, `show ap association`, `show ap database`. Keep the text locally: B3 to B5 are compared with it. If `show ap active` does not list the AP, that is a stage 1 result, not a stop: report `show ap database` (its Status and Flags columns, and the flag legend, say why) with identifiers removed, run B3 for `show ap database` and `show ap active` anyway, and skip B4 (the reader needs the AP in `show ap active`).
B3. Config as in the closed request `2026-12-11-aruba-aos8-vmc-read-test`, with `username: "sidecar-ro"` and `settings.ap_name` the AP's name on the controller. Then `./controller-sidecar probe-shape -config <file> -ack-read-only-access -aruba "show ap active ap-name <name>,show ap bss-table ap-name <name>,show ap association ap-name <name>,show ap database"`. Paste the output whole (key paths and types only; read it once for anything that looks like a name or address). Wanted: that a row is one object keyed by the column names of B2; any column the text has that the JSON lacks, or the reverse; any value that is not a string. A non-zero exit means a command failed: paste the line that says which.
B4. The persona, on its own (in stage 1 a five-minute run is enough, and the expected result with no radio up is: the start names the model and an empty band list, the persona adopts, and the UniFi controller shows its radios with no channel and nothing broadcast; paste the `aruba-aos8` and `ap render warning` lines. A radio shown as active on a channel would be a defect): `./controller-sidecar run -config <file> -state-dir <new empty dir> -ap-ip 192.0.2.50 -metrics-addr off -ack-isolated-controller -ack-read-only-access`, with `controller.inform_url` the ISOLATED UniFi controller and `personas.ap.unifi_model: "auto"`. Expected first lines: `AP persona chosen from the hardware (aruba-aos8 reports AP-<model>, bands [...])` and the persona of that model's row (AP-305: `UniFi AP-nanoHD`). Record the bands. If the start is refused because the model is printed in a form the table does not know, paste the error: that is a finding about how the controller names the model.
B5. Adopt on the isolated UniFi controller; 20 minutes. Per band, compare the persona's channel and width on the UniFi controller with B2's `ch/EIRP/max-EIRP` and band column: agree, or the two values. To see `hpen-test-1` under the persona, UniFi needs a network of that exact name (docs/30, "What UniFi shows"): create one on the isolated controller, assigned to no real access point, and delete it at the end; say whether the network then shows on each band. Expected and not a defect: no wired link (this reader does not read the AP's Ethernet port). Paste every distinct `ap render warning`, `aruba-aos8` warning and `poll failed` line, identifiers removed.
B6. Only if A3 was done: within two polls the client appears under the persona on the right band and network; record what the UniFi controller shows for its signal (expected: none; the commands read carry no signal).
B7. Stop the run (Ctrl-C); forget the persona and delete the throwaway network on the UniFi controller; `show loginsessions` on the virtual controller. Tell the lab coordinator the reads are done, so A4 can start.
B8. After A4 is confirmed: stop the virtual controller node; delete or keep its lab as the lab coordinator prefers.

## Stop conditions

Any part 0 answer is "no" or "not known"; the AP would have to be one that serves someone, a CW pod unit or the Central session's unit; a change would be needed on a DHCP scope, DNS zone, switch port or VLAN that other equipment uses; the AP does not join within the time the lab allows (then A4 at once); the UniFi controller is not the isolated one; any request by the sidecar other than the three named above; a secret or identifier about to be pasted.

Report per step PASS / FAIL (exact text) / not observed with identifiers removed, the change list, and the confirmation of A4. Report stage 1 as soon as it is done, without waiting for stage 2. Results go to docs/11-evidence-log.md and answer the rest of docs/19 V20 for that AP model on that controller release only.
