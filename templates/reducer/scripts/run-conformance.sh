#!/usr/bin/env bash
# Runs the template's conformance gate: module tidiness, build, vet, and the
# full test suite under the race detector (SDK conformance harness included).
set -euo pipefail
cd "$(dirname "$0")/.."
go mod tidy -diff
go build ./...
go vet ./...
go test -race ./... -count=1
