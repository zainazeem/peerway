# Building Peerway

Use Go 1.24 for the agent, Node 24, pnpm 8.15.4, Python 3.11+ and Make. The desktop module uses Go 1.26 and the macOS developer tools. Docker Buildx is needed for container and Linux packages.

```sh
pnpm install --frozen-lockfile
make build
make test paths integration
```

Start `bin/peerwayd` and run `bin/peerway diagnostics` in another terminal. For isolated development set `PEERWAY_STATE` to the same empty, private directory in both terminals. Never use real credentials or a production state directory in tests.

## Where to work

- `cmd/` contains the daemon and CLI entry points. `internal/agent/` implements service grants, storage, HTTP and TCP listeners, authorization, connection management and control APIs.
- `sidecar/` runs HyperDHT under Bare. The pinned [dependency patch](patches/hyperdht@6.33.1.patch) enables direct path reuse, NAT timing and bounded socket growth. Keep runtime versions aligned with the lockfile.
- `desktop/` contains the macOS application and its React frontend. `make desktop` builds the application. `make macos-package` creates an ad-hoc signed Apple silicon ZIP under `bin/release/`.
- `make image` builds the local Docker image. Use `sh tests/container.sh` for an isolated startup and restart check. `make linux-package ARCH=amd64` exports a Linux archive. Run `sh tests/linux-package.sh bin/peerway-linux-amd64.tar.gz` on matching Linux hardware.

## Tests

The integration suite exercises temporary agents, isolated discovery, pairing, transfers, controller access and live revocation. It needs local sockets and the OpenSSH client. Run `go test -race ./...` and `go vet ./...` before submitting changes. For desktop changes run `make desktop`, then `go test -tags desktop,production ./...` in the desktop directory.

The [network lab](tests/netlab/README.md) is optional. Use an SSH alias for a Docker-capable Linux machine you control. It exercises NAT, loss and roaming without changing your workstation’s network.

Report bugs with the version, operating system, broad network conditions, steps to reproduce and expected behavior. Redact addresses and private identifiers. For suspected vulnerabilities, read the [reporting guidelines](SECURITY.md) and [open a public security issue](https://github.com/zainazeem/peerway/issues/new?template=security.yml).
