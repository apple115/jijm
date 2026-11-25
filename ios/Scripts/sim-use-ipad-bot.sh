#!/usr/bin/env bash
# End-to-end smoke test for the iPad shell's two Bot entries.
#
# It boots an iPad simulator, builds the app and the Go fixture, pairs the same
# way the phone smoke does, then walks the entries the no-rail shell keeps: the
# sidebar's Bot row opens the bot chat, and that chat's header sparkles
# presents the board sheet. It checks the board's four groups and their rows,
# renames the bot, opens the goals and memory sheets, and finishes by tapping a
# row and proving the chat behind the sheet switched. It exits 0 only when
# every check passed.
#
# The pairing URI contains the device PSK: it is never printed.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
IOS_DIR="$ROOT/ios"
PROJECT="$IOS_DIR/JijmMobile.xcodeproj"
SCHEME="JijmMobile"
BUNDLE_ID="dev.jijm.mobile"
# Reuse the phone smoke's derived data: one build tree keeps two full
# Xcode builds from competing for disk on a small machine.
DERIVED="${JIJM_IPAD_DERIVED:-$IOS_DIR/build}"
APP="$DERIVED/Build/Products/Debug-iphonesimulator/JijmMobile.app"
ARTIFACTS="$IOS_DIR/.artifacts"
SIM_USE_BIN="${SIM_USE_BIN:-sim-use}"
XCODEGEN_BIN="${XCODEGEN_BIN:-/opt/homebrew/bin/xcodegen}"

pick_fixture_port() {
    local port
    for port in $(seq 47910 48010); do
        if ! lsof -nP -iUDP:"$port" >/dev/null 2>&1; then
            echo "$port"
            return
        fi
    done
    echo 47910
}
FIXTURE_PORT="${JIJM_IPAD_FIXTURE_PORT:-$(pick_fixture_port)}"

TMP_DIR="$(mktemp -d)"
FIXTURE_BIN="$TMP_DIR/e2e-fixture"
FIXTURE_STATE="$TMP_DIR/fixture-state"
FIXTURE_OUT="$TMP_DIR/fixture.out"
FIXTURE_ERR="$TMP_DIR/fixture.err"
FIXTURE_PID=""
FIXTURE_URI=""
OUTLINE_FILE="$TMP_DIR/outline.json"
mkdir -p "$ARTIFACTS"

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
    if [[ "${KEEP_TMP:-0}" == "1" ]]; then
        echo "    kept: $TMP_DIR" >&2
        return 0
    fi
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

UDID="${JIJM_IPAD_DEVICE:-${SIM_USE_DEVICE:-}}"
if [[ -z "$UDID" ]]; then
    UDID="$(xcrun simctl list devices available --json | /usr/bin/python3 -I -c '
import json, sys
data = json.load(sys.stdin)
for runtime, devices in data.get("devices", {}).items():
    if "iOS" not in runtime:
        continue
    for device in devices:
        if device.get("isAvailable") and device.get("name", "").startswith("iPad"):
            print(device["udid"])
            sys.exit(0)
sys.exit(1)
')" || true
fi

if [[ -z "$UDID" ]]; then
    echo "No available iPad simulator found. Set JIJM_IPAD_DEVICE to a simulator UDID." >&2
    exit 1
fi

echo "==> iPad simulator: $UDID"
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

has_label_containing() {
    /usr/bin/python3 -I - "$OUTLINE_FILE" "$1" <<'PY'
import json, sys
path, needle = sys.argv[1], sys.argv[2]
with open(path, "r", encoding="utf-8") as handle:
    data = json.load(handle)
for entry in data.get("data", {}).get("entries", []):
    if needle in (entry.get("label") or ""):
        sys.exit(0)
sys.exit(1)
PY
}

assert_label_anywhere() {
    if ! has_label_containing "$1"; then
        fail "no visible element labelled with '$1'"
    fi
}

wait_for_label_containing() {
    local needle="$1"
    local deadline=$((SECONDS + 30))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null \
            && has_label_containing "$needle"; then
            return 0
        fi
        sleep 0.5
    done
    fail "timed out waiting for a label containing '$needle'"
}

tap_label() {
    local label="$1"
    describe
    simu tap --label "$label" --wait-timeout 5 >/dev/null || fail "tap label '$label' failed"
    sleep 0.6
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

# Waits for one element's own label to carry a value, which is what a rename
# or any other host-backed edit looks like when it lands.
wait_for_id_label_containing() {
    local id="$1"
    local needle="$2"
    local deadline=$((SECONDS + 30))
    while (( SECONDS < deadline )); do
        if simu describe-ui --json --no-raw >"$OUTLINE_FILE" 2>/dev/null \
            && entry_field "$id" label 2>/dev/null | grep -Fq -- "$needle"; then
            return 0
        fi
        sleep 0.5
    done
    fail "timed out waiting for #$id to read '$needle'"
}

tap_id() {
    local id="$1"
    describe
    assert_id "$id"
    simu tap --id "$id" --wait-timeout 5 >/dev/null || fail "tap #$id failed"
    sleep 0.6
}

# A sidebar bot row's id carries the host's device id, so the row is found by
# its stable project suffix instead of a literal id.
id_ending_with() {
    /usr/bin/python3 -I - "$OUTLINE_FILE" "$1" "$2" <<'PY'
import json, sys
path, prefix, suffix = sys.argv[1], sys.argv[2], sys.argv[3]
with open(path, "r", encoding="utf-8") as handle:
    data = json.load(handle)
for entry in data.get("data", {}).get("entries", []):
    uid = entry.get("uniqueId") or ""
    if uid.startswith(prefix) and uid.endswith(suffix):
        print(uid)
        sys.exit(0)
sys.exit(1)
PY
}

# The sidebar is fixed in the wide band and hidden behind the header's list
# button in the other two, so every step that needs it comes through here. The
# container id is dropped on this iOS version; the filter field stands in for
# it because the sidebar always draws one.
open_sidebar() {
    describe
    if has_id "pad.sidebar.filter"; then
        return 0
    fi
    tap_id "pad.chat.sidebar"
    wait_for_id "pad.sidebar.filter"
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

dismiss_notice() {
    describe
    if has_id "app.notice"; then
        simu tap --id "app.notice" --wait-timeout 5 >/dev/null 2>&1 || true
        sleep 0.4
    fi
}

# MARK: - Build & launch

step "Generating Xcode project"
(cd "$IOS_DIR" && "$XCODEGEN_BIN" generate >/dev/null)

step "Building JijmMobile for iPad"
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

step "Installing and launching"
xcrun simctl ui "$UDID" appearance light >/dev/null 2>&1 || true
xcrun simctl terminate "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl uninstall "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl install "$UDID" "$APP"
# A simulator that silently kept an older install would run yesterday's UI;
# compare the installed binary with the one just built so a stale install
# fails here instead of somewhere in the flow.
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
sleep 0.8
simu tap --label "Cancel" --wait-timeout 1 >/dev/null 2>&1 || true
xcrun simctl terminate "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl launch "$UDID" "$BUNDLE_ID" >/dev/null
sleep 0.8
simu tap --label "Cancel" --wait-timeout 1 >/dev/null 2>&1 || true
# pad.root is a container id SwiftUI drops on this iOS version; the chat title
# is the element every iPad band draws.
wait_for_id "pad.chat.title"
pass "iPad shell launched"

step "Pairing through jijm://"
xcrun simctl openurl "$UDID" "$FIXTURE_URI" || fail "simctl openurl failed"
sleep 0.8
simu tap --label "Open" --wait-timeout 2 >/dev/null 2>&1 || true
# The sidebar's host chip reports the live connection state.
open_sidebar
wait_for_label_containing "host 状态，已连接"
dismiss_notice
pass "paired over QUIC"

# MARK: - Sidebar Bot row

step "The sidebar's Bot row opens the bot chat"
open_sidebar
describe
BOT_ROW="$(id_ending_with "pad.sidebar.bot." ".jijm")" || fail "no sidebar Bot row for jijm"
tap_id "$BOT_ROW"
wait_for_id "pad.bot.open"
wait_for_id_label_containing "pad.chat.title" "Bot"
describe
assert_id "pad.bot.open"
assert_label "pad.bot.open" "打开 Bot 看板"
shot "pad-bot-entry.png"
pass "the sidebar's Bot row opened the bot chat with the header entry"

# MARK: - Bot sheet

step "The bot chat header presents the Bot board"
tap_id "pad.bot.open"
wait_for_id "pad.bot.board"
describe
assert_id "pad.bot.project.pick.jijm"
tap_id "pad.bot.project.pick.jijm"
wait_for_id "pad.bot.row.refine-workspace"
describe
assert_label "pad.bot.title" "Bot"
assert_label "pad.bot.project" "jijm"
assert_label "pad.bot.group.running" "进行中，2 个"
assert_label "pad.bot.group.waiting" "等你，2 个"
assert_label "pad.bot.group.done" "完成，1 个"
assert_label "pad.bot.group.anomaly" "异常，1 个"
assert_label "pad.bot.row.ship-preview-2" "等你批准"
assert_id "pad.bot.row.review-the-git-split"
assert_label "pad.bot.row.flaky-deploy" "异常"
shot "pad-bot-board.png"
pass "the Bot sheet shows four groups and the fixture's rows"

# The header's pencil renames the bot through the host, so the sheet title and
# the picker chip both have to agree on the new name.
# The name stays renamed for the rest of the run: row ids are project-based.
step "Bot sheet rename"
tap_id "pad.bot.rename"
wait_for_label_containing "重命名 Bot"
simu type " Atlas" >/dev/null || fail "typing the rename suffix failed"
sleep 0.4
tap_label "保存"
wait_for_id_label_containing "pad.bot.title" "Bot Atlas"
describe
assert_label "pad.bot.title" "Bot Atlas"
assert_label "pad.bot.project.pick.jijm" "Bot Atlas"
assert_label "pad.bot.project" "jijm"
shot "pad-bot-rename.png"
pass "the sheet renamed the bot and the picker followed"

# The goals and memory sheets present from inside the Bot sheet, which is what
# keeps the board one dismissal away.
step "Bot sheet goals"
tap_id "pad.bot.goals"
wait_for_id "pad.bot.goals.close"
describe
assert_id "pad.bot.goal.g-jijm-01"
assert_label "pad.bot.goal.g-jijm-01" "上线项目 bot v1"
tap_id "pad.bot.goals.close"
wait_for_absent "pad.bot.goals.close"
describe
assert_id "pad.bot.board"
pass "goals opened and closed inside the Bot sheet"

step "Bot sheet memory"
tap_id "pad.bot.memory"
wait_for_id "pad.bot.memory.close"
describe
assert_id "pad.bot.memory.filter.all"
assert_id "pad.bot.memory.row.entry-m-jijm-01"
tap_id "pad.bot.memory.filter.core"
describe
assert_id "pad.bot.memory.row.entry-m-jijm-01"
shot "pad-bot-memory.png"
tap_id "pad.bot.memory.close"
wait_for_absent "pad.bot.memory.close"
describe
assert_id "pad.bot.board"
pass "memory opened, filtered and closed inside the Bot sheet"

step "A board row switches the chat behind the sheet"
tap_id "pad.bot.row.refine-workspace"
sleep 1
# The board is a system sheet, so an outside tap is its dismiss gesture.
simu tap --x 40 --y 120 >/dev/null || fail "dismissing the Bot sheet failed"
wait_for_absent "pad.bot.board"
wait_for_id_label_containing "pad.chat.title" "Refine the workspace"
describe
assert_label_anywhere "让聊天成为主角，保留现有工具和项目工作流"
pass "the row switched the chat and the sheet dismissed back to it"
shot "pad-bot.png"

echo ""
echo "PASS: the sidebar Bot row, the bot-chat header sheet, its four board groups and rows, rename, goals and memory all succeeded."
echo "Screenshots: $ARTIFACTS"
