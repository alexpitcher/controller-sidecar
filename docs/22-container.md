# Running controller-sidecar as a container (Docker Compose)

The container is the primary way to run controller-sidecar; `docs/21-production-runbook.md` covers the systemd alternative. **Status (2026-12-08): the lab tester ran it start to finish, from these docs only, on a real Docker Engine 29.1.3 (Ubuntu `docker.io`, rootful) with Compose 2.40.3: build, `setup` to the end with hidden secrets and the switch's REST version discovery (v10.17), `up -d`, a graceful `docker compose restart`, read-only root and no capabilities (0 errors), the same identity across restart, stop and up, and a host reboot, and the container coming back by itself. It also ran on rootless Podman 4.9.3 with Compose v2.40.3 and v5.8.1. Not yet seen: `healthy`, because the test devices were never adopted (`/healthz` is 503 until they are).**

## Requirements
- **Docker and Compose are yours to install** (on Ubuntu: `sudo apt install docker.io docker-compose-v2`; on other systems follow Docker's own instructions). Every `docker` command below needs `sudo`, or your user in the `docker` group; without one of them the first `docker compose pull` fails with `permission denied ... Docker daemon socket`.
- **Only when you build from source: BuildKit is recommended, not required.** Docker 23+ has it by default; Ubuntu's `docker.io` packages build without the `buildx` plugin and Compose prints a warning (`configured to build using Bake, but buildx isn't installed`) that can be ignored. Without BuildKit `COPY --chmod` is ignored; the service tightens its own state directory to 0700 if that happens.
- Linux host (amd64 or arm64), Docker Engine with **Compose v2 or v5** (`docker compose version`). The file has no `version:` key and uses only keys common to both.
- The host can reach the controller (8080), the switch (443) and Mist's cloud. That is all the read path uses (directed HTTP only, no discovery broadcasts). For writes the service must know which switch port leads back to this host: it looks for the host's MAC and its default gateway's MAC in the switch's MAC table, and on a production or lab-owned switch writes are held until one is found. On a host the switch does not carry (routed from elsewhere), set `personas.switch.uplink_ports` instead. Every run recorded here had the host on the switch's own network; a routed host is untested.

## Why host networking
The service finds the switch port facing its host from the switch's MAC table, and presents the host's address to the controller. A bridge network would hide the host's identity behind NAT. So the service runs with `network_mode: host` (and therefore no `ports:`). `/healthz` and `/metrics` stay on the host's `127.0.0.1:9109`.

## Install
~~~sh
git clone https://github.com/alexpitcher/controller-sidecar && cd controller-sidecar
sudo install -d -m 0700 -o 65532 -g 65532 /etc/controller-sidecar      # uid 65532 = the image's non-root user
# rootless Podman instead: podman unshare chown -R 65532:65532 /etc/controller-sidecar   (verified by the lab tester; `chown 0:0` does NOT work)
# if the directory does not exist, Compose creates it owned by YOU, not uid 65532: create it first as above
docker compose -f deploy/container/compose.yaml pull              # ghcr.io/alexpitcher/controller-sidecar:0.1.0, amd64 or arm64, no login needed
docker compose -f deploy/container/compose.yaml run --rm setup    # same questions as the runbook; writes /etc/controller-sidecar
docker compose -f deploy/container/compose.yaml up -d controller-sidecar
docker compose -f deploy/container/compose.yaml exec controller-sidecar /usr/local/bin/controller-sidecar doctor
~~~
The repository is cloned only for the Compose file; the README has the same file without the `build:` block to copy instead, and with it the commands need no `-f`. `SIDECAR_VERSION` selects the release and defaults to 0.1.0; `sudo` drops exported variables, so with sudo write `sudo SIDECAR_VERSION=0.1.0 docker compose ...` on every command.

### Build from source instead
Replace the `pull` line with a build; everything after it is the same. The image is built from your checkout and tagged with the same name, and `version` prints the `SIDECAR_VERSION` you gave.
~~~sh
SIDECAR_VERSION=0.1.0 docker compose -f deploy/container/compose.yaml build
~~~
Choose **managed dry run** first, then re-run setup for **managed live**, exactly as in the runbook. To use another config directory set `SIDECAR_CONFIG_DIR`.

## Everyday
~~~sh
docker compose -f deploy/container/compose.yaml logs -f controller-sidecar
docker compose -f deploy/container/compose.yaml ps                # "healthy" only after you have adopted both devices in UniFi (until then `compose ps` shows `starting` for about 3.5 minutes and then `unhealthy`, /healthz is 503, and `doctor` reports the service unhealthy: all expected)
docker compose -f deploy/container/compose.yaml restart controller-sidecar   # graceful on Docker (SIGTERM, exit 0); on Podman plain `restart` was killed (exit 137), so there use  stop  and then  up -d
docker compose -f deploy/container/compose.yaml run --rm controller-sidecar bundle -hours 6
~~~
State (adoption, identity seed, audit logs, AP write backups) lives in the named volume `controller-sidecar_state`. **Do not delete it**: it holds the identity seed, so the virtual MACs and the adoption would change.

## Files and settings
- Setup writes three files into the config directory (`/etc/controller-sidecar` by default): `config.yaml`, `aoscx-password` and `mist-token` (plus `unifi-api-key` if you give one), all mode 0600 owned by uid 65532.
- `config.yaml` has a `service:` block that `run` needs: `device_ip`, `ap_ip`, the `ack_*` statements and `managed_cx` / `managed_ap` / `managed_apply`. `setup` writes it; do not hand-write a config.
- Config errors make the container restart in a loop (`restart: unless-stopped`); read `docker compose logs controller-sidecar`. A state volume created with wrong permissions is repaired by the service itself if it owns it; otherwise remove the volume (`docker compose down -v` loses the identity seed, so only before first adoption).
- Typed passwords are hidden by the binary itself; if the terminal cannot hide them, setup stops instead of echoing.

## What the container restricts
Read-only root filesystem, all capabilities dropped, `no-new-privileges`, non-root user, config mounted read-only, no secrets in the image (`.dockerignore` excludes them). The secret files must be mode 0600 and owned by uid 65532; the service refuses group/other-readable secrets.

## Verified so far, and what is still owed
Verified (lab tester, 2026-12-08): on a real Docker Engine 29.1.3 with Compose 2.40.3 (rootful) the whole path above, including setup past the switch login on a switch serving REST v10.17, a graceful restart, identity unchanged across restart, stop and up and a host reboot, and automatic restart after the reboot; on rootless Podman 4.9.3 with Compose v2.40.3 and v5.8.1: config, build, `up -d`, state volume, read-only root, no capabilities, host-networking port learning (only visible in managed mode with `uplink_ports` empty), state-directory tightening and the hidden password prompt in a TTY (not with piped input, which is read silently from the pipe). Compose may warn that it is `configured to build using Bake, but buildx isn't installed`; the build still works.
Published image (2026-12-08): `ghcr.io/alexpitcher/controller-sidecar:0.1.0`, built from the v0.1.0 tag, was pulled without credentials, `version` printed 0.1.0 on amd64 and arm64, and `docker manifest inspect` listed both. Everything in the paragraph above was run with a locally built image, not the published one.
Still owed: the path above repeated with the published image, and `healthy` (needs the devices adopted in UniFi).
