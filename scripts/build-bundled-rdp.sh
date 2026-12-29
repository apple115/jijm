#!/bin/sh
set -eu

if [ "${JIJM_SKIP_RDP:-0}" = "1" ]; then
  echo "build-bundled-rdp: skipped (JIJM_SKIP_RDP=1)"
  exit 0
fi

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

CARGO_BIN=""
if [ -x "${HOME}/.cargo/bin/cargo" ]; then
  CARGO_BIN="${HOME}/.cargo/bin/cargo"
elif command -v cargo >/dev/null 2>&1; then
  CARGO_BIN="$(command -v cargo)"
fi

if [ -z "$CARGO_BIN" ]; then
  echo "build-bundled-rdp: cargo not found; skipping jijm-rdp" >&2
  exit 0
fi

if [ -z "${RUSTC:-}" ]; then
  if [ -x "${HOME}/.cargo/bin/rustc" ]; then
    export RUSTC="${HOME}/.cargo/bin/rustc"
  elif [ -x /opt/homebrew/bin/rustc ]; then
    export RUSTC=/opt/homebrew/bin/rustc
  fi
fi

"$CARGO_BIN" build --release --manifest-path tools/jijm-rdp/Cargo.toml

out_dir="$root/resources/darwin-arm64"
mkdir -p "$out_dir"
cp "$root/tools/jijm-rdp/target/release/jijm-rdp" "$out_dir/jijm-rdp"
chmod 755 "$out_dir/jijm-rdp"
echo "build-bundled-rdp: built $out_dir/jijm-rdp"
