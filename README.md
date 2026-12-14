![Peerway — Share a service by invitation](docs/assets/peerway.svg)

# Peerway

Give someone access to a web app or a TCP service running on your machine. They open it through Peerway on their own device. You choose the service, issue a one-use invitation, and can revoke that device’s access at any time.

For example, you can share a photo library on your home server with a family member. They can browse the library from another network without joining your VPN or opening a port on your router. Your other services stay private.

**Public alpha · v0.9.0-alpha.1** · [Downloads and checksums](https://github.com/zainazeem/peerway/releases/tag/v0.9.0-alpha.1) · [Setup guide](docs/setup.md) · [Build and test](CONTRIBUTING.md)

> [!WARNING]
> This is an early release. Start with a non-sensitive service and keep its own authentication enabled. Peerway requires a direct UDP path. Some networks will take several seconds to connect or may fail entirely. There is no traffic relay.

## How it works

![The host selects Photos and sends a one-use invitation. The recipient connects directly to Photos while Files and Database remain private.](docs/assets/route.svg)

1. **Choose a service.** A host maps a friendly name to a fixed HTTP(S) origin or TCP address. The recipient cannot choose a different destination.
2. **Pair a device.** Send the invitation privately. The first device to redeem it creates its own key. The link expires, but the resulting access lasts until you revoke it.
3. **Connect directly.** HyperDHT helps the devices find each other and Noise authenticates the pairing. Application data travels over an encrypted Hysteria connection. Web apps open on a dedicated `.localhost` address. TCP clients use a loopback port.

Both devices run Peerway. There is no Peerway account, hosted control server, or public URL for your service. Peers can learn each other’s IP addresses. Peerway uses public discovery infrastructure even when the service is on your LAN.

## Install

| Platform | Get Peerway |
| --- | --- |
| macOS 13+, Apple silicon | [Download the app](https://github.com/zainazeem/peerway/releases/download/v0.9.0-alpha.1/Peerway-macOS-arm64.zip) |
| Docker on Linux | `docker pull ghcr.io/zainazeem/peerway:0.9.0-alpha.1` |
| Unraid | [Container setup](docs/setup.md#unraid) · [Template](packaging/unraid/peerway.xml) |
| Linux with systemd | [amd64](https://github.com/zainazeem/peerway/releases/download/v0.9.0-alpha.1/peerway-linux-amd64.tar.gz) · [arm64](https://github.com/zainazeem/peerway/releases/download/v0.9.0-alpha.1/peerway-linux-arm64.tar.gz) · [Install instructions](docs/setup.md#linux) |

> [!IMPORTANT]
> **Mac alpha builds are ad-hoc signed and have not been notarized by Apple.** macOS may block the download from opening. Verify the [SHA-256 checksums](https://github.com/zainazeem/peerway/releases/download/v0.9.0-alpha.1/SHA256SUMS) and review the [Mac installation notes](docs/setup.md#macos) before running it.

## Share your first service

### From a Mac

1. Open Peerway and choose **My hosts → This Mac → Add service**.
2. Enter a name and the origin of a running web app, such as `http://127.0.0.1:2283`. Choose **Test**, then save.
3. Select **Share**, check the target and expiration, and send the generated link privately to one person.

### From a Linux server

Start Peerway with a persistent state volume. Host networking lets the container reach services on the host’s loopback interface.

```sh
docker run -d --name peerway --network host --restart unless-stopped \
  --read-only --cap-drop=ALL --security-opt=no-new-privileges \
  --tmpfs /tmp:rw,nosuid,nodev -v peerway-state:/state \
  ghcr.io/zainazeem/peerway:0.9.0-alpha.1
```

For an app already listening on port 2283, run the following on the server. Replace the URL with your app’s origin.

```sh
docker exec peerway peerway service add --name Photos --http http://127.0.0.1:2283
docker exec peerway peerway invite Photos --label "Family laptop" --expires 24h
```

Send the resulting **service invitation** privately. To manage services from your Mac instead, [pair the Mac as an administrator](docs/setup.md#remote-administration). An administrator can manage all of the host’s services and grants. Never send an admin link to someone who only needs one service.

### On the receiving Mac

Choose **Join service** or press **⌘J**, paste the link and confirm the service and host. Under **Shared with me**, choose **Open** for a web app or copy the local endpoint for a TCP client. Peerway reconnects after a network change. Reopen interrupted streams in the application.

To end access, open **Active shares** on the host and choose **Revoke**. To withdraw an unused link, use **Pending invitations**.

## Learn more

- [Install, operate and troubleshoot Peerway](docs/setup.md)
- [Build from source and run tests](CONTRIBUTING.md)
- [Reproduce network transitions in an isolated lab](tests/netlab/README.md)
- [Report a security issue privately](SECURITY.md) · [Report a bug](https://github.com/zainazeem/peerway/issues)

Peerway is available under the [MIT license](LICENSE). See [third-party notices](THIRD_PARTY_NOTICES.txt) for bundled components.
