# Getting help

Start with the [setup guide](docs/setup.md) and [troubleshooting](docs/setup.md#troubleshooting). For connection problems, check the following on both devices.

1. Make sure the host can reach the target service and both Peerway agents are running. A **Ready** share connects when you open it.
2. Test on the same network, then on another network if possible. Peerway needs a direct UDP path. Some networks block it.
3. Record the version and platform of each device, the service type and the error message. Use the desktop diagnostics or `peerway diagnostics` for details.

## Where to ask

- [Ask a question](https://github.com/zainazeem/peerway/issues/new?labels=question) about setup or compatibility.
- [Report a bug](https://github.com/zainazeem/peerway/issues/new?template=bug.yml) with steps to reproduce.
- [Request a feature](https://github.com/zainazeem/peerway/issues/new?template=feature.yml) by describing the task you want to accomplish.
- [Report a security issue](SECURITY.md) if you suspect unauthorized access or exposure.

**GitHub issues and attachments are public.** Redact addresses, device names and personal information. Keep invitation links, QR codes, keys, tokens, raw logs and databases private. If you exposed an invitation, cancel it immediately or revoke the resulting grant on the host.
