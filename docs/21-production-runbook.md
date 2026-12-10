# Production run (owner-approved 2026-12-07, write scope only)

This is the first run against the maintainer's real home UniFi controller, with changes made in UniFi written to the real home switch and AP47. It exists to find defects, so everything is logged and everything is reversible. It is **not** a release.

## What it can touch (the write scope, nothing wider)

| Area | Allowed | Never |
|---|---|---|
| Switch ports | ports `1/1/2` to `1/1/24`: name, PoE on/off, forced speed (checked against the port's own speeds), test VLAN membership | `1/1/1` (the AP's port), the cages `1/1/25` to `1/1/28`, LAG members, any configured uplink, **the port facing this host (learned from the switch's MAC table; nothing is written until it is known)** |
| VLANs | put a port on any VLAN `2` to `4094` (a VLAN that does not exist is created and named `hpen-<id>`); delete only a VLAN named `hpen-*` | VLAN 1, any VLAN in `personas.switch.management_vlans`; deleting a VLAN this service did not create |
| AP47 | create any Wi-Fi network you add in UniFi (if one with that name already exists in Mist, it is left alone); edit, hide, disable or delete only networks this service created, and `hpen-test-*`; radio channel, power, width, band off, **on the real AP47** | LED and anything else; a Wi-Fi network that already existed in Mist; copying the Wi-Fi networks UniFi already had at start |
| Controller | rename the two persona devices (display name only) to the real hostnames, only while the controller still shows the default model name, only if you set `controller.api_url` | any other controller setting; a name you set yourself; any other device |
| Everything else | read only | reboot, reset, firmware, routing, anything not listed |

Every write is: dry-run first (if you chose dry run), recorded to the audit log before it is sent, read back, and undone if the read-back does not match. Removing a setting in UniFi restores the value the device had before this tool first changed it.

## Before you start (10 minutes, you)

1. In UniFi (home controller): **Settings > System > Backups > Download** a backup. Note the AP47's and the switch's current radio and port settings in your head: nothing here depends on it, but it is your way back.
2. In Mist: nothing to do; the tool makes its own full AP backup before the first AP write (the folder `ap-write-backup/` inside the service's state directory, 0600, keep it; `controller-sidecar bundle` lists the state files by name).
3. Pick the machine: a **Linux** host (amd64 or arm64) with **systemd** and **sudo**, on the same network as the switch and the AP's Wi-Fi clients, that can reach the home controller (port 8080, UniFi's inform port), the switch's HTTPS (443) and the internet (Mist's cloud). `curl` is used in the checks below.
   **Switch firmware:** the switch's REST API must serve **v10.18** or **v10.17** (the two versions verified: v10.18 on the 6300M, FL.10.18.1002; v10.17 on the lab 24SR5, read and write tests plus a 12 h soak). `setup` asks the switch (`https://<switch>/rest`) which versions it serves and writes the newest of those two into the config. A switch serving neither makes `setup` stop and say what it serves; that is not supported in this release.
4. Have these ready before you run setup (it stops and writes nothing if one is wrong, so you can just run it again):
   - the home controller's IP address;
   - the switch's IP address, a user name and password. The REST API must be on (`https-server vrf mgmt`, or the VRF you use) and its access mode must allow writes if you choose managed live (setup tells you if the switch refuses; check `show https-server`), with a user that may write;
   - optional, to get real device names in UniFi: a Network API key (UniFi Network > Settings > Control Plane > Integrations > Create API Key) which `setup` asks for in production mode (it shows the controller's certificate fingerprint for you to confirm, saves the key as `unifi-api-key` mode 0600 and writes `controller.api_url`, `api_key_ref` and the pin); `doctor` then checks the key works; the audit is `controller-audit.jsonl` in the state directory;
   - Mist: an API token (Mist portal: Organization > Settings > API Tokens), the cloud region, the site and the AP's MAC (setup asks and checks each).

## Install

Get the binary. Whoever maintains this project gives you `controller-sidecar-linux-amd64` (or `-arm64`) and `SHA256SUMS`; put them in one folder and check them there (`sha256sum -c SHA256SUMS --ignore-missing`). To build it yourself instead: clone the repository, install `make` and Go 1.24 or newer, then run `make dist VERSION=production` in the repository folder. It writes the binaries and `SHA256SUMS` into `dist/`; `cd dist` before the commands below.

~~~sh
chmod +x controller-sidecar-linux-amd64
sudo install -m 0755 controller-sidecar-linux-amd64 /usr/local/bin/controller-sidecar
sudo controller-sidecar setup
~~~
Answer the questions. For the controller question give your **real controller's IP address** and answer **y** to "Is this the controller that runs your real network (production)?" (answer **n** if it is a separate lab controller you are testing against; that is the lab mode, not this runbook). Setup explains the write scope and asks you to confirm; it writes `mode: production`.

Choose menu option **2, managed DRY RUN** first (option 1, read-only, is the menu's default suggestion but does not exercise the write path) (it logs what it would write and writes nothing), then, once the log looks right (see below), re-run `sudo controller-sidecar setup` and choose **managed live**.

**What a good dry-run log looks like:** lines saying `DRY RUN ...` are changes it would make; `already in place, nothing written` and `ignored: ...` lines are normal (they are things it deliberately leaves alone, such as a Wi-Fi network that already exists in Mist and was not created by this tool). Any `FAILED` line is not normal: run `sudo controller-sidecar bundle -hours 6` and send the file before going live.

Prefer Docker? See `docs/22-container.md` (verified on a real Docker daemon with Compose v2).

**Firewall:** the host needs outbound access to the controller (port 8080), the switch (443) and Mist's cloud. The service itself starts the connections to all three; this runbook has not verified any inbound requirement, so none is listed.

`setup` also installs and starts the service for you (systemd unit `controller-sidecar`, enabled at boot, running as its own user); you run nothing more to start it. It ends with `Installed and started the service.` Check it with `systemctl status controller-sidecar`.

Then in UniFi **Devices**: the switch and the AP appear as pending; click **Adopt** (if your controller adopts new devices by itself, they may already be connected; nothing to do). Then:
~~~sh
sudo controller-sidecar doctor -config /etc/controller-sidecar/config.yaml   # must end "Everything checked is fine." and show PRODUCTION MODE
~~~
Run `doctor` only after adoption: before it, `doctor` correctly reports the service as unhealthy (HTTP 503).

## Watch it

~~~sh
journalctl -u controller-sidecar -f                                  # everything
journalctl -u controller-sidecar | grep -E "APPLIED|FAILED|REFUSED|DRY RUN|ignored"   # every write decision
journalctl -u controller-sidecar | grep heartbeat                     # one status line every 5 minutes
curl -s localhost:9109/healthz                                  # expect HTTP 200 "ok" once the devices are connected
sudo systemctl restart controller-sidecar                              # restart
sudo controller-sidecar bundle -hours 6                                # one redacted file to send
~~~
Audit files (one JSON line per intent/result, 0600): `/var/lib/controller-sidecar/`.

Lines to know: `PRODUCTION MODE active` (start), `the ports facing this host are known and are never written: ...` (writes are held until this appears), `APPLIED ... verified by read-back` (a write that stuck), `FAILED ...` (a write that did not; it was reverted), `already set, nothing written`.

## The test list (do in this order, tell the log what you saw)

1. Adopt both devices. Port panel shows the AP on the AP's port; the AP panel shows its three radios running, not "not broadcasting".
2. Rename a spare port in UniFi, then back. Expect `APPLIED ... description`, then restored.
3. Toggle PoE on a spare powered port off/on (not the AP's port). Expect `APPLIED poe`.
4. Create VLAN 3901 (a UniFi network with that VLAN id), put a spare port on it, then remove. Expect create, access, restore, delete, each verified.
5. Force a spare port to a speed it supports, then back to auto.
6. AP: create `hpen-test-psk2` (WPA2, one band), check it in Mist, hide, change VLAN, delete.
7. Restart the service in the middle of step 4 and 6; the removal must still restore exactly.
8. Leave it running for an hour; `heartbeat` lines must show no `failed`.

Any `FAILED` or a surprise in the UniFi UI: stop (below) and send me the journal lines.

## Stop and undo

~~~sh
sudo systemctl stop controller-sidecar                       # nothing more is written
sudo controller-sidecar cx-write -recover -ack-write-access -config /etc/controller-sidecar/config.yaml -audit-log /var/lib/controller-sidecar/cx-write-audit.jsonl   # restores any port change still pending
~~~
- Devices in UniFi: **Devices > the persona > Forget**. They are only virtual; forgetting them changes nothing on the real hardware. Forget while the service is still running, then stop it: the controller delivers the forget as a command on the persona's next inform, and a persona forgotten after its service has stopped stays in "deleting" until it informs again (seen 2026-12-09, docs/11). If the controller has dropped the record by the time the service starts again, the persona is answered HTTP 400; after five minutes of such answers without interruption it gives its old adoption key up and shows up for adoption again, with a log line saying so (issue #9; seen once on an isolated 11.1.61, docs/11 2026-12-10). During those five minutes the log and the health page say the controller is unreachable, although it is answering.
- AP: the full pre-write backup is in `ap-write-backup/`; the tool restores what it changed on its own when you delete the settings in UniFi. If a WLAN `hpen-test-*` is left in Mist, delete it in the Mist UI.
- Switch: any VLAN named `hpen-*` and any port you changed can be reset in the switch CLI; nothing outside VLANs 3900-3999 and ports 2-24 was written. The safe way back is the tool's own: stop the service and run the `cx-write -recover` command above, which restores each port from the audit log. Check the result with the switch's own `show running-config interface 1/1/N`; do not type CLI commands from memory.
- If the service was killed without a clean stop and the next start says `HTTP 401`, the switch's REST session limit is full: run `https-server session close all` on the switch.
- The service keeps its files in `/var/lib/controller-sidecar/`: `cx-write-audit.jsonl`, `intent-journal.json`, `*-managed-state.json`, `ap-bssids-*.json`.
- A WLAN you delete in UniFi is **disabled** in Mist, not deleted (reversible; delete leftover `hpen-test-*` ones in the Mist UI).

## Known gaps in this run (so you are not surprised)

- The topology map will not draw a line between the two devices (the port panel shows the join; the map does not). Lab found no field that fixes it.
- Radios of the AP are written on the **real** AP47: do steps 6 and radio changes at a time nobody is on the Wi-Fi.
- Pairings other than your own switch model come from a spec table and are untested.
- `restart sends no config` (the controller only pushes config on a change); the first change you make after a restart is when reconcile starts.

## Sending me what happened

~~~sh
sudo controller-sidecar bundle -hours 6     # writes controller-sidecar-bundle-<time>.txt in the current directory
~~~
It holds the version, `doctor` output, the intent/heartbeat/error lines of the service log, the audit log and the journal, with MAC addresses (all but the first byte) and anything that looks like a password or token masked. Read it, then send it.

## Good to know
- **Client data is sent to your controller by default** (real client MAC addresses and neighbour names, so the AP and switch pages are populated). Opt out with `telemetry.client_insights: false` in the config.
- **A quiet dry run is normal:** if nothing in UniFi differs from the real devices, a dry run logs no `DRY RUN` lines at all; make a small change in UniFi (for example rename a port) to see one.
- **Wi-Fi takeover (`takeover_ssids`):** a network named there is created at the Mist site only after the Mist organisation template stops serving it, and **pausing a taken-over network in UniFi deletes the site Wi-Fi network in Mist; unpausing creates a new one** (new Mist id, same settings). The service logs `still served by the Mist organisation template; waiting for it to be detached` every 30 s until the template lets go. Verified on a lab pair only (2026-12-08): detach to site network took 19 s; PSK, band, VLAN and hide edits applied in 3 to 20 s with read-back.
- **A handed-over network the controller does not list at start is NOT deleted:** the service logs `NOT applying wlan-remove ... at start` and the Mist network stays on air, even though UniFi no longer has it. A delete or pause done in UniFi while the service is running is applied. To remove such a network: create it in UniFi and delete it again, or delete it in Mist.
- `controller-sidecar version` prints the build. Builds from different Go toolchains are not guaranteed to be byte-identical; compare the `SHA256SUMS` of the release you were given, not your own build.
