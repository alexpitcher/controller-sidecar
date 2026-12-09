# Contributing

Thanks for looking. This is an experimental project with real hardware on the other end, so a few rules are stricter than usual.

## Before you start

- **Bugs, hardware reports and feature requests** go in [issues](https://github.com/alexpitcher/controller-sidecar/issues/new/choose). Every issue uses the same four sections (Summary, Steps to reproduce, Expected, Actual); one that does not is labelled `invalid` automatically.
- **Security problems** are reported privately: see [SECURITY.md](SECURITY.md).
- **Ran it with hardware that is not marked verified?** A hardware report is one of the most useful contributions: it is how a pairing in the [support matrix](docs/24-support-matrix.md) moves from "spec sheet" to "seen working".

## Making a change

```sh
make ci        # gofmt, vet, race tests, identifier/secret scan; needs Go 1.24 or newer
```

- Run `make ci` before every commit that touches code, workflows or config. A documentation-only change needs `make scan`.
- [AGENTS.md](AGENTS.md) is the guide to the repository layout, to adding a switch or access point vendor, and to the rules below in full.
- Open a pull request against `main` and fill in the template.

## Rules that are not negotiable

- **No real identifiers or secrets** in code, fixtures, docs, issues or pull requests: MAC addresses, serials, IP addresses, SSIDs, client names, tokens, passwords. `make ci` scans for them.
- **Writes to a real device go through `internal/writeguard` only**: scoped, dry run first, audited, read back, reversible.
- **Report what you saw.** Anything not run on real hardware is labelled unverified. "Not observed" is a valid result; an unverified "pass" is not.
- **Do not invent** model support, API response shapes or statistics. Protocol and vendor claims follow [docs/SOURCES.md](docs/SOURCES.md).

## Conduct

Participation is under the [code of conduct](CODE_OF_CONDUCT.md).
