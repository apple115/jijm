#!/bin/sh
# Build and install the universal iOS/iPadOS app (dev.jijm.mobile) onto a
# connected iPhone or iPad using CalVer (YY.MMDD.R, e.g. 26.0105.0 locally).
#
# Usage:
#   sh scripts/install-ios-device.sh [--iphone | --ipad] [device-id]
set -eu

export PATH="/opt/homebrew/bin:/usr/local/go/bin:${HOME}/go/bin:${PATH}"

ROOT="$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)"
cd "$ROOT"

DEVICE_FILTER="any"
DEVICE_ID="${JIJM_IOS_DEVICE:-}"

while [ $# -gt 0 ]; do
  case "$1" in
    --iphone)
      DEVICE_FILTER="iPhone"
      shift
      ;;
    --ipad)
      DEVICE_FILTER="iPad"
      shift
      ;;
    -h|--help)
      echo "Usage: sh scripts/install-ios-device.sh [--iphone | --ipad] [device-id]"
      exit 0
      ;;
    -*)
      echo "install-ios-device: unknown option: $1" >&2
      exit 2
      ;;
    *)
      DEVICE_ID="$1"
      shift
      ;;
  esac
done

MYGO_BIN="$(sh "${ROOT}/scripts/build-mygo-cli.sh")"

if [ -z "$DEVICE_ID" ]; then
  DEVICE_ID="$(xcrun devicectl list devices 2>/dev/null | awk -v filter="$DEVICE_FILTER" '
    (/available/ || /connected/) {
      matched = 0
      if (filter == "any" && ($0 ~ /iPhone/ || $0 ~ /iPad/)) matched = 1
      else if (filter != "any" && index($0, filter) > 0) matched = 1
      if (matched) {
        for (i = 1; i <= NF; i++) {
          if ($i ~ /^[0-9A-F]{8}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{12}$/) {
            print $i
            exit
          }
        }
      }
    }
  ')"
fi
if [ -z "$DEVICE_ID" ]; then
  if [ "$DEVICE_FILTER" = "any" ]; then
    echo "No available iPhone or iPad found. Pass a CoreDevice identifier or set JIJM_IOS_DEVICE." >&2
  else
    echo "No available ${DEVICE_FILTER} found. Pass a CoreDevice identifier or set JIJM_IOS_DEVICE." >&2
  fi
  exit 1
fi

# Personal-team profiles list only registered devices and expire after
# 7 days, and mygo only picks an installed profile — it never creates one.
# If the target device is not listed yet, build tools/ios-profile-probe
# for it once so Xcode registers the device and installs a fresh profile
# listing every registered device. See tools/ios-profile-probe/README.md.
DEVICE_UDID="$(xcrun devicectl device info details --device "$DEVICE_ID" 2>/dev/null | awk '/udid:/ { print $NF; exit }')"
profile_lists_device() {
  _udid="$1"
  for _profile in \
    "$HOME/Library/Developer/Xcode/UserData/Provisioning Profiles"/*.mobileprovision \
    "$HOME/Library/MobileDevice/Provisioning Profiles"/*.mobileprovision; do
    [ -f "$_profile" ] || continue
    _devices="$(security cms -D -i "$_profile" 2>/dev/null | plutil -extract ProvisionedDevices json - -o - 2>/dev/null)" || continue
    case "$_devices" in
      *"$_udid"*) return 0 ;;
    esac
  done
  return 1
}
if [ -n "$DEVICE_UDID" ] && ! profile_lists_device "$DEVICE_UDID"; then
  echo "Provisioning profile does not list $DEVICE_UDID yet; asking Xcode to register it via tools/ios-profile-probe..."
  PROBE_LOG="$(mktemp "${TMPDIR:-/tmp}/jijm-profile-probe.XXXXXX")"
  if ! xcodebuild -project "$ROOT/tools/ios-profile-probe/JijmProfileProbe.xcodeproj" \
      -scheme JijmProfileProbe -configuration Debug \
      -destination "platform=iOS,id=$DEVICE_UDID" \
      -allowProvisioningUpdates build CODE_SIGN_STYLE=Automatic >"$PROBE_LOG" 2>&1; then
    echo "install-ios-device: Xcode provisioning probe failed" >&2
    tail -n 50 "$PROBE_LOG" >&2
    exit 1
  fi
  rm -f "$PROBE_LOG"
  if ! profile_lists_device "$DEVICE_UDID"; then
    echo "install-ios-device: provisioning profile still does not list $DEVICE_UDID after probe build." >&2
    echo "Sign in to Xcode (Settings > Accounts) with the team Apple ID, unlock/trust the device, and retry." >&2
    exit 1
  fi
fi

APP_VERSION="${JIJM_IOS_VERSION:-${JIJM_APP_VERSION:-$(sh "${ROOT}/scripts/app-version.sh")}}"
APP_VERSION="$(printf '%s' "$APP_VERSION" | sed 's/^v//')"
sh "${ROOT}/scripts/app-version.sh" validate "$APP_VERSION"
BUILD_NUMBER="${JIJM_IOS_BUILD_NUMBER:-$(sh "${ROOT}/scripts/app-version.sh" build-number "$APP_VERSION")}"
OUT_DIR="build/ios-device"
IPA_PATH="${OUT_DIR}/ios-arm64/jijm-${APP_VERSION}.ipa"
APP_PATH="${OUT_DIR}/ios-arm64/jijm.app"

echo "Building dev.jijm.mobile ${APP_VERSION} (${BUILD_NUMBER}) for device ${DEVICE_ID}..."
JIJM_APP_VERSION="$APP_VERSION" \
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
  echo "Note: install succeeded, but launch did not complete (the device may be locked or waiting for trust). Unlock the device and open jijm manually." >&2
fi
