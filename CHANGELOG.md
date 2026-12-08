# Changelog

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
