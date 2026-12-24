#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

status=0
checked=0

for anchors in docs/formal/*/anchors.txt; do
    [ -f "$anchors" ] || continue
    model="${anchors#docs/formal/}"
    model="${model%/anchors.txt}"
    while IFS= read -r line || [ -n "$line" ]; do
        line="${line%%#*}"
        read -r dir symbol extra <<<"$line" || true
        [ -n "${dir:-}" ] || continue
        if [ -n "${extra:-}" ] || [ -z "${symbol:-}" ]; then
            echo "formal anchors: $model: malformed line: $line" >&2
            status=1
            continue
        fi
        checked=$((checked + 1))
        found=0
        for gofile in "$dir"/*.go; do
            [ -f "$gofile" ] || continue
            case "$gofile" in *_test.go) continue ;; esac
            if grep -Fqw -- "$symbol" "$gofile"; then
                found=1
                break
            fi
        done
        if [ "$found" -ne 1 ]; then
            echo "formal anchors: $model: $dir no longer defines $symbol" >&2
            status=1
        fi
    done <"$anchors"
done

if [ "$status" -ne 0 ]; then
    echo "formal anchors: drift detected; update the model, its README, or its anchors.txt" >&2
    exit 1
fi
echo "formal anchors ok ($checked symbols)"
