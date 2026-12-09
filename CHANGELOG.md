# Changelog

## 0.3.0-alpha (unreleased; lives on the `next` branch, not on main)

Alpha: new device connectors built from manufacturer documentation. Nothing in this section is on main or in a release until it has run on hardware and the maintainer approves.

- New read-only switch connector `aos-s` for ArubaOS-Switch (the Aruba 2530 and its relatives), read through the switch's REST API: port layout, link, speed, duplex, PoE, counters, MAC table and LLDP (docs/29). Pairing rows for the 2530-24G (J9776A), 2530-24G-PoE+ (J9773A) and 2530-24G-PoE+-2SFP+ (J9854A). Writes for `aos-s` (port name, admin state, PoE, test VLANs and port membership; no speed or duplex), built offline and **never sent to a switch**. New `probe-switch` command: one read of a `sources.devices` switch with no controller involved. **Built from documentation and tested against a fake; not run on a real switch.**
- New read-only switch connector `hp1910` for the 24-port HP 1910 switches (JG538A, JG539A, JE006A, JE007A, JE008A), read over SNMPv2c with a read-only community: port layout, link, speed, duplex, counters, port VLAN, and where the switch's agent answers, PoE state, the MAC table and LLDP (docs/31). New package `internal/snmpv2c`, a client that can only read. **Built from documentation and tested against a fake; not run on a real switch.**
- `hp1910` can write a port's name, admin state and PoE through the switch's command line over SSH (host key pinned, an allowlist of exact commands, nothing saved to the startup configuration), under the usual guard. Link speed (forced 10/100, or autonegotiation limited to one speed) and VLANs (create, delete, access and tagged membership) are written too, read back from the port's stored configuration; with `cli_reads` the reader also takes CPU, memory and PoE power from `display` commands. Uplinks, aggregation members and hybrid ports are never written. The way into the full command line is known only from community sources, and the command syntax comes from H3C's reference for a related switch series. **Never run on a real switch** (docs/31). New dependency: `golang.org/x/crypto` (BSD-3-Clause) for SSH.
- `hp1910` also reads the HPE OfficeConnect 1820-8G (J9979A), a web-managed switch that is not a 1910: read-only (it has no command line). Paired with USW-Ultra, reported without PoE. Read on a real unit and adopted on a production UniFi Network 11.1.61 controller, first under its earlier pairing (USWED98), then as USW-Ultra (docs/11); short runs, no long soak yet.
- The SNMP reader reports per-port throughput, computed from the byte counters of two successive polls.
- LLDP neighbours read over SNMP now carry the id subtypes, the capabilities (supported and enabled) and IPv6 as well as IPv4 management addresses; `model.Neighbor` has the new optional fields for any reader to fill. The subtypes and capabilities are not yet sent to the controller.
- A switch read through a registered connector that reports it has no PoE is shown with no PoE capability on any port, even when the paired UniFi model has PoE.
- A switch read through a registered connector now has its part number and PoE capability taken into account when the persona is chosen, as the built-in AOS-CX reader already did.
- `personas.switch.uplink_ports` accepts the plain port names of an ArubaOS-Switch (`25`) and interface names such as `GigabitEthernet1/0/25`, as well as `1/1/25`.
- Aruba access points on ArubaOS 8, read-only, in both modes: `aruba-instant` (the AP's own REST API, Instant 8.5 or later with `allow-rest-api`) and `aruba-aos8` (through the mobility controller's API). AP-315 and AP-305 are in the pairing table as UAP-nanoHD. **Built from manufacturer documentation and tested against fixtures made from it; not run on a real AP or controller** (docs/30, docs/19 V19 to V21).
- `probe-shape -aruba "<show commands>"` prints what an Aruba AP or controller reply is made of (tables, column names, row counts, configuration keywords) and no values, for checking the parsers on hardware without sharing identifiers.
- Writes to Aruba access points are not built; docs/30 says why, per capability and mode.
- Any registered access point connector can be the AP: `lab -with-ap -live-ap <type>`, and `run` picks it up from `sources.devices`. Managed mode stays Mist-only.
- The access point persona reports the address Mist has for the access point, and follows it when it changes, instead of the configured one (issue #2). `service.ap_ip` / `-ap-ip` / `SIDECAR_MIST_AP_IP` is now a fallback, shown only until Mist's first answer (about 10 seconds after each start) and while Mist reports none. The switch persona still reports the configured address. Run in the lab on an isolated UniFi Network 11.1.61 controller before the rebase onto `next`: the changed address was accepted on adopted devices with no re-adoption or event; an address change on a running service was not observed. **Failed on the home bed and must not be released as it is:** a controller that also sees the real access point as a client of its network raised a high-severity "Device IP Address Conflict" alarm, because the persona (a different MAC) reports the same address (docs/11, 2026-12-09). The resolution is tracked in issue #3.
- `doctor` prints the address each persona reports, asks the running service where it comes from (new metric `sidecar_persona_address`, which carries no address) so that an address on the service's command line is judged, and warns (exit code unchanged) when it is in a documentation range (`192.0.2.0/24`, `198.51.100.0/24`, `203.0.113.0/24`) or cannot be checked.
- Repository: one mandatory issue format (checked by a workflow), contributing, security and conduct files, a documentation index (`docs/README.md`), early research moved to `docs/archive/`, three documents renumbered (`10b`, `11b`, `22b`), a shorter README.
- New installs send `controller-sidecar-switch` / `controller-sidecar-ap` as the placeholder hostname before the first read (was `hpen-lab` / `hpen-lab-ap`; both are still recognised by the rename).
- Experiment, off by default and refused in `mode: production` without `-ack-device-identity-in-production`: `personas.<role>.identity: device` makes a persona present its real device's MAC to the controller inside the inform protocol (nothing is sent on the network with it), so the controller can hold one record per device (issues #1, #3; maintainer's rule change of 2026-12-09, D-126; docs/34). Not yet run on a controller.
- Experiment, off by default: `telemetry.ap_device_mac: true` lists the real access point's MAC as a second interface of the access point persona, as `telemetry.uplink_chassis_mac` does for the switch (issue #3, docs/34). Not yet run on a controller.

## 0.2.0

First published as the pre-release 0.2.0-alpha.1; 0.2.0 adds the `lab` SIGTERM fix.

- The container is configured with `SIDECAR_*` environment variables: no config directory to prepare, no interactive setup, one service in the Compose file (docs/22). The interactive `setup` and its config file still work and are what the systemd install uses.
- The switch is optional: with only a Mist access point configured, the AP persona is shown on its own.
- `run` no longer needs `-config`: it uses the environment when `SIDECAR_CONTROLLER` is set, else `/etc/controller-sidecar/config.yaml`. The image's command is now plain `run`.
- An unpinned switch certificate is never trusted: the service prints the fingerprint it was shown and stops until `SIDECAR_SWITCH_CERT_SHA256` is set.
- `lab` now stops cleanly on SIGTERM and logs out of the switch (a unit that runs `lab` used to be killed, leaving a REST session open).
- Experiment, off by default: `telemetry.uplink_chassis_mac: true` lists the real switch's base MAC as a second interface of the switch persona, which made an isolated 11.1.61 controller number the upstream port of the uplink with two synthetic devices (issue #1; docs/11, 2026-12-09). Not tried with a real gateway or on a controller that also sees that MAC as a client; the name of the AOS-CX attribute it reads (`system_mac`) is an assumption, not taken from a document or a real switch. The effect is sticky: the controller kept the MAC and the port number after the input was removed, until the persona was forgotten and adopted again.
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
