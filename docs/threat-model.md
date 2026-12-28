# Peerway threat model

Peerway lets a host grant one device access to a specific web app or TCP service. A separate administrator pairing can manage that host. This document describes the alpha’s intended protections and their limits. It is a design review, and Peerway has not had an independent security audit.

## What stays private

A recipient with a Photos invitation should be able to reach Photos through Peerway. They should have no authority to change the destination, list other services or administer the host. The host must enforce that restriction even if the recipient replaces the client.

The shared app still decides what the recipient can **do**. Someone who can reach Photos could see everything that app exposes to a local caller. Check its authentication and permissions before sharing. Keep the service off public interfaces if you want access limited to Peerway.

## How trust moves between devices

| Step | Control | Remaining risk |
| --- | --- | --- |
| Issue an invitation | The host looks up the configured target and checks it against the selection. [Service lookup](../internal/agent/control.go#L188) | The link contains a secret and readable metadata. Anyone with the link can try to redeem it. |
| Pair a device | The host checks expiry and the secret, binds the grant to the Noise peer and consumes the invite in one transaction. [Claim](../internal/agent/invite.go#L166) | Possession of the link does not identify a person. Confirm the recipient through a trusted channel. Expiration limits redemption only. |
| Establish a path | HyperDHT helps peers meet. The sidecar checks the paired peer key. The agent pins the data connection certificate. [Listener](../sidecar/hyperdht-sidecar.mjs#L362) · [Transport](../internal/agent/transport.go#L248) | Peers can learn each other’s IP addresses. Discovery nodes and STUN servers can observe network metadata. Traffic timing is observable. |
| Forward traffic | The host routes application streams to a fixed destination and disables UDP forwarding. [Host forwarding](../internal/agent/transport.go#L58) | Encryption between agents ends at the host. A separate HTTP or plaintext TCP hop to the service can expose data on that network. |
| Use a local endpoint | Web shares use distinct local hostnames. The proxy checks Host and any supplied Origin and restricts cookie domains. [Web proxy](../internal/agent/http.go#L83) · [Request checks](../internal/agent/http.go#L155) | Local software can connect to loopback ports. Browser history may reveal service and host names. Use the application’s own login and verify SSH host keys. |
| Revoke access | The host records revocation and clears the route seed. [Revocation](../internal/agent/store.go#L148) · [Session tests](../tests/sessions.py) | A recipient may retain copied data, application credentials or a separate route. Restoring an old state backup can restore revoked access. |

## Who can manage a host

**Remote administrators** can manage services, settings and grants. The host checks the active pairing and allowed operation. New or replacement remote targets must use loopback IPs. Remote tests must match a saved service. A local operator can configure other reachable destinations. See [controller authorization](../internal/agent/admin_rpc.go#L33) and [service testing](../internal/agent/hosting.go#L101).

**Local operators** control the agent through a loopback API. It requires a per-run bearer token and rejects mismatched Host or requests carrying an Origin header. The desktop and CLI read the token from the same private state directory. Treat software running under that account as trusted. See [control API](../internal/agent/control.go#L35) and [runtime credentials](../internal/agent/daemon.go#L292).

**State owners** can access pairing keys in `routes.db`. Keep the directory private (0700), including backups. [Storage checks](../internal/agent/store.go#L31) limit filesystem access. They do not encrypt the database.

- On a fresh Mac, state lives under `~/Library/Application Support/peerway`. The app checks `PEERWAY_STATE` and a saved desktop agent path first. [Desktop startup](../desktop/main.go#L39)
- The Linux user service uses the user configuration directory. The system service sets `PEERWAY_STATE=/var/lib/peerway`. A daemon command-line state path overrides its default. Development checkouts can use a checkout-local directory. [Agent defaults](../internal/agent/daemon.go#L56) · [System unit](../packaging/systemd/peerway.service)
- Docker uses `/state` with UID 1000. The recommended host networking lets the container reach the host’s loopback services. Protect access to Docker and the mounted directory. [Container](../Dockerfile) · [Unraid template](../packaging/unraid/peerway.xml)

## What to do if something goes wrong

These are scenarios to plan for, not confirmed incidents.

1. **Lost administrator device or leaked state.** Treat this as urgent because multiple services may be affected. Revoke the controller on the host, review every service and grant, and revoke unexpected access separately. Forgetting a host on the controller only removes its local record.
2. **Leaked service link.** Cancel the pending invitation. If already redeemed, revoke the grant and review the service’s own sessions. Replace any exposed application credentials.
3. **Hostile or compromised application.** Peerway cannot make an unsafe service safe. Stop sharing, investigate the application, and review any permissions it grants to loopback callers.
4. **Network flooding or blocked UDP.** An observer may disrupt discovery or a direct path. Peerway provides no anonymity, traffic relay or upstream DDoS protection. If a public IP is flooded, local application controls cannot recover saturated upstream bandwidth.

## Distribution and reporting

The build toolchain, dependencies, release account and registry are trusted. The [publication workflow](../.github/workflows/containers.yml) builds Linux packages and images from version tags. Checksums can catch corrupted downloads. A checksum from the same compromised source cannot establish authenticity. The [Mac alpha](setup.md#macos) is ad-hoc signed and lacks Apple notarization.

See [setup and recovery](setup.md#state-and-upgrades) and the [security reporting policy](../SECURITY.md). Reports are public. Use fictional examples and keep credentials private.
