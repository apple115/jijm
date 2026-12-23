#!/bin/sh
set -eu

export PATH="/opt/homebrew/bin:/usr/local/go/bin:${HOME}/go/bin:${PATH}"

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
cd "$ROOT"

MYGO_BIN="$(sh "${ROOT}/scripts/build-mygo-cli.sh")"

exec "$MYGO_BIN" build -platform ios/simulator -skip-build-command -debug -o build/ios-sim
