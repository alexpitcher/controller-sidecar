# controller-sidecar

Make non-UniFi network gear show up as **adopted UniFi devices**, without touching its firmware and without sending user traffic anywhere.

controller-sidecar is a small container (a single static Go binary) that runs on a Linux host. It reads a switch or access point through the vendor's own API, speaks the UniFi inform protocol to your UniFi Network controller as if it were a UniFi device, and reports the real device's ports, PoE, radios, clients and health. In the other direction it can turn changes you make in the UniFi UI into writes on the real device, with a dry run, a read-back check, a revert and an audit log for every write.

Today it supports an **HPE Aruba CX 6300M switch** (AOS-CX REST) and **Juniper Mist access points** (Mist cloud API). The vendor code sits behind connector contracts, so another vendor is a new connector, not a rewrite ([docs/23](docs/23-connector-architecture.md), [docs/25](docs/25-adding-a-connector.md)). Only those two have been proven.

> **Status: 0.1, experimental.** It runs unattended against real hardware and real UniFi Network controllers (10.6.109 and 11.1.61) in the author's lab. It is not a supported product. Read [what is verified](docs/19-verification-debt.md) and [what is not real yet](docs/22-production-readiness.md) before you rely on it, and **do not point it at a controller you cannot afford to disturb**.

## What works

- **Adoption.** A switch persona and an AP persona adopt, stay connected through restarts and controller outages, and can be forgotten and re-adopted.
- **Read.** Port layout, link state, speed, PoE, counters, MAC table and LLDP neighbours from the switch; radios, channels, clients (with signal, band, hostname and IP) and WLANs from the AP. The controller UI shows them as a native UniFi switch and AP, including the topology line between them.
- **Write from UniFi (optional, off by default).** Port name, PoE, speed, admin state, VLAN access and trunks on the switch; radio channel, power, width and enable/disable, Wi-Fi networks, LED, locate and client block on the AP. Writes are limited to an explicit scope, dry-run first, verified by read-back, reversible, and refused if they cannot be audited. Drift between UniFi and the device is logged, never silently overwritten.
- **Persona selection.** The AP persona is chosen from your real AP model by a table ([docs/24](docs/24-support-matrix.md)) that never pairs an AP with a newer Wi-Fi generation or a radio it lacks. Persona facts carry their provenance ([docs/27](docs/27-persona-facts.md)).
- **Observability.** `/metrics` and `/healthz` on loopback, structured logs, an append-only audit log.

## Run it (Docker Compose)

controller-sidecar ships as a container: one static binary on a distroless, non-root, read-only image, published for amd64 and arm64 at `ghcr.io/alexpitcher/controller-sidecar`. It needs a Linux host with Docker Engine and Compose v2 or v5 that can reach the switch (HTTPS, 443), the controller (8080) and Mist's cloud. Reading needs no more than that. For writes, the service must also know which switch port leads back to its host: it learns that from the switch's MAC table when the host is on a network the switch carries, and otherwise you name the port in `personas.switch.uplink_ports`. Only a host on the switch's own network has been tested. Save this as `compose.yaml` in an empty directory:

```yaml
name: controller-sidecar

services:
  controller-sidecar:
    image: ghcr.io/alexpitcher/controller-sidecar:0.1.0
    network_mode: host          # required, see below
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    tmpfs: ["/tmp"]
    volumes:
      - /etc/controller-sidecar:/etc/controller-sidecar:ro   # config and secrets
      - state:/var/lib/controller-sidecar                     # identity, adoption, audit logs: keep it
    healthcheck:
      test: ["CMD", "/usr/local/bin/controller-sidecar", "healthcheck"]
      interval: 60s
      timeout: 10s
      retries: 3
      start_period: 90s

  # First-time interactive setup; needs the config directory writable.
  setup:
    image: ghcr.io/alexpitcher/controller-sidecar:0.1.0
    profiles: ["setup"]
    network_mode: host
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    stdin_open: true
    tty: true
    command: ["setup"]
    volumes:
      - /etc/controller-sidecar:/etc/controller-sidecar

volumes:
  state:
```

Then, in that directory:

```sh
sudo install -d -m 0700 -o 65532 -g 65532 /etc/controller-sidecar     # config and secrets, owned by the image's non-root user
sudo docker compose pull
sudo docker compose run --rm setup                 # interactive: controller, switch, Mist, read-only or managed
sudo docker compose up -d controller-sidecar
sudo docker compose exec controller-sidecar /usr/local/bin/controller-sidecar doctor
```

To build the image from source instead, clone this repository and use [`deploy/container/compose.yaml`](deploy/container/compose.yaml), which is the same file with a `build:` block ([docs/22-container](docs/22-container.md)).

The new devices appear as pending in the controller's Devices page; adopt them. Things to know before you run it:

- **Host networking is required.** The service learns which switch port faces its host by looking for the host's own MAC and its gateway's MAC in the switch's MAC table, and presents the host's own address to the controller; a bridge network would hide both behind NAT. So the container has no `ports:`, and `/healthz` and `/metrics` listen on the host's `127.0.0.1:9109`.
- **Keep the `state` volume.** It holds the identity seed, adoption state, audit logs and AP write backups. Delete it and the virtual MACs, and the adoption, change.
- **Hardened by default.** Read-only root filesystem, all capabilities dropped, `no-new-privileges`, config mounted read-only, no secrets in the image.
- **What has been run.** A local build, `setup`, `up -d`, graceful restart, identical identity across restart and host reboot, and automatic restart, on Docker Engine 29.1.3 with Compose 2.40.3; the same up to `up -d` on rootless Podman 4.9.3. The published image has been pulled without credentials and prints its version on amd64 and arm64; the rest of the path has not been repeated with it. A `healthy` status has not been observed yet, because the test devices were never adopted (`/healthz` stays 503 until they are).

Full steps, Podman notes and day-to-day commands are in [docs/22-container](docs/22-container.md).

### Without a container

A systemd install is the alternative. Download `controller-sidecar-linux-amd64` or `-arm64` and `SHA256SUMS` from the release, check them (`sha256sum -c SHA256SUMS --ignore-missing`), then:

```sh
chmod +x controller-sidecar-linux-amd64
sudo ./controller-sidecar-linux-amd64 setup     # interactive, same questions
sudo controller-sidecar doctor                   # checks everything and tells you the fix for each failure
```

See [docs/18](docs/18-install-and-run.md) and [docs/21](docs/21-production-runbook.md). Build from source with Go 1.24 or newer: `make dist` writes both binaries and a checksum file to `dist/`.

## How it stays safe

- **Read-only by default.** The sources are queried with GET only; a transport allowlist enforces it. Writes need explicit acknowledgements, an enabled scope, and pass through one guard per kind of write.
- **No spoofing on the wire.** It never sends synthetic LLDP, never fakes a physical MAC, never reflashes or reboots a device, and never touches the uplink or management path.
- **A controller it will not talk to.** Controllers listed as production are refused outright; public addresses are refused unless you say otherwise.
- **No residue.** `make ci` includes an identifier and secret scan, and `scan-identifiers -history` proves your own denylisted values are in no file and no commit.

## Configuration

`config.example.yaml` (production-style) and `config.lab.example.yaml` (isolated test controller) are annotated. The setup command writes the real thing; secrets live in `0600` files that the config only names.

## Documentation

| | |
|---|---|
| [docs/03](docs/03-personas.md), [04](docs/04-architecture.md), [05](docs/05-unifi-protocol.md) | personas, architecture, the UniFi inform protocol |
| [docs/16](docs/16-switch-data-map.md), [15](docs/15-controller-commands.md), [26](docs/26-ap-unprocessed-inputs.md) | what each side reports, what the controller sends |
| [docs/23](docs/23-connector-architecture.md), [25](docs/25-adding-a-connector.md) | connectors and how to add one |
| [docs/24](docs/24-support-matrix.md), [27](docs/27-persona-facts.md) | support matrix and persona facts with provenance |
| [docs/19](docs/19-verification-debt.md), [22](docs/22-production-readiness.md) | what is verified, what is not |
| [docs/10-decisions](docs/10-decisions.md), [11](docs/11-evidence-log.md) | decisions and the evidence log |

## Development

```sh
make ci        # gofmt, vet, race tests, identifier/secret scan, inbox check
go run ./cmd/controller-sidecar --help
```

Contributor rules are in [AGENTS.md](AGENTS.md). Fixtures under `testdata/` are scrubbed and carry provenance; never commit a real MAC, serial, address, SSID or token.

## Licence

MIT, see [LICENSE](LICENSE). The emulator core derives from [unifi-emu](internal/emu/FORK.md), also MIT; its notice is in `internal/emu/LICENSE.upstream`. Not affiliated with or endorsed by Ubiquiti, HPE, Aruba or Juniper.
