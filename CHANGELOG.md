# Changelog

## 0.2.0-rc.1 (release candidate, not yet run on real hardware)

- The container is configured with `SIDECAR_*` environment variables: no config directory to prepare, no interactive setup, one service in the Compose file (docs/22). The interactive `setup` and its config file still work and are what the systemd install uses.
- The switch is optional: with only a Mist access point configured, the AP persona is shown on its own.
- Topology: the switch's uplink no longer shows `undefined` for the upstream port when the gateway names it `ethN` over LLDP (reported as `Port N+1` on uplink ports; an assumption, see `internal/render/switch.go`).
- `run` no longer needs `-config`: it uses the environment when `SIDECAR_CONTROLLER` is set, else `/etc/controller-sidecar/config.yaml`. The image's command is now plain `run`.
- An unpinned switch certificate is never trusted: the service prints the fingerprint it was shown and stops until `SIDECAR_SWITCH_CERT_SHA256` is set.
- The image is published at `ghcr.io/alexpitcher/controller-sidecar` for amd64 and arm64.

## 0.1.0

First release. Experimental.

- Switch and AP personas adopt on UniFi Network 10.6.109 and 11.1.61, survive restarts and controller outages, and can be forgotten and re-adopted.
- Connectors for HPE Aruba CX (AOS-CX REST) and Juniper Mist (cloud API) behind vendor-neutral contracts.
- Read: ports, link, PoE, counters, MAC table, LLDP, radios, clients, WLANs.
- Optional writes from UniFi, scoped, dry-run first, read-back verified, reversible, audited: switch port name, PoE, speed, admin state, VLAN access and trunks; AP radio channel, power, width, enable/disable, Wi-Fi networks, LED, locate, client block.
- AP persona chosen from a pairing table (never a newer Wi-Fi generation than the real AP); persona facts with provenance; 75 controller-database AP models have a usable profile, 20 measured as adopting on 11.1.61.
- Spectrum table keeps a channel for 30 minutes after Mist last reported it (Mist omits channels from single sweeps).
- Installer (`setup`), `doctor`, systemd unit, container image, metrics and health endpoints.

Known limits: see docs/19 and docs/22. Notably three database AP codes (`p2N`, `U7Ev2`, `U7O`) are never listed by controller 11.1.61.
