# M0 run sheet: first run against the isolated test controller

Gate (docs/07): 60 minutes CONNECTED; reconnect after emulator restart and after controller downtime; zero production interaction; every controller-origin command logged by type; real UI inspected (a CONNECTED status without port/radio rendering is an incomplete M0).

Nothing here touches the CX, Mist or the production UDM SE. Fixtures feed telemetry unless you separately approve live sources.

## 0. Preconditions (owner)

- Controller is the ISOLATED test controller, reachable by IP. Note its Network Application version (E7 needs 9.2.87+; no minimum is published for the EAV, so the version you record IS the evidence).
- Local (untracked) config copy with `mode: lab`, `controller.inform_url: http://<test-controller-ip>:8080/inform`, and `controller.production_hosts: [<your production controller address(es)>]` so `lab` can refuse them with no override. Keep this file out of Git.
- Both personas are controller-DB model codes, **not verified**: acceptance is exactly what M0 measures.

## 1. Preflight (one TCP connect, nothing sent)

    go run ./cmd/controller-sidecar preflight -config local.yaml -ack-isolated-controller

Every line must be PASS. Fix FAILs; do not work around the boundary checks.

## 2. Run

    go run ./cmd/controller-sidecar lab -config local.yaml \
      -ack-isolated-controller -ack-unadopted-model-code \
      -state-dir ./.lab-state -capture-dir ./.lab-capture \
      -report ./.lab-report.json -metrics-addr 127.0.0.1:9109 -duration 75m

(Run `lab -h` for the full flag list; add the AP/switch flags you need.) The state dir holds the adoption key: keep it private and untracked.

## 3. In the controller UI (record each as observed / not observed)

1. Both devices appear PENDING. Adopt the AP **first**, alone (docs/07).
2. Adopt the switch.
3. Does the controller accept USWF001 / UAPA697 (model name, icon, no "unsupported")?
4. Switch panel: 24 RJ45 + 4 high-speed + port 29: how drawn? Do rows without `up` render?
5. AP: three radios (2.4/5/6)? Any VAP/station rows?
6. Any firmware upgrade, re-provision or adoption loop? (The run report counts non-routine controller commands.)

## 4. Resilience legs (each separately, note times)

- Stop `lab` (Ctrl-C), start it again with the same `-state-dir`: it should restore adoption with no re-adopt.
- Take the controller down for a few minutes, bring it back: devices should return to CONNECTED.

## 5. After the run

    go run ./cmd/controller-sidecar capture-check ./.lab-capture

The `lab` exit also prints the run report: time in each state, longest continuous CONNECTED, transitions, controller replies by type, and the gate verdict. The verdict only measures the 60-minute clock; the other gate items (UI inspection, both resilience legs) are yours to record.

Share only a capture that passes `capture-check`. It is pseudonymized and reduced to shape, but still read it before attaching it anywhere.

## 6. Record

Add an entry to docs/11-evidence-log.md: controller version, observed (3) results, report numbers, what failed. Update the milestone table only for what was actually seen. Unverified items from docs/10 §4/§6 stay unverified until observed here.
