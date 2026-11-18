#!/usr/bin/env bash
# End-to-end smoke test for the iPad rail's Bot segment and the top bar's Bot
# entry.
#
# It boots an iPad simulator, builds the app and the Go fixture, pairs the same
# way the phone smoke does, proves the top bar entry opens and closes the Bot
# pane, then opens the Bot segment of the right rail, checks the board's four
# groups and their rows, taps a row and proves the primary chat switched while
# the rail stayed open. It exits 0 only when every check passed.
#
# JIJM_IPAD_BOT_ENTRY_ONLY=1 stops after the top bar entry check, for the
# narrow/split band where the wide rail strip does not exist.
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
# pad.root is a container id SwiftUI drops on this iOS version; the top bar is
# the element every iPad band draws.
wait_for_id "pad.topbar"
describe
assert_id "pad.topbar"
pass "iPad shell launched"

step "Pairing through jijm://"
xcrun simctl openurl "$UDID" "$FIXTURE_URI" || fail "simctl openurl failed"
sleep 0.8
simu tap --label "Open" --wait-timeout 2 >/dev/null 2>&1 || true
# The top bar's host button reports the live connection state.
wait_for_label_containing "host 状态，已连接"
dismiss_notice
pass "paired over QUIC"

# MARK: - Top bar Bot entry

# The narrow/split check stops after the entry: the rest of this script needs
# the wide band's rail strip, which only exists at >= 980 pt.
if [[ "${JIJM_IPAD_BOT_ENTRY_ONLY:-0}" == "1" ]]; then
    step "The top bar Bot entry at narrow width"
    describe
    assert_id "pad.topbar"
    assert_id "pad.bot.open"
    assert_label "pad.bot.open" "打开 Bot 看板"
    shot "pad-bot-entry-narrow.png"
    tap_id "pad.bot.open"
    wait_for_id "pad.bot.board"
    describe
    assert_id "pad.rail.tab.bot"
    assert_label "pad.bot.open" "关闭 Bot 面板"
    shot "pad-bot-board-narrow.png"
    tap_id "pad.bot.open"
    wait_for_absent "pad.bot.board"
    describe
    assert_label "pad.bot.open" "打开 Bot 看板"
    pass "the narrow entry toggled the Bot pane closed"
    echo ""
    echo "PASS: the narrow top bar Bot entry opened and closed the Bot pane."
    echo "Screenshots: $ARTIFACTS"
    exit 0
fi

step "The top bar Bot entry opens the Bot panel"
describe
assert_id "pad.topbar"
assert_id "pad.bot.open"
assert_label "pad.bot.open" "打开 Bot 看板"
assert_absent "pad.bot.board"
shot "pad-bot-entry.png"
tap_id "pad.bot.open"
wait_for_id "pad.bot.board"
describe
assert_id "pad.rail.tab.bot"
assert_label "pad.bot.open" "关闭 Bot 面板"
shot "pad-bot-board.png"
pass "the top bar entry opened the rail on the Bot pane"

step "An open panel on another tab switches to Bot"
tap_id "pad.rail.tab.sketch"
wait_for_absent "pad.bot.board"
describe
assert_id "pad.rail.tab.sketch"
assert_label "pad.bot.open" "打开 Bot 看板"
tap_id "pad.bot.open"
wait_for_id "pad.bot.board"
describe
assert_id "pad.rail.tab.bot"
assert_label "pad.bot.open" "关闭 Bot 面板"
pass "the entry switched the open panel from sketch to Bot"

step "The top bar Bot entry closes the Bot panel"
tap_id "pad.bot.open"
wait_for_absent "pad.bot.board"
describe
assert_absent "pad.bot.board"
assert_label "pad.bot.open" "打开 Bot 看板"
pass "the top bar entry closed the Bot panel"

step "The chat switcher's Bot row opens the Bot panel"
tap_id "pad.chat.switcher"
wait_for_id "pad.switcher.bot"
tap_id "pad.switcher.bot"
wait_for_id "pad.bot.board"
describe
assert_id "pad.rail.tab.bot"
assert_label "pad.bot.open" "关闭 Bot 面板"
pass "the switcher's Bot row opened the Bot pane"

step "The switcher's Bot row keeps an open Bot panel open"
tap_id "pad.chat.switcher"
wait_for_id "pad.switcher.bot"
tap_id "pad.switcher.bot"
wait_for_id "pad.bot.board"
describe
assert_id "pad.rail.tab.bot"
assert_label "pad.bot.open" "关闭 Bot 面板"
tap_id "pad.bot.open"
wait_for_absent "pad.bot.board"
pass "the switcher's Bot row left the open Bot panel open"

# MARK: - Bot rail

step "Open the Bot segment of the right rail"
# A fresh install starts with the rail collapsed: open it, then pick Bot.
# The collapsed strip is on screen when the rail is closed.
wait_for_label_containing "展开右栏，Bot"
tap_label "打开面板"
wait_for_id "pad.rail.tab.bot"
tap_id "pad.rail.tab.bot"
wait_for_id "pad.bot.board"
describe
assert_id "pad.rail.tab.bot"
assert_id "pad.bot.title"
assert_label "pad.bot.title" "Bot"

# Two project bots exist, so the rail opens on the picker. Selecting jijm also
# proves the picker switches the rail's project.
assert_id "pad.bot.project.pick.jijm"
tap_id "pad.bot.project.pick.jijm"
wait_for_id "pad.bot.row.refine-workspace"
describe
assert_label "pad.bot.project" "jijm"
assert_label "pad.bot.group.running" "进行中"
assert_label "pad.bot.group.running" "2"
assert_label "pad.bot.group.waiting" "等你"
assert_label "pad.bot.group.waiting" "2"
assert_label "pad.bot.group.done" "完成"
assert_label "pad.bot.group.done" "1"
assert_label "pad.bot.group.anomaly" "异常"
assert_label "pad.bot.group.anomaly" "1"
assert_id "pad.bot.row.ship-preview-2"
assert_label "pad.bot.row.ship-preview-2" "等你批准"
assert_id "pad.bot.row.review-the-git-split"
assert_id "pad.bot.row.flaky-deploy"
assert_label "pad.bot.row.flaky-deploy" "异常"
pass "Bot rail shows four groups and the fixture's rows"

# The header's pencil renames the bot through the host, so the header title,
# the picker chip and the project subtitle all have to agree on the new name.
# The name stays renamed for the rest of the run: row ids are project-based.
step "Bot rail rename"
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
pass "the header renamed the bot and the picker and subtitle followed"

# The rail's Goals sheet presents from inside the panel, which is what makes
# it work in the wide, overlay and sheet bands.
step "Bot rail goals sheet"
tap_id "pad.bot.goals"
wait_for_id "pad.bot.goals.close"
describe
assert_id "pad.bot.goal.g-jijm-01"
assert_label "pad.bot.goal.g-jijm-01" "上线项目 bot v1"
tap_id "pad.bot.goals.close"
wait_for_absent "pad.bot.goals.close"
describe
assert_id "pad.bot.board"
pass "goals sheet opened and closed inside the rail"

step "A row switches the primary chat and keeps the rail open"
tap_id "pad.bot.row.refine-workspace"
wait_for_id "chat.composer.field"
sleep 0.8
describe
# The chat surface hides its navigation bar on iPad, so the switched chat is
# proven by its own first message instead of the phone's chat.title.
assert_label_anywhere "让聊天成为主角，保留现有工具和项目工作流"
# The rail is still on screen, on the same segment and project.
assert_id "pad.bot.row.refine-workspace"
assert_id "pad.bot.group.running"
pass "the primary chat switched to the row's chat while the rail stayed open"
shot "pad-bot.png"

step "Open the bot conversation in the main surface"
tap_id "pad.bot.chat.open"
sleep 0.8
describe
assert_label_anywhere "core 上限要复核"
assert_id "pad.bot.row.refine-workspace"
pass "the bot conversation opened in the main chat surface"

echo ""
echo "PASS: the top bar Bot entry, the iPad rail Bot segment, its four board groups and rows, the goals sheet and row routing all succeeded."
echo "Screenshots: $ARTIFACTS"
