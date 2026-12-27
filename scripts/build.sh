#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
mkdir -p dist

CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build \
  -ldflags="-s -w -H windowsgui" \
  -o dist/pc-billing.exe \
  ./cmd/pc-billing

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
  -ldflags="-s -w" \
  -o dist/pc-billing-gateway \
  ./cmd/pc-billing-gateway

echo "Built dist/pc-billing.exe and dist/pc-billing-gateway"
