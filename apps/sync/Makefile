SHELL := /bin/sh
APP := .
LOCAL_IMAGE ?= xfer-sync:1.3.2
VERSION := $(shell cat VERSION)
REVISION ?= $(shell git rev-parse HEAD)
BUILD_IMAGE ?= golang:1.27.3-bookworm
GOPROXY ?= https://proxy.golang.org,direct
GOVULNCHECK ?= go run golang.org/x/vuln/cmd/govulncheck@v1.10.0
GITLEAKS ?= go run github.com/zricethezav/gitleaks/v8@v8.30.1
.PHONY: setup check build test-race test-integration test-e2e security image release-image test-publish up down
setup:
	cd $(APP) && go mod download && go mod verify
check:
	./scripts/check.sh
build:
	mkdir -p bin
	cd $(APP) && CGO_ENABLED=0 go build -trimpath -o bin/registry-sync ./cmd/registry-sync
test-race:
	cd $(APP) && go test -race ./...
test-integration:
	cd $(APP) && go test ./... -count=1
security:
	cd $(APP) && $(GOVULNCHECK) ./...
	$(GITLEAKS) dir . --redact --no-banner
test-e2e: build
	python3 tests/e2e/run.py
image:
	docker build --build-arg BUILD_IMAGE="$(BUILD_IMAGE)" --build-arg GOPROXY="$(GOPROXY)" --build-arg VERSION="$(VERSION)" --build-arg REVISION="$(REVISION)" -t "$(LOCAL_IMAGE)" .
up:
	docker compose --env-file deploy/.env -f deploy/compose.yaml up -d
down:
	docker compose --env-file deploy/.env -f deploy/compose.yaml down

release-image:
	./scripts/release-image.sh
test-publish:
	python3 tests/ci/test_publish.py
	python3 tests/ci/test_container.py
