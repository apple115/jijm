#!/bin/sh
# Simulator perf harness: real pairing + sync, idle power proxy, cold launch.
#
#   sh scripts/sim-perf/run.sh sync   # fresh install data? (keeps data) pair + full sync sampling
#   sh scripts/sim-perf/run.sh idle   # 60s foreground idle + 40s background idle CPU
#   sh scripts/sim-perf/run.sh cold   # terminate + relaunch, screenshot every 0.7s
#
# Env overrides: SIM_UDID (default: first created "jijm-perf" or first available),
# OUT (default ~/sim-perf-out), SKIP_BUILD=1, KEEP_PAIR=1 (skip pair-device cleanup).
# Requires: sim-use, xcrun simctl, go. The desktop host must be running; the
# pairing device is created/removed over the host local socket (no restart).
set -eu
export PATH="/opt/homebrew/bin:/usr/local/go/bin:$HOME/go/bin:$PATH"
ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)"
cd "$ROOT"
OUT="${OUT:-$HOME/sim-perf-out}"
mkdir -p "$OUT/shots"
PHASE="${1:-sync}"

UDID="${SIM_UDID:-}"
if [ -z "$UDID" ]; then
  UDID="$(xcrun simctl list devices | awk '/jijm-perf/ {for(i=1;i<=NF;i++) if($i ~ /^[0-9A-F-]{36}$/) print $i; exit}')"
fi
if [ -z "$UDID" ]; then
  UDID="$(xcrun simctl create jijm-perf "iPhone 16 Pro" "com.apple.CoreSimulator.SimRuntime.iOS-26-5")"
fi
echo "simulator: $UDID"
xcrun simctl bootstatus "$UDID" -b >/dev/null 2>&1 || xcrun simctl boot "$UDID" || true

if [ "${SKIP_BUILD:-}" != "1" ]; then
  sh scripts/build-ios-sim.sh
fi
APP="build/ios-sim/ios-simulator/jijm.app"
xcrun simctl install "$UDID" "$APP"

pair_device=""
cleanup() {
  if [ -n "$pair_device" ] && [ "${KEEP_PAIR:-}" != "1" ]; then
    go run ./scripts/sim-perf/pair remove "$pair_device" >/dev/null 2>&1 || true
    echo "removed pair device $pair_device"
  fi
}
trap cleanup EXIT INT TERM

host_pid() { pgrep -f "jijm-host run" | head -1; }
app_pid() { pgrep -f "CoreSimulator.*jijm.app/jijm" | head -1; }
container_dir() {
  xcrun simctl get_app_container "$UDID" dev.jijm.mobile data
}

sampler() { # sampler <pid> <secs> <out> <interval>
  python3 scripts/sim-perf/sample.py "$1" "$(host_pid)" "$2" "$3" "$4"
}

case "$PHASE" in
sync)
  xcrun simctl terminate "$UDID" dev.jijm.mobile >/dev/null 2>&1 || true
  sleep 1
  LAUNCH_OUT="$(xcrun simctl launch --stdout="$OUT/app-stdout.log" --stderr="$OUT/app-stderr.log" "$UDID" dev.jijm.mobile)"
  APID="$(echo "$LAUNCH_OUT" | awk '{print $2}')"
  echo "app pid: $APID"
  sleep 4
  NAME="sim-perf-$(date +%H%M%S)"
  go run ./scripts/sim-perf/pair create "$NAME" >"$OUT/pair-uri.txt" 2>"$OUT/pair-device.txt"
  pair_device="$(awk '/device_id:/ {print $2}' "$OUT/pair-device.txt")"
  echo "pair device: $pair_device"
  CONT="$(container_dir)/Library/Application Support/jijm/jijm"
  # sampler runs until container size stable 15s (max 280s)
  python3 scripts/sim-perf/sample.py "$APID" "$(host_pid)" 280 "$OUT/sync-samples.json" \
    --container "$CONT" --until-stable 15 >"$OUT/sync.log" 2>&1 &
  SAMP=$!
  xcrun simctl openurl "$UDID" "$(cat "$OUT/pair-uri.txt")"
  sleep 1
  # confirm the system "Open in jijm?" dialog (first pairing only)
  sim-use describe-ui --udid "$UDID" >"$OUT/ui-dialog.txt" 2>&1 || true
  OPEN_ALIAS="$(grep -E 'Button  "Open"' "$OUT/ui-dialog.txt" | awk '{print $1}' | head -1 || true)"
  if [ -n "$OPEN_ALIAS" ]; then sim-use tap "$OPEN_ALIAS" --udid "$UDID" || true; fi
  # dismiss a possible second dialog for the same URL later on
  wait $SAMP || true
  echo "sync sampling done; see $OUT/sync-samples.json"
  echo "host metrics:"; cat "$HOME/Library/Application Support/jijm/host-metrics.json" || true
  ;;
idle)
  APID="$(app_pid)"
  [ -n "$APID" ] || { echo "app not running; run sync phase first" >&2; exit 1; }
  sampler "$APID" 60 "$OUT/idle-fg.json" 1.0
  sim-use button home --udid "$UDID" || true
  sleep 3
  sampler "$APID" 40 "$OUT/idle-bg.json" 1.0
  xcrun simctl launch "$UDID" dev.jijm.mobile >/dev/null || true
  ;;
cold)
  xcrun simctl terminate "$UDID" dev.jijm.mobile >/dev/null 2>&1 || true
  sleep 2
  LAUNCH_OUT="$(xcrun simctl launch --stdout="$OUT/app-stdout.log" --stderr="$OUT/app-stderr.log" "$UDID" dev.jijm.mobile)"
  APID="$(echo "$LAUNCH_OUT" | awk '{print $2}')"
  python3 scripts/sim-perf/sample.py "$APID" "$(host_pid)" 25 "$OUT/cold-samples.json" 0.5 >"$OUT/cold.log" 2>&1 &
  SAMP=$!
  i=0
  while [ $i -lt 24 ]; do
    i=$((i+1))
    xcrun simctl io "$UDID" screenshot "$OUT/shots/cold-$(printf %02d $i).png" >/dev/null 2>&1 || true
    sleep 0.7
  done
  wait $SAMP || true
  echo "cold launch shots in $OUT/shots; cpu in $OUT/cold-samples.json"
  ;;
*)
  echo "usage: $0 sync|idle|cold" >&2; exit 2 ;;
esac
