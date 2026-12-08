# Production readiness: what is real, what is not (owner rule: no placeholders)

Status 2026-12-07 (updated 23:00Z): **deploy is on hold by the maintainer until every row below is closed or accepted by him in writing.**

| # | Item the controller receives | Source today | Status |
|---|---|---|---|
| 1 | AP VAP BSSIDs | Real client BSSIDs, remembered across restarts (`ap-bssids-<ap>.json`). A WLAN/band never seen with a client is **not reported** (warning logged). The invented address is gone (D-096). | Closed in code. BSSID = radio base MAC + the WLAN's slot, learned from a client on any band (D-104). Cost: a WLAN no client was ever on is still not reported. |
| 2 | `fw_caps = 3` | Built-in constant. The controller tests none of those bits, so it is equivalent to 0, but it is not a measured value. | **Captured by agent 1** for UAPA697 (`-402850113`), U7 Pro, U6-LR, UDM; not yet applied (needs a lab A/B on adoption). Switch persona value not captured. |
| 3 | `is_11ac: true` on 5/6 GHz radios | Proven on AP47 / controller 11.1.61: without it `ieee_mode 11naht40` on both bands, with it `11naht80` (#3, 17:12Z). | **CLOSED by evidence.** Keep. |
| 4 | `media` strings (`2.5GbE`, `SFP+`...) | Set from the derived layout; the lab owner saw no visible effect. | Open, cosmetic. |
| 5 | Topology line between switch and AP | AP `if_table` (Mist eth0) + `lldp_table` (switch persona, Port N from the MAC table) (D-104). Lab measured WIRED edge on 11.1.61. | **CLOSED live** (the test-bed record, 22:45Z): UDM SE → switch → AP chain renders; the switch needed an `if_table` (D-119). |
| 6 | `poe_current` | Milliamps, two-decimal string (UniFi UI shows mA; AOS-CX measures A). | Closed in code (D-104). |
| 7 | setstate `port_overrides` field names (`poe_mode`, `forward`) | Community-sourced. The system_cfg path (names, PoE, VLANs, link) is verified live. | Open for the setstate path only. |
| 8 | Persona port numbering for non-24-port switches | Verified on the EAV-XG-24 only; other pairings are from a spec table, untested. | Accepted only for hardware that is not the maintainer's. |
| 9 | `wifi_caps` / `wifi_caps2` (unlocks the scan buttons) | Copied from a real U7 Pro XG on the maintainer's controller; the E7's own value was never captured. | Open: works on 11.1.61 (scan buttons, Environment tab); labelled borrowed. |
| 10 | Client `satisfaction` (WiFi Experience) | **Derived** from signal and retry share (D-116), not a vendor value; Mist has no per-client equivalent. | Open by design: visible estimate, one function (`stationSatisfaction`), easy to turn off. |
| 11 | Radio `satisfaction`, neighbour security/`wpa` | No source in Mist data. | Absent (not sent), not invented. |
| 12 | Neighbour age and width | Age sent as 20 s once per new Mist sighting; widths above the screen's maximum are shown at the maximum (D-114). | Accepted: understated width, last-seen up to minutes fresher than Mist's. |
| 13 | Client activity / Network performance / retries history | Accumulated from Mist per-client counters per VAP; start at 0 at each service start (D-113). | Closed in code, verified live. |
| 14 | 2.4 GHz channel 1 in the spectrum table | Mist's rrm/current band endpoint omits channels from individual sweeps (the AP's own serving channel most often); the table was rebuilt from each sweep, so a channel vanished whenever Mist left it out. The earlier notification-timing fix (second connected inform) stays, but was not the cause (lab diagnosis, the test-bed record, 2026-12-08). | Fixed: a channel stays for 30 minutes after Mist last returned it (`TestSpectrumKeepsAChannelMistLeavesOutOfOneSweep`). Not yet re-measured live. |
| 15 | E7 card: 6 GHz row, MIMO 2x2/4x4/4x4, Wi-Fi 7 | `support_wifi6e`, MIMO bits, `is_11ax/be` (D-117). The 2.4 GHz 2x2 is from the Ubiquiti spec page, not the AP47's real chain count. | Closed live; 2.4 GHz MIMO is the persona's, not measured on the AP47. |
| 16b | Household Wi-Fi networks (IoT, main) | UniFi is the source of truth (D-122): site-level copies created 17 s after the org template was detached; pause/enable round trip 11 s and 15 s; all 8 clients seen in Mist within 0.5 s of the create (to be confirmed by association time). | **CLOSED live** (the test-bed record, 23:40Z); lab-pair edge cases (edit after takeover, kill mid-takeover) not yet run. |
| 16 | Device names in the controller | Opt-in rename of the two personas to real hostnames when unnamed (D-118, D-120). | **CLOSED live** (the test-bed record, 22:55Z): both personas renamed with read-back; an owner-set name was kept; no repeat writes. |

Rules: a field is either measured from the real device, or learned from the network, or absent. Anything else is on this list with a name next to it.

## Found by the labs on 2026-12-07 and fixed (D-098)
- Port name / PoE changes undone in UniFi while the service was stopped were not reverted at restart: the last controller state is now saved (`cfg-managed-state.json`) and diffed at start (non-lab-owned switch).
- A SIGKILL leaves REST sessions open on the switch; after enough of them the start died with a bare `HTTP 401`. The 401 now names the session limit and the CLI fix, and start-up retries with backoff for 10 minutes instead of exiting. Sessions a killed process left are now logged out by the next start (session ledger, D-103). Still true: one process opens up to 4 sessions (reader, writers) of the switch's 6.
- A native VLAN already in place was rewritten at every start: now "nothing written".
- A forced speed already set is logged "already set" at start.
- The restore-speed recovery waits up to 90 s (+15 s once up) for the link before comparing.
- Setup wording contradicted the runbook, and the runbook assumed a binary, systemd, sudo and the inputs: both rewritten.

## Owner decisions
- Drift while running: corrected at start only (D-101). Known and accepted for now; a periodic check or a drift log can be added later.
