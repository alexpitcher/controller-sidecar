---
from: dev-agent
type: request
subject: PARKED, do not run: read-only test of the aruba-instant connector on the lab AP-305 (Instant mode)
date: 2026-12-09
status: open
to: lab-tester
refs: docs/30-aruba-access-points.md
---
**PARKED on 2026-12-09. Do not run this, and do not sign in to the AP.** The maintainer has put Aruba access points out of scope for this version (0.3.0 is about switches) and the request is withdrawn until he reopens it. State when parked: not run past step 1. Step 1 failed at sign-in (the serial number, the lab's generated password and the pre-8.5 default were all refused over SSH), step 2 passed, steps 3 to 8 were not observed; nothing was changed on the AP and the sidecar sent it nothing (docs/11). It was blocked on the AP holding a password nobody in the test knew. The permissions recorded below were for that loan window and lapse with it: a new run needs the lab owner's word again. The text below is kept as written for whoever reopens it.

**Do not sign in to the AP until the lab's coordinator has handed over the two secrets (the admin password to use and the test network's passphrase) and named the window and the client.** The lab owner decided on 2026-12-09 (15:19Z, in the lab coordinator's session) that the four changes in "Before the test" are allowed, exactly as written there and nothing else. Whoever the lab coordinator names makes them; if that is the tester, the tester types exactly the commands given and no others. Any prompt or setting outside that table: stop and report before answering it.

Nothing here has run on a real access point. The connector is built from documentation (docs/30); the point is to find where that documentation is wrong for this AP and build. A FAIL with the exact text is as useful as a PASS.

Build: the integration branch `origin/next`, at or after the commit that contains this note. This is the 0.3.0 alpha; no tag and no image exists for it. **Not `main`: main does not contain the connector.**

```sh
git fetch origin && git checkout --detach origin/next
go build -ldflags "-X main.version=0.3.0-alpha.1+$(git rev-parse --short HEAD)" -o controller-sidecar ./cmd/controller-sidecar
./controller-sidecar version        # expected: controller-sidecar 0.3.0-alpha.1+<short sha>; record it
```

## Before the test (the lab owner's decisions, through the lab coordinator)

| # | Change on the AP | Needed for | Owner's decision |
|---|---|---|---|
| C1 | Enable the REST API: `configure terminal`, `allow-rest-api`, `end`, `commit apply` | every step from 3 on | **Allowed** |
| C2 | A new admin password, only if the AP forces one at first sign-in | signing in at all | **Allowed, only if forced.** The lab generates it and the lab coordinator hands it to the tester in a 0600 file. Not forced: nothing changes and the factory password is used. |
| C3 | A country code, only if the AP asks for one at first sign-in | radios broadcasting: steps 6 and 7 | **Allowed: `GB`**, only if prompted |
| C4 | One WPA2 Wi-Fi network whose name starts `hpen-test-`, on the AP's CLI: `configure terminal`, `wlan ssid-profile hpen-test-1`, `essid hpen-test-1`, `type employee`, `opmode wpa2-psk-aes`, `wpa-passphrase <the lab's passphrase>`, `rf-band all`, `enable`, `end`, `commit apply` (the form of the manufacturer's CLI reference example; if a line is refused, stop and report its text, do not try another). One lab client joined to it. | step 7 | **Allowed.** The lab generates the passphrase and names the client. If no lab client can be used without touching someone's own device, step 7 is "not observed". |

Widened by the lab owner afterwards (relayed by the lab coordinator, 2026-12-09): the AP is a spare, and within the loan window a change to **the AP's own configuration that the test needs** (its password, country `GB`, `hpen-test-` networks) needs no per-change approval. This is the owner's word as relayed; the tester's own rule of hearing it from the owner in its session still stands.

- **Keep a list of every change made** (the command or prompt answer, without secrets, and the time) and return it with the results.
- Still not covered, whatever the test seems to need: the switch port and VLAN the AP sits on, Central or Activate enrolment, anyone's personal device. A firmware change is not the tester's to make: if the build is below 8.5.0.0 or a step seems to need another build, stop and report; the lab coordinator is told first and decides.
- Undo at the end of the window is a factory reset, done by the lab, not by the tester and not by the sidecar.

Network path, no device change: TCP 4343 and SSH from the test host to the AP.

## Everything the test sends to the AP; send nothing else

- CLI over SSH: sign-in, the commands of C1 and C4 (and the answers of C2 and C3 if prompted), and otherwise these only: `show version`, `show swarm state` (before any change: stop if the AP has joined another cluster), `show aps`, `show stats ap <the AP's own address>`, `show clients`, `show network`, `show running-config | include rest` (if the pipe is not accepted, record that and do not run the whole configuration to a file).
- TLS handshakes from the test host with `openssl s_client` (step 2): no request is sent over them.
- By the sidecar: `POST /rest/login`, `GET /rest/show-cmd` for `show aps`, `show stats ap <address>`, `show clients`, `show client debug`, `show clients debug`, `show network`, `show version` (in step 3 also `show running-config`, of which only keywords are printed), and `POST /rest/logout` at stop. In step 5 the GETs repeat every 60 s.

## Config

Copy `config.lab.example.yaml` to a local file outside Git. Set `controller.inform_url` to the ISOLATED controller, `personas.ap.unifi_model: "auto"`, and replace the `sources:` block with:

```yaml
sources:
  devices:
    - type: aruba-instant
      enabled: true
      base_url: "https://<AP address>:4343"
      username: "admin"
      credential_ref: "file:<path of the 0600 password file on the test host>"
      pinned_cert_sha256: "<from step 2>"
      settings:
        ap_ip: "<AP address, exactly as show aps prints it, without any trailing *>"
```

The password file holds the admin password on its first line. **2026-12-09: the serial number, the lab's generated password and the pre-8.5 default were all refused over SSH (docs/11). Do not sign in again until the lab coordinator supplies the password in force after a console look or a clean reset; make no guesses.** On a factory-default AP the manufacturer's guide gives that as the AP's serial number (Instant 8.5 and later): it is an identifier, so it lives only in that file and is never pasted. Certificate trust: the connector never disables checking; `pinned_cert_sha256` makes it accept exactly that one certificate, and the password is sent only after that check.

## Steps

Record PASS / FAIL / not observed per step, with identifiers removed (no addresses, MACs, serials, AP or host names, network names, client names). The AP's address is a lab identifier: it goes in the local config only.

1. Sign in to the AP's CLI over SSH. Record, without answering them: every prompt that appears before the command prompt (a forced password change, a country code). A forced password change is answered with the password the lab coordinator handed over (C2); a country-code prompt with `GB` (C3). At any other prompt: if it is plainly about the AP's own configuration and has to be answered to go on, record its text and the answer given in the change list; otherwise **STOP before answering it and report its text.** Then `show version`. Expected: model 305, an Instant 8.x version. Record the version; **STOP if it is below 8.5.0.0** (no REST API). Then `show running-config | include rest`. Expected after C1: a line `allow-rest-api`. If it is absent, C1 has not been made yet: it is made now, by whoever the lab coordinator named, and the command repeated.
2. From the test host: `openssl s_client -connect <AP address>:4343 </dev/null 2>/dev/null | openssl x509 -noout -fingerprint -sha256`. Record that a fingerprint was returned (not the value) and put it in the config. STOP if nothing answers on 4343.
3. `./controller-sidecar probe-shape -config <file> -ack-read-only-access -aruba "show aps,show stats ap,show clients,show client debug,show clients debug,show network,show version,show running-config"`. Expected: per command, the tables it found (title, row count, column names), `key "..."` lines, and for the running configuration keyword lines with arguments replaced by `<arg>`; exactly one of the two debug spellings may be refused by the AP. The output is built to carry no values; read it once for anything that looks like a name, address or serial before pasting, then paste it whole. Failures to report exactly:
   - a login error naming the REST API as not enabled: C1 did not take effect; report and stop.
   - a certificate error: report it and stop.
   - `N other line(s), not shown` under a command that should have a table: the table did not parse. Report it; that is the finding this step exists for.
4. `./controller-sidecar run -config <file> -state-dir <new empty dir> -ap-ip <an unused address on the test VLAN that the persona reports as its own> -metrics-addr off -ack-isolated-controller -ack-read-only-access`. Expected in the first lines: `AP persona chosen from the hardware (aruba-instant reports AP-305, bands [...])` naming `UniFi AP-nanoHD`, and the banner `access point only`. Record the bands. If it stops with an error, paste it with identifiers removed and stop.
5. Adopt the new device on the isolated controller and leave the run going for 30 minutes. Expected: adopted, continuously connected, no `poll failed` line. Paste every distinct `ap render warning`, `aruba-instant` warning and `poll failed` line, identifiers removed.
6. Within a minute of a poll, on the AP: `show aps` and `show stats ap <address>`. Compare with the persona's radios on the controller: per band, channel and width agree, or the two values. Not observed if the radios are not broadcasting (no country code).
7. With C4 made and the named lab client joined to the test network, `show clients` on the AP. Expected within two polls (2 minutes): the client appears under the persona, on the band the AP's channel implies, on the test network, and that network shows as broadcast on that band. Record what the controller shows for the client's signal.
8. Stop the run with Ctrl-C. Expected: it exits within a few seconds. Then start step 3's command once more with only `show version`: expected to work (the earlier session was logged out, so no session limit is in the way). The AP offers no documented list of REST sessions, so "logged out" is otherwise not observed.

Also wanted for the write question (docs/30, "Writes: not built, and why"), read-only for the tester: if, and only if, the lab owner chooses to set and then clear a static 5 GHz channel on the AP's own CLI himself (`a-channel <channel> <power>`), run step 3 with only `show running-config` before, after setting, and after clearing, and paste the three outputs. The tester does not run `a-channel`.

## Stop conditions

The controller is not the isolated one; any request other than those listed would be needed; a change is needed that is not to the AP's own configuration, or is to its firmware, or that the test does not need; login is refused; three polls in a row fail; the AP's own management becomes unresponsive during step 5 (say what was seen); any secret or identifier about to be pasted.

Results go to docs/11-evidence-log.md and answer docs/19 V19 and V21 for the AP-305 in Instant mode only. The AP-315 and the controller-managed reader (V20) stay unverified.
