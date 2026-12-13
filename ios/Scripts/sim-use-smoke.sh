#!/usr/bin/env bash
# End-to-end smoke test for the jijm iOS companion app.
#
# It discovers an available iPhone simulator, builds the app and the Go fixture
# server, starts the fixture on loopback, injects its jijm:// pairing URI with
# simctl, then drives the real UI through sim-use. Every assertion therefore
# exercises the live QUIC transport, PSK handshake and encrypted frames rather
# than sample data.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
IOS_DIR="$ROOT/ios"
PROJECT="$IOS_DIR/JijmMobile.xcodeproj"
SCHEME="JijmMobile"
BUNDLE_ID="dev.jijm.mobile"
# A second concurrent smoke run must not share DerivedData with the first;
# JIJM_IOS_DERIVED points it at a private directory.
DERIVED="${JIJM_IOS_DERIVED:-$IOS_DIR/build}"
APP="$DERIVED/Build/Products/Debug-iphonesimulator/JijmMobile.app"
ARTIFACTS="$IOS_DIR/.artifacts"
SIM_USE_BIN="${SIM_USE_BIN:-sim-use}"
XCODEGEN_BIN="${XCODEGEN_BIN:-/opt/homebrew/bin/xcodegen}"
# The fixture speaks QUIC over UDP, and jijm itself may already own 47800 when
# the desktop app is running. Take the first free port unless one was pinned.
pick_fixture_port() {
    local port
    for port in $(seq 47800 47900); do
        if ! lsof -nP -iUDP:"$port" >/dev/null 2>&1; then
            echo "$port"
            return
        fi
    done
    echo 47800
}
FIXTURE_PORT="${JIJM_FIXTURE_PORT:-$(pick_fixture_port)}"
# JIJM_SMOKE_RELAY_ONLY=1 pairs without direct hosts, so every byte travels
# through the loopback WS relay that stands in for the Cloudflare Worker.
RELAY_ONLY="${JIJM_SMOKE_RELAY_ONLY:-0}"
# JIJM_FIXTURE_RELAY_URL points the fixture at a deployed Worker instead of
# its loopback stand-in, e.g. https://jijm-relay.<account>.workers.dev.
FIXTURE_RELAY_URL="${JIJM_FIXTURE_RELAY_URL:-}"
# The settings card names the relay by host; a deployed Worker's host comes
# from its URL, the loopback stand-in is always 127.0.0.1.
RELAY_HOST="127.0.0.1"
if [[ -n "$FIXTURE_RELAY_URL" ]]; then
    RELAY_HOST="${FIXTURE_RELAY_URL#*://}"
    RELAY_HOST="${RELAY_HOST%%/*}"
fi
APP_VERSION="$(sed -nE 's/^[[:space:]]*MARKETING_VERSION:[[:space:]]*"([^"]+)".*/\1/p' "$IOS_DIR/project.yml" | head -n 1)"
APP_VERSION="${APP_VERSION:-0.1.0}"
# The reply is deliberately ASCII: the simulator pasteboard bridge only
# accepts US keyboard characters in some Xcode versions, and the smoke must
# pass on any machine. The Chinese fixture reply still proves UTF-8 display.
REPLY_TEXT="reply from the smoke run"
FIXTURE_REPLY="收到。我会继续盯着这次运行，有变化就同步。"
# 96x64 solid orange PNG; added to the simulator library so the system photo
# picker has one known-newest cell to select.
SEED_PHOTO_B64="iVBORw0KGgoAAAANSUhEUgAAAGAAAABACAYAAADlNHIOAAAAc0lEQVR42u3RMQEAAAjDMBRNKEpxATJ4ctRAU9NZ/VUmAAAgAAAEAIAAABAAAAIAQAAACAAAAQAgAAAEAIAAABAAAAIAQAAACAAAAQAgAAAEAIAAABAAAAIAQAAACAAAAQAgAAAEAIAAABAAAAIAQAAAKHvhIeujb7+RaAAAAABJRU5ErkJggg=="

TMP_DIR="$(mktemp -d)"
# The binary's file name carries no "jijm" so a broad cleanup pkill from
# another session on this Mac cannot take the fixture down mid-run.
FIXTURE_BIN="$TMP_DIR/e2e-fixture"
FIXTURE_STATE="$TMP_DIR/fixture-state"
FIXTURE_OUT="$TMP_DIR/fixture.out"
FIXTURE_ERR="$TMP_DIR/fixture.err"
FIXTURE_PID=""
FIXTURE_URI=""
OUTLINE_FILE="$TMP_DIR/outline.json"
mkdir -p "$ARTIFACTS"

# MARK: - Fixture lifecycle

stop_fixture() {
    local pid="$FIXTURE_PID"
    FIXTURE_PID=""
    [[ -n "$pid" ]] || return 0
    kill -0 "$pid" 2>/dev/null || return 0
    kill "$pid" 2>/dev/null || true
    local i
    for _ in $(seq 1 50); do
        if ! kill -0 "$pid" 2>/dev/null; then
            wait "$pid" 2>/dev/null || true
            return 0
        fi
        sleep 0.1
    done
    kill -9 "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
    return 0
}

cleanup() {
    stop_fixture
    rm -rf "$TMP_DIR"
}
trap cleanup EXIT

start_fixture() {
    : >"$FIXTURE_OUT"
    local args=(-state "$FIXTURE_STATE" -port "$FIXTURE_PORT")
    if [[ "$RELAY_ONLY" == "1" ]]; then
        args+=(-relay-only)
    fi
    if [[ -n "$FIXTURE_RELAY_URL" ]]; then
        args+=(-relay-url "$FIXTURE_RELAY_URL")
    fi
    "$FIXTURE_BIN" "${args[@]}" >"$FIXTURE_OUT" 2>>"$FIXTURE_ERR" &
    FIXTURE_PID=$!

    local deadline=$((SECONDS + 15))
    local uri=""
    while (( SECONDS < deadline )); do
        if ! kill -0 "$FIXTURE_PID" 2>/dev/null; then
            cat "$FIXTURE_ERR" >&2 || true
            fail "fixture exited before printing a pairing URI"
        fi
        uri="$(head -n 1 "$FIXTURE_OUT" 2>/dev/null || true)"
        if [[ "$uri" == jijm://pair?* ]]; then
            FIXTURE_URI="$uri"
            if [[ -n "$FIXTURE_RELAY_URL" ]]; then
                echo "    fixture ready on 127.0.0.1:$FIXTURE_PORT (relay $FIXTURE_RELAY_URL)"
            elif [[ "$RELAY_ONLY" == "1" ]]; then
                echo "    fixture ready on 127.0.0.1:$FIXTURE_PORT (relay only)"
            else
                echo "    fixture ready on 127.0.0.1:$FIXTURE_PORT"
            fi
            return 0
        fi
        sleep 0.1
    done
    cat "$FIXTURE_ERR" >&2 || true
    fail "fixture did not print a pairing URI"
}

# MARK: - Simulator discovery

UDID="${SIM_USE_DEVICE:-}"
if [[ -z "$UDID" ]]; then
    UDID="$(xcrun simctl list devices available --json | /usr/bin/python3 -I -c '
import json, sys
data = json.load(sys.stdin)
for runtime, devices in data.get("devices", {}).items():
    if "iOS" not in runtime:
        continue
    for device in devices:
        if device.get("isAvailable") and device.get("name", "").startswith("iPhone"):
            print(device["udid"])
            sys.exit(0)
sys.exit(1)
')" || true
fi

if [[ -z "$UDID" ]]; then
    echo "No available iPhone simulator found. Set SIM_USE_DEVICE to a simulator UDID." >&2
    exit 1
fi

echo "==> Simulator: $UDID"
xcrun simctl boot "$UDID" >/dev/null 2>&1 || true
xcrun simctl bootstatus "$UDID" -b >/dev/null

# MARK: - Helpers

simu() {
    "$SIM_USE_BIN" "$@" --device "$UDID"
}

fail() {
    echo "" >&2
    echo "FAIL: $*" >&2
    echo "--- visible outline ---" >&2
    simu describe-ui >&2 || true
    echo "------------------------" >&2
    exit 1
}

describe() {
    simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>"$TMP_DIR/describe.err" || {
        cat "$TMP_DIR/describe.err" >&2
        fail "describe-ui failed"
    }
}

entry_field() {
    /usr/bin/python3 -I - "$OUTLINE_FILE" "$1" "$2" <<'PY'
import json, sys
path, target, field = sys.argv[1], sys.argv[2], sys.argv[3]
with open(path, "r", encoding="utf-8") as handle:
    data = json.load(handle)
for entry in data.get("data", {}).get("entries", []):
    if entry.get("uniqueId") == target:
        value = entry.get(field)
        if value is None:
            print("")
        elif isinstance(value, str):
            print(value)
        else:
            print(json.dumps(value, ensure_ascii=False))
        sys.exit(0)
sys.exit(1)
PY
}

has_id() {
    entry_field "$1" uniqueId >/dev/null 2>&1
}

has_label() {
    /usr/bin/python3 -I - "$OUTLINE_FILE" "$1" <<'PY'
import json, sys
path, target = sys.argv[1], sys.argv[2]
with open(path, "r", encoding="utf-8") as handle:
    data = json.load(handle)
for entry in data.get("data", {}).get("entries", []):
    if entry.get("label") == target:
        sys.exit(0)
sys.exit(1)
PY
}

assert_id() {
    if ! has_id "$1"; then
        fail "missing #$1"
    fi
}

assert_absent() {
    if has_id "$1"; then
        fail "#$1 should not be present"
    fi
}

assert_label() {
    local label
    label="$(entry_field "$1" label 2>/dev/null)" || fail "missing #$1"
    [[ "$label" == *"$2"* ]] || fail "#$1 label is '$label', expected to contain '$2'"
}

assert_value() {
    local value
    value="$(entry_field "$1" value 2>/dev/null)" || fail "missing #$1"
    [[ "$value" == "$2" ]] || fail "#$1 value is '$value', expected '$2'"
}

assert_label_matches() {
    local label
    label="$(entry_field "$1" label 2>/dev/null)" || fail "missing #$1"
    [[ "$label" =~ $2 ]] || fail "#$1 label is '$label', expected to match '$2'"
}

assert_value_contains() {
    local value
    value="$(entry_field "$1" value 2>/dev/null)" || fail "missing #$1"
    [[ "$value" == *"$2"* ]] || fail "#$1 value is '$value', expected to contain '$2'"
}

assert_value_matches() {
    local value
    value="$(entry_field "$1" value 2>/dev/null)" || fail "missing #$1"
    [[ "$value" =~ $2 ]] || fail "#$1 value is '$value', expected to match '$2'"
}

# Waits until an element's accessibility label contains a substring. Used for
# live text panes whose label carries the whole screen's plain text.
wait_for_label_contains() {
    local id="$1"
    local expected="$2"
    local deadline=$((SECONDS + 20))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null; then
            local label
            label="$(entry_field "$id" label 2>/dev/null)" || label=""
            if [[ "$label" == *"$expected"* ]]; then
                return 0
            fi
        fi
        sleep 0.5
    done
    fail "timed out waiting for #$id to contain '$expected'"
}

# Same wait against the accessibility value, which is where the shell keeps
# its plain-text screen while the label stays human-readable.
wait_for_value_contains() {
    local id="$1"
    local expected="$2"
    local deadline=$((SECONDS + 20))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null; then
            local value
            value="$(entry_field "$id" value 2>/dev/null)" || value=""
            if [[ "$value" == *"$expected"* ]]; then
                return 0
            fi
        fi
        sleep 0.5
    done
    fail "timed out waiting for #$id value to contain '$expected'"
}

assert_any_label() {
    if ! has_label "$1"; then
        fail "no element labelled '$1'"
    fi
}

# Waits for an element's value to match a regular expression. The mirror's
# value is "frame <w>x<h> seq <n> <h264|jpeg>", the evidence that a binary
# frame arrived and which transport path produced it.
wait_for_value_matches() {
    local id="$1"
    local pattern="$2"
    local deadline=$((SECONDS + 25))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null; then
            local value
            value="$(entry_field "$id" value 2>/dev/null)" || value=""
            if [[ "$value" =~ $pattern ]]; then
                return 0
            fi
        fi
        sleep 0.5
    done
    fail "timed out waiting for #$id value to match '$pattern'"
}

# True while the fixture has no computer backend: the app maps the server's
# `unsupported` error to this visible notice. It lets the rest of the smoke
# run today and turns into the full computer checks automatically once
# cmd/jijm-remote-fixture implements remote.ComputerBackend.
wait_for_computer_unsupported() {
    local deadline=$((SECONDS + 8))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null \
            && has_id "app.notice"; then
            local label
            label="$(entry_field "app.notice" label 2>/dev/null)" || label=""
            if [[ "$label" == *"此操作不受支持"* ]]; then
                return 0
            fi
        fi
        sleep 0.5
    done
    return 1
}

# The seq inside the mirror's "frame <w>x<h> seq <n> <h264|jpeg>" value.
mirror_seq() {
    local value
    value="$(entry_field "computer.mirror" value 2>/dev/null)" || return 1
    [[ "$value" =~ ^frame\ [0-9]+x[0-9]+\ seq\ ([0-9]+)\ (h264|jpeg)$ ]] || return 1
    echo "${BASH_REMATCH[1]}"
}

# Which transport produced the current frame: h264 or jpeg.
mirror_media() {
    local value
    value="$(entry_field "computer.mirror" value 2>/dev/null)" || return 1
    [[ "$value" =~ ^frame\ [0-9]+x[0-9]+\ seq\ [0-9]+\ (h264|jpeg)$ ]] || return 1
    echo "${BASH_REMATCH[1]}"
}

# Waits for a frame with a newer seq within `timeout` seconds.
wait_for_mirror_seq_after() {
    local before="$1"
    local timeout="${2:-10}"
    local deadline=$((SECONDS + timeout))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null; then
            local seq
            seq="$(mirror_seq 2>/dev/null)" || seq=""
            if [[ -n "$seq" ]] && (( seq > before )); then
                return 0
            fi
        fi
        sleep 0.5
    done
    return 1
}

# Waits for a frame with a newer seq. Returns 0 on success, 2 when the
# client's watch request timed out (the fixture server currently refuses a
# second watch on the same connection), 1 when neither happened in time.
wait_for_mirror_seq_after_or_timeout() {
    local before="$1"
    local deadline=$((SECONDS + 25))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null; then
            local seq notice
            seq="$(mirror_seq 2>/dev/null)" || seq=""
            if [[ -n "$seq" ]] && (( seq > before )); then
                return 0
            fi
            notice="$(entry_field "app.notice" label 2>/dev/null)" || notice=""
            if [[ "$notice" == *"请求超时"* ]]; then
                return 2
            fi
        fi
        sleep 0.5
    done
    return 1
}

tap_id() {
    local id="$1"
    local duration="${2:-}"
    describe
    assert_id "$id"
    local args=(tap --id "$id" --wait-timeout 5)
    if [[ -n "$duration" ]]; then
        args+=(--duration "$duration")
    fi
    if ! simu "${args[@]}" >/dev/null; then
        describe
        simu "${args[@]}" >/dev/null || fail "tap #$id failed"
    fi
    sleep 0.55
}

tap_label() {
    local label="$1"
    describe
    assert_any_label "$label"
    simu tap --label "$label" --wait-timeout 5 >/dev/null || fail "tap label '$label' failed"
    sleep 0.7
}

wait_for_id() {
    local id="$1"
    local deadline=$((SECONDS + 30))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null && has_id "$id"; then
            return 0
        fi
        sleep 0.5
    done
    fail "timed out waiting for #$id"
}

wait_for_absent() {
    local id="$1"
    local deadline=$((SECONDS + 30))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null && ! has_id "$id"; then
            return 0
        fi
        sleep 0.5
    done
    fail "timed out waiting for #$id to disappear"
}

wait_for_label() {
    local label="$1"
    local deadline=$((SECONDS + 20))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null && has_label "$label"; then
            return 0
        fi
        sleep 0.5
    done
    fail "timed out waiting for label '$label'"
}

long_press_until_label() {
    local label="$1"
    shift
    local attempt
    for attempt in 1 2 3; do
        simu long-press "$@" >/dev/null || fail "long-press failed"
        local deadline=$((SECONDS + 4))
        while (( SECONDS < deadline )); do
            if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null \
                && has_label "$label"; then
                return 0
            fi
            sleep 0.4
        done
        sleep 1
    done
    fail "long-press did not offer '$label' after 3 attempts"
}

# A picture tile is a Button only after its bytes arrive and decode; while
# loading (or after a failed fetch) it is a quiet placeholder element.
wait_for_role() {
    local id="$1"
    local role="$2"
    local deadline=$((SECONDS + 30))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null \
            && [[ "$(entry_field "$id" role 2>/dev/null)" == "$role" ]]; then
            return 0
        fi
        sleep 0.5
    done
    fail "timed out waiting for #$id to become $role"
}

# The fixture names an uploaded user row `fixture-sent-<n>`, so the exact id
# is not stable across runs. These find and wait on the id prefix instead.
find_id_prefix() {
    /usr/bin/python3 -I - "$OUTLINE_FILE" "$1" <<'PY'
import json, sys
path, prefix = sys.argv[1], sys.argv[2]
with open(path, "r", encoding="utf-8") as handle:
    data = json.load(handle)
for entry in data.get("data", {}).get("entries", []):
    unique = entry.get("uniqueId") or ""
    if unique.startswith(prefix):
        print(unique)
        sys.exit(0)
sys.exit(1)
PY
}

wait_for_id_prefix() {
    local prefix="$1"
    local deadline=$((SECONDS + 30))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null; then
            local found
            found="$(find_id_prefix "$prefix" 2>/dev/null)" || found=""
            if [[ -n "$found" ]]; then
                PREFIX_ID="$found"
                return 0
            fi
        fi
        sleep 0.5
    done
    fail "timed out waiting for an id starting with $prefix"
}

wait_for_role_prefix() {
    local prefix="$1"
    local role="$2"
    local deadline=$((SECONDS + 30))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null; then
            local found current
            found="$(find_id_prefix "$prefix" 2>/dev/null)" || found=""
            if [[ -n "$found" ]]; then
                current="$(entry_field "$found" role 2>/dev/null)" || current=""
                if [[ "$current" == "$role" ]]; then
                    PREFIX_ID="$found"
                    return 0
                fi
            fi
        fi
        sleep 0.5
    done
    fail "timed out waiting for #${prefix}* to become $role"
}

# Prints a point in the blank trailing area of the row holding `id`. Message
# bubbles leave that side of their row empty, so a tap there reaches the
# keyboard background catcher instead of the bubble, a link or a button.
blank_point_for() {
    /usr/bin/python3 -I - "$OUTLINE_FILE" "$1" <<'PY'
import json, sys
path, target = sys.argv[1], sys.argv[2]
with open(path, "r", encoding="utf-8") as handle:
    data = json.load(handle)
entries = data.get("data", {}).get("entries", [])
width = 0
for entry in entries:
    frame = entry.get("frame") or {}
    width = max(width, frame.get("x", 0) + frame.get("width", 0))
for entry in entries:
    if entry.get("uniqueId") == target:
        frame = entry.get("frame") or {}
        if not width or not frame:
            sys.exit(1)
        print(f"{width - 30:.0f},{frame.get('y', 0) + frame.get('height', 0) / 2:.0f}")
        sys.exit(0)
sys.exit(1)
PY
}

# Prints "<photo-center> <done-center>" from the current outline. The system
# photo picker lives in a remote view service that sim-use only exposes
# reliably right after it opens, so both targets come from that one snapshot.
picker_points() {
    /usr/bin/python3 -I - "$OUTLINE_FILE" <<'PY'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as handle:
    data = json.load(handle)
entries = data.get("data", {}).get("entries", [])

def center(entry):
    frame = entry.get("frame") or {}
    return (
        frame.get("x", 0) + frame.get("width", 0) / 2,
        frame.get("y", 0) + frame.get("height", 0) / 2,
    )

photo = next(
    (entry for entry in entries
     if entry.get("role") == "Image" and entry.get("label") == "Photo"),
    None,
)
done = next((entry for entry in entries if entry.get("label") == "Done"), None)
if photo is None or done is None:
    sys.exit(1)
px, py = center(photo)
dx, dy = center(done)
print(f"{px:.0f},{py:.0f} {dx:.0f},{dy:.0f}")
PY
}

# Same targets as picker_points, derived from the device screen instead. It is
# only used when the picker's remote accessibility tree comes back empty, a
# state observed on iOS 26.5 after repeated runs: the Done check mark is at
# the top right and the first grid cell sits below the private-access banner.
picker_points_fallback() {
    /usr/bin/python3 -I - "$OUTLINE_FILE" <<'PY'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as handle:
    data = json.load(handle)
screen = (data.get("data") or {}).get("screen") or {}
width = float(screen.get("width", 402))
height = float(screen.get("height", 874))
print(f"{width * 0.165:.0f},{height * 0.472:.0f} "
      f"{width * 0.905:.0f},{height * 0.165:.0f}")
PY
}

dismiss_notice() {
    describe
    if has_id "app.notice"; then
        simu tap --id "app.notice" --wait-timeout 5 >/dev/null 2>&1 || true
        sleep 0.4
    fi
}

shot() {
    local name="$1"
    simu screenshot --output "$ARTIFACTS/$name" >/dev/null || fail "screenshot $name failed"
    echo "    screenshot: ios/.artifacts/$name"
}

step() {
    echo ""
    echo "==> $*"
}

pass() {
    echo "    ok: $*"
}

# MARK: - Build & launch

step "Generating Xcode project"
(cd "$IOS_DIR" && "$XCODEGEN_BIN" generate >/dev/null)

step "Building JijmMobile"
xcodebuild \
    -project "$PROJECT" \
    -scheme "$SCHEME" \
    -destination "id=$UDID" \
    -derivedDataPath "$DERIVED" \
    -skipPackagePluginValidation \
    CODE_SIGNING_ALLOWED=NO \
    build >"$TMP_DIR/build.log" 2>&1 || {
        tail -n 120 "$TMP_DIR/build.log" >&2
        fail "xcodebuild failed"
    }

step "Building jijm-remote-fixture"
(cd "$ROOT" && go build -o "$FIXTURE_BIN" ./cmd/jijm-remote-fixture) || fail "go build fixture failed"

step "Starting the QUIC fixture"
start_fixture

step "Seeding a photo in the simulator library"
PHOTO_FILE="$TMP_DIR/composer-seed.png"
printf '%s' "$SEED_PHOTO_B64" | /usr/bin/base64 -D >"$PHOTO_FILE"
xcrun simctl addmedia "$UDID" "$PHOTO_FILE" || fail "simctl addmedia failed"
pass "seeded a 96x64 PNG for the composer picker"

step "Installing and launching"
xcrun simctl ui "$UDID" appearance light >/dev/null 2>&1 || true
xcrun simctl terminate "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl uninstall "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl install "$UDID" "$APP"
# A simulator that silently kept an older install would run yesterday's UI
# against today's fixture. Compare the installed binary's size with the one
# just built so a stale install fails here instead of somewhere in the flow.
INSTALLED_APP="$(xcrun simctl get_app_container "$UDID" "$BUNDLE_ID" app 2>/dev/null)" \
    || fail "the app is not installed on the simulator"
BUILT_LIB="$APP/JijmMobile.debug.dylib"
INSTALLED_LIB="$INSTALLED_APP/JijmMobile.debug.dylib"
if [[ -f "$BUILT_LIB" ]]; then
    [[ -f "$INSTALLED_LIB" ]] || fail "installed app has no debug binary"
    built_size="$(stat -f%z "$BUILT_LIB")"
    installed_size="$(stat -f%z "$INSTALLED_LIB")"
    [[ "$built_size" == "$installed_size" ]] \
        || fail "installed app is stale ($installed_size bytes, built $built_size); reinstall failed"
fi
xcrun simctl launch "$UDID" "$BUNDLE_ID" >/dev/null
# A previous interrupted run can leave the system "Open in jijm?" alert on
# screen; it keeps the launch behind SpringBoard. Discard it if present.
sleep 0.5
simu tap --label "Cancel" --wait-timeout 1 >/dev/null 2>&1 || true
# The first launch after an install can build the chat list before SwiftUI
# attaches its accessibility identifiers, which the smoke drives by id.
# A second launch always exposes them.
xcrun simctl terminate "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl launch "$UDID" "$BUNDLE_ID" >/dev/null
sleep 0.5
simu tap --label "Cancel" --wait-timeout 1 >/dev/null 2>&1 || true
# The first launch after an install can build the chat list before SwiftUI
# attaches its accessibility identifiers. Relaunching attaches them; retry a
# bounded number of times instead of failing the whole run on that state.
list_ready=0
for _ in $(seq 1 8); do
    if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null && has_id "chats.title"; then
        list_ready=1
        break
    fi
    xcrun simctl terminate "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
    xcrun simctl launch "$UDID" "$BUNDLE_ID" >/dev/null
    sleep 1.2
    simu tap --label "Cancel" --wait-timeout 1 >/dev/null 2>&1 || true
done
[[ "$list_ready" == "1" ]] || fail "the chat list never exposed its accessibility identifiers"
describe
assert_id "chats.disconnected"
pass "fresh install starts unpaired"

step "Pairing through jijm://"
# The simulator has no Keychain entitlement, so the client keeps the pairing
# in memory for this launch (Task 5 ruling); every launch must re-pair.
xcrun simctl openurl "$UDID" "$FIXTURE_URI" || fail "simctl openurl failed"
# A freshly booted simulator asks whether to open the jijm:// link. Accept the
# system alert; on a simulator that already knows the scheme this tap finds
# nothing and is ignored.
sleep 0.6
simu tap --label "Open" --wait-timeout 2 >/dev/null 2>&1 || true
# The list opens on the Bot segment, so the bot rows are the readiness signal.
wait_for_id "chats.bot.bot-jijm"
dismiss_notice
describe
assert_id "chats.title"
if [[ "$RELAY_ONLY" == "1" ]]; then
    pass "paired through the relay and received the live chat list"
else
    pass "paired over QUIC and received the live chat list"
fi

# MARK: - Chats

step "Chats list, counts and filters"
describe
assert_id "chats.title"
assert_label "chats.title" "对话"
assert_id "chats.settings"
# The former bottom bar is gone; settings is one small button in the header.
assert_absent "tab.chats"
assert_absent "tab.computer"
assert_absent "tab.settings"
# Bots and chats share this one list: Bot is always the first segment, and
# each project has its own segment after it.
assert_label "chats.filter.bots" "Bot"
assert_label "chats.filter.bots" "2"
assert_label "chats.filter.project.jijm" "jijm"
assert_label "chats.filter.project.jijm" "6"
assert_label "chats.filter.project.design-system" "2"
assert_absent "chats.filter.all"
assert_id "chats.section.bots"
assert_id "chats.bot.bot-design-system"
assert_id "chats.bot.bot-jijm"
assert_absent "chats.row.refine-workspace"
pass "the list opens on Bot with one segment per project"
shot "chats.png"

tap_id "chats.filter.project.jijm"
describe
assert_label "chats.filter.project.jijm" "6"
assert_id "chats.row.refine-workspace"
assert_id "chats.row.review-the-git-split"
assert_id "chats.row.ship-preview-2"
assert_id "chats.row.docs-pass"
assert_absent "chats.bot.bot-jijm"
pass "the jijm segment shows its chats and hides bots"

tap_id "chats.filter.project.design-system"
describe
assert_id "chats.row.sidebar-counts"
assert_id "chats.row.icon-audit"
assert_absent "chats.row.refine-workspace"
pass "the design-system segment scopes the list"

tap_id "chats.filter.project.jijm"
describe
assert_id "chats.row.refine-workspace"
assert_id "chats.row.docs-pass"
pass "the project segment stays selected for chat rows"

step "Open a file link in an assistant reply"
tap_id "chats.row.docs-pass"
wait_for_id "chat.message.orchestrator"
# The accessibility frame spans the whole reply. Tap the first line's link.
LINK_FRAME="$(entry_field "chat.message.orchestrator" frame)"
LINK_POINT="$(/usr/bin/python3 -I -c 'import json,sys; f=json.loads(sys.argv[1]); print(int(f["x"])+35, int(f["y"])+11, sep=",")' "$LINK_FRAME")"
simu tap --point "$LINK_POINT" --duration 0.09 >/dev/null || fail "tapping README.md failed"
wait_for_id "file.markdown"
assert_label "file.path" "README.md"
tap_id "file.close"
wait_for_absent "file.close"
tap_id "chat.back"
wait_for_id "chats.filter.bots"
pass "a single tap on a Markdown link opened README.md"

# MARK: - Project bot

step "Bot page: conversation, board, goals and memory"
# The bot rows live on the Bot segment; the project segment selected above
# holds the chat rows the later steps open.
tap_id "chats.filter.bots"
describe
assert_id "chats.bot.bot-jijm"
tap_id "chats.bot.bot-jijm"
wait_for_id "bot.message.bot-jijm-summary"
describe
assert_id "bot.back"
assert_id "bot.menu"
assert_id "bot.title"
assert_label "bot.title" "Bot"
assert_id "bot.project"
assert_label "bot.project" "jijm"
# The page is a conversation: bot bubbles on the left and no tool rows.
assert_id "bot.message.bot-jijm-summary"
assert_id "bot.message.bot-jijm-report"
assert_id "bot.avatar.bot"
if find_id_prefix "chat.tool."; then
    fail "the Bot conversation drew a tool row"
fi
pass "the bot conversation shows bubbles and no tool rows"
shot "bot-conversation.png"

step "Long-press a Bot message to select and copy a fragment"
wait_for_id "bot.message.bot-jijm-summary"
BOT_SUMMARY_TEXT="看板已更新：2 个 chat 等你处理，1 个异常。"
simu long-press --id "bot.message.bot-jijm-summary" --element-type TextArea >/dev/null \
    || fail "long-pressing a bot message failed"
wait_for_label "Copy"
pass "long-pressing a bot bubble enters system text selection"
shot "bot-selection.png"
assert_any_label "Share…"
simu tap --label "Copy" --wait-timeout 5 >/dev/null || fail "tapping Copy failed"
sleep 0.6
describe
if has_label "Copy"; then
    fail "the selection menu stayed open after Copy"
fi
BOT_COPIED="$(xcrun simctl pbpaste "$UDID")"
[[ -n "$BOT_COPIED" ]] || fail "the clipboard is empty after Copy"
[[ "$BOT_SUMMARY_TEXT" == *"$BOT_COPIED"* ]] \
    || fail "clipboard '$BOT_COPIED' is not part of the bot message"
[[ "$BOT_COPIED" != "$BOT_SUMMARY_TEXT" ]] \
    || fail "clipboard holds the whole bot message instead of the selected fragment"
pass "clipboard holds only the selected fragment '$BOT_COPIED'"
long_press_until_label "复制整条" --id "bot.message.bot-jijm-summary" --element-type TextArea
simu tap --label "复制整条" --wait-timeout 5 >/dev/null \
    || fail "tapping 复制整条 failed"
sleep 0.6
BOT_WHOLE="$(xcrun simctl pbpaste "$UDID")"
[[ "$BOT_WHOLE" == "$BOT_SUMMARY_TEXT" ]] \
    || fail "复制整条 copied '$BOT_WHOLE' instead of the whole bot message"
pass "复制整条 in the selection menu copies the whole bot message"
BOT_FRAME="$(entry_field "bot.message.bot-jijm-summary" frame)"
read -r BOT_X BOT_Y _ <<<"$(/usr/bin/python3 -I -c 'import json,sys; f=json.loads(sys.argv[1]); print(f["x"],f["y"],f["width"])' "$BOT_FRAME")"
simu long-press -x "$((BOT_X + 84))" -y "$((BOT_Y + 12))" --duration 1.2 >/dev/null \
    || fail "long-pressing inside the bot message failed"
wait_for_label "Copy"
simu swipe --from "$((BOT_X + 86)),$((BOT_Y + 18))" --to "$((BOT_X + 179)),$((BOT_Y + 14))" \
    --duration 1.0 --delta 2 --pre-delay 0.3 >/dev/null \
    || fail "dragging the selection handle failed"
sleep 0.6
shot "bot-selection-drag.png"
simu tap --label "Copy" --wait-timeout 5 >/dev/null \
    || fail "tapping Copy after the handle drag failed"
sleep 0.6
BOT_DRAGGED="$(xcrun simctl pbpaste "$UDID")"
[[ "$BOT_DRAGGED" == *"chat"* ]] \
    || fail "dragged clipboard '$BOT_DRAGGED' did not reach 'chat'"
[[ "$BOT_DRAGGED" != "$BOT_COPIED" ]] \
    || fail "dragging the handle did not extend the selection"
[[ "$BOT_SUMMARY_TEXT" == *"$BOT_DRAGGED"* ]] \
    || fail "dragged clipboard '$BOT_DRAGGED' is not part of the bot message"
pass "dragging the selection handle extended the fragment to '$BOT_DRAGGED'"

step "Bot board sheet"
tap_id "bot.menu"
wait_for_label "看板"
tap_id "bot.board.open"
wait_for_id "bot.board"
describe
assert_id "bot.board.close"
assert_id "bot.group.running"
assert_label "bot.group.running" "进行中"
assert_label "bot.group.running" "2"
assert_id "bot.group.waiting"
assert_label "bot.group.waiting" "等你"
assert_label "bot.group.waiting" "2"
assert_id "bot.group.done"
assert_label "bot.group.done" "完成"
assert_label "bot.group.done" "1"
assert_id "bot.group.anomaly"
assert_label "bot.group.anomaly" "异常"
assert_label "bot.group.anomaly" "1"
assert_id "bot.row.refine-workspace"
assert_label "bot.row.refine-workspace" "Refine the workspace"
assert_label "bot.row.refine-workspace" "进行中"
assert_id "bot.row.ship-preview-2"
assert_label "bot.row.ship-preview-2" "等你批准"
assert_id "bot.row.review-the-git-split"
assert_label "bot.row.review-the-git-split" "完成"
assert_id "bot.row.flaky-deploy"
assert_label "bot.row.flaky-deploy" "异常"
pass "four board groups with the fixture's rows"
shot "bot.png"

# A board row closes the sheet and pushes its chat on the root stack.
tap_id "bot.row.refine-workspace"
wait_for_id "chat.title"
describe
assert_label "chat.title" "Refine the workspace"
tap_id "chat.back"
wait_for_id "bot.message.bot-jijm-summary"
describe
assert_id "bot.message.bot-jijm-summary"
pass "a board row opened its chat from the Bot page and back returned"

step "Bot goals sheet"
tap_id "bot.menu"
wait_for_label "目标"
tap_id "bot.goals"
wait_for_id "bot.goals.close"
describe
assert_id "bot.goal.g-jijm-01"
assert_label "bot.goal.g-jijm-01" "上线项目 bot v1"
assert_id "bot.goal.g-jijm-01.progress"
assert_label "bot.goal.g-jijm-01.progress" "core 上限"
pass "goals sheet shows a goal with its plan progress"
shot "bot-goals.png"
tap_id "bot.goals.close"
describe
assert_absent "bot.goals.close"

step "Bot memory sheet"
tap_id "bot.menu"
wait_for_label "记忆"
tap_id "bot.memory"
wait_for_id "bot.memory.close"
describe
assert_id "bot.memory.filter.all"
assert_id "bot.memory.row.entry-m-jijm-01"
shot "bot-memory.png"

tap_id "bot.memory.filter.core"
describe
assert_id "bot.memory.row.entry-m-jijm-01"
pass "核心 filter shows the behavior memory"

tap_id "bot.memory.filter.fact"
describe
assert_id "bot.memory.row.entry-m-jijm-02"
pass "事实 filter shows the fact"

tap_id "bot.memory.filter.decision"
describe
assert_id "bot.memory.row.entry-m-jijm-03"
pass "决策 filter shows the decision"

tap_id "bot.memory.filter.goal"
describe
assert_id "bot.memory.row.goal-g-jijm-01"
pass "目标 filter shows the goals"

tap_id "bot.memory.filter.pending"
describe
assert_id "bot.memory.row.pending-pending-1"
pass "待确认 filter shows the pending candidate"

tap_id "bot.memory.filter.deleted"
describe
assert_id "bot.memory.row.tombstone-m-old-09"
pass "已删除 filter shows the tombstone"

tap_id "bot.memory.filter.all"
describe
assert_id "bot.memory.close"
tap_id "bot.memory.close"
describe
# The close is proven by the sheet's content leaving, not only by its button
# disappearing.
assert_absent "bot.memory.close"
assert_absent "bot.memory.filter.all"
assert_absent "bot.memory.row.entry-m-jijm-01"
assert_id "bot.message.bot-jijm-summary"

step "Send from the Bot conversation"
# Digits first: the simulator may auto-capitalize a leading letter, and this
# check must stay deterministic on every host.
BOT_REPLY_TEXT="123 bot reply"
tap_id "bot.composer"
sleep 0.7
simu type "$BOT_REPLY_TEXT" || true
sleep 0.7
describe
assert_value_contains "bot.composer" "$BOT_REPLY_TEXT"

step "Leave the keyboard from the Bot conversation"
describe
assert_absent "keyboard.done"
shot "bot-keyboard.png"
pass "no accessory bar is drawn over the keyboard"

# The conversation is the exit: a tap on a bubble says the person wants to
# read history, so the keyboard leaves. The interactive checks need the
# on-screen keyboard; a host with a hardware keyboard never shows one.
if [[ "$(simu keyboard-state 2>/dev/null)" == "soft" ]]; then
    tap_id "bot.message.bot-jijm-summary"
    sleep 0.6
    [[ "$(simu keyboard-state 2>/dev/null)" == "hidden" ]] \
        || fail "tapping the Bot conversation did not dismiss the keyboard"
    pass "tapping a Bot bubble dismissed the keyboard"
else
    echo "    skip: no on-screen keyboard (hardware keyboard attached)"
fi

# Reachable, not merely visible: the composer keeps the draft after the
# keyboard leaves.
describe
assert_id "bot.composer"
assert_id "bot.composer.send"
assert_value_contains "bot.composer" "$BOT_REPLY_TEXT"
pass "the composer kept the draft after the keyboard left"
shot "bot-keyboard-dismissed.png"

# A blank tap in the thread dismisses too, without touching a bubble.
tap_id "bot.composer"
sleep 0.7
describe
if [[ "$(simu keyboard-state 2>/dev/null)" == "soft" ]]; then
    blank_point="$(blank_point_for "bot.message.bot-jijm-summary")" \
        || fail "could not find a blank point beside a bot bubble"
    simu tap --point "$blank_point" >/dev/null || fail "blank tap in the Bot thread failed"
    sleep 0.6
    [[ "$(simu keyboard-state 2>/dev/null)" == "hidden" ]] \
        || fail "a blank tap did not dismiss the keyboard"
    pass "a blank tap in the Bot message list dismissed the keyboard"
else
    echo "    skip: no on-screen keyboard (hardware keyboard attached)"
fi

# And a downward drag over the thread dismisses it as well.
tap_id "bot.composer"
sleep 0.7
describe
if [[ "$(simu keyboard-state 2>/dev/null)" == "soft" ]]; then
    simu swipe --from 200,300 --to 200,560 --duration 0.4 >/dev/null \
        || fail "drag over the Bot thread failed"
    sleep 0.8
    [[ "$(simu keyboard-state 2>/dev/null)" == "hidden" ]] \
        || fail "a downward drag did not dismiss the keyboard"
    pass "a downward drag over the Bot thread dismissed the keyboard"
else
    echo "    skip: no on-screen keyboard (hardware keyboard attached)"
fi

tap_id "bot.composer.send"
wait_for_label "$BOT_REPLY_TEXT"
wait_for_label "$FIXTURE_REPLY"
describe
assert_any_label "$BOT_REPLY_TEXT"
assert_any_label "$FIXTURE_REPLY"
wait_for_id "bot.avatar.user"
assert_id "bot.avatar.bot"
pass "the Bot page sent through the chat channel and drew both avatars"
shot "bot-reply.png"

# Sending keeps the composer focused; tap the history to bring the keyboard
# down before leaving the page.
describe
if [[ "$(simu keyboard-state 2>/dev/null)" == "soft" ]]; then
    simu tap --point 20,300 >/dev/null || fail "tap in the Bot thread failed"
    sleep 0.5
    [[ "$(simu keyboard-state 2>/dev/null)" == "hidden" ]] \
        || fail "the post-send tap did not dismiss the keyboard"
fi

step "Long-press a user message to select and copy a fragment"
describe
assert_any_label "$BOT_REPLY_TEXT"
simu long-press --label "$BOT_REPLY_TEXT" --element-type TextArea >/dev/null \
    || fail "long-pressing the sent user message failed"
wait_for_label "Copy"
pass "long-pressing a user bubble enters system text selection"
shot "bot-selection-user.png"
simu tap --label "Copy" --wait-timeout 5 >/dev/null || fail "tapping Copy failed"
sleep 0.6
describe
if has_label "Copy"; then
    fail "the user selection menu stayed open after Copy"
fi
USER_COPIED="$(xcrun simctl pbpaste "$UDID")"
[[ -n "$USER_COPIED" ]] || fail "the clipboard is empty after Copy"
[[ "$BOT_REPLY_TEXT" == *"$USER_COPIED"* ]] \
    || fail "clipboard '$USER_COPIED' is not part of the user message"
[[ "$USER_COPIED" != "$BOT_REPLY_TEXT" ]] \
    || fail "clipboard holds the whole user message instead of the selected fragment"
pass "clipboard holds only the selected fragment '$USER_COPIED'"
long_press_until_label "复制整条" --label "$BOT_REPLY_TEXT" --element-type TextArea
simu tap --label "复制整条" --wait-timeout 5 >/dev/null \
    || fail "tapping 复制整条 failed"
sleep 0.6
USER_WHOLE="$(xcrun simctl pbpaste "$UDID")"
[[ "$USER_WHOLE" == "$BOT_REPLY_TEXT" ]] \
    || fail "复制整条 copied '$USER_WHOLE' instead of the whole user message"
pass "复制整条 in the selection menu copies the whole user message"

tap_id "bot.back"
describe
assert_label "chats.title" "对话"
# The later steps open jijm chats straight from the list.
tap_id "chats.filter.project.jijm"
describe
assert_id "chats.row.docs-pass"

step "Select a fragment inside an assistant code block"
tap_id "chats.row.review-the-git-split"
wait_for_id "chat.mermaid"
CODE_TEXT="func split(diff string) []Hunk { return parseHunks(diff) }"
simu long-press --label-contains "parseHunks" --element-type StaticText >/dev/null \
    || fail "long-pressing the code block failed"
wait_for_label "Copy"
pass "long-pressing a code block enters system text selection"
shot "chat-code-selection.png"
simu tap --label "Copy" --wait-timeout 5 >/dev/null || fail "tapping Copy failed"
sleep 0.6
CODE_COPIED="$(xcrun simctl pbpaste "$UDID")"
[[ -n "$CODE_COPIED" ]] || fail "the clipboard is empty after copying code"
[[ "$CODE_TEXT" == *"$CODE_COPIED"* ]] \
    || fail "clipboard '$CODE_COPIED' is not part of the code block"
[[ "$CODE_COPIED" != "$CODE_TEXT" ]] \
    || fail "clipboard holds the whole code block instead of the selected fragment"
pass "clipboard holds only the selected code fragment '$CODE_COPIED'"
long_press_until_label "复制整条" --label-contains "parseHunks" --element-type StaticText
simu tap --label "复制整条" --wait-timeout 5 >/dev/null \
    || fail "tapping 复制整条 failed"
sleep 0.6
CODE_WHOLE="$(xcrun simctl pbpaste "$UDID")"
[[ "$CODE_WHOLE" == *"审阅结论"* && "$CODE_WHOLE" == *'```mermaid'* && "$CODE_WHOLE" == *"parseHunks"* ]] \
    || fail "复制整条 from a segmented message did not copy the whole Markdown"
pass "复制整条 from any segment copies the whole Markdown"

step "Mermaid stays non-selectable and still opens full screen"
describe
assert_id "chat.mermaid"
simu long-press --id "chat.mermaid" --element-type Button >/dev/null \
    || fail "long-pressing the Mermaid diagram failed"
sleep 0.8
describe
if has_label "Copy" || has_label "Share…"; then
    fail "a Mermaid diagram offered a text-selection menu"
fi
if has_id "chat.mermaid.close"; then
    tap_id "chat.mermaid.close"
    wait_for_id "chat.mermaid"
fi
tap_id "chat.mermaid"
wait_for_id "chat.mermaid.close"
tap_id "chat.mermaid.close"
wait_for_id "chat.mermaid"
pass "the Mermaid diagram does not enter text selection and still enlarges"

tap_id "chat.back"
wait_for_id "chats.row.docs-pass"

# MARK: - Composer photo upload

step "Photo upload in Docs pass"
tap_id "chats.row.docs-pass"
describe
assert_label "chat.title" "Docs pass"
if find_id_prefix "chat.message.image." >/dev/null 2>&1; then
    fail "Docs pass should start without image rows"
fi
pass "opened a chat with no pictures"

tap_id "chat.composer.attach"
wait_for_label "Select up to 4 photos."
# The picker's remote view service is intermittently invisible to sim-use
# while its private-access banner animates in; poll briefly, then fall back
# to the screen's own geometry rather than failing the whole run.
picker=""
for _ in $(seq 1 12); do
    describe
    if picker="$(picker_points)"; then
        break
    fi
    picker=""
    sleep 0.5
done
if [[ -z "$picker" ]]; then
    picker="$(picker_points_fallback)" || picker=""
    [[ -n "$picker" ]] || fail "could not read the system photo picker geometry"
    echo "    warn: photo picker accessibility tree was empty; using its screen geometry"
fi
photo_point="${picker% *}"
done_point="${picker#* }"
[[ -n "$photo_point" && -n "$done_point" && "$photo_point" != "$done_point" ]] \
    || fail "photo picker targets missing from the outline"
simu tap --point "$photo_point" >/dev/null || fail "could not select the seeded photo"
sleep 0.8
simu tap --point "$done_point" >/dev/null || fail "could not confirm the photo selection"

wait_for_role "chat.composer.attachment.0" "Button"
describe
assert_id "chat.composer.attachment.0"
assert_label "chat.composer.attachment.0" "图片 1.jpg"
assert_id "chat.composer.attachment.remove.0"
pass "picked photo compressed into one composer attachment"
shot "chat-composer-attachment.png"

tap_id "chat.composer.send"
wait_for_id_prefix "chat.message.image.fixture-sent-"
wait_for_role_prefix "chat.message.image.fixture-sent-" "Button"
uploaded_image_id="$PREFIX_ID"
describe
assert_id "$uploaded_image_id"
pass "image-only send uploaded and the new tile loaded through chat.image"
shot "chat-uploaded-image.png"

tap_id "chat.back"
describe
assert_label "chats.title" "对话"
pass "returned to the chat list after the upload"

# MARK: - Chat

step "Open Refine the workspace"
tap_id "chats.row.refine-workspace"
describe
assert_id "chat.title"
assert_label "chat.title" "Refine the workspace"
assert_id "chat.approval.allow"
assert_id "chat.approval.deny"
assert_label "chat.approval.command" "git push origin master"
assert_absent "chat.approval.state"
assert_id "chat.run.card"
assert_any_label "让聊天成为主角，保留现有工具和项目工作流"
assert_any_label "我先看一遍现有布局和检查器，再按同一套页头收口。改动集中在留白、行高和状态层级，不动三栏结构。"
pass "thread, tool row, run card and pending approval arrived live"
shot "chat.png"

step "Chat images"
# The fixture appends a user row with two 96x64 PNG refs. The tiles exist as
# soon as the snapshot renders; each becomes a Button only after chat.image
# returns bytes and the thumbnail decodes.
wait_for_id "chat.message.image.refine-user-images.0"
wait_for_id "chat.message.image.refine-user-images.1"
wait_for_role "chat.message.image.refine-user-images.0" "Button"
wait_for_role "chat.message.image.refine-user-images.1" "Button"
describe
assert_id "chat.message.image.refine-user-images.0"
assert_id "chat.message.image.refine-user-images.1"
pass "both image tiles loaded through chat.image"
shot "chat-images.png"

tap_id "chat.message.image.refine-user-images.0"
# The viewer root is an accessibility container; sim-use exposes its close,
# backdrop and image children, so those carry the presence assertions.
wait_for_id "chat.image.viewer.close"
wait_for_id "chat.image.viewer.backdrop"
describe
assert_id "chat.image.viewer.close"
assert_id "chat.image.viewer.backdrop"
assert_id "chat.image.viewer.image"
pass "tapping a thumbnail opened the full-screen viewer"
shot "chat-image-viewer.png"

# Tap the black blank area in the top-left, well above the centred picture
# (the fixture image is 96x64, drawn as a wide strip in the middle of the
# screen; the outline reports it at y=325). Raw UI-space coordinates, not an
# element: this proves the backdrop itself dismisses.
simu tap --point 20,120 >/dev/null || fail "blank-area tap failed"
wait_for_absent "chat.image.viewer.close"
wait_for_absent "chat.image.viewer.backdrop"
describe
assert_absent "chat.image.viewer.close"
assert_absent "chat.image.viewer.backdrop"
assert_absent "chat.image.viewer.image"
assert_id "chat.title"
pass "blank backdrop tap dismissed the viewer"

tap_id "chat.message.image.refine-user-images.0"
wait_for_id "chat.image.viewer.close"
pass "viewer reopened from the thumbnail"
tap_id "chat.image.viewer.close"
wait_for_absent "chat.image.viewer.close"
wait_for_absent "chat.image.viewer.backdrop"
describe
assert_absent "chat.image.viewer.close"
assert_absent "chat.image.viewer.backdrop"
assert_absent "chat.image.viewer.image"
assert_id "chat.title"
pass "close button dismissed the viewer"

step "Composer settings sheet"
describe
assert_absent "chat.composer.model"
assert_absent "chat.composer.effort"
assert_absent "chat.composer.permission"
long_press_until_label "对话配置" --id "chat.composer.attach"
tap_label "对话配置"
wait_for_id "chat.settings.done"
wait_for_id "chat.settings.permission.dontAsk"
describe
assert_id "chat.settings.model"
assert_id "chat.settings.effort"
assert_value "chat.settings.model" "Sonnet 4.5"
assert_value "chat.settings.effort" "high"
assert_any_label "仅 hc"
assert_any_label "询问"
assert_any_label "自动编辑"
assert_any_label "计划"
assert_any_label "自动"
shot "chat-settings-sheet.png"
tap_id "chat.settings.permission.plan"
wait_for_id "chat.settings.done"
tap_id "chat.settings.done"
wait_for_absent "chat.settings.done"
describe
assert_absent "chat.settings.sheet"
assert_absent "chat.composer.model"
assert_absent "chat.composer.effort"
assert_absent "chat.composer.permission"
pass "settings sheet opened from + menu, updated permission, and dismissed via checkmark without keeping chips visible"

step "Tool activity"
# The two consecutive fixture tool calls fold into one group. The approval
# command and its working-directory row push it above the fold; bring the
# collapsed header into view first.
simu swipe --from 200,240 --to 200,390 --duration 0.25 >/dev/null || fail "could not scroll the thread to the tool group"
sleep 0.6
describe
assert_id "chat.tool.group.refine-tool"
assert_label "chat.tool.group.refine-tool" "工具活动，2 个调用"
assert_value "chat.tool.group.refine-tool" "已收起"
assert_absent "chat.tool.row.refine-tool"
pass "two consecutive tool calls fold into one collapsed group"
shot "chat-tool-group.png"
tap_id "chat.tool.group.refine-tool"
describe
assert_value "chat.tool.group.refine-tool" "已展开"
assert_id "chat.tool.row.refine-tool"
pass "tool group opens to its calls"
shot "chat-tool-group-open.png"
tap_id "chat.tool.row.refine-tool"
describe
assert_id "chat.tool.detail.refine-tool"
assert_label "chat.tool.detail.refine-tool" "go test"
pass "tool row inside the group expands to the live tool detail"
tap_id "chat.tool.row.refine-tool"
describe
assert_absent "chat.tool.detail.refine-tool"
pass "tool row inside the group collapsed"
tap_id "chat.tool.group.refine-tool"
describe
assert_value "chat.tool.group.refine-tool" "已收起"
assert_absent "chat.tool.row.refine-tool"
pass "tool group collapsed"

step "Resolve approval"
tap_id "chat.approval.allow"
wait_for_id "chat.approval.state"
describe
assert_label "chat.approval.state" "已允许"
assert_absent "chat.approval.allow"
assert_label "chat.message.system" "已允许"
pass "approval resolved through the server and the card changed"
shot "chat-approved.png"

step "Answer a question"
# The fixture's dedicated chat holds one pending AskUserQuestion card. It is
# settled through chat.answer_question, never approval.resolve.
tap_id "chat.back"
describe
assert_label "chats.title" "对话"
tap_id "chats.row.answer-question"
wait_for_id "chat.question.title"
describe
assert_label "chat.title" "Answer the question"
assert_label "chat.question.title" "Claude 提问"
assert_label "chat.question.0.text" "这次先改哪一块？"
assert_label "chat.question.1.text" "还需要补哪些验证？"
assert_label "chat.question.0.option.0" "聊天布局"
assert_label "chat.question.0.option.1" "检查器"
assert_label "chat.question.0.option.2" "两者都改"
assert_label "chat.question.1.option.0" "窄窗口截图"
assert_label "chat.question.1.option.1" "键盘导航"
assert_label "chat.question.1.option.2" "单元测试"
assert_absent "chat.approval.allow"
pass "question card shows both questions and their options"

tap_id "chat.question.0.option.0"
tap_id "chat.question.1.option.1"
tap_id "chat.question.submit"
wait_for_id "chat.question.0.answer"
wait_for_id "chat.question.1.answer"
describe
assert_label "chat.question.0.answer" "聊天布局"
assert_label "chat.question.1.answer" "键盘导航"
assert_absent "chat.question.submit"
wait_for_id "chat.message.system"
assert_label "chat.message.system" "已回答提问"
pass "answers submitted through chat.answer_question and the card settled"
shot "chat-question-answered.png"

# The following steps run in the Refine the workspace thread.
tap_id "chat.back"
describe
assert_label "chats.title" "对话"
tap_id "chats.row.refine-workspace"
describe
assert_label "chat.title" "Refine the workspace"

step "Paste and send a reply"
describe
assert_id "chat.composer.field"
simu tap --id "chat.composer.field" --wait-timeout 5 >/dev/null
sleep 0.7
# The field must be focused before a plain paste. Tap the top half of the
# capsule explicitly: its lower half sits near the home indicator, so a
# center tap can miss the field.
simu tap --x 200 --y 788 >/dev/null 2>&1 || true
sleep 0.5
# Paste is attempted first. On hosts where the simulator pasteboard bridge is
# down (`coreDevice pasteboard copy failed`, exit 64) the reply is typed
# instead, so the step still exercises focus, the send button and the round
# trip; only the clipboard path is skipped, and the log says so.
paste_reply() {
    printf '%s' "$REPLY_TEXT" | simu paste --stdin >"$TMP_DIR/paste.log" 2>&1 || true
    sleep 0.7
}
field_has_reply() {
    [[ "$(entry_field "chat.composer.field" value 2>/dev/null)" == *"$REPLY_TEXT"* ]]
}
paste_reply
describe
if ! field_has_reply && has_label "Paste"; then
    simu tap --label "Paste" --wait-timeout 5 >/dev/null || fail "could not tap the native Paste menu item"
    sleep 0.7
    describe
fi
if ! field_has_reply; then
    paste_reply
    describe
fi
if ! field_has_reply; then
    echo "    warn: simulator pasteboard unavailable; typing the reply instead"
    echo "    paste log: $(cat "$TMP_DIR/paste.log" 2>/dev/null | tr '\n' ' ')"
    simu type "$REPLY_TEXT" >/dev/null 2>&1 || true
    sleep 0.7
    describe
fi
if ! field_has_reply; then
    # Leave evidence for a failed input instead of only the value mismatch.
    shot "paste-failed.png"
    echo "    keyboard: $(simu keyboard-state 2>&1 | tr '\n' ' ')"
    echo "    paste log: $(cat "$TMP_DIR/paste.log" 2>/dev/null | tr '\n' ' ')"
fi
assert_value_contains "chat.composer.field" "$REPLY_TEXT"
tap_id "chat.composer.send"
wait_for_label "$REPLY_TEXT"
describe
assert_any_label "$REPLY_TEXT"
wait_for_label "$FIXTURE_REPLY"
describe
assert_any_label "$FIXTURE_REPLY"
pass "sent bubble and fixture reply arrived as chat snapshots"
shot "chat-reply.png"

step "Interrupt the running chat turn"
describe
# The fixture reply announces a running turn, so the composer swaps send for
# the stop button until chat.interrupt settles the chat.
wait_for_id "chat.composer.stop"
assert_id "chat.composer.stop"
assert_absent "chat.composer.send"
tap_id "chat.composer.stop"
wait_for_label "中断这次运行？"
tap_label "中断运行"
wait_for_label "已中断这次运行。"
describe
assert_any_label "已中断这次运行。"
wait_for_absent "chat.composer.stop"
describe
assert_absent "chat.composer.stop"
assert_id "chat.composer.send"
pass "stop button confirmed 中断运行 and chat.interrupt settled the turn"
shot "chat-interrupt.png"

# MARK: - Workbench

step "Open the workbench from the chat"
# A second tap at the title or ellipsis must dismiss More, never open the workspace.
for target in chat.title chat.more; do
    describe
    frame="$(entry_field "$target" frame)"
    point="$(/usr/bin/python3 -I -c 'import json,sys; f=json.loads(sys.argv[1]); print(f["x"]+f["width"]/2, f["y"]+f["height"]/2, sep=",")' "$frame")"
    tap_id "chat.more"
    wait_for_id "chat.more.workbench"
    simu tap --point "$point" --post-delay 0.6 >/dev/null
    describe
    assert_absent "workbench.title"
    assert_absent "chat.more.workbench"
    assert_id "chat.title"
done
tap_id "chat.more"
tap_id "chat.more.workbench"
wait_for_id "workbench.title"
describe
assert_label "workbench.title" "工作区"
assert_id "workbench.segment.terminal"
assert_id "workbench.segment.changes"
assert_id "workbench.segment.files"
assert_label "run.status" "运行中"
assert_label "run.subtitle" "正在检查小窗口布局"
assert_id "run.elapsed"
assert_label "run.meta.machine" "local"
assert_label "run.meta.terminal" "t7"
assert_label "run.meta.branch" "—"
assert_label "run.meta.project" "jijm"
assert_id "run.terminal.card"
assert_label "run.terminal.output" "Welcome to Claude Code"
assert_label "run.terminal.output" "正在检查小窗口布局"
assert_id "run.interrupt"
assert_id "run.openTerminal"
pass "workbench opened on the live terminal projection"
shot "workbench-terminal.png"

step "Read-only Git changes"
tap_id "workbench.segment.changes"
wait_for_id "git.row.internal/remote/server.go"
describe
assert_id "git.branch"
assert_label "git.branch" "feat/mobile-delta"
assert_label "git.branch.subtitle" "4 个文件"
assert_id "git.row.internal/remote/proto.go"
assert_id "git.row.ios/JijmMobile/Model/LocalCache.swift"
assert_label "git.total" "全部改动"
assert_any_label "历史"
assert_any_label "只读视图 · 不会在手机上执行 git 命令"
pass "branch, file rows, totals, history and the read-only note came from git.status"
shot "workbench-changes.png"

step "Per-file diff"
tap_id "git.row.internal/remote/server.go"
wait_for_id "git.diff.internal/remote/server.go"
describe
assert_id "git.diff.close"
assert_any_label "+import ("
pass "git.diff rendered the working-tree patch"
shot "workbench-diff.png"
tap_id "git.diff.close"
wait_for_absent "git.diff.internal/remote/server.go"
describe
assert_id "git.row.internal/remote/server.go"
pass "diff sheet closed back to the file list"

step "Project files"
tap_id "workbench.segment.files"
wait_for_id "files.list"
wait_for_id "files.row.src"
describe
assert_label "files.path" "项目根目录"
assert_id "files.row.src"
assert_id "files.row.README.md"
assert_absent "files.back"
pass "root listing came from files.list, dirs first"
shot "workbench-files.png"

tap_id "files.row.src"
wait_for_id "files.row.main.go"
describe
assert_label "files.path" "src"
assert_id "files.back"
assert_id "files.row.main.go"
pass "folder tap listed src/ through files.list"

tap_id "files.row.main.go"
wait_for_id "file.view.src/main.go"
describe
assert_id "file.view.src/main.go"
assert_id "file.close"
assert_label "file.path" "src/main.go"
assert_label "file.text" "package main"
assert_label "file.text" "hello from the fixture"
pass "file sheet read main.go through files.read"
shot "workbench-file.png"

tap_id "file.close"
wait_for_absent "file.view.src/main.go"
describe
assert_id "files.row.main.go"
pass "file sheet closed back to src/"

tap_id "files.back"
wait_for_id "files.row.README.md"
describe
assert_label "files.path" "项目根目录"
assert_absent "files.back"
pass "breadcrumb returned to the project root"

step "Back remembers the files pane"
tap_id "workbench.back"
describe
assert_label "chat.title" "Refine the workspace"
# The thread follows the newest reply, which can leave the card's center
# under the floating context strip; pull the thread down first so the tap
# lands on the card, not on the overlay above it.
simu swipe --from 200,300 --to 200,560 --duration 0.3 >/dev/null || true
sleep 0.4
tap_id "chat.run.card"
wait_for_id "workbench.title"
describe
assert_id "files.list"
assert_id "files.row.README.md"
assert_absent "run.terminal.card"
pass "reopening through the run card landed on the remembered files pane"

step "Full-screen terminal"
tap_id "workbench.segment.terminal"
describe
assert_id "run.terminal.card"
tap_id "run.openTerminal"
describe
assert_id "run.terminal.fullscreen"
assert_id "run.terminal.close"
assert_label "run.terminal.fullscreen" "全屏终端"
assert_label "run.terminal.output" "Welcome to Claude Code"
pass "full-screen terminal opened"
shot "workbench-terminal-full.png"
tap_id "run.terminal.close"
describe
assert_id "run.openTerminal"
assert_id "workbench.title"
pass "full-screen terminal closed"

step "Navigate back"
tap_id "workbench.back"
describe
assert_label "chat.title" "Refine the workspace"
tap_id "chat.back"
describe
assert_label "chats.title" "对话"
pass "workbench -> chat -> chats navigation"

# MARK: - Settings

step "Settings page"
tap_id "chats.settings"
describe
assert_label "settings.title" "设置"
assert_any_label "在线"
# Once the client knows its transport the card names the network it won on
# (本机 / 局域网 / Tailscale 直连 / 中转). In relay-only mode there is no
# direct host, so the server row is absent and the relay host is the only
# path the app can report.
if [[ "$RELAY_ONLY" == "1" ]]; then
    assert_label "settings.connection.path" "中转：$RELAY_HOST"
    assert_absent "settings.connection.server"
else
    # The simulator dials loopback; the server row carries that winner.
    assert_label "settings.connection.path" "本机直连"
    assert_label "settings.connection.server" "127.0.0.1:$FIXTURE_PORT"
fi
assert_id "settings.connection.sync"
assert_id "settings.tailscale.mode"
simu swipe --from 200,600 --to 200,300 --duration 0.35 >/dev/null \
    || fail "could not scroll the settings page"
sleep 0.4
describe
assert_label "settings.version" "$APP_VERSION"
assert_label "settings.about" "jijm 随身伴侣"
assert_label "settings.appearance.current" "跟随系统"
pass "live connection state, appearance, notifications and about"
shot "settings.png"

step "Appearance picker"
tap_id "settings.appearance"
describe
assert_any_label "跟随系统"
assert_any_label "浅色"
assert_any_label "深色"
pass "appearance menu offers all three modes"
tap_label "深色"
describe
assert_label "settings.appearance.current" "深色"
assert_label "settings.appearance" "深色"
pass "dark appearance applied"
shot "settings-dark.png"

tap_id "settings.appearance"
describe
tap_label "跟随系统"
describe
assert_label "settings.appearance.current" "跟随系统"
pass "appearance restored to system"

step "Notifications row is honest"
describe
# The card's contain-group does not expose its container identifier, so the
# toggle and its explanatory row are the stable hooks.
assert_id "settings.notifications.toggle"
assert_label "settings.notifications.toggle" "通知"
# The row tells the truth in all three states: off, on while foreground
# delivery is the only promise, and system-denied. Which one this run shows
# depends on the simulator's saved permission, so accept each honest copy.
assert_label_matches "settings.notifications.detail" \
    "开启后在应用后台提醒|应用在后台时提醒|系统通知未授权"
pass "notification row states when alerts are delivered"

step "Return to chats"
tap_id "settings.back"
describe
assert_label "chats.title" "对话"
pass "returned to the chat list"

# MARK: - Offline and recovery

step "Fixture stops: offline banner"
stop_fixture
wait_for_id "chats.offline"
describe
assert_label "chats.offline" "离线 · 本地可用"
assert_id "chats.row.refine-workspace"
assert_id "chats.row.ship-preview-2"
pass "offline banner shown and cached chats kept"
shot "chats-offline.png"

step "Fixture restarts: reconnect"
start_fixture
wait_for_absent "chats.offline"
wait_for_id "chats.row.refine-workspace"
describe
assert_label "chats.title" "对话"
pass "offline banner cleared after reconnect"
tap_id "chats.row.refine-workspace"
describe
assert_label "chat.title" "Refine the workspace"
tap_id "chat.back"
describe
assert_label "chats.title" "对话"
pass "live chat opens again on the restarted fixture"
shot "chats-recovered.png"

step "Left-edge swipe back to the chats list"
tap_id "chats.row.refine-workspace"
describe
assert_id "chat.title"
assert_label "chat.title" "Refine the workspace"
# Raw UI-space touch from the very left edge of the screen to the right. This
# exercises the shipped leading-edge back gesture, deliberately not chat.back.
# y=600 stays clear of the run card so the drag cannot press a link on its way.
simu swipe --from 2,600 --to 320,600 --duration 0.35 >/dev/null || fail "edge swipe failed"
wait_for_id "chats.title"
describe
assert_id "chats.title"
assert_label "chats.title" "对话"
assert_absent "chat.title"
pass "left-edge swipe popped the chat back to the list"

# MARK: - Delete

step "Delete a chat from the list"
describe
assert_id "chats.row.docs-pass"
assert_id "chats.row.menu.docs-pass"
tap_id "chats.row.menu.docs-pass"
describe
assert_any_label "删除对话"
tap_label "删除对话"
describe
# The confirmation is a native alert; its destructive button is labelled
# 删除, while the alert title carries 删除对话.
tap_label "删除"
wait_for_absent "chats.row.docs-pass"
describe
assert_absent "chats.row.docs-pass"
assert_id "chats.row.refine-workspace"
pass "deleted a chat and its row left the list"
shot "chats-deleted.png"

echo ""
TRANSPORT="QUIC"
if [[ "$RELAY_ONLY" == "1" ]]; then
    TRANSPORT="relay"
fi
echo "PASS: all live $TRANSPORT chats, chat, chat images and viewer, composer photo upload, composer settings, send, approval, answering the question card, workbench terminal/changes/files, git, settings, offline, reconnect and edge-swipe checks succeeded."
echo "Screenshots: $ARTIFACTS"
