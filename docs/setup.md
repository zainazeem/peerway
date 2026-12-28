# Setup and operations

Use the [alpha release](https://github.com/zainazeem/peerway/releases/tag/v0.9.0-alpha.3) for the application, Linux packages and SHA256SUMS. Compare each downloaded file with its matching entry. Checksums detect file corruption. They cannot independently establish who built a release.

## Verify downloads

Download the package and `SHA256SUMS` from the same release. With a current [GitHub CLI](https://cli.github.com/) signed in, verify the build provenance before opening or extracting the file. Substitute your downloaded filename for the ZIP when using Linux.

```sh
file=Peerway-macOS-arm64.zip
for asset in "$file" SHA256SUMS; do
  gh attestation verify "$asset" -R zainazeem/peerway \
    --signer-workflow zainazeem/peerway/.github/workflows/containers.yml \
    --source-ref refs/tags/v0.9.0-alpha.3 || break
done
shasum -a 256 "$file"
```

Check that both verifications succeed and the printed hash matches the filename in `SHA256SUMS`. Stop on any mismatch. GitHub provenance identifies the build workflow and source. It does not replace Apple notarization.

For containers, verify the multi-platform image with [Cosign](https://docs.sigstore.dev/cosign/verifying/verify/). Download `containers.txt` from the release and use the verified digest for deployment.

```sh
gh attestation verify containers.txt -R zainazeem/peerway \
  --signer-workflow zainazeem/peerway/.github/workflows/containers.yml \
  --source-ref refs/tags/v0.9.0-alpha.3 &&
cosign verify --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity https://github.com/zainazeem/peerway/.github/workflows/containers.yml@refs/tags/v0.9.0-alpha.3 \
  "$(cat containers.txt)" &&
docker pull "$(cat containers.txt)"
```

The `.spdx.json` files inventory detected components for each package and image. The Mac inventory also includes locked frontend build inputs.

## macOS

Download the Apple silicon ZIP, verify it, unzip it, and move Peerway.app to Applications. The app bundles the agent and runtime. You do not need Docker, Go or Node on your Mac.

```sh
shasum -a 256 Peerway-macOS-arm64.zip
```

**This alpha has an ad-hoc signature and no Apple notarization.** If macOS blocks it, review [Apple’s guidance for opening apps](https://support.apple.com/en-us/102445). Only proceed if you trust the source and have verified the download. You can also [build from source](../CONTRIBUTING.md). Keep system-wide security protections enabled.

Peerway appears in the Dock while its window is open. Click the red close button or press **⌘W** to remove it from the Dock and keep your connections running. Click the link icon in the menu bar and choose **Show Peerway** to reopen it. **Quit Peerway** exits the app and stops its bundled agent. If you started a separate agent, it continues running independently.

A Mac hosting a service needs to stay awake and connected. An administrator’s Mac can go offline while a remote server continues sharing.

## Unraid

Use the [container template](../packaging/unraid/peerway.xml) as a reference for **Docker → Add Container**. Select host networking, use `ghcr.io/zainazeem/peerway:0.9.0-alpha.3`, and map a dedicated private directory to `/state` with read/write access. Prepare a new directory for UID and GID 1000 before launching. For an existing installation, reuse its actual private state directory.

```sh
install -d -m 700 -o 1000 -g 1000 /mnt/user/appdata/peerway/state
```

Use the container options in the [Docker example](../README.md#from-a-linux-server) or the template. No management port, privileged mode or Docker socket is needed. Run `docker exec peerway peerway diagnostics` in the Unraid terminal. The CLI stays inside the container. For an app running in another container, use its host-published port.

## Linux

The bundles target glibc Linux with libstdc++, libgcc, CA certificates and systemd. They contain the CLI, daemon and native Bare runtime. Download the archive for your CPU and SHA256SUMS to the same folder. Replace `amd64` with `arm64` for 64-bit ARM.

```sh
grep '  peerway-linux-amd64.tar.gz$' SHA256SUMS | sha256sum -c -
mkdir peerway-package
tar xzf peerway-linux-amd64.tar.gz -C peerway-package
cd peerway-package
sh systemd/install.sh --user
~/.local/bin/peerway diagnostics
```

The user installer starts a service for the current user. Add `~/.local/bin` to your PATH and run `systemctl --user enable peerway.service` for startup on login. For an always-on installation, use the following commands **instead** in the extracted directory.

```sh
sudo sh systemd/install.sh --system
sudo systemctl enable peerway.service
sudo -u peerway /usr/local/bin/peerway --state /var/lib/peerway diagnostics
```

## Remote administration

Create a one-use administrator invitation on the server. Use a private terminal because the output is a secret.

```sh
docker exec peerway peerway admin invite --host HomeServer --label "My Mac" --expires 15m
```

On your Mac, choose **My hosts → Add host**, paste the link, check the host name and confirm. Only pair devices you trust to add services, change connection settings and grant or revoke access. New remote targets must use a loopback IP on the server. **Shared by** lists services you can use and grants no administrative rights.

To revoke a controller, run `peerway admin list` and `peerway admin revoke ID` on the host. Prefix commands with `docker exec peerway` for Docker. Forgetting a host removes only the controller’s local pairing. Revoking a controller leaves existing service shares in place.

## TCP example

With an SSH service already listening on the host’s loopback port 2222, run these commands in the host CLI.

```sh
peerway service add --name DevSSH --tcp 127.0.0.1:2222
peerway invite DevSSH --label "Dev laptop" --expires 1h
```

On a recipient with a running agent, save the invitation privately to `service.join` and pass it on standard input.

```sh
peerway inspect < service.join
peerway join --route dev --listen 127.0.0.1:0 < service.join
peerway endpoint dev
```

Connect the local application to the printed endpoint. Keep the service’s login and host verification in place. Other software on the recipient device may reach local listeners. For web services, omit `--listen` and use `peerway url dev`. Use `peerway invite list`, `peerway invite cancel ID`, `peerway share list` and `peerway share revoke ID` on the issuing host to manage access.

## State and upgrades

Each installation needs one private state directory. It contains keys, pairings, service configuration and a local API token. The default locations are `/state` in Docker, `/var/lib/peerway` for the system unit, the user configuration directory under `peerway` for a personal installation and `~/Library/Application Support/peerway` for a fresh Mac install. Protect backups. A stale restore can bring back revoked access.

Stop the agent before taking a backup or replacing binaries. Never run two agents against the same state. Keep the previous version and a protected backup until you have tested the upgrade. Recreate the Docker container with the same volume. For systemd, stop the unit, move the old program directory and unit file aside, then rerun the installer. For a Mac, quit Peerway and replace the app. Check your service list and grants after restarting.

## Troubleshooting

- **Ready but not connected** means the listener is available. Open the service to establish a connection. Idle sessions close automatically.
- **Cannot connect** can mean either peer is offline or UDP traversal is blocked. Try the host’s own service test. Verify the target, check `peerway diagnostics` and try another network. There is no relay fallback.
- **A web app redirects or loses its login** may indicate an app that requires a specific hostname, origin or SSO callback. Test the actual sign-in flow before relying on the share. Use a browser that resolves `.localhost` subdomains to loopback.
- **Long connection delays** can occur with randomized NAT. Under **My hosts**, open **Host details** or the connection badge and expand **Advanced connection settings**. Conservative uses up to 256 temporary UDP sockets, Balanced up to 384 (default), and Performance up to 512. Higher limits consume more host and router resources. They affect new traversals only. An explicit `network.mapping_limit` in [config.toml](../packaging/config.toml) or `PEERWAY_NAT_GROWTH` in the environment locks the selection. The environment has priority. Restart after changing an override.
