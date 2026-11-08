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
DERIVED="$IOS_DIR/build"
APP="$DERIVED/Build/Products/Debug-iphonesimulator/JijmMobile.app"
ARTIFACTS="$IOS_DIR/.artifacts"
SIM_USE_BIN="${SIM_USE_BIN:-sim-use}"
XCODEGEN_BIN="${XCODEGEN_BIN:-/opt/homebrew/bin/xcodegen}"
FIXTURE_PORT="${JIJM_FIXTURE_PORT:-47800}"
REPLY_TEXT="继续检查窄屏下的运行页"
FIXTURE_REPLY="收到。我会继续盯着这次运行，有变化就同步。"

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

assert_value() {
    local value
    value="$(entry_field "$1" value 2>/dev/null)" || fail "missing #$1"
    [[ "$value" == "$2" ]] || fail "#$1 value is '$value', expected '$2'"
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

tap_id() {
    local id="$1"
    local duration="${2:-}"
    describe
    assert_id "$id"
    local args=(tap --id "$id" --wait-timeout 5)
    if [[ -n "$duration" ]]; then
        args+=(--duration "$duration")
    fi
    simu "${args[@]}" >/dev/null || fail "tap #$id failed"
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

step "Installing and launching"
xcrun simctl ui "$UDID" appearance light >/dev/null 2>&1 || true
xcrun simctl terminate "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl uninstall "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl install "$UDID" "$APP"
xcrun simctl launch "$UDID" "$BUNDLE_ID" >/dev/null
wait_for_id "tab.chats"
# A simulator that still holds old scene state can reopen on another tab;
# start every run from the chat list.
simu tap --id "tab.chats" --wait-timeout 5 >/dev/null 2>&1 || true
sleep 0.5
describe
assert_id "chats.disconnected"
pass "fresh install starts unpaired"

step "Pairing through jijm://"
# The simulator has no Keychain entitlement, so the client keeps the pairing
# in memory for this launch (Task 5 ruling); every launch must re-pair.
xcrun simctl openurl "$UDID" "$FIXTURE_URI" || fail "simctl openurl failed"
wait_for_id "chats.row.refine-workspace"
dismiss_notice
describe
assert_id "chats.title"
pass "paired over QUIC and received the live chat list"

# MARK: - Chats

step "Chats list, counts and filters"
describe
assert_id "chats.title"
assert_label "chats.title" "对话"
assert_id "tab.chats"
assert_id "tab.runs"
assert_id "tab.settings"
assert_label "chats.filter.all" "6"
assert_label "chats.filter.jijm" "4"
assert_label "chats.filter.design-system" "2"
assert_id "chats.row.refine-workspace"
assert_id "chats.row.review-the-git-split"
assert_id "chats.row.ship-preview-2"
assert_id "chats.row.docs-pass"
assert_id "chats.row.sidebar-counts"
assert_id "chats.row.icon-audit"
pass "live chat list with project filter counts"
shot "chats.png"

tap_id "chats.filter.jijm"
describe
assert_label "chats.filter.jijm" "4"
assert_id "chats.row.refine-workspace"
assert_id "chats.row.docs-pass"
assert_absent "chats.row.sidebar-counts"
assert_absent "chats.row.icon-audit"
pass "jijm filter shows four jijm chats"

tap_id "chats.filter.design-system"
describe
assert_id "chats.row.sidebar-counts"
assert_id "chats.row.icon-audit"
assert_absent "chats.row.refine-workspace"
pass "design-system filter shows two design-system chats"

tap_id "chats.filter.all"
describe
assert_id "chats.row.ship-preview-2"
assert_id "chats.row.icon-audit"
pass "all filter restored"

# MARK: - Chat

step "Open Refine the workspace"
tap_id "chats.row.refine-workspace"
describe
assert_id "chat.title"
assert_label "chat.title" "Refine the workspace"
assert_label "chat.context.project" "jijm"
assert_label "chat.context.terminal" "t7"
# The mobile run snapshot has no branch field, so the strip leaves it out.
assert_absent "chat.context.branch"
# Elapsed is computed from created_ms at render time, so it can tick over.
assert_id "chat.context.elapsed"
assert_id "chat.approval.allow"
assert_id "chat.approval.deny"
assert_label "chat.approval.command" "git push origin master"
assert_absent "chat.approval.state"
assert_id "chat.run.card"
assert_any_label "让聊天成为主角，保留现有工具和项目工作流"
assert_any_label "我先看一遍现有布局和检查器，再按同一套页头收口。改动集中在留白、行高和状态层级，不动三栏结构。"
pass "thread, tool row, run card and pending approval arrived live"
shot "chat.png"

step "Composer settings chips"
describe
assert_id "chat.composer.model"
assert_id "chat.composer.effort"
assert_id "chat.composer.permission"
assert_label "chat.composer.model" "Sonnet 4.5"
assert_label "chat.composer.effort" "high"
assert_label "chat.composer.permission" "询问"
pass "model, effort and permission chips show the live chat projection"
shot "chat-composer-chips.png"

step "Permission picker"
tap_id "chat.composer.permission"
describe
assert_id "chat.composer.picker"
assert_any_label "仅 hc"
assert_any_label "询问"
assert_any_label "自动编辑"
assert_any_label "计划"
assert_any_label "自动"
shot "chat-composer-picker.png"
tap_id "chat.composer.permission.plan"
wait_for_label "权限模式，计划"
describe
assert_label "chat.composer.permission" "计划"
pass "permission picked from the floating panel and acknowledged by the desktop"

step "Tool activity"
tap_id "chat.tool.row"
describe
assert_id "chat.tool.detail"
assert_label "chat.tool.detail" "go test"
pass "tool row expands to the live tool detail"
tap_id "chat.tool.row"
describe
assert_absent "chat.tool.detail"
pass "tool row collapsed"

step "Inspector sheet"
tap_id "chat.panel"
describe
assert_id "chat.panel.title"
assert_label "chat.panel.project" "jijm"
assert_label "chat.panel.terminal" "t7"
assert_label "chat.panel.status" "运行中"
assert_label "chat.panel.machine" "local"
# No branch in the live run snapshot; the row is empty and not exposed.
assert_absent "chat.panel.branch"
assert_label "chat.panel.elapsed" "12m"
tap_id "chat.panel.close"
wait_for_absent "chat.panel.title"
describe
assert_id "chat.title"
pass "panel facts and close"

step "Resolve approval"
tap_id "chat.approval.allow"
wait_for_id "chat.approval.state"
describe
assert_label "chat.approval.state" "已允许"
assert_absent "chat.approval.allow"
assert_label "chat.message.system" "已允许"
pass "approval resolved through the server and the card changed"
shot "chat-approved.png"

step "Paste and send a reply"
describe
assert_id "chat.composer.field"
simu tap --id "chat.composer.field" --wait-timeout 5 >/dev/null
sleep 0.7
printf '%s' "$REPLY_TEXT" | simu paste --stdin >"$TMP_DIR/paste.log" 2>&1 || true
sleep 0.7
describe
if ! entry_field "chat.composer.field" value >/dev/null 2>&1 \
    || [[ "$(entry_field "chat.composer.field" value 2>/dev/null)" != *"$REPLY_TEXT"* ]]; then
    if has_label "Paste"; then
        simu tap --label "Paste" --wait-timeout 5 >/dev/null || fail "could not tap the native Paste menu item"
        sleep 0.7
        describe
    fi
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

# MARK: - Run

step "Open run from the chat card"
tap_id "chat.run.card"
describe
assert_id "run.title"
assert_label "run.title" "ui-refine"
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
assert_id "git.segment.terminal"
assert_id "git.segment.changes"
pass "live metadata and terminal projection with terminal/changes segments"
shot "run.png"

step "Read-only Git changes"
tap_id "git.segment.changes"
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
shot "run-git-changes.png"

step "Per-file diff"
tap_id "git.row.internal/remote/server.go"
wait_for_id "git.diff.internal/remote/server.go"
describe
assert_id "git.diff.close"
assert_any_label "+import ("
pass "git.diff rendered the working-tree patch"
shot "run-git-diff.png"
tap_id "git.diff.close"
wait_for_absent "git.diff.internal/remote/server.go"
describe
assert_id "git.row.internal/remote/server.go"
pass "diff sheet closed back to the file list"
tap_id "git.segment.terminal"
describe
assert_id "run.terminal.card"
pass "terminal segment restored"

step "Full-screen terminal"
tap_id "run.openTerminal"
describe
assert_id "run.terminal.fullscreen"
assert_id "run.terminal.close"
assert_label "run.terminal.fullscreen" "全屏终端"
assert_label "run.terminal.output" "Welcome to Claude Code"
pass "full-screen terminal opened"
shot "run-terminal-full.png"
tap_id "run.terminal.close"
describe
assert_id "run.openTerminal"
assert_id "run.title"
pass "full-screen terminal closed"

step "Navigate back"
tap_id "run.back"
describe
assert_label "chat.title" "Refine the workspace"
tap_id "chat.back"
describe
assert_label "chats.title" "对话"
pass "run -> chat -> chats navigation"

# MARK: - Runs tab

step "Runs tab"
tap_id "tab.runs"
describe
assert_label "runs.title" "运行"
assert_id "runs.group.running"
assert_id "runs.group.awaitingApproval"
assert_id "runs.group.completed"
assert_id "runs.row.terminal-7"
assert_id "runs.row.terminal-9"
assert_id "runs.row.terminal-5"
assert_id "runs.row.terminal-3"
pass "status-grouped run list from live run snapshots"
shot "runs.png"

tap_id "runs.row.terminal-7"
describe
assert_label "run.title" "ui-refine"
assert_id "run.back"
tap_id "run.back"
describe
assert_label "runs.title" "运行"
pass "run list navigation and back"

# MARK: - Settings

step "Settings tab"
tap_id "tab.settings"
describe
assert_label "settings.title" "设置"
assert_id "settings.connection.detail"
assert_label "settings.connection.detail" "127.0.0.1:$FIXTURE_PORT"
assert_label "settings.connection.state" "已连接"
assert_label "settings.connection.server" "127.0.0.1:$FIXTURE_PORT"
assert_id "settings.connection.sync"
assert_label "settings.version" "0.1.0"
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

step "Notifications toggle"
describe
assert_value "settings.notifications" "1"
tap_id "settings.notifications" 0.05
describe
assert_value "settings.notifications" "0"
pass "notification preference toggled and saved"

step "Return to chats"
tap_id "tab.chats"
describe
assert_label "chats.title" "对话"
pass "returned to the chats tab"

# MARK: - Offline and recovery

step "Fixture stops: offline banner"
stop_fixture
wait_for_id "chats.offline"
describe
assert_label "chats.offline" "未连接"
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

echo ""
echo "PASS: all live QUIC chats, chat, composer settings, send, approval, run, git, runs, settings, offline and reconnect checks succeeded."
echo "Screenshots: $ARTIFACTS"
