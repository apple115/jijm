#!/usr/bin/env bash
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"

TMP=$(mktemp -d "${TMPDIR:-/tmp}/jijm-ios-audit.XXXXXX")
trap 'rm -rf "$TMP"' EXIT

SERVER="$TMP/server.txt"
IOS="$TMP/ios.txt"

{
  awk '/switch req.Method \{/{f=1} f && /^\tcase /{print} f && /^\tdefault:/{exit}' internal/remote/server.go |
    grep -o '"[^"]*"' | tr -d '"'
  grep -E '^\t"[a-z]+\.[a-zA-Z.]+":' internal/remote/hostgit.go |
    grep -o '"[^"]*"' | tr -d '"'
} | grep -E '^[a-z][a-zA-Z0-9_]*\.[a-zA-Z0-9.]+$' | sort -u >"$SERVER"

{
  grep -A3 'request($' ios/JijmMobile/Net/JijmClient.swift | grep -o '"[a-z][a-zA-Z_.]*"'
  grep 'request("' ios/JijmMobile/Net/JijmClient.swift | sed -E 's/.*request\("([^"]+)".*/\1/'
  grep 'method: "' ios/JijmMobile/Net/JijmClient.swift | sed -E 's/.*method: "([^"]+)".*/\1/'
} | tr -d '"' | grep -E '^[a-z][a-zA-Z0-9_]*\.[a-zA-Z0-9.]+$' | sort -u >"$IOS"

EXTRA=$(comm -13 "$SERVER" "$IOS")
MISSING=$(comm -23 "$SERVER" "$IOS")
TOTAL=$(wc -l <"$SERVER" | tr -d ' ')
USED=$(comm -12 "$SERVER" "$IOS" | wc -l | tr -d ' ')

echo "iOS 客户端覆盖：${USED}/${TOTAL} 个 host 方法"

if [ -n "$EXTRA" ]; then
  echo
  echo "iOS 调用了 host 不提供的方法（漂移，必须修复）："
  echo "$EXTRA" | sed 's/^/  /'
fi

if [ -n "$MISSING" ]; then
  echo
  echo "host 提供但 iOS 未使用（能力差额）："
  echo "$MISSING" | sed 's/^/  /'
fi

if [ -n "$EXTRA" ]; then
  exit 1
fi
