#!/bin/sh
# Build the embedded Linux WSL executor binary compressed into
# internal/wslbridge/assets/wsl-exec-linux-amd64.gz before building Windows
# jijm-host.exe.
set -eu

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

arch=${1:-amd64}
out_dir="internal/wslbridge/assets"
mkdir -p "$out_dir"

tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT

CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags="-s -w" -o "$tmp" ./cmd/jijm-wsl-exec
gzip -n -9 -c "$tmp" > "${out_dir}/wsl-exec-linux-${arch}.gz"
ls -lh "${out_dir}/wsl-exec-linux-${arch}.gz"
