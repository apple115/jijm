#!/bin/sh
set -eu

export PATH="/opt/homebrew/bin:/usr/local/go/bin:${HOME}/go/bin:${PATH}"

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
cd "$ROOT"

MYGO_BIN="${ROOT}/.cache/bin/mygo"
VER_FILE="${ROOT}/.cache/bin/mygo.version"

MOD_VER="$(awk '/github\.com\/egoist\/mygo / { print $2; exit }' go.mod)"
REPL_LINE="$(awk '/replace github\.com\/egoist\/mygo =>/ { print $4, $5; exit }' go.mod)"
if [ -n "$REPL_LINE" ]; then
  MYGO_MOD="$(printf '%s' "$REPL_LINE" | awk '{ print $1 }')"
  MYGO_VER="$(printf '%s' "$REPL_LINE" | awk '{ print $2 }')"
else
  MYGO_MOD="github.com/egoist/mygo"
  MYGO_VER="$MOD_VER"
fi
WANT="${MYGO_MOD}@${MYGO_VER}"

CURRENT=""
if [ -f "$VER_FILE" ]; then
  CURRENT="$(cat "$VER_FILE")"
fi

if [ ! -x "$MYGO_BIN" ] || [ "$CURRENT" != "$WANT" ]; then
  GOMODCACHE="$(go env GOMODCACHE)"
  MYGO_SRC="${GOMODCACHE}/${MYGO_MOD}@${MYGO_VER}"
  if [ ! -d "$MYGO_SRC/cmd/mygo" ]; then
    echo "Downloading ${WANT}..." >&2
    go mod download "$WANT" >&2
  fi
  mkdir -p "${ROOT}/.cache/bin"
  echo "Building mygo CLI (${WANT})..." >&2
  go build -C "$MYGO_SRC" -o "$MYGO_BIN" ./cmd/mygo >&2
  printf '%s\n' "$WANT" > "$VER_FILE"
fi

printf '%s\n' "$MYGO_BIN"
