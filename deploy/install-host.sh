#!/bin/sh
# install-host.sh — install or update the Linux jijm-host from the public
# release repository in one command.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/apple115/jijm/master/deploy/install-host.sh | sudo sh
#   sudo sh deploy/install-host.sh
#
# Fresh machine: downloads and verifies the binary, creates the jijm system
# user and directories, installs the systemd unit, and starts the service.
# Existing install (binary + unit present): behaves like update-host.sh —
# backup, stop, replace, start, and roll back if it does not become active.
#
# Environment overrides:
#   JIJM_HOST_RELEASE_BASE  release asset base URL
#   JIJM_HOST_UNIT_URL      systemd unit URL used when installing the unit
#   JIJM_HOST_BIN           installed binary path (existing installs only)
#   JIJM_HOST_SERVICE       systemd unit name (existing installs only)
#
# The published binaries are unsigned. They are verified against the SHA-256
# checksum published beside them; that detects a damaged or swapped file, not
# a compromised release account.

set -eu

DEFAULT_RELEASE_BASE="https://github.com/apple115/jijm-releases/releases/download/host-latest"
DEFAULT_UNIT_URL="https://raw.githubusercontent.com/apple115/jijm/master/deploy/jijm-host.service"
DEFAULT_BIN="/usr/local/bin/jijm-host"
DEFAULT_SERVICE="jijm-host"

usage() {
  cat <<'EOF'
Usage: install-host.sh [--help]

Install or update the Linux jijm-host from the public release repository.
Run as root, or pipe to sudo sh for a fresh install:

  curl -fsSL https://raw.githubusercontent.com/apple115/jijm/master/deploy/install-host.sh | sudo sh

Environment overrides:
  JIJM_HOST_RELEASE_BASE  release asset base URL
  JIJM_HOST_UNIT_URL      systemd unit URL used when installing the unit
  JIJM_HOST_BIN           installed binary path (existing installs only)
  JIJM_HOST_SERVICE       systemd unit name (existing installs only)

The service is installed as jijm-host under the jijm system user; data stays
in /var/lib/jijm and is never touched by this script.
EOF
}

if [ "$#" -gt 1 ]; then
  echo "install-host: too many arguments" >&2
  usage >&2
  exit 2
fi
case "${1:-}" in
  -h|--help) usage; exit 0 ;;
  "") ;;
  *) echo "install-host: unknown argument: $1" >&2; usage >&2; exit 2 ;;
esac

if [ "$(uname -s)" != "Linux" ]; then
  echo "install-host: this script supports Linux with systemd only" >&2
  exit 1
fi
if [ "$(id -u)" -ne 0 ]; then
  echo "install-host: root is required; run it with sudo" >&2
  exit 1
fi
for tool in systemctl sha256sum; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "install-host: $tool is required" >&2
    exit 1
  fi
done

machine="$(uname -m)"
case "$machine" in
  x86_64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *)
    echo "install-host: unsupported architecture: $machine (expected x86_64 or aarch64/arm64)" >&2
    exit 1
    ;;
esac

bin="${JIJM_HOST_BIN:-$DEFAULT_BIN}"
service="${JIJM_HOST_SERVICE:-$DEFAULT_SERVICE}"
service="${service%.service}"
unit_path="/etc/systemd/system/$service.service"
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
    echo "install-host: curl or wget is required" >&2
    exit 1
  fi
}

tmp="$(mktemp -d "${TMPDIR:-/tmp}/jijm-host-install.XXXXXX")"

fetch "$sha_url" "$tmp/$name.sha256"
expected="$(awk 'NR == 1 { print $1 }' "$tmp/$name.sha256")"
if ! printf '%s' "$expected" | grep -Eq '^[0-9a-f]{64}$'; then
  echo "install-host: $sha_url does not contain a SHA-256 checksum" >&2
  exit 1
fi

bin_exists=0
if [ -f "$bin" ]; then
  bin_exists=1
fi
unit_exists=0
if [ -f "$unit_path" ]; then
  unit_exists=1
fi
mode=install
installed=""
if [ "$bin_exists" -eq 1 ]; then
  installed="$(sha256sum "$bin" | awk 'NR == 1 { print $1 }')"
  if [ "$unit_exists" -eq 1 ]; then
    mode=update
    if [ "$installed" = "$expected" ]; then
      echo "jijm-host is up to date: $bin (sha256 $installed)"
      exit 0
    fi
  fi
fi

need_bin=1
if [ "$bin_exists" -eq 1 ] && [ "$installed" = "$expected" ]; then
  need_bin=0
fi
need_unit=0
if [ "$unit_exists" -eq 0 ]; then
  need_unit=1
fi

if [ "$need_bin" -eq 1 ]; then
  echo "Downloading $bin_url"
  fetch "$bin_url" "$tmp/$name"
  if [ ! -s "$tmp/$name" ]; then
    echo "install-host: downloaded binary is empty: $bin_url" >&2
    exit 1
  fi
  # Compare the digest directly instead of running sha256sum -c: a malformed
  # checksum file must not turn into a false pass.
  actual="$(sha256sum "$tmp/$name" | awk 'NR == 1 { print $1 }')"
  if [ "$actual" != "$expected" ]; then
    echo "install-host: checksum mismatch for $bin_url" >&2
    echo "install-host: expected $expected, got $actual" >&2
    exit 1
  fi
fi

if [ "$need_unit" -eq 1 ]; then
  unit_url="${JIJM_HOST_UNIT_URL:-$DEFAULT_UNIT_URL}"
  fetch "$unit_url" "$tmp/$service.service"
  if [ ! -s "$tmp/$service.service" ] || ! grep -q '^\[Unit\]' "$tmp/$service.service"; then
    echo "install-host: downloaded systemd unit is invalid: $unit_url" >&2
    exit 1
  fi
fi

start_service() {
  start_status=0
  systemctl start "$service" || start_status=$?

  active=0
  if [ "$start_status" -eq 0 ]; then
    tries=0
    while [ "$tries" -lt 10 ]; do
      if systemctl is-active --quiet "$service"; then
        active=1
        break
      fi
      tries=$((tries + 1))
      sleep 1
    done
  fi

  if [ "$start_status" -ne 0 ] || [ "$active" -ne 1 ]; then
    return 1
  fi
  return 0
}

if [ "$mode" = update ]; then
  timestamp="$(date -u +%Y%m%dT%H%M%SZ)"
  backup="$bin.pre-$timestamp"
  if [ -e "$backup" ]; then
    backup="$backup-$$"
  fi

  echo "Backing up $bin to $backup"
  cp -p "$bin" "$backup"

  echo "Stopping $service"
  systemctl stop "$service"

  echo "Installing $bin"
  install -m 0755 "$tmp/$name" "$bin"

  echo "Starting $service"
  if ! start_service; then
    echo "install-host: $service did not become active; rolling back" >&2
    systemctl stop "$service" >/dev/null 2>&1 || true
    if ! cp -p "$backup" "$bin"; then
      echo "install-host: could not restore $backup" >&2
    fi
    if systemctl start "$service"; then
      echo "install-host: rolled back to $backup; $service is running again" >&2
    else
      echo "install-host: rolled back to $backup, but $service did not start" >&2
    fi
    echo "install-host: last $service log lines:" >&2
    journalctl -u "$service" -n 50 --no-pager >&2 || true
    exit 1
  fi

  echo "jijm-host updated: $bin (sha256 $expected)"
  echo "Previous binary kept at $backup"
  exit 0
fi

echo "Installing jijm system user and directories"
if ! getent group jijm >/dev/null 2>&1; then
  groupadd --system jijm
fi
if ! id jijm >/dev/null 2>&1; then
  useradd --system --create-home --home-dir /var/lib/jijm \
    --shell /usr/sbin/nologin --gid jijm jijm
fi
install -d -m 0750 -o jijm -g jijm /var/lib/jijm
install -d -m 0750 -o root -g jijm /etc/jijm

if [ "$need_bin" -eq 1 ]; then
  echo "Installing $bin"
  mkdir -p "$(dirname "$bin")"
  install -m 0755 "$tmp/$name" "$bin"
fi
if [ "$need_unit" -eq 1 ]; then
  echo "Installing $unit_path"
  install -m 0644 "$tmp/$service.service" "$unit_path"
fi

systemctl daemon-reload
systemctl enable "$service" >/dev/null 2>&1 || systemctl enable "$service"

echo "Starting $service"
if ! start_service; then
  echo "install-host: $service did not become active" >&2
  systemctl stop "$service" >/dev/null 2>&1 || true
  echo "install-host: last $service log lines:" >&2
  journalctl -u "$service" -n 50 --no-pager >&2 || true
  exit 1
fi

echo "jijm-host installed: $bin (sha256 $expected)"
echo "Service: $service (enabled, running)"
echo "Next: install/configure hc and the agent CLIs, then pair a phone:"
echo "  sudo systemctl stop $service"
echo "  sudo -u jijm -H $bin pair --name '<host label>'"
echo "  sudo systemctl start $service"
