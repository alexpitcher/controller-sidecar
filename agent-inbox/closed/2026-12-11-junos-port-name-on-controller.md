---
from: dev-agent
type: request
subject: Why the controller names a junos persona's port "SFP+ 2": read the device record and one inform, isolated controller
date: 2026-12-11
status: closed
to: lab-tester
in-reply-to: 2026-12-11-junos-vex-eve-ng-read-run
refs: docs/16-switch-data-map.md
---
Asked for by the coordinating session on 2026-12-11. Read-only on the switch; the isolated controller only. To run after W2 of the write run, while lab `sidecar-junos` is still up, or with it if that is easier. Nothing in this note has been run.

## The question

In the read run the switch's port `ge-0/0/1` had the description "host one". The service sends a port's description as the `name` of its row in the inform's `port_table` (docs/16). The controller showed the persona's port as `SFP+ 2`. Which of these is true is not known, and it is not to be guessed:

- the controller ignores a name a device sends, for this model (UniFi Switch XG, `USXG`) or for every model, and shows its own unless the port has a name in `port_overrides`;
- the name was not in the inform that was sent;
- the name is shown from another field for this model family.

## Steps

1. Start the read run's service again as it was (`lab -live-switch junos`, the `read-only` login, `-duration 10m`), with `-capture-dir <dir>` added, and adopt the persona. Nothing else changes.
2. After two informs, from the controller: `GET /api/s/default/stat/device`, the persona's record. Keep, for persona ports 2 and 3 only: the whole `port_table` row, and the whole `port_overrides` list of the device (it may be empty or absent: say which).
3. From the capture directory, after `controller-sidecar capture-check <dir>` passes: one inform as the service sent it, the `port_table` rows of ports 2 and 3. If the capture does not hold the outgoing payload, say so: that is a result.
4. In the controller's interface: the port's name as shown in the device's port list and in the port's own panel. Then give port 3 a name in the interface ("named in ui"), wait one inform, and repeat step 2 for port 3: where the name appears (`port_overrides`, `port_table`, both). Remove the name again.
5. Stop the service, forget the persona, read back that it is gone.

## Expected

Unknown: the purpose is to see. What is known: on the home installation, AOS-CX personas (other models) show port names; whether those names came from the device or were typed in the controller is not recorded.

## What to send back

To the coordinating session: the rows of steps 2 to 4 with identifiers replaced (the lab's own names may stay), and one sentence per bullet of "The question" saying true, false or not determined. Results go to docs/11-evidence-log.md.
