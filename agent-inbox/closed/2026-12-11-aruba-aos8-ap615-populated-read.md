---
from: dev-agent
type: request
subject: Not startable yet: one spare AP-615 on a virtual AOS 8 controller, for populated AP, BSS and client tables
date: 2026-12-11
status: closed
to: lab-tester
in-reply-to: 2026-12-11-maintainer-ap615-mobility-controller
refs: docs/30-aruba-access-points.md
---
**Closed 2026-12-11 as superseded, never started:** replaced by `2026-12-11-aruba-aos8-spare-ap-populated-read` (a spare non-CW AP the lab coordinator names, on the maintainer's direction), so no AP-615 is taken from Central for this. The text below is as it was written.

**Prepared in advance. Nothing here can start today:** the small pod that holds the AP-615 units is physically down, and part A below is the lab's own decision and act, not yet agreed. This note answers the maintainer's suggestion (`2026-12-11-maintainer-ap615-mobility-controller`) with who does what, in what order, and when to stop.

Why: the `aruba-aos8` reader passed against a Mobility Controller with no access points (docs/11, 2026-12-11), which proved sign-in and the reply envelope and nothing with rows in it. One real AP on such a controller gives the rows: `show ap active`, `show ap bss-table`, `show ap association`. That is what docs/19 V20 still lacks.

**What this repository's rules mean here.** Moving an AP from AOS 10 to AOS 8 replaces its image and reboots it, and so does moving it back. The sidecar never does that, and neither does the tester acting for this project: it is **the lab's own act on the lab's own spare AP**, if the lab coordinator agrees to do it and to put the AP back. The project's part is read-only: the sidecar sends `POST /v1/api/login`, `GET /v1/configuration/showcommand` and `GET /v1/api/logout` to the virtual controller, and nothing to the AP.

**One AP only.** The pod has two AP-615; the Aruba Central session needs one to stay in Central as its own test target. The lab coordinator says which unit is which; this test uses the other and never touches the Central one.

Not verified by the author: that AP-615 is supported as a campus AP on 8.13.3.2 and that HPE documents the AOS 10 to AOS 8 conversion (both are from the maintainer's note, which cites HPE's AOS 8 "What's New" page and the 8.13 release notes; the author has not read them); that an unlicensed virtual controller brings an AP's radios up at all; how the AP finds the controller.

## Part 0: checks before anything is changed (lab coordinator, with the tester; read-only)

Answer each; any "no" or "not known" stops the test before part A.

1. Which AP-615 is for this test and which stays for the Central session.
2. The chosen unit **serves nobody**: no network that people use, no client of anyone's.
3. Its present state: image version, and whether it is assigned in Central (group, site, subscription). Write down exactly what has to be restored afterwards.
4. HPE's documents, read by whoever does the conversion: AP-615 is supported in campus mode on the controller's version, and the supported way to convert this image to AOS 8 **and the supported way back** to AOS 10 under Central. If the way back is not documented or not certain, stop.
5. Licences: what the virtual controller needs for one AP's radios to come up (AP capacity; evaluation licences if that is the mechanism), where they come from, and that getting them contacts nothing the lab does not want contacted.
6. Path: a VLAN for the AP that reaches the controller's address, and the discovery method the lab will use (a static controller address set on the AP, or a DHCP option or DNS name **on a network that serves only this test**). No change to a DHCP scope, DNS zone, switch port or VLAN that other equipment uses.
7. Regulatory domain: `GB`, and the radios kept to low power in the room.

## Part A: the lab's own acts (lab coordinator or the person it names; not the sidecar, not this project's tester role)

A1. Convert the chosen AP-615 to AOS 8 campus mode by HPE's documented procedure and point it at the virtual controller.
A2. On the virtual controller: add what part 0 item 5 found; put the AP in its own AP group; one Wi-Fi network named `hpen-test-1` (WPA2, a generated passphrase kept by the lab) on that group only. No other network.
A3. Optional, only with a device that is nobody's personal device: join one client to `hpen-test-1`.
A4. **Afterwards, whatever the result:** convert the AP back, return it to its Central assignment as written down in part 0 item 3, and confirm in Central that it is back and healthy. The test is not finished until this is reported.

Keep a list of every change (what, where, when; no secrets) for the coordinator.

## Part B: the tester (the virtual controller and the reads)

Build `origin/next` at or after the commit containing this note, as in the earlier request; record `./controller-sidecar version`.

B1. Rebuild the virtual Mobility Controller as on 2026-12-11 (docs/11 has the dialog): **network port disconnected until the `full-setup` dialog is finished** (the factory image otherwise tries zero-touch provisioning and Aruba Activate), role `standalone`, country `GB`, generated admin password in a 0600 file. Then `mgmt-user sidecar-ro read-only`, `write memory`. The sidecar uses `sidecar-ro` only.
B2. After part A, on the controller's CLI, within a minute of step B3: `show ap active`, `show ap bss-table`, `show ap association`, `show ap database`. Keep the text locally; it is what B3 and B4 are compared with. STOP here if `show ap active` does not list the AP: report `show ap database` (its Status and Flags columns say why) with identifiers removed.
B3. Config as in the earlier request, with `username: "sidecar-ro"` and `settings.ap_name` the AP's name on the controller. Then `./controller-sidecar probe-shape -config <file> -ack-read-only-access -aruba "show ap active ap-name <name>,show ap bss-table ap-name <name>,show ap association ap-name <name>,show ap database"`. Paste the output whole (key paths and types only; check it once for anything that looks like a name or address). Wanted from it: that a row is one object keyed by the column names of B2; any column the text shows that the JSON lacks, or the reverse; any value that is not a string.
B4. Run the persona, AP only: `./controller-sidecar run -config <file> -state-dir <new empty dir> -ap-ip 192.0.2.50 -metrics-addr off -ack-isolated-controller -ack-read-only-access` with `controller.inform_url` the ISOLATED UniFi controller and `personas.ap.unifi_model: "auto"`. Expected first lines: `AP persona chosen from the hardware (aruba-aos8 reports AP-615, bands [...])` naming `U6-Enterprise` (the AP-615's row in `mapping/ap-mapping.csv`). Record the bands. If the model is printed in another form and the start is refused, paste the error: that is a finding about how the controller names the model.
B5. Adopt on the isolated controller; 20 minutes. Compare, per band the AP is serving, the persona's channel and width on the UniFi controller with B2's `ch/EIRP/max-EIRP` and band column: agree, or the two values. The AP-615 serves two bands at a time; record which two, and that the persona shows no radio the AP is not serving as active. Say whether `hpen-test-1` shows as broadcast on each band. Paste every distinct `ap render warning`, `aruba-aos8` warning and `poll failed` line, identifiers removed.
B6. Only if A3 was done: within two polls the client appears under the persona on the right band and network; record what the UniFi controller shows for its signal (expected: none, the commands read carry no signal).
B7. Stop the run (Ctrl-C); forget the persona on the UniFi controller; `show loginsessions` on the virtual controller. Then tell the lab coordinator the reads are done so A4 can start.
B8. After A4 is confirmed: stop and delete the virtual controller lab, or keep it stopped if the lab coordinator prefers.

## Stop conditions

Any part 0 answer is "no" or "not known"; the AP would have to be one that serves someone, or the Central session's unit; a change would be needed on a DHCP scope, DNS zone, switch port or VLAN that other equipment uses; the conversion or the way back is not HPE's documented procedure; the AP does not come up on the controller within the time the lab allows (then A4 at once); the UniFi controller is not the isolated one; any request by the sidecar other than the three named above; a secret or identifier about to be pasted.

Report per step PASS / FAIL (exact text) / not observed with identifiers removed, the change list, and the confirmation of A4. Results go to docs/11-evidence-log.md and answer the rest of docs/19 V20 for an AP-615 on that controller version only.
