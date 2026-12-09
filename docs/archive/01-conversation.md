# Conversation brief: how the project emerged

**13 November 2026.** This is a structured account of the discussion, not a verbatim transcript.

## Origin: a UniFi-speaking AP on non-UniFi hardware

The question: has anyone reversed **UniFi AP ↔ controller** communications? Could a custom AP firmware on third-party hardware adopt into UniFi Network and be managed there?

The initial research suggested that the route is not replacing all of UniFi firmware, but writing a management compatibility agent. The controller expects a device-side protocol (discovery, encrypted **/inform**, adoption, heartbeats, config acknowledgement and telemetry). Upstream emulation projects claim fake APs and switches can adopt; that alone does **not** prove that real non-UniFi WLAN or switch configuration can be driven correctly.

Relevant prior art:
- [jamesbraid/unifi-emu](https://github.com/jamesbraid/unifi-emu): fake devices speaking real inform/adoption.
- [Coll147/OpenUniFi](https://github.com/Coll147/OpenUniFi): OpenWrt-based C daemon attempting to map UniFi WLAN configurations into UCI.
- [jeffreykog/unifi-inform-protocol](https://github.com/jeffreykog/unifi-inform-protocol): packet format and adoption reverse engineering.
- [trueserve/openUF](https://github.com/trueserve/openUF): early, incomplete approach.
- [amd989/unifi-gateway](https://github.com/amd989/unifi-gateway): adjacent gateway emulation lead; specific functionality not independently confirmed.

## Meraki MR52 thought experiment

The user asked if the **Meraki MR52** could be flashed with OpenWrt *without opening it* and then run the translator locally. The documented MR52 installation route involves UART/disassembly; **do not confuse it with MR42's different diagnostic-mode install path**. Once OpenWrt is running, a device-local translator is plausible but must be tested for adoption, AP radio configuration and station telemetry. See [MR52 research](09-meraki.md).

## Pivot to an actual in-production environment

The user owns:
- **UDM SE upstream**: real router and UniFi Network controller.
- **Aruba CX 6300M 24SR10**: real switch.
- **Juniper Mist AP47**: real production Wi-Fi 7 access point.

A sidecar can potentially synthesize **a UniFi switch and an AP** while reading the real devices through **AOS-CX REST** and **Mist API**. This avoids reflashing a working enterprise AP and switch. All forwarding and authoritative config stay native.

## Model refinement during discussion

1. Initial switch suggestion was **Enterprise Campus 24S PoE**, with 16 × 10GbE + 8 × 2.5GbE access ports. This was a poor exact port-map fit for a 24SR10.
2. The user challenged whether UniFi had a proper **24 × 10G switch**.
3. Research confirmed:
   - **USW-EnterpriseXG-24**: 24 × 10GbE RJ45, but **no PoE**;
   - **EAV-XG-24-PoE**: **24 × 10GbE RJ45 PoE+++**. This is the preferred **functional port persona**, although the uplink types differ and its advanced Pro AV/PTP features do not belong to the Aruba switch.
4. The AP persona is **UniFi E7**, not an older U6 or U7 Pro. E7 has Wi-Fi 7 tri-band radios and dual Ethernet connectivity, but its 2.4 GHz radio is **2×2**, whereas AP47's data radios are **up to 4×4**.

**These are target personas to attempt, not confirmed model IDs or test results in the upstream emulator.**

## Explicit goals

- Devices appear in UniFi Network as **adopted and connected**, not merely third-party clients.
- UniFi shows accurate **CX interface link states, speeds, PoE and eventually neighbour information**.
- UniFi shows **Mist AP47 status, SSIDs/BSSIDs, per-radio status, associated clients and traffic data**, only when correctly attributable.
- Initial bridge **read-only**: no VLAN, PoE, WLAN, firmware or restart operations affecting real devices.
- Investigate feasibility of future bidirectional management *separately*, not by automatically following controller commands.

## Corrections to enthusiastic early answers

The actual work is harder than making a device appear connected. The specific EAV and E7 personas may need new model descriptors, and the controller may not support arbitrary virtual port layouts. Real topology could be wrong because UniFi sees the *sidecar* identity, not the CX chassis. An API bridge for writes requires substantial ownership and reconciliation design. No live device or controller has been tested.

## Adjacent discovery

Mist's September 2026 update supports native management of CX6300M/F switches with AOS-CX **10.18.1002+**. That's valuable but distinct: the objective here is to bring their telemetry *into UniFi*.
