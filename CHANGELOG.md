# Changelog

## 0.2.1

One fix for managed mode, and nothing else in the service. Found by reading the code; not observed on a device; not yet run on hardware (issue #8).

- **Managed mode could write to the real switch or access point because a persona was forgotten and adopted again in UniFi.** Managed mode writes the difference between what the controller wanted last and what it wants now, and what it remembered was kept for the install, not for one adoption. A persona that is adopted again comes back with the controller's defaults, and the service read that as every setting having been removed: ports renamed back and moved off their VLANs, PoE and link settings restored, radio settings changed, and in production a Wi-Fi network deleted in Mist. Now what is remembered belongs to one adoption. After a re-adoption the controller's current configuration is taken as a new baseline and nothing is written; the log says so once.
- Two things follow. The first start of this version on a managed install takes a new baseline once, so a change made in UniFi while the service was stopped for the upgrade is not applied: make it again. And after a re-adoption UniFi and the device disagree until the settings are put back in UniFi; settings UniFi no longer holds are not removed from the device.
- Read-only installs are not affected.
- Repository: one mandatory issue format (checked by a workflow), contributing, security and conduct files, a documentation index (`docs/README.md`), early research moved to `docs/archive/`, three documents renumbered (`10b`, `11b`, `22b`), a shorter README.
- New installs send `controller-sidecar-switch` / `controller-sidecar-ap` as the placeholder hostname before the first read (was `hpen-lab` / `hpen-lab-ap`; both are still recognised by the rename).

## 0.2.0

First published as the pre-release 0.2.0-alpha.1; 0.2.0 adds the `lab` SIGTERM fix.

- The container is configured with `SIDECAR_*` environment variables: no config directory to prepare, no interactive setup, one service in the Compose file (docs/22). The interactive `setup` and its config file still work and are what the systemd install uses.
- The switch is optional: with only a Mist access point configured, the AP persona is shown on its own.
- `run` no longer needs `-config`: it uses the environment when `SIDECAR_CONTROLLER` is set, else `/etc/controller-sidecar/config.yaml`. The image's command is now plain `run`.
- An unpinned switch certificate is never trusted: the service prints the fingerprint it was shown and stops until `SIDECAR_SWITCH_CERT_SHA256` is set.
- `lab` now stops cleanly on SIGTERM and logs out of the switch (a unit that runs `lab` used to be killed, leaving a REST session open).
- Known: the UniFi topology shows `undefined` for the gateway's port on the switch's uplink. The controller takes that number from the gateway's own LLDP table, which holds the real switch's MAC, not the persona's (docs/11, 2026-12-09). Tracked in issue #1.
- Run so far (docs/11, 2026-12-09): the systemd path on the home bed, and the environment-configured container and AP-only mode in the lab against an isolated controller, read-only. Production mode and write modes from the container have not run.
- `bundle -o -` writes to standard output (the only way to get it out of the container); the bundle masks IP addresses; its default file name is `controller-sidecar-bundle-<time>.txt`.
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
