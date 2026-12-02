.DEFAULT_GOAL := help

GO ?= go
APP := ./apps/xfer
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
	gofmt -w apps/xfer

fmt-check:
	@files=$$(gofmt -l apps/xfer) || exit 1; \
		if [ -n "$$files" ]; then printf '%s\n' "$$files"; exit 1; fi

shell-check:
	@set -e; for script in install.sh apps/xfer/internal/workflows/*.sh; do bash -n "$$script"; done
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

export VERSION
web-release:
	GO="$(GO)" sh apps/web/scripts/package-release.sh

web-preview:
	$(MAKE) -C apps/web preview

web-deploy:
	$(MAKE) -C apps/web deploy

clean:
	$(RM) $(BIN)
