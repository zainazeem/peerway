PLATFORM ?= linux/amd64

.PHONY: build test integration
build: headless

test:
	go test ./...

integration: headless
	go build -o bin/hybrid-host ./tests/transport
	cp bin/hybrid-host bin/hybrid-client
	go build -o bin/sshfixture ./tests/sshfixture
	sh tests/transport/local-test.sh
	python3 -B tests/sessions.py
	python3 -B tests/enrollment.py
	python3 -B tests/web.py
	python3 -B tests/tcp.py
	python3 -B tests/daemon.py
	python3 -B tests/admin.py

VERSION ?= $(shell git describe --always --dirty 2>/dev/null || echo dev)
ARCH ?= amd64
HEADLESS_IMAGE ?= peerway:local
.PHONY: headless image linux-package
headless:
	mkdir -p bin
	go build -buildvcs=false -trimpath -ldflags="-X peerway/internal/agent.version=$(VERSION)" -o bin/ ./cmd/...

image:
	docker buildx build --platform $(PLATFORM) --build-arg VERSION=$(VERSION) --load -t $(HEADLESS_IMAGE) .

linux-package:
	mkdir -p bin
	docker buildx build --platform linux/$(ARCH) --target bundle --build-arg VERSION=$(VERSION) --output type=tar,dest=bin/peerway-linux-$(ARCH).tar .
	gzip -1c bin/peerway-linux-$(ARCH).tar > bin/peerway-linux-$(ARCH).tar.gz
	cd bin && shasum -a 256 peerway-linux-$(ARCH).tar.gz > peerway-linux-$(ARCH).tar.gz.sha256

.PHONY: desktop desktop-install
desktop: headless
	bash scripts/desktop.sh
desktop-install: headless
	bash scripts/desktop.sh install

.PHONY: paths
paths: headless
	node tests/refresh.mjs
	node tests/negotiation.mjs
	node tests/path-wait.mjs
	node tests/rendezvous.mjs
	python3 -B tests/netlab/test_reports.py
	python3 -B tests/paths.py

# Isolated Linux network lab. Override LAB_HOST with a Docker-capable SSH alias.
LAB_HOST ?= peerway-lab
LAB_ARGS ?=
.PHONY: netlab netlab-build netlab-run
netlab: netlab-build
	bash tests/netlab/remote.sh "$(LAB_HOST)" $(LAB_ARGS)

netlab-build:
	bash tests/netlab/build.sh "$(LAB_HOST)"

netlab-run:
	bash tests/netlab/remote.sh "$(LAB_HOST)" $(LAB_ARGS)

.PHONY: netlab-sweep
netlab-sweep:
	bash tests/netlab/sweep.sh "$(LAB_HOST)"

.PHONY: macos-package
macos-package: desktop
	bash scripts/macos-package.sh
