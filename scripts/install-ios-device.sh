#!/bin/sh
set -eu

export PATH="/opt/homebrew/bin:/usr/local/go/bin:${HOME}/go/bin:${PATH}"

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
cd "$ROOT"

MYGO_BIN="$(sh "${ROOT}/scripts/build-mygo-cli.sh")"

DEVICE_ID="${1:-${JIJM_IOS_DEVICE:-}}"
if [ -z "$DEVICE_ID" ]; then
  DEVICE_ID="$(xcrun devicectl list devices 2>/dev/null | awk '/available/ && /iPhone/ { for (i = 1; i <= NF; i++) if ($i ~ /^[0-9A-F]{8}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{12}$/) { print $i; exit } }')"
fi
if [ -z "$DEVICE_ID" ]; then
  echo "No available iPhone found. Pass a CoreDevice identifier as argument or set JIJM_IOS_DEVICE." >&2
  exit 1
fi

APP_VERSION="${JIJM_IOS_VERSION:-0.1.115}"
BUILD_NUMBER="${JIJM_IOS_BUILD_NUMBER:-$(git rev-list --count HEAD)}"
OUT_DIR="build/ios-device"
IPA_PATH="${OUT_DIR}/ios-arm64/jijm-${APP_VERSION}.ipa"
APP_PATH="${OUT_DIR}/ios-arm64/jijm.app"

echo "Building dev.jijm.mobile ${APP_VERSION} (${BUILD_NUMBER}) for device ${DEVICE_ID}..."
JIJM_IOS_DISTRIBUTION="${JIJM_IOS_DISTRIBUTION:-development}" \
JIJM_IOS_BUILD_NUMBER="$BUILD_NUMBER" \
"$MYGO_BIN" build -platform ios/arm64 -skip-build-command -version "$APP_VERSION" -o "$OUT_DIR"

if [ ! -f "$IPA_PATH" ]; then
  echo "Expected IPA not found at ${IPA_PATH}" >&2
  exit 1
fi

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/jijm-ipa.XXXXXX")"
trap 'rm -rf "$TMP_DIR"' EXIT
ditto -x -k "$IPA_PATH" "$TMP_DIR"

if [ ! -d "${TMP_DIR}/Payload/jijm.app" ]; then
  echo "Expected Payload/jijm.app inside ${IPA_PATH}" >&2
  exit 1
fi

rm -rf "$APP_PATH"
mv "${TMP_DIR}/Payload/jijm.app" "$APP_PATH"

echo "Verifying code signature..."
codesign --verify --deep --strict "$APP_PATH"

echo "Installing onto ${DEVICE_ID}..."
xcrun devicectl device install app --device "$DEVICE_ID" "$APP_PATH"

echo "Launching dev.jijm.mobile on ${DEVICE_ID}..."
if ! xcrun devicectl device process launch --device "$DEVICE_ID" --terminate-existing dev.jijm.mobile; then
  echo "Note: install succeeded, but launch did not complete (the device may be locked or waiting for trust). Unlock the iPhone and open jijm manually." >&2
fi
