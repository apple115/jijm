#!/bin/sh
set -eu

export PATH="/opt/homebrew/bin:/usr/local/go/bin:${HOME}/go/bin:${PATH}"

ROOT="$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)"
cd "$ROOT"

MYGO_BIN="$(sh "${ROOT}/scripts/build-mygo-cli.sh")"
APP_VERSION="${JIJM_IOS_VERSION:-${JIJM_APP_VERSION:-$(sh "${ROOT}/scripts/app-version.sh")}}"
APP_VERSION="$(printf '%s' "$APP_VERSION" | sed 's/^v//')"
sh "${ROOT}/scripts/app-version.sh" validate "$APP_VERSION"
BUILD_NUMBER="${JIJM_IOS_BUILD_NUMBER:-$(sh "${ROOT}/scripts/app-version.sh" build-number "$APP_VERSION")}"

JIJM_APP_VERSION="$APP_VERSION" \
JIJM_IOS_BUILD_NUMBER="$BUILD_NUMBER" \
exec "$MYGO_BIN" build -platform ios/simulator -skip-build-command -debug -version "$APP_VERSION" -o build/ios-sim
