#!/usr/bin/env bash
# End-to-end proof that the phone Bot composer attaches pictures.
#
# It reuses the smoke run's fixture flow — build the app and the Go fixture,
# pair over QUIC, pick the jijm project's bot — then drives the Bot tab's own
# composer: seed a photo into the simulator library, add it through the photo
# picker, send it, and assert both the attachment chip and the picture bubble
# that comes back from the host.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
IOS_DIR="$ROOT/ios"
PROJECT="$IOS_DIR/JijmMobile.xcodeproj"
SCHEME="JijmMobile"
BUNDLE_ID="dev.jijm.mobile"
# The smoke run owns ios/build; this script keeps its own DerivedData so the
# two can run back to back.
DERIVED="${JIJM_IOS_DERIVED:-$IOS_DIR/build-bot-images}"
APP="$DERIVED/Build/Products/Debug-iphonesimulator/JijmMobile.app"
ARTIFACTS="$IOS_DIR/.artifacts"
SIM_USE_BIN="${SIM_USE_BIN:-sim-use}"
XCODEGEN_BIN="${XCODEGEN_BIN:-/opt/homebrew/bin/xcodegen}"

pick_fixture_port() {
    local port
    for port in $(seq 47910 48010); do
        if ! lsof -nP -iUDP:"$port" >/dev/null 2>&1; then
            echo "$port"
            return 0
        fi
    done
    echo 47910
}
FIXTURE_PORT="${JIJM_FIXTURE_PORT:-$(pick_fixture_port)}"
# The fixture's canned reply to every send, so the round trip is visible.
FIXTURE_REPLY="收到。我会继续盯着这次运行，有变化就同步。"
# 96x64 solid orange PNG, the same seed the smoke run uses.
SEED_PHOTO_B64="iVBORw0KGgoAAAANSUhEUgAAAGAAAABACAYAAADlNHIOAAAAc0lEQVR42u3RMQEAAAjDMBRNKEpxATJ4ctRAU9NZ/VUmAAAgAAAEAIAAABAAAAIAQAAACAAAAQAgAAAEAIAAABAAAAIAQAAACAAAAQAgAAAEAIAAABAAAAIAQAAACAAAAQAgAAAEAIAAABAAAAIAQAAAKHvhIeujb7+RaAAAAABJRU5ErkJggg=="

TMP_DIR="$(mktemp -d)"
FIXTURE_BIN="$TMP_DIR/e2e-bot-image-fixture"
FIXTURE_STATE="$TMP_DIR/fixture-state"
FIXTURE_OUT="$TMP_DIR/fixture.out"
FIXTURE_ERR="$TMP_DIR/fixture.err"
FIXTURE_PID=""
FIXTURE_URI=""
OUTLINE_FILE="$TMP_DIR/outline.json"
mkdir -p "$ARTIFACTS"

fail() {
    echo "" >&2
    echo "FAIL: $*" >&2
    echo "--- visible outline ---" >&2
    simu describe-ui >&2 || true
    echo "------------------------" >&2
    exit 1
}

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
    "$FIXTURE_BIN" -state "$FIXTURE_STATE" -port "$FIXTURE_PORT" \
        >"$FIXTURE_OUT" 2>>"$FIXTURE_ERR" &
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
            echo "    fixture ready on 127.0.0.1:$FIXTURE_PORT"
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

assert_value_contains() {
    local value
    value="$(entry_field "$1" value 2>/dev/null)" || fail "missing #$1"
    [[ "$value" == *"$2"* ]] || fail "#$1 value is '$value', expected to contain '$2'"
}

assert_any_label() {
    if ! has_label "$1"; then
        fail "no element labelled '$1'"
    fi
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

# A picture tile states what it holds: 占位 before bytes arrive, 加载中 while
# the chat.image fetch is in flight, 已加载 once it decoded.
wait_for_value() {
    local id="$1"
    local expected="$2"
    local deadline=$((SECONDS + 30))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null \
            && [[ "$(entry_field "$id" value 2>/dev/null)" == "$expected" ]]; then
            return 0
        fi
        sleep 0.5
    done
    fail "timed out waiting for #$id value '$expected'"
}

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
# is not stable across runs; find it by prefix instead.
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

tap_id() {
    local id="$1"
    describe
    assert_id "$id"
    simu tap --id "$id" --wait-timeout 5 >/dev/null || fail "tap #$id failed"
    sleep 0.55
}

# The system photo picker lives in a remote view service that sim-use only
# exposes reliably right after it opens, so both targets come from one
# snapshot. Copied from the smoke run: the same picker, the same fallback.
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
px_done, py_done = center(done)
print(f"{px:.0f},{py:.0f} {px_done:.0f},{py_done:.0f}")
PY
}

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
pass "seeded a 96x64 PNG for the bot composer picker"

step "Installing and launching"
xcrun simctl ui "$UDID" appearance light >/dev/null 2>&1 || true
xcrun simctl terminate "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl uninstall "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl install "$UDID" "$APP"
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
sleep 0.5
simu tap --label "Cancel" --wait-timeout 1 >/dev/null 2>&1 || true
# The first launch after an install can build the tab bar before SwiftUI
# attaches its identifiers; relaunch until tab.chats shows up.
tab_ready=0
for _ in $(seq 1 8); do
    if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null && has_id "tab.chats"; then
        tab_ready=1
        break
    fi
    xcrun simctl terminate "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
    xcrun simctl launch "$UDID" "$BUNDLE_ID" >/dev/null
    sleep 1.2
    simu tap --label "Cancel" --wait-timeout 1 >/dev/null 2>&1 || true
done
[[ "$tab_ready" == "1" ]] || fail "the tab bar never exposed its accessibility identifiers"
simu tap --id "tab.chats" --wait-timeout 5 >/dev/null 2>&1 || true
sleep 0.5
describe
assert_id "chats.disconnected"
pass "fresh install starts unpaired"

step "Pairing through jijm://"
xcrun simctl openurl "$UDID" "$FIXTURE_URI" || fail "simctl openurl failed"
sleep 0.6
simu tap --label "Open" --wait-timeout 2 >/dev/null 2>&1 || true
wait_for_id "chats.row.refine-workspace"
dismiss_notice
pass "paired over QUIC and received the live chat list"

# MARK: - Bot composer images

step "Open the jijm project bot"
tap_id "tab.bot"
wait_for_id "bot.message.bot-ds-summary"
describe
assert_id "bot.project.pick.jijm"
tap_id "bot.project.pick.jijm"
wait_for_id "bot.message.bot-jijm-summary"
describe
assert_id "bot.composer"
assert_label "bot.composer" "给 Bot 发消息"
assert_id "bot.composer.attach"
assert_label "bot.composer.attach" "添加图片"
assert_id "bot.composer.send"
assert_absent "bot.composer.attachment.0"
pass "the Bot composer exposes its field, attach button and no attachments"
shot "bot-composer-empty.png"

step "Add a photo in the Bot composer"
tap_id "bot.composer.attach"
wait_for_label "Select up to 4 photos."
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

wait_for_role "bot.composer.attachment.0" "Image"
describe
assert_id "bot.composer.attachment.0"
assert_label "bot.composer.attachment.0" "图片 1.jpg"
assert_id "bot.composer.attachment.remove.0"
assert_id "bot.composer.send"
pass "the pick compressed into one Bot composer attachment"
shot "bot-composer-attachment.png"

step "Send the image-only message from the Bot composer"
# No text: the send button must still be enabled by the attachment alone.
tap_id "bot.composer.send"
wait_for_id_prefix "bot.message.image.fixture-sent-"
bot_image_id="$PREFIX_ID"
describe
assert_id "$bot_image_id"
wait_for_value "$bot_image_id" "已加载"
describe
assert_id "$bot_image_id"
assert_label "$bot_image_id" "图片 1.jpg"
assert_absent "bot.composer.attachment.0"
assert_absent "bot.composer.attachment.remove.0"
pass "the sent picture came back through chat.image and the chip cleared"
shot "bot-image-sent.png"

step "Send text with an image from the Bot composer"
tap_id "bot.composer"
sleep 0.7
simu type "123 bot with photo" || true
sleep 0.7
describe
assert_value_contains "bot.composer" "123 bot with photo"
tap_id "bot.composer.attach"
wait_for_label "Select up to 4 photos."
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
fi
simu tap --point "${picker% *}" >/dev/null || fail "could not select the seeded photo"
sleep 0.8
simu tap --point "${picker#* }" >/dev/null || fail "could not confirm the photo selection"
wait_for_role "bot.composer.attachment.0" "Image"
describe
assert_value_contains "bot.composer" "123 bot with photo"
tap_id "bot.composer.send"
wait_for_label "123 bot with photo"
wait_for_label "$FIXTURE_REPLY"
describe
assert_any_label "123 bot with photo"
assert_any_label "$FIXTURE_REPLY"
wait_for_id "bot.avatar.user"
assert_id "bot.avatar.bot"
assert_absent "bot.composer.attachment.0"
pass "text plus a picture sent together and the bot replied"
shot "bot-image-with-text.png"

echo ""
echo "PASS: the phone Bot composer attached a photo, uploaded it, drew the sent picture in the thread, and still sends text with a picture."
echo "Screenshots: $ARTIFACTS"
