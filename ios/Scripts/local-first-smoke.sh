#!/usr/bin/env bash
# End-to-end smoke test for the jijm iOS app's offline promise (M4).
#
# It pairs the real app with the Go fixture through simctl, opens a chat so
# its thread is written to the phone's local document, then stops the fixture.
# After a relaunch the app must still show the chat list, the
# "离线 · 本地可用" banner and the stored thread, accept a text message with no
# connection, show it as "待同步", and keep that queued row across another
# relaunch. Every assertion drives the real UI through sim-use.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
IOS_DIR="$ROOT/ios"
PROJECT="$IOS_DIR/JijmMobile.xcodeproj"
SCHEME="JijmMobile"
BUNDLE_ID="dev.jijm.mobile"
# Its own DerivedData, so a concurrent sim-use-smoke run cannot race it.
DERIVED="${JIJM_LOCAL_FIRST_DERIVED:-$IOS_DIR/build/local-first}"
APP="$DERIVED/Build/Products/Debug-iphonesimulator/JijmMobile.app"
ARTIFACTS="$IOS_DIR/.artifacts/local-first"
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

# A fixture user row that is already in the thread; after the relaunch it can
# only come from the phone's local document.
STORED_TEXT="让聊天成为主角，保留现有工具和项目工作流"
# Deliberately ASCII: the simulator pasteboard bridge only accepts US keyboard
# characters in some Xcode versions, and the smoke must pass on any machine.
OFFLINE_TEXT="offline ping 1"
# 96x64 solid orange PNG; added to the simulator library so the system photo
# picker has one known-newest cell to select while the host is away.
SEED_PHOTO_B64="iVBORw0KGgoAAAANSUhEUgAAAGAAAABACAYAAADlNHIOAAAAc0lEQVR42u3RMQEAAAjDMBRNKEpxATJ4ctRAU9NZ/VUmAAAgAAAEAIAAABAAAAIAQAAACAAAAQAgAAAEAIAAABAAAAIAQAAACAAAAQAgAAAEAIAAABAAAAIAQAAACAAAAQAgAAAEAIAAABAAAAIAQAAAKHvhIeujb7+RaAAAAABJRU5ErkJggg=="

TMP_DIR="$(mktemp -d)"
FIXTURE_BIN="$TMP_DIR/jijm-remote-fixture"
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

# Used for the offline banner whose label depends on the retry state.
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

# The phone names a queued row by its document id, which is not stable
# across runs. These find and wait on the id prefix instead.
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

count_label() {
    /usr/bin/python3 -I - "$OUTLINE_FILE" "$1" <<'PY'
import json, sys
path, target = sys.argv[1], sys.argv[2]
with open(path, "r", encoding="utf-8") as handle:
    data = json.load(handle)
count = 0
for entry in data.get("data", {}).get("entries", []):
    if entry.get("label") == target:
        count += 1
print(count)
PY
}

wait_for_label_count() {
    local target="$1"
    local wanted="$2"
    local deadline=$((SECONDS + 30))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null; then
            local count
            count="$(count_label "$target" 2>/dev/null)" || count=0
            if (( count >= wanted )); then
                return 0
            fi
        fi
        sleep 0.5
    done
    fail "timed out waiting for $wanted labels '$target'"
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

tap_id() {
    local id="$1"
    describe
    assert_id "$id"
    simu tap --id "$id" --wait-timeout 5 >/dev/null || fail "tap #$id failed"
    sleep 0.55
}

# Focuses the composer and lands text in it. Paste is attempted first; on
# hosts where the simulator pasteboard bridge is down the text is typed
# instead, so only the clipboard path is skipped and the log says so.
type_composer() {
    local text="$1"
    simu tap --id "chat.composer.field" --wait-timeout 5 >/dev/null \
        || fail "could not focus the composer"
    sleep 0.7

    printf '%s' "$text" | simu paste --stdin >"$TMP_DIR/paste.log" 2>&1 || true
    sleep 0.7
    describe
    if ! composer_has "$text" && has_label "Paste"; then
        simu tap --label "Paste" --wait-timeout 5 >/dev/null \
            || fail "could not tap the native Paste menu item"
        sleep 0.7
        describe
    fi
    if ! composer_has "$text"; then
        echo "    warn: simulator pasteboard unavailable; typing the text instead"
        echo "    paste log: $(cat "$TMP_DIR/paste.log" 2>/dev/null | tr '\n' ' ')"
        simu type "$text" >/dev/null 2>&1 || true
        sleep 0.7
        describe
    fi
    if ! composer_has "$text"; then
        shot "composer-input-failed.png"
        echo "    keyboard: $(simu keyboard-state 2>&1 | tr '\n' ' ')"
        fail "composer did not receive '$text'"
    fi
}

composer_has() {
    [[ "$(entry_field "chat.composer.field" value 2>/dev/null)" == *"$1"* ]]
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
    echo "    screenshot: ios/.artifacts/local-first/$name"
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
(cd "$ROOT" && go build -o "$FIXTURE_BIN" ./cmd/jijm-remote-fixture) \
    || fail "go build fixture failed"

step "Seeding a photo in the simulator library"
PHOTO_FILE="$TMP_DIR/offline-seed.png"
printf '%s' "$SEED_PHOTO_B64" | /usr/bin/base64 -D >"$PHOTO_FILE"
xcrun simctl addmedia "$UDID" "$PHOTO_FILE" || fail "simctl addmedia failed"
pass "seeded a 96x64 PNG for the offline picture"

step "Starting the QUIC fixture"
start_fixture

step "Installing and launching"
xcrun simctl ui "$UDID" appearance light >/dev/null 2>&1 || true
xcrun simctl terminate "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl uninstall "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl install "$UDID" "$APP"
xcrun simctl launch "$UDID" "$BUNDLE_ID" >/dev/null
sleep 0.5
simu tap --label "Cancel" --wait-timeout 1 >/dev/null 2>&1 || true
# The first launch after an install can build the tab bar before SwiftUI
# attaches its accessibility identifiers; a second launch always exposes them.
xcrun simctl terminate "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl launch "$UDID" "$BUNDLE_ID" >/dev/null
sleep 0.5
simu tap --label "Cancel" --wait-timeout 1 >/dev/null 2>&1 || true
wait_for_id "tab.chats"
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
describe
assert_id "chats.title"
assert_id "chats.row.refine-workspace"
pass "paired over QUIC and received the live chat list"

step "Write a fixture thread into the local document"
tap_id "chats.row.refine-workspace"
wait_for_id "chat.title"
assert_label "chat.title" "Refine the workspace"
wait_for_label "$STORED_TEXT"
pass "opened the fixture chat; its thread is now in the local document"
shot "chat-connected.png"

tap_id "chat.back"
wait_for_id "chats.title"
assert_id "chats.title"

# MARK: - Offline promise

step "Stop the fixture"
stop_fixture
wait_for_id "chats.offline"
describe
assert_label "chats.offline" "离线 · 本地可用"
assert_id "chats.row.refine-workspace"
pass "offline banner promises local content and the cached chat row stays"
shot "chats-offline.png"

step "Relaunch with the fixture down"
xcrun simctl terminate "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl launch "$UDID" "$BUNDLE_ID" >/dev/null
sleep 0.8
simu tap --label "Cancel" --wait-timeout 1 >/dev/null 2>&1 || true
wait_for_id "tab.chats"
simu tap --id "tab.chats" --wait-timeout 5 >/dev/null 2>&1 || true
sleep 0.5
# The simulator app has no Keychain entitlement, so the pairing only lasts one
# launch (same ruling as sim-use-smoke.sh). Re-open the link so the app knows
# it is paired with the host; the fixture stays down, so nothing reconnects.
xcrun simctl openurl "$UDID" "$FIXTURE_URI" || fail "simctl openurl failed on relaunch"
sleep 0.6
simu tap --label "Open" --wait-timeout 2 >/dev/null 2>&1 || true
wait_for_label_contains "chats.offline" "离线 · 本地可用"
describe
assert_id "chats.row.refine-workspace"
pass "relaunched offline: chat list restored and the banner promises local content"
shot "chats-offline-relaunch.png"

step "Open the stored thread offline"
tap_id "chats.row.refine-workspace"
wait_for_id "chat.title"
assert_label "chat.title" "Refine the workspace"
wait_for_label "$STORED_TEXT"
pass "stored thread restored from the local document with no host"
describe
assert_id "chat.composer.field"
type_composer "$OFFLINE_TEXT"
wait_for_value_contains "chat.composer.field" "$OFFLINE_TEXT"
pass "composer accepted text while offline"
shot "chat-offline-composer.png"

step "Send offline"
tap_id "chat.composer.send"
wait_for_label "$OFFLINE_TEXT"
wait_for_id "chat.message.status"
wait_for_label "待同步"
describe
assert_any_label "$OFFLINE_TEXT"
assert_any_label "待同步"
pass "offline send queued the message and shows 待同步"
shot "chat-offline-queued.png"

step "Send a picture offline"
tap_id "chat.composer.attach"
wait_for_label "Select up to 4 photos."
picker="$(picker_points)" || fail "could not read the system photo picker geometry"
photo_point="${picker% *}"
done_point="${picker#* }"
[[ -n "$photo_point" && -n "$done_point" && "$photo_point" != "$done_point" ]] \
    || fail "photo picker targets missing from the outline"
simu tap --point "$photo_point" >/dev/null || fail "could not select the seeded photo"
sleep 0.8
simu tap --point "$done_point" >/dev/null || fail "could not confirm the photo selection"
wait_for_id "chat.composer.attachment.0"
tap_id "chat.composer.send"
wait_for_id_prefix "chat.message.image."
describe
assert_any_label "待同步"
pass "offline picture queued with its bytes in the phone's blob store"
shot "chat-offline-picture.png"

step "Relaunch again: the queued message survives"
xcrun simctl terminate "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl launch "$UDID" "$BUNDLE_ID" >/dev/null
sleep 0.8
simu tap --label "Cancel" --wait-timeout 1 >/dev/null 2>&1 || true
wait_for_id "tab.chats"
simu tap --id "tab.chats" --wait-timeout 5 >/dev/null 2>&1 || true
sleep 0.5
wait_for_id "chats.row.refine-workspace"
tap_id "chats.row.refine-workspace"
wait_for_id "chat.title"
assert_label "chat.title" "Refine the workspace"
wait_for_label "$OFFLINE_TEXT"
wait_for_label "待同步"
describe
assert_any_label "$OFFLINE_TEXT"
assert_any_label "待同步"
wait_for_id_prefix "chat.message.image."
pass "queued text, picture and 待同步 restored from the local document"
shot "chat-offline-after-relaunch.png"

# MARK: - Delivery on reconnect

step "Restart the fixture: the queued message reaches the host"
start_fixture
# This launch is unpaired again (the simulator has no Keychain), so reopen
# the link; the client connects, flushes the queued row under its document
# id, and the fixture answers with the host's exec state and a reply.
xcrun simctl openurl "$UDID" "$FIXTURE_URI" || fail "simctl openurl failed"
sleep 0.6
simu tap --label "Open" --wait-timeout 2 >/dev/null 2>&1 || true
# Both queued rows (text and picture) must reach the host.
wait_for_label_count "完成" 2
describe
assert_any_label "$OFFLINE_TEXT"
assert_any_label "收到。我会继续盯着这次运行，有变化就同步。"
pass "reconnect delivered the queued text and picture; both exec states came back"
shot "chat-offline-delivered.png"

echo ""
echo "PASS: offline chat list, banner, stored thread, composer input, queued text and picture, relaunch persistence and reconnect delivery all checked."
echo "Screenshots: $ARTIFACTS"
