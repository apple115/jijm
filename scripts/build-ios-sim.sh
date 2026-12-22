#!/bin/sh
set -eu

export PATH="/opt/homebrew/bin:/usr/local/go/bin:${HOME}/go/bin:${PATH}"

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
cd "$ROOT"

MYGO_BIN="${ROOT}/.cache/bin/mygo"
if [ ! -x "$MYGO_BIN" ]; then
  MOD_VER="$(awk '/github\.com\/egoist\/mygo / { print $2; exit }' go.mod)"
  REPL_LINE="$(awk '/replace github\.com\/egoist\/mygo =>/ { print $4, $5; exit }' go.mod)"
  if [ -n "$REPL_LINE" ]; then
    MYGO_MOD="$(echo "$REPL_LINE" | awk '{ print $1 }')"
    MYGO_VER="$(echo "$REPL_LINE" | awk '{ print $2 }')"
  else
    MYGO_MOD="github.com/egoist/mygo"
    MYGO_VER="$MOD_VER"
  fi
  GOMODCACHE="$(go env GOMODCACHE)"
  MYGO_SRC="${GOMODCACHE}/${MYGO_MOD}@${MYGO_VER}"
  if [ ! -d "$MYGO_SRC/cmd/mygo" ]; then
    go mod download "${MYGO_MOD}@${MYGO_VER}"
  fi
  mkdir -p "${ROOT}/.cache/bin"
  go build -C "$MYGO_SRC" -o "$MYGO_BIN" ./cmd/mygo
fi

exec "$MYGO_BIN" build -platform ios/simulator -skip-build-command -debug -o build/ios-sim
