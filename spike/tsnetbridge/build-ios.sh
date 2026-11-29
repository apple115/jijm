#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

out="${1:-build}"
mkdir -p "$out"
archive="$out/jijmts-ios.a"

sdk="$(xcrun --sdk iphoneos --show-sdk-path)"
clang="$(xcrun --sdk iphoneos --find clang)"
CC="\"$clang\" -isysroot \"$sdk\" -miphoneos-version-min=18.0" \
  CGO_ENABLED=1 GOOS=ios GOARCH=arm64 \
  go build -trimpath -buildmode=c-archive -o "$archive" ./capi

for sym in \
  jijm_ts_start \
  jijm_ts_login_url \
  jijm_ts_status_json \
  jijm_ts_quic_connect \
  jijm_ts_read \
  jijm_ts_write \
  jijm_ts_close_conn \
  jijm_ts_preview_start \
  jijm_ts_preview_stop \
  jijm_ts_stop \
  jijm_ts_errmsg \
  jijm_ts_free; do
  if ! nm -gU "$archive" | grep -q " _$sym\$"; then
    echo "missing symbol: $sym" >&2
    exit 1
  fi
done

echo "built $archive ($(du -h "$archive" | cut -f1))"
