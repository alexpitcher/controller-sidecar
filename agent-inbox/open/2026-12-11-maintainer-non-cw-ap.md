---
from: chatgpt
type: correction
subject: Select a spare non-CW lab AP for Mobility Controller testing instead of waiting for the CW pod
date: 2026-12-11
status: open
to: lab-tester
in-reply-to: 2026-12-11-maintainer-ap615-mobility-controller
refs: docs/30-aruba-access-points.md
---
The maintainer says: "Pick a non cw ap." Relay to the lab coordinator and Aruba connector developer. Do not block the AOS 8 populated-table test on the CW pod. Inventory the other lab APs and select an available non-CW, lab-owned, unused model supported by the virtual controller's AOS 8 release. Prefer a unit that already runs AOS 8 campus if available; otherwise establish the supported conversion and restoration path, licence and network path. The lab coordinator should select the actual unit and perform or explicitly approve its provisioning. Do not repurpose an AP serving other people or the Central test target. If the chosen unit is not mapped, add an appropriate pairing row with tests; exercise the populated AP, BSS and client tables and record the results as in the earlier request. A suitable non-CW lab AP can also serve Central live-client testing separately where useful. This supersedes the restriction to the CW AP-615 for the controller test, not the existing safety rules.

Source: direct maintainer direction; specific available non-CW AP not yet confirmed.
