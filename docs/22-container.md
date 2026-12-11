# Running controller-sidecar as a container (Docker Compose)

The container is the primary way to run controller-sidecar; `docs/21-production-runbook.md` covers the systemd alternative. **Status (2026-12-08): the lab tester ran it start to finish, from these docs only, on a real Docker Engine 29.1.3 (Ubuntu `docker.io`, rootful) with Compose 2.40.3: build, `setup` to the end with hidden secrets and the switch's REST version discovery (v10.17), `up -d`, a graceful `docker compose restart`, read-only root and no capabilities (0 errors), the same identity across restart, stop and up, and a host reboot, and the container coming back by itself. It also ran on rootless Podman 4.9.3 with Compose v2.40.3 and v5.8.1. Not yet seen: `healthy`, because the test devices were never adopted (`/healthz` is 503 until they are).**

## Requirements
- **On the switch:** the REST API enabled on the VRF this host reaches (`https-server vrf mgmt`, or yours), serving REST v10.17 or v10.18 (`https://<switch>/rest` lists them; other versions are refused), and a user for the service (the examples call it `monitor`; it is not a built-in account).
- **Docker and Compose are yours to install** (on Ubuntu: `sudo apt install docker.io docker-compose-v2`; on other systems follow Docker's own instructions). Every `docker` command below needs `sudo`, or your user in the `docker` group; without one of them the first `docker compose up` fails with `permission denied ... Docker daemon socket`.
- **Only when you build from source: BuildKit is recommended, not required.** Docker 23+ has it by default; Ubuntu's `docker.io` packages build without the `buildx` plugin and Compose prints a warning (`configured to build using Bake, but buildx isn't installed`) that can be ignored. Without BuildKit `COPY --chmod` is ignored; the service tightens its own state directory to 0700 if that happens.
- Linux host (amd64 or arm64), Docker Engine with **Compose v2 or v5** (`docker compose version`). The file has no `version:` key and uses only keys common to both.
- The host can reach the controller (8080), the switch (443) and Mist's cloud. That is all the read path uses (directed HTTP only, no discovery broadcasts). For writes the service must know which switch port leads back to this host: it looks for the host's MAC and its default gateway's MAC in the switch's MAC table, and on a production or lab-owned switch writes are held until one is found. On a host the switch does not carry (routed from elsewhere), set `SIDECAR_UPLINK_PORTS` instead. Every run recorded here had the host on the switch's own network; a routed host is untested.

## Why host networking
The service finds the switch port facing its host from the switch's MAC table, and presents the host's address to the controller. A bridge network would hide the host's identity behind NAT. So the service runs with `network_mode: host` (and therefore no `ports:`). `/healthz` and `/metrics` stay on the host's `127.0.0.1:9109`.

## Install
Copy the `compose.yaml` from the README into an empty directory, fill in its `environment:` block and start it. Nothing is prepared on the host and there is no config file to write.
~~~sh
docker compose up -d
docker compose logs controller-sidecar      # first start: the switch's certificate fingerprint
docker compose stop                          # it retries every few seconds until the fingerprint is set
# check the fingerprint against the switch (below), set SIDECAR_SWITCH_CERT_SHA256, then:
docker compose up -d
docker compose exec controller-sidecar /usr/local/bin/controller-sidecar doctor
~~~
Start with `SIDECAR_WRITE_MODE=read-only`, then `dry-run`, then `live`, as in the runbook.

Then, in UniFi Network, open **Devices** and click **Adopt** on the switch and the access point, which appear as pending.

**Checking the fingerprint.** AOS-CX has no command that prints it (checked on FL.10.17: `show https-server` does not). Two ways that were compared on a real switch and gave the value the container printed:
~~~sh
# on the switch: show crypto pki certificate local-cert pem      (paste the PEM into the command below)
openssl x509 -noout -fingerprint -sha256
# or from any machine that reaches the switch:
openssl s_client -connect <switch>:443 </dev/null 2>/dev/null | openssl x509 -noout -fingerprint -sha256
~~~
`openssl` prints it in capitals with colons and the container without; both forms are accepted in `SIDECAR_SWITCH_CERT_SHA256`. The first way does not depend on the network path between this host and the switch.

## Settings
The service reads these at every start, discovers the rest (the switch's REST version; the access point's Mist site, model and address) and refuses to start, naming every problem at once, if something is missing or wrong. If only a lookup fails (the switch or Mist does not answer) and the settings are the same as at the last successful start, it starts on what it found then. A refused start shows in `docker compose logs`; with `restart: unless-stopped` the container retries.

| Variable | Needed | Meaning |
|---|---|---|
| `SIDECAR_CONTROLLER` | yes | Address of the UniFi controller. Setting it is what selects environment configuration. |
| `SIDECAR_CONTROLLER_KIND` | yes | `production`: the controller that runs your real network, which is what most homes have (the production write scope applies; nothing is written in `read-only`). `isolated`: a separate test controller. There is no default; the service never guesses. |
| `SIDECAR_PRODUCTION_CONTROLLERS` | no | With `isolated`: address(es) of your real controller, comma separated, which the service then refuses to ever inform. |
| `SIDECAR_SWITCH_HOST` | for a switch | Address of the Aruba CX switch. Leave every `SIDECAR_SWITCH_*` variable out to show only an access point: no switch device appears in UniFi and the AP reports no wired uplink. At least one of a switch and an access point is needed. |
| `SIDECAR_SWITCH_USER` | no | Default `monitor`. A write mode needs a user that may write. |
| `SIDECAR_SWITCH_PASSWORD` or `SIDECAR_SWITCH_PASSWORD_FILE` | with a switch | The password, or a file whose first line is the password. |
| `SIDECAR_SWITCH_CERT_SHA256` | with a switch, after the first start | SHA-256 fingerprint of the switch's certificate. Empty: the service fetches the certificate, prints its subject and fingerprint, and stops. Certificate checking is never switched off. |
| `SIDECAR_SWITCH_IP` | only if the host is a name | The switch's real IP address. UniFi shows a placeholder instead until that address is safe to show, which with the container's settings today is never (see "Addresses" below). It is not read from the switch. |
| `SIDECAR_SWITCH_API_VERSION` | no | REST version, for example `v10.13`. Default: asked from the switch. |
| `SIDECAR_UPLINK_PORTS` | no | Real ports facing the gateway, for example `1/1/25,1/1/26`: reported as uplinks and never written. Needed for writes when the host is not on a network the switch carries. |
| `SIDECAR_WRITE_MODE` | no | `read-only` (default), `dry-run` (logs what it would write) or `live` (writes to the real devices). Without a switch a write mode needs `SIDECAR_MANAGE_AP=true`. |
| `SIDECAR_IDENTITY` | no | `auto` (default) or `virtual`. With `auto`, a new install of a Mist access point or an Aruba CX switch presents the device's own MAC to UniFi, inside the management protocol only; an install whose devices are already adopted keeps its virtual MACs. `virtual` keeps virtual MACs on a new install too. See "Addresses" below. |
| `SIDECAR_MANAGE_AP` | no | `true`: UniFi may also change the access point (needs `dry-run` or `live`). |
| `SIDECAR_MANAGEMENT_VLANS` | no | Production only: VLAN ids the service never creates, deletes or puts a port on, for example `10,20`. |
| `SIDECAR_MIST_TOKEN` or `SIDECAR_MIST_TOKEN_FILE` | for an AP | Mist API token. Without it no access point is shown. |
| `SIDECAR_MIST_AP_MAC` | with a token | MAC address of the access point. |
| `SIDECAR_MIST_HOST` | no | Your Mist cloud's API host, for example `api.eu.mist.com`. Default `api.mist.com`. Only official Mist hosts are accepted. |
| `SIDECAR_MIST_SITE_ID` | no | The AP's site. Default: every site the token can see is searched. |
| `SIDECAR_MIST_AP_IP` | no | The access point's real IP address. Default: the one Mist reports when the container starts. UniFi shows a placeholder instead, as for the switch (see "Addresses" below). |
| `SIDECAR_UNIFI_API_KEY` or `SIDECAR_UNIFI_API_KEY_FILE`, `SIDECAR_CONTROLLER_CERT_SHA256` | no | Production only: lets the service give the two devices their real hostnames in UniFi. The fingerprint works like the switch's. |

**Secrets.** A value in `environment:` is visible to anyone who can run `docker inspect` on the host, and to anyone who can read the Compose file. To avoid that, use the `_FILE` form with a Compose secret:
~~~yaml
    environment:
      SIDECAR_SWITCH_PASSWORD_FILE: /run/secrets/switch_password
    secrets: [switch_password]
secrets:
  switch_password:
    file: ./switch-password      # mode 0644 or readable by uid 65532
~~~
The service copies the settings and the secrets into `env-config/` inside the `state` volume (mode 0700, files 0600) at every start and deletes what was there before, so removing a variable removes its secret. `doctor` and `bundle` read that copy.

### Build from source instead
Clone the repository and use `deploy/container/compose.yaml`: the same service with a `build:` block, taking its settings from `deploy/container/.env` (git-ignored; start from `env.example`).
~~~sh
cp deploy/container/env.example deploy/container/.env
docker compose -f deploy/container/compose.yaml build
docker compose -f deploy/container/compose.yaml up -d
~~~

### A config file instead of the environment
The interactive `setup` still exists and is what the systemd install uses (it always asks for a switch; an access point on its own is set up through the environment, or by editing the config it writes). In a container: leave `SIDECAR_CONTROLLER` unset, mount a directory owned by uid 65532 at `/etc/controller-sidecar`, and run `docker compose run --rm -it controller-sidecar setup` once with that mount writable. `run` uses `/etc/controller-sidecar/config.yaml` when no `SIDECAR_CONTROLLER` is set; an explicit `-config` wins over both.

## Everyday
~~~sh
docker compose logs -f controller-sidecar
docker compose ps                # "healthy" only after you have adopted both devices in UniFi (until then `compose ps` shows `starting` for about 3.5 minutes and then `unhealthy`, /healthz is 503, and `doctor` reports the service unhealthy: all expected)
docker compose restart controller-sidecar   # graceful on Docker (SIGTERM, exit 0); on Podman plain `restart` was killed (exit 137), so there use  stop  and then  up -d
docker compose exec -T controller-sidecar /usr/local/bin/controller-sidecar bundle -o - > bundle.txt   # the one thing to send when something is wrong: see "When it crashes"
~~~
State (adoption, identity seed, audit logs, AP write backups, the service's own log and its crash reports) lives in the named volume `controller-sidecar_state`. **Do not delete it**: it holds the identity seed, so the virtual MACs and the adoption would change.

## When it does not start
- A settings error makes the container restart in a loop (`restart: unless-stopped`); `docker compose logs controller-sidecar` names the variable.
- The switch or Mist being unreachable at the first start, or the first start after a settings change, is also a refused start, because the REST version and the access point are looked up then; the container retries until they answer. Later starts with unchanged settings do not depend on it.
- A wrong switch password does not restart the container: the service stays up, logs `switch not readable yet (... HTTP 401 ...)` and tries again after 15 s, 30 s, 1 min, then every 2 min for ten minutes; `docker compose ps` shows `starting`. Each try is one failed login on the switch. On the lab switch (no login-attempt limit set) seven failed logins left every REST session free and locked nobody out; a switch with a login-attempt limit has not been tested, so stop the container while you correct the password.
- A missing fingerprint or a wrong setting does restart the container, quickly at first (nine times in 28 s was seen), so the same message repeats in the log.
- A state volume created with wrong permissions is repaired by the service itself if it owns it; otherwise remove the volume (`docker compose down -v` loses the identity seed, so only before first adoption).

## When it crashes
Run this and send the file. Nothing else is needed, and nothing in it has to be edited first:
~~~sh
docker compose exec -T controller-sidecar /usr/local/bin/controller-sidecar bundle -o - > bundle.txt
~~~
If the container is restarting so fast that `exec` finds nothing to run in, use a one-off container on the same volume instead: `docker compose run --rm -T controller-sidecar bundle -o - > bundle.txt`.

What is kept, all in the `state` volume (the only writable place: the root filesystem is read-only):

| Path in the volume | What | Kept |
|---|---|---|
| `crash/crash-<time>-panic.txt` | The service died on a Go panic or a runtime fatal error. The Go runtime writes its output (the message and every goroutine's stack) to a file as the process dies; the next start files it with the version, start time, uptime, device types, persona models and the last 200 log lines. | newest 5 of these three |
| `crash/crash-<time>-fatal.txt` | The service was up and then stopped on an error (the `error:` line in the log). | |
| `crash/crash-<time>-killed.txt` | The service ended without shutting down and without a panic: out of memory, `kill -9`, power loss, a stop that ran out of time. Only the last log lines are known. | |
| `crash/crash-<time>-read-panic.txt`, `-write-panic.txt` | A panic that did not end the service (below). | newest 3 |
| `log/service.log`, `service.log.1` | The service's own log, because a container has no journal. 2 MB, then one older file. | 4 MB at most |
| `log/identifiers.json` | The names, serial numbers and SSIDs the service has read, so that they can be masked. Never part of a bundle; do not send it. | 5000 entries |

`docker compose logs` still shows everything, unmasked, as before; it is not needed for a report.

**What the bundle holds:** version, Go version and platform; the config as types and models only (device types, which settings are set by key name, poll intervals, persona models, the identity and address settings); the names and sizes of the state files; the newest crash reports; `doctor`; the log twice (decisions, warnings and errors only, and every line around a panic or fatal error plus the last 200 lines); the audit logs.

**What is masked:** MAC addresses in every notation (the first byte stays), IPv4 and IPv6 addresses, host names and credentials in URLs, UUIDs (a Mist site), passwords, tokens, SNMP communities, Wi-Fi passphrases, and every host name, serial number, SSID, client name and port label the service read from its devices or found in its config. The log file is masked as it is written. **Not masked:** models and part numbers, port numbers, software versions, certificate fingerprints. The crash reports on disk are masked the same way: a panic's output is written unmasked by the Go runtime as the process dies (`crash/running.stack`) and is masked when the next start files it, so that file exists unmasked only between the crash and the restart. One limit everywhere: a name the service never read (in a panic message about a device it could not reach, say) cannot be recognised; read the bundle before you post it publicly.

**A refused start is not a crash.** When the service does not get as far as running (a configuration error, a second switch, a switch or access point model with no UniFi persona, an identity setting that cannot be met, a device that is unreachable, refuses the sign-in or says it has no access point of that name), it prints the reason as `error: ...`, exits with code 1 and writes no crash report; there is nothing to send, the message says what to correct. The next start logs `the previous start was refused (N in a row): ...`, `doctor` names it once it has happened three times, and `/metrics` carries `sidecar_previous_run{ended="refused"}` and `sidecar_refused_starts_in_a_row`. It counts towards the wait described next, like a crash, because a supervisor repeats it at restart speed.

**A crash loop.** `restart: unless-stopped` starts a crashed service again within seconds, and every start signs in to the switch and the access point. After three runs in a row that ended the same way within ten minutes of starting, a start waits before it touches a device: 30 s, 1 min, 2 min and so on up to 15 min. The log says so, `doctor` reports it, and `/metrics` carries `sidecar_previous_run`, `sidecar_crashes_in_a_row`, `sidecar_start_time_seconds` and `sidecar_crash_reports`. A changed setting, secret file or image starts at once. Why it matters: an ArubaOS-Switch has five REST sessions and a crashed run cannot log out, the Nokia Beacon's behaviour after repeated sign-ins is unknown, and several vendors lock an account after failed ones.

**A panic that does not end the service.** A panic while *reading* a device is a failed poll: logged with its stack as `PANIC CONTAINED`, counted (`sidecar_contained_panics_total`), reported once an hour per device, and tried again with the usual backoff. A panic in a worker that *writes* to a device is never carried on from: that worker stops for the rest of the run (`WRITE WORKER STOPPED`), nothing more is written, `/healthz` turns unhealthy and says why. The change it was making may be incomplete and is not reverted: compare the device with UniFi, then restart the service. That warning outlives the restart: every start logs `WARNING: the <switch|ap> write worker panicked on <time> ...`, `doctor` warns, and `/metrics` carries `sidecar_write_check_pending`, until you have compared the device and run `controller-sidecar doctor -ack-write-check` (in the container: `docker compose exec controller-sidecar /usr/local/bin/controller-sidecar doctor -ack-write-check`). For the switch worker it also goes by itself after a run of ten minutes or more that stops cleanly without a write worker stopping; such a run has compared the switch with UniFi's configuration and logged every difference, which is not proof that nothing was left behind, and the log line that clears the warning says so. For the access point worker only the acknowledgement clears it: nothing compares an access point's radios and Wi-Fi networks with UniFi.

## More than one switch or access point
One instance serves one switch and one access point; a config with a second one is refused at start and says this. For two switches run two instances. Each needs:

- its own config (one names the first switch and the access point, the other the second switch);
- its own state: a second volume (or `-state-dir`). Two instances on one state directory are refused: the second says `another controller-sidecar is running on this state directory`. The state holds the identity seed, so each instance's devices keep their own virtual MACs;
- its own health port: `SIDECAR_METRICS_ADDR=127.0.0.1:9110` (or `-metrics-addr`). The image's `healthcheck`, `doctor` and `bundle` read the same variable, so inside the second container they find the second service. Without it the second instance fails to start with `address already in use`;
- in Compose, its own project name, because this file sets `name: controller-sidecar`: a copy of the compose file in another directory with another `name:`, or `docker compose -p sidecar-2 ...`.

A second service in one compose file, with a config file for a connector the `SIDECAR_*` variables do not cover (they configure AOS-CX and Mist only; an `aos-s`, `hp1910` or `nokia-beacon` device needs a config file, see above):
~~~yaml
  sidecar-2530:
    image: ghcr.io/alexpitcher/controller-sidecar:0.3.0-alpha.1
    network_mode: host
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    tmpfs: ["/tmp"]
    environment:
      SIDECAR_METRICS_ADDR: "127.0.0.1:9110"
    volumes:
      - state-2530:/var/lib/controller-sidecar          # add  state-2530:  under the top-level  volumes:
      - ./config-2530:/etc/controller-sidecar:ro        # config.yaml and its secret files, owned by uid 65532
    healthcheck:
      test: ["CMD", "/usr/local/bin/controller-sidecar", "healthcheck"]
      interval: 60s
      timeout: 10s
      retries: 3
      start_period: 90s
~~~
Send one bundle per instance. What the two do not share: the access point is joined to the switch's port only inside the instance that has both. Two instances on one host have been run by the tests only (two state directories, two ports), not on a deployment.

## What the container restricts
Read-only root filesystem, all capabilities dropped, `no-new-privileges`, non-root user, no secrets in the image (`.dockerignore` excludes them). The only writable paths are the `state` volume and a `/tmp` tmpfs; the service's log file and crash reports are therefore in the volume.

## Verified so far, and what is still owed
Verified with a config file written by `setup`, before environment configuration existed (lab tester, 2026-12-08): on a real Docker Engine 29.1.3 with Compose 2.40.3 (rootful) the whole path above, including setup past the switch login on a switch serving REST v10.17, a graceful restart, identity unchanged across restart, stop and up and a host reboot, and automatic restart after the reboot; on rootless Podman 4.9.3 with Compose v2.40.3 and v5.8.1: config, build, `up -d`, state volume, read-only root, no capabilities, host-networking port learning (only visible in managed mode with `uplink_ports` empty), state-directory tightening and the hidden password prompt in a TTY (not with piped input, which is read silently from the pipe). Compose may warn that it is `configured to build using Bake, but buildx isn't installed`; the build still works.
Published image (2026-12-08): `ghcr.io/alexpitcher/controller-sidecar:0.1.0`, built from the v0.1.0 tag, was pulled without credentials, `version` printed 0.1.0 on amd64 and arm64, and `docker manifest inspect` listed both. Everything in the paragraph above was run with a locally built image, not the published one.
Environment configuration (0.2.0-alpha.1, commit `33d0286`), lab tester 2026-12-09 on Docker 29.1.3 with a lab-owned CX (REST v10.17), an AP45 and the isolated 11.1.61 controller, read-only: the fingerprint refusal (value equal to the switch's own certificate), start with the fingerprint set, the AP found without a site id, both devices adopted and `healthy`, `doctor` without `-config`, `bundle`, the same identity across `restart`, a wrong password (no secret in the log, all REST sessions still free) and an access point with no switch (one AP device, no switch device, adopts, `healthy`). Details and the defects it found are in `docs/11-evidence-log.md`. The fixes made afterwards (stop during the password retry, `bundle -o -`, address masking, secrets removed after refused settings) are covered by tests only.
Still owed: the published image; production mode and the write modes from an environment-configured container; a switch with a login-attempt limit; adoption by clicking in the UI (the lab adopted through the API).

## Addresses

What UniFi shows as a device's address depends on which identity its stand-in has (`doctor` says which, and why):

- **The device's own MAC** (a new install of a Mist access point or an Aruba CX switch): UniFi holds one record for the device. It shows a placeholder address (in `192.0.2.0/24` for the switch, `198.51.100.0/24` for the access point) for the first 15 minutes after adoption, then the real one. The topology names the gateway's port on the switch's uplink.
- **A virtual MAC** (an install whose devices were adopted before 0.3.0, every other device type, or `SIDECAR_IDENTITY=virtual`): UniFi shows the placeholder for good. This is on purpose (issue #3): a controller that also sees the real device as a client treats a stand-in with the same address as a second device on it and raises a high-severity "Device IP Address Conflict" alarm.

An install from before 0.3.0 is never moved by an upgrade: that would forget your devices in UniFi. To move it yourself, forgetting and re-adopting each device: [the steps](34-device-identity.md#migrating-an-existing-install-to-the-devices-own-mac). In the container the switch's own MAC cannot be named by a variable; a new install reads it from the switch.
