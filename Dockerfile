# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY internal/ ./internal/
COPY cmd/ ./cmd/
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X peerway/internal/agent.version=$VERSION" -o /out/ ./cmd/...

FROM node:26.15.1-trixie-slim@sha256:a74d637856659a6f5bb7e8e815a0c9c0be1901711ae0d0279c1e8a53e8d0c27e AS sidecar
WORKDIR /runtime
COPY package.json pnpm-lock.yaml ./
COPY patches/ ./patches/
RUN npm install --global pnpm@10.34.10 && pnpm install --prod --frozen-lockfile
ARG TARGETARCH
RUN arch="$TARGETARCH"; if [ "$arch" = amd64 ]; then arch=x64; fi; \
    node_modules/bare-runtime-linux-"$arch"/bin/bare --version
COPY sidecar/hyperdht-sidecar.mjs sidecar/path-wait.mjs ./

FROM scratch AS bundle
COPY --from=build /out/ /bin/
COPY --from=sidecar /runtime/node_modules/ /lib/peerway/node_modules/
COPY --from=sidecar /runtime/hyperdht-sidecar.mjs /runtime/path-wait.mjs /lib/peerway/
COPY packaging/systemd/ /systemd/
COPY packaging/config.toml /config.toml.example
COPY LICENSE THIRD_PARTY_NOTICES.txt /

FROM cgr.dev/chainguard/wolfi-base:latest@sha256:b21adfae7b9dbb0d111b082ad484b38ec007d86b3bdc5b67b2bdeafbeebb82d1 AS headless
ARG VERSION=dev
LABEL org.opencontainers.image.source="https://github.com/zainazeem/peerway" \
      org.opencontainers.image.title="Peerway" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}"
RUN apk add --no-cache libstdc++ ca-certificates-bundle && \
    addgroup -g 1000 peerway && adduser -D -H -h /state -u 1000 -G peerway peerway && \
    mkdir -m 700 /state && chown 1000:1000 /state
COPY --from=bundle / /opt/peerway/
ENV PATH="/opt/peerway/bin:${PATH}" PEERWAY_STATE=/state
USER peerway
WORKDIR /opt/peerway
VOLUME ["/state"]
HEALTHCHECK --interval=30s --timeout=6s --start-period=15s --retries=3 CMD ["peerway","status"]
ENTRYPOINT ["/opt/peerway/bin/peerwayd"]
