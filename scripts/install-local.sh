#!/bin/sh
# Quick local delivery: build jijm with a stable Apple Development identity
# and atomically install it to /Applications/jijm.app, then restart the app
# and its managed host.
#
# macOS keys Screen Recording and Accessibility grants to the code signature.
# An ad-hoc build has a new cdhash every time, so installing one replaces the
# signed app with a stranger and drops both grants. This script refuses such
# a build instead of installing it.
set -eu

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

out=${JIJM_INSTALL_BUILD_DIR:-build/local}
target=${JIJM_INSTALL_TARGET:-/Applications/jijm.app}
PATH="${HOME}/.bun/bin:/opt/homebrew/bin:/usr/local/go/bin:${HOME}/go/bin:${PATH}"
export PATH

MYGO_BIN="$(sh "${root}/scripts/build-mygo-cli.sh")"

"$MYGO_BIN" build \
  -platform darwin/arm64 \
  -skip-dmg \
  -skip-notarize \
  -o "$out"

app="$out/darwin-arm64/jijm.app"
host="$app/Contents/Resources/jijm-host.app/Contents/MacOS/jijm-host"
if [ ! -x "$host" ]; then
  echo "install-local: $host was not built" >&2
  exit 1
fi
codesign --verify --deep --strict "$app"
if ! codesign -dv --verbose=2 "$host" 2>&1 | grep -q '^Authority=Apple Development: '; then
  echo "install-local: refusing to install an ad-hoc signed jijm-host; macOS would drop Screen Recording and Accessibility grants" >&2
  echo "install-local: import an Apple Development certificate or set JIJM_SIGN_IDENTITY" >&2
  exit 1
fi

if [ ! -d "$target" ]; then
  echo "install-local: $target does not exist; install a signed release first" >&2
  exit 1
fi
if [ ! -w "$target/Contents" ] || [ ! -w "$(dirname "$target")" ]; then
  echo "install-local: no write access to $target or $(dirname "$target")" >&2
  exit 1
fi

version_of() {
  /usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$1/Contents/Info.plist" 2>/dev/null || true
}
old_version=$(version_of "$target")
suffix=${old_version:-unknown}
backup="$target.prev-$suffix"
if [ -e "$backup" ]; then
  backup="$backup-$(date +%H%M%S)"
fi

stage="$(dirname "$target")/.$(basename "$target").new-$$"
rm -rf "$stage"
trap 'rm -rf "$stage"' EXIT INT TERM
ditto "$app" "$stage"
codesign --verify --deep --strict "$stage"

# Stop the GUI before swapping so the next launch opens the new bundle. The
# managed host is restarted with kickstart below; an unmanaged host is left
# alone, as desktop_host_darwin.go does.
if pgrep -f "$target/Contents/MacOS/jijm$" >/dev/null 2>&1; then
  osascript -e 'tell application id "dev.jijm.app" to quit' >/dev/null 2>&1 || true
  i=0
  while pgrep -f "$target/Contents/MacOS/jijm$" >/dev/null 2>&1 && [ "$i" -lt 50 ]; do
    sleep 0.1
    i=$((i + 1))
  done
  pkill -TERM -f "$target/Contents/MacOS/jijm$" 2>/dev/null || true
fi

mv "$target" "$backup"
if ! mv "$stage" "$target"; then
  mv "$backup" "$target"
  exit 1
fi
trap - EXIT INT TERM

runtime="$HOME/Library/Application Support/jijm/host-runtime"
for plist in "$runtime"/dev.jijm.host.*.plist; do
  [ -f "$plist" ] || continue
  label=$(/usr/libexec/PlistBuddy -c 'Print :Label' "$plist" 2>/dev/null || true)
  [ -n "$label" ] || continue
  if launchctl print "gui/$(id -u)/$label" >/dev/null 2>&1; then
    launchctl kickstart -k "gui/$(id -u)/$label"
  fi
done

open "$target"
new_version=$(version_of "$target")
echo "installed jijm $new_version at $target (previous $old_version kept at $backup)"
