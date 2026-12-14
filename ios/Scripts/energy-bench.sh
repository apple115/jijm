#!/usr/bin/env bash
# Energy benchmark runner for JijmMobile.
#
# Simulator mode (--mode sim):
#   Builds (unless ENERGY_SKIP_BUILD=1) and launches dev.jijm.mobile with
#   `-jijmEnergyTrace`, captures `ENERGY sample` lines for `--duration` seconds,
#   prints proxy resource deltas (CPU s, CPU %, RSS MB, reconnects, pings,
#   disk writes, avatar ticks, Markdown applies), and asserts idle guardrails
#   when `--scenario idle`.
#
# Device mode (--mode device):
#   Attaches Instruments (`Power Profiler`) to JijmMobile on a physical iPhone
#   via `xcrun xctrace record`, exports the trace TOC, and pulls `Documents/metrics`
#   and `Documents/connection.log` via `xcrun devicectl device copy from`.
#
# Usage:
#   ios/Scripts/energy-bench.sh --mode sim --duration 20
#   ENERGY_SKIP_BUILD=1 SIM_USE_DEVICE=<UDID> ios/Scripts/energy-bench.sh --mode sim --duration 15
#   ios/Scripts/energy-bench.sh --mode device --device <UDID> --duration 60 --scenario idle
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
IOS_DIR="$ROOT/ios"
PROJECT="$IOS_DIR/JijmMobile.xcodeproj"
SCHEME="JijmMobile"
BUNDLE_ID="dev.jijm.mobile"
DERIVED="${ENERGY_DERIVED:-$IOS_DIR/build}"
APP="$DERIVED/Build/Products/Debug-iphonesimulator/JijmMobile.app"
ARTIFACTS="$IOS_DIR/.artifacts/energy"
XCODEGEN_BIN="${XCODEGEN_BIN:-/opt/homebrew/bin/xcodegen}"
LOG_PREDICATE='subsystem == "dev.jijm.mobile" AND category == "energy"'

MODE="sim"
DEVICE="${SIM_USE_DEVICE:-}"
DURATION=""
SCENARIO="idle"

while [[ $# -gt 0 ]]; do
    case "$1" in
        --mode)
            MODE="${2:-}"
            shift 2
            ;;
        --device)
            DEVICE="${2:-}"
            shift 2
            ;;
        --duration)
            DURATION="${2:-}"
            shift 2
            ;;
        --scenario)
            SCENARIO="${2:-}"
            shift 2
            ;;
        -h|--help)
            sed -n '2,22p' "${BASH_SOURCE[0]}"
            exit 0
            ;;
        *)
            echo "Unknown argument: $1" >&2
            exit 2
            ;;
    esac
done

if [[ -z "$DURATION" ]]; then
    if [[ "$MODE" == "device" ]]; then
        DURATION=60
    else
        DURATION=20
    fi
fi

mkdir -p "$ARTIFACTS"
STAMP="$(date +%Y%m%d-%H%M%S)-${MODE}-${SCENARIO}"
STREAM_PID=""
cleanup() {
    if [[ -n "${STREAM_PID:-}" ]]; then
        kill "$STREAM_PID" 2>/dev/null || true
        wait "$STREAM_PID" 2>/dev/null || true
    fi
}
trap cleanup EXIT

log_step() { printf '\n==> %s\n' "$*"; }

discover_sim_udid() {
    /usr/bin/python3 - <<'PY'
import json, subprocess, sys
raw = subprocess.check_output(["xcrun", "simctl", "list", "devices", "available", "-j"], text=True)
data = json.loads(raw)
booted = []
iphones = []
for runtime, devices in data.get("devices", {}).items():
    if "iOS" not in runtime:
        continue
    for d in devices:
        if not d.get("isAvailable", False):
            continue
        name = d.get("name", "")
        if "iPhone" not in name:
            continue
        if d.get("state") == "Booted":
            booted.append(d["udid"])
        else:
            iphones.append(d["udid"])
if booted:
    print(booted[0])
elif iphones:
    print(iphones[0])
else:
    sys.exit(1)
PY
}

run_sim_mode() {
    if [[ -z "$DEVICE" ]]; then
        DEVICE="$(discover_sim_udid)" || {
            echo "No available iPhone simulator found. Pass --device <UDID> or SIM_USE_DEVICE." >&2
            exit 1
        }
    fi

    log_step "Simulator $DEVICE (scenario=$SCENARIO, duration=${DURATION}s)"
    xcrun simctl boot "$DEVICE" >/dev/null 2>&1 || true
    xcrun simctl bootstatus "$DEVICE" -b >/dev/null

    log_step "Generate project (xcodegen)"
    (cd "$IOS_DIR" && "$XCODEGEN_BIN" generate >/dev/null)

    if [[ "${ENERGY_SKIP_BUILD:-0}" != "1" ]]; then
        log_step "Build $SCHEME (derivedData=$DERIVED)"
        BUILD_LOG="$ARTIFACTS/build-$STAMP.log"
        if ! xcodebuild \
            -project "$PROJECT" \
            -scheme "$SCHEME" \
            -destination "id=$DEVICE" \
            -derivedDataPath "$DERIVED" \
            CODE_SIGNING_ALLOWED=NO \
            build >"$BUILD_LOG" 2>&1; then
            tail -40 "$BUILD_LOG" >&2
            echo "BUILD FAILED (full log: $BUILD_LOG)" >&2
            exit 1
        fi
        tail -2 "$BUILD_LOG"
    else
        echo "    skipped build (ENERGY_SKIP_BUILD=1)"
    fi

    if [[ -d "$APP" ]]; then
        log_step "Install $BUNDLE_ID"
        xcrun simctl terminate "$DEVICE" "$BUNDLE_ID" >/dev/null 2>&1 || true
        if [[ "$SCENARIO" == "idle" && "${ENERGY_KEEP_DATA:-0}" != "1" ]]; then
            xcrun simctl uninstall "$DEVICE" "$BUNDLE_ID" >/dev/null 2>&1 || true
        fi
        xcrun simctl install "$DEVICE" "$APP"
    else
        echo "missing app at $APP (run without ENERGY_SKIP_BUILD=1 first)" >&2
        exit 1
    fi

    STREAM_LOG="$ARTIFACTS/sim-stream-$STAMP.log"
    SHOW_LOG="$ARTIFACTS/sim-logshow-$STAMP.log"
    SUMMARY_FILE="$ARTIFACTS/summary-$STAMP.txt"

    log_step "Capture ENERGY samples for ${DURATION}s"
    xcrun simctl terminate "$DEVICE" "$BUNDLE_ID" >/dev/null 2>&1 || true
    : >"$STREAM_LOG"
    xcrun simctl spawn "$DEVICE" log stream \
        --predicate "$LOG_PREDICATE" --style compact >"$STREAM_LOG" 2>&1 &
    STREAM_PID=$!
    sleep 1

    xcrun simctl launch "$DEVICE" "$BUNDLE_ID" -jijmEnergyTrace >/dev/null
    sleep "$DURATION"
    xcrun simctl terminate "$DEVICE" "$BUNDLE_ID" >/dev/null 2>&1 || true
    sleep 0.5

    kill "$STREAM_PID" 2>/dev/null || true
    wait "$STREAM_PID" 2>/dev/null || true
    STREAM_PID=""

    xcrun simctl spawn "$DEVICE" log show --last 3m \
        --predicate "$LOG_PREDICATE" --style compact >"$SHOW_LOG" 2>&1 || true

    local capture="$STREAM_LOG"
    if ! grep -q "ENERGY sample" "$STREAM_LOG"; then
        if grep -q "ENERGY sample" "$SHOW_LOG"; then
            echo "    stream missed window; falling back to log show"
            capture="$SHOW_LOG"
        else
            echo "NO ENERGY sample lines found in $STREAM_LOG or $SHOW_LOG" >&2
            exit 1
        fi
    fi

    log_step "Summary ($capture)"
    /usr/bin/python3 - "$capture" "$SCENARIO" "$SUMMARY_FILE" <<'PY'
import re, sys

log_path, scenario, summary_path = sys.argv[1], sys.argv[2], sys.argv[3]
samples = []
with open(log_path, encoding="utf-8", errors="replace") as fh:
    for line in fh:
        if "ENERGY sample" not in line:
            continue
        fields = dict(re.findall(r"([a-zA-Z0-9_]+)=([^\s]+)", line.split("ENERGY sample", 1)[1]))
        samples.append(fields)

if not samples:
    print("ERROR: 0 ENERGY samples parsed", file=sys.stderr)
    sys.exit(1)

def num(d, k, cast=float):
    try:
        return cast(d.get(k, 0))
    except (TypeError, ValueError):
        return cast(0)

first, last = samples[0], samples[-1]
int_keys = [
    "reconnects", "pings", "inbound", "disk_calls",
    "disk_bytes", "avatar_ticks", "md_applies", "thermal_tx", "bg_tx",
]
deltas = {k: num(last, k, int) - num(first, k, int) for k in int_keys}
delta_uptime = num(last, "uptime_s") - num(first, "uptime_s")
delta_cpu = num(last, "cpu_s") - num(first, "cpu_s")
avg_cpu_pct = (delta_cpu / delta_uptime * 100.0) if delta_uptime > 0.05 else num(last, "cpu_pct")

lines = [
    f"scenario={scenario} samples={len(samples)}",
    f"window_uptime_s={delta_uptime:.2f} (from {num(first, 'uptime_s'):.2f}s to {num(last, 'uptime_s'):.2f}s)",
    f"cpu_delta_s={delta_cpu:.4f} avg_cpu_pct={avg_cpu_pct:.2f}% last_rss_mb={num(last, 'rss_mb'):.2f}",
    f"power_tier={last.get('tier', '?')} thermal={last.get('thermal', '?')} low_power={last.get('low_power', '?')}",
    "deltas: " + " ".join(f"{k}={deltas[k]}" for k in int_keys),
    "totals: " + " ".join(f"{k}={num(last, k, int)}" for k in int_keys),
]

report = "\n".join(lines)
print(report)
with open(summary_path, "w", encoding="utf-8") as out:
    out.write(report + "\n")

if scenario == "idle":
    failures = []
    if deltas["avatar_ticks"] != 0 or num(last, "avatar_ticks", int) != 0:
        failures.append(f"idle avatar_ticks expected 0, got total={num(last, 'avatar_ticks', int)} delta={deltas['avatar_ticks']}")
    if deltas["disk_calls"] > 3:
        failures.append(f"idle delta disk_calls expected <= 3, got {deltas['disk_calls']}")
    if failures:
        for msg in failures:
            print("GUARDRAIL FAILED: " + msg, file=sys.stderr)
        sys.exit(1)
    print("PASS: idle energy proxy guardrails satisfied")
PY
    printf 'Summary written: %s\n' "$SUMMARY_FILE"
}

run_device_mode() {
    if [[ -z "$DEVICE" ]]; then
        echo "--device <UDID> is required in --mode device (see: xcrun devicectl list devices)" >&2
        exit 2
    fi

    local trace_path="$ARTIFACTS/device-$STAMP.trace"
    local toc_path="$ARTIFACTS/device-toc-$STAMP.xml"
    local pull_dir="$ARTIFACTS/device-data-$STAMP"
    local summary_file="$ARTIFACTS/summary-$STAMP.txt"
    mkdir -p "$pull_dir/metrics"

    log_step "Recording Power Profiler trace on device $DEVICE (${DURATION}s, scenario=$SCENARIO)"
    if ! xcrun xctrace record \
        --template 'Power Profiler' \
        --device "$DEVICE" \
        --attach JijmMobile \
        --time-limit "${DURATION}s" \
        --output "$trace_path"; then
        echo "xctrace failed. Make sure JijmMobile is open on device $DEVICE and unlocked." >&2
        exit 1
    fi

    log_step "Exporting trace TOC"
    xcrun xctrace export --input "$trace_path" --toc --output "$toc_path"

    log_step "Pulling MetricKit & connection logs from app data container"
    xcrun devicectl device copy from \
        --device "$DEVICE" \
        --domain-type appDataContainer \
        --domain-identifier "$BUNDLE_ID" \
        --source Documents/metrics \
        --destination "$pull_dir/metrics" >/dev/null 2>&1 || true

    xcrun devicectl device copy from \
        --device "$DEVICE" \
        --domain-type appDataContainer \
        --domain-identifier "$BUNDLE_ID" \
        --source Documents/connection.log \
        --destination "$pull_dir/connection.log" >/dev/null 2>&1 || true

    /usr/bin/python3 - "$trace_path" "$toc_path" "$pull_dir" "$SCENARIO" "$summary_file" <<'PY'
import glob, json, os, sys

trace_path, toc_path, pull_dir, scenario, summary_file = sys.argv[1:6]
metrics_files = sorted(glob.glob(os.path.join(pull_dir, "**", "metrickit-*.json"), recursive=True))
lines = [
    f"mode=device scenario={scenario}",
    f"trace={trace_path}",
    f"toc={toc_path}",
    f"pulled_metrickit_reports={len(metrics_files)}",
]
for path in metrics_files[-3:]:
    try:
        payload = json.load(open(path, encoding="utf-8"))
        cpu = (payload.get("cpuMetrics") or {}).get("cumulativeCPUTime", "n/a")
        gpu = (payload.get("gpuMetrics") or {}).get("cumulativeGPUTime", "n/a")
        writes = (payload.get("diskIOMetrics") or {}).get("cumulativeLogicalWrites", "n/a")
        lines.append(f"  {os.path.basename(path)}: cpu={cpu} gpu={gpu} writes={writes}")
    except Exception as exc:
        lines.append(f"  {os.path.basename(path)}: parse_error={exc}")

report = "\n".join(lines)
print(report)
with open(summary_file, "w", encoding="utf-8") as out:
    out.write(report + "\n")
PY
    printf 'Summary written: %s\n' "$summary_file"
}

case "$MODE" in
    sim)
        run_sim_mode
        ;;
    device)
        run_device_mode
        ;;
    *)
        echo "Unsupported --mode '$MODE' (expected 'sim' or 'device')" >&2
        exit 2
        ;;
esac
