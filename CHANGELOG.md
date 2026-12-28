# Changelog

## [0.9.0-alpha.3](https://github.com/zainazeem/peerway/releases/tag/v0.9.0-alpha.3)

- Force-quitting the Mac app now stops its bundled agent and networking helper. The app recovers when the agent crashes.
- Added [verifiable builds](docs/setup.md#verify-downloads), signed multi-platform images and SPDX inventories. The Apple silicon app remains ad-hoc signed and unnotarized.
- Restricted lock file handling and limited daemon service tests to saved destinations.
- Updated Go, Hysteria, the desktop dependencies and build tools. Pinned Docker build images by digest.
- Added regression coverage for invitations, configuration, controller permissions, TCP framing and Mac process cleanup.

[Compare releases](https://github.com/zainazeem/peerway/compare/v0.9.0-alpha.2...v0.9.0-alpha.3) · [Upgrade instructions](docs/setup.md#state-and-upgrades)

## [0.9.0-alpha.2](https://github.com/zainazeem/peerway/releases/tag/v0.9.0-alpha.2)

- Web addresses include the service and host names. Older bookmarks still work. Browsers treat the new address as a separate site, so you may need to sign in again.
- Closing the Mac window keeps shares running in the menu bar and removes the Dock icon. Reopening the window restores it.
- Updated Go, networking libraries and frontend dependencies. The container now uses Wolfi and retains the same state mount and user ID.
- Added a [Linux client guide](README.md#on-the-receiving-linux-machine) and [public security reporting](SECURITY.md).

[Compare releases](https://github.com/zainazeem/peerway/compare/v0.9.0-alpha.1...v0.9.0-alpha.2) · [Upgrade instructions](docs/setup.md#state-and-upgrades)

## [0.9.0-alpha.1](https://github.com/zainazeem/peerway/releases/tag/v0.9.0-alpha.1)

- First public alpha with one-use invitations, per-device revocation and direct connections to individual web apps and TCP services.
- Added the Apple silicon desktop app, remote host administration, Linux packages and a multi-architecture Docker image with an Unraid template.
