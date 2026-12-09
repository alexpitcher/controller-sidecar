## What this changes

<!-- One or two sentences. Link the issue: "Fixes #123". -->

## How it was checked

<!-- Commands run and what you saw. Say what was NOT run on real hardware. -->

- [ ] `make ci` passes (or `make scan` for a documentation-only change)
- [ ] No real MAC addresses, serials, IP addresses, SSIDs, client names or secrets in the diff
- [ ] Anything not run on real hardware is labelled unverified in the docs
- [ ] If it writes to a real device: it goes through `internal/writeguard`, and the write scope in the README still holds
