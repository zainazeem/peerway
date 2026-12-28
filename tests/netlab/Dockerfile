FROM node:26.15.1-trixie-slim@sha256:a74d637856659a6f5bb7e8e815a0c9c0be1901711ae0d0279c1e8a53e8d0c27e AS deps
WORKDIR /lab
COPY package.json pnpm-lock.yaml ./
COPY patches/ ./patches/
RUN npm install --global pnpm@10.34.10 && pnpm install --prod --frozen-lockfile

FROM python:3.15-slim@sha256:0f67aa500f18586fe4e9bb124c4431661e28e5254fddab76027fc8b8fc751b8a
RUN apt-get update && apt-get install -y --no-install-recommends iproute2 nftables libstdc++6 && rm -rf /var/lib/apt/lists/*
WORKDIR /opt/peerway/lib/peerway
COPY --from=deps /lab/node_modules ./node_modules
COPY sidecar/*.mjs ./
COPY bin/peerway bin/peerwayd /opt/peerway/bin/
ENV PATH="/opt/peerway/bin:${PATH}" PEERWAY_STATE=/tmp/state
CMD ["sleep","infinity"]
