# controller-sidecar

[![Release](https://img.shields.io/github/v/release/alexpitcher/controller-sidecar)](https://github.com/alexpitcher/controller-sidecar/releases/latest)
[![CI](https://github.com/alexpitcher/controller-sidecar/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/alexpitcher/controller-sidecar/actions/workflows/ci.yml)
[![Licence: MIT](https://img.shields.io/github/license/alexpitcher/controller-sidecar)](LICENSE)

Show an **Aruba CX switch** and **Juniper Mist access points** in your **UniFi Network** controller as adopted UniFi devices, with their real ports, PoE, radios and clients. Nothing is flashed or installed on the devices, and no user traffic passes through it.

controller-sidecar is one small container. It reads each device through its vendor's own API and speaks the UniFi inform protocol to your controller as a virtual UniFi switch and access point. Optionally, changes you make in the UniFi UI are written back to the real device, inside a narrow, audited scope.

> [!WARNING]
> **Experimental.** It runs unattended against real hardware in the author's lab and home, but it is not a supported product. It adds two devices to your controller: do not point it at a controller you cannot afford to disturb. See [what is proven](#what-is-proven).

## Features

- **Adoption.** A switch and an access point appear as pending UniFi devices, adopt, and stay connected through restarts and controller outages.
- **Read.** Ports, link state, speed, PoE, counters, MAC table and LLDP from the switch; radios, channels, clients and Wi-Fi networks from the access point; the topology line between them. UniFi shows a Wi-Fi network and its clients only if a network of the same name exists on the UniFi controller.
- **Write from UniFi (optional, off by default).** Port name, PoE, speed, admin state and VLANs on the switch; radio channel, power, width, Wi-Fi networks, LED and client block on the access point. Every write is dry-run first, audited, read back and reversible.
- **Either device on its own.** A switch, an access point, or both.
- **Observable.** `/healthz` and `/metrics` on loopback, structured logs, a `doctor` command that names the fix for each failure.

## What it looks like

A real UniFi Network 10.6.109 controller with controller-sidecar 0.3.0 connected to it. The switch and the access point behind it are the project's **synthetic test fixtures**, not live devices, and every address is an example.

![UniFi device list with both devices online](docs/images/devices.png)
*Both devices adopted and online. UniFi shows an Aruba CX switch as an EAV XG 24 PoE and a Mist access point as an E7.*

![Switch panel with port diagram and connected clients](docs/images/switch-ports.png)
*The switch's ports, link speeds, uplink and the clients on each port.*

![Access point panel with its three radios](docs/images/access-point.png)
*The access point's radios, channels and uptime. It says no Wi-Fi is broadcast because this empty controller has no Wi-Fi network.*

![Topology with four wired clients below the switch](docs/images/topology.png)
*The switch and its clients in the topology view. The two devices aren't linked because the example has no gateway.*

[screenshots.yml](.github/workflows/screenshots.yml) takes these from a throwaway controller container.

## Requirements

| | |
|---|---|
| Host | Linux, amd64 or arm64, with Docker Engine and Compose v2 or v5. Host networking is required, so Docker Desktop on macOS or Windows will not work. |
| Controller | UniFi Network, reachable on port 8080. 11.1.61 is the verified version. |
| Switch (optional) | Aruba CX with the REST API enabled, serving REST v10.17 or v10.18, and a user for the service. Proven on a 6300M. |
| Access point (optional) | A Juniper Mist AP, a Mist API token, and the AP's MAC address. |

Other models and versions: [support matrix](docs/24-support-matrix.md).

**New in 0.3.0:** Aruba 2530 and 5400R switches, the HP 1910 and HPE 1820-8G, readers for Juniper EX switches, Aruba Central (with its streaming API), ArubaOS 8 controllers and Nokia Beacons, and an experimental hypervisor persona. Some of it has run on real hardware and some has not: the [changelog](CHANGELOG.md) says which.

## Quick start

**1. Save this as `compose.yaml`** in an empty directory and fill in the `environment:` block.

```yaml
name: controller-sidecar

services:
  controller-sidecar:
    image: ghcr.io/alexpitcher/controller-sidecar:0.3.0
    network_mode: host          # required, see below
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    tmpfs: ["/tmp"]
    environment:
      SIDECAR_CONTROLLER: "192.0.2.10"        # your UniFi controller
      SIDECAR_CONTROLLER_KIND: ""             # "production" = the controller running your real network; "isolated" = a separate test controller
      SIDECAR_WRITE_MODE: "read-only"         # or "dry-run", or "live"
      # The Aruba CX switch (delete these four lines to show only an access point):
      SIDECAR_SWITCH_HOST: "192.0.2.20"
      SIDECAR_SWITCH_USER: "monitor"
      SIDECAR_SWITCH_PASSWORD: ""
      SIDECAR_SWITCH_CERT_SHA256: ""          # leave empty for the first start, see below
      # A Mist access point (optional; uncomment to add one, or to show it on its own):
      # SIDECAR_MIST_HOST: "api.mist.com"     # your Mist cloud, e.g. api.eu.mist.com
      # SIDECAR_MIST_TOKEN: ""
      # SIDECAR_MIST_AP_MAC: ""
    volumes:
      - state:/var/lib/controller-sidecar     # identity, adoption, audit logs: keep it
    healthcheck:
      test: ["CMD", "/usr/local/bin/controller-sidecar", "healthcheck"]
      interval: 60s
      timeout: 10s
      retries: 3
      start_period: 90s

volumes:
  state:
```

`SIDECAR_CONTROLLER_KIND` has no default. If you have one controller and it runs your network, it is `production`; `isolated` is for a separate test controller. With `SIDECAR_WRITE_MODE: "read-only"` nothing is written to your devices either way.

**2. Start it and read the log.**

```sh
sudo docker compose up -d
sudo docker compose logs controller-sidecar
```

**3. Trust the switch's certificate** (skip this without a switch). The first start stops on purpose: the log shows the certificate the switch presented and its SHA-256 fingerprint. [Check it against the switch](docs/22-container.md#install), paste it into `SIDECAR_SWITCH_CERT_SHA256`, and run `sudo docker compose up -d` again.

**4. Adopt the devices.** In UniFi Network, open **Devices**: the switch and the access point appear as pending. Click **Adopt** on each.

**5. Check it.**

```sh
sudo docker compose exec controller-sidecar /usr/local/bin/controller-sidecar doctor
```

Keep the `state` volume: it holds the identity of the two virtual devices, and deleting it means adopting them again.

**When it crashes or misbehaves**, send the output of one command; it masks addresses, MAC addresses, names, serial numbers, SSIDs and secrets, and includes the crash report that survived the restart ([what it holds](docs/22-container.md#when-it-crashes)):

```sh
sudo docker compose exec -T controller-sidecar /usr/local/bin/controller-sidecar bundle -o - > bundle.txt
```

One instance serves one switch and one access point; [two switches are two instances](docs/22-container.md#more-than-one-switch-or-access-point).

Every setting, secrets from files, building from source and troubleshooting: [docs/22-container](docs/22-container.md). Without Docker: download the binary from the [latest release](https://github.com/alexpitcher/controller-sidecar/releases/latest) and run `sudo ./controller-sidecar-linux-amd64 setup` ([docs/18](docs/18-install-and-run.md)).

## Addresses, and the gateway's port in the topology

UniFi can hold one record for each of your devices or two. With two (your device as a client, and its stand-in as a device), a stand-in that showed the device's real address would make UniFi raise a "Device IP Address Conflict" alarm, and the topology cannot name the gateway's port on the switch's uplink (it reads `undefined`). So:

- **A new install** of a Mist access point or an Aruba CX switch presents the device's own MAC to UniFi, inside the management protocol only. UniFi then holds one record, shows the real address about 15 minutes after adoption (a placeholder in `192.0.2.x` or `198.51.100.x` until then), and names the gateway's port.
- **An install made before 0.3.0, and any other device type,** keeps a virtual MAC and shows a placeholder address for good; the topology shows `undefined` for the gateway's port. Moving an existing install over means forgetting and re-adopting each device in UniFi: [the steps](docs/34-device-identity.md#migrating-an-existing-install-to-the-devices-own-mac).
- `controller-sidecar doctor` says which of the two each device has, and why.

## A hypervisor and its virtual machines

Experimental, off by default. Virtual machines behind a hypervisor normally show in UniFi as separate clients on one port. With a `personas.hypervisors` entry naming the switch port (or, on an Aruba CX, the link aggregation group) the hypervisor is on, the service adds one more UniFi device that stands for the hypervisor, and the clients learned there are shown below it; with `host_mac` the host is that device. It reads nothing from the hypervisor and writes nothing anywhere. It has run on one production network (a Proxmox host on an Aruba CX) and on virtual switches; the topology page itself has not been looked at. [How to use it](docs/36-hypervisor-topology.md#how-to-use-it).

## How it stays safe

- **Read-only by default.** Devices are queried with GET only, enforced by a transport allowlist. Writes need an explicit write mode and pass through one guard.
- **A narrow write scope.** Never the uplink or the management path, LAG ports, firmware, reboot, reset or routing. Details: [production runbook](docs/21-production-runbook.md).
- **Nothing spoofed on the wire.** No synthetic LLDP, and no frame is ever sent with one of your devices' MAC addresses. Where a stand-in presents its device's own MAC, it does so inside its management messages to UniFi and nowhere else.
- **Certificates are always checked.** The switch is trusted by a fingerprint you confirm; checking is never switched off.
- **Hardened container.** Non-root, read-only root filesystem, all capabilities dropped, no secrets in the image.

## What is proven

| | |
|---|---|
| Lab, release 0.2.0-alpha.1, read-only | Aruba CX (REST v10.17), Mist AP45, isolated UniFi Network 11.1.61: settings from the environment, the fingerprint step, both devices adopted and healthy, same identity after a restart, an access point on its own. |
| Home network, same pre-release | systemd with a config file, production mode, an Aruba CX 6300M (REST v10.18) and a Mist AP47. |
| Not yet run | Production mode and the write modes from an environment-configured container. The published image has been pulled and started, not run against devices. |

Known issues are in the [issue tracker](https://github.com/alexpitcher/controller-sidecar/issues). Every hardware run is recorded with its command and commit in the [evidence log](docs/11-evidence-log.md); see also [what is verified](docs/19-verification-debt.md) and [what is not real yet](docs/22b-production-readiness.md).

## Documentation

The [documentation index](docs/README.md) lists everything. The most used:

- [Container install and all settings](docs/22-container.md)
- [Support matrix](docs/24-support-matrix.md)
- [Running against a real network](docs/21-production-runbook.md)
- [Architecture](docs/04-architecture.md) and [adding a vendor](docs/25-adding-a-connector.md)

## Contributing

Bug reports, hardware reports and pull requests are welcome: see [CONTRIBUTING.md](CONTRIBUTING.md). Security problems go through [SECURITY.md](SECURITY.md). [AGENTS.md](AGENTS.md) is the guide to the code.

```sh
make ci        # gofmt, vet, race tests, identifier/secret scan; needs Go 1.24 or newer
```

## Licence

MIT. See [LICENSE](LICENSE).
