# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.24-bookworm AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY internal/ ./internal/
COPY cmd/ ./cmd/
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X peerway/internal/agent.version=$VERSION" -o /out/ ./cmd/...

FROM node:24-bookworm-slim AS sidecar
WORKDIR /runtime
COPY package.json pnpm-lock.yaml ./
COPY patches/ ./patches/
RUN npm install --global pnpm@8.15.4 && pnpm install --prod --frozen-lockfile
ARG TARGETARCH
RUN arch="$TARGETARCH"; if [ "$arch" = amd64 ]; then arch=x64; fi; \
    node_modules/bare-runtime-linux-"$arch"/bin/bare --version && \
    cp -L /usr/lib/*-linux-gnu/libstdc++.so.6 /libstdc++.so.6
COPY sidecar/hyperdht-sidecar.mjs sidecar/path-wait.mjs ./

FROM scratch AS bundle
COPY --from=build /out/ /bin/
COPY --from=sidecar /runtime/node_modules/ /lib/peerway/node_modules/
COPY --from=sidecar /runtime/hyperdht-sidecar.mjs /runtime/path-wait.mjs /lib/peerway/
COPY packaging/systemd/ /systemd/
COPY packaging/config.toml /config.toml.example
COPY LICENSE THIRD_PARTY_NOTICES.txt /

FROM debian:bookworm-slim AS headless
ARG VERSION=dev
LABEL org.opencontainers.image.source="https://github.com/zainazeem/peerway" \
      org.opencontainers.image.title="Peerway" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}"
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=sidecar /libstdc++.so.6 /usr/lib/
COPY --from=bundle / /opt/peerway/
RUN groupadd --gid 1000 peerway && useradd --uid 1000 --gid 1000 --home-dir /state --no-create-home peerway && \
    install -d -m 700 -o peerway -g peerway /state
ENV PATH="/opt/peerway/bin:${PATH}" PEERWAY_STATE=/state
USER peerway
WORKDIR /opt/peerway
VOLUME ["/state"]
HEALTHCHECK --interval=30s --timeout=6s --start-period=15s --retries=3 CMD ["peerway","status"]
ENTRYPOINT ["/opt/peerway/bin/peerwayd"]
