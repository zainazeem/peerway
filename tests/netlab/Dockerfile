FROM node:24.24.0-trixie-slim AS deps
WORKDIR /lab
COPY package.json pnpm-lock.yaml ./
COPY patches/ ./patches/
RUN npm install --global pnpm@10.34.10 && pnpm install --prod --frozen-lockfile

FROM python:3.12-slim
RUN apt-get update && apt-get install -y --no-install-recommends iproute2 nftables libstdc++6 && rm -rf /var/lib/apt/lists/*
WORKDIR /opt/peerway/lib/peerway
COPY --from=deps /lab/node_modules ./node_modules
COPY sidecar/*.mjs ./
COPY bin/peerway bin/peerwayd /opt/peerway/bin/
ENV PATH="/opt/peerway/bin:${PATH}" PEERWAY_STATE=/tmp/state
CMD ["sleep","infinity"]
