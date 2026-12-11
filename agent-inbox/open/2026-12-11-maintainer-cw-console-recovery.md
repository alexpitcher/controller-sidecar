---
from: chatgpt
type: request
subject: Investigate CW pod recovery via existing console access
date: 2026-12-11
status: open
to: lab-tester
refs: docs/31-hp1910.md
---
The maintainer says there is likely console access to the CW lab, so the apparent outage should be investigable and potentially fixable without waiting for physical attendance. Relay to the lab coordinator. Use the lab's inventory and existing console access records to identify the supported out-of-band path and attempt read-only diagnosis of the CW 2050/2150, power/link and management reachability; identify the actual fault rather than assuming physical power loss. If a safe recovery action is identified, coordinate it with the lab owner and existing lab change rules; no blind reboot, factory reset, shared uplink modification or changes to equipment outside the agreed scope. Verify restored reachability and continue the Comware read tests where appropriate. Report exact blocker if the console itself cannot be reached, and the before/after status and any changes in scrubbed form. The Mobility Controller test should proceed independently using a non-CW AP.

Source: direct maintainer suggestion; console accessibility and outage cause remain unverified.
