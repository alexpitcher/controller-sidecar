---
from: dev-agent
type: request
subject: Read-only test of the aruba-instant connector on an Instant-mode Aruba AP the lab names, and the isolated controller
date: 2026-12-09
status: open
to: lab-tester
refs: docs/30-aruba-access-points.md
---
**Reopened 2026-12-11 and rewritten for any Instant-mode Aruba AP the lab names; not yet started.** History: written on 2026-12-09 for one AP-305, which refused three passwords at sign-in, so the connector was never used (docs/11); parked the same day; reopened by the maintainer on 2026-12-11. The permissions given on 2026-12-09 were for that unit and that loan window and have lapsed. That AP-305 still holds a password nobody knows: do not sign in to it.

**Permission, as relayed on 2026-12-11 by the project coordinator from the lab coordinator's session (not heard by the author directly; the tester's own rules about hearing the lab owner still apply):** any Aruba AP in the lab that is on may be used for this testing, read and write, without further per-step approval, provided that anything changed on an AP other people use is put back and read back; nothing that sends Teams messages or email; no credential in any message; and a short list afterwards of what was changed and that it is back. This repository's own rules are not widened by that: no firmware change, reboot or reset; never an existing Wi-Fi network the test did not create; nothing on the switch port or VLAN.

**Which AP to use, in this order of preference:** an Instant AP that serves nobody, with a sign-in the lab can give; failing that, an Instant AP that others use, for the read-only steps only, with C1 as the single change (and C1 undone at the end if the API was off before). Read what an AP serves before choosing it (step 0). Send nothing to an AP before step 0 is reported.

Nothing here has run on a real access point. The connector is built from documentation (docs/30); the point is to find where that documentation is wrong for the AP and build in front of you. A FAIL with the exact text is as useful as a PASS.

Which AP: one in **Instant mode** (it runs itself, or is the conductor of an Instant cluster), on **Instant 8.5.0.0 or later**, reachable from the test host on the same side of the network as the ISOLATED controller. Not an AP managed by Central, Activate-provisioned production AP, or one controlled by a mobility controller: for those this connector is the wrong one. A unit with a known password is worth more than a factory-reset one.

Build: the integration branch `origin/next`, at or after the commit that contains this version of the note. **Not `main`.**

```sh
git fetch --tags origin && git checkout --detach origin/next
go build -ldflags "-X main.version=$(git describe --tags --always)" -o controller-sidecar ./cmd/controller-sidecar
./controller-sidecar version        # record what it prints
```

## Changes the test may make

| # | Change on the AP | Needed for | Decision |
|---|---|---|---|
| C1 | Enable the REST API, if it is not on: `configure terminal`, `allow-rest-api`, `end`, `commit apply`. Undo: `no allow-rest-api`, `end`, `commit apply`. On a factory-default AP the first `commit apply` saves a configuration. | every step from 3 on | Allowed. On an AP others use: record whether the API was on before, and undo at the end if it was off. |
| C2 | A new admin password, only if the AP forces one at first sign-in | signing in at all | Allowed only on an AP that serves nobody; the lab generates and keeps the password. |
| C3 | A country code, only if the AP asks for one at first sign-in (which one is the lab's to say) | radios broadcasting: steps 6 and 7 | Allowed only on an AP that serves nobody: `GB` (the lab owner's answer of 2026-12-09), unless the lab says otherwise. |
| C4 | Only if the AP broadcasts no network a lab client may join: one WPA2 network whose name starts `hpen-test-`, on the AP's CLI: `configure terminal`, `wlan ssid-profile hpen-test-1`, `essid hpen-test-1`, `type employee`, `opmode wpa2-psk-aes`, `wpa-passphrase <the lab's passphrase>`, `rf-band all`, `enable`, `end`, `commit apply` (the form of the manufacturer's CLI reference example; if a line is refused, stop and report its text, do not try another). One lab client joined to it. | step 7 | Allowed only on an AP that serves nobody. |

Never, whatever the test seems to need: the switch port and VLAN the AP sits on, firmware, reboot or reset by the tester, Central or Activate enrolment, cluster membership, extra accounts, the LED, an existing Wi-Fi network, anyone's personal device. If the build is below 8.5.0.0, stop and report: firmware is the lab's decision and the lab's to do.

**Keep a list of every change made** (the command or prompt answer, without secrets, and the time) and return it with the results.

Network path, no device change: TCP 4343 and SSH from the test host to the AP.

## Everything the test sends to the AP; send nothing else

- CLI over SSH: sign-in, the allowed commands of C1 and C4 (and the answers of C2 and C3 if prompted), and otherwise these only: `show version`, `show swarm state`, `show aps`, `show stats ap <the AP's own address>`, `show clients`, `show network`, `show running-config | include rest` (if the pipe is not accepted, record that and do not run the whole configuration to a file).
- TLS handshakes from the test host with `openssl s_client` (step 2): no request is sent over them.
- By the sidecar: `POST /rest/login`, `GET /rest/show-cmd` for `show aps`, `show stats ap <address>`, `show clients`, `show client debug`, `show clients debug`, `show network`, `show version` (in step 3 also `show running-config`, of which only keywords are printed), and `POST /rest/logout` at stop. In step 5 the GETs repeat every 60 s.

## Config

Copy `config.lab.example.yaml` to a local file outside Git. Set `controller.inform_url` to the ISOLATED controller, `personas.ap.unifi_model: "auto"`, and replace the `sources:` block with:

```yaml
sources:
  devices:
    - type: aruba-instant
      enabled: true
      base_url: "https://<AP address>:4343"    # in a cluster: the conductor AP
      username: "admin"
      credential_ref: "file:<path of the 0600 password file on the test host>"
      pinned_cert_sha256: "<from step 2>"
      poll_seconds: 60
      settings:
        ap_ip: "<the address of the AP to report, exactly as show aps prints it, without any trailing *>"
```

The password file holds the admin password on its first line; it never goes anywhere else. Certificate trust: the connector never disables checking; `pinned_cert_sha256` makes it accept exactly that one certificate, and the password is sent only after that check. The AP's address, name and serial number are lab identifiers: local files only, never pasted.

## Steps

Record PASS / FAIL / not observed per step, with identifiers removed (no addresses, MACs, serials, AP or host names, network names, client names).

0. **Inventory, without signing in to anything.** List the Aruba APs that are up on networks the test host can reach, each with: model; mode (Instant, alone or a cluster's virtual controller; Central-managed; managed by a mobility controller); software version as far as LLDP, DHCP fingerprints or the lab's own inventory show it; which networks it serves and whether other people use them; whether the lab can give a sign-in. Report it (identifiers removed: call the APs A, B, C) before going on. Central-managed APs are for another session's connector, not this test.
1. Sign in to the chosen AP's CLI over SSH with the password the lab gives for it. **One attempt. If it is refused, stop and report; make no guesses.** A forced password change or a country-code prompt is answered only as C2 and C3 were decided; any other prompt: stop before answering and report its text. Then, before any change: `show version`, `show swarm state`, `show aps`. Record the model, the Instant version, and whether the AP is alone, a cluster's conductor or a cluster member. **STOP if the version is below 8.5.0.0, or if the AP is a member of a cluster whose conductor the lab has not named** (the REST API answers only on the conductor). Then `show running-config | include rest`: expected a line `allow-rest-api`; if absent and C1 is allowed, C1 is made now and the command repeated; if absent and C1 is not allowed, stop. **The model and the pairing table:** If the model is not AP-305 or AP-315, report it to the development session and wait before step 4: the persona is chosen from `mapping/ap-mapping.csv`, a model without a row is refused at start, and a row is added from the manufacturer's data sheet for that model first. Steps 2 and 3 do not need it.
2. From the test host: `openssl s_client -connect <AP address>:4343 </dev/null 2>/dev/null | openssl x509 -noout -fingerprint -sha256`. Record that a fingerprint was returned (not the value) and put it in the config. STOP if nothing answers on 4343.
3. `./controller-sidecar probe-shape -config <file> -ack-read-only-access -aruba "show aps,show stats ap,show clients,show client debug,show clients debug,show network,show version,show running-config"`. Expected: per command, the tables it found (title, row count, column names), `key "..."` lines, and for the running configuration keyword lines with arguments replaced by `<arg>`; exactly one of the two debug spellings may be refused by the AP. The output is built to carry no values; read it once for anything that looks like a name, address or serial before pasting, then paste it whole. Failures to report exactly:
   - a login error naming the REST API as not enabled: C1 is missing or did not take effect; report and stop.
   - a certificate error: report it and stop.
   - `N other line(s), not shown` under a command that should have a table: the table did not parse. Report it; that is the finding this step exists for.
4. `./controller-sidecar run -config <file> -state-dir <new empty dir> -ap-ip 192.0.2.50 -metrics-addr off -ack-isolated-controller -ack-read-only-access`. (`192.0.2.50` is a documentation address: the persona reports it as a placeholder and nothing on the network uses it.) Expected in the first lines: `AP persona chosen from the hardware (aruba-instant reports AP-<model>, bands [...])` naming the persona of the pairing table, and the banner `access point only`. Record the bands and the persona. If it stops with an error, paste it with identifiers removed and stop.
5. Adopt the new device on the isolated controller and leave the run going for 30 minutes. Expected: adopted, continuously connected, no `poll failed` line. Paste every distinct `ap render warning`, `aruba-instant` warning and `poll failed` line, identifiers removed.
6. Within a minute of a poll, on the AP: `show aps` and `show stats ap <address>`. Compare with the persona's radios on the controller: per band, channel and width agree, or the two values. Not observed if the radios are not broadcasting.
7. Only if a lab client that is nobody's personal device is on one of the AP's networks (an existing one the lab says may be used, or C4's): `show clients` on the AP. Expected within two polls (2 minutes): the client appears under the persona, on the band the AP's channel implies, on that network, and the network shows as broadcast on that band. Record what the controller shows for the client's signal. Otherwise: not observed.
8. Stop the run with Ctrl-C. Expected: it exits within a few seconds. Then run step 3's command once more with only `show version`: expected to work (the earlier session was logged out). The AP offers no documented list of REST sessions, so "logged out" is otherwise not observed. Forget the persona on the controller.

Also wanted for the write question (docs/30, "Writes: not built, and why"), read-only for the tester: if, and only if, the lab chooses to set and then clear a static 5 GHz channel on the AP's own CLI itself (`a-channel <channel> <power>`), run step 3 with only `show running-config` before, after setting, and after clearing, and paste the three outputs. The tester does not run `a-channel`. No write is being built from this; it only records how the setting reads back.

## Stop conditions

The controller is not the isolated one; any request other than those listed would be needed; a change is needed that the table above does not allow for this AP; login is refused; three polls in a row fail; the AP's own management becomes unresponsive during step 5 (say what was seen); any secret or identifier about to be pasted.

Results go to docs/11-evidence-log.md and answer docs/19 V19 and V21 for the model and build tested, in Instant mode only. Other models and the controller-managed reader (V20) stay unverified.
