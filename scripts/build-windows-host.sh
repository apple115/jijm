#!/bin/sh
# Builds Windows jijm-host.exe with the embedded compressed Linux WSL executor
# (cmd/jijm-wsl-exec), then restores the 0-byte git placeholder on exit so the
# working tree stays clean.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
ARCH="${1:-amd64}"
OUT="${2:-$ROOT/dist/jijm-host.exe}"
VERSION="${JIJM_HOST_VERSION:-dev}"
ASSET="$ROOT/internal/wslbridge/assets/wsl-exec-linux-${ARCH}.gz"

cleanup() {
	: > "$ASSET"
}
trap cleanup EXIT INT TERM

mkdir -p "$(dirname "$OUT")"
sh "$ROOT/scripts/build-wsl-exec.sh" "$ARCH"

cd "$ROOT"
CGO_ENABLED=0 GOOS=windows GOARCH="$ARCH" \
	go build -trimpath -ldflags "-X main.version=$VERSION" -o "$OUT" ./cmd/jijm-host

echo "Built Windows host: $OUT ($(wc -c < "$OUT" | tr -d ' ') bytes)"
