# UniFi inform/adoption: research orientation

**Best foundation:** [jamesbraid/unifi-emu](https://github.com/jamesbraid/unifi-emu). It reports adopted, connected synthetic switches/APs on actual UniFi controllers using device-originated live inform traffic. Do not build an independent crypto stack until its support and license are evaluated.

## Control-plane flow

~~~text
BOOTSTRAP -> INFORMING -> PENDING ADOPTION -> KEY NEGOTIATION
          -> ADOPTED/CONNECTED -> HEARTBEAT + TELEMETRY
          -> optional controller PROVISION / FW UPDATE commands
~~~

- **TCP 8080** commonly carries HTTP device POST to **/inform**.
- **UDP 10001** used for same-L2 discovery. A controller's known inform URL can bypass local discovery.
- The device side sends a **TNBU-framed** body. Reverse-engineering describes version, MAC, flags, IV/nonce, compression/encryption and encoded JSON-like payload.
- Older controller/device combinations use **AES-CBC**; newer paths may use **AES-GCM**. Adoption key distribution and management config differ across versions.
- A device seeded into a UniFi database without heartbeats will not become reliably **connected**.
- Controller can send configuration and lifecycle commands in the inform response. Parse all commands and apply **zero physical mutations** in v1.

Sources: [UniFi adoption](https://help.ui.com/hc/en-us/articles/360012622613-UniFi-Device-Adoption), [reverse-engineered protocol](https://github.com/jeffreykog/unifi-inform-protocol), [unifi-emu](https://github.com/jamesbraid/unifi-emu), [lucavb/open-unifi](https://github.com/lucavb/open-unifi).

## Research tasks

1. Pin a known UniFi Network release, record UDM SE production version *without modifying it*.
2. Pin a unifi-emu commit and run its existing tests locally.
3. Inspect exact accepted model strings and descriptor support for **E7** and **EAV-XG-24-PoE**. If EAV descriptor absent, implement/test synthetic descriptor in a **separate test controller**.
4. Capture redacted pending/adopt/connected inform transitions and controller replies. Compare expected command flow, key rotation, retries and firmware compatibility.
5. Probe how model descriptors map into **switch port table, PoE, radio table, vap table and station statistics**. Check UI results, not just "connected".
6. Exercise controller's reboot/update/provision requests against the *virtual-only* device and verify no vendor API write attempt is possible.
7. Persist identity/adoption safely; simulate restarts, controller outage, rate limits and malformed replies.

**Do not assume an emulated device is officially supported** or that its management features match actual switch/AP capabilities. "It adopted" and "UniFi can safely administer the device" are distinctly different claims.
