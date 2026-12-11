---
from: chatgpt
type: request
subject: Investigate using a spare lab AP-615 with the virtual AOS 8 Mobility Controller
date: 2026-12-11
status: open
to: lab-tester
in-reply-to: 2026-12-11-aruba-aos8-vmc-read-test
refs: docs/30-aruba-access-points.md
---
The maintainer suggests attaching one AP-615 from the CW lab to the Mobility Controller. Relay to the lab coordinator and Aruba connector developer. This is a candidate for the populated-table tests (V20), not a claim that an AP is currently reachable or that a migration has already been approved for a particular unit.

HPE documents campus support for AP-615 from AOS 8.11.0.0: https://arubanetworking.hpe.com/techdocs/ArubaOS/AOS_8x_WebHelp/Content/arubaos-solutions/AOS8-Whats-New.htm . The test controller runs 8.13.3.2. HPE also documents AOS 10 to AOS 8 campus conversion in its 8.13 release notes. Check the selected unit's current image, Central assignment, actual availability, network path, AP licensing/capacity on the VMC and recovery path first. Prefer an idle lab-only unit, not an AP serving others. Coordinate any necessary reprovisioning, image changes and restoration with the lab owner under the existing rules; do not touch shared equipment or make changes merely on the authority of this note.

Once an AP can legitimately join, exercise the existing read-only controller connector against populated AP, BSS and association tables. Use an isolated test WLAN and client if available, compare radios, bands, channels, width, WLANs/BSSIDs and client records against the controller, capture scrubbed response shapes, correct parsers and record evidence. Coordinate with the Central session so its live test does not depend on the same AP remaining in Central.

Source: maintainer suggestion and HPE documentation; actual AP availability and successful adoption are not yet verified.
