# Adding hardware: the porting guide

**Status: draft, written from the code as it stands.** The contract has only ever been implemented by AOS-CX and Mist, both written by the author, so it may leak those two. A third access point implementation, `internal/aruba` (Aruba APs on ArubaOS 8, docs/30), was written against this contract on 2026-12-09 from documentation; it needed no change to the contract, and one to the service: the `-live-ap <type>` path below. It has not run on hardware. No second vendor is planned now; until one is ported, treat anything here as unproven beyond the fake vendors in the tests. A fourth reader, the HP 1910-24 (`hp1910`, SNMP, [docs/31](31-hp1910.md)), was also written from documentation and has never been run against a real switch; it went in through the registry with no change to `writeguard`, `render` or `bridge`, and needed `personas.switch.uplink_ports` to accept interface names such as `GigabitEthernet1/0/25`.

A fifth reader, for Junos switches over NETCONF on SSH (`junos`, [docs/38](38-junos.md)), was written the same way on 2026-12-11: one package, one registration line, `subsetSettings` for its `settings.member`; no change to the contract. It has not run on a device.

## A new switch or AP model from a supported vendor (data only)

1. **Switch:** add a row to `mapping/campus-switch-mapping.csv`. The columns the code reads are `lookup_sku`, `sku_aliases`, `candidate_controller_code`, `access_ports`, `source_fixed_cages_including_vc`, `access_fit`, `uplink_fit`, `port_map_evidence`. The paired UniFi model must exist in the controller's hardware database (`internal/emu/model_profiles.json`). A pairing that cannot show every real port is not used; the next-best model that can is (a capability match). A capability match never shows a port as the other medium, a cage as a copper port or the reverse: a switch no model fits that way is refused at start with the ports named, unless the operator sets `personas.switch.allow_medium_mismatch: true` (issue #6). A row is the maintainer's decision and is used as written, mismatch or not. A connector that can show a subset of a switch (as `aos-s` does with `settings.slots`) names its setting in `subsetSettings` in `cmd/controller-sidecar/connectors.go`, so the refusal points to it.
2. **AP:** add a row to `mapping/ap-mapping.csv` (`lookup_sku`, `sku_aliases`, `family`, `mist_model`, `unifi_model`, `candidate_controller_code`, `runtime_persona`, `capacity_fit`, `capacity_shortfalls`, `project_evidence`). The AP matches on any of SKU, alias, family or the model string the vendor cloud reports.
3. Run `go test ./internal/catalog` (every row must resolve) and regenerate the matrix: `go run ./cmd/controller-sidecar support-matrix > docs/24-support-matrix.md`.
4. The row stays "unverified" until someone with the device adopts it on an isolated controller and logs the evidence (`docs/11b-work-lab-evidence.md`).

## A new vendor (one package, one registration line)

1. Create `internal/<vendor>` implementing `connector.SwitchReader` and/or `connector.APReader` (`internal/connector/connector.go`). Rules: read only; return only `internal/model` types; never fabricate a value (unreadable = unavailable); fail with an error and no snapshot; `Close` is safe twice.
2. Write a test that calls `conformance.RunSwitch` / `conformance.RunAP` against a fake of the device (see `internal/mist/reader_test.go`, `internal/aoscx/reader_test.go`). Passing it is the entry ticket.
3. Register it in `cmd/controller-sidecar/connectors.go`: `connector.RegisterSwitch("<type>", factory)`, and add the package name to `vendorPackages` in `internal/connector/boundary_test.go` (the test fails until it is there).
4. Add SKU/model rows (above) so a persona can be chosen.

The import boundary (issue #7): a vendor package may import the neutral packages (`internal/connector`, `internal/model`, `internal/safety`, `internal/tlspin` for a pinned certificate, `internal/snmpv2c`), never another vendor; and no other package under `internal/` may import a vendor. What two vendors share goes in a neutral package. `internal/connector/boundary_test.go` fails `make ci` otherwise; the few test-file exceptions are listed in it with their reasons.

5. A user selects it with one `sources.devices` entry of that type (see below) and runs `lab -live-switch <type>` or `run`. No edit to `lab.go`, `writeguard`, `render` or `bridge`. An access point connector is selected the same way with `lab -with-ap -live-ap <type>` or `run`; its persona is chosen from the model `Identify` returns.

### The device entry a connector receives

```yaml
sources:
  devices:
    - type: <type>              # the name you registered
      enabled: true
      base_url: "https://..."   # common fields, passed to the factory only when set:
      api_version: "..."        #   base_url, api_version, site_id, username, ca_file, pinned_cert_sha256
      credential_ref: "file:/run/secrets/<type>-secret"   # first line is passed as "secret"
      # poll_seconds: 20             # optional: this device's own poll interval (floor 10); unset: polling.*
      settings:                 # the connector's own keys, passed by name; a key here wins over a common field
        some_key: "value"
```

The factory gets all of that as `connector.Settings` (string to string) and returns a `connector.SwitchReader`. An access point factory also receives `include_names: "true"` when `telemetry.include_real_client_names` is on and the entry does not set it. The service calls `Identify` once to choose the persona (a switch that reports no ports is refused), then polls `Fetch` through the same path the built-in readers use. A device of a type that is not registered is refused at start with the list of registered types.

## Writes

Managed-mode writes are capability interfaces in `internal/connector/write.go` (`PortWriter`, `LinkWriter`, `VLANWriter`, `LEDWriter`, `RadioWriter`, `WLANWriter`, plus the neutral `Scope`). A connector implements the ones its hardware supports and passes the matching `conformance.Run*Writer` suite; `internal/writeguard` supplies allowlists, ownership, audit, read-back and revert for any of them. A connector without a capability makes that managed-mode feature unavailable for its hardware; it never fails open.

## What this does not cover yet

- **Wiring a new vendor's writers into the live service.** Switches: register writers with `connector.RegisterSwitchWriters(name, factory)` returning `connector.SwitchWriters{Port, Link, VLAN, Scope, Close}` (nil transports are unsupported); `lab -cx-writes -live-switch <type>` then uses them through the guard. Used by the fake vendor in the tests and by `hp1910` (port, link and VLAN writers, docs/31); never run on a real switch. APs: `connector.RegisterAPWriters(name, factory)` returning `connector.APWriters{DeviceID, LED, Radio, WLAN, Actions, Close}` (nil = unsupported); the factory receives the same settings plus `allow`, a comma list of the capabilities wanted, and must build only those. The guards (`APWriter.L`, `RadioWriter.R`, `WLANWriter.T`) take only a transport. Two implementations exist: Mist, and Aruba Central (`central-ap`, docs/37, never run against Central). `ap-write` and `wlan-write` reach a registered type with `-type <type>`; `lab -ap-managed` still names the Mist AP in its config slot, so managed mode for a second AP vendor also needs that selection generalised.
- **One switch and one AP per service.** A second device of the same kind is refused.
- **Proof from a real second vendor.** Everything here is proved against fakes and two vendors; an interface designed against two vendors can still leak them. The ArubaOS-Switch reader (`internal/aoss`, docs/29) is the first connector added through this guide: it needed no change to `lab.go`'s poll path, `render` or `bridge`, but it did find two leaks, both fixed with it: the persona choice ignored a registered connector's part number and PoE capability, and `uplink_ports` only accepted AOS-CX port names. It has not run on a real switch.
