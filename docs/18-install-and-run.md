# Install (10 minutes, no tools needed)

You need a Linux machine (a small VM or Raspberry Pi is fine) that can reach three things: your **UniFi test controller** (not the one that runs your real network), the **Aruba CX switch's** HTTPS address, and the internet (for Mist).

**On the switch, once:** turn on the read-only REST API, for example `https-server rest access-mode read-only` and `https-server vrf mgmt`, and create a read-only user. **In Mist, once:** create an API token (Organization > Settings > API Tokens).

1. Download `controller-sidecar-linux-amd64` (or `-arm64`) and `SHA256SUMS` from the Releases page. Check it: `sha256sum -c SHA256SUMS --ignore-missing`.
2. Run the installer and answer the questions:
   ~~~sh
   chmod +x controller-sidecar-linux-amd64
   sudo ./controller-sidecar-linux-amd64 setup
   ~~~
   It asks for the test controller's address, the switch address and read-only login (and shows you the switch's certificate fingerprint to confirm), your Mist token (then lets you pick your site and access point from a list), and whether UniFi may change settings on the real devices. It starts read-only by default. It installs and starts the service.
3. Check everything: `sudo controller-sidecar doctor`. Every failure comes with the fix.
4. In the UniFi test controller open **Devices**. The switch and access point appear as pending: click **Adopt**.

**Changing things from UniFi** is a choice in setup: read-only, managed dry run (logs what it would write, writes nothing), or managed live. Re-run `sudo controller-sidecar setup` to change it. Only test VLANs 3900-3999, port names, PoE, forced speed and (if you said the AP is yours to modify) SSIDs, channel and power are ever written; each write is checked by reading it back and undone if it does not stick.

**Troubleshooting**

| You see | Do this |
|---|---|
| doctor: cannot read the switch | check address, password, REST enabled, certificate pin (re-run setup if the switch certificate was replaced) |
| doctor: cannot read Mist | token expired or wrong region; make a new token and re-run setup |
| UniFi shows an address in `192.0.2.x` or `198.51.100.x` for a device | on purpose: a placeholder, until the real address cannot raise a "Device IP Address Conflict" alarm (issue #3). `doctor` says which case applies. To show the real address, attach the real device's MAC to the persona (`docs/34-device-identity.md`); it follows 15 minutes later |
| doctor: WARN, a persona reports an address reserved for documentation | only with `telemetry.real_address: always`, or after the wait: the configured address itself is a placeholder. Set `service.device_ip` (switch) or `service.ap_ip` (AP) to the real one and restart |
| doctor: access point model not supported | that AP model has no UniFi persona yet; the switch still works without it |
| Devices never appear in UniFi | doctor's controller line; the controller must be reachable on port 8080 from this machine |
| The switch is "larger than any supported persona" | 24 access + 4 uplink ports is the largest verified panel so far |

**When it crashes or misbehaves**, run this and send the file it writes; nothing in it needs editing first:

~~~sh
sudo controller-sidecar bundle            # in a container: docker compose exec -T controller-sidecar /usr/local/bin/controller-sidecar bundle -o - > bundle.txt
~~~

It holds the version, the config as device types and models (no address, name or setting value), `doctor`, the newest crash reports, the log (the decisions, and every line around a panic or fatal error) and the audit logs. Addresses, MAC addresses, host names, serial numbers, SSIDs, client names, passwords, SNMP communities and Wi-Fi passphrases are masked; models, port numbers, versions and certificate fingerprints are not. A crash leaves a report in `/var/lib/controller-sidecar/crash/` that survives the restart, the next start logs `the previous run crashed ... Report: ...`, and `doctor` warns about it. After three identical crashes in a row each start waits (30 s up to 15 min) before signing in to a device again. The files, what is masked and what is not, and the two kinds of panic that do not end the service are described in [docs/22-container.md](22-container.md#when-it-crashes); they are the same without a container.

**Two switches** means two instances, each with its own config, state directory and health port: a second unit with `StateDirectory=controller-sidecar-2` and `-config /etc/controller-sidecar/second.yaml -metrics-addr 127.0.0.1:9110` in its `ExecStart`, checked with `controller-sidecar doctor -config ... -state-dir /var/lib/controller-sidecar-2 -metrics-addr 127.0.0.1:9110` (`bundle` takes the same three flags). A config naming a second switch or access point is refused and says so. See [docs/22-container.md](22-container.md#more-than-one-switch-or-access-point).

The rest of this page is the manual route (building from source, hand-written config) for developers.

---

# Install and run (unattended)

This runs the sidecar as a service on a small Linux host that can reach the **isolated test controller**, the CX's REST interface and the Mist cloud. It reports the real switch and AP to that controller as adopted UniFi devices. It does **not** adopt to the production controller: that needs the maintainer's explicit approval of that exact step (`controller.production_controller_allowed` stays false and `production_hosts` lists the production address so it can never be informed).

## What you need
- A Linux host with systemd, Go 1.24+ to build (or a built `controller-sidecar` binary), network access to the controller's inform port, the CX REST address and `api.*.mist.com`.
- A **local** config (never committed): copy `config.lab.example.yaml`, set `controller.inform_url` (an IP, not a name), `controller.production_hosts`, `sources.aoscx` (`base_url`, `username`, `credential_ref`, `pinned_cert_sha256` for the CX's self-signed certificate) and `sources.mist` (`site_id`, `ap_mac`, `switch_mac`, token file). Credentials are read from files named in the config (mode 0600, owned by the service user: the sidecar rejects anything readable by group or other).
- The acknowledgements: `-ack-isolated-controller` and `-ack-read-only-access`. `-ack-unadopted-model-code` is no longer needed (still accepted): a model code the controller database lists starts with a warning until the project has adopted it.

## Build, install, start
~~~sh
go build -o controller-sidecar ./cmd/controller-sidecar
sudo install -m 0755 controller-sidecar /usr/local/bin/controller-sidecar
sudo mkdir -p /etc/controller-sidecar /usr/share/controller-sidecar && sudo cp -r mapping /usr/share/controller-sidecar/
sudo useradd --system --no-create-home --shell /usr/sbin/nologin controller-sidecar
sudo install -m 0600 -o controller-sidecar -g controller-sidecar local.yaml /etc/controller-sidecar/config.yaml
sudo cp deploy/controller-sidecar.service /etc/systemd/system/    # edit -device-ip and -ap-ip first (with telemetry.ap_address_from_source, -ap-ip is only a fallback while Mist reports no address)
sudo systemctl daemon-reload && sudo systemctl enable --now controller-sidecar
~~~
Check it before relying on it:
~~~sh
controller-sidecar preflight -config /etc/controller-sidecar/config.yaml -ack-isolated-controller
journalctl -u controller-sidecar -f            # CONNECTED, polling, "client insight ON"
curl -s localhost:9109/healthz           # ok only while devices are CONNECTED and sources are fresh
~~~

## What it does on its own
- Sources come from the config; the identity seed (`/var/lib/controller-sidecar/identity.seed`) is created on first start so the virtual MACs never change; adoption survives restarts (state under `/var/lib/controller-sidecar/adoption`).
- You adopt the two pending devices once in the controller's UI. It then reports the switch's real ports, PoE, MAC table, LLDP neighbours, uptime and the AP's radios and clients (client insight is on; opt out with `telemetry.client_insights: false`).
- A controller outage shows as UNREACHABLE and recovers on its own; a source outage shows as unknown, never as zero.

## The address each device shows in UniFi

- The access point shows `service.ap_ip` / `-ap-ip`. With `telemetry.ap_address_from_source: true` it shows the address Mist reports and follows it, and the configured one only while Mist reports none. That is off by default: on a controller that also sees the real access point as a client, a persona showing its real address raised a "Device IP Address Conflict" alarm (issue #3).
- **Known defect (docs/11, 2026-12-09, not fixed):** on a controller that also sees the real access point as a client of its network, the persona reporting the access point's own address raises a high-severity "Device IP Address Conflict" alarm about two minutes after start. Seen on the home bed; not seen on the isolated lab controller, which has no client record for the real access point. The resolution is tracked in issue #3.
- Known behaviour: for about 10 seconds after every start the access point shows the fallback address, because the first inform is sent before Mist's first answer. Seen on UniFi Network 11.1.61 (docs/11, 2026-12-09): the controller took the change without an event or re-adoption.
- The switch shows `service.device_ip` / `-device-ip`; it is not read from the switch.
- `doctor` prints the address each one reports. It asks the running service where the address comes from and whether it is a documentation address (`sidecar_persona_address` on its `/metrics` page, which carries no address), so an address given on the service's command line is judged too, though doctor cannot print its value; when the service does not answer it judges the config and says so, and when neither holds the address it says it could not be checked.

## What it does not do
No firmware, reboot or reset on anything. Writes to the CX and Mist exist only as the explicit, allowlisted tools (`cx-write`, `ap-write`, and `lab -cx-writes`); the service never writes.

## Look at the real data
`controller-sidecar clients -summary`, `switch-config`, `wlan-plan` and `probe-shape` (all read-only) show what the sources report.

## UniFi-managed lab-owned AP (owner-pinned only)

Add to the LOCAL config (never committed) the AP the maintainer declared lab-owned: `lab_owned: {ap_mac: "<the AP's MAC>"}`; it must equal `sources.mist.ap_mac`. Then add `-ap-managed -ack-write-access` to the `run` command line for a dry run (changes made in UniFi are logged as what would be written), and `-ap-managed-apply` to write them to the AP. Audit: `<state-dir>/ap-managed-audit.jsonl`; device backups: `<state-dir>/ap-managed-backup/`. The mode is refused without the pin.

**Switch managed mode.** Add `-cx-managed -ack-write-access` to the `run` command line for a dry run, and `-cx-managed-apply` to write. What it carries from UniFi to the real CX: port names (`switch.port.N.name`), PoE (`switch.port.N.poe`), forced speed/duplex (100 or 1000, autoneg off) and test VLANs 3900-3999 with their port membership (access or tagged). The rules come from `mapping/controller-intents.yaml`; a restore after a removed setting uses the values read before the first change. Never written: uplinks and LAG members, any VLAN outside 3900-3999. Audit: `<state-dir>/cx-managed-audit.jsonl`; persisted state: `<state-dir>/adoption/vlan-managed-state.json` (0600). The AP and switch modes are independent; use both for the full product.

**WLANs the AP mode carries:** open, WPA2-PSK, WPA2/WPA3-PSK and WPA3-PSK with VLAN and bands; later edits to VLAN, bands, passphrase, hide and enable; channel, custom power and band off (and `auto` clears the override). Anything else is logged as ignored; a secured WLAN is never published open. Passphrases are held in memory only.
