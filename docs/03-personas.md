# UniFi device persona selection

**Decision:** preferred emulated personas **E7** (AP47) and **EAV-XG-24-PoE** (CX 6300M 24SR10). These names describe what to emulate, not a guarantee adoption will work.

## Switch persona matrix

| Property | Real CX 6300M 24SR10 (likely R8S89A) | EAV-XG-24-PoE (preferred) | USW-EnterpriseXG-24 (fallback) | ECS-24S-PoE (rejected as first choice) |
|---|---|---|---|---|
| Copper access | **24 × 100M/1/2.5/5/10G** | **24 × 10G multigig RJ45** | **24 × 10G multigig RJ45** | **16 × 10G + 8 × 2.5G** |
| PoE | 802.3bt **Class 6 / up to 60W per port** | **PoE+++ up to 90W/port** | **None** | **PoE+++ up to 90W/port** |
| Uplinks | **2 × 50G-capable + 2 × 25G-capable** | **4 × 100G QSFP28** | **2 × 25G SFP28** | **4 × 25G + 2 × 100G** |
| Extra | VSF, AOS-CX | PTP/ProAV, timing SMA | Conventional UniFi switch | Stacking |

Sources: [CX models](https://arubanetworking.hpe.com/techdocs/hpe-central/content/get-started-with-hpe-aruba-networking-central/aos-cx-6300m-switch-port-types.html), [EAV](https://techspecs.ui.com/unifi/switching/eav-xg-24-poe), [EnterpriseXG](https://techspecs.ui.com/unifi/switching/usw-enterprisexg-24), [Campus 24S PoE](https://techspecs.ui.com/unifi/switching/ecs-24s-poe).

### Consequences

- The EAV matches **number, speed and PoE presence** of access ports better than other researched UniFi models.
- The EAV **overstates the physical PoE per-port maximum**. Treat reported live consumed watts as authoritative and do not offer a fabricated 90W capability; prevent control-plane writes.
- The EAV uplink panel is physically **wrong** for the CX. A software port-number translation cannot turn 50G SFP56 into a 100G QSFP28 socket. Document mismatch and don't lie about negotiated speed or available 100G.
- EAV is an unusual **Pro AV/PTP** product. UniFi may display feature-specific fields we cannot supply. More importantly, the upstream emulator may not implement this model. **Protocol acceptance and an accurate-looking front panel are separate test gates.**
- If EAV adoption fails, first try the **USW-EnterpriseXG-24** (correct 24 access speeds but no PoE). Do not substitute the mismatched Campus 24S just because its model name sounds more enterprise-like.
- Confirm installed UniFi Network version supports the EAV; no minimum version has been verified in this research.

## AP47 → E7

| Field | AP47 actual | UniFi E7 persona |
|---|---|---|
| Wi-Fi generation | Wi-Fi 7 | Wi-Fi 7 |
| 2.4 GHz | **up to 4×4** data radio | **2×2** |
| 5 GHz | up to 4×4 | 4×4 |
| 6 GHz | up to 4×4 | 4×4 |
| Scanning | dedicated fourth 802.11be scanning radio | Different RF architecture |
| Wired | two Ethernet inputs, redundancy | one 10G + one 1G |
| PoE | AP47 device-specific | E7 PoE++ |

Sources: [Juniper AP47](https://www.juniper.net/documentation/us/en/hardware/ap47/topics/concept/ap47-overview.html); [E7 specs](https://techspecs.ui.com/unifi/wifi/e7).

E7 requires UniFi Network **9.2.87+**. Make only truthful radio-stat claims; leave incompatible detail explicitly unsupported if the inform schema permits. Do not fake MLO or 2.4GHz spatial streams. Neither E7 emulation nor AP47 client lists have been verified with the UDM SE.

## Investigation before implementation

- Obtain exact emulator model descriptor files, UniFi product identifiers and firmware strings. Never assume marketing SKU equals accepted inform model code.
- Validate model adoption and front-panel layout on an **isolated** controller with explicit version recorded.
- Capture controller-origin commands and distinguish virtual acknowledgements from real operations.
- Build a **mapping manifest** for port IDs, speed units, PoE output and SSID/BSSID/radio definitions with fixture tests.
