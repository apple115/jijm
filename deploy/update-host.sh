#!/bin/sh
# update-host.sh — install the rolling Linux jijm-host build from the public
# release repository.
#
# Usage:
#   sudo sh deploy/update-host.sh
#   sh deploy/update-host.sh --check
#
# Environment overrides:
#   JIJM_HOST_RELEASE_BASE  release asset base URL
#   JIJM_HOST_BIN           installed binary path
#   JIJM_HOST_SERVICE       systemd unit name (default: jijm-host)
#
# The published binaries are unsigned. This script verifies the download with
# the SHA-256 checksum published beside it; that detects a damaged or swapped
# file, not a compromised release account.

set -eu

DEFAULT_RELEASE_BASE="https://github.com/apple115/jijm-releases/releases/download/host-latest"

usage() {
  cat <<'EOF'
Usage: sh deploy/update-host.sh [--check]

Install the latest Linux jijm-host build from the public release repository.
If the installed binary already matches, nothing is changed.

  --check     download only the .sha256 file and compare it with the installed
              binary; exit 0 when it is up to date, 1 when an update is
              available
  -h, --help  show this help

Environment overrides:
  JIJM_HOST_RELEASE_BASE  release asset base URL (default: host-latest release)
  JIJM_HOST_BIN           installed binary path (default: the jijm-host unit's
                          ExecStart path, else /usr/local/bin/jijm-host)
  JIJM_HOST_SERVICE       systemd unit name (default: jijm-host)

The service is stopped, the binary replaced, and the service started again.
The previous binary is kept beside it as <binary>.pre-<UTC timestamp>.
EOF
}

if [ "$#" -gt 1 ]; then
  echo "update-host: too many arguments" >&2
  usage >&2
  exit 2
fi

mode=install
case "${1:-}" in
  --check) mode=check ;;
  -h|--help) usage; exit 0 ;;
  "") ;;
  *) echo "update-host: unknown argument: $1" >&2; usage >&2; exit 2 ;;
esac

if ! command -v sha256sum >/dev/null 2>&1; then
  echo "update-host: sha256sum is required (coreutils)" >&2
  exit 1
fi

machine="$(uname -m)"
case "$machine" in
  x86_64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *)
    echo "update-host: unsupported architecture: $machine (expected x86_64 or aarch64/arm64)" >&2
    exit 1
    ;;
esac

service="${JIJM_HOST_SERVICE:-jijm-host}"

if [ -n "${JIJM_HOST_BIN:-}" ]; then
  bin="$JIJM_HOST_BIN"
else
  bin=""
  if command -v systemctl >/dev/null 2>&1; then
    exec_start="$(systemctl show -p ExecStart --value "$service" 2>/dev/null || true)"
    bin="$(printf '%s\n' "$exec_start" | sed -n 's/.*path=\([^ ;]*\).*/\1/p' | head -n 1)"
    if [ -z "$bin" ]; then
      # Fall back to the first argv token inside the same ExecStart value if
      # the systemd output does not expose path=.
      bin="$(printf '%s\n' "$exec_start" | sed -n 's/.*argv\[\]=\([^ ;]*\).*/\1/p' | head -n 1)"
    fi
  fi
  if [ -z "$bin" ]; then
    bin=/usr/local/bin/jijm-host
  fi
fi

base="${JIJM_HOST_RELEASE_BASE:-$DEFAULT_RELEASE_BASE}"
base="${base%/}"
name="jijm-host-linux-$arch"
bin_url="$base/$name"
sha_url="$base/$name.sha256"

tmp=""
cleanup() {
  if [ -n "$tmp" ]; then
    rm -rf "$tmp"
  fi
}
trap cleanup 0
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

fetch() {
  url="$1"
  out="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --retry 3 -o "$out" "$url"
  elif command -v wget >/dev/null 2>&1; then
    wget -q -O "$out" "$url"
  else
    echo "update-host: curl or wget is required" >&2
    exit 1
  fi
}

if [ ! -f "$bin" ]; then
  echo "update-host: installed binary not found: $bin" >&2
  exit 1
fi
if [ ! -r "$bin" ]; then
  echo "update-host: cannot read installed binary: $bin" >&2
  exit 1
fi
installed="$(sha256sum "$bin" | awk 'NR == 1 { print $1 }')"

tmp="$(mktemp -d "${TMPDIR:-/tmp}/jijm-host-update.XXXXXX")"
fetch "$sha_url" "$tmp/$name.sha256"
expected="$(awk 'NR == 1 { print $1 }' "$tmp/$name.sha256")"
if ! printf '%s' "$expected" | grep -Eq '^[0-9a-f]{64}$'; then
  echo "update-host: $sha_url does not contain a SHA-256 checksum" >&2
  exit 1
fi

if [ "$mode" = check ]; then
  if [ "$installed" = "$expected" ]; then
    echo "jijm-host is up to date (sha256 $installed)"
    exit 0
  fi
  echo "update available: installed $installed, published $expected"
  exit 1
fi

echo "Downloading $bin_url"
fetch "$bin_url" "$tmp/$name"
if [ ! -s "$tmp/$name" ]; then
  echo "update-host: downloaded binary is empty: $bin_url" >&2
  exit 1
fi
# Compare the digest directly instead of running sha256sum -c: a checksum file
# whose first field is a valid digest but whose body is malformed verifies
# nothing, and -c would still succeed.
actual="$(sha256sum "$tmp/$name" | awk 'NR == 1 { print $1 }')"
if [ "$actual" != "$expected" ]; then
  echo "update-host: checksum mismatch for $bin_url" >&2
  echo "update-host: expected $expected, got $actual" >&2
  exit 1
fi

if [ "$installed" = "$expected" ]; then
  echo "jijm-host is up to date (sha256 $installed)"
  exit 0
fi

if [ "$(id -u)" -ne 0 ] && ! command -v sudo >/dev/null 2>&1; then
  echo "update-host: root or sudo is required to replace $bin and control $service" >&2
  exit 1
fi

run_privileged() {
  if [ "$(id -u)" -eq 0 ]; then
    "$@"
  else
    sudo "$@"
  fi
}

timestamp="$(date -u +%Y%m%dT%H%M%SZ)"
backup="$bin.pre-$timestamp"
if [ -e "$backup" ]; then
  backup="$backup-$$"
fi

echo "Backing up $bin to $backup"
run_privileged cp -p "$bin" "$backup"

echo "Stopping $service"
run_privileged systemctl stop "$service"

echo "Installing $bin"
run_privileged install -m 0755 "$tmp/$name" "$bin"

echo "Starting $service"
start_status=0
run_privileged systemctl start "$service" || start_status=$?

active=0
if [ "$start_status" -eq 0 ]; then
  tries=0
  while [ "$tries" -lt 10 ]; do
    if run_privileged systemctl is-active --quiet "$service"; then
      active=1
      break
    fi
    tries=$((tries + 1))
    sleep 1
  done
fi

if [ "$start_status" -ne 0 ] || [ "$active" -ne 1 ]; then
  echo "update-host: $service did not become active; rolling back" >&2
  run_privileged systemctl stop "$service" >/dev/null 2>&1 || true
  if ! run_privileged cp -p "$backup" "$bin"; then
    echo "update-host: could not restore $backup" >&2
  fi
  if run_privileged systemctl start "$service"; then
    echo "update-host: rolled back to $backup; $service is running again" >&2
  else
    echo "update-host: rolled back to $backup, but $service did not start" >&2
  fi
  echo "update-host: last $service log lines:" >&2
  run_privileged journalctl -u "$service" -n 50 --no-pager >&2 || true
  exit 1
fi

echo "jijm-host updated: $bin (sha256 $expected)"
echo "Previous binary kept at $backup"
