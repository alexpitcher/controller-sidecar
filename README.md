# controller-sidecar

Make non-UniFi network gear show up as **adopted UniFi devices**, without touching its firmware and without sending user traffic anywhere.

controller-sidecar is a small container (a single static Go binary) that runs on a Linux host. It reads a switch or access point through the vendor's own API, speaks the UniFi inform protocol to your UniFi Network controller as if it were a UniFi device, and reports the real device's ports, PoE, radios, clients and health. In the other direction it can turn changes you make in the UniFi UI into writes on the real device, with a dry run, a read-back check, a revert and an audit log for every write.

Today it supports an **HPE Aruba CX 6300M switch** (AOS-CX REST) and **Juniper Mist access points** (Mist cloud API). The vendor code sits behind connector contracts, so another vendor is a new connector, not a rewrite ([docs/23](docs/23-connector-architecture.md), [docs/25](docs/25-adding-a-connector.md)). Only those two have been proven.

> **Status: experimental.** It runs unattended against real hardware and real UniFi Network controllers in the author's lab: both personas were adopted on 10.6.109 and 11.1.61, and 11.1.61 is the only version `doctor` reports as verified ([docs/24](docs/24-support-matrix.md)). It is not a supported product. Read [what is verified](docs/19-verification-debt.md) and [what is not real yet](docs/22-production-readiness.md) before you rely on it, and **do not point it at a controller you cannot afford to disturb**.

## What works

- **Adoption.** A switch persona and an AP persona adopt, stay connected through restarts and controller outages, and can be forgotten and re-adopted.
- **Read.** Port layout, link state, speed, PoE, counters, MAC table and LLDP neighbours from the switch; radios, channels, clients (with signal, band, hostname and IP) and WLANs from the AP. The controller UI shows them as a native UniFi switch and AP, including the topology line between them.
- **Write from UniFi (optional, off by default).** Port name, PoE, speed, admin state, VLAN access and trunks on the switch; radio channel, power, width and enable/disable, Wi-Fi networks, LED, locate and client block on the AP. Writes are limited to an explicit scope, dry-run first, verified by read-back, reversible, and refused if they cannot be audited. Drift between UniFi and the device is logged, never silently overwritten.
- **Persona selection.** The AP persona is chosen from your real AP model by a table ([docs/24](docs/24-support-matrix.md)) that never pairs an AP with a newer Wi-Fi generation or a radio it lacks. Persona facts carry their provenance ([docs/27](docs/27-persona-facts.md)).
- **Observability.** `/metrics` and `/healthz` on loopback, structured logs, an append-only audit log.

## Run it (Docker Compose)

controller-sidecar ships as a container: one static binary on a distroless, non-root, read-only image, published for amd64 and arm64 at `ghcr.io/alexpitcher/controller-sidecar`. It needs a Linux host with Docker Engine and Compose v2 or v5 that can reach the controller (8080) and whichever of the switch (HTTPS, 443) and Mist's cloud you use. Reading needs no more than that. For writes, the service must also know which switch port leads back to its host: it learns that from the switch's MAC table when the host is on a network the switch carries, and otherwise you name the port in `SIDECAR_UPLINK_PORTS`. Only a host on the switch's own network has been tested.

You can show a switch, an access point, or both. **Before you start**, on the switch (if you have one) and the controller:

- The switch's REST API is enabled on the VRF the host reaches (`https-server vrf mgmt`, or yours), and it serves REST v10.17 or v10.18 (open `https://<switch>/rest` to see); other versions are refused.
- A switch user exists for the service. The example uses one named `monitor`: create it, or put your own user's name in. Read-only rights are enough until you choose a write mode.
- Decide which controller this is. Most homes have one controller and it runs the real network: that is `production`. `isolated` is for a separate test controller. The two differ in what may be written, not in what is shown; with `SIDECAR_WRITE_MODE: "read-only"` neither writes anything to your devices. Either way two new devices appear in that controller, so read the status note above first.

Save this as `compose.yaml`, fill in the `environment:` block, and run `docker compose up -d`. There is nothing to prepare on the host and no config file.

```yaml
name: controller-sidecar

services:
  controller-sidecar:
    image: ghcr.io/alexpitcher/controller-sidecar:0.2.0-alpha.1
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

```sh
sudo docker compose up -d
sudo docker compose logs controller-sidecar      # first start: prints the switch's certificate fingerprint
```

**With a switch, the first start stops on purpose.** With `SIDECAR_SWITCH_CERT_SHA256` empty the service trusts nothing: the log shows the certificate the switch presented and its SHA-256 fingerprint. Compare it with the switch's own certificate, seen some other way than through this host if you can (the switch's web interface shows its certificate; `openssl s_client -connect <switch>:443 </dev/null 2>/dev/null | openssl x509 -noout -fingerprint -sha256` prints the same value from any machine). Paste it into the Compose file and run `docker compose up -d` again. Which switch CLI command prints this fingerprint has not been checked. Then:

```sh
sudo docker compose exec controller-sidecar /usr/local/bin/controller-sidecar doctor
```

All variables, secrets from files (`SIDECAR_SWITCH_PASSWORD_FILE`, `SIDECAR_MIST_TOKEN_FILE`) and building from source are in [docs/22-container](docs/22-container.md).

The new devices appear as pending in the controller's Devices page; adopt them. Things to know before you run it:

- **Host networking is required.** The service learns which switch port faces its host by looking for the host's own MAC and its gateway's MAC in the switch's MAC table, and presents the host's own address to the controller; a bridge network would hide both behind NAT. So the container has no `ports:`, and `/healthz` and `/metrics` listen on the host's `127.0.0.1:9109`.
- **Keep the `state` volume.** It holds the identity seed, adoption state, audit logs and AP write backups. Delete it and the virtual MACs, and the adoption, change. It also holds a copy of the settings, including the secrets, rebuilt from the environment at every start.
- **Hardened by default.** Read-only root filesystem, all capabilities dropped, `no-new-privileges`, non-root user, no secrets in the image.
- **What has been run.** With a config file written by the interactive `setup` (still supported, [docs/22-container](docs/22-container.md)): a local build, `up -d`, graceful restart, identical identity across restart and host reboot, and automatic restart, on Docker Engine 29.1.3 with Compose 2.40.3. Environment configuration and an access point without a switch are new in 0.2.0-alpha.1: both are covered by tests (the AP alone adopts against the test controller used by the test suite) and the fingerprint step has been run in the image, but neither has yet been run against a real switch, Mist or UniFi controller. A `healthy` status has not been observed yet, because the test devices were never adopted (`/healthz` stays 503 until they are).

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

In a container, `SIDECAR_*` environment variables ([docs/22-container](docs/22-container.md)). Without one, the `setup` command asks the same questions and writes a config file; `config.example.yaml` (production-style) and `config.lab.example.yaml` (isolated test controller) are annotated examples of it. Either way secrets end up in `0600` files that the config only names.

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
