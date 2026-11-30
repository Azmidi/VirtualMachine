#!/usr/bin/env bash
# Build a one-click, pre-filled Mirage agent. All four values are baked in, so
# whoever runs the .exe only approves "Run anyway" once; no typing.
#
# Usage:
#   RELAY=https://your-relay.onrender.com TOKEN=... ID=... PASSWORD=... \
#     ./build-oneclick.sh [out-dir]
#
# Produces <out-dir>/Mirage-oneclick.exe (amd64) and Mirage-oneclick-arm64.exe.
set -euo pipefail
: "${RELAY:?set RELAY}"; : "${TOKEN:?set TOKEN}"; : "${ID:?set ID}"; : "${PASSWORD:?set PASSWORD}"
OUT="${1:-dist}"
mkdir -p "$OUT"
LD="-s -w -H windowsgui \
 -X main.bakedRelay=$RELAY \
 -X main.bakedToken=$TOKEN \
 -X main.bakedID=$ID \
 -X main.bakedPassword=$PASSWORD"
GOOS=windows GOARCH=amd64 go build -ldflags "$LD" -o "$OUT/Mirage-oneclick.exe" ./cmd/agent
GOOS=windows GOARCH=arm64 go build -ldflags "$LD" -o "$OUT/Mirage-oneclick-arm64.exe" ./cmd/agent
echo "Built $OUT/Mirage-oneclick.exe (and -arm64). ID=$ID"
