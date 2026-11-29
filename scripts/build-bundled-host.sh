#!/bin/sh
set -eu
version=${1:?missing app version}
for arch in arm64 amd64; do
  output=resources/darwin-$arch/jijm-host
  mkdir -p "$(dirname "$output")"
  CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" go build -trimpath -ldflags "-X main.version=$version" -o "$output" ./cmd/jijm-host
done
