#!/usr/bin/env bash
# Build the server locally and cross-compile a static Linux amd64 binary.
set -euo pipefail
cd "$(dirname "$0")/.."

mkdir -p bin dist
LDFLAGS="-s -w"

CGO_ENABLED=0 go build -trimpath -ldflags "$LDFLAGS" -o bin/mockaddress ./cmd/server
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$LDFLAGS" -o dist/mockaddress-linux-amd64 ./cmd/server

ls -lh bin/mockaddress dist/mockaddress-linux-amd64
