#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
if [ -n "${JIJM_APP_VERSION:-}" ]; then
  printf '%s\n' "$JIJM_APP_VERSION"
  exit 0
fi
base=$(tr -d '[:space:]' < "$root/deploy/app-version-base")
if [ "$(git -C "$root" rev-parse --is-shallow-repository)" = "true" ]; then
  echo "app-version: a shallow clone has no commit count; fetch the full history" >&2
  exit 1
fi
commits=$(git -C "$root" rev-list --count HEAD)
printf '%s-preview.%s\n' "$base" "$commits"
