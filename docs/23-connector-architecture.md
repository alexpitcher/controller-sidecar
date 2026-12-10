# Connector architecture and the bar for "usable by other people"

Owner decision (2026-12-08): 0.1.0 is not the target. The target is a release a stranger can install on **their own** supported switch and AP without help, and can extend to new hardware without editing the core. This document is the plan. Nothing in the "Target" sections exists yet unless it says so.

## Where it stands today (measured 2026-12-08 from the code)

| Layer | State | Evidence |
|---|---|---|
| Vendor-neutral model (`internal/model`: `SwitchSnapshot`, `APSnapshot`, `Optional[T]`) | Exists and is the right seam. | Render and bridge code consume only these types. |
| Polling (`internal/poller`) | Generic (`Poller[T]`). | |
| Vendor read code | Two packages: `internal/aoscx` (HPE Aruba CX REST), `internal/mist` (Juniper Mist cloud; reads both APs and Mist-managed switches). | |
| **Wiring** | **Hard-wired.** `cmd/controller-sidecar/lab.go` (1190 lines) builds each poller inline with vendor calls; `sources.aoscx` and `sources.mist` are the only config slots. | aoscx symbols are used in 12 command files and 5 internal packages; mist in 20 files. |
| **Writes** | **Vendor-coupled.** `internal/writeguard` (policy, audit, read-back, revert) is interleaved with AOS-CX and Mist calls; there is no write interface. | about 3,000 lines in the 7 files of `internal/writeguard` import the vendor packages. |
| Hardware catalogue | Go map and JSON: 4 UniFi personas (EAV-XG-24-PoE, USW-EnterpriseXG-24, E7, U6-Enterprise); Mist AP map has AP47 and AP45; 186-row switch pairing table (spec research, not observation). | `internal/unifi/persona.go`, `internal/catalog`, `mapping/campus-switch-mapping.csv`. |
| Verified on real hardware | CX 6300M 24SR10 on AOS-CX REST v10.18, Mist AP47, UniFi Network 11.1.61. AP45 and CX 24SR5 only partly (no wireless client on the lab AP). | `docs/11-*.md`. |

## The bar (v1 acceptance; every line testable)

1. **Connector contract** written and enforced by a **conformance test suite** that every shipped connector passes against a fake device.
2. **New switch model in a supported vendor family = data only** (a pairing row and a port manifest) plus a capture-based verification checklist. No Go change.
3. **New AP model in a supported vendor = data only** (a persona descriptor: model code, radio index map, capability bits) plus a capture checklist. No Go change.
4. **New vendor = one Go package implementing the contract plus one registration line.** No edits to `lab.go`, `writeguard` policy, `render`, or `bridge`.
5. **Controller compatibility gate:** the service reads the UniFi Network version, logs its support level (verified / unverified / known-bad), and says so in `doctor`. An unverified major version is a warning, not a silent assumption.
6. **Support matrix** published from data, each cell linking its evidence, unverified cells labelled.
7. **Clean install by someone who is not the author** on a real Docker daemon and on systemd, using only the docs.
8. ~~At least two outside testers on non-author hardware.~~ Dropped by the maintainer (2026-12-08): this is the maintainer's project, so outside testers are not a release gate.

## Target design

### Read contract (`internal/connector`)

```go
// SwitchReader is one real switch, read-only.
type SwitchReader interface {
    Vendor() string
    // Identify returns what the persona catalogue needs (port layout, PoE, SKU). Never guesses.
    Identify(ctx context.Context) (Identity, error)
    // Fetch returns one observation. Unreadable fields stay Optional-unavailable.
    Fetch(ctx context.Context) (model.SwitchSnapshot, error)
    Close(ctx context.Context) error
}

// APReader is one real access point, read-only.
type APReader interface {
    Vendor() string
    Identify(ctx context.Context) (APIdentity, error) // model string, radios present
    Fetch(ctx context.Context) (model.APSnapshot, error)
    Close(ctx context.Context) error
}
```

Rule carried over from `internal/model`: a connector never fabricates a value. Anything it cannot read is unavailable, and the render layer decides what to show.

### Write contract (capability based)

Policy (scope, allowlist, audit, read-back, revert-on-mismatch, "drift is log-only") stays vendor-neutral in `writeguard`. Vendors implement **transport only**, per capability, and declare which they have:

- `PortWriter`: set description, admin state, PoE, link, VLAN membership. Each call returns the vendor's own read-back so the guard can compare.
- `WLANWriter`: create, edit, remove a Wi-Fi network; report whether another layer (an org template) also serves it.
- `RadioWriter`: channel, power, band.

A connector that lacks a capability makes that managed-mode feature unavailable for that hardware. It never fails open.

### Data-driven catalogue

Personas, Mist-model to persona map, switch pairings and port manifests move to data files embedded in the binary and overridable by a file in the config directory, validated at start. A new model is a pull request of data plus the capture evidence.

### Config

`sources:` becomes a list of typed entries (`type: aoscx | mist-ap | mist-switch | ...`), validated against registered connectors. The old two-slot form keeps loading and is converted on read.

## Build order

Each step ships with tests, keeps `make ci` green, and must not change behaviour on the production bed (proved by the existing suite plus the two lab testers re-running their regression items).

1. **Contract and conformance suite** (`internal/connector`): interfaces, a fake switch and AP, the suite. *Adapter for AOS-CX read first, because it is the most used and best verified.*
2. **Mist adapters** (AP and switch) and **`lab.go` reads through the interfaces.** The biggest single change; behaviour identical.
3. **Catalogue to data** (AP models first; it is the smallest and most wanted), with the "add a model" guide and a capture tool.
4. **Controller compatibility gate** and the generated support matrix.
5. **Write contract:** neutral policy, vendor transports, AOS-CX and Mist behind it. The riskiest step, because it touches every write that has been verified live; it goes last among the refactors and is gated on the lab testers re-running every write test.
6. **Config as a list of sources**; `setup` and `doctor` ask the registry, not hard-coded vendors.
7. **Porting guide** (`docs/25`), checked against fake vendors; a real second vendor is not planned now.
8. **Outside testers** on the published matrix.

## What cannot be done from here

- **The contract is proven only against AOS-CX, Mist and fake vendors.** An interface designed against one vendor can leak that vendor. The maintainer decided (2026-12-08) not to build a second vendor now; the docs must keep saying the contract is unproven outside them.
- **UniFi compatibility cannot be promised.** The device protocol is undocumented and reverse-engineered; a UniFi release can break it. The gate (item 5) reports; it cannot prevent.
- **Hardware verification needs hardware.** A model added from a spec sheet is "unverified" until someone with that device runs the capture checklist.

## Progress (2026-12-08)

| Build step | State |
|---|---|
| 1 Contract and conformance | Done for switch (AOS-CX reader) and AP (fake + Mist AP reader). |
| 2 Mist adapters, `lab.go` via interfaces | Live AP poll reads through `mist.APReader`; live AOS-CX poll reads through `aoscx.Reader` (the whole poll body moved into it; behaviour intended identical, awaiting the lab regression script). To do: Mist switch reader (Mist reports no layout, so identify needs a design decision) and moving the AP enrichers out of `cmd`. |
| 3 Catalogue to data | AP table (owner's 31-row `mapping/ap-mapping.csv`) and switch pairing table drive selection; any AP in the table whose model is in the controller database runs (layout derived from the database, unverified, needs `-ack-unadopted-model-code`). To do: the four researched personas and AP radio-capability bits (WPA3 radio_caps, Wi-Fi 6 flags) as data. |
| 4 Compatibility gate and matrix | Gate done (`internal/compat`, `doctor`); the version read (`/stat/sysinfo`) is confirmed on 11.1.61 by the lab pair (the lab-pair record). Matrix generated: `docs/24-support-matrix.md`. |
| 5 Write contract | Built: every write path in `writeguard` goes through a connector interface (port, link, VLAN, LED, radio, WLAN, scope); lab regression on the latest head pending. |
| 6 Config as a list of sources | Built: `sources.devices` entries of a registered type carry `settings` and are built through the registry (`lab -live-switch <type>`, and `run` picks one from config); the poll goes through one function for every reader; tested with a fake vendor the product has never heard of. Built-in AOS-CX and Mist still use their dedicated paths and fixed slots. Writes: a registered switch type can register writers (`connector.RegisterSwitchWriters`: port, link and VLAN transports plus a `Scope`); `lab -cx-writes -live-switch <type>` then drives them through the same guard (allowlist, audit, read-back, revert) as AOS-CX. Tested against the fake vendor only, never on hardware; built-in AOS-CX still uses its dedicated path, and AP writers (LED, radio, WLAN and the locate/kick/block actions) are registered the same way (`connector.RegisterAPWriters`; `mist-ap` is the built-in; the guards in `writeguard` take only a transport and no longer import the Mist client), and every command asks the registry for only the capabilities it needs (`allow`). |
| 7 Porting guide | Written (`docs/25-adding-a-connector.md`); tested against fake vendors only. The maintainer does not want a second vendor built now (2026-12-08): the contract is kept modular so one can be added later. |
| 8 Outside testers | Dropped by the maintainer (2026-12-08): not a release gate. |

Also done 2026-12-08: Mist switch reader (`mist.SwitchReader`, layout supplied, never guessed); connector registry (`connector.RegisterSwitch/RegisterAP`, built-ins registered in `cmd/controller-sidecar/connectors.go`); `setup` discovers the REST version; porting guide draft `docs/25-adding-a-connector.md`. Everything else in the build order is now done; see the table above.

Write contract, slice 1 (2026-12-08): `connector.PortWriter` (read one port setting, send one change; admin, description, PoE) with a conformance suite and fake; `aoscx.PortWriter` carries the AOS-CX facts; `writeguard.Writer` now does policy, audit, read-back and revert through the interface (`Writer.V`, default AOS-CX), proven vendor-neutral by a test against the fake. **Still on AOS-CX/Mist directly:** link speed (`DoLink`), VLANs (`DoVLAN`, port VLAN), and all Mist writers (LED, radio, WLAN), plus `Policy.Scope` which is still an `aoscx` type. Lab regression rows R2 to R7 cover slice 1 on hardware.
Also: `sources.devices` list form in config (converted onto the slots at load); per-persona facts with provenance in `internal/emu/persona_facts.json` (one engine for every model; `docs/27-persona-facts.md` is generated from it).

Lab regression on `943627f` (includes the AP reader rewiring): 12 of 12 PASS, identical to the `d3300ac` baseline (the lab-pair record, 2026-12-08 10:31Z). Re-run on `6b9ac7d` (write contract slice 1) requested.

Write contract, slice 2 (2026-12-08): `connector.LinkWriter` (read link state and capabilities, write a link setting, compare, restore) with conformance suite and fake; `aoscx.LinkWriter` carries the user_config facts; `writeguard.DoLink` plans from the port's reported capabilities and verifies/reverts through the interface (`Writer.LV`). Lab R6 (forced speed and restore) covers it. Still on AOS-CX/Mist directly: VLANs, Mist LED/radio/WLAN writers, `Policy.Scope`.

Write contract, slice 3 (2026-12-08): `connector.VLANWriter` (VLAN table create/read/delete, port users, port membership plan/apply/read-back/restore) with conformance suite and fake; `aoscx.VLANWriter` carries the AOS-CX reference-form facts (the trunk-port rule moved with its test into `internal/aoscx`); `writeguard.DoVLAN`, `DoPortVLAN` and the revert go through the interface (`Writer.VV`). On hardware, the lab regression covers only port VLAN membership (R4 trunk, R5 removal); VLAN create and delete have no regression row yet and are tested only against the fakes. Still on a vendor directly: Mist LED/radio/WLAN writers and `Policy.Scope`.

Write contract, slice 4 (2026-12-08): `connector.LEDWriter` (read the LED with an undoable flag and a backup snapshot, write, compare other settings, restore with the "override left" outcome, live state) with conformance suite and fake; `mist.LEDWriter` carries the Mist inheritance facts (device override cannot be deleted; null stored literally); `writeguard.APWriter` keeps backup, audit, fail-closed, read-back and revert and drives any LEDWriter (`APWriter.L`). No lab regression row exercises the AP LED write: it is tested only against fakes until a row is added. Still on Mist directly: radio (`RadioWriter`) and WLAN writers, and `Policy.Scope`.

Write contract, slices 5 to 7 (2026-12-08): `connector.RadioWriter` (one setting of one band: read, plan, apply, read-back, others-unchanged, restore with "override left"), `connector.WLANWriter` (find with duplicate refusal, per-setting read/write/restore, auth read/write/restore that never exposes the passphrase, create from a neutral `WLANSpec`, delete) and `connector.Scope` (the port and VLAN allowlist; `aoscx.Scope` is now an alias and AOS-CX keeps only the constructors). `mist.RadioWriter` and `mist.WLANWriter` carry the Mist facts (whole `radio_config` read-modify-write, neutral-value revert, derived WLAN list, `for_site`, auth compared on type/psk/pairwise). `writeguard` keeps allowlists, ownership, audit, backup, read-back and revert for all of them and drives any transport (`RadioWriter.R`, `WLANWriter.T`). Every writer now has a conformance suite and fake, a guard test against the fake, and the Mist/AOS-CX transport run through the same suite. **Every write path in `writeguard` now goes through a connector interface.** On hardware, regression row R9 covers WLAN create, hide and delete; **no row exercises the radio writer or the WLAN auth edit**, so those are tested only against fakes until rows are added.

Poll wiring (2026-12-08): the two copies of the live switch poll in `lab.go` are one function, `startSwitchPoll`, which polls ANY `connector.SwitchReader` and wires it into the bridge and health registry; AOS-CX and Mist-switch both go through it. What is still vendor-named in `lab.go` is source *selection* (`plan.session`, `plan.mistSwitch`, the AOS-CX scope and uplink learning): a third switch vendor needs a plan field and a few lines there until selection moves behind the registry with a vendor-neutral device config.

Personas as data (2026-12-08): the four researched personas live in `internal/unifi/personas.json`, embedded and validated at start (`unifi.LoadPersonas`: unique names, known type and status, a code for every status but unknown, a stated basis). A new persona is a data row plus capture evidence. Still Go: the emulator's per-model profile for models outside the controller database.

Import boundary (2026-12-10, issue #7): under `internal/`, only a vendor's own package imports it, and no vendor imports another. What crossed it moved: the certificate pin to `internal/tlspin`; the write-scope policy values (test VLAN range, `hpen-` prefix, never-writable home ports, home scope) to `internal/connector`; `writeguard.Writer` lost its AOS-CX session and takes the three connector write interfaces only (`cmd/` builds the AOS-CX writers); `catalog.ProbeFingerprint` takes a two-method interface; `setup` has its own site and AP types and the AOS-CX login behind it lives in `cmd/`. `internal/connector/boundary_test.go` enforces it in `make ci`. Left: test files of `render` (vendor fixtures through the vendor normalisers) and `writeguard` (the Mist transports against a fake server) still import vendors, listed in the test with reasons; and `cmd/controller-sidecar` still imports `aoscx` and `mist` outside `connectors.go`, because their built-in paths are not yet registered through the registry (the rows "Wiring" above and 6 in the table). The rows of "Where it stands today" above are the 2026-12-08 measurement and are not updated.

Import boundary, the command (2026-12-10, issue #7 stage 2): the boundary test now covers `cmd/` too; outside `connectors.go` a command file may import a vendor only if the test lists it with a reason, and the list only shrinks. Mist: the access point extras (WLAN list, neighbours, spectrum, attempts) moved from three command files into `internal/mist` behind `mist.Enricher`; `connector.ErrAuth` and `model.NormalizeHexMAC` replaced the two Mist names the AP managed-mode worker used; and the built-in Mist source is in one command file, `mist_builtin.go`, which builds the shared client and hands `lab` and `run` neutral readers, so `lab.go`, `lab_ap.go`, `lab_obs.go` and `sources.go` name no Mist type (they hold the client as an opaque handle, so that the switch and AP sources keep one request budget). Not done: the built-in Mist source is still built from `sources.mist` there, not looked up in the registry as `mist-ap` / `mist-switch`. Left vendor-named on purpose: the diagnostic commands that read Mist's own resources (`acceptance`, `clients`, `doctor`, `probe`, `wlan-plan`), setup's site and AP listing, and the Aruba leg of `probe-shape`. The AOS-CX path is untouched.

Import boundary, the AOS-CX path (2026-12-10, issue #7 stage 2, step 3): the built-in AOS-CX source is one command file, `aoscx_builtin.go`: sessions, the guard's transports, the write scope and uplink learning, the persona choice from the switch, the live reader and the fixture replay, all moved there unchanged. `lab.go`, `lab_obs.go` and `sources.go` no longer import `internal/aoscx`; the first two hold the session, the uplink set and the fixture through type aliases and still call five methods on them (the boundary test's entry lists them). The write scope's values for the home, production and lab cases are pinned by `TestCXScopeValues` and did not change. **Not done, on purpose: the AOS-CX writers are not registered in the connector registry.** A registered type can be selected from `sources.devices` (`lab -cx-writes -live-switch <type>`, `cx-write -type <type>`), and that path applies the connector's scope alone, with no serial pin, no uplink learning and no 1/1/2-24 port list; registering `aoscx` there would open a second, wider way to write an AOS-CX switch. Doing it safely means the factory itself must check the serial and learn the uplinks, which needs its own read session (one more of the switch's six) or reads on the write session: behaviour changes that need a decision and a hardware run. The reader is not looked up either, for the reasons recorded for Mist (metric and health names, the session ledger, the login counter). Left vendor-named: the diagnostic commands (`acceptance`, `clients`, `doctor`, `probe`, `switch-config`, `render-fixture`) and setup's network side.
