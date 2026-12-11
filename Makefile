.DEFAULT_GOAL := help

GO ?= go
APP := ./apps/relay
BIN := dist/xfer

.PHONY: help build install uninstall installer-check test vet fmt fmt-check shell-check check clean web-install web-dev web-build web-preview web-deploy web-release

help:
	@printf '%s\n' 'make build       Build dist/xfer' \
		'make install     Install xfer for the current user' \
		'make uninstall   Remove xfer, keeping user configuration and data' \
		'make check       Check formatting, shell syntax, vet, and tests' \
		'make test        Run Go tests' \
		'make fmt         Format Go code' \
		'make web-build    Build apps/web' \
		'make sync-check   Check the independent apps/sync module' \
		'make sync-image   Build the local registry-sync OCI image' \
		'make web-release VERSION=<version>  Package the current CLI platform locally' \
		'make clean       Remove dist/xfer'

build:
	@mkdir -p dist
	$(GO) build -o $(BIN) $(APP)

install:
	GO="$(GO)" bash install.sh

uninstall:
	bash install.sh --uninstall

test:
	$(GO) test -count=1 ./...

vet:
	$(GO) vet ./...

fmt:
	gofmt -w apps/relay

fmt-check:
	@files=$$(gofmt -l apps/relay) || exit 1; \
		if [ -n "$$files" ]; then printf '%s\n' "$$files"; exit 1; fi

shell-check:
	@set -e; for script in install.sh apps/relay/internal/workflows/*.sh; do bash -n "$$script"; done
	@set -e; for script in apps/web/public/install.sh apps/web/scripts/*.sh; do sh -n "$$script"; done

installer-check:
	GO="$(GO)" sh apps/web/scripts/test-install.sh

check: fmt-check shell-check vet test installer-check

web-install:
	$(MAKE) -C apps/web install

web-dev:
	$(MAKE) -C apps/web dev

web-build:
	$(MAKE) -C apps/web build

VERSION ?= $(shell cat VERSION)
export VERSION
web-release:
	GO="$(GO)" sh apps/web/scripts/package-release.sh

web-preview:
	$(MAKE) -C apps/web preview

web-deploy:
	$(MAKE) -C apps/web deploy

clean:
	$(RM) $(BIN)

.PHONY: sync-setup sync-check sync-build sync-test-race sync-test-e2e sync-image sync-test-container sync-test-notification sync-release-image
sync-setup sync-check sync-build sync-test-race sync-test-e2e sync-image sync-release-image:
	$(MAKE) -C apps/sync $(patsubst sync-%,%,$@)

sync-test-container:
	cd apps/sync && python3 tests/e2e/container.py

sync-test-notification:
	cd apps/sync && REGISTRY_SYNC_TEST_REVISION="$${REGISTRY_SYNC_TEST_REVISION:-$$(git rev-parse HEAD)}" python3 tests/e2e/notification_card.py
