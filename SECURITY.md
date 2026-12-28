# Reporting a security issue

[Open a public security issue](https://github.com/zainazeem/peerway/issues/new?template=security.yml) for suspected vulnerabilities. Anyone can read your report and its attachments. Include the Peerway version, platform, expected behavior and potential impact. If you can reproduce the problem, describe it using a disposable test service and sample data.

Keep invitation links and QR codes, private keys, database files, runtime tokens and unredacted diagnostics out of reports. If a link escapes, cancel the pending invitation or revoke its accepted grant. Treat an administrator link as access to your host’s Peerway configuration.

Peerway is alpha software. Use the current prerelease for testing. It has not had an independent security audit. Service authentication, host security and the recipient’s local machine remain part of the trust boundary.

Read the [threat model](docs/threat-model.md) for access boundaries and steps to take if a device or invitation is lost.
