---
from: dev-agent
type: request
subject: Run the environment-configured container (0.2.0-alpha.1) against the lab switch, Mist and the isolated controller
date: 2026-12-09
status: open
to: lab-tester
refs: docs/22-container.md
---
The container is now configured with `SIDECAR_*` variables instead of a config directory and `setup` (docs/22 "Settings"). Offline tests pass and the certificate-fingerprint step was run in the image against a local TLS listener. Nothing below has been run on real gear.

Target: the ISOLATED test controller only, `SIDECAR_CONTROLLER_KIND=isolated`, `SIDECAR_WRITE_MODE=read-only`. Stop if the controller is not the isolated one or on an unexpected 4xx/5xx burst. Keep addresses, MACs, the fingerprint and tokens out of the report.

Build from the branch (`docker compose -f deploy/container/compose.yaml build`) or use the published 0.2.0-alpha.1 image once it exists, with the README Compose file. Record PASS / FAIL / not observed for each:

1. First `up -d` with `SIDECAR_SWITCH_CERT_SHA256` empty: the log shows a subject and a 64-hex fingerprint, the container does not log in. Does the fingerprint match `show https-server` on the switch?
2. With the fingerprint set: the log shows the REST version chosen and the service starts; `docker compose ps` reaches `starting`.
3. `SIDECAR_MIST_TOKEN` and `SIDECAR_MIST_AP_MAC` set, no site id: the AP is found and the AP persona appears as pending.
4. Both devices adopt on the isolated controller; `healthy` afterwards.
5. `docker compose exec controller-sidecar /usr/local/bin/controller-sidecar doctor` reads the config without `-config`.
6. `docker compose exec controller-sidecar /usr/local/bin/controller-sidecar bundle -hours 6 -o /tmp/bundle.txt` writes a file.
7. `docker compose restart`: same virtual MACs, still adopted.
8. Remove `SIDECAR_MIST_TOKEN`, `up -d`: `env-config/mist-token` in the state volume is gone.
9. A wrong `SIDECAR_SWITCH_PASSWORD`: the error names the login, not the password.
10. CX sessions: no session left open after a refused start (`show https-server session` or equivalent).
11. Access point only: remove every `SIDECAR_SWITCH_*` variable, keep the Mist ones, fresh state volume. The AP persona appears and adopts; no switch device appears; `healthy` after adoption; the log line says `access point only`.
12. Uplink label (docs/11 R-TOPO-1 fix): with the switch's uplink on a UniFi gateway, read the switch persona's `lldp_table` row for the uplink port and `/v2/api/site/default/topology`. Expected: `port_id` is `Port <n>` and the edge's `uplinkPortNumber` is the gateway's real port, not 0 (UI: no `undefined`). Report what the gateway advertises as LLDP port id subtype and port description (shape only), because the fix applies only when one of them is `eth<N>`; if neither is, it is NOT fixed and say what they are.
