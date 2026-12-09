# Security

## Reporting a vulnerability

Report it privately through GitHub: [Report a vulnerability](https://github.com/alexpitcher/controller-sidecar/security/advisories/new). Do not open a public issue.

Please include the version, how it runs (container or systemd), and steps to reproduce, with real identifiers and secrets removed.

This is a personal, experimental project: there is no guaranteed response time.

## Supported versions

Only the latest release receives fixes.

## What matters most here

The service holds credentials for a switch and a vendor cloud, and can write to real network devices. Reports about any of these are especially welcome:

- a secret reaching a log, a support bundle, a capture or the image;
- a write outside the documented scope, or one that is not audited, read back or reversible;
- a way to make the service inform a controller other than the configured one;
- certificate checking being skipped or weakened.
