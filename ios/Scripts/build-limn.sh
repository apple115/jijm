#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
LIMN_REPO="${LIMN_REPO:-https://github.com/ekesti/limn}"
LIMN_COMMIT="${LIMN_COMMIT:-8d72aa65fdb7475417f4d29ca0aa3bcae83e1f30}"
ZIG_BIN="${ZIG_BIN:-/opt/homebrew/bin/zig}"
OUT="$ROOT/ios/Vendor/limn.xcframework"
HEADERS="$ROOT/ios/Vendor/limn/include"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

git clone --quiet "$LIMN_REPO" "$TMP/limn"
git -C "$TMP/limn" checkout --quiet "$LIMN_COMMIT"

build_slice() {
    local target="$1" dest="$2"
    mkdir -p "$(dirname "$dest")"
    ( cd "$TMP/limn" && "$ZIG_BIN" build -Doptimize=ReleaseFast -Dtarget="$target" ) || true
    test -f "$TMP/limn/zig-out/lib/liblimn.a"
    cp "$TMP/limn/zig-out/lib/liblimn.a" "$dest"
    rm -rf "$TMP/limn/zig-out"
}

build_slice aarch64-ios "$TMP/device/liblimn.a"
build_slice aarch64-ios-simulator "$TMP/sim-arm64/liblimn.a"
build_slice x86_64-ios-simulator "$TMP/sim-x86_64/liblimn.a"
lipo -create "$TMP/sim-arm64/liblimn.a" "$TMP/sim-x86_64/liblimn.a" -output "$TMP/sim/liblimn.a"

mkdir -p "$HEADERS"
cp "$TMP/limn/zig/include/limn.h" "$HEADERS/limn.h"
rm -rf "$OUT"
xcodebuild -create-xcframework \
    -library "$TMP/device/liblimn.a" -headers "$TMP/limn/zig/include" \
    -library "$TMP/sim/liblimn.a" -headers "$TMP/limn/zig/include" \
    -output "$OUT"
