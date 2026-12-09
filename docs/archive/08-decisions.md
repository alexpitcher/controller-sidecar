# Decision log, unresolved questions and risk register

Date: **2026-11-13**.

## Decisions

| ID | Decision | Rationale |
|---|---|---|
| D-001 | Sidecar instead of custom firmware for *production* CX + Mist | Keep validated enterprise data plane and native management |
| D-002 | UniFi is a secondary view; read-only for v1 | Prevent collisions and destructive config pushes |
| D-003 | **E7** represents Mist AP47 | Closest researched modern Wi-Fi 7 persona, but not exact |
| D-004 | **EAV-XG-24-PoE** preferred switch persona | 24×10G PoE matches access-port count and speed |
| D-005 | **USW-EnterpriseXG-24** fallback | 24×10G count with no PoE; simpler mature model candidate |
| D-006 | Do **not** use ECS-24S-PoE as default | 16×10G + 8×2.5G access port mismatch |
| D-007 | Isolated controller first | Synthetic devices can trigger provisioning and controller workflows |
| D-008 | Do not generate fake topology/LLDP on live LAN | Sidecar and physical switch identities cannot be conflated |
| D-009 | Go protocol transport preferred | Leverage upstream unifi-emu rather than reimplement crypto |
| D-010 | MR52/OpenWrt separate track | Requires unrelated device firmware installation |

## High-priority unknowns

1. **UniFi Network version** on UDM SE and EAV minimum supported controller version.
2. Actual **CX 6300M SKU/firmware**, interface list and configured VSF membership.
3. Exact **AP47 uplink connections**, PoE source(s), region and radio operating mode.
4. Does upstream unifi-emu **already contain E7 and EAV models**? If not, how does its model schema work?
   **Answered 2026-11-13 ([10](../10b-implementation-notes.md)): yes, as placeholder descriptors (`UAPA697` for E7, `USWF001` for EAV); their layouts and static telemetry are not correct.**
5. Can the real controller **display 24 distinct 10G PoE links** for EAV through inform telemetry?
6. How should two CX **50G** and two **25G** uplinks map when EAV physically has four **100G** QSFP?
7. Which UniFi-origin operations can be safely acknowledged virtually, without entering a provisioning loop?
8. Does UniFi topology calculation use LLDP fields, gateway observation or both for emulated devices?
9. Are Mist client site stats sufficiently fresh and filtered by individual AP47/BSSID?
10. License/copyright boundaries of any copied upstream C code or model descriptors.

## Risk table

| Risk | Impact | Control |
|---|---|---|
| Real device mistakenly configured from UniFi | Production outage | No vendor write methods in v1; command gate |
| Synthetic switch misleads operator about actual ports | Wrong troubleshooting | Explicit model-mismatch map and provenance |
| Fake topology confuses production switch/client map | Wrong path assumptions | Test-only controller; no LLDP injection |
| Wrong MAC or serial used | Adoption/identity collisions | Separate virtual device identity namespace |
| Credentials leak in logs/fixtures | API access compromise | External secrets and redaction |
| Controller update breaks crypto/adoption | Synthetic devices disconnected | Version pinning, reproducible tests |
| Cloud Mist API stale/rate limited | Incorrect AP health/client status | Timestamps, caching, 429 backoff |
| Source down reported as all ports down | False incident | Distinguish disconnected source from physical states |
| PoE or uplink capabilities overstated | Misleading UI | Only report observed values, label limitations |
| UniFi emulator legally incompatible dependency | Rework | Audit licenses before code reuse |

## Scope note

**Native Mist support for CX6300M/F** launched September 2026 on AOS-CX 10.18.1002+ and is a strong alternative for *real* management. It does not replace this project's goal of presenting Aruba/Mist telemetry inside UniFi Network.

No physical-network changes are authorized by this document.
