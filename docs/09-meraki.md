# Adjacent research: Meraki MR52 → OpenWrt → UniFi

This is separate from the main Aruba CX/Mist sidecar effort.

## Idea

Take a retired **Cisco Meraki MR52** AP, install OpenWrt, run a local UniFi-compatible daemon, have it genuinely adopted into UniFi Network, and map controller SSID/radio settings to real `hostapd`/`UCI` configuration. In theory, a family of supported third-party OpenWrt APs could share that shim.

## Reality check

- OpenWrt support for a particular model is not proof that **initial installation can happen without opening it**.
- The MR52 documentation has historically required physical access to a **3.3V UART** for initial flashing. Verify the current device-specific OpenWrt install instructions before attempting anything.
- Don't generalize the **MR42** diagnostic/TFTP install method to the **MR52**.
- **Coll147/OpenUniFi** is a useful C/OpenWrt integration reference, but project-local adoption and accurate radio/client operation have not been tested.
- The OpenWrt Wi-Fi chipset driver's capabilities and regulatory calibration remain the binding constraint. Choosing a UniFi AP persona does not create extra radios, higher spatial streams or supported features.

## Proposed test track (only after core sidecar research)

1. Review exact OpenWrt hardware page, bootloader, NAND and radio support for *MR52*.
2. Make physical recovery/backup plan before writing firmware; no production AP.
3. Boot OpenWrt; validate both radios and regulatory calibration with normal stand-alone Wi-Fi first.
4. Port the proven inform transport to a small local daemon.
5. Map safe SSID/WPA2/VLAN configuration to UCI; validate reversible provisioning.
6. Add real associated-client stats, traffic counters and persistent adoption identity.
7. Test repeated adoption, loss of controller and radio configuration drift.

A successful **OpenWrt installation** and a successful **emulated adoption** are separate milestones; neither guarantees actual controller-based radio management.

Useful reading: [OpenWrt hardware index](https://openwrt.org/toh/start), [OpenUniFi](https://github.com/Coll147/OpenUniFi), [unifi-emu](https://github.com/jamesbraid/unifi-emu).
