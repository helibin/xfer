#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
test -z "$(gofmt -l cmd internal)"
go vet ./...
go test ./...
go mod verify
