![Peerway — Self-hosting without public discoverability](docs/assets/peerway.svg)

# Peerway

[![Checks](https://github.com/zainazeem/peerway/actions/workflows/checks.yml/badge.svg?branch=main)](https://github.com/zainazeem/peerway/actions/workflows/checks.yml) [![Release](https://img.shields.io/github/v/release/zainazeem/peerway?include_prereleases&label=release)](https://github.com/zainazeem/peerway/releases) [![License](https://img.shields.io/badge/license-MIT-4056d1)](LICENSE)

[Install](#install) · [Share a service](#share-your-first-service) · [Mac client](#on-the-receiving-mac) · [Linux client](#on-the-receiving-linux-machine) · [Get help](SUPPORT.md)

Share a self-hosted web app or TCP service by invitation. Only paired devices can reach it through Peerway.

Want to share your home photo library with a family member? Send them a one-use invitation. They open the library through Peerway on their device. You can revoke that device’s access at any time.

Both devices run Peerway. You don’t need a public URL, port forwarding, a shared VPN, or a Peerway account.

**Public alpha · v0.9.0-alpha.3** · [Downloads and checksums](https://github.com/zainazeem/peerway/releases/tag/v0.9.0-alpha.3) · [Verify downloads](docs/setup.md#verify-downloads) · [Setup guide](docs/setup.md) · [Build and test](CONTRIBUTING.md)

> [!WARNING]
> This is an early release. Start with a non-sensitive service and keep its own authentication enabled. Peerway requires a direct UDP path. Some networks will take several seconds to connect or may fail entirely. There is no traffic relay.

## How it works

![The host selects Photos and sends a one-use invitation. The recipient connects directly to Photos while Files and Database remain private.](docs/assets/route.svg)

1. **Choose a service.** A host maps a friendly name to a fixed HTTP(S) origin or TCP address. The recipient cannot choose a different destination.
2. **Pair a device.** Send the invitation privately. The first device to redeem it creates its own key. The link expires, but the resulting access lasts until you revoke it.
3. **Connect directly.** [HyperDHT](https://github.com/holepunchto/hyperdht) helps the devices find each other. A [Noise](https://noiseprotocol.org/) handshake authenticates the peers. Application data travels over an encrypted [Hysteria](https://github.com/HyNetworks/hysteria) connection. Web apps open on a dedicated `.localhost` address. TCP clients use a loopback port.

## Privacy and discoverability

Peerway gives web crawlers no public URL to follow. If your app is reachable only through Peerway, internet scanners can’t browse its login page. Any public URL or port forwarding you’ve already set up stays in place until you remove it.

Peerway has no hosted control server. It uses public discovery infrastructure even on your LAN. Discovery nodes can observe network addresses, and directly connected peers can learn each other’s IP addresses. **Peerway doesn’t provide anonymity or DDoS protection.** Someone who knows your public IP can still flood your internet connection.

## Install

| Platform | Get Peerway |
| --- | --- |
| macOS 13+, Apple silicon | [Download the app](https://github.com/zainazeem/peerway/releases/download/v0.9.0-alpha.3/Peerway-macOS-arm64.zip) |
| Docker on Linux | `docker pull ghcr.io/zainazeem/peerway:0.9.0-alpha.3` |
| Unraid | [Container setup](docs/setup.md#unraid) · [Template](packaging/unraid/peerway.xml) |
| Linux with systemd | [amd64](https://github.com/zainazeem/peerway/releases/download/v0.9.0-alpha.3/peerway-linux-amd64.tar.gz) · [arm64](https://github.com/zainazeem/peerway/releases/download/v0.9.0-alpha.3/peerway-linux-arm64.tar.gz) · [Install instructions](docs/setup.md#linux) |

> [!IMPORTANT]
> **Mac alpha builds are ad-hoc signed and have not been notarized by Apple.** macOS may block the download from opening. Verify the [SHA-256 checksums](https://github.com/zainazeem/peerway/releases/download/v0.9.0-alpha.3/SHA256SUMS) and review the [Mac installation notes](docs/setup.md#macos) before running it.

## Share your first service

Already have a service invitation? Jump to [Mac](#on-the-receiving-mac) or [Linux](#on-the-receiving-linux-machine).

### From a Mac

1. Open Peerway and choose **My hosts → This Mac → Add service**.
2. Enter a name and the origin of a running web app, such as `http://127.0.0.1:2283`. Choose **Test**, then save.
3. Select **Share**, check the target and expiration, and send the generated link privately to one person.

![Peerway’s This Mac view with sample services. Photos has one share while Files and Database remain private.](docs/assets/mac-services.png)

### From a Linux server

Start Peerway with a persistent state volume. Host networking lets the container reach services on the host’s loopback interface.

```sh
docker run -d --name peerway --network host --restart unless-stopped \
  --read-only --cap-drop=ALL --security-opt=no-new-privileges \
  --tmpfs /tmp:rw,nosuid,nodev -v peerway-state:/state \
  ghcr.io/zainazeem/peerway:0.9.0-alpha.3
```

For an app already listening on port 2283, run the following on the server. Replace the URL with your app’s origin.

```sh
docker exec peerway peerway service add --name Photos --http http://127.0.0.1:2283
docker exec peerway peerway invite Photos --host "Home Server" --label "Family laptop" --expires 24h
```

Send the resulting **service invitation** privately. To manage services from your Mac instead, [pair the Mac as an administrator](docs/setup.md#remote-administration). An administrator can manage all of the host’s services and grants. Never send an admin link to someone who only needs one service.

### On the receiving Mac

Choose **Join service** or press **⌘J**, paste the link and confirm the service and host. Under **Shared with me**, choose **Open** for a web app or copy the local endpoint for a TCP client. Peerway reconnects after a network change. Reopen interrupted streams in the application.

![Peerway’s Shared with me view on macOS with sample services. Open Photos in a browser or copy the local PostgreSQL address.](docs/assets/mac-shared.png)

To end access, open **Active shares** on the host and choose **Revoke**. To withdraw an unused link, use **Pending invitations**.

### On the receiving Linux machine

Linux can receive shares using the CLI and background agent. You don’t need Docker, administrator pairing, or a service of your own.

Follow the [Linux user installation](docs/setup.md#linux) on the machine where you want to use the service. The installer starts the agent. Run these commands as the same user to put the CLI on your current shell’s path, start the agent at future logins, and check its status.

```sh
export PATH="$HOME/.local/bin:$PATH"
systemctl --user enable --now peerway.service
peerway status
```

**Web app.** Save the `peerway://join#…` link in a private file named `photos.join`. Pass it on standard input to keep it out of your shell history. Inspecting a link does not redeem it. Confirm the sender and service before joining.

```sh
peerway inspect < photos.join
peerway join --route photos < photos.join
peerway open photos
```

`photos` is a local name you choose. On a graphical Linux desktop, `open` uses `xdg-open`. To get the URL without launching a browser, run `peerway url photos`. Open the full printed address on the same machine, including the generated `.localhost` hostname and port.

**TCP service.** For a separate TCP invitation saved as `dev.join`, let Peerway choose a free loopback port.

```sh
peerway inspect < dev.join
peerway join --route dev --listen 127.0.0.1:0 < dev.join
peerway endpoint dev
```

Point your application at the printed address. For example, if the shared service is SSH and the endpoint is `127.0.0.1:43210`, use `ssh -p 43210 username@127.0.0.1`. Keep the service’s usual login and host key checks.

**Next time**, run `peerway share list` to find saved routes. Pairings survive restarts. Use `peerway open photos` or `peerway endpoint dev` again without rejoining. A `listening` route connects on first use. If a connection fails, run `peerway diagnostics` and see [troubleshooting](docs/setup.md#troubleshooting).

## Bookmark a web app

Bookmark the full `.localhost` address in your browser. It stays the same on that device across restarts and network changes as long as you keep the pairing. Peerway must be running.

Peerway includes the service and host names from the invitation, for example `http://photos-on-home-server-a8f3c21d9e4b702f6158ac90.localhost:48231/`. The suffix keeps same-name shares separate. These names can appear in browser history and synced bookmarks. Older `p-…` bookmarks still work. Your browser may ask you to sign in again on the new address.

## Learn more

- [Install, operate and troubleshoot Peerway](docs/setup.md)
- [See what changed](CHANGELOG.md)
- [Understand the threat model](docs/threat-model.md)
- [Contribute](CONTRIBUTING.md) · [Community conduct](CODE_OF_CONDUCT.md) · [Suggest a feature](https://github.com/zainazeem/peerway/issues/new?template=feature.yml)
- [Reproduce network transitions in an isolated lab](tests/netlab/README.md)
- [Report a public security issue](https://github.com/zainazeem/peerway/issues/new?template=security.yml) · [Reporting guidelines](SECURITY.md) · [Report a bug](https://github.com/zainazeem/peerway/issues/new?template=bug.yml)

Peerway is available under the [MIT license](LICENSE). See [third-party notices](THIRD_PARTY_NOTICES.txt) for bundled components.
