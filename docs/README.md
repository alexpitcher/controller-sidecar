# Documentation

Start with the [project README](../README.md). The numbers are historical filing order, not a reading order; this page is the index.

## Run it

| Document | What it covers |
|---|---|
| [22-container](22-container.md) | Docker Compose install, every `SIDECAR_*` setting, secrets, day-to-day commands |
| [18-install-and-run](18-install-and-run.md) | The binary and systemd install |
| [21-production-runbook](21-production-runbook.md) | Running against a real network: write scope, dry run, rollback |
| [17-usage-scenarios](17-usage-scenarios.md) | How it is used, what the controller shows, how it can fail |

## What is supported and what is proven

| Document | What it covers |
|---|---|
| [24-support-matrix](24-support-matrix.md) | Switch, access point and UniFi Network versions (generated) |
| [27-persona-facts](27-persona-facts.md) | What each UniFi persona claims, with provenance |
| [19-verification-debt](19-verification-debt.md) | What has been verified |
| [22b-production-readiness](22b-production-readiness.md) | What is not real yet |
| [11-evidence-log](11-evidence-log.md), [11b-work-lab-evidence](11b-work-lab-evidence.md) | Every hardware run: command, commit, PASS / FAIL / not observed |

## How it works

| Document | What it covers |
|---|---|
| [04-architecture](04-architecture.md) | Architecture |
| [05-unifi-protocol](05-unifi-protocol.md) | The UniFi inform protocol |
| [03-personas](03-personas.md) | The virtual UniFi devices |
| [16-switch-data-map](16-switch-data-map.md) | What the switch reports and where it goes |
| [15-controller-commands](15-controller-commands.md), [14-controller-command-capture](14-controller-command-capture.md) | What the controller sends, and how it was captured |
| [26-ap-unprocessed-inputs](26-ap-unprocessed-inputs.md) | Access point inputs not handled yet |

## Extending it

| Document | What it covers |
|---|---|
| [23-connector-architecture](23-connector-architecture.md) | The contract between a vendor and the core |
| [25-adding-a-connector](25-adding-a-connector.md) | Adding a switch or access point vendor |
| [28-nokia-beacon-exploration](28-nokia-beacon-exploration.md) | Paper study: how the Nokia Beacon 2 and Beacon 3 could be supported, and the path to building (nothing tested) |
| [32-nokia-beacon-test-pack](32-nokia-beacon-test-pack.md) | Self-contained read-only test pack for a Nokia Beacon owner's assistant to run and return (request shapes unverified) |
| [33-hp1910-test-pack](33-hp1910-test-pack.md) | Self-contained read-only test pack for an HP 1910 owner's assistant: SNMP reads, and optionally the output of `display` commands (never run on a 1910) |
| [29-aruba-os-switch](29-aruba-os-switch.md) | The ArubaOS-Switch (Aruba 2530) connector: sources, what it reads, configuration, what is unverified |
| [30-aruba-access-points](30-aruba-access-points.md) | Aruba access points on ArubaOS 8 (Instant and controller-managed): what is read, from where, and what is unverified |
| [06-connectors](06-connectors.md) | The original read-only connector contracts |
| [31-hp1910](31-hp1910.md) | The HP 1910-24 connector (SNMP, read-only). Unverified: built from documentation, never run on a device |
| [35-nokia-beacon](35-nokia-beacon.md) | The Nokia WiFi Beacon connector (local web interface, read-only). Unverified: built from community descriptions and one reported run, never run by the project |
| [34-device-identity](34-device-identity.md) | A persona using its real device's MAC as its identity (issues #1, #3): the rule, the opt-in, the lab plan. Unverified: not yet run on a controller |
| [36-hypervisor-topology](36-hypervisor-topology.md) | A hypervisor and its guests in the topology (issue #5): findings, the design, the first version (`personas.hypervisors`, off by default, refused in production) and the lab run with synthetic devices. The service itself has not run against a controller |
| [37-aruba-central](37-aruba-central.md) | HPE Aruba Networking Central (Classic and new): the two APIs, tokens, rate limits and the request budget, what the readers take from where, what a write may and may not touch. Unverified: built from HPE's documentation, never run against Central |
| [39-aruba-central-streaming](39-aruba-central-streaming.md) | Aruba Central's streaming API as the primary telemetry source: what HPE documents, what it carries against the neutral model, the design, dependencies. Research; not built, never connected |
| [38-junos](38-junos.md) | Junos switches read directly (Juniper EX, vJunos-switch): the transport decision (NETCONF over SSH), the RPCs, the login classes, the write design with confirmed commits. Research and design: nothing run on a device |

## Project record

| Document | What it covers |
|---|---|
| [10-decisions](10-decisions.md), [10b-implementation-notes](10b-implementation-notes.md) | Decisions (the `D-nnn` entries) and why |
| [20-product-plan](20-product-plan.md) | Direction: UniFi as the management plane |
| [07-test-plan](07-test-plan.md), [13-agent-test-plan](13-agent-test-plan.md) | Milestones and the hardware test checklist |
| [SOURCES](SOURCES.md) | Sourcing rules for protocol and vendor claims |
| [archive/](archive/) | Early research kept for the record: the founding conversation, first research notes, the first decision log, a Meraki side-note, the first run sheet |
