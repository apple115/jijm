#!/usr/bin/env bash
# End-to-end smoke test for the jijm iOS companion app.
#
# It discovers an available iPhone simulator, builds the app, installs it with
# a clean data container, then drives the real UI through sim-use and checks
# accessibility identifiers/labels after every navigation or state change.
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
REPLY_TEXT="继续检查窄屏下的运行页"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT
OUTLINE_FILE="$TMP_DIR/outline.json"
mkdir -p "$ARTIFACTS"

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

step "Installing and launching"
xcrun simctl ui "$UDID" appearance light >/dev/null 2>&1 || true
xcrun simctl terminate "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl uninstall "$UDID" "$BUNDLE_ID" >/dev/null 2>&1 || true
xcrun simctl install "$UDID" "$APP"
xcrun simctl launch "$UDID" "$BUNDLE_ID" >/dev/null
wait_for_id "tab.chats"
sleep 0.5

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
pass "title, tabs and real filter counts"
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
assert_label "chat.context.branch" "master"
assert_label "chat.context.elapsed" "12m"
assert_id "chat.approval.allow"
assert_id "chat.approval.deny"
assert_label "chat.approval.command" "git push origin master"
assert_absent "chat.approval.state"
assert_id "chat.run.card"
pass "context strip and pending approval"
shot "chat.png"

step "Inspector sheet"
tap_id "chat.panel"
describe
assert_id "chat.panel.title"
assert_label "chat.panel.project" "jijm"
assert_label "chat.panel.terminal" "t7"
assert_label "chat.panel.status" "运行中"
tap_id "chat.panel.close"
describe
assert_id "chat.title"
pass "panel facts and close"

step "Resolve approval"
tap_id "chat.approval.allow"
describe
assert_id "chat.approval.state"
assert_label "chat.approval.state" "已允许"
assert_absent "chat.approval.allow"
assert_label "chat.message.system" "已允许"
pass "approval card resolved and system line appended"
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
describe
assert_label "chat.message.sent" "$REPLY_TEXT"
assert_label "chat.message.canned" "收到"
pass "sent bubble and canned orchestrator reply"
shot "chat-reply.png"

# MARK: - Run

step "Open run from the chat card"
tap_id "chat.run.card"
describe
assert_id "run.title"
assert_label "run.title" "ui-refine"
assert_label "run.status" "运行中"
assert_label "run.subtitle" "正在检查小窗口布局"
assert_label "run.elapsed" "12m"
assert_label "run.meta.machine" "local"
assert_label "run.meta.terminal" "t7"
assert_label "run.meta.branch" "master"
assert_label "run.meta.project" "jijm"
assert_label "run.terminal.output" "Welcome to Claude Code"
assert_id "run.openTerminal"
assert_id "run.seg.terminal"
assert_id "run.seg.changes"
assert_id "run.seg.browser"
pass "metadata and terminal output"
shot "run.png"

step "Changes segment"
tap_id "run.seg.changes"
describe
assert_id "run.changes.shell-go"
assert_id "run.changes.inspector-go"
assert_id "run.changes.view-go"
assert_id "run.changes.git-panel-go"
assert_label "run.git.summary" "变更 4 个文件"
assert_label "run.git.summary" "112"
assert_label "run.git.summary" "25"
pass "four changed files and git totals"
shot "run-changes.png"

step "Browser segment"
tap_id "run.seg.browser"
describe
assert_label "run.browser.url" "http://localhost:5173"
assert_id "run.browser.open"
pass "browser URL and Safari action"
shot "run-browser.png"

step "Full-screen terminal"
tap_id "run.seg.terminal"
describe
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
pass "status-grouped run list"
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
assert_label "settings.connection" "本机"
assert_label "settings.connection" "示例数据"
assert_label "settings.version" "0.1.0"
assert_label "settings.about" "示例数据"
assert_label "settings.appearance.current" "跟随系统"
pass "connection, appearance, notifications and about"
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

echo ""
echo "PASS: all chats, chat, run, runs and settings checks succeeded."
echo "Screenshots: $ARTIFACTS"
